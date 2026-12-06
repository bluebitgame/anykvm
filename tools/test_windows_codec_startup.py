"""Execute native Windows startup logic with counters instead of GPU drivers."""
import pathlib
import shutil
import subprocess
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parent.parent


def function_source(filename, signature):
    source = (ROOT / "internal/videoenc" / filename).read_text()
    start = source.index(signature)
    end = source.index("\n}", start) + 2
    return source[start:end]


class WindowsCodecStartupTests(unittest.TestCase):
    def compile_and_run(self, source):
        compiler = shutil.which("cc") or shutil.which("clang")
        if not compiler:
            self.skipTest("C compiler unavailable")
        with tempfile.TemporaryDirectory() as directory:
            path = pathlib.Path(directory)
            (path / "test.c").write_text(source)
            subprocess.run([compiler, "-std=c11", str(path / "test.c"), "-o", str(path / "test")], check=True)
            subprocess.run([str(path / "test")], check=True)

    def test_d3d11_feature_levels_and_adapter_binding(self):
        source = r'''
#include <assert.h>
#include <stdint.h>
#include <stdio.h>
#include <stddef.h>
typedef unsigned UINT;
typedef int HRESULT, D3D_FEATURE_LEVEL, IDXGIFactory1, IDXGIAdapter1, IDXGIAdapter;
typedef struct { D3D_FEATURE_LEVEL level; } ID3D11Device;
typedef int ID3D11DeviceContext, ID3D10Multithread;
typedef struct { unsigned LowPart; int HighPart; } LUID;
typedef struct { unsigned VendorId,DeviceId,Flags; LUID AdapterLuid; } DXGI_ADAPTER_DESC1;
typedef struct { int adapter_set; uint64_t luid; } bk_vendor_options;
typedef struct { ID3D11Device *device; ID3D11DeviceContext *context; int use_wgc; } bk_win_capture;
#define S_OK 0
#define E_FAIL (-1)
#define DXGI_ERROR_NOT_FOUND (-2)
#define SUCCEEDED(hr) ((hr)>=0)
#define FAILED(hr) ((hr)<0)
#define TRUE 1
#define D3D_FEATURE_LEVEL_11_0 0xb000
#define D3D_FEATURE_LEVEL_10_1 0xa100
#define DXGI_ADAPTER_FLAG_SOFTWARE 2
#define D3D_DRIVER_TYPE_UNKNOWN 0
#define D3D11_CREATE_DEVICE_VIDEO_SUPPORT 0x800
#define D3D11_CREATE_DEVICE_BGRA_SUPPORT 0x20
#define D3D11_SDK_VERSION 7
static int IID_IDXGIFactory1, IID_ID3D10Multithread;
static int factory, adapters[]={0,1,2}, context, multithread;
static int factory_refs, adapter_refs, device_refs, context_refs, protected;
static int create_calls, reject_video, query_fails;
static D3D_FEATURE_LEVEL available;
static ID3D11Device device;
static HRESULT CreateDXGIFactory1(const int *id,void **out) {
    assert(id==&IID_IDXGIFactory1);*out=&factory;factory_refs++;return S_OK;
}
static HRESULT IDXGIFactory1_EnumAdapters1(IDXGIFactory1 *f,UINT i,IDXGIAdapter1 **out) {
    assert(f==&factory);if(i>=3) return DXGI_ERROR_NOT_FOUND;
    *out=&adapters[i];adapter_refs++;return S_OK;
}
static HRESULT IDXGIAdapter1_GetDesc1(IDXGIAdapter1 *a,DXGI_ADAPTER_DESC1 *out) {
    *out=(DXGI_ADAPTER_DESC1){.VendorId=*a?0x8086:0x10de,.DeviceId=0x116+*a,.AdapterLuid={40+*a,0}};
    return S_OK;
}
static void IDXGIAdapter1_Release(IDXGIAdapter1 *a) {(void)a;adapter_refs--;}
static void IDXGIFactory1_Release(IDXGIFactory1 *f) {(void)f;factory_refs--;}
static HRESULT D3D11CreateDevice(IDXGIAdapter *adapter,int driver,void *software,UINT flags,
    const D3D_FEATURE_LEVEL *levels,UINT count,UINT version,ID3D11Device **out,
    D3D_FEATURE_LEVEL *chosen,ID3D11DeviceContext **ctx) {
    assert(adapter==&adapters[1]);assert(driver==0 && !software && version==7);
    assert(count==1 || count==2);assert(levels[0]==D3D_FEATURE_LEVEL_11_0);
    if(count==2) assert(levels[1]==D3D_FEATURE_LEVEL_10_1);
    create_calls++;
    *out=NULL;*ctx=NULL;
    if(reject_video && (flags&D3D11_CREATE_DEVICE_VIDEO_SUPPORT)) return E_FAIL;
    for(UINT n=0;n<count;n++) if(levels[n]<=available) {
        device.level=levels[n];*out=&device;*ctx=&context;
        if(chosen) *chosen=levels[n];device_refs++;context_refs++;return S_OK;
    }
    return E_FAIL;
}
static HRESULT ID3D11Device_QueryInterface(ID3D11Device *d,const int *id,void **out) {
    assert(d==&device && id==&IID_ID3D10Multithread);
    if(query_fails) return E_FAIL;*out=&multithread;return S_OK;
}
static HRESULT ID3D11DeviceContext_QueryInterface(ID3D11DeviceContext *c,const int *id,void **out) {
    assert(c==&context && id==&IID_ID3D10Multithread);
    if(query_fails) return E_FAIL;*out=&multithread;return S_OK;
}
static void ID3D10Multithread_SetMultithreadProtected(ID3D10Multithread *m,int value) {
    assert(m==&multithread && value==TRUE);protected++;
}
static void ID3D10Multithread_Release(ID3D10Multithread *m) {(void)m;}
static void ID3D11Device_Release(ID3D11Device *d) {(void)d;device_refs--;}
static void ID3D11DeviceContext_Release(ID3D11DeviceContext *c) {(void)c;context_refs--;}
static D3D_FEATURE_LEVEL ID3D11Device_GetFeatureLevel(ID3D11Device *d) {return d->level;}
'''
        source += function_source("vendor_windows.c", "static HRESULT bk_vendor_device_levels")
        source += function_source("vendor_windows.c", "HRESULT bk_vendor_device(")
        source += function_source("vendor_windows.c", "HRESULT bk_vendor_device_compat(")
        source += function_source("../capture/native_windows.c", "static HRESULT desktop_device(")
        source += r'''
static void release_pair(ID3D11Device *d,ID3D11DeviceContext *c) {
    if(c) ID3D11DeviceContext_Release(c);if(d) ID3D11Device_Release(d);
    assert(!factory_refs && !adapter_refs && !device_refs && !context_refs);
}
int main(void) {
    bk_vendor_options o={.adapter_set=1,.luid=41};
    for(int legacy=0;legacy<2;legacy++) for(int old=0;old<2;old++) for(int reject=0;reject<2;reject++) {
        ID3D11Device *d=NULL;ID3D11DeviceContext *c=NULL;
        available=old?D3D_FEATURE_LEVEL_10_1:D3D_FEATURE_LEVEL_11_0;
        reject_video=reject;create_calls=protected=0;UINT ordinal=99,id=99;
        HRESULT hr=legacy?bk_vendor_device_compat(0x8086,&o,&d,&c,&ordinal,&id):bk_vendor_device(0x8086,&o,&d,&c);
        assert(SUCCEEDED(hr)==(legacy || (!old && !reject)));
        assert(create_calls==(legacy&&reject?2:1));
        if(SUCCEEDED(hr)) {
            assert(d->level==available && protected==1);
            if(legacy) assert(ordinal==1 && id==0x117);
        }
        release_pair(d,c);
    }
    ID3D11Device *d=NULL;ID3D11DeviceContext *c=NULL;
    o.luid=900;create_calls=0;
    assert(FAILED(bk_vendor_device_compat(0x8086,&o,&d,&c,NULL,NULL)) && !create_calls);
    release_pair(d,c);
    o.luid=41;query_fails=1;
    assert(FAILED(bk_vendor_device_compat(0x8086,&o,&d,&c,NULL,NULL)) && !d && !c);
    release_pair(d,c);query_fails=0;
    for(int old=0;old<2;old++) for(int reject=0;reject<2;reject++) {
        bk_win_capture capture={0};available=old?D3D_FEATURE_LEVEL_10_1:D3D_FEATURE_LEVEL_11_0;
        reject_video=reject;create_calls=0;
        assert(SUCCEEDED(desktop_device(&capture,&adapters[1])));
        assert(capture.device->level==available && create_calls==(reject?2:1));
        release_pair(capture.device,capture.context);
    }
    available=0;bk_win_capture capture={0};
    assert(FAILED(desktop_device(&capture,&adapters[1])));
    release_pair(capture.device,capture.context);
    return 0;
}
'''
        self.compile_and_run(source)

    def test_vendor_startup_never_encodes_hevc_or_av1(self):
        source = r'''
#include <assert.h>
#include <stdint.h>
#include <stdlib.h>
#include <stdio.h>
#include <string.h>
typedef unsigned long DWORD;
typedef int HRESULT;
#define WINAPI
#define COINIT_MULTITHREADED 0
#define SUCCEEDED(hr) ((hr)>=0)
#define INFINITE 0xffffffff
#define REALTIME_PRIORITY_CLASS 0x100
#define THREAD_PRIORITY_ABOVE_NORMAL 1
#define THREAD_PRIORITY_HIGHEST 2
#define THREAD_PRIORITY_TIME_CRITICAL 15
#define THREAD_PRIORITY_ERROR_RETURN 0x7fffffff
static int encoded, opened, closed, signaled, phases;
typedef struct { int width,height,codec,adapter_set,cqp,target_usage; } bk_vendor_options;
static void bk_vendor_phase(const bk_vendor_options *o, const char *phase) {
    assert(o && strcmp(phase, "closing encoder") == 0);
    phases++;
}
typedef struct {
    void *(*open)(const bk_vendor_options *,char *,size_t);
    int (*encode)(void *,const uint8_t *,int,uint8_t **,size_t *,char *,size_t);
    void (*close)(void *);
    int (*encode_texture)(void *,uintptr_t,int,int,uint8_t **,size_t *,char *,size_t);
} bk_vendor_api;
typedef struct {
    bk_vendor_options options; const bk_vendor_api *api;
    void *backend,*done,*request;
    uint8_t *output;size_t output_size;
    const uint8_t *input; uintptr_t texture_handle;
    int result,stop,rotation,force,caller_priority,picture_qp,command,completion_wait;
    uint64_t frame_id; int timing;
    char error[512];
} bk_vendor_encoder;
static void *GetCurrentProcess(void) {return NULL;}
static DWORD GetPriorityClass(void *p) {(void)p;return 0;}
static void *GetCurrentThread(void) {return NULL;}
static int GetThreadPriority(void *t) {(void)t;return 0;}
static int SetThreadPriority(void *t,int p) {(void)t;(void)p;return 1;}
static void bk_qsv_picture_qp(void *b,int qp) {(void)b;(void)qp;}
static int bk_qsv_async_submit(void *b,uintptr_t h,int rot,int f,int qp,uint64_t id,char *err,size_t n) {
    (void)b;(void)h;(void)rot;(void)f;(void)qp;(void)id;(void)err;(void)n;return 0;
}
static int bk_qsv_async_receive(void *b,int wait,uint64_t *id,int *timing,uint8_t **out,size_t *sz,char *err,size_t n) {
    (void)b;(void)wait;(void)id;(void)timing;(void)out;(void)sz;(void)err;(void)n;return 0;
}
static HRESULT CoInitializeEx(void *unused,int flags) {(void)unused;(void)flags;return 0;}
static void CoUninitialize(void) {}
static void SetEvent(void *event) {(void)event;signaled++;}
static void WaitForSingleObject(void *event,unsigned long timeout) {(void)event;(void)timeout;}
static void *open_backend(const bk_vendor_options *o,char *error,size_t n) {
    (void)error;(void)n;opened++;return (void *)o;
}
static int encode(void *e,const uint8_t *input,int force,uint8_t **output,size_t *size,char *error,size_t n) {
    (void)e;(void)force;(void)output;(void)size;(void)error;(void)n;
    assert(input);encoded++;return 0;
}
static void close_backend(void *e) {assert(e);closed++;}
static int fail_modern, fail_gpu, fail_legacy, gpu_calls, legacy_calls, gpu_probes;
static void *open_modern(const bk_vendor_options *o,char *error,size_t n) {
    if (fail_modern==1) {snprintf(error,n,"D3D11 unavailable");return NULL;}
    return open_backend(o,error,n);
}
static int encode_modern(void *e,const uint8_t *input,int force,uint8_t **output,size_t *size,char *error,size_t n) {
    if (fail_modern==2) {*output=malloc(16);*size=16;snprintf(error,n,"D3D11 probe failed");return -1;}
    return encode(e,input,force,output,size,error,n);
}
static void *open_legacy(const bk_vendor_options *o,char *error,size_t n) {
    assert(o->codec==0);legacy_calls++;
    if (fail_legacy) {snprintf(error,n,"Media SDK unavailable");return NULL;}
    return open_backend(o,error,n);
}
static void *open_gpu(const bk_vendor_options *o,char *error,size_t n) {
    assert(o->codec==0);gpu_calls++;
    if (fail_gpu==1) {snprintf(error,n,"GPU compatibility unavailable");return NULL;}
    return open_backend(o,error,n);
}
static const bk_vendor_api bk_qsv_compat_api={.open=open_gpu,.encode=encode,.close=close_backend};
static const bk_vendor_api bk_qsv_api={.open=open_modern,.encode=encode_modern,.close=close_backend};
static const bk_vendor_api bk_qsv_legacy_api={.open=open_legacy,.encode=encode,.close=close_backend};
static int bk_qsv_compat_probe(void *e,uint8_t **output,size_t *size,char *error,size_t capacity) {
    assert(e);gpu_probes++;
    if (fail_gpu==2) {*output=malloc(16);*size=16;snprintf(error,capacity,"GPU startup failed");return -1;}
    return 0;
}
'''
        source += function_source("vendor_windows.c", "static int bk_vendor_initialize")
        source += function_source("vendor_windows.c", "static DWORD WINAPI bk_vendor_worker")
        source += r'''
int main(void) {
    bk_vendor_api api={.open=open_backend,.encode=encode,.close=close_backend};
    for(int codec=0;codec<=2;codec++) {
        encoded=opened=closed=signaled=phases=0;
        // Stop after initialization so any encode call can only be a trial.
        bk_vendor_encoder e={.options={.width=1280,.height=768,.codec=codec},.api=&api,.stop=1};
        bk_vendor_worker(&e);
        assert(e.result==0 && opened==1 && closed==1 && signaled==1 && phases==1);
        assert(encoded==(codec==0?1:0));
    }
    for (int modern=0;modern<=2;modern++) for (int gpu=0;gpu<=2;gpu++) for (int legacy=0;legacy<=1;legacy++) {
        fail_modern=modern;fail_gpu=gpu;fail_legacy=legacy;gpu_calls=legacy_calls=gpu_probes=0;
        bk_vendor_encoder e={.options={.width=640,.height=480,.codec=0,.target_usage=7},.api=&bk_qsv_api,.stop=1};
        bk_vendor_worker(&e);
        assert(gpu_calls==(modern!=0));
        assert(gpu_probes==((modern!=0)&&(gpu!=1)));
        assert(legacy_calls==((modern!=0)&&(gpu!=0)));
        assert((e.result==0)==(!modern || !gpu || !legacy));
        if (modern && gpu && legacy) {
            assert(strstr(e.error,"D3D11") && strstr(e.error,gpu==1?"GPU compatibility unavailable":"GPU startup failed") && strstr(e.error,"Media SDK unavailable"));
        }
    }
    fail_modern=1;fail_gpu=fail_legacy=0;
    for(int codec=1;codec<=2;codec++) {
        gpu_calls=legacy_calls=0;
        bk_vendor_encoder e={.options={.width=640,.height=480,.codec=codec,.target_usage=7},.api=&bk_qsv_api,.stop=1};
        bk_vendor_worker(&e);
        assert(e.result<0 && gpu_calls==0 && legacy_calls==0);
    }
    fail_modern=2;gpu_calls=legacy_calls=closed=0;
    bk_vendor_encoder probe={.options={.width=640,.height=480,.codec=0,.target_usage=7},.api=&bk_qsv_api,.stop=1};
    bk_vendor_worker(&probe);
    assert(probe.result==0 && gpu_calls==1 && legacy_calls==0 && closed==2 && !probe.output && !probe.output_size);

    return 0;
}
'''
        self.compile_and_run(source)

    def test_compatibility_cpu_input_uses_system_memory_backend(self):
        source = r'''
#include <assert.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>
typedef unsigned UINT;
typedef void ID3D11Resource;
typedef struct { int width,height,cqp,target_usage; } bk_vendor_options;
typedef struct {
    int compatibility; void *cpu_fallback; bk_vendor_options options;
    struct {struct {int Locked;} Data; struct {UINT Width,Height;} Info;} surface;
    uint8_t *pixels; void *context; struct {void *texture;} input;
} bk_qsv;
static int opens,encodes,uploads,submits,fail_open,last_force;
static void bk_qsv_stage(bk_qsv *e,const char *stage) {assert(e && stage);}
static void *legacy_open(const bk_vendor_options *o,char *error,size_t capacity) {
    assert(o && error && capacity);opens++;return fail_open?NULL:(void *)o;
}
static int legacy_encode(void *e,const uint8_t *in,int force,uint8_t **out,size_t *size,char *error,size_t capacity) {
    assert(e && in && out && error && capacity);encodes++;last_force=force;*size=7;return 0;
}
static const struct {
    void *(*open)(const bk_vendor_options *,char *,size_t);
    int (*encode)(void *,const uint8_t *,int,uint8_t **,size_t *,char *,size_t);
} bk_qsv_legacy_api={legacy_open,legacy_encode};
static void ID3D11DeviceContext_UpdateSubresource(void *context,ID3D11Resource *texture,int sub,void *box,void *pixels,UINT pitch,int depth) {
    (void)context;(void)texture;(void)sub;(void)box;(void)depth;assert(pixels && pitch);uploads++;
}
static void ID3D11DeviceContext_Flush(void *context) {(void)context;}
static int bk_qsv_complete(bk_qsv *e,const bk_vendor_options *o,char *error,size_t capacity) {(void)e;(void)o;(void)error;(void)capacity;return 0;}
static int bk_qsv_submit(bk_qsv *e,int force,uint8_t **out,size_t *size,char *error,size_t capacity) {
    (void)e;(void)force;(void)out;(void)size;(void)error;(void)capacity;submits++;return 0;
}
'''
        source += function_source("qsv_windows.c", "static int bk_qsv_encode(")
        source += r'''
int main(void) {
    uint8_t input[12]={0},pixels[12]={0},*out=NULL;size_t size=0;char error[128]={0};
    bk_qsv e={.compatibility=1,.options={4,2,0,7},.pixels=pixels};
    e.surface.Info.Width=4;e.surface.Info.Height=2;
    assert(bk_qsv_encode(&e,input,0,&out,&size,error,sizeof(error))==0);
    assert(opens==1 && encodes==1 && last_force==1 && !uploads && !submits && size==7);
    assert(bk_qsv_encode(&e,input,0,&out,&size,error,sizeof(error))==0);
    assert(opens==1 && encodes==2 && last_force==0 && !uploads && !submits);
    e.cpu_fallback=NULL;fail_open=1;
    assert(bk_qsv_encode(&e,input,0,&out,&size,error,sizeof(error))<0 && !uploads);
    e.compatibility=0;
    assert(bk_qsv_encode(&e,input,0,&out,&size,error,sizeof(error))==0);
    assert(uploads==1 && submits==1 && opens==2 && encodes==2);
    return 0;
}
'''
        self.compile_and_run(source)

    def test_media_foundation_startup_never_encodes_hevc_or_av1(self):
        source = r'''
#include <assert.h>
#include <stdint.h>
#include <stdlib.h>
#include <stdio.h>
#include <string.h>
#include <wchar.h>
typedef int HRESULT;
typedef unsigned int UINT32;
typedef wchar_t WCHAR;
typedef struct {int unused;} IMFActivate;
typedef struct {int major,subtype;} MFT_REGISTER_TYPE_INFO;
#define MFMediaType_Video 1
#define MFVideoFormat_NV12 2
#define MFT_CATEGORY_VIDEO_ENCODER 3
#define MFT_ENUM_FLAG_HARDWARE 4
#define MFT_ENUM_FLAG_SYNCMFT 8
#define MFT_ENUM_FLAG_SORTANDFILTER 16
#define MF_E_TOPO_CODEC_NOT_FOUND -1
#define E_OUTOFMEMORY -2
static const int MFT_FRIENDLY_NAME_Attribute = 0;
#define CP_UTF8 65001
#define FAILED(hr) ((hr)<0)
#define SUCCEEDED(hr) ((hr)>=0)
static int encoded, configured;
typedef struct {
    int hardware,codec,width,height,force_idr;
    void *device;
    const uint8_t *input;size_t input_size;
    char operation[512],name[256];
    HRESULT (*enumerate)(int,UINT32,const MFT_REGISTER_TYPE_INFO *,const MFT_REGISTER_TYPE_INFO *,IMFActivate ***,UINT32 *);
} bk_mf_encoder;
static int *bk_subtype(int codec) {static int subtypes[3]={0,1,2};return &subtypes[codec];}
static HRESULT bk_configure(bk_mf_encoder *e,IMFActivate *a) {(void)e;(void)a;configured++;return 0;}
static HRESULT bk_gpu_texture(bk_mf_encoder *e,const uint8_t *probe) {(void)e;(void)probe;return 0;}
static HRESULT bk_encode_frame(bk_mf_encoder *e) {assert(e->input && e->input_size);encoded++;return 0;}
static void bk_reset(bk_mf_encoder *e) {(void)e;}
static HRESULT IMFActivate_GetAllocatedString(IMFActivate *a,const int *key,WCHAR **friendly,UINT32 *n) {
    (void)a;(void)key;(void)friendly;(void)n;return -1;
}
static int WideCharToMultiByte(int page,int flags,const WCHAR *src,int len,char *dst,int capacity,void *def,void *used) {
    (void)page;(void)flags;(void)src;(void)len;(void)dst;(void)capacity;(void)def;(void)used;return 0;
}
static void CoTaskMemFree(void *p) {free(p);}
static void IMFActivate_Release(IMFActivate *a) {(void)a;}
static HRESULT enumerate(int category,UINT32 flags,const MFT_REGISTER_TYPE_INFO *input,const MFT_REGISTER_TYPE_INFO *output,IMFActivate ***items,UINT32 *count) {
    (void)category;(void)flags;(void)input;(void)output;
    static IMFActivate activation;
    *items=malloc(sizeof(**items));assert(*items);(*items)[0]=&activation;*count=1;return 0;
}
'''
        source += function_source("mediafoundation_windows.c", "static HRESULT bk_initialize")
        source += r'''
int main(void) {
    for(int codec=0;codec<=2;codec++) {
        encoded=configured=0;
        bk_mf_encoder e={.hardware=1,.codec=codec,.width=1280,.height=768,.enumerate=enumerate};
        assert(bk_initialize(&e)==0 && configured==1);
        assert(encoded==(codec==0?1:0));
        assert(!e.input && e.input_size==0);
    }
    return 0;
}
'''
        self.compile_and_run(source)


if __name__ == "__main__":
    unittest.main()
