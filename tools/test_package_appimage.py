import hashlib
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import package_appimage as packaging


class AppImagePackagingTests(unittest.TestCase):
    def fixture(self, root, target="linux/amd64"):
        source = root / "release"
        (source / "lib").mkdir(parents=True)
        header = bytearray(20)
        header[:6] = b"\x7fELF\x02\x01"
        header[18:20] = packaging.ARCHES[target][1].to_bytes(2, "little")
        (source / "anykvm").write_bytes(header)
        (source / "lib/libtest.so.1").write_bytes(b"runtime")
        (source / "lib/libtest.so").symlink_to("libtest.so.1")
        (source / ".runtime-files.json").write_text(json.dumps([
            "lib/libtest.so.1", "lib/libtest.so"]))
        (source / "config.yaml").write_text("password: secret")
        (source / "key.pem").write_text("private key")
        (root / "LICENSE").write_text("license")
        return source

    def test_staging_both_architectures_excludes_user_files(self):
        for target in packaging.ARCHES:
            with self.subTest(target=target), tempfile.TemporaryDirectory() as temporary:
                root = Path(temporary)
                source = self.fixture(root, target)
                result = packaging.package(target, source, root / "dist", appdir_only=True, root=root)
                payload = result / "usr/bin"
                self.assertEqual((payload / "lib/libtest.so").read_bytes(), b"runtime")
                self.assertTrue((payload / "lib/libtest.so").is_symlink())
                self.assertFalse((payload / "config.yaml").exists())
                self.assertFalse((payload / "key.pem").exists())
                self.assertEqual((source / "config.yaml").read_text(), "password: secret")
                self.assertTrue(os.access(result / "AppRun", os.X_OK))
                subprocess.run(["sh", "-n", str(result / "AppRun")], check=True)

    def test_rejects_wrong_architecture_and_manifest_escape(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            source = self.fixture(root)
            with self.assertRaisesRegex(ValueError, "ELF"):
                packaging.populate(source, root / "wrong", "linux/arm64", root)
            (source / ".runtime-files.json").write_text('["../LICENSE"]')
            with self.assertRaisesRegex(ValueError, "Invalid runtime"):
                packaging.populate(source, root / "escape", "linux/amd64", root)

    def test_packager_receives_architecture_and_writes_checksum(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            source = self.fixture(root)

            def tool(command, env, check):
                self.assertEqual(command[0], "custom-appimagetool")
                self.assertEqual(env["ARCH"], "x86_64")
                Path(command[-1]).write_bytes(b"appimage")

            with patch.object(packaging.sys, "platform", "linux"), patch.object(
                    packaging.subprocess, "run", side_effect=tool):
                result = packaging.package("linux/amd64", source, root / "dist",
                                           "custom-appimagetool", root=root)
            self.assertEqual(result.read_bytes(), b"appimage")
            self.assertEqual(result.with_name(result.name + ".sha256").read_text(),
                             f"{hashlib.sha256(b'appimage').hexdigest()}  {result.name}\n")

    def test_launcher_forwards_arguments_and_portable_environment(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            appdir = root / "test app.AppDir"
            binary = appdir / "usr/bin/anykvm"
            binary.parent.mkdir(parents=True)
            binary.write_text('''#!/bin/sh
printf '%s\\n' "$APPDIR" "$HOME" "$XDG_CONFIG_HOME" "$XDG_DATA_HOME" "$XDG_STATE_HOME" "$@"
''')
            binary.chmod(0o755)
            launcher = appdir / "AppRun"
            launcher.write_text(packaging.APPRUN)
            launcher.chmod(0o755)
            env = dict(os.environ, HOME=str(root / "image.home"),
                       XDG_CONFIG_HOME=str(root / "image.config"),
                       XDG_DATA_HOME=str(root / "data"), XDG_STATE_HOME=str(root / "state"))
            for arguments in ([], ["-info"], ["-config", "custom path.yaml"],
                              ["-service", "status"], ["-gen-config", "output.yaml"]):
                result = subprocess.check_output([str(launcher), *arguments], env=env, text=True)
                self.assertEqual(result.splitlines(), [str(appdir.resolve()), env["HOME"],
                                 env["XDG_CONFIG_HOME"], env["XDG_DATA_HOME"],
                                 env["XDG_STATE_HOME"], *arguments])
            self.assertFalse((root / "image.config").exists())


if __name__ == "__main__":
    unittest.main()
