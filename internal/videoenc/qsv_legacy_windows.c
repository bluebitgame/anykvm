//go:build windows && cgo

#define BK_VENDOR_IMPLEMENTATION
#include "vendor_windows.h"
#include "qsv_legacy_core.h"

typedef struct {
    bk_qsv_legacy_core core;
    bk_vendor_options options;
    HMODULE runtime;
    ID3D11Device *device;
    ID3D11DeviceContext *context;
    mfxStatus(MFX_CDECL *close)(mfxSession);
    mfxStatus(MFX_CDECL *close_encoder)(mfxSession);
} bk_qsv_legacy;

static uint64_t bk_qsv_legacy_now(void) { return GetTickCount64(); }
static void bk_qsv_legacy_pause(void) { Sleep(1); }

static void bk_qsv_legacy_close(void *opaque) {
    bk_qsv_legacy *e = opaque;
    if (!e) return;
    if (e->core.session) {
        if (e->core.initialized) e->close_encoder(e->core.session);
        e->close(e->core.session);
    }
    bk_qsv_legacy_buffers_close(&e->core);
    if (e->context) ID3D11DeviceContext_Release(e->context);
    if (e->device) ID3D11Device_Release(e->device);
    if (e->runtime) FreeLibrary(e->runtime);
    free(e);
}

static int bk_qsv_legacy_registry_dword(HKEY key, const wchar_t *name, DWORD *value) {
    DWORD bytes = sizeof(*value), type = 0;
    return RegQueryValueExW(key, name, NULL, &type, (BYTE *)value, &bytes) == ERROR_SUCCESS &&
           type == REG_DWORD && bytes == sizeof(*value);
}

// Older Intel drivers register runtimes in MediaSDK\Dispatch rather than in
// the PnP DriverStorePathForMediaSDK value. Match hardware IDs and merit like
// Intel's legacy dispatcher, but never search HKCU, PATH or the current folder.
static int bk_qsv_runtime_local_path(const wchar_t *path) {
    return path && wcslen(path) >= 3 && path[1] == L':' && (path[2] == L'\\' || path[2] == L'/');
}

static HMODULE bk_qsv_runtime_path(const wchar_t *path) {
    if (!bk_qsv_runtime_local_path(path)) { SetLastError(ERROR_BAD_PATHNAME); return NULL; }
    HMODULE module = LoadLibraryExW(path, NULL, LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR | LOAD_LIBRARY_SEARCH_SYSTEM32);
    if (module && !GetProcAddress(module, "MFXInit")) {
        FreeLibrary(module); module = NULL; SetLastError(ERROR_PROC_NOT_FOUND);
    }
    return module;
}

