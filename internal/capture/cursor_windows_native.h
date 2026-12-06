#ifndef BK_CURSOR_WINDOWS_NATIVE_H
#define BK_CURSOR_WINDOWS_NATIVE_H
#include <windows.h>
#include <stdlib.h>

typedef struct {
 int width, height, hot_x, hot_y, source_width, source_height;
 unsigned char *pixels;
} windows_cursor;

static int read_cursor_bitmap(HDC dc, HBITMAP bitmap, int w, int h, unsigned char *pixels) {
 BITMAPINFO info = {0};
 info.bmiHeader.biSize = sizeof(BITMAPINFOHEADER);
 info.bmiHeader.biWidth = w;
 info.bmiHeader.biHeight = -h;
 info.bmiHeader.biPlanes = 1;
 info.bmiHeader.biBitCount = 32;
 info.bmiHeader.biCompression = BI_RGB;
 return GetDIBits(dc, bitmap, 0, h, pixels, &info, DIB_RGB_COLORS) == h;
}

static int read_windows_cursor(CURSORINFO cursor, windows_cursor *out) {
 if (!(cursor.flags & CURSOR_SHOWING) || !cursor.hCursor) return 1;
 ICONINFO icon = {0};
 if (!GetIconInfo(cursor.hCursor, &icon)) return 0;
 BITMAP bitmap = {0};
 HDC dc = NULL;
 unsigned char *mask = NULL, *pixels = NULL;
 int ok = 0;
 if (!GetObjectW(icon.hbmColor ? icon.hbmColor : icon.hbmMask, sizeof(bitmap), &bitmap)) goto cleanup;
 int w = bitmap.bmWidth, h = icon.hbmColor ? bitmap.bmHeight : bitmap.bmHeight / 2;
 if ((!icon.hbmColor && bitmap.bmHeight % 2) || w < 1 || h < 1 || w > 384 || h > 384) goto cleanup;
 pixels = (unsigned char *)calloc(w * h, 4);
 mask = (unsigned char *)calloc(w * h * 2, 4);
 dc = CreateCompatibleDC(NULL);
 if (!pixels || !mask || !dc) goto cleanup;
 if (!read_cursor_bitmap(dc, icon.hbmMask, w, icon.hbmColor ? h : h * 2, mask)) goto cleanup;
 if (icon.hbmColor && !read_cursor_bitmap(dc, icon.hbmColor, w, h, pixels)) goto cleanup;
 int has_alpha = 0;
 if (icon.hbmColor) {
  for (int i = 0; i < w * h; i++) has_alpha |= pixels[i * 4 + 3];
 }
 for (int i = 0; i < w * h; i++) {
  if (!icon.hbmColor) {
   // BGRA protocols cannot invert the destination. Render those pixels
   // black with a white outline below so text cursors remain visible.
   unsigned char value = mask[(w * h + i) * 4];
   unsigned char color = mask[i * 4] && value ? 0 : value;
   pixels[i * 4] = pixels[i * 4 + 1] = pixels[i * 4 + 2] = color;
   pixels[i * 4 + 3] = (!mask[i * 4] || value) ? 255 : 0;
  } else if (!has_alpha) {
   pixels[i * 4 + 3] = mask[i * 4] ? 0 : 255;
  }
 }
 if (!icon.hbmColor) {
  for (int y = 0; y < h; y++) for (int x = 0; x < w; x++) {
   int i = y * w + x;
   if (!mask[i * 4] || !mask[(w * h + i) * 4]) continue;
   for (int dy = -1; dy <= 1; dy++) for (int dx = -1; dx <= 1; dx++) {
    int nx = x + dx, ny = y + dy;
    if (nx < 0 || nx >= w || ny < 0 || ny >= h) continue;
    unsigned char *neighbor = pixels + (ny * w + nx) * 4;
    if (!neighbor[3]) memset(neighbor, 255, 4);
   }
  }
 }
 out->width = w; out->height = h;
 out->hot_x = icon.xHotspot; out->hot_y = icon.yHotspot;
 // Query physical pixels, independent of the worker's DPI awareness.
 MONITORINFOEXW monitor = {0}; monitor.cbSize = sizeof(monitor);
 DEVMODEW mode = {0}; mode.dmSize = sizeof(mode);
 if (GetMonitorInfoW(MonitorFromPoint(cursor.ptScreenPos, MONITOR_DEFAULTTONEAREST), (MONITORINFO *)&monitor)
     && EnumDisplaySettingsW(monitor.szDevice, ENUM_CURRENT_SETTINGS, &mode)) {
  out->source_width = mode.dmPelsWidth; out->source_height = mode.dmPelsHeight;
 }
 out->pixels = pixels; pixels = NULL; ok = 1;
cleanup:
 if (dc) DeleteDC(dc);
 if (icon.hbmColor) DeleteObject(icon.hbmColor);
 if (icon.hbmMask) DeleteObject(icon.hbmMask);
 free(mask); free(pixels);
 return ok;
}

static int capture_windows_cursor(windows_cursor *out) {
 CURSORINFO cursor = {0}; cursor.cbSize = sizeof(cursor);
 if (!GetCursorInfo(&cursor)) return 0;
 return read_windows_cursor(cursor, out);
}
#endif
