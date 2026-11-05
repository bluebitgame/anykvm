//go:build windows && cgo

#define COBJMACROS
#include "progressive_windows.h"
#include "progressive_layout.h"
#include <windows.h>
#include <d3d11.h>
#include <d3dcompiler.h>
#include <dxgi1_2.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include "frame_analyzer_d3d.h"
#include "shader_diagnostics.h"
#include "progressive_sampling.h"

#define DROP(type,x) do { if (x) { type##_Release(x); (x)=NULL; } } while (0)
#define TRY(call) do { hr=(call); if (FAILED(hr)) goto done; } while (0)
typedef bk_d3d_buffer progressive_buffer;
struct bk_d3d_progressive {
    ID3D11Device *device;
    ID3D11DeviceContext *context;
    ID3D11ComputeShader *stages[11], *variants[4][11];
    int native_float,reduce;
    ID3D11SamplerState *mirror_sampler,*zero_sampler;
    ID3D11ComputeShader *direct_frame_shader;
    progressive_buffer coefficients;
    ID3D11ComputeShader *surface_shader, *frame_shaders[5];
    bk_frame_analyzer analyzer;
    bk_d3d_frame_job *frame_spares;
    progressive_buffer surface_parameters;
    ID3D11Buffer *dirty_readback;
    UINT dirty_readback_bytes;
};
static void d3d_frame_pool_free(bk_d3d_progressive *p);
static void progressive_buffer_free(progressive_buffer *b) {bk_d3d_buffer_free(b);}

void bk_d3d_progressive_free(bk_d3d_progressive *p) {
    if (!p) return;
    if (p->context) ID3D11DeviceContext_ClearState(p->context);
    d3d_frame_pool_free(p);
    progressive_buffer_free(&p->coefficients);
    for (int i=0;i<11;i++) { DROP(ID3D11ComputeShader,p->stages[i]); for(int q=0;q<4;q++)DROP(ID3D11ComputeShader,p->variants[q][i]); }
    DROP(ID3D11SamplerState,p->mirror_sampler);DROP(ID3D11SamplerState,p->zero_sampler);DROP(ID3D11ComputeShader,p->direct_frame_shader);
    bk_frame_analyzer_free(p->device,&p->analyzer);progressive_buffer_free(&p->surface_parameters);
    DROP(ID3D11Buffer,p->dirty_readback);DROP(ID3D11ComputeShader,p->surface_shader);
    for(int i=0;i<5;i++)DROP(ID3D11ComputeShader,p->frame_shaders[i]);
    DROP(ID3D11DeviceContext,p->context); DROP(ID3D11Device,p->device); free(p);
}
typedef HRESULT (WINAPI *progressive_compile)(LPCVOID,SIZE_T,LPCSTR,const D3D_SHADER_MACRO *,
    ID3DInclude *,LPCSTR,LPCSTR,UINT,UINT,ID3DBlob **,ID3DBlob **);
#ifdef BK_PROGRESSIVE_PRECOMPILED
#include "progressive_dxbc.h"
#include "progressive_surface_dxbc.h"

static HRESULT progressive_load_precompiled(ID3D11Device *device,int surface,const char *entry,
    ID3D11ComputeShader **shader,char *error,size_t capacity) {
    const void *code=NULL;size_t bytes=0;
    if(surface) {
        for(size_t i=0;i<sizeof(bk_progressive_surface_dxbc_stages)/sizeof(bk_progressive_surface_dxbc_stages[0]);i++) {
            if(!strcmp(bk_progressive_surface_dxbc_stages[i].entry,entry)) {
                code=bk_progressive_surface_dxbc_stages[i].bytes;bytes=bk_progressive_surface_dxbc_stages[i].size;break;
            }
        }
    } else {
        for(size_t i=0;i<sizeof(bk_progressive_dxbc_stages)/sizeof(bk_progressive_dxbc_stages[0]);i++) {
            if(!strcmp(bk_progressive_dxbc_stages[i].entry,entry)) {
                code=bk_progressive_dxbc_stages[i].bytes;bytes=bk_progressive_dxbc_stages[i].size;break;
            }
        }
    }
    if(!code){snprintf(error,capacity,"Progressive %s/%s precompiled DXBC missing",surface?"surface":"encoder",entry);return E_FAIL;}
    HRESULT hr=ID3D11Device_CreateComputeShader(device,code,bytes,NULL,shader);
    if(FAILED(hr))snprintf(error,capacity,"Progressive %s/%s CreateComputeShader failed (0x%08lx)",
        surface?"surface":"encoder",entry,(unsigned long)hr);
    return hr;
}
#endif

