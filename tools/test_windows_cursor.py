"""Compile and run native cursor extraction fixtures on Windows."""

import os
from pathlib import Path
import subprocess


ROOT = Path(__file__).resolve().parent.parent
OUT = ROOT / "build" / "windows-cursor-test"


def main():
    OUT.mkdir(parents=True, exist_ok=True)
    source = (ROOT / "internal/capture/cursor_windows.go").read_text()
    native = source.split("/*", 1)[1].split("*/", 1)[0]
    native = "\n".join(line for line in native.splitlines() if not line.startswith("#cgo"))
    fixture = r'''
#include <assert.h>
#include <stdio.h>

int main(void) {
 CURSORINFO cursor = {0};
 windows_cursor result = {0};
 assert(read_windows_cursor(cursor, &result));
 assert(!result.pixels && !result.width && !result.height);
 cursor.flags = CURSOR_SHOWING;
 for (int i = 0; i < 3; i++) {
  cursor.hCursor = LoadCursorW(NULL, MAKEINTRESOURCEW(i == 0 ? 32512 : i == 1 ? 32513 : 32644));
  assert(cursor.hCursor);
  assert(read_windows_cursor(cursor, &result));
  assert(result.width > 0 && result.height > 0 && result.pixels);
  assert(result.hot_x >= 0 && result.hot_x < result.width);
  assert(result.hot_y >= 0 && result.hot_y < result.height);
  int visible = 0, transparent = 0;
  for (int p = 0; p < result.width * result.height; p++) {
   visible |= result.pixels[p * 4 + 3];
   transparent |= result.pixels[p * 4 + 3] == 0;
  }
  assert(visible && transparent);
  printf("system cursor %d: %dx%d hotspot=%d,%d\n", i, result.width, result.height, result.hot_x, result.hot_y);
  free(result.pixels);
 }
 // Explicit monochrome AND/XOR fixture: transparent, black, white, inversion.
 unsigned char and_bits[2] = {0x90, 0}, xor_bits[2] = {0x30, 0};
 HCURSOR mono = CreateCursor(GetModuleHandleW(NULL), 1, 0, 4, 1, and_bits, xor_bits);
 assert(mono);
 cursor.hCursor = mono;
 assert(read_windows_cursor(cursor, &result));
 assert(result.width == 4 && result.height == 1 && result.hot_x == 1);
 assert(result.pixels[3] == 0);
 assert(result.pixels[4] == 0 && result.pixels[7] == 255);
 assert(result.pixels[8] == 255 && result.pixels[11] == 255);
 assert(result.pixels[12] == 0 && result.pixels[15] == 255);
 free(result.pixels); DestroyCursor(mono);
 // Inverting text cursor pixels need contrast on both light and dark pages.
 unsigned char invert_and[6] = {0xe0, 0, 0xe0, 0, 0xe0, 0};
 unsigned char invert_xor[6] = {0, 0, 0x40, 0, 0, 0};
 mono = CreateCursor(GetModuleHandleW(NULL), 1, 1, 3, 3, invert_and, invert_xor);
 assert(mono); cursor.hCursor = mono;
 assert(read_windows_cursor(cursor, &result));
 assert(result.width == 3 && result.height == 3);
 for (int i = 0; i < 9; i++) {
  assert(result.pixels[i * 4] == (i == 4 ? 0 : 255));
  assert(result.pixels[i * 4 + 3] == 255);
 }
 free(result.pixels); DestroyCursor(mono);
 // Native premultiplied alpha must survive extraction without mask override.
 BITMAPINFO info = {0}; info.bmiHeader.biSize = sizeof(BITMAPINFOHEADER);
 info.bmiHeader.biWidth = 2; info.bmiHeader.biHeight = -1;
 info.bmiHeader.biPlanes = 1; info.bmiHeader.biBitCount = 32;
 unsigned char *bits = NULL;
 HBITMAP color = CreateDIBSection(NULL, &info, DIB_RGB_COLORS, (void **)&bits, NULL, 0);
 assert(color && bits);
 unsigned char expected[8] = {10, 20, 30, 128, 0, 0, 0, 0};
 memcpy(bits, expected, sizeof(expected));
 unsigned char mask_bits[2] = {0, 0};
 HBITMAP mask = CreateBitmap(2, 1, 1, 1, mask_bits);
 ICONINFO icon = {0}; icon.hbmColor = color; icon.hbmMask = mask;
 HCURSOR alpha = CreateIconIndirect(&icon); assert(alpha);
 cursor.hCursor = alpha;
 assert(read_windows_cursor(cursor, &result));
 assert(result.width == 2 && result.height == 1);
 assert(!memcmp(result.pixels, expected, sizeof(expected)));
 free(result.pixels); DestroyCursor(alpha); DeleteObject(color); DeleteObject(mask);
 // Repeated polling must not leak the GDI bitmaps owned by GetIconInfo.
 cursor.hCursor = LoadCursorW(NULL, MAKEINTRESOURCEW(32512));
 DWORD before = GetGuiResources(GetCurrentProcess(), GR_GDIOBJECTS);
 for (int i = 0; i < 500; i++) {
  assert(read_windows_cursor(cursor, &result));
  free(result.pixels);
 }
 assert(GetGuiResources(GetCurrentProcess(), GR_GDIOBJECTS) <= before + 2);
 memset(&result, 0, sizeof(result));
 if (capture_windows_cursor(&result))
  printf("live cursor: %dx%d source=%dx%d\n", result.width, result.height, result.source_width, result.source_height);
 else
  puts("SKIP live cursor: current process cannot access the input desktop");
 free(result.pixels);
 puts("native cursor fixtures passed");
 return 0;
}
'''
    path = OUT / "cursor_test.c"
    path.write_text(native + fixture)
    executable = OUT / "cursor_test.exe"
    subprocess.run([os.environ.get("CC", "gcc"), str(path), "-o", str(executable),
                    "-luser32", "-lgdi32"], check=True)
    subprocess.run([str(executable)], check=True)

    # Exercise the production visibility registry, including pointer-only
    # updates, multiple outputs/readers, and teardown after capture loss.
    registry = (ROOT / "internal/capture/native_windows.c").read_text().split("struct bk_win_frame {", 1)[0]
    registry = registry.replace('#include "native_windows.h"', r'''#include "native_windows.h"
// Isolate registry state from interactive desktop permissions.
static BOOL fixture_cursor_position(POINT *point) { point->x = point->y = 0; return TRUE; }
static HMONITOR fixture_monitor(POINT point, DWORD flags) { return (HMONITOR)(uintptr_t)2; }
#define GetCursorPos fixture_cursor_position
#define MonitorFromPoint fixture_monitor
''')
    registry += r'''
#include <assert.h>
int main(void) {
 POINT point; assert(GetCursorPos(&point));
 HMONITOR monitor = MonitorFromPoint(point, MONITOR_DEFAULTTONULL);
 assert(monitor);
 bk_win_capture a = {0}, b = {0}, other = {0};
 a.output_desc.Monitor = b.output_desc.Monitor = monitor;
 other.output_desc.Monitor = (HMONITOR)(uintptr_t)1;
 DXGI_OUTDUPL_FRAME_INFO info = {0};
 assert(!bk_win_cursor_in_desktop());
 info.LastMouseUpdateTime.QuadPart = 10;
 desktop_cursor_update(&a, &info);
 assert(bk_win_cursor_in_desktop());
 info.LastMouseUpdateTime.QuadPart = 0;
 info.PointerPosition.Visible = TRUE;
 desktop_cursor_update(&a, &info);
 assert(bk_win_cursor_in_desktop());
 info.LastMouseUpdateTime.QuadPart = 11;
 desktop_cursor_update(&other, &info);
 assert(bk_win_cursor_in_desktop());
 desktop_cursor_update(&b, &info);
 assert(!bk_win_cursor_in_desktop());
 desktop_cursor_forget(&b);
 assert(bk_win_cursor_in_desktop());
 info.LastMouseUpdateTime.QuadPart = 12;
 desktop_cursor_update(&a, &info);
 assert(!bk_win_cursor_in_desktop());
 info.LastMouseUpdateTime.QuadPart = 13;
 info.PointerPosition.Visible = FALSE;
 desktop_cursor_update(&a, &info);
 assert(bk_win_cursor_in_desktop());
 desktop_cursor_forget(&a);
 desktop_cursor_forget(&a);
 assert(!bk_win_cursor_in_desktop());
 desktop_cursor_forget(&other);
 assert(!cursor_outputs);
 puts("desktop cursor visibility fixtures passed");
 return 0;
}
'''
    path = OUT / "cursor_visibility_test.c"
    path.write_text(registry)
    executable = OUT / "cursor_visibility_test.exe"
    subprocess.run([os.environ.get("CC", "gcc"), str(path), "-o", str(executable),
                    "-I", str(ROOT / "internal/capture"), "-luser32"], check=True)
    subprocess.run([str(executable)], check=True)


if __name__ == "__main__":
    main()
