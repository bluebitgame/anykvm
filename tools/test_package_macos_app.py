import json
import os
from pathlib import Path
import plistlib
import tempfile
import unittest
from unittest.mock import patch

import package_macos_app


class MacAppTests(unittest.TestCase):
    @patch("package_macos_app.shutil.which", return_value=None)
    def test_bundle_contains_runtime_without_mutable_user_files(self, _which):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            (root / "anykvm").write_bytes(b"binary")
            (root / "LICENSE").write_text("license")
            (root / "config.yaml").write_text("user config")
            (root / "licenses").mkdir()
            (root / "licenses/codec.txt").write_text("codec license")
            (root / "lib").mkdir()
            (root / "lib/libcodec.1.dylib").write_bytes(b"library")
            (root / "lib/libcodec.dylib").symlink_to("libcodec.1.dylib")
            (root / ".runtime-files.json").write_text(json.dumps([
                "lib/libcodec.1.dylib", "lib/libcodec.dylib", "licenses/codec.txt", "LICENSE"]))
            bundle = package_macos_app.package_app(root, root)
            contents = bundle / "Contents"
            info = plistlib.loads((contents / "Info.plist").read_bytes())
            self.assertEqual(info["CFBundleExecutable"], "anykvm")
            self.assertTrue(info["LSUIElement"])
            icon = contents / "Resources" / info["CFBundleIconFile"]
            self.assertEqual(icon.read_bytes()[:4], b"icns")
            self.assertEqual((contents / "MacOS/anykvm").read_bytes(), b"binary")
            self.assertEqual((contents / "MacOS/lib/libcodec.dylib").read_bytes(), b"library")
            self.assertTrue((contents / "MacOS/lib/libcodec.dylib").is_symlink())
            self.assertEqual((contents / "Resources/licenses/codec.txt").read_text(), "codec license")
            self.assertFalse((contents / "MacOS/licenses").exists())
            self.assertFalse((contents / "MacOS/config.yaml").exists())
            self.assertEqual((root / "config.yaml").read_text(), "user config")
            (root / ".runtime-files.json").write_text("[]")
            package_macos_app.package_app(root, root)
            self.assertFalse((contents / "MacOS/lib/libcodec.dylib").exists())
            self.assertEqual((root / "config.yaml").read_text(), "user config")

    @unittest.skipIf(os.name == "nt", "macOS runtime symlinks")
    def test_universal_merges_code_preserves_aliases_and_publishes_only_app(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            (root / "LICENSE").write_text("license")
            for arch in ("arm64", "amd64"):
                source = root / ("darwin-" + arch)
                (source / "lib").mkdir(parents=True)
                (source / "anykvm").write_bytes(arch.encode())
                (source / "lib/libcodec.1.dylib").write_bytes(arch.encode())
                (source / "lib/libcodec.dylib").symlink_to("libcodec.1.dylib")
                (source / ".runtime-files.json").write_text(json.dumps([
                    "lib/libcodec.1.dylib", "lib/libcodec.dylib"]))
                (source / "AnyKVM.app").mkdir()
                (source / "config.yaml").write_text("user configuration")

            def lipo(command, **kwargs):
                if "-create" in command:
                    Path(command[-1]).write_bytes(b"universal")

            with patch("package_macos_app.shutil.which", return_value=None), \
                 patch("package_macos_app.subprocess.run", side_effect=lipo):
                bundle = package_macos_app.package_universal(root, root)
            self.assertEqual(list((root / "macOS").iterdir()), [bundle])
            self.assertEqual((bundle / "Contents/MacOS/anykvm").read_bytes(), b"universal")
            self.assertTrue((bundle / "Contents/MacOS/lib/libcodec.dylib").is_symlink())
            self.assertEqual((bundle / "Contents/MacOS/lib/libcodec.dylib").read_bytes(), b"universal")
            for arch in ("arm64", "amd64"):
                source = root / ("darwin-" + arch)
                self.assertFalse((source / "AnyKVM.app").exists())
                self.assertEqual((source / "anykvm").read_bytes(), arch.encode())
                self.assertEqual((source / "config.yaml").read_text(), "user configuration")
            # A mismatched runtime must not replace the existing universal app.
            (root / "darwin-amd64/.runtime-files.json").write_text("[]")
            with self.assertRaisesRegex(ValueError, "manifests differ"):
                package_macos_app.package_universal(root, root)
            self.assertEqual((bundle / "Contents/MacOS/anykvm").read_bytes(), b"universal")

    def test_replacement_preserves_bundle_name_and_restores_on_failure(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            bundle = root / "AnyKVM.app"
            bundle.mkdir()
            (bundle / "original").write_text("old")
            rename = Path.rename
            moved_names = []

            def populate(_directory, staging, _root):
                staging.mkdir()
                (staging / "replacement").write_text("new")

            def fail_publish(source, target):
                moved_names.append(Path(target).name)
                if (source / "replacement").exists():
                    raise OSError("publication failed")
                return rename(source, target)

            with patch("package_macos_app.populate_app", side_effect=populate), \
                 patch.object(Path, "rename", new=fail_publish):
                with self.assertRaisesRegex(OSError, "publication failed"):
                    package_macos_app.package_app(root, root)
            self.assertEqual(moved_names, ["AnyKVM.app"] * 3)
            self.assertEqual((bundle / "original").read_text(), "old")
            self.assertFalse((bundle / "replacement").exists())


if __name__ == "__main__":
    unittest.main()
