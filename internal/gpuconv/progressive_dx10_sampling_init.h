// Keep exact Load and matrix-driven linear sampling in separate binaries.
static HRESULT dx10_sampling_initialize(bk_d3d_progressive *p,progressive_compile compile,
    const char *source,size_t bytes,char *error,size_t capacity) {
    for(unsigned sample=0;sample<BK_DX10_SAMPLING_VARIANTS;sample++)for(unsigned retained=0;retained<7u;retained++) {
        if(sample!=0 && retained>=3 && retained<=5)continue;
        const char *entry=retained==6?"compareRetained":retained==5?"comparePriorReference":retained==4?"reducePrior":retained==3?"comparePrior":retained==2?"reduceTile":retained?"compareRetained":"compareTile";
        D3D_SHADER_MACRO macros[]={{"BK_DX10","1"},{"BK_DX10_SAMPLE_DIRECT",sample==0?"1":"0"},
            {"BK_DX10_COMPARE_DIRECT",sample==0?"1":"0"},
            {"BK_DX10_TRUST_COPY",retained==6?"1":"0"},
            {"BK_DX10_COMPARE_LOG2",BK_DX10_COMPARE_LOG2==2?"2":BK_DX10_COMPARE_LOG2==1?"1":"0"},{NULL,NULL}};
        ID3DBlob *code=NULL,*messages=NULL;
        HRESULT hr=compile(source,bytes,"anykvm-remotefx-sampling",macros,NULL,entry,"ps_4_1",
            D3DCOMPILE_OPTIMIZATION_LEVEL3|D3DCOMPILE_ENABLE_STRICTNESS,0,&code,&messages);
        if(FAILED(hr))bk_shader_compile_error(error,capacity,"SM4.1 sampling",entry,hr,
            messages?(char*)ID3D10Blob_GetBufferPointer(messages):NULL,messages?ID3D10Blob_GetBufferSize(messages):0);
        else {
            ID3D11PixelShader **shader=retained==6?&p->dx10_compare_trusted[sample]:retained==5?&p->dx10_compare_prior_reference:retained==4?&p->dx10_reduce_prior:retained==3?&p->dx10_compare_prior:retained==2?&p->dx10_reduce_tile[sample]:retained?&p->dx10_compare_retained[sample]:&p->dx10_compare_shader[sample];
            DROP(ID3D11PixelShader,*shader);
            hr=ID3D11Device_CreatePixelShader(p->device,ID3D10Blob_GetBufferPointer(code),ID3D10Blob_GetBufferSize(code),NULL,shader);
        }
        DROP(ID3D10Blob,code);DROP(ID3D10Blob,messages);
        if(FAILED(hr))return hr;
    }
    for(unsigned vertex=0;vertex<4;vertex++) {
    const char *entry=vertex==3?"rectangleVertex":vertex==0?"priorVertex":vertex==1?"dirtyVertex":"priorDirtyVertex";
    ID3DBlob *code=NULL,*messages=NULL;
    D3D_SHADER_MACRO vertex_macros[]={{"BK_DX10","1"},{NULL,NULL}};
    HRESULT hr=compile(source,bytes,"anykvm-remotefx-prior",vertex_macros,NULL,entry,"vs_4_1",
        D3DCOMPILE_OPTIMIZATION_LEVEL3|D3DCOMPILE_ENABLE_STRICTNESS,0,&code,&messages);
    if(FAILED(hr))bk_shader_compile_error(error,capacity,"SM4.1 prior",entry,hr,
        messages?(char*)ID3D10Blob_GetBufferPointer(messages):NULL,messages?ID3D10Blob_GetBufferSize(messages):0);
    else {
        ID3D11VertexShader **shader=vertex==3?&p->dx10_rectangle_vertex:vertex==0?&p->dx10_prior_vertex:vertex==1?&p->dx10_dirty_vertex:&p->dx10_prior_dirty_vertex;
        DROP(ID3D11VertexShader,*shader);
        hr=ID3D11Device_CreateVertexShader(p->device,ID3D10Blob_GetBufferPointer(code),ID3D10Blob_GetBufferSize(code),NULL,shader);
    }
    DROP(ID3D10Blob,code);DROP(ID3D10Blob,messages);if(FAILED(hr))return hr;
    }
    return S_OK;
}
