#include "progressive_dx10_metadata_probe.h"

// Compile format/layout choices once. Export PS instructions contain no
// per-pixel format dispatch and read no CPU-produced selected-Tile list.
static UINT dx10_compact_narrow_limit(const bk_d3d_progressive *p);
static HRESULT dx10_compact_initialize(bk_d3d_progressive *p,progressive_compile compile,
    const char *source,size_t bytes,char *error,size_t capacity) {
    char limit[16];UINT value=dx10_compact_narrow_limit(p);
    snprintf(limit,sizeof(limit),"%u",value);
    for(unsigned sample=0;sample<BK_DX10_SAMPLING_VARIANTS;sample++)for(unsigned s=0;s<6;s++) {
        if(sample&&(s<3||s==5))continue;
        if(p->dx10_export_ict==3&&s==3)continue;
        const char *entry=s==5?"prefixRow":s==0?"prefixRow":s==1?"prefixTile":s==2?"compactVertex":p->dx10_export_ict==3?"compactMRT8":"compactBGRA";
        D3D_SHADER_MACRO macros[]={{"BK_DX10","1"},{"BK_DX10_EXPORT_LINEAR",s==3?"0":"1"},
            {"BK_DX10_SAMPLE_DIRECT",sample==0?"1":"0"},
            {"BK_DX10_METADATA_GATHER",s==5?"1":"0"},
            {"BK_DX10_COMPACT_WIDE_ROWS",p->dx10_export_linear>=4?"2":"1"},
            {"BK_DX10_COMPACT_SINGLE_TRIANGLE",p->dx10_export_linear==5||p->dx10_export_linear==7?"1":"0"},
            {"BK_DX10_MRT8_TRANSPOSE",p->dx10_mrt8_transpose?"1":"0"},
            {"BK_DX10_COMPACT_NARROW_LIMIT",limit},{"BK_DX10_COMPACT_TILE_ROWS",p->dx10_export_ict==3?"16":"64"},{NULL,NULL}};
        ID3DBlob *code=NULL,*messages=NULL;
        HRESULT hr=compile(source,bytes,"anykvm-remotefx-compact",macros,NULL,entry,s==2?"vs_4_1":"ps_4_1",
            D3DCOMPILE_OPTIMIZATION_LEVEL3|D3DCOMPILE_ENABLE_STRICTNESS,0,&code,&messages);
        if(FAILED(hr))bk_shader_compile_error(error,capacity,"SM4.1 compact",entry,hr,
            messages?(char*)ID3D10Blob_GetBufferPointer(messages):NULL,messages?ID3D10Blob_GetBufferSize(messages):0);
        else if(s==2) {
            DROP(ID3D11VertexShader,p->dx10_compact_vertex);
            hr=ID3D11Device_CreateVertexShader(p->device,ID3D10Blob_GetBufferPointer(code),ID3D10Blob_GetBufferSize(code),NULL,&p->dx10_compact_vertex);
        }else {
            ID3D11PixelShader **shader=s==5?&p->dx10_prefix_gather:s<2?&p->dx10_prefix_shader[s]:&p->dx10_compact_shader[sample][s-3];
            DROP(ID3D11PixelShader,*shader);
            hr=ID3D11Device_CreatePixelShader(p->device,ID3D10Blob_GetBufferPointer(code),ID3D10Blob_GetBufferSize(code),NULL,shader);
        }
        DROP(ID3D10Blob,code);DROP(ID3D10Blob,messages);
        if(FAILED(hr)){if(s==5){DROP(ID3D11PixelShader,p->dx10_prefix_gather);if(error&&capacity)error[0]=0;continue;}return hr;}
    }
    p->dx10_metadata_gather=p->dx10_prefix_gather&&dx10_metadata_gather_probe(p->device,p->context,p->dx10_vertex,p->dx10_prefix_gather);
    fprintf(stderr,"gpuconv: DX10 tile_result=ARGB-in-RGBA8 result_channel=R compaction=%s validation=initialization-GPU-readback\n",p->dx10_metadata_gather?"Gather":"Load.r");
    return S_OK;
}
