import struct
import unittest

import generate_windows_icon as icon


class WindowsIconTests(unittest.TestCase):
    def test_windows_icon_matches_current_macos_artwork(self):
        source = icon.ROOT / "tools/assets/AnyKVM.icns"
        self.assertEqual(icon.make_ico(source.read_bytes()), source.with_suffix(".ico").read_bytes())

    def test_resources_match_target_architectures_and_contain_icon_images(self):
        ico = (icon.ROOT / "tools/assets/AnyKVM.ico").read_bytes()
        count = struct.unpack_from("<H", ico, 4)[0]
        self.assertGreaterEqual(count, 4)
        for arch, machine in (("amd64", 0x8664), ("arm64", 0xaa64)):
            resource = (icon.ROOT / f"internal/windowsappicon/icon_windows_{arch}.syso").read_bytes()
            self.assertEqual(struct.unpack_from("<H", resource)[0], machine)
            for i in range(count):
                length, offset = struct.unpack_from("<II", ico, 6 + i * 16 + 8)
                self.assertIn(ico[offset:offset + length], resource)


if __name__ == "__main__":
    unittest.main()