bk_d3d_progressive *bk_d3d_progressive_new(const char *source,size_t bytes,uint64_t luid,int exact,char *error,size_t capacity) {
    bk_d3d_progressive *p=calloc(1,sizeof(*p));
    if (!p) { snprintf(error,capacity,"Progressive allocation failed"); return NULL; }
    HRESULT hr=E_FAIL; IDXGIFactory1 *factory=NULL; IDXGIAdapter1 *adapter=NULL; HMODULE library=NULL;
    TRY(CreateDXGIFactory1(&IID_IDXGIFactory1,(void **)&factory));
    for (UINT i=0;;i++) {
        TRY(IDXGIFactory1_EnumAdapters1(factory,i,&adapter));
        DXGI_ADAPTER_DESC1 desc; TRY(IDXGIAdapter1_GetDesc1(adapter,&desc));
        uint64_t adapter_luid=(uint64_t)(uint32_t)desc.AdapterLuid.LowPart|((uint64_t)(uint32_t)desc.AdapterLuid.HighPart<<32);
        if (!(desc.Flags&DXGI_ADAPTER_FLAG_SOFTWARE)&&(!exact||adapter_luid==luid)) {
            D3D_FEATURE_LEVEL level=D3D_FEATURE_LEVEL_11_0;
            hr=D3D11CreateDevice((IDXGIAdapter *)adapter,D3D_DRIVER_TYPE_UNKNOWN,NULL,D3D11_CREATE_DEVICE_BGRA_SUPPORT,&level,1,D3D11_SDK_VERSION,&p->device,NULL,&p->context);
            if (SUCCEEDED(hr)) break;
        }
        DROP(IDXGIAdapter1,adapter);
    }
    if(!bytes)goto done;
    const char *entries[]={"main","encodeTiles","indexSegments","packSegments",NULL,"mainResident","encodeIndependent","encodeIndependentSparse","prepareUpgrade","encodeUpgrade","encodeUpgradeSparse"};
#ifdef BK_PROGRESSIVE_PRECOMPILED
    (void)source;(void)bytes;
    for(int i=0;i<11;i++)if(entries[i]) TRY(progressive_load_precompiled(p->device,0,entries[i],&p->stages[i],error,capacity));
#else
    library=LoadLibraryExW(L"d3dcompiler_47.dll",NULL,LOAD_LIBRARY_SEARCH_SYSTEM32);
    if (!library) { hr=HRESULT_FROM_WIN32(GetLastError()); goto done; }
    progressive_compile compile=(progressive_compile)(void *)GetProcAddress(library,"D3DCompile");
    if (!compile) { hr=E_NOINTERFACE; goto done; }
    for (int i=0;i<11;i++) {
        if(!entries[i])continue;
        ID3DBlob *code=NULL,*messages=NULL;
        hr=compile(source,bytes,"anykvm-progressive",NULL,NULL,entries[i],"cs_5_0",
            D3DCOMPILE_OPTIMIZATION_LEVEL3|D3DCOMPILE_ENABLE_STRICTNESS,0,&code,&messages);
        if (FAILED(hr)) bk_shader_compile_error(error,capacity,"Progressive",entries[i],(unsigned long)hr,
            messages?(const char *)ID3D10Blob_GetBufferPointer(messages):NULL,messages?ID3D10Blob_GetBufferSize(messages):0);
        else {
            hr=ID3D11Device_CreateComputeShader(p->device,ID3D10Blob_GetBufferPointer(code),ID3D10Blob_GetBufferSize(code),NULL,&p->stages[i]);
            if(FAILED(hr))snprintf(error,capacity,"Progressive %s CreateComputeShader failed (0x%08lx)",entries[i],(unsigned long)hr);
        }
        DROP(ID3D10Blob,code); DROP(ID3D10Blob,messages);
        if (FAILED(hr)) goto done;
    }
#endif
done:
    if (library) FreeLibrary(library);
    DROP(IDXGIAdapter1,adapter); DROP(IDXGIFactory1,factory);
    if (FAILED(hr)) {
        if (!error[0]) snprintf(error,capacity,"Progressive D3D11 initialization: 0x%08lx",(unsigned long)hr);
        bk_d3d_progressive_free(p); return NULL;
    }
    return p;
}
// Compile finite pass/quality/input variants once, before frame admission.
int bk_d3d_progressive_options(bk_d3d_progressive *p,const char *source,size_t bytes,int reduce,char *error,size_t capacity) {
    if(!p||!source||!bytes)return -1;
    HMODULE library=NULL;
#ifndef BK_PROGRESSIVE_PRECOMPILED
    library=LoadLibraryExW(L"d3dcompiler_47.dll",NULL,LOAD_LIBRARY_SEARCH_SYSTEM32);
    if(!library){snprintf(error,capacity,"D3DCompiler unavailable for native Float CS");return -1;}
    progressive_compile compile=(progressive_compile)(void *)GetProcAddress(library,"D3DCompile");
#endif
    const char *entries[]={"main","encodeTiles","indexSegments","packSegments",NULL,"mainResident","encodeIndependent","encodeIndependentSparse","prepareUpgrade","encodeUpgrade","encodeUpgradeSparse"};
    const char *passes[]={"0","1","2","2"},*qualities[]={"0","256","257","258"};HRESULT hr=E_NOINTERFACE;
    for(int q=0;q<4;q++)for(int i=0;i<11;i++) {
        if(!entries[i] || (q>=2&&(i==0||i==5)))continue;
#ifdef BK_PROGRESSIVE_PRECOMPILED
        char key[128];snprintf(key,sizeof(key),"r%dq%d_%s",reduce,q,entries[i]);
        hr=progressive_load_precompiled(p->device,0,key,&p->variants[q][i],error,capacity);if(FAILED(hr))goto done;
#else
        D3D_SHADER_MACRO macros[]={{"BK_COEFFICIENT_TILED","1"},{"BK_STAGE_PASS",passes[q]},{"BK_QUALITY_STAGE",qualities[q]},
            {"BK_PROGRESSIVE_REDUCE",reduce?"1":"0"},{"BK_RESIDENT_FLOAT","1"},{"BK_FIRST_SEGMENT_BYTES","16384"},{NULL,NULL}};
        ID3DBlob *code=NULL,*messages=NULL;
        if(compile)hr=compile(source,bytes,"anykvm-progressive-float",macros,NULL,entries[i],"cs_5_0",D3DCOMPILE_OPTIMIZATION_LEVEL3|D3DCOMPILE_ENABLE_STRICTNESS,0,&code,&messages);
        if(FAILED(hr))bk_shader_compile_error(error,capacity,"Float CS",entries[i],(unsigned long)hr,messages?(const char *)ID3D10Blob_GetBufferPointer(messages):NULL,messages?ID3D10Blob_GetBufferSize(messages):0);
        else hr=ID3D11Device_CreateComputeShader(p->device,ID3D10Blob_GetBufferPointer(code),ID3D10Blob_GetBufferSize(code),NULL,&p->variants[q][i]);
        DROP(ID3D10Blob,code);DROP(ID3D10Blob,messages);if(FAILED(hr))goto done;
#endif
    }
    D3D11_SAMPLER_DESC sampler={.Filter=D3D11_FILTER_MIN_MAG_LINEAR_MIP_POINT,.AddressU=D3D11_TEXTURE_ADDRESS_MIRROR,.AddressV=D3D11_TEXTURE_ADDRESS_MIRROR,.AddressW=D3D11_TEXTURE_ADDRESS_MIRROR,.MaxLOD=D3D11_FLOAT32_MAX};
    hr=ID3D11Device_CreateSamplerState(p->device,&sampler,&p->mirror_sampler);if(FAILED(hr))goto done;
    sampler.AddressU=sampler.AddressV=sampler.AddressW=D3D11_TEXTURE_ADDRESS_BORDER;
    hr=ID3D11Device_CreateSamplerState(p->device,&sampler,&p->zero_sampler);if(FAILED(hr))goto done;
    p->native_float=1;p->reduce=reduce;
done:FreeLibrary(library);return FAILED(hr)?-1:0;
}
int bk_d3d_progressive_surface_init(bk_d3d_progressive *p,const char *source,size_t bytes,char *error,size_t capacity) {
    if(!p||p->surface_shader||!source||!bytes)return -1;
    const char *entries[]={"main","framePlan","idlePlan","selectTiles","exportTiles","exportPlanarTiles"};
    HRESULT hr=S_OK;
    HMODULE library=NULL;
#ifndef BK_PROGRESSIVE_PRECOMPILED
    library=LoadLibraryExW(L"d3dcompiler_47.dll",NULL,LOAD_LIBRARY_SEARCH_SYSTEM32);
    if(!library){snprintf(error,capacity,"D3DCompiler unavailable");return -1;}
    progressive_compile compile=(progressive_compile)(void *)GetProcAddress(library,"D3DCompile");
#endif
    for(int i=0;i<(p->native_float?7:p->stages[0]?4:6);i++) {
        ID3D11ComputeShader **shader=i==6?&p->direct_frame_shader:i?&p->frame_shaders[i-1]:&p->surface_shader;
        const char *entry=i==6?"framePlan":entries[i];
#ifdef BK_PROGRESSIVE_PRECOMPILED
        char key[128];snprintf(key,sizeof(key),!p->native_float?"%s":i==6?"float_direct_%s":"float_%s",entry);
        hr=progressive_load_precompiled(p->device,1,key,shader,error,capacity);
#else
        ID3DBlob *code=NULL,*messages=NULL;hr=E_NOINTERFACE;
        D3D_SHADER_MACRO macros[]={{"BK_FRAME_FLOAT_PIXELS",p->native_float?"1":"0"},{"BK_SAMPLE_DIRECT",i==6?"1":"0"},{NULL,NULL}};
        if(compile)hr=compile(source,bytes,"anykvm-progressive-surface",macros,NULL,entry,"cs_5_0",
            D3DCOMPILE_OPTIMIZATION_LEVEL3|D3DCOMPILE_ENABLE_STRICTNESS,0,&code,&messages);
        if(FAILED(hr))bk_shader_compile_error(error,capacity,"surface",entry,(unsigned long)hr,
            messages?(const char *)ID3D10Blob_GetBufferPointer(messages):NULL,messages?ID3D10Blob_GetBufferSize(messages):0);
        else {
            hr=ID3D11Device_CreateComputeShader(p->device,ID3D10Blob_GetBufferPointer(code),ID3D10Blob_GetBufferSize(code),NULL,shader);
            if(FAILED(hr))snprintf(error,capacity,"surface %s CreateComputeShader failed (0x%08lx)",entry,(unsigned long)hr);
        }
        DROP(ID3D10Blob,code);DROP(ID3D10Blob,messages);
#endif
        if(FAILED(hr))break;
    }
    FreeLibrary(library);
    return FAILED(hr)?-1:0;
}
static HRESULT surface_buffer_ensure(bk_d3d_progressive *p,progressive_buffer *b,UINT bytes,int read,int write,int structured) {
    return bk_d3d_buffer_reserve(p->device,b,bytes,
        (read?D3D11_BIND_SHADER_RESOURCE:0)|(write?D3D11_BIND_UNORDERED_ACCESS:0),
        structured?D3D11_RESOURCE_MISC_BUFFER_STRUCTURED:D3D11_RESOURCE_MISC_BUFFER_ALLOW_RAW_VIEWS,0);
}

