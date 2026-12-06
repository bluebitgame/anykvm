#!/usr/bin/env python3
"""Regenerate Windows icon source resources from the current macOS artwork.

Requires LLVM windres. Normal builds use the checked-in COFF resources directly.
Temporary compiler inputs stay under build/; no private signing key is involved.
"""

import argparse
from pathlib import Path
import struct
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parent.parent


def make_ico(icns):
    if icns[:4] != b"icns" or struct.unpack_from(">I", icns, 4)[0] != len(icns):
        raise ValueError("Invalid ICNS header")
    images = {}
    position = 8
    while position < len(icns):
        _, length = struct.unpack_from(">4sI", icns, position)
        if length < 8 or position + length > len(icns):
            raise ValueError("Invalid ICNS entry")
        data = icns[position + 8:position + length]
        position += length
        if data.startswith(b"\x89PNG\r\n\x1a\n"):
            width, height = struct.unpack_from(">II", data, 16)
            if width == height and width <= 256:
                images[width] = data
    if not images:
        raise ValueError("No Windows-compatible PNG representations in ICNS")
    output = bytearray(struct.pack("<HHH", 0, 1, len(images)))
    offset = 6 + 16 * len(images)
    for size, data in sorted(images.items()):
        output.extend(struct.pack("<BBBBHHII", size % 256, size % 256, 0, 0,
                                  1, 32, len(data), offset))
        offset += len(data)
    for _, data in sorted(images.items()):
        output.extend(data)
    return output


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--windres", default="llvm-windres")
    parser.add_argument("--cvtres", default="llvm-cvtres")
    args = parser.parse_args()
    icon = ROOT / "tools/assets/AnyKVM.ico"
    icon.write_bytes(make_ico(icon.with_suffix(".icns").read_bytes()))
    work = ROOT / "build"
    work.mkdir(exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="windows-icon-", dir=work) as temporary:
        rc = Path(temporary) / "icon.rc"
        rc.write_text(f'1 ICON "{icon.as_posix()}"\n', encoding="utf-8")
        resource = Path(temporary) / "icon.res"
        subprocess.run([args.windres, "-i", str(rc), "-O", "res", "-o", str(resource)], check=True)
        for arch, machine in (("amd64", "X64"), ("arm64", "ARM64")):
            output = ROOT / f"internal/windowsappicon/icon_windows_{arch}.syso"
            subprocess.run([args.cvtres, f"/machine:{machine}", "/timestamp:0",
                            f"/out:{output}", str(resource)], check=True)


if __name__ == "__main__":
    main()
