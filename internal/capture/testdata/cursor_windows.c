#include "../cursor_windows_native.h"
#include <assert.h>
#include <stdio.h>

static void check(int w, int h, int monochrome, int edge) {
    size_t stride = (size_t)((w + 15) / 16) * 2;
    unsigned char *bits = calloc(stride * h * 2, 1);
    assert(bits);
    if (monochrome) {
        memset(bits, 255, stride * h); // Transparent AND plane.
        bits[0] &= ~0xc0; // Black and white pixels.
        bits[stride * h] |= 0x40;
        bits[stride * h + stride * (h / 2) + (w / 2) / 8] |= 0x80 >> ((w / 2) % 8); // Invert.
    }
    HBITMAP mask = CreateBitmap(w, monochrome ? 2 * h : h, 1, 1, bits);
    free(bits);
    assert(mask);
    HBITMAP color = NULL;
    if (!monochrome) {
        BITMAPINFO info = {0};
        info.bmiHeader.biSize = sizeof(BITMAPINFOHEADER);
        info.bmiHeader.biWidth = w; info.bmiHeader.biHeight = -h;
        info.bmiHeader.biPlanes = 1; info.bmiHeader.biBitCount = 32;
        unsigned char *pixels = NULL;
        color = CreateDIBSection(NULL, &info, DIB_RGB_COLORS, (void **)&pixels, NULL, 0);
        assert(color && pixels);
        for (int i = 0; i < w * h; i++) {
            pixels[i*4] = 17; pixels[i*4+1] = 31; pixels[i*4+2] = 63; pixels[i*4+3] = 255;
        }
    }
    ICONINFO icon = {0};
    icon.xHotspot = edge ? w - 1 : 0; icon.yHotspot = edge ? h - 1 : 0;
    icon.hbmMask = mask; icon.hbmColor = color;
    HCURSOR handle = (HCURSOR)CreateIconIndirect(&icon);
    assert(handle);
    DeleteObject(mask); if (color) DeleteObject(color);
    CURSORINFO cursor = {0}; cursor.cbSize = sizeof(cursor);
    cursor.flags = CURSOR_SHOWING; cursor.hCursor = handle;
    windows_cursor out = {0};
    int ok = read_windows_cursor(cursor, &out);
    if (w > 384 || h > 384) {
        assert(!ok && !out.pixels && !out.width && !out.height);
    } else {
        assert(ok && out.pixels && out.width == w && out.height == h);
        assert(out.hot_x == (int)icon.xHotspot && out.hot_y == (int)icon.yHotspot);
        if (monochrome) {
            assert(!memcmp(out.pixels, (unsigned char[]){0,0,0,255,255,255,255,255}, 8));
            size_t center = (size_t)(h / 2 * w + w / 2) * 4;
            assert(!memcmp(out.pixels + center, (unsigned char[]){0,0,0,255}, 4));
            assert(!memcmp(out.pixels + center + 4, (unsigned char[]){255,255,255,255}, 4));
            assert(out.pixels[(size_t)(w * h - 1) * 4 + 3] == 0);
        } else {
            for (int i = 0; i < w * h; i++)
                assert(!memcmp(out.pixels + i * 4, (unsigned char[]){17,31,63,255}, 4));
        }
        free(out.pixels);
    }
    DestroyCursor(handle);
}
int main(void) {
    (void)capture_windows_cursor; // Never capture or change the user's pointer.
    const int sizes[] = {256,257,384,385};
    for (size_t i = 0; i < sizeof(sizes)/sizeof(*sizes); i++)
        for (int mono = 0; mono <= 1; mono++)
            for (int edge = 0; edge <= 1; edge++) {
                check(sizes[i], sizes[i], mono, edge);
                check(sizes[i], 32, mono, edge);
                check(32, sizes[i], mono, edge);
            }
    puts("Windows cursor dimensions, hotspots, color and monochrome masks: PASS");
    return 0;
}
