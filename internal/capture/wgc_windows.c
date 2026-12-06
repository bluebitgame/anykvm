//go:build windows && cgo

// Keep all WinRT lifetime operations on one native MTA thread. The existing
// capture caller copies the borrowed texture before releasing its WGC frame.
#define COBJMACROS
#include "wgc_windows.h"
#include <roapi.h>
#include <winstring.h>
#include <stdlib.h>
#include <string.h>
#define WIDL_using_Windows_Graphics_Capture
#define WIDL_using_Windows_Graphics_DirectX_Direct3D11
#define WIDL_using_Windows_Foundation
#include <initguid.h>
#include <windows.graphics.capture.h>
#include <windows.graphics.capture.interop.h>
#include <windows.graphics.directx.direct3d11.interop.h>

#define RELEASE(p) do { if (p) { (p)->lpVtbl->Release(p); (p) = NULL; } } while (0)
#define CHECK(x) do { hr = (x); if (FAILED(hr)) goto done; } while (0)
typedef ITypedEventHandler_Direct3D11CaptureFramePool_IInspectable frame_handler;
typedef struct {
    frame_handler iface;
    LONG refs;
    HANDLE ready;
    HANDLE notify;
} frame_signal;
static ULONG STDMETHODCALLTYPE signal_addref(frame_handler *handler) {
    return InterlockedIncrement(&((frame_signal *)handler)->refs);
}
static ULONG STDMETHODCALLTYPE signal_release(frame_handler *handler) {
    frame_signal *signal = (frame_signal *)handler;
    ULONG refs = InterlockedDecrement(&signal->refs);
    if (!refs) { CloseHandle(signal->ready); if (signal->notify) CloseHandle(signal->notify); free(signal); }
    return refs;
}
static HRESULT STDMETHODCALLTYPE signal_query(frame_handler *handler, REFIID iid, void **out) {
    if (!out) return E_POINTER;
    *out = NULL;
    if (!IsEqualIID(iid, &IID_IUnknown) && !IsEqualIID(iid, &IID_IAgileObject) &&
        !IsEqualIID(iid, &IID_ITypedEventHandler_Direct3D11CaptureFramePool_IInspectable)) return E_NOINTERFACE;
    *out = handler; signal_addref(handler); return S_OK;
}
static HRESULT STDMETHODCALLTYPE signal_invoke(frame_handler *handler, IDirect3D11CaptureFramePool *sender, IInspectable *args) {
    (void)sender; (void)args;
    frame_signal *signal = (frame_signal *)handler;
    SetEvent(signal->ready);
    SetEvent(signal->notify);
    return S_OK;
}
static ITypedEventHandler_Direct3D11CaptureFramePool_IInspectableVtbl signal_vtable = {
    signal_query, signal_addref, signal_release, signal_invoke
};
struct bk_wgc {
    HANDLE thread, request, complete;
    ID3D11Device *device;
    HMONITOR monitor;
    int cursor, command;
    HRESULT status;
    IDXGIResource *resource;
    int64_t present;
    ULONGLONG started;
    int received_frame;
    int collect_window;
    bk_wgc_window window;
    IDirect3D11CaptureFramePool *pool;
    IGraphicsCaptureSession *session;
    IDirect3D11CaptureFrame *frame;
    frame_signal *signal;
    EventRegistrationToken arrived;
    int subscribed;
    __x_ABI_CWindows_CGraphics_CSizeInt32 size;
};
static void close_object(void *object) {
    if (!object) return;
    IUnknown *unknown = object;
    IClosable *closable = NULL;
    if (SUCCEEDED(IUnknown_QueryInterface(unknown, &IID_IClosable, (void **)&closable))) {
        closable->lpVtbl->Close(closable);
        RELEASE(closable);
    }
}
static HRESULT factory(const wchar_t *name, REFIID iid, void **value) {
    HSTRING text = NULL;
    HRESULT hr = WindowsCreateString(name, (UINT32)wcslen(name), &text);
    if (SUCCEEDED(hr)) hr = RoGetActivationFactory(text, iid, value);
    WindowsDeleteString(text);
    return hr;
}
static HRESULT initialize(bk_wgc *w) {
    HRESULT hr;
    IDXGIDevice *dxgi = NULL;
    IInspectable *inspectable = NULL;
    IDirect3DDevice *device = NULL;
    IGraphicsCaptureItemInterop *interop = NULL;
    IGraphicsCaptureItem *item = NULL;
    IDirect3D11CaptureFramePoolStatics2 *statics = NULL;
    IGraphicsCaptureSession2 *cursor = NULL;
    typedef HRESULT (WINAPI *wrap_device)(IDXGIDevice *, IInspectable **);
    wrap_device wrap = (wrap_device)GetProcAddress(GetModuleHandleW(L"d3d11.dll"), "CreateDirect3D11DeviceFromDXGIDevice");
    if (!wrap) return E_NOINTERFACE;
    CHECK(ID3D11Device_QueryInterface(w->device, &IID_IDXGIDevice, (void **)&dxgi));
    CHECK(wrap(dxgi, &inspectable));
    CHECK(inspectable->lpVtbl->QueryInterface(inspectable, &IID_IDirect3DDevice, (void **)&device));
    CHECK(factory(L"Windows.Graphics.Capture.GraphicsCaptureItem", &IID_IGraphicsCaptureItemInterop, (void **)&interop));
    CHECK(interop->lpVtbl->CreateForMonitor(interop, w->monitor, &IID_IGraphicsCaptureItem, (void **)&item));
    CHECK(item->lpVtbl->get_Size(item, &w->size));
    CHECK(factory(L"Windows.Graphics.Capture.Direct3D11CaptureFramePool", &IID_IDirect3D11CaptureFramePoolStatics2, (void **)&statics));
    CHECK(statics->lpVtbl->CreateFreeThreaded(statics, device, (__x_ABI_CWindows_CGraphics_CDirectX_CDirectXPixelFormat)87, 2, w->size, &w->pool));
    w->signal = calloc(1, sizeof(*w->signal));
    if (!w->signal) { hr = E_OUTOFMEMORY; goto done; }
    w->signal->iface.lpVtbl = &signal_vtable;
    w->signal->refs = 1;
    w->signal->ready = CreateEventW(NULL, FALSE, FALSE, NULL);
    w->signal->notify = CreateEventW(NULL, FALSE, FALSE, NULL);
    if (!w->signal->ready || !w->signal->notify) { hr = HRESULT_FROM_WIN32(GetLastError()); goto done; }
    CHECK(w->pool->lpVtbl->add_FrameArrived(w->pool, &w->signal->iface, &w->arrived));
    w->subscribed = 1;
    CHECK(w->pool->lpVtbl->CreateCaptureSession(w->pool, item, &w->session));
    // Cursor exclusion is required, not an optional best effort on old OSes.
    CHECK(w->session->lpVtbl->QueryInterface(w->session, &IID_IGraphicsCaptureSession2, (void **)&cursor));
    CHECK(cursor->lpVtbl->put_IsCursorCaptureEnabled(cursor, w->cursor != 0));
    CHECK(w->session->lpVtbl->StartCapture(w->session));
    w->started = GetTickCount64();
done:
    RELEASE(cursor); RELEASE(statics); RELEASE(item); RELEASE(interop);
    RELEASE(device); RELEASE(inspectable); RELEASE(dxgi);
    return hr;
}
static void release_frame(bk_wgc *w) {
    close_object(w->frame);
    RELEASE(w->frame);
}
static bk_wgc_window sample_window(bk_wgc *w) {
    bk_wgc_window sample={0};
    if(w->collect_window) {
        sample.hwnd=GetForegroundWindow();
        sample.valid=sample.hwnd&&GetWindowRect(sample.hwnd,&sample.rect);
    }
    return sample;
}
static HRESULT next_frame(bk_wgc *w) {
    HRESULT hr = S_OK;
    IDirect3DSurface *surface = NULL;
    IDirect3DDxgiInterfaceAccess *access = NULL;
    release_frame(w);
    memset(&w->window,0,sizeof(w->window));
    // Drain at most the pool depth; never accumulate stale frames.
    for (int i = 0; i < 2; ++i) {
        IDirect3D11CaptureFrame *frame = NULL;
        CHECK(w->pool->lpVtbl->TryGetNextFrame(w->pool, &frame));
        if (!frame) break;
        bk_wgc_window sample=sample_window(w);
        sample.drained=w->window.drained+1;
        release_frame(w);
        w->frame = frame;
        w->window=sample;
    }
    if (!w->frame) {
        // Match the bounded DXGI wait without spinning on an idle desktop.
        if (WaitForSingleObject(w->signal->ready, 10) == WAIT_OBJECT_0) {
            CHECK(w->pool->lpVtbl->TryGetNextFrame(w->pool, &w->frame));
            if(w->frame){w->window=sample_window(w);w->window.drained=1;}
        }
    }
    if (!w->frame) {
        if (!w->received_frame && GetTickCount64() - w->started > 5000)
            return HRESULT_FROM_WIN32(ERROR_TIMEOUT);
        return S_FALSE;
    }
    w->received_frame = 1;
    __x_ABI_CWindows_CGraphics_CSizeInt32 size;
    CHECK(w->frame->lpVtbl->get_ContentSize(w->frame, &size));
    // Reopen through the bridge on mode changes, preserving geometry and IDR.
    if (size.Width != w->size.Width || size.Height != w->size.Height) {
        hr = DXGI_ERROR_ACCESS_LOST;
        goto done;
    }
    CHECK(w->frame->lpVtbl->get_Surface(w->frame, &surface));
    CHECK(surface->lpVtbl->QueryInterface(surface, &IID_IDirect3DDxgiInterfaceAccess, (void **)&access));
    CHECK(access->lpVtbl->GetInterface(access, &IID_IDXGIResource, (void **)&w->resource));
    __x_ABI_CWindows_CFoundation_CTimeSpan timestamp;
    CHECK(w->frame->lpVtbl->get_SystemRelativeTime(w->frame, &timestamp));
    LARGE_INTEGER frequency;
    QueryPerformanceFrequency(&frequency);
    w->present = (timestamp.Duration / 10000000) * frequency.QuadPart +
        (timestamp.Duration % 10000000) * frequency.QuadPart / 10000000;
done:
    RELEASE(access); RELEASE(surface);
    if (FAILED(hr)) { RELEASE(w->resource); release_frame(w); }
    return hr;
}
static DWORD WINAPI capture_thread(void *context) {
    bk_wgc *w = context;
    typedef HANDLE (WINAPI *dpi_fn)(HANDLE);
    dpi_fn set_dpi=(dpi_fn)GetProcAddress(GetModuleHandleW(L"user32.dll"),"SetThreadDpiAwarenessContext");
    HANDLE old_dpi=set_dpi?set_dpi((HANDLE)(intptr_t)-4):NULL;
    HRESULT apartment = RoInitialize(RO_INIT_MULTITHREADED);
    w->status = FAILED(apartment) ? apartment : initialize(w);
    SetEvent(w->complete);
    if (SUCCEEDED(w->status)) {
        for (;;) {
            WaitForSingleObject(w->request, INFINITE);
            if (w->command == 3) break;
            w->status = S_OK;
            if (w->command == 1) w->status = next_frame(w);
            else release_frame(w);
            SetEvent(w->complete);
        }
    }
    release_frame(w);
    if (w->subscribed) w->pool->lpVtbl->remove_FrameArrived(w->pool, w->arrived);
    close_object(w->session); RELEASE(w->session);
    close_object(w->pool); RELEASE(w->pool);
    if (w->signal) signal_release(&w->signal->iface);
    if (SUCCEEDED(apartment)) RoUninitialize();
    if(old_dpi)set_dpi(old_dpi);
    return 0;
}
bk_wgc *bk_wgc_open(ID3D11Device *device, HMONITOR monitor, int cursor, HRESULT *hr) {
    bk_wgc *w = calloc(1, sizeof(*w));
    *hr = E_OUTOFMEMORY;
    if (!w) return NULL;
    w->device = device; w->monitor = monitor; w->cursor = cursor;
    w->request = CreateEventW(NULL, FALSE, FALSE, NULL);
    w->complete = CreateEventW(NULL, FALSE, FALSE, NULL);
    if (w->request && w->complete) w->thread = CreateThread(NULL, 0, capture_thread, w, 0, NULL);
    if (!w->thread) { *hr = HRESULT_FROM_WIN32(GetLastError()); bk_wgc_close(w); return NULL; }
    WaitForSingleObject(w->complete, INFINITE);
    *hr = w->status;
    if (FAILED(*hr)) { bk_wgc_close(w); return NULL; }
    return w;
}
HRESULT bk_wgc_next(bk_wgc *w, IDXGIResource **resource, int64_t *present, bk_wgc_window *window) {
    w->resource = NULL;
    w->collect_window=window!=NULL;
    w->command = 1; SetEvent(w->request);
    WaitForSingleObject(w->complete, INFINITE);
    *resource = w->resource; *present = w->present;
    if(window)*window=w->window;
    return w->status;
}
void bk_wgc_release(bk_wgc *w) {
    w->command = 2; SetEvent(w->request);
    WaitForSingleObject(w->complete, INFINITE);
}
void bk_wgc_close(bk_wgc *w) {
    if (!w) return;
    if (w->thread) {
        w->command = 3; SetEvent(w->request);
        WaitForSingleObject(w->thread, INFINITE);
        CloseHandle(w->thread);
    }
    if (w->request) CloseHandle(w->request);
    if (w->complete) CloseHandle(w->complete);
    free(w);
}

uintptr_t bk_wgc_notify_event(bk_wgc *w) {
    HANDLE event = NULL;
    if (!w || !w->signal) return 0;
    if (!DuplicateHandle(GetCurrentProcess(), w->signal->notify,
        GetCurrentProcess(), &event, 0, FALSE, DUPLICATE_SAME_ACCESS)) return 0;
    return (uintptr_t)event;
}
