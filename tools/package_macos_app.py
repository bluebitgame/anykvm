#!/usr/bin/env python3
"""Package a signed universal AnyKVM.app from the two macOS CLI builds."""

import argparse
import json
import os
from pathlib import Path
import plistlib
import shutil
import subprocess
import tempfile

import macos_signing


def package_app(directory, root=Path(__file__).resolve().parent.parent, destination=None):
    # Build and sign a complete replacement before changing the published app.
    # This also drops runtime libraries removed by a later build variant.
    destination = destination if destination is not None else directory
    destination.mkdir(parents=True, exist_ok=True)
    bundle = destination / "AnyKVM.app"
    with tempfile.TemporaryDirectory(prefix=".anykvm-app-", dir=destination) as temporary:
        staging = Path(temporary) / "AnyKVM.app"
        populate_app(directory, staging, root)
        # Keep the bundle basename stable even while replacing it. macOS can
        # follow a running bundle's moved path into permission display labels.
        previous = Path(temporary) / "previous" / "AnyKVM.app"
        previous.parent.mkdir()
        if bundle.exists():
            bundle.rename(previous)
        try:
            staging.rename(bundle)
        except OSError:
            if previous.exists():
                previous.rename(bundle)
            raise
    return bundle


def populate_app(directory, bundle, root):
    contents = bundle / "Contents"
    executable_dir = contents / "MacOS"
    resources = contents / "Resources"
    executable_dir.mkdir(parents=True, exist_ok=True)
    resources.mkdir(parents=True, exist_ok=True)
    # Never put mutable configuration or certificates inside the signed app.
    shutil.copy2(directory / "anykvm", executable_dir / "anykvm")
    (executable_dir / "anykvm").chmod(0o755)
    manifest = directory / ".runtime-files.json"
    if manifest.is_file():
        for name in json.loads(manifest.read_text()):
            relative = Path(name)
            if relative.is_absolute() or ".." in relative.parts:
                raise ValueError(f"Invalid runtime file: {name}")
            # macOS treats Contents/MacOS as code; notices belong in Resources.
            base = resources if relative.parts[0] == "licenses" or relative.name == "LICENSE" else executable_dir
            source, target = directory / relative, base / relative
            target.parent.mkdir(parents=True, exist_ok=True)
            target.unlink(missing_ok=True)
            if source.is_symlink():
                target.symlink_to(os.readlink(source))
            else:
                shutil.copy2(source, target)
    shutil.copy2(root / "LICENSE", resources / "LICENSE")
    icon = Path(__file__).with_name("assets") / "AnyKVM.icns"
    shutil.copy2(icon, resources / icon.name)
    info = {
        "CFBundleIconFile": icon.name,
        "CFBundleExecutable": "anykvm",
        "CFBundleIdentifier": "com.anykvm.desktop",
        "CFBundleName": "AnyKVM",
        "CFBundleDisplayName": "AnyKVM",
        "CFBundlePackageType": "APPL",
        "CFBundleShortVersionString": "1.0",
        "CFBundleVersion": "1",
        "LSMinimumSystemVersion": "12.3",
        "LSUIElement": True,
        "NSHighResolutionCapable": True,
        "NSMicrophoneUsageDescription": "AnyKVM streams audio from the selected microphone.",
        "NSCameraUsageDescription": "AnyKVM streams video from the selected camera.",
        "NSBluetoothAlwaysUsageDescription": "AnyKVM uses Bluetooth for configured input devices.",
    }
    (contents / "Info.plist").write_bytes(plistlib.dumps(info))
    (contents / "PkgInfo").write_bytes(b"APPL????")
    if shutil.which("codesign"):
        with macos_signing.signing_identity(root) as identity:
            # Sign contained runtime code before sealing the outer bundle.
            for library in sorted(executable_dir.rglob("*.dylib")):
                if not library.is_symlink():
                    identity.sign(library)
            identity.sign(bundle, "com.anykvm.desktop")
        subprocess.run(["codesign", "--verify", "--deep", "--strict", str(bundle)], check=True)


def package_universal(output, root=Path(__file__).resolve().parent.parent):
    """Merge matching architecture builds and publish only the signed app."""
    sources = [output / ("darwin-" + arch) for arch in ("arm64", "amd64")]
    manifests = [set(json.loads((source / ".runtime-files.json").read_text()))
                 for source in sources]
    if manifests[0] != manifests[1]:
        raise ValueError("macOS runtime manifests differ; rebuild both architectures with the same features")
    destination = output / "macOS"
    destination.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix=".universal-", dir=output) as temporary:
        staging = Path(temporary)
        for name in ["anykvm", *sorted(manifests[0])]:
            relative = Path(name)
            if relative.is_absolute() or ".." in relative.parts:
                raise ValueError(f"Invalid runtime file: {name}")
            inputs = [source / relative for source in sources]
            target = staging / relative
            target.parent.mkdir(parents=True, exist_ok=True)
            if any(source.is_symlink() for source in inputs):
                if not all(source.is_symlink() for source in inputs):
                    raise ValueError(f"macOS runtime aliases differ: {name}")
                links = [os.readlink(source) for source in inputs]
                if links[0] != links[1] or Path(links[0]).name != links[0]:
                    raise ValueError(f"Invalid or mismatched runtime alias: {name}")
                target.symlink_to(links[0])
            elif name == "anykvm" or relative.suffix == ".dylib":
                subprocess.run(["lipo", "-create", *map(str, inputs), "-output", str(target)], check=True)
                subprocess.run(["lipo", str(target), "-verify_arch", "arm64", "x86_64"], check=True)
            else:
                if inputs[0].read_bytes() != inputs[1].read_bytes():
                    raise ValueError(f"macOS runtime resources differ: {name}")
                shutil.copy2(inputs[0], target)
        (staging / ".runtime-files.json").write_text(json.dumps(sorted(manifests[0])))
        published = package_app(staging, root, destination)
    # Remove obsolete architecture-specific apps only after successful publication.
    for source in sources:
        obsolete = source / "AnyKVM.app"
        if obsolete.exists():
            shutil.rmtree(obsolete)
    return published


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path,
                        default=Path(__file__).resolve().parent.parent / "build/releases",
                        help="release root containing darwin-arm64 and darwin-amd64")
    args = parser.parse_args()
    print(f"Packaged {package_universal(args.output.resolve())}")


if __name__ == "__main__":
    main()
