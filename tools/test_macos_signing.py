import os
from pathlib import Path
import plistlib
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

import macos_signing


class SigningTests(unittest.TestCase):
    def test_explicit_identity_does_not_create_local_keys(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            for name in ("-", "Developer ID Application: Example"):
                with self.subTest(identity=name), patch.dict(os.environ, {"ANYKVM_CODESIGN_IDENTITY": name}):
                    with macos_signing.signing_identity(root) as identity:
                        self.assertEqual(identity.identity, name)
                        self.assertIsNone(identity.keychain)
                self.assertFalse((root / "build").exists())

    def test_incomplete_identity_is_not_silently_replaced(self):
        for name in ("private-key.pem", "certificate.pem", "identity.keychain-db", "keychain-password"):
            with self.subTest(file=name), tempfile.TemporaryDirectory() as temporary:
                directory = Path(temporary)
                existing = directory / name
                existing.write_text("existing identity material")
                with self.assertRaisesRegex(RuntimeError, "restore its missing file"):
                    macos_signing.create_certificate(directory)
                self.assertEqual(existing.read_text(), "existing identity material")

    def test_command_errors_redact_password(self):
        result = subprocess.CompletedProcess([], 1, "", "failure: test-secret")
        with patch("macos_signing.subprocess.run", return_value=result):
            with self.assertRaises(RuntimeError) as failure:
                macos_signing.run(["security"], "Signing failed", "test-secret")
            self.assertNotIn("test-secret", str(failure.exception))

    @unittest.skipUnless(sys.platform == "darwin" and os.environ.get("ANYKVM_TEST_LOCAL_CODESIGN") == "1",
                         "set ANYKVM_TEST_LOCAL_CODESIGN=1 to exercise the persistent local keychain")
    def test_changed_executable_retains_designated_requirement(self):
        root = Path(__file__).resolve().parent.parent
        with tempfile.TemporaryDirectory(prefix="codesign-test-", dir=root / "build") as temporary:
            directory = Path(temporary)
            fingerprints, requirements, hashes = [], [], []
            for version in (1, 2):
                bundle = directory / f"version-{version}" / "AnyKVM.app"
                executable = bundle / "Contents/MacOS/anykvm"
                executable.parent.mkdir(parents=True)
                (bundle / "Contents/Info.plist").write_bytes(plistlib.dumps({
                    "CFBundleExecutable": "anykvm", "CFBundleIdentifier": "com.anykvm.signing-test",
                    "CFBundlePackageType": "APPL"}))
                source = directory / f"version-{version}.c"
                source.write_text(f"int main(void) {{ return {version}; }}\n")
                subprocess.run(["xcrun", "clang", str(source), "-o", str(executable)], check=True)
                with patch.dict(os.environ, {"ANYKVM_CODESIGN_IDENTITY": ""}):
                    with macos_signing.signing_identity(root) as identity:
                        fingerprints.append(identity.identity)
                        identity.sign(bundle, "com.anykvm.signing-test")
                result = subprocess.run(["codesign", "-d", "-r-", "--verbose=4", str(bundle)],
                                        capture_output=True, text=True, check=True)
                lines = (result.stdout + result.stderr).splitlines()
                requirements.append(next(line.partition(" => ")[2] for line in lines
                                         if line.startswith("designated => ")))
                hashes.append(next(line for line in lines if line.startswith("CDHash=")))
                subprocess.run(["codesign", "--verify", "--strict", str(bundle)], check=True)
                subprocess.run(["codesign", "--verify", "--strict", "-R", "=" + requirements[0], str(bundle)], check=True)
            self.assertEqual(fingerprints[0], fingerprints[1])
            self.assertEqual(requirements[0], requirements[1])
            self.assertNotIn("cdhash", requirements[0])
            self.assertNotEqual(hashes[0], hashes[1])


if __name__ == "__main__":
    unittest.main()
