//go:build windows && cgo

#define COBJMACROS
#include "progressive_windows.h"
#include "progressive_layout.h"
#include <windows.h>
#include <d3d11.h>
#include "shared_texture_d3d.h"
#include <d3dcompiler.h>
#include <dxgi1_2.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include "frame_analyzer_d3d.h"
#include "shader_diagnostics.h"
#include "progressive_sampling.h"
#include "progressive_dx10_sampling.h"

#define DROP(type,x) do { if (x) { type##_Release(x); (x)=NULL; } } while (0)
#define TRY(call) do { hr=(call); if (FAILED(hr)) goto done; } while (0)
#ifndef BK_DX10_REDUCTION_LOG2
#define BK_DX10_REDUCTION_LOG2 1
#endif
#ifndef BK_DX10_COMPARE_LOG2
#define BK_DX10_COMPARE_LOG2 1
#endif
#if BK_DX10_COMPARE_LOG2 < 0 || BK_DX10_COMPARE_LOG2 > 2
#error Unsupported DX10 comparison block size
#endif
#if BK_DX10_REDUCTION_LOG2 != 1 && BK_DX10_REDUCTION_LOG2 != 2
#error Unsupported DX10 tile reduction size
#endif
typedef bk_d3d_buffer progressive_buffer;
typedef struct {
    ID3D11Texture2D *texture;
    ID3D11ShaderResourceView *view;
    ID3D11RenderTargetView *targets[3];
} dx10_compact_target;
static void dx10_compact_target_free(dx10_compact_target *t) {
    for(unsigned c=0;c<3;c++)DROP(ID3D11RenderTargetView,t->targets[c]);
    DROP(ID3D11ShaderResourceView,t->view);DROP(ID3D11Texture2D,t->texture);
}
struct bk_d3d_progressive {
    ID3D11Device *device;
    ID3D11DeviceContext *context;
    ID3D11ComputeShader *stages[11], *variants[4][11];
    int native_float,reduce;
    ID3D11SamplerState *mirror_sampler,*zero_sampler;
    ID3D11ComputeShader *direct_frame_shader;
    progressive_buffer coefficients;
    ID3D11ComputeShader *retained_frame[2],*retained_export[2];
    ID3D11ComputeShader *surface_shader, *frame_shaders[6],*rectangle_frame[2],*rectangle_surface;
    bk_frame_analyzer analyzer;
    bk_d3d_frame_job *frame_spares;
    progressive_buffer surface_parameters;
    ID3D11Buffer *dirty_readback;
    UINT dirty_readback_bytes;
#if BK_DX10_WAIT_PROFILE
    uint64_t dx10_release_profile[5];
#endif
    int dx10,dx10_preprocessing,dx10_export_ict,dx10_export_linear,dx10_mrt8_transpose;
    int dx10_metadata_gather;
    ID3D11PixelShader *dx10_prefix_gather;
    ID3D11PixelShader *dx10_prefix_shader[2],*dx10_compact_shader[BK_DX10_SAMPLING_VARIANTS][2];
    ID3D11VertexShader *dx10_compact_vertex;
    dx10_compact_target dx10_prefix[2],dx10_compact_export[2],dx10_tile_metadata,dx10_prior_metadata;
    uint32_t dx10_width,dx10_height;
    uint8_t *dx10_quality;
    uint32_t *dx10_prior_sources;
    int dx10_prior_policy; // 0 culled, 1 disabled, 2 fullscreen reference.
    ID3D11Texture2D *dx10_copy_hints;
    ID3D11ShaderResourceView *dx10_copy_hints_view;
    UINT dx10_copy_columns,dx10_copy_rows;
    ID3D11VertexShader *dx10_vertex;
    int dx10_valid;
    uint32_t dx10_quant,dx10_first,dx10_compare_tiles;
    ID3D11PixelShader *dx10_compare_shader[BK_DX10_SAMPLING_VARIANTS],*dx10_reduce_shader;
    ID3D11Texture2D *dx10_history[2],*dx10_dirty,*dx10_dirty_readback;
    ID3D11ShaderResourceView *dx10_history_views[2],*dx10_dirty_views[7];
    ID3D11RenderTargetView *dx10_history_targets[2],*dx10_dirty_targets[7];
    int dx10_immutable_input;
    uint32_t dx10_input_settings[16];
    uintptr_t dx10_previous_handle;
    ID3D11ShaderResourceView *dx10_previous_source;
    IDXGIKeyedMutex *dx10_previous_mutex;
    ID3D11PixelShader *dx10_compare_retained[BK_DX10_SAMPLING_VARIANTS];
    ID3D11PixelShader *dx10_compare_trusted[BK_DX10_SAMPLING_VARIANTS];
    ID3D11PixelShader *dx10_reduce_tile[BK_DX10_SAMPLING_VARIANTS];
    ID3D11SamplerState *dx10_dirty_sampler;
    ID3D11PixelShader *dx10_reduce_final,*dx10_compare_prior,*dx10_reduce_prior,*dx10_compare_prior_reference;
    ID3D11VertexShader *dx10_prior_vertex;
	ID3D11VertexShader *dx10_dirty_vertex,*dx10_prior_dirty_vertex,*dx10_rectangle_vertex;
	ID3D11Texture2D *dx10_comparison_ids;
	ID3D11ShaderResourceView *dx10_comparison_ids_view;
	UINT dx10_comparison_rows;
};
static void d3d_frame_pool_free(bk_d3d_progressive *p);
static void progressive_buffer_free(progressive_buffer *b) {bk_d3d_buffer_free(b);}