HMODULE bk_qsv_legacy_runtime(UINT device_id) {
    wchar_t explicit_path[32768] = {0};
    DWORD count = GetEnvironmentVariableW(L"ANYKVM_QSV_RUNTIME_DLL", explicit_path, 32768);
    if (count) {
        if (count >= 32768) { SetLastError(ERROR_FILENAME_EXCED_RANGE); return NULL; }
        // An explicit process override is exclusive, including on failure.
        return bk_qsv_runtime_path(explicit_path);
    }
    // A fixed application-owned location makes the extracted runtime usable by
    // services without adding a process-wide PATH or current-directory search.
    wchar_t private_path[32768] = {0};
    count = GetModuleFileNameW(NULL, private_path, 32768);
    if (count && count < 32768 && bk_qsv_runtime_local_path(private_path)) {
        wchar_t *slash = wcsrchr(private_path, L'\\');
#if defined(_WIN64)
        const wchar_t *relative = L"\\runtime\\MediaSDK\\libmfxhw64.dll";
#else
        const wchar_t *relative = L"\\runtime\\MediaSDK\\libmfxhw32.dll";
#endif
        if (slash && (size_t)(slash - private_path) + wcslen(relative) < 32768) {
            wcscpy(slash, relative);
            HMODULE module = bk_qsv_runtime_path(private_path);
            if (module) return module;
        }
    }
    HKEY root;
    HMODULE module = NULL;
    DWORD best_merit = 0;
    if (RegOpenKeyExW(HKEY_LOCAL_MACHINE, L"SOFTWARE\\Intel\\MediaSDK\\Dispatch", 0,
                      KEY_READ, &root) == ERROR_SUCCESS) {
        for (DWORD n = 0; n < 256; ++n) {
            wchar_t name[256];
            DWORD length = sizeof(name) / sizeof(*name);
            LONG result = RegEnumKeyExW(root, n, name, &length, NULL, NULL, NULL, NULL);
            if (result == ERROR_NO_MORE_ITEMS) break;
            if (result != ERROR_SUCCESS) continue;
            HKEY key;
            if (RegOpenKeyExW(root, name, 0, KEY_QUERY_VALUE, &key) != ERROR_SUCCESS) continue;
            DWORD vendor = 0, device = 0, merit = 0;
            if (bk_qsv_legacy_registry_dword(key, L"VendorID", &vendor) && vendor == 0x8086 &&
                bk_qsv_legacy_registry_dword(key, L"DeviceID", &device) && device == device_id &&
                bk_qsv_legacy_registry_dword(key, L"Merit", &merit) && merit > best_merit) {
                wchar_t path[32768] = {0};
                DWORD bytes = sizeof(path) - sizeof(wchar_t), type = 0;
                if (RegQueryValueExW(key, L"Path", NULL, &type, (BYTE *)path, &bytes) == ERROR_SUCCESS &&
                    type == REG_SZ && bytes >= 8 && path[1] == L':' &&
                    (path[2] == L'\\' || path[2] == L'/')) {
                    HMODULE candidate = LoadLibraryExW(path, NULL,
                        LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR | LOAD_LIBRARY_SEARCH_SYSTEM32);
                    if (candidate && GetProcAddress(candidate, "MFXInit")) {
                        if (module) FreeLibrary(module);
                        module = candidate;
                        best_merit = merit;
                    } else if (candidate) FreeLibrary(candidate);
                }
            }
            RegCloseKey(key);
        }
        RegCloseKey(root);
    }
    if (!module) {
#if defined(_WIN64)
        module = bk_vendor_library(L"libmfxhw64.dll");
#else
        module = bk_vendor_library(L"libmfxhw32.dll");
#endif
    }
    return module;
}

static void *bk_qsv_legacy_open(const bk_vendor_options *o, char *error, size_t capacity) {
    if (o->codec != 0) {
        snprintf(error, capacity, "legacy QSV supports only H.264 8-bit 4:2:0");
        return NULL;
    }
    bk_qsv_legacy *e = calloc(1, sizeof(*e));
    if (!e) {
        snprintf(error, capacity, "legacy QSV allocation failed");
        return NULL;
    }
    e->options = *o;
    UINT ordinal = 0, device_id = 0;
    HRESULT hr = bk_vendor_device_compat(0x8086, o, &e->device, &e->context, &ordinal, &device_id);
    if (FAILED(hr)) {
        snprintf(error, capacity, "legacy QSV D3D11 device (11_0/10_1) failed: 0x%08lx", (unsigned long)hr);
        goto failed;
    }
    e->runtime = bk_qsv_legacy_runtime(device_id);
    if (!e->runtime) {
        snprintf(error, capacity, "Intel driver has no legacy Media SDK hardware runtime");
        goto failed;
    }
#define LEGACY_LOAD(target, symbol) do { \
    target = (void *)GetProcAddress(e->runtime, symbol); \
    if (!target) { snprintf(error, capacity, "legacy Intel runtime missing %s", symbol); goto failed; } \
} while (0)
    mfxStatus(MFX_CDECL *init)(mfxIMPL, mfxVersion *, mfxSession *);
    mfxStatus(MFX_CDECL *implementation)(mfxSession, mfxIMPL *);
    mfxStatus(MFX_CDECL *version)(mfxSession, mfxVersion *);
    mfxStatus(MFX_CDECL *set_handle)(mfxSession, mfxHandleType, mfxHDL);
    LEGACY_LOAD(init, "MFXInit");
    LEGACY_LOAD(implementation, "MFXQueryIMPL");
    LEGACY_LOAD(version, "MFXQueryVersion");
    LEGACY_LOAD(set_handle, "MFXVideoCORE_SetHandle");
    LEGACY_LOAD(e->close, "MFXClose");
    LEGACY_LOAD(e->close_encoder, "MFXVideoENCODE_Close");
    LEGACY_LOAD(e->core.query, "MFXVideoENCODE_Query");
    LEGACY_LOAD(e->core.query_surfaces, "MFXVideoENCODE_QueryIOSurf");
    LEGACY_LOAD(e->core.initialize, "MFXVideoENCODE_Init");
    LEGACY_LOAD(e->core.parameters, "MFXVideoENCODE_GetVideoParam");
    LEGACY_LOAD(e->core.encode, "MFXVideoENCODE_EncodeFrameAsync");
    LEGACY_LOAD(e->core.sync, "MFXVideoCORE_SyncOperation");
