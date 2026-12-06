#ifndef ANYKVM_WGC_WINDOWS_H
#define ANYKVM_WGC_WINDOWS_H
#include <windows.h>
#include <d3d11.h>
#include <dxgi.h>
#include <stdint.h>
typedef struct bk_wgc bk_wgc;
typedef struct { HWND hwnd; RECT rect; int valid, drained; } bk_wgc_window;
bk_wgc *bk_wgc_open(ID3D11Device *, HMONITOR, int, HRESULT *);
HRESULT bk_wgc_next(bk_wgc *, IDXGIResource **, int64_t *, bk_wgc_window *);
void bk_wgc_release(bk_wgc *);
uintptr_t bk_wgc_notify_event(bk_wgc *);
void bk_wgc_close(bk_wgc *);
#endif