void bk_d3d_progressive_free(bk_d3d_progressive *p) {
    if (!p) return;
    free(p->dx10_quality);
    free(p->dx10_prior_sources);
    DROP(ID3D11ShaderResourceView,p->dx10_copy_hints_view);DROP(ID3D11Texture2D,p->dx10_copy_hints);
    for(unsigned i=0;i<2;i++) {
        DROP(ID3D11PixelShader,p->dx10_prefix_shader[i]);
        dx10_compact_target_free(&p->dx10_prefix[i]);dx10_compact_target_free(&p->dx10_compact_export[i]);
    }
    DROP(ID3D11PixelShader,p->dx10_prefix_gather);
    DROP(ID3D11VertexShader,p->dx10_compact_vertex);
    for(unsigned sample=0;sample<BK_DX10_SAMPLING_VARIANTS;sample++) {
        DROP(ID3D11PixelShader,p->dx10_compare_trusted[sample]);
        DROP(ID3D11PixelShader,p->dx10_compare_shader[sample]);DROP(ID3D11PixelShader,p->dx10_compare_retained[sample]);
        DROP(ID3D11PixelShader,p->dx10_reduce_tile[sample]);
        for(unsigned wide=0;wide<2;wide++)DROP(ID3D11PixelShader,p->dx10_compact_shader[sample][wide]);
    }
    DROP(ID3D11VertexShader,p->dx10_rectangle_vertex);
    DROP(ID3D11PixelShader,p->dx10_reduce_final);
    DROP(ID3D11SamplerState,p->dx10_dirty_sampler);
    DROP(ID3D11ShaderResourceView,p->dx10_previous_source);DROP(IDXGIKeyedMutex,p->dx10_previous_mutex);
    for(int i=0;i<2;i++){DROP(ID3D11RenderTargetView,p->dx10_history_targets[i]);DROP(ID3D11ShaderResourceView,p->dx10_history_views[i]);DROP(ID3D11Texture2D,p->dx10_history[i]);}
    for(int i=0;i<7;i++){DROP(ID3D11RenderTargetView,p->dx10_dirty_targets[i]);DROP(ID3D11ShaderResourceView,p->dx10_dirty_views[i]);}
    DROP(ID3D11Texture2D,p->dx10_dirty);DROP(ID3D11Texture2D,p->dx10_dirty_readback);
    dx10_compact_target_free(&p->dx10_tile_metadata);
    dx10_compact_target_free(&p->dx10_prior_metadata);
    DROP(ID3D11PixelShader,p->dx10_compare_prior);DROP(ID3D11PixelShader,p->dx10_reduce_prior);
    DROP(ID3D11VertexShader,p->dx10_prior_vertex);
	DROP(ID3D11VertexShader,p->dx10_dirty_vertex);DROP(ID3D11VertexShader,p->dx10_prior_dirty_vertex);
	DROP(ID3D11ShaderResourceView,p->dx10_comparison_ids_view);DROP(ID3D11Texture2D,p->dx10_comparison_ids);
    DROP(ID3D11PixelShader,p->dx10_compare_prior_reference);
    DROP(ID3D11PixelShader,p->dx10_reduce_shader);
    DROP(ID3D11VertexShader,p->dx10_vertex);
    if (p->context) ID3D11DeviceContext_ClearState(p->context);
    d3d_frame_pool_free(p);
    progressive_buffer_free(&p->coefficients);
    for (int i=0;i<11;i++) { DROP(ID3D11ComputeShader,p->stages[i]); for(int q=0;q<4;q++)DROP(ID3D11ComputeShader,p->variants[q][i]); }
    DROP(ID3D11SamplerState,p->mirror_sampler);DROP(ID3D11SamplerState,p->zero_sampler);DROP(ID3D11ComputeShader,p->direct_frame_shader);
    bk_frame_analyzer_free(p->device,&p->analyzer);progressive_buffer_free(&p->surface_parameters);
    DROP(ID3D11Buffer,p->dirty_readback);DROP(ID3D11ComputeShader,p->surface_shader);
    for(int i=0;i<6;i++)DROP(ID3D11ComputeShader,p->frame_shaders[i]);
    for(int i=0;i<2;i++){DROP(ID3D11ComputeShader,p->rectangle_frame[i]);DROP(ID3D11ComputeShader,p->retained_frame[i]);DROP(ID3D11ComputeShader,p->retained_export[i]);}
    DROP(ID3D11ComputeShader,p->rectangle_surface);
    DROP(ID3D11DeviceContext,p->context); DROP(ID3D11Device,p->device); free(p);
}
typedef HRESULT (WINAPI *progressive_compile)(LPCVOID,SIZE_T,LPCSTR,const D3D_SHADER_MACRO *,
    ID3DInclude *,LPCSTR,LPCSTR,UINT,UINT,ID3DBlob **,ID3DBlob **);
