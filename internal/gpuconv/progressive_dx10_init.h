#include "progressive_dx10_compact_init.h"
#include "progressive_dx10_sampling_init.h"

// DX10 compiles only comparison, reduction and prepared-pixel export shaders.
// Runtime SM4.1 compilation also remains available in precompiled SM5 builds.
static int dx10_initialize(bk_d3d_progressive *p,const char *source,size_t bytes,int reduce,char *error,size_t capacity) {
    if(p->dx10_vertex && p->reduce==reduce)return 0;
    HMODULE library=LoadLibraryExW(L"d3dcompiler_47.dll",NULL,LOAD_LIBRARY_SEARCH_SYSTEM32);
    progressive_compile compile=library?(progressive_compile)(void*)GetProcAddress(library,"D3DCompile"):NULL;
    if(!compile){if(library)FreeLibrary(library);snprintf(error,capacity,"SM4.1 requires system D3DCompiler_47");return -1;}
    HRESULT hr=S_OK;
    p->dx10_valid=0;
    for(unsigned s=0;s<3&&SUCCEEDED(hr);s++) {
        const char *entry=s?"reduceDirty":"fullscreen",*profile=s?"ps_4_1":"vs_4_1";
        D3D_SHADER_MACRO macros[]={{"BK_DX10","1"},
            {"BK_DX10_REDUCTION_LOG2",s==2?"1":BK_DX10_REDUCTION_LOG2==2?"2":"1"},{NULL,NULL}};
        ID3DBlob *code=NULL,*messages=NULL;
        hr=compile(source,bytes,"anykvm-remotefx-preprocessing",macros,NULL,entry,profile,
            D3DCOMPILE_OPTIMIZATION_LEVEL3|D3DCOMPILE_ENABLE_STRICTNESS,0,&code,&messages);
        if(FAILED(hr))bk_shader_compile_error(error,capacity,"SM4.1 preprocessing",entry,hr,
            messages?(char*)ID3D10Blob_GetBufferPointer(messages):NULL,messages?ID3D10Blob_GetBufferSize(messages):0);
        else if(!s) {
            DROP(ID3D11VertexShader,p->dx10_vertex);
            hr=ID3D11Device_CreateVertexShader(p->device,ID3D10Blob_GetBufferPointer(code),ID3D10Blob_GetBufferSize(code),NULL,&p->dx10_vertex);
        }else {
            ID3D11PixelShader **shader=s==2?&p->dx10_reduce_final:&p->dx10_reduce_shader;
            DROP(ID3D11PixelShader,*shader);
            hr=ID3D11Device_CreatePixelShader(p->device,ID3D10Blob_GetBufferPointer(code),ID3D10Blob_GetBufferSize(code),NULL,shader);
        }
        DROP(ID3D10Blob,code);DROP(ID3D10Blob,messages);
    }
    if(SUCCEEDED(hr))hr=dx10_sampling_initialize(p,compile,source,bytes,error,capacity);
    if(SUCCEEDED(hr))hr=dx10_compact_initialize(p,compile,source,bytes,error,capacity);
    FreeLibrary(library);p->reduce=reduce;
    if(FAILED(hr)&&!error[0])snprintf(error,capacity,"SM4.1 preprocessing initialization: 0x%08lx",(unsigned long)hr);
    return FAILED(hr)?-1:0;
}
