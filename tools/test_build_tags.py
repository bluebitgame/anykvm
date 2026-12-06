"""Verify media backend selection across Go platforms and build tags."""
from itertools import product
import json
import os
from pathlib import Path
import subprocess
import unittest


ROOT = Path(__file__).resolve().parent.parent
SYSTEMS = ("darwin", "linux", "windows")
ARCHITECTURES = ("amd64", "arm64")
VENDOR_C = {"vendor_windows.c", "nvenc_windows.c", "amf_windows.c", "qsv_windows.c", "qsv_legacy_windows.c"}


def list_packages(system, arch, cgo, names, tag=None):
    env = dict(os.environ, GOOS=system, GOARCH=arch, CGO_ENABLED=cgo,
               GOFLAGS="", GOCACHE=str(ROOT / "build/go-cache"))
    command = ["go", "list", "-json"]
    if tag:
        command.extend(["-tags", tag])
    command.extend(f"./internal/{name}" for name in names)
    output = subprocess.check_output(command, cwd=ROOT, env=env, text=True).lstrip()
    packages = {}
    decoder = json.JSONDecoder()
    while output:
        package, end = decoder.raw_decode(output)
        packages[package["ImportPath"].rsplit("/", 1)[-1]] = package
        output = output[end:].lstrip()
    return packages


class MediaBuildTagsTests(unittest.TestCase):
    def test_application_requires_cgo(self):
        env = dict(os.environ, CGO_ENABLED="0", GOFLAGS="",
                   GOCACHE=str(ROOT / "build/go-cache"))
        result = subprocess.run(["go", "build", "-o", str(ROOT / "build/cgo-only-rejected"), "./cmd/anykvm"],
                                cwd=ROOT, env=env, text=True, capture_output=True)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("AnyKVM_requires_CGO_ENABLED_1", result.stderr)

    @classmethod
    def setUpClass(cls):
        cls.jpeg = {}
        cls.windows = {}
        cls.video = {}
        for system, arch, cgo, ffmpeg in product(SYSTEMS, ARCHITECTURES, ("1",), (False, True)):
            names = ["jpegcodec", "videoenc"]
            if system == "windows":
                names.extend(["gamestream", "opuscodec"])
            packages = list_packages(system, arch, cgo, names, "ffmpeg" if ffmpeg else None)
            cls.jpeg[system, arch, cgo, ffmpeg] = packages["jpegcodec"]
            cls.video[system, arch, cgo, ffmpeg] = packages["videoenc"]
            if system == "windows":
                cls.windows[arch, cgo, ffmpeg] = packages

    def test_jpeg_backend_selection(self):
        for (platform, arch, cgo, ffmpeg), package in self.jpeg.items():
            with self.subTest(platform=platform, arch=arch, cgo=cgo, ffmpeg=ffmpeg):
                sources = set(package.get("GoFiles", [])) | set(package.get("CgoFiles", []))
                native = set(package.get("CFiles", []))
                imageio = cgo == "1" and platform == "darwin"
                turbo = cgo == "1" and not ffmpeg
                self.assertEqual("jpeg_ffmpeg.go" in sources, cgo == "1" and ffmpeg)
                self.assertEqual("jpeg_turbo.go" in sources, turbo)
                self.assertEqual("native_turbo.c" in native, turbo)
                self.assertEqual("transform_turbo.go" in sources, turbo)
                self.assertEqual("transform_turbo.c" in native, turbo)
                self.assertEqual("transform_stub.go" in sources, not turbo)
                self.assertEqual("jpeg_darwin.go" in sources, imageio)
                self.assertNotIn("jpeg_go.go", sources)
                self.assertNotIn("jpeg_simd.go", sources)
                self.assertNotIn("native_simd.c", native)

    def test_video_platform_isolation(self):
        for (system, arch, cgo, ffmpeg), package in self.video.items():
            with self.subTest(system=system, arch=arch, cgo=cgo, ffmpeg=ffmpeg):
                sources = set(package.get("GoFiles", [])) | set(package.get("CgoFiles", []))
                native = set(package.get("CFiles", [])) | set(package.get("MFiles", []))
                enabled = cgo == "1"
                self.assertEqual("native_darwin.m" in native, enabled and system == "darwin")
                self.assertEqual("v4l2_linux.c" in native, enabled and system == "linux")
                self.assertEqual("capability_library_linux.c" in native,
                                 enabled and system == "linux" and ffmpeg)
                self.assertEqual(VENDOR_C & native, VENDOR_C if enabled and system == "windows" else set())
                self.assertEqual("mediafoundation_windows.c" in native, enabled and system == "windows")
                for name in ("linux_selection.go", "hardware.go", "raspberrypi_packet.go"):
                    self.assertEqual(name in sources, system == "linux")
                self.assertEqual("windows_selection.go" in sources, system == "windows")
                flags = package.get("CgoLDFLAGS", [])
                self.assertEqual("VideoToolbox" in flags, enabled and system == "darwin")
                self.assertEqual("-lmfuuid" in flags, enabled and system == "windows")

    def test_opus_loader_selection(self):
        for (arch, cgo, ffmpeg), packages in self.windows.items():
            with self.subTest(arch=arch, cgo=cgo, ffmpeg=ffmpeg):
                files = set(packages["opuscodec"].get("GoFiles", []))
                self.assertIn("opus_native_windows.go", files)
                self.assertIn("opus_dll.go", files)
                self.assertNotIn("opus_native_other.go", files)

    def test_vendor_encoding_tag_preserves_driver_capability_queries(self):
        for (arch, cgo, ffmpeg), packages in self.windows.items():
            with self.subTest(arch=arch, cgo=cgo, ffmpeg=ffmpeg):
                package = packages["videoenc"]
                go_files = set(package.get("GoFiles", [])) | set(package.get("CgoFiles", []))
                c_files = set(package.get("CFiles", []))
                tests = set(package.get("TestGoFiles", []))
                flags = package.get("CgoLDFLAGS", [])
                native, library = cgo == "1" and not ffmpeg, cgo == "1" and ffmpeg
                self.assertEqual(VENDOR_C & c_files, VENDOR_C if cgo == "1" else set())
                self.assertEqual("encoder_vendor_windows.go" in go_files, cgo == "1")
                self.assertEqual("encoder_vendor_native_windows.go" in go_files, native)
                self.assertEqual("vendor_windows_test.go" in tests, native)
                self.assertEqual("encoder_vendor_ffmpeg_windows.go" in go_files, library)
                self.assertEqual("-ld3d11" in flags, cgo == "1")
                self.assertEqual("mediafoundation_windows.c" in c_files, cgo == "1")
                self.assertEqual("encoder_av.go" in go_files, library)
                self.assertEqual("capability_windows.go" in go_files, cgo == "1")


class SPICEBuildTagsTests(unittest.TestCase):
    def test_native_adapter_is_opt_in_and_linux_only(self):
        for system, cgo, enabled in product(SYSTEMS, ("1",), (False, True)):
            with self.subTest(system=system, cgo=cgo, spice=enabled):
                package = list_packages(system, "amd64", cgo, ["spice"], "spice" if enabled else None)["spice"]
                native = system == "linux" and cgo == "1" and enabled
                files = set(package.get("GoFiles", [])) | set(package.get("CgoFiles", []))
                self.assertEqual("native_linux.go" in files, native)
                self.assertEqual("unavailable.go" in files, not native)
                self.assertEqual("native_linux.c" in package.get("CFiles", []), native)


if __name__ == "__main__":
    unittest.main()