#include "progressive_dx10_init.h"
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
    for (UINT preference=0;preference<2&&!p->device;preference++)for (UINT i=0;;i++) {
        hr=IDXGIFactory1_EnumAdapters1(factory,i,&adapter);
        if(hr==DXGI_ERROR_NOT_FOUND)break;
        if(FAILED(hr))goto done;
        DXGI_ADAPTER_DESC1 desc; TRY(IDXGIAdapter1_GetDesc1(adapter,&desc));
        uint64_t adapter_luid=(uint64_t)(uint32_t)desc.AdapterLuid.LowPart|((uint64_t)(uint32_t)desc.AdapterLuid.HighPart<<32);
        if (!(desc.Flags&DXGI_ADAPTER_FLAG_SOFTWARE)&&(!exact||adapter_luid==luid)) {
            D3D_FEATURE_LEVEL requested=preference?D3D_FEATURE_LEVEL_10_1:D3D_FEATURE_LEVEL_11_0,selected;
            hr=D3D11CreateDevice((IDXGIAdapter *)adapter,D3D_DRIVER_TYPE_UNKNOWN,NULL,D3D11_CREATE_DEVICE_BGRA_SUPPORT,&requested,1,D3D11_SDK_VERSION,&p->device,&selected,&p->context);
            if (SUCCEEDED(hr)) {
                p->dx10=selected<D3D_FEATURE_LEVEL_11_0;
                break;
            }
        }
        DROP(IDXGIAdapter1,adapter);
    }
    if(!p->device)goto done;
    if(!bytes){
        if(p->dx10){p->dx10_preprocessing=1;p->dx10_export_linear=7;hr=S_OK;}
        goto done;
    }
    if(p->dx10) {
        snprintf(error,capacity,"DX10 RemoteFX supports GPU preprocessing only; pure GPU encoding requires FL11_0");
        hr=E_NOINTERFACE;
        goto done;
    }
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
    if(p->dx10)return dx10_initialize(p,source,bytes,reduce,error,capacity);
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
    if(p&&p->dx10)return 0;
    if(!p||p->surface_shader||!source||!bytes)return -1;
    const char *entries[]={"main","framePlan","idlePlan","selectTiles","exportTiles","exportPlanarTiles","exportICT8Tiles"};
    HRESULT hr=S_OK;
    HMODULE library=NULL;
