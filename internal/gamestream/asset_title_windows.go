//go:build windows && cgo

package gamestream

/*
#cgo LDFLAGS: -lgdi32 -luser32
#include <windows.h>
#include <stdint.h>

// DrawTextW uses Windows font linking for Unicode target names. The result is
// an opaque bitmap, so no font files or host font paths are sent to clients.
static int anykvm_cover_title(uint8_t *dst, int stride, int width, int height,
                              const uint16_t *title, int length) {
    HDC dc = CreateCompatibleDC(NULL);
    HBITMAP bitmap = NULL;
    HGDIOBJ old_bitmap = NULL, old_font = NULL;
    HFONT font = NULL;
    uint8_t *pixels = NULL;
    int result = 0;
    if (!dc) return 0;
    BITMAPINFO info = {0};
    info.bmiHeader.biSize = sizeof(BITMAPINFOHEADER);
    info.bmiHeader.biWidth = width;
    info.bmiHeader.biHeight = -height;
    info.bmiHeader.biPlanes = 1;
    info.bmiHeader.biBitCount = 32;
    info.bmiHeader.biCompression = BI_RGB;
    bitmap = CreateDIBSection(dc, &info, DIB_RGB_COLORS, (void **)&pixels, NULL, 0);
    if (!bitmap) goto done;
    old_bitmap = SelectObject(dc, bitmap);
    for (int i = 0; i < width * height; i++) {
        pixels[i*4] = 43; pixels[i*4+1] = 28; pixels[i*4+2] = 20; pixels[i*4+3] = 255;
    }
    SetBkMode(dc, TRANSPARENT);
    SetTextColor(dc, RGB(238,238,236));
    RECT measured = {0};
    UINT flags = DT_CENTER | DT_WORDBREAK | DT_NOPREFIX | DT_EDITCONTROL;
    for (int size = 64; size >= 12; size -= 2) {
        font = CreateFontW(-size, 0, 0, 0, FW_SEMIBOLD, FALSE, FALSE, FALSE,
                           DEFAULT_CHARSET, OUT_DEFAULT_PRECIS, CLIP_DEFAULT_PRECIS,
                           ANTIALIASED_QUALITY, DEFAULT_PITCH, L"Segoe UI");
        if (!font) goto done;
        old_font = SelectObject(dc, font);
        measured = (RECT){0,0,width,0};
        DrawTextW(dc, (const WCHAR *)title, length, &measured, flags | DT_CALCRECT);
        if ((measured.bottom <= height && measured.right <= width) || size == 12) break;
        SelectObject(dc, old_font); old_font = NULL;
        DeleteObject(font); font = NULL;
    }
    RECT target = {0, height > measured.bottom ? (height-measured.bottom)/2 : 0, width, height};
    if (!DrawTextW(dc, (const WCHAR *)title, length, &target, flags | DT_END_ELLIPSIS)) goto done;
    GdiFlush();
    for (int y = 0; y < height; y++) {
        for (int x = 0; x < width; x++) {
            uint8_t *s = pixels + (y*width+x)*4, *d = dst + y*stride+x*4;
            d[0] = s[2]; d[1] = s[1]; d[2] = s[0]; d[3] = 255;
        }
    }
    result = 1;
done:
    if (old_font) SelectObject(dc, old_font);
    if (font) DeleteObject(font);
    if (old_bitmap) SelectObject(dc, old_bitmap);
    if (bitmap) DeleteObject(bitmap);
    DeleteDC(dc);
    return result;
}
*/
import "C"

import (
	"image"
	"strings"
	"unicode/utf16"
	"unsafe"
)

func drawMachineCoverTitle(img *image.RGBA, title string, bounds image.Rectangle) {
	text := utf16.Encode([]rune(strings.Join(strings.Fields(title), " ")))
	if len(text) == 0 {
		return
	}
	if C.anykvm_cover_title((*C.uint8_t)(unsafe.Pointer(&img.Pix[img.PixOffset(bounds.Min.X, bounds.Min.Y)])), C.int(img.Stride), C.int(bounds.Dx()), C.int(bounds.Dy()), (*C.uint16_t)(unsafe.Pointer(&text[0])), C.int(len(text))) == 0 {
		drawBitmapCoverTitle(img, title, bounds)
	}
}