#undef LEGACY_LOAD
    const mfxIMPL adapters[] = {MFX_IMPL_HARDWARE, MFX_IMPL_HARDWARE2, MFX_IMPL_HARDWARE3, MFX_IMPL_HARDWARE4};
    if (ordinal >= sizeof(adapters) / sizeof(*adapters)) {
        snprintf(error, capacity, "legacy Intel runtime cannot address DXGI adapter %u", ordinal);
        goto failed;
    }
    mfxVersion api = {0};
    api.Major = 1;
    mfxStatus status = init(adapters[ordinal] | MFX_IMPL_VIA_D3D11, &api, &e->core.session);
    if (bk_qsv_legacy_status(status, "MFXInit(API 1.0, hardware, D3D11)", error, capacity) || !e->core.session) {
        if (!e->core.session && status >= 0) snprintf(error, capacity, "legacy Intel runtime returned no session");
        goto failed;
    }
    mfxIMPL actual = 0;
    if (bk_qsv_legacy_status(implementation(e->core.session, &actual), "QueryIMPL", error, capacity) ||
        bk_qsv_legacy_status(version(e->core.session, &api), "QueryVersion", error, capacity)) goto failed;
    mfxIMPL base = MFX_IMPL_BASETYPE(actual);
    if ((base != MFX_IMPL_HARDWARE && base != MFX_IMPL_HARDWARE2 &&
         base != MFX_IMPL_HARDWARE3 && base != MFX_IMPL_HARDWARE4) || api.Major != 1 ||
        (actual & 0x0f00) != MFX_IMPL_VIA_D3D11 || base != adapters[ordinal]) {
        snprintf(error, capacity, "legacy Intel runtime did not select API 1.x D3D11 hardware (impl=0x%x, API=%u.%u)",
                 (unsigned)actual, api.Major, api.Minor);
        goto failed;
    }
    if (bk_qsv_legacy_status(set_handle(e->core.session, MFX_HANDLE_D3D11_DEVICE, e->device),
                             "SetHandle(D3D11 device)", error, capacity)) goto failed;
    e->core.now = bk_qsv_legacy_now;
    e->core.pause = bk_qsv_legacy_pause;
    if (bk_qsv_legacy_configure(&e->core, o->width, o->height, o->num, o->den, o->bitrate, error, capacity)) goto failed;
    fprintf(stderr, "videoenc: legacy Intel QSV hardware API %u.%u, D3D11 feature_level=0x%04x adapter=%u device=%04x, system-memory NV12; CPU preprocessing\n",
            api.Major, api.Minor, (unsigned)ID3D11Device_GetFeatureLevel(e->device), ordinal, device_id);
    fflush(stderr);
    return e;
failed:
    bk_qsv_legacy_close(e);
    return NULL;
}

