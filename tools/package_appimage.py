#!/usr/bin/env python3
"""Package an existing Linux release as an AppDir or AppImage; never compile it."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parent.parent
ARCHES = {"linux/amd64": ("x86_64", 62), "linux/arm64": ("aarch64", 183)}

APPRUN = '''#!/bin/sh
set -eu
APPDIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)
export APPDIR
export LD_LIBRARY_PATH="$APPDIR/usr/bin/lib${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
exec "$APPDIR/usr/bin/anykvm" "$@"
'''

DESKTOP = '''[Desktop Entry]
Type=Application
Name=AnyKVM
Comment=Remote capture and input server
Exec=anykvm
Icon=anykvm
Categories=Network;RemoteAccess;
Terminal=true
'''

ICON = '''<svg xmlns="http://www.w3.org/2000/svg" width="256" height="256" viewBox="0 0 256 256">
<rect width="256" height="256" rx="48" fill="#172238"/>
<rect x="36" y="48" width="184" height="128" rx="12" fill="#65c7ff"/>
<rect x="48" y="60" width="160" height="104" rx="4" fill="#172238"/>
<path d="M128 176v28m-40 4h80" stroke="#65c7ff" stroke-width="12" stroke-linecap="round"/>
<path d="m104 88 48 24-24 8-8 24z" fill="#fff"/>
</svg>
'''


def populate(source, appdir, target, root=ROOT):
    source = source.resolve()
    executable = source / "anykvm"
    with executable.open("rb") as stream:
        header = stream.read(20)
    if (len(header) != 20 or header[:6] != b"\x7fELF\x02\x01"
            or int.from_bytes(header[18:20], "little") != ARCHES[target][1]):
        raise ValueError(f"Expected a 64-bit {target} ELF executable: {executable}")
    manifest = source / ".runtime-files.json"
    if not manifest.is_file():
        raise ValueError(f"Missing runtime manifest: {manifest}; use a tools/build.py release")
    names = json.loads(manifest.read_text(encoding="utf-8"))
    if not isinstance(names, list) or not all(isinstance(name, str) for name in names):
        raise ValueError("Runtime manifest must be a list of paths")
    payload = appdir / "usr/bin"
    payload.mkdir(parents=True)
    for name in ["anykvm", *names]:
        relative = Path(name)
        if (not name or relative.is_absolute() or ".." in relative.parts
                or relative == Path(".")):
            raise ValueError(f"Invalid runtime path: {name}")
        original = source / relative
        if not original.resolve().is_relative_to(source):
            raise ValueError(f"Runtime path escapes release directory: {name}")
        destination = payload / relative
        destination.parent.mkdir(parents=True, exist_ok=True)
        if original.is_symlink():
            link = os.readlink(original)
            if Path(link).is_absolute():
                raise ValueError(f"Absolute runtime symlink: {name}")
            destination.symlink_to(link)
        else:
            shutil.copy2(original, destination)
    (payload / "anykvm").chmod(0o755)
    shutil.copy2(root / "LICENSE", payload / "LICENSE")
    for name, content in (("AppRun", APPRUN), ("anykvm.desktop", DESKTOP), ("anykvm.svg", ICON)):
        (appdir / name).write_text(content, encoding="utf-8")
    (appdir / "AppRun").chmod(0o755)


def package(target, source, output, appimagetool="appimagetool", appdir_only=False, root=ROOT):
    if target not in ARCHES:
        raise ValueError(f"Unsupported target: {target}")
    if not appdir_only and sys.platform != "linux":
        raise ValueError("AppImage creation requires Linux; use --appdir-only to stage on other hosts")
    output = output.resolve()
    output.mkdir(parents=True, exist_ok=True)
    name = f"AnyKVM-{ARCHES[target][0]}"
    with tempfile.TemporaryDirectory(prefix=".appimage-", dir=output) as temporary:
        appdir = Path(temporary) / f"{name}.AppDir"
        populate(source, appdir, target, root)
        if appdir_only:
            destination = output / appdir.name
            if destination.exists():
                raise ValueError(f"AppDir already exists: {destination}; remove it or choose another --output")
            appdir.rename(destination)
            return destination
        image = Path(temporary) / f"{name}.AppImage"
        env = dict(os.environ, ARCH=ARCHES[target][0])
        subprocess.run([str(appimagetool), str(appdir), str(image)], env=env, check=True)
        image.chmod(0o755)
        checksum = hashlib.sha256()
        with image.open("rb") as stream:
            for chunk in iter(lambda: stream.read(1024 * 1024), b""):
                checksum.update(chunk)
        digest = checksum.hexdigest()
        destination = output / image.name
        image.replace(destination)
        destination.with_name(destination.name + ".sha256").write_text(
            f"{digest}  {destination.name}\n", encoding="utf-8")
        return destination


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--target", required=True, choices=ARCHES)
    parser.add_argument("--source", type=Path, help="existing release directory with .runtime-files.json")
    parser.add_argument("--output", type=Path, default=ROOT / "build/dist")
    parser.add_argument("--appimagetool", default="appimagetool", help="appimagetool executable (default: PATH)")
    parser.add_argument("--appdir-only", action="store_true", help="stage AppDir without running appimagetool")
    args = parser.parse_args()
    source = args.source or ROOT / "build/releases" / args.target.replace("/", "-")
    try:
        result = package(args.target, source, args.output, args.appimagetool, args.appdir_only)
    except (OSError, ValueError, shutil.Error, subprocess.CalledProcessError) as exc:
        parser.exit(1, f"AppImage packaging failed: {exc}\n")
    print(f"Packaged {result}")


if __name__ == "__main__":
    main()