#ifndef BK_PROGRESSIVE_PRECOMPILED
    library=LoadLibraryExW(L"d3dcompiler_47.dll",NULL,LOAD_LIBRARY_SEARCH_SYSTEM32);
    if(!library){snprintf(error,capacity,"D3DCompiler unavailable");return -1;}
    progressive_compile compile=(progressive_compile)(void *)GetProcAddress(library,"D3DCompile");
#endif
    for(int i=0;i<11;i++) {
        if(i==10&&p->stages[0])continue;
        if(!p->native_float && (i==6||i==8))continue;
        ID3D11ComputeShader **shader=i==10?&p->frame_shaders[5]:i==9?&p->rectangle_surface:i>=7?&p->rectangle_frame[i-7]:i==6?&p->direct_frame_shader:i?&p->frame_shaders[i-1]:&p->surface_shader;
        const char *entry=i==10?entries[6]:i==9?"mainRectangle":i>=7?"framePlanRectangle":i==6?"framePlan":entries[i];
#ifdef BK_PROGRESSIVE_PRECOMPILED
        char key[128];if(i==10)snprintf(key,sizeof(key),"exportICT8Tiles");else if(i==9)snprintf(key,sizeof(key),"%srect_main",p->native_float?"float_":"");else if(i>=7)snprintf(key,sizeof(key),"%srect_framePlan",i==8?"float_direct_":p->native_float?"float_":"");else snprintf(key,sizeof(key),!p->native_float?"%s":i==6?"float_direct_%s":"float_%s",entry);
        hr=progressive_load_precompiled(p->device,1,key,shader,error,capacity);
#else
        ID3DBlob *code=NULL,*messages=NULL;hr=E_NOINTERFACE;
        D3D_SHADER_MACRO macros[]={{"BK_FRAME_FLOAT_PIXELS",p->native_float?"1":"0"},{"BK_SAMPLE_DIRECT",(i==6||i==8)?"1":"0"},{"BK_FRAME_RECTANGLE",i>=7?"1":"0"},{"BK_FRAME_FULLSCREEN",i>=7?"0":"1"},{NULL,NULL}};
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
    // Immutable BGRA snapshots use no materialized pixel history. Keep the
    // direct comparison and the two export formats in fixed shader variants.
    for(unsigned r=0;r<4&&!p->stages[0]&&SUCCEEDED(hr);r++) {
        const char *entry=r==0?"framePlan":r==1?"framePlanRectangle":r==2?"exportTiles":"exportICT8Tiles";
        ID3D11ComputeShader **shader=r<2?&p->retained_frame[r]:&p->retained_export[r-2];
#ifdef BK_PROGRESSIVE_PRECOMPILED
        char key[96];snprintf(key,sizeof(key),r==1?"retained_rect_framePlan":"retained_%s",entry);
        hr=progressive_load_precompiled(p->device,1,key,shader,error,capacity);
#else
        D3D_SHADER_MACRO macros[]={{"BK_FRAME_RETAINED","1"},{"BK_SAMPLE_DIRECT","1"},{"BK_FRAME_RECTANGLE",r==1?"1":"0"},{"BK_FRAME_FULLSCREEN","0"},{NULL,NULL}};
        ID3DBlob *code=NULL,*messages=NULL;
        hr=compile(source,bytes,"anykvm-retained-preprocessing",macros,NULL,entry,"cs_5_0",D3DCOMPILE_OPTIMIZATION_LEVEL3|D3DCOMPILE_ENABLE_STRICTNESS,0,&code,&messages);
        if(FAILED(hr))bk_shader_compile_error(error,capacity,"retained surface",entry,hr,messages?(const char*)ID3D10Blob_GetBufferPointer(messages):NULL,messages?ID3D10Blob_GetBufferSize(messages):0);
        else hr=ID3D11Device_CreateComputeShader(p->device,ID3D10Blob_GetBufferPointer(code),ID3D10Blob_GetBufferSize(code),NULL,shader);
        DROP(ID3D10Blob,code);DROP(ID3D10Blob,messages);
#endif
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
    int locked=0;ID3D11Buffer *rectangle_origin=NULL;D3D11_MAPPED_SUBRESOURCE mapped;
    uint32_t *values=malloc(words*4);if(!values)return -1;memcpy(values,parameters,words*4);UINT w=values[4],h=values[5],tiles=((w+63)/64)*((h+63)/64);
    TRY(bk_d3d_open_shared(p->device,handle,&IID_ID3D11Texture2D,(void **)&texture));
    D3D11_TEXTURE2D_DESC desc;ID3D11Texture2D_GetDesc(texture,&desc);
    if(desc.Width!=values[0]||desc.Height!=values[1]||desc.ArraySize!=1||desc.SampleDesc.Count!=1||
       (desc.Format!=DXGI_FORMAT_B8G8R8A8_UNORM&&desc.Format!=DXGI_FORMAT_R8G8B8A8_UNORM)){
        snprintf(error,capacity,"GPU snapshot geometry or format mismatch");hr=E_INVALIDARG;goto done;
    }
    TRY(ID3D11Texture2D_QueryInterface(texture,&IID_IDXGIKeyedMutex,(void **)&mutex));
    TRY(ID3D11Device_CreateShaderResourceView(p->device,(ID3D11Resource *)texture,NULL,&view));
    int reset=0;
    if(bk_frame_surface_prepare(p->device,&p->analyzer,values,0,BK_FRAME_SEPARATE|(p->native_float?BK_FRAME_FLOAT_PIXELS:0),tiles*4,&reset,error,capacity)) {hr=E_FAIL;goto done;}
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
    int sparse=(values[11]&2)&&!values[10];
    int rectangles=(values[11]&32)&&!values[10];
 if(sparse||rectangles) {
 ID3D11DeviceContext_CopyResource(p->context,(ID3D11Resource*)p->analyzer.current.buffer,(ID3D11Resource*)p->analyzer.previous.buffer);
 ID3D11DeviceContext_ClearUnorderedAccessViewUint(p->context,p->analyzer.flags.uav,(UINT[4]){0});
 }
 ID3D11ShaderResourceView *inputs[]={view,p->surface_parameters.srv};
    ID3D11UnorderedAccessView *outputs[]={p->analyzer.current.uav,p->analyzer.previous.uav,p->analyzer.flags.uav};
    ID3D11DeviceContext_CSSetShaderResources(p->context,0,2,inputs);
    ID3D11DeviceContext_CSSetUnorderedAccessViews(p->context,0,3,outputs,NULL);
    ID3D11DeviceContext_CSSetShader(p->context,p->surface_shader,NULL,0);
    uint32_t comparisons=bk_progressive_surface_comparisons(values);
 if(rectangles) {
    D3D11_BUFFER_DESC desc={.ByteWidth=16,.Usage=D3D11_USAGE_DEFAULT,.BindFlags=D3D11_BIND_CONSTANT_BUFFER};TRY(ID3D11Device_CreateBuffer(p->device,&desc,NULL,&rectangle_origin));
    ID3D11DeviceContext_CSSetShader(p->context,p->rectangle_surface,NULL,0);ID3D11DeviceContext_CSSetConstantBuffers(p->context,1,1,&rectangle_origin);
    uint32_t base=bk_progressive_surface_hint_base(values);
    for(uint32_t i=0;i<values[base];i++) {const uint32_t *r=values+base+1+i*4;uint32_t origin[4]={r[0]/64,r[1]/64,0,0};
      uint32_t nx=(r[2]+63)/64-origin[0],ny=(r[3]+63)/64-origin[1];if(!nx||!ny)continue;
      ID3D11DeviceContext_UpdateSubresource(p->context,(ID3D11Resource*)rectangle_origin,0,NULL,origin,0,0);ID3D11DeviceContext_Dispatch(p->context,nx,ny,1);
    }
 } else if(comparisons)ID3D11DeviceContext_Dispatch(p->context,sparse?comparisons:(w+63)/64,sparse?1:(h+63)/64,1);
    ID3D11DeviceContext_ClearState(p->context);
    D3D11_BOX box={.right=tiles*4,.bottom=1,.back=1};
    ID3D11DeviceContext_CopySubresourceRegion(p->context,(ID3D11Resource *)p->dirty_readback,0,0,0,0,(ID3D11Resource *)p->analyzer.flags.buffer,0,&box);
    TRY(ID3D11DeviceContext_Map(p->context,(ID3D11Resource *)p->dirty_readback,0,D3D11_MAP_READ,0,&mapped));
    memcpy(flags,mapped.pData,tiles*4);ID3D11DeviceContext_Unmap(p->context,(ID3D11Resource *)p->dirty_readback,0);
    bk_frame_analyzer_ready(&p->analyzer);
done:
    ID3D11DeviceContext_ClearState(p->context);
    if(locked){HRESULT released=IDXGIKeyedMutex_ReleaseSync(mutex,0);if(SUCCEEDED(hr))hr=released;}
    DROP(ID3D11Buffer,rectangle_origin);DROP(IDXGIKeyedMutex,mutex);DROP(ID3D11ShaderResourceView,view);DROP(ID3D11Texture2D,texture);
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

int bk_d3d_progressive_dx10(bk_d3d_progressive *p){return p&&p->dx10;}
int bk_d3d_progressive_metadata_gather(bk_d3d_progressive *p){return p&&p->dx10_vertex?p->dx10_metadata_gather:-1;}
unsigned bk_d3d_progressive_tile_limit(const bk_d3d_progressive *p){
    return p&&p->dx10_preprocessing&&p->dx10_export_ict==3?
        BK_DX10_MRT8_WIDE_TILE_LIMIT:512u;
}
int bk_d3d_progressive_export_mrt8(bk_d3d_progressive *p){
    if(!p||!p->dx10_preprocessing||!p->dx10_export_linear||p->dx10_vertex)return -1;
    p->dx10_export_ict=3;
    p->dx10_export_linear=5;
    return 0;
}
int bk_d3d_progressive_export_mrt8_transposed(bk_d3d_progressive *p){
    if(bk_d3d_progressive_export_mrt8(p))return -1;
    p->dx10_mrt8_transpose=1;return 0;
}
int bk_d3d_progressive_export_linear(bk_d3d_progressive *p,int adaptive){
    if(!p||!p->dx10_preprocessing||p->dx10_vertex)return -1;
    if(adaptive<0||adaptive>6)return -1;
    p->dx10_export_linear=1+adaptive;return 0;
}
void bk_d3d_progressive_immutable_input(bk_d3d_progressive *p){if(p&&!p->dx10_immutable_input){p->dx10_immutable_input=1;p->dx10_valid=0;p->dx10_compare_tiles=0;}}
void bk_d3d_progressive_prior_policy(bk_d3d_progressive *p,int policy){if(p)p->dx10_prior_policy=policy;}

// Return the actual device adapter so the first shared texture does not rebuild
// an already matching device and recompile all downlevel shader variants.
uint64_t bk_d3d_progressive_adapter(bk_d3d_progressive *p) {
    IDXGIDevice *device=NULL; IDXGIAdapter *adapter=NULL; DXGI_ADAPTER_DESC desc;
    uint64_t luid=0;
    if(SUCCEEDED(ID3D11Device_QueryInterface(p->device,&IID_IDXGIDevice,(void**)&device)) &&
       SUCCEEDED(IDXGIDevice_GetAdapter(device,&adapter)) && SUCCEEDED(IDXGIAdapter_GetDesc(adapter,&desc)))
        luid=(uint64_t)(uint32_t)desc.AdapterLuid.LowPart|((uint64_t)(uint32_t)desc.AdapterLuid.HighPart<<32);
    if(adapter)IDXGIAdapter_Release(adapter); if(device)IDXGIDevice_Release(device);
    return luid;
}
