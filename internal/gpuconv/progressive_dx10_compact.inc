// Metadata and render targets are stream-owned and reused in submission order.
// Each frame still owns its exact-sized staging texture until CPU release.
static UINT dx10_compact_narrow_limit(const bk_d3d_progressive *p) {
    if(p->dx10_export_ict==3)return 0;
    if(p->dx10_export_linear==1||p->dx10_export_linear==4||p->dx10_export_linear==5)return 0;
    if(p->dx10_export_linear==3)return 128;
    return BK_DX10_BGRA_NARROW_LIMIT;
}
static HRESULT dx10_compact_target_reserve(bk_d3d_progressive *p,dx10_compact_target *t,
    UINT width,UINT height,UINT planes,DXGI_FORMAT format,int sampled) {
    if(t->texture) {
        D3D11_TEXTURE2D_DESC old;ID3D11Texture2D_GetDesc(t->texture,&old);
        if(old.Width==width&&old.Height==height&&old.ArraySize==planes&&old.Format==format)return S_OK;
        dx10_compact_target_free(t);
    }
    HRESULT hr=S_OK;
    D3D11_TEXTURE2D_DESC d={.Width=width,.Height=height,.MipLevels=1,.ArraySize=planes,
        .Format=format,.SampleDesc.Count=1,.Usage=D3D11_USAGE_DEFAULT,
        .BindFlags=D3D11_BIND_RENDER_TARGET|(sampled?D3D11_BIND_SHADER_RESOURCE:0)};
    TRY(ID3D11Device_CreateTexture2D(p->device,&d,NULL,&t->texture));
    if(sampled)TRY(ID3D11Device_CreateShaderResourceView(p->device,(ID3D11Resource*)t->texture,NULL,&t->view));
    for(UINT c=0;c<planes;c++) {
        D3D11_RENDER_TARGET_VIEW_DESC v={.Format=format,.ViewDimension=planes==1?D3D11_RTV_DIMENSION_TEXTURE2D:D3D11_RTV_DIMENSION_TEXTURE2DARRAY};
        if(planes>1){v.Texture2DArray.FirstArraySlice=c;v.Texture2DArray.ArraySize=1;}
        TRY(ID3D11Device_CreateRenderTargetView(p->device,(ID3D11Resource*)t->texture,&v,&t->targets[c]));
    }
done:
    if(FAILED(hr))dx10_compact_target_free(t);
    return hr;
}
static HRESULT dx10_compact_preexport(bk_d3d_progressive *p,bk_d3d_frame_job *j,const uint32_t *settings) {
    HRESULT hr=S_OK;UINT n=settings[0],columns=n<32?n:32,rows=(n+columns-1)/columns;
    UINT limit=dx10_compact_narrow_limit(p),tile_rows=p->dx10_export_ict==3?16:64;
    UINT planes=p->dx10_export_ict==3?3:1;
    if(planes==3&&n>bk_d3d_progressive_tile_limit(p))return E_INVALIDARG;
    j->dx10_compact_limit=limit;
    if(n<=limit&&p->dx10_compact_export[1].texture)dx10_compact_target_free(&p->dx10_compact_export[1]);
    for(UINT i=0;i<2;i++)TRY(dx10_compact_target_reserve(p,&p->dx10_prefix[i],columns,rows,1,DXGI_FORMAT_R32_UINT,1));
    D3D11_VIEWPORT viewport={.Width=(float)columns,.Height=(float)rows,.MinDepth=0,.MaxDepth=1};
    dx10_profile_begin(p,j,1);
    for(UINT i=0;i<2;i++) {
        ID3D11DeviceContext_IASetPrimitiveTopology(p->context,D3D11_PRIMITIVE_TOPOLOGY_TRIANGLELIST);
        ID3D11DeviceContext_VSSetShader(p->context,p->dx10_vertex,NULL,0);
        ID3D11DeviceContext_PSSetShader(p->context,(!i&&p->dx10_metadata_gather)?p->dx10_prefix_gather:p->dx10_prefix_shader[i],NULL,0);
        if(i)ID3D11DeviceContext_PSSetShaderResources(p->context,6,1,&p->dx10_prefix[0].view);
        else {ID3D11DeviceContext_PSSetSamplers(p->context,0,1,&p->dx10_dirty_sampler);ID3D11ShaderResourceView *metadata=j->dx10_has_prior?p->dx10_prior_metadata.view:p->dx10_tile_metadata.view;ID3D11DeviceContext_PSSetShaderResources(p->context,8,1,&metadata);}
        ID3D11DeviceContext_OMSetRenderTargets(p->context,1,&p->dx10_prefix[i].targets[0],NULL);
        ID3D11DeviceContext_RSSetViewports(p->context,1,&viewport);
        ID3D11DeviceContext_Draw(p->context,3,0);ID3D11DeviceContext_ClearState(p->context);
    }
    dx10_profile_end(p,j,1);
    // MRT8 uses a fixed layout per stream. BGRA selects its layout on the GPU.
    // Inactive draws and unchanged Tiles are clipped in the VS.
    dx10_profile_begin(p,j,2);
    for(UINT wide=0;wide<2;wide++) {
        if((!wide&&!limit)||(wide&&n<=limit))continue;
        UINT wide_rows=p->dx10_export_linear>=4?2:1;
        UINT width=wide?64*tile_rows/wide_rows:64,height=wide?n*wide_rows:(n<limit?n:limit)*tile_rows;
        TRY(dx10_compact_target_reserve(p,&p->dx10_compact_export[wide],width,height,planes,
            planes==3?DXGI_FORMAT_R8G8B8A8_UNORM:DXGI_FORMAT_R32_UINT,0));
        uint32_t config[16];memcpy(config,settings,64);config[4]=!wide;config[5]=width;config[6]=height;
        ID3D11DeviceContext_UpdateSubresource(p->context,(ID3D11Resource*)j->matrix,0,NULL,config,0,0);
        ID3D11DeviceContext_IASetPrimitiveTopology(p->context,D3D11_PRIMITIVE_TOPOLOGY_TRIANGLELIST);
        ID3D11DeviceContext_VSSetShader(p->context,p->dx10_compact_vertex,NULL,0);
        ID3D11DeviceContext_VSSetConstantBuffers(p->context,0,1,&j->matrix);
        ID3D11DeviceContext_VSSetShaderResources(p->context,6,1,&p->dx10_prefix[1].view);
        ID3D11DeviceContext_PSSetShader(p->context,p->dx10_compact_shader[j->dx10_sampling_variant][wide],NULL,0);
        ID3D11DeviceContext_PSSetConstantBuffers(p->context,0,1,&j->matrix);
        if(j->dx10_sampling_variant) {
            ID3D11DeviceContext_PSSetConstantBuffers(p->context,1,1,&j->sampling_matrix);
            ID3D11DeviceContext_PSSetSamplers(p->context,0,1,&p->dx10_dirty_sampler);
        }
        ID3D11DeviceContext_PSSetShaderResources(p->context,3,1,&j->source);
        ID3D11DeviceContext_OMSetRenderTargets(p->context,planes,p->dx10_compact_export[wide].targets,NULL);
        viewport.Width=(float)width;viewport.Height=(float)height;
        ID3D11DeviceContext_RSSetViewports(p->context,1,&viewport);
        UINT vertices=wide&&(p->dx10_export_linear==5||p->dx10_export_linear==7)?3:6;
        ID3D11DeviceContext_Draw(p->context,n*vertices,0);ID3D11DeviceContext_ClearState(p->context);
    }
    dx10_profile_end(p,j,2);
    j->dx10_compact_submitted=1;
done:
    ID3D11DeviceContext_ClearState(p->context);return hr;
}
static int dx10_compact_copy(bk_d3d_progressive *p,bk_d3d_frame_job *j,char *error,size_t capacity) {
    UINT count=j->output.passes[0].count,limit=j->dx10_compact_limit;
    UINT tile_rows=p->dx10_export_ict==3?16:64,wide=count>limit,planes=p->dx10_export_ict==3?3:1;
    ID3D11Texture2D *source=p->dx10_compact_export[wide].texture;
    D3D11_TEXTURE2D_DESC d;ID3D11Texture2D_GetDesc(source,&d);
    d.Height=count*(wide?(p->dx10_export_linear>=4?2:1):tile_rows);d.Usage=D3D11_USAGE_STAGING;d.BindFlags=0;d.CPUAccessFlags=D3D11_CPU_ACCESS_READ;
    HRESULT hr;DX10_WAIT(j,STAGING_CREATE,hr=ID3D11Device_CreateTexture2D(p->device,&d,NULL,&j->dx10_export_readback));
    if(FAILED(hr)){snprintf(error,capacity,"SM4.1 compact staging: 0x%08lx",(unsigned long)hr);return -1;}
    D3D11_BOX box={.right=d.Width,.bottom=d.Height,.back=1};
    dx10_profile_begin(p,j,3);
    for(UINT c=0;c<planes;c++)DX10_WAIT(j,COPY_ENQUEUE,ID3D11DeviceContext_CopySubresourceRegion(p->context,
        (ID3D11Resource*)j->dx10_export_readback,c,0,0,0,(ID3D11Resource*)source,c,&box));
    dx10_profile_end(p,j,3);
    j->dx10_export_row_bytes=d.Width*4;j->dx10_export_rows=d.Height;
    j->output.pixel_copy_calls+=planes;
    j->output.readback_bytes+=(uint64_t)d.Width*d.Height*4*planes;return 0;
}