static int bk_qsv_legacy_encode(void *opaque, const uint8_t *input, int force, uint8_t **output,
                               size_t *size, char *error, size_t capacity) {
    bk_qsv_legacy *e = opaque;
    bk_vendor_phase(&e->options, "legacy QSV system-memory encode");
    BK_MARK(&e->options, encode_submit);
    if (bk_qsv_legacy_submit(&e->core, input, force, error, capacity)) return -1;
    BK_MARK(&e->options, encode_complete);
    return bk_vendor_copy(e->core.bitstream.Data + e->core.bitstream.DataOffset,
                          e->core.bitstream.DataLength, output, size, error, capacity);
}

// System-memory NV12 is deliberately the only input. GPU format conversion,
// external allocation and synchronization must be verified before texture input.
const bk_vendor_api bk_qsv_legacy_api = {bk_qsv_legacy_open, bk_qsv_legacy_encode, bk_qsv_legacy_close, NULL};

// Opt-in D3D11 capability probe. Surface creation/import alone does not prove
// that the Intel runtime accepts the surface or that conversion avoids readback.
int bk_qsv_legacy_interop_probe(char *report, size_t capacity) {
    HRESULT com = CoInitializeEx(NULL, COINIT_MULTITHREADED);
    ID3D11Device *device = NULL, *consumer = NULL;
    ID3D11DeviceContext *context = NULL, *consumer_context = NULL;
    ID3D11VideoDevice *video = NULL;
    ID3D11VideoProcessorEnumerator *enumerator = NULL;
    IDXGIDevice *dxgi = NULL;
    IDXGIAdapter *adapter = NULL;
    bk_vendor_options options = {0};
    DXGI_ADAPTER_DESC desc = {0};
    UINT ordinal = 0, device_id = 0;
    HRESULT hr = FAILED(com) ? com :
        bk_vendor_device_compat(0x8086, &options, &device, &context, &ordinal, &device_id);
    if (SUCCEEDED(hr)) hr = ID3D11Device_QueryInterface(device, &IID_IDXGIDevice, (void **)&dxgi);
    if (SUCCEEDED(hr)) hr = IDXGIDevice_GetAdapter(dxgi, &adapter);
    if (SUCCEEDED(hr)) hr = IDXGIAdapter_GetDesc(adapter, &desc);
    if (SUCCEEDED(hr)) {
        options.adapter_set = 1;
        options.luid = ((uint64_t)(uint32_t)desc.AdapterLuid.HighPart << 32) | desc.AdapterLuid.LowPart;
        hr = bk_vendor_device_compat(0x8086, &options, &consumer, &consumer_context, NULL, NULL);
    }
    size_t used = 0;
    if (FAILED(hr)) {
        snprintf(report, capacity, "legacy QSV D3D11 interop setup failed: 0x%08lx", (unsigned long)hr);
    } else {
        HRESULT video_hr = ID3D11Device_QueryInterface(device, &IID_ID3D11VideoDevice, (void **)&video);
        HRESULT processor_hr = video_hr;
        if (SUCCEEDED(video_hr)) {
            D3D11_VIDEO_PROCESSOR_CONTENT_DESC content = {0};
            content.InputFrameFormat = D3D11_VIDEO_FRAME_FORMAT_PROGRESSIVE;
            content.InputFrameRate.Numerator = content.OutputFrameRate.Numerator = 30;
            content.InputFrameRate.Denominator = content.OutputFrameRate.Denominator = 1;
            content.InputWidth = content.OutputWidth = content.InputHeight = content.OutputHeight = 64;
            content.Usage = D3D11_VIDEO_USAGE_PLAYBACK_NORMAL;
            processor_hr = ID3D11VideoDevice_CreateVideoProcessorEnumerator(video, &content, &enumerator);
        }
        int length = snprintf(report, capacity,
            "Intel device=%04x DXGI adapter=%u D3D11 feature_level=0x%04x video_device=0x%08lx processor=0x%08lx\n",
            device_id, ordinal, (unsigned)ID3D11Device_GetFeatureLevel(device),
            (unsigned long)video_hr, (unsigned long)processor_hr);
        if (length > 0) used = (size_t)length < capacity ? (size_t)length : capacity;
        const char *names[] = {"BGRA", "NV12-render", "NV12-decode", "NV12-encode"};
        const DXGI_FORMAT formats[] = {DXGI_FORMAT_B8G8R8A8_UNORM, DXGI_FORMAT_NV12, DXGI_FORMAT_NV12, DXGI_FORMAT_NV12};
        const UINT binds[] = {D3D11_BIND_RENDER_TARGET | D3D11_BIND_SHADER_RESOURCE, D3D11_BIND_RENDER_TARGET,
                              D3D11_BIND_DECODER, D3D11_BIND_VIDEO_ENCODER};
        for (unsigned n = 0; n < 4; ++n) {
            ID3D11Texture2D *texture = NULL, *shared_texture = NULL, *imported = NULL;
            IDXGIResource *resource = NULL;
            IDXGIKeyedMutex *mutex = NULL;
            HANDLE handle = NULL;
            UINT support = 0, processor_support = 0;
            HRESULT format_hr = ID3D11Device_CheckFormatSupport(device, formats[n], &support);
            HRESULT process_hr = enumerator ? ID3D11VideoProcessorEnumerator_CheckVideoProcessorFormat(
                enumerator, formats[n], &processor_support) : E_NOINTERFACE;
            D3D11_TEXTURE2D_DESC description = {0};
            description.Width = description.Height = 64;
            description.MipLevels = description.ArraySize = description.SampleDesc.Count = 1;
            description.Format = formats[n];
            description.Usage = D3D11_USAGE_DEFAULT;
            description.BindFlags = binds[n];
            HRESULT create_hr = ID3D11Device_CreateTexture2D(device, &description, NULL, &texture);
            description.MiscFlags = D3D11_RESOURCE_MISC_SHARED_KEYEDMUTEX;
            HRESULT shared_hr = ID3D11Device_CreateTexture2D(device, &description, NULL, &shared_texture);
            HRESULT open_hr = shared_hr, keyed_hr = E_NOINTERFACE;
            if (SUCCEEDED(shared_hr)) open_hr = ID3D11Texture2D_QueryInterface(shared_texture, &IID_IDXGIResource, (void **)&resource);
            if (SUCCEEDED(open_hr)) open_hr = IDXGIResource_GetSharedHandle(resource, &handle);
            if (SUCCEEDED(open_hr)) open_hr = ID3D11Device_OpenSharedResource(consumer, handle,
                &IID_ID3D11Texture2D, (void **)&imported);
            if (SUCCEEDED(open_hr)) keyed_hr = ID3D11Texture2D_QueryInterface(imported, &IID_IDXGIKeyedMutex, (void **)&mutex);
            if (used < capacity) {
                length = snprintf(report + used, capacity - used,
                    "%s support=0x%08x format_hr=0x%08lx processor_flags=0x%x processor_hr=0x%08lx texture=0x%08lx shared=0x%08lx import=0x%08lx keyed_mutex=0x%08lx\n",
                    names[n], support, (unsigned long)format_hr, processor_support, (unsigned long)process_hr,
                    (unsigned long)create_hr, (unsigned long)shared_hr, (unsigned long)open_hr, (unsigned long)keyed_hr);
                if (length > 0) used += (size_t)length < capacity - used ? (size_t)length : capacity - used;
            }
            if (mutex) IDXGIKeyedMutex_Release(mutex);
            if (resource) IDXGIResource_Release(resource);
            if (imported) ID3D11Texture2D_Release(imported);
            if (shared_texture) ID3D11Texture2D_Release(shared_texture);
            if (texture) ID3D11Texture2D_Release(texture);
        }
    }
    if (enumerator) ID3D11VideoProcessorEnumerator_Release(enumerator);
    if (video) ID3D11VideoDevice_Release(video);
    if (adapter) IDXGIAdapter_Release(adapter);
    if (dxgi) IDXGIDevice_Release(dxgi);
    if (consumer_context) ID3D11DeviceContext_Release(consumer_context);
    if (consumer) ID3D11Device_Release(consumer);
    if (context) ID3D11DeviceContext_Release(context);
    if (device) ID3D11Device_Release(device);
    if (SUCCEEDED(com)) CoUninitialize();
    return FAILED(hr) ? -1 : 0;
}