int bk_d3d_progressive_surface_prepare(bk_d3d_progressive *p,uintptr_t handle,const uint32_t *parameters,size_t words,uint32_t *flags,char *error,size_t capacity) {
    if(!p||!p->surface_shader||!handle||!flags||!bk_progressive_surface_moves_validate(parameters,words)){
        snprintf(error,capacity,"invalid immutable GPU surface");return -1;
    }
    HRESULT hr=S_OK;ID3D11Texture2D *texture=NULL;ID3D11ShaderResourceView *view=NULL;IDXGIKeyedMutex *mutex=NULL;
    int locked=0;D3D11_MAPPED_SUBRESOURCE mapped;
    uint32_t *values=malloc(words*4);if(!values)return -1;memcpy(values,parameters,words*4);UINT w=values[4],h=values[5],tiles=((w+63)/64)*((h+63)/64);
    TRY(ID3D11Device_OpenSharedResource(p->device,(HANDLE)handle,&IID_ID3D11Texture2D,(void **)&texture));
    D3D11_TEXTURE2D_DESC desc;ID3D11Texture2D_GetDesc(texture,&desc);
    if(desc.Width!=values[0]||desc.Height!=values[1]||desc.ArraySize!=1||desc.SampleDesc.Count!=1||
       (desc.Format!=DXGI_FORMAT_B8G8R8A8_UNORM&&desc.Format!=DXGI_FORMAT_R8G8B8A8_UNORM)){
        snprintf(error,capacity,"GPU snapshot geometry or format mismatch");hr=E_INVALIDARG;goto done;
    }
    TRY(ID3D11Texture2D_QueryInterface(texture,&IID_IDXGIKeyedMutex,(void **)&mutex));
    TRY(ID3D11Device_CreateShaderResourceView(p->device,(ID3D11Resource *)texture,NULL,&view));
    int reset=0;
    if(bk_frame_surface_prepare(p->device,&p->analyzer,values,0,BK_FRAME_SEPARATE,tiles*4,&reset,error,capacity)) {hr=E_FAIL;goto done;}
    if(reset)values[10]=1;
    TRY(surface_buffer_ensure(p,&p->surface_parameters,(UINT)words*4,1,0,0));
    if(p->dirty_readback_bytes<tiles*4) {
        DROP(ID3D11Buffer,p->dirty_readback);p->dirty_readback_bytes=0;
        D3D11_BUFFER_DESC buffer={.ByteWidth=tiles*4,.Usage=D3D11_USAGE_STAGING,.CPUAccessFlags=D3D11_CPU_ACCESS_READ};
        TRY(ID3D11Device_CreateBuffer(p->device,&buffer,NULL,&p->dirty_readback));p->dirty_readback_bytes=tiles*4;
    }
    D3D11_BOX parameters_box={.right=(UINT)words*4,.bottom=1,.back=1};
    ID3D11DeviceContext_UpdateSubresource(p->context,(ID3D11Resource *)p->surface_parameters.buffer,0,&parameters_box,values,0,0);
    hr=IDXGIKeyedMutex_AcquireSync(mutex,0,1000);if(hr!=S_OK){hr=E_FAIL;goto done;}locked=1;
    ID3D11ShaderResourceView *inputs[]={view,p->surface_parameters.srv};
    ID3D11UnorderedAccessView *outputs[]={p->analyzer.current.uav,p->analyzer.previous.uav,p->analyzer.flags.uav};
    ID3D11DeviceContext_CSSetShaderResources(p->context,0,2,inputs);
    ID3D11DeviceContext_CSSetUnorderedAccessViews(p->context,0,3,outputs,NULL);
    ID3D11DeviceContext_CSSetShader(p->context,p->surface_shader,NULL,0);
    ID3D11DeviceContext_Dispatch(p->context,(w+63)/64,(h+63)/64,1);
    ID3D11DeviceContext_ClearState(p->context);
    D3D11_BOX box={.right=tiles*4,.bottom=1,.back=1};
    ID3D11DeviceContext_CopySubresourceRegion(p->context,(ID3D11Resource *)p->dirty_readback,0,0,0,0,(ID3D11Resource *)p->analyzer.flags.buffer,0,&box);
    TRY(ID3D11DeviceContext_Map(p->context,(ID3D11Resource *)p->dirty_readback,0,D3D11_MAP_READ,0,&mapped));
    memcpy(flags,mapped.pData,tiles*4);ID3D11DeviceContext_Unmap(p->context,(ID3D11Resource *)p->dirty_readback,0);
    bk_frame_analyzer_ready(&p->analyzer);
done:
    ID3D11DeviceContext_ClearState(p->context);
    if(locked){HRESULT released=IDXGIKeyedMutex_ReleaseSync(mutex,0);if(SUCCEEDED(hr))hr=released;}
    DROP(IDXGIKeyedMutex,mutex);DROP(ID3D11ShaderResourceView,view);DROP(ID3D11Texture2D,texture);
    if(FAILED(hr)&&!error[0])snprintf(error,capacity,"D3D11 surface prepare: 0x%08lx",(unsigned long)hr);
    free(values);
    return FAILED(hr)?-1:0;
}
int bk_d3d_progressive_surface_commit(bk_d3d_progressive *p,char *error,size_t capacity) {
    if(!p||!p->analyzer.prepared){snprintf(error,capacity,"no prepared GPU surface");return -1;}
    HRESULT hr=ID3D11Device_GetDeviceRemovedReason(p->device);
    if(FAILED(hr)){snprintf(error,capacity,"GPU surface commit: 0x%08lx",(unsigned long)hr);return -1;}
    return bk_frame_analyzer_commit(&p->analyzer);
}

#include "progressive_frame_windows.inc"
