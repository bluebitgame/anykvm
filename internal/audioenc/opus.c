//go:build cgo && !darwin

#include "native.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <wchar.h>
#ifdef _WIN32
#include <windows.h>
typedef HMODULE audio_library;
static audio_library load_directory(const wchar_t *directory, const wchar_t *suffix) {
    wchar_t path[32768];
    int count = _snwprintf(path, 32768, L"%ls\\%ls", directory, suffix);
    if (count < 0 || count >= 32768) return NULL;
    return LoadLibraryExW(path, NULL, LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR | LOAD_LIBRARY_SEARCH_SYSTEM32);
}
static audio_library load_opus(const char *directory) {
    audio_library library = NULL;
    if (directory && *directory) {
        int count = MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, directory, -1, NULL, 0);
        wchar_t *wide = count ? malloc((size_t)count * sizeof(*wide)) : NULL;
        if (wide) {
            if (MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, directory, -1, wide, count))
                library = load_directory(wide, L"opus.dll");
            free(wide);
        }
    }
    if (library) return library;
    wchar_t executable[32768];
    DWORD count = GetModuleFileNameW(NULL, executable, 32768);
    if (!count || count >= 32768) return NULL;
    wchar_t *slash = wcsrchr(executable, L'\\');
    if (!slash) return NULL;
    *slash = 0;
    library = load_directory(executable, L"lib\\opus.dll");
    return library ? library : load_directory(executable, L"opus.dll");
}
#define audio_symbol(library, name) GetProcAddress(library, name)
#define audio_unload(library) FreeLibrary(library)
#else
#include <dlfcn.h>
typedef void *audio_library;
static audio_library load_opus(const char *directory) {
    if (directory && *directory) {
        size_t size = strlen(directory) + 32;
        char *path = malloc(size);
        if (!path) return NULL;
        snprintf(path, size, "%s/libopus.so.0", directory);
        audio_library library = dlopen(path, RTLD_NOW | RTLD_LOCAL);
        free(path);
        if (library) return library;
    }
    audio_library library = dlopen("libopus.so.0", RTLD_NOW | RTLD_LOCAL);
    return library ? library : dlopen("libopus.so", RTLD_NOW | RTLD_LOCAL);
}
#define audio_symbol(library, name) dlsym(library, name)
#define audio_unload(library) dlclose(library)
#endif

struct ak_audio_codec {
    audio_library library;
    void *encoder;
    void *(*create)(int32_t, int, int, int *);
    int (*control)(void *, int, ...);
    int (*encode)(void *, const int16_t *, int, uint8_t *, int32_t);
    void (*destroy)(void *);
};

ak_audio_codec *ak_audio_codec_open(int duration, const char *directory, char *error, size_t capacity) {
    (void)duration;
    ak_audio_codec *s = calloc(1, sizeof(*s));
    if (!s) { snprintf(error, capacity, "Opus backend allocation failed"); return NULL; }
    s->library = load_opus(directory);
    if (!s->library) {
#ifdef _WIN32
        snprintf(error, capacity, "native Opus library unavailable; provide opus.dll in lib beside the executable or ANYKVM_OPUS_LIBDIR");
#else
        snprintf(error, capacity, "native Opus library unavailable; install libopus or set ANYKVM_OPUS_LIBDIR");
#endif
        free(s); return NULL;
    }
    s->create = (void *(*)(int32_t,int,int,int *))audio_symbol(s->library, "opus_encoder_create");
    s->control = (int (*)(void *,int,...))audio_symbol(s->library, "opus_encoder_ctl");
    s->encode = (int (*)(void *,const int16_t *,int,uint8_t *,int32_t))audio_symbol(s->library, "opus_encode");
    s->destroy = (void (*)(void *))audio_symbol(s->library, "opus_encoder_destroy");
    if (!s->create || !s->control || !s->encode || !s->destroy) {
        snprintf(error, capacity, "native Opus library is missing encoder functions");
        audio_unload(s->library); free(s); return NULL;
    }
    int code = 0;
    s->encoder = s->create(48000, 2, 2051 /* OPUS_APPLICATION_RESTRICTED_LOWDELAY */, &code);
    if (!s->encoder || code) {
        snprintf(error, capacity, "opus_encoder_create failed: %d", code);
        ak_audio_codec_close(s); return NULL;
    }
    code = s->control(s->encoder, 4002 /* OPUS_SET_BITRATE */, 128000);
    if (!code) code = s->control(s->encoder, 4006 /* OPUS_SET_VBR */, 0);
    if (code) {
        snprintf(error, capacity, "opus_encoder_ctl failed: %d", code);
        ak_audio_codec_close(s); return NULL;
    }
    return s;
}

int ak_audio_codec_encode(ak_audio_codec *s, const int16_t *pcm, int frames,
        uint8_t *packet, int bytes, char *error, size_t capacity) {
    int n = s->encode(s->encoder, pcm, frames, packet, bytes);
    if (n < 0) snprintf(error, capacity, "opus_encode failed: %d", n);
    return n;
}

void ak_audio_codec_close(ak_audio_codec *s) {
    if (!s) return;
    if (s->encoder && s->destroy) s->destroy(s->encoder);
    if (s->library) audio_unload(s->library);
    free(s);
}
