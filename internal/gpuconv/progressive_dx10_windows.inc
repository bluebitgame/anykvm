#include "dx10_tile_result.h"
// FL10_1 preprocessing: compare/compact/ICT on the GPU; CPU owns DWT and entropy.
static uint64_t dx10_now_ns(void) {
    LARGE_INTEGER t,f;QueryPerformanceCounter(&t);QueryPerformanceFrequency(&f);
    return (uint64_t)t.QuadPart/f.QuadPart*1000000000u+(uint64_t)t.QuadPart%f.QuadPart*1000000000u/f.QuadPart;
}
static HRESULT dx10_texture(bk_d3d_progressive *p,UINT w,UINT h,DXGI_FORMAT format,ID3D11Texture2D **texture,ID3D11ShaderResourceView **view,ID3D11RenderTargetView **target) {
    D3D11_TEXTURE2D_DESC d={.Width=w,.Height=h,.MipLevels=1,.ArraySize=1,.Format=format,.SampleDesc.Count=1,.Usage=D3D11_USAGE_DEFAULT,.BindFlags=D3D11_BIND_SHADER_RESOURCE|D3D11_BIND_RENDER_TARGET};
    HRESULT hr=ID3D11Device_CreateTexture2D(p->device,&d,NULL,texture);
    if(SUCCEEDED(hr))hr=ID3D11Device_CreateShaderResourceView(p->device,(ID3D11Resource*)*texture,NULL,view);
    if(SUCCEEDED(hr)&&target)hr=ID3D11Device_CreateRenderTargetView(p->device,(ID3D11Resource*)*texture,NULL,target);
    return hr;
}
#include "progressive_dx10_profile.inc"
#include "progressive_dx10_compact.inc"

static HRESULT dx10_comparison_list(bk_d3d_progressive *p,bk_d3d_frame_job *j) {
    UINT count=j->output.comparison_actual,rows=(count+31)/32;
    if(!count)return S_OK;
    if(p->dx10_comparison_rows!=rows) {
        DROP(ID3D11ShaderResourceView,p->dx10_comparison_ids_view);DROP(ID3D11Texture2D,p->dx10_comparison_ids);
        p->dx10_comparison_rows=0;
        HRESULT hr=dx10_texture(p,32,rows,DXGI_FORMAT_R32_UINT,&p->dx10_comparison_ids,&p->dx10_comparison_ids_view,NULL);
        if(FAILED(hr))return hr;p->dx10_comparison_rows=rows;
    }
    uint32_t *ids=calloc(rows*32,sizeof(uint32_t));if(!ids)return E_OUTOFMEMORY;
    memcpy(ids,j->comparison_ids,count*sizeof(uint32_t));
    ID3D11DeviceContext_UpdateSubresource(p->context,(ID3D11Resource*)p->dx10_comparison_ids,0,NULL,ids,32*4,0);
    free(ids);return S_OK;
}

static void dx10_comparison_geometry(bk_d3d_progressive *p,bk_d3d_frame_job *j) {
    ID3D11DeviceContext_VSSetShader(p->context,j->dx10_rectangle_mode?p->dx10_rectangle_vertex:j->comparison_ids?p->dx10_dirty_vertex:p->dx10_vertex,NULL,0);
    ID3D11DeviceContext_VSSetConstantBuffers(p->context,0,1,&j->matrix);
    ID3D11ShaderResourceView *ids=j->comparison_ids?p->dx10_comparison_ids_view:NULL;
    ID3D11DeviceContext_VSSetShaderResources(p->context,9,1,&ids);
    ID3D11DeviceContext_VSSetConstantBuffers(p->context,2,1,&j->dx10_dirty_range);
}
static void dx10_comparison_draw(bk_d3d_progressive *p,bk_d3d_frame_job *j) {
    if(j->dx10_rectangle_mode) {
        for(uint32_t i=0;i<j->dx10_dirty_count;i++) {
            const uint32_t *r=j->dx10_dirty_rectangles+i*4;
            uint32_t range[4]={r[0]/64,r[1]/64,(r[2]+63)/64,(r[3]+63)/64};
            uint32_t count=(range[2]-range[0])*(range[3]-range[1]);
            if(!count)continue;
            ID3D11DeviceContext_UpdateSubresource(p->context,(ID3D11Resource*)j->dx10_dirty_range,0,NULL,range,0,0);
            ID3D11DeviceContext_Draw(p->context,count*6,0);
        }
        return;
    }
    ID3D11DeviceContext_Draw(p->context,j->comparison_ids?j->output.comparison_actual*6:3,0);
}

// Keep changed/nonuniform bits in R8 throughout the full 2x2 reduction. The
// final pass also exports one exact BGR/action word per Tile for CPU SolidFill.
static HRESULT dx10_compare(bk_d3d_progressive *p,bk_d3d_frame_job *j,uintptr_t handle,uint32_t *config,uint8_t *changed) {
    HRESULT hr=S_OK;int previous_locked=0;
    int preexport=p->dx10_preprocessing;
    UINT n=config[0],columns=n<32?n:32,rows=(n+columns-1)/columns;
    UINT first_mip=p->dx10_immutable_input?BK_DX10_COMPARE_LOG2:0;
    if(!p->dx10_dirty_sampler){
        D3D11_SAMPLER_DESC d={.Filter=D3D11_FILTER_MIN_MAG_LINEAR_MIP_POINT,.AddressU=D3D11_TEXTURE_ADDRESS_CLAMP,.AddressV=D3D11_TEXTURE_ADDRESS_CLAMP,.AddressW=D3D11_TEXTURE_ADDRESS_CLAMP,.MaxLOD=D3D11_FLOAT32_MAX};
        TRY(ID3D11Device_CreateSamplerState(p->device,&d,&p->dx10_dirty_sampler));
    }
    if(p->dx10_compare_tiles!=n) {
        p->dx10_compare_tiles=0;p->dx10_valid=0;
        for(int i=0;i<2;i++){DROP(ID3D11RenderTargetView,p->dx10_history_targets[i]);DROP(ID3D11ShaderResourceView,p->dx10_history_views[i]);DROP(ID3D11Texture2D,p->dx10_history[i]);}
        for(int i=0;i<7;i++){DROP(ID3D11RenderTargetView,p->dx10_dirty_targets[i]);DROP(ID3D11ShaderResourceView,p->dx10_dirty_views[i]);}
        DROP(ID3D11Texture2D,p->dx10_dirty);DROP(ID3D11Texture2D,p->dx10_dirty_readback);
        if(!p->dx10_immutable_input)for(int i=0;i<2;i++)TRY(dx10_texture(p,columns*64,rows*64,DXGI_FORMAT_R32_UINT,&p->dx10_history[i],&p->dx10_history_views[i],&p->dx10_history_targets[i]));
        D3D11_TEXTURE2D_DESC d={.Width=columns*(64>>first_mip),.Height=rows*(64>>first_mip),.MipLevels=6-first_mip,.ArraySize=1,.Format=DXGI_FORMAT_R8_UNORM,.SampleDesc.Count=1,.Usage=D3D11_USAGE_DEFAULT,.BindFlags=D3D11_BIND_SHADER_RESOURCE|D3D11_BIND_RENDER_TARGET};
        TRY(ID3D11Device_CreateTexture2D(p->device,&d,NULL,&p->dx10_dirty));
        for(UINT i=first_mip;i<6;i++){
            D3D11_SHADER_RESOURCE_VIEW_DESC srv={.Format=d.Format,.ViewDimension=D3D11_SRV_DIMENSION_TEXTURE2D};srv.Texture2D.MostDetailedMip=i-first_mip;srv.Texture2D.MipLevels=1;
            D3D11_RENDER_TARGET_VIEW_DESC rtv={.Format=d.Format,.ViewDimension=D3D11_RTV_DIMENSION_TEXTURE2D};rtv.Texture2D.MipSlice=i-first_mip;
            TRY(ID3D11Device_CreateShaderResourceView(p->device,(ID3D11Resource*)p->dx10_dirty,&srv,&p->dx10_dirty_views[i]));
            TRY(ID3D11Device_CreateRenderTargetView(p->device,(ID3D11Resource*)p->dx10_dirty,&rtv,&p->dx10_dirty_targets[i]));
        }
        TRY(dx10_compact_target_reserve(p,&p->dx10_tile_metadata,columns,rows,1,DXGI_FORMAT_R8G8B8A8_UNORM,1));
        d.Width=columns;d.Height=rows;d.MipLevels=1;d.Format=DXGI_FORMAT_R8G8B8A8_UNORM;d.Usage=D3D11_USAGE_STAGING;d.BindFlags=0;d.CPUAccessFlags=D3D11_CPU_ACCESS_READ;
        TRY(ID3D11Device_CreateTexture2D(p->device,&d,NULL,&p->dx10_dirty_readback));
        p->dx10_compare_tiles=n;
    }
    if(!j->matrix){D3D11_BUFFER_DESC d={.ByteWidth=64,.Usage=D3D11_USAGE_DEFAULT,.BindFlags=D3D11_BIND_CONSTANT_BUFFER};TRY(ID3D11Device_CreateBuffer(p->device,&d,NULL,&j->matrix));}
    config[4]=columns;
    if(j->comparison_ids || j->dx10_rectangle_mode) {
        if(j->comparison_ids)TRY(dx10_comparison_list(p,j));
        // Every skipped tile must publish None, including after an earlier
        // dirty/Fill/Copy frame. Clear only compact metadata, not source images.
        const FLOAT zero[4]={0};
        for(UINT i=first_mip;i<7;i++)ID3D11DeviceContext_ClearRenderTargetView(p->context,p->dx10_dirty_targets[i],zero);
        ID3D11DeviceContext_ClearRenderTargetView(p->context,p->dx10_tile_metadata.targets[0],zero);
        if(!p->dx10_immutable_input)ID3D11DeviceContext_CopyResource(p->context,(ID3D11Resource*)p->dx10_history[1],(ID3D11Resource*)p->dx10_history[0]);
    }
    if(p->dx10_immutable_input&&p->dx10_previous_mutex&&p->dx10_previous_handle!=handle){
        DX10_WAIT(j,PREVIOUS_ACQUIRE,hr=IDXGIKeyedMutex_AcquireSync(p->dx10_previous_mutex,0,1000));if(hr!=S_OK){hr=E_FAIL;goto done;}previous_locked=1;
    }
    dx10_profile_begin(p,j,0);
    ID3D11DeviceContext_UpdateSubresource(p->context,(ID3D11Resource*)j->matrix,0,NULL,config,0,0);
    ID3D11DeviceContext_IASetPrimitiveTopology(p->context,D3D11_PRIMITIVE_TOPOLOGY_TRIANGLELIST);
    dx10_comparison_geometry(p,j);
    unsigned sample=j->dx10_sampling_variant;
    ID3D11DeviceContext_PSSetShader(p->context,p->dx10_immutable_input?((j->dx10_trust_copy)?p->dx10_compare_trusted[sample]:p->dx10_compare_retained[sample]):p->dx10_compare_shader[sample],NULL,0);
    ID3D11DeviceContext_PSSetConstantBuffers(p->context,0,1,&j->matrix);
    if(sample) {
        ID3D11DeviceContext_PSSetConstantBuffers(p->context,1,1,&j->sampling_matrix);
        ID3D11DeviceContext_PSSetSamplers(p->context,0,1,&p->dx10_dirty_sampler);
    }
    ID3D11DeviceContext_PSSetShaderResources(p->context,3,1,&j->source);
    ID3D11DeviceContext_PSSetShaderResources(p->context,7,1,&p->dx10_copy_hints_view);
    if(p->dx10_immutable_input){
        ID3D11DeviceContext_PSSetShaderResources(p->context,5,1,&p->dx10_previous_source);
        ID3D11DeviceContext_OMSetRenderTargets(p->context,1,&p->dx10_dirty_targets[first_mip],NULL);
    }else{
        ID3D11DeviceContext_PSSetShaderResources(p->context,4,1,&p->dx10_history_views[0]);
        ID3D11RenderTargetView *targets[]={p->dx10_history_targets[1],p->dx10_dirty_targets[0]};
        ID3D11DeviceContext_OMSetRenderTargets(p->context,2,targets,NULL);
    }
    D3D11_VIEWPORT viewport={.Width=(float)(columns*(64>>first_mip)),.Height=(float)(rows*(64>>first_mip)),.MinDepth=0,.MaxDepth=1};
    ID3D11DeviceContext_RSSetViewports(p->context,1,&viewport);dx10_comparison_draw(p,j);
    ID3D11ShaderResourceView *empty=NULL;
    ID3D11DeviceContext_PSSetShaderResources(p->context,4,1,&empty);
    ID3D11DeviceContext_PSSetShader(p->context,p->dx10_reduce_shader,NULL,0);
    ID3D11DeviceContext_PSSetSamplers(p->context,0,1,&p->dx10_dirty_sampler);
    for(UINT i=first_mip;i<6;){
        // The metadata MRT pass always consumes the final 2x2 footprint.
        UINT previous=i,step=i==5?1:5-i<BK_DX10_REDUCTION_LOG2?5-i:BK_DX10_REDUCTION_LOG2;i+=step;
        ID3D11DeviceContext_PSSetShader(p->context,i==6?p->dx10_reduce_tile[sample]:step==1?p->dx10_reduce_final:p->dx10_reduce_shader,NULL,0);
        ID3D11DeviceContext_PSSetShaderResources(p->context,0,1,&empty);
        ID3D11RenderTargetView *targets[]={p->dx10_dirty_targets[i],p->dx10_tile_metadata.targets[0]};
        ID3D11DeviceContext_OMSetRenderTargets(p->context,1,i==6?targets+1:targets,NULL);
        ID3D11DeviceContext_PSSetShaderResources(p->context,0,1,&p->dx10_dirty_views[previous]);
        viewport.Width=(float)(columns*(64>>i));viewport.Height=(float)(rows*(64>>i));
        ID3D11DeviceContext_RSSetViewports(p->context,1,&viewport);dx10_comparison_draw(p,j);
    }
    ID3D11Texture2D *metadata_texture=p->dx10_tile_metadata.texture;
    dx10_profile_mark(p,j,2);
    if(j->dx10_has_prior) {
        // Keep current comparison unchanged. Gate prior image reads entirely
        // on the GPU and merge before the one existing metadata readback.
        TRY(dx10_compact_target_reserve(p,&p->dx10_prior_metadata,columns,rows,1,DXGI_FORMAT_R8G8B8A8_UNORM,1));
        if(j->comparison_ids)ID3D11DeviceContext_ClearRenderTargetView(p->context,p->dx10_prior_metadata.targets[0],(float[4]){0});
        ID3D11DeviceContext_ClearState(p->context);
        ID3D11DeviceContext_IASetPrimitiveTopology(p->context,D3D11_PRIMITIVE_TOPOLOGY_TRIANGLELIST);
        ID3D11DeviceContext_VSSetShader(p->context,p->dx10_prior_policy==2?(j->comparison_ids?p->dx10_dirty_vertex:p->dx10_vertex):(j->comparison_ids?p->dx10_prior_dirty_vertex:p->dx10_prior_vertex),NULL,0);
        ID3D11DeviceContext_VSSetConstantBuffers(p->context,0,1,&j->matrix);
        ID3D11ShaderResourceView *comparison_ids=j->comparison_ids?p->dx10_comparison_ids_view:NULL;
        ID3D11DeviceContext_VSSetShaderResources(p->context,9,1,&comparison_ids);
        ID3D11DeviceContext_VSSetShaderResources(p->context,7,1,&p->dx10_copy_hints_view);
        ID3D11DeviceContext_VSSetShaderResources(p->context,8,1,&p->dx10_tile_metadata.view);
        ID3D11DeviceContext_PSSetShader(p->context,p->dx10_prior_policy==2?p->dx10_compare_prior_reference:p->dx10_compare_prior,NULL,0);
        ID3D11DeviceContext_PSSetConstantBuffers(p->context,0,1,&j->matrix);
        ID3D11DeviceContext_PSSetShaderResources(p->context,3,1,&j->source);
        ID3D11DeviceContext_PSSetShaderResources(p->context,5,1,&p->dx10_previous_source);
        ID3D11DeviceContext_PSSetShaderResources(p->context,7,1,&p->dx10_copy_hints_view);
        ID3D11DeviceContext_PSSetShaderResources(p->context,8,1,&p->dx10_tile_metadata.view);
        ID3D11DeviceContext_OMSetRenderTargets(p->context,1,&p->dx10_dirty_targets[first_mip],NULL);
        viewport.Width=(float)(columns*(64>>first_mip));viewport.Height=(float)(rows*(64>>first_mip));
        // The first pass wrote every R8 pixel using only bits 0 and 2. Clipped
        // tiles are ineligible by metadata/source map, not by an execution bit.
        ID3D11DeviceContext_RSSetViewports(p->context,1,&viewport);ID3D11DeviceContext_Draw(p->context,j->comparison_ids?j->output.comparison_actual*6:p->dx10_prior_policy==2?3:n*6,0);
        dx10_comparison_geometry(p,j);
        ID3D11DeviceContext_VSSetShaderResources(p->context,7,1,&empty);
        ID3D11DeviceContext_VSSetShaderResources(p->context,8,1,&empty);
        ID3D11DeviceContext_PSSetSamplers(p->context,0,1,&p->dx10_dirty_sampler);
        for(UINT i=first_mip;i<6;) {
            UINT previous=i,step=i==5?1:5-i<BK_DX10_REDUCTION_LOG2?5-i:BK_DX10_REDUCTION_LOG2;i+=step;
            ID3D11DeviceContext_PSSetShader(p->context,i==6?p->dx10_reduce_prior:step==1?p->dx10_reduce_final:p->dx10_reduce_shader,NULL,0);
            ID3D11DeviceContext_PSSetShaderResources(p->context,0,1,&empty);
            ID3D11RenderTargetView *targets[]={p->dx10_dirty_targets[i],p->dx10_prior_metadata.targets[0]};
            ID3D11DeviceContext_OMSetRenderTargets(p->context,i==6?2:1,targets,NULL);
            ID3D11DeviceContext_PSSetShaderResources(p->context,0,1,&p->dx10_dirty_views[previous]);
            viewport.Width=(float)(columns*(64>>i));viewport.Height=(float)(rows*(64>>i));
            ID3D11DeviceContext_RSSetViewports(p->context,1,&viewport);dx10_comparison_draw(p,j);
        }
        metadata_texture=p->dx10_prior_metadata.texture;
    }
    dx10_profile_mark(p,j,3);
    ID3D11DeviceContext_ClearState(p->context);
    ID3D11DeviceContext_CopySubresourceRegion(p->context,(ID3D11Resource*)p->dx10_dirty_readback,0,0,0,0,(ID3D11Resource*)metadata_texture,0,NULL);
    dx10_profile_end(p,j,0);
    if(preexport) {
        D3D11_QUERY_DESC event={.Query=D3D11_QUERY_EVENT};
        TRY(ID3D11Device_CreateQuery(p->device,&event,&j->dx10_metadata_event));
        ID3D11DeviceContext_End(p->context,(ID3D11Asynchronous*)j->dx10_metadata_event);
        // Keep the metadata checkpoint in its own submitted batch. Downlevel
        // drivers may otherwise signal an event only at the end of the batch.
        DX10_WAIT(j,META_FLUSH,ID3D11DeviceContext_Flush(p->context));
    }
    D3D11_MAPPED_SUBRESOURCE mapped;
    uint64_t readback_start=dx10_now_ns();
    if(preexport) {
        // Blocking Map on this downlevel driver drains later queued PS work.
        // Fence only the earlier flag copy and never request an implicit wait.
        DX10_WAIT(j,EXPORT_FLUSH,ID3D11DeviceContext_Flush(p->context));
        ULONGLONG deadline=GetTickCount64()+30000;
        for(;;) {
            DX10_WAIT(j,META_GETDATA,hr=ID3D11DeviceContext_GetData(p->context,(ID3D11Asynchronous*)j->dx10_metadata_event,NULL,0,D3D11_ASYNC_GETDATA_DONOTFLUSH));
            if(hr==S_FALSE)DX10_WAIT_COUNT(j,META_PENDING_COUNT);
            if(FAILED(hr))goto done;
            if(hr==S_OK) {
                DX10_WAIT(j,META_MAP,hr=ID3D11DeviceContext_Map(p->context,(ID3D11Resource*)p->dx10_dirty_readback,0,D3D11_MAP_READ,D3D11_MAP_FLAG_DO_NOT_WAIT,&mapped));
                if(hr==DXGI_ERROR_WAS_STILL_DRAWING)DX10_WAIT_COUNT(j,META_MAP_BUSY_COUNT);
                if(SUCCEEDED(hr))break;
                if(hr!=DXGI_ERROR_WAS_STILL_DRAWING)goto done;
            }
            if(GetTickCount64()>=deadline){hr=HRESULT_FROM_WIN32(WAIT_TIMEOUT);goto done;}
            DX10_WAIT(j,META_YIELD,SwitchToThread());
        }
    }else TRY(ID3D11DeviceContext_Map(p->context,(ID3D11Resource*)p->dx10_dirty_readback,0,D3D11_MAP_READ,0,&mapped));
    UINT export_tiles=0;
    for(UINT i=0;i<n;i++) {
        const uint32_t *row=(const uint32_t*)((const uint8_t*)mapped.pData+(i/columns)*mapped.RowPitch);
        uint32_t metadata=row[i%columns],alpha=bk_dx10_result_flags(metadata);
        UINT action=(alpha&64u)?1u:(alpha&32u)?3u:(alpha&16u)?2u:0u;
        UINT audit=alpha&15u,cols=(config[2]+63)/64;
        UINT dx=i%cols*64,dy=i/cols*64,slots=columns*rows;
        uint32_t *maps=j->dx10_copy_candidates;
        int primaryMoved=maps&&((maps[i*2]&0x3fffffffu)!=dx||maps[i*2+1]!=dy);
        if(action==1 && primaryMoved)action=4;
        int secondValid=j->dx10_has_prior&&maps&&maps[(slots+i)*2]!=UINT32_MAX;
        int secondMoved=secondValid&&(maps[(slots+i)*2]!=dx||maps[(slots+i)*2+1]!=dy);
        int nonSolid=action!=3&&(audit&4u)!=0;
        int secondRan=nonSolid&&(audit&1u)&&secondValid;
        if(nonSolid) {
            j->output.pass_non_solid[0]++;
            j->output.pass_success[0]+=(audit&1u)==0;
            if(secondRan){j->output.pass_non_solid[1]++;j->output.pass_success[1]+=(audit&2u)==0;}
            if(j->dx10_explicit_second) {
                j->output.dual_pass_non_solid[0]++;j->output.dual_pass_success[0]+=(audit&1u)==0;
                if(secondRan){j->output.dual_pass_non_solid[1]++;j->output.dual_pass_success[1]+=(audit&2u)==0;}
            }
            if(primaryMoved||secondMoved){j->output.motion_non_solid++;j->output.motion_unchanged+=action==0;}
        }
        if(j->output.plan[n+3+i]==0x01000000u && action==0)action=1;
        changed[i]=action==3?2:action==2?3:(action==1||action==4)?1:0;
        export_tiles+=changed[i]==1;
        if(changed[i]==2){j->output.plan[i]=1;j->output.plan[n+3+i]=bk_dx10_result_fill_bgr(metadata);}
        if(changed[i]==3) {
            j->output.plan[i]=2;
            if(alpha&128u){j->output.plan[n+3+i]=0x08000000u;if(j->output.comparison_actual)j->output.comparison_actual--;if(j->output.comparison_candidates)j->output.comparison_candidates--;}
            if(audit&1u) {
                UINT at=(slots+i)*2;
                maps[i*2]=maps[at];maps[i*2+1]=maps[at+1];
                j->output.copy_previous_hits++;
            }
        }
        if(secondRan&&secondMoved)j->output.copy_previous_attempts++;
        if(action==4)j->output.plan[n+3+i]=0x02000000u;
        if(changed[i]==1&&nonSolid&&(audit&8u)==0) {
            j->output.plan[n+3+i]|=BK_PROGRESSIVE_FIRST_GRAY;
            j->output.gray_first++;
        }
    }
    ID3D11DeviceContext_Unmap(p->context,(ID3D11Resource*)p->dx10_dirty_readback,0);
    j->output.copy_sources=j->dx10_copy_candidates;j->dx10_copy_candidates=NULL;
    j->output.compare_map_ns=dx10_now_ns()-readback_start;
    j->output.readback_ns+=j->output.compare_map_ns;
    j->output.readback_bytes+=(uint64_t)columns*rows*4;
    // Complete the metadata checkpoint before submitting later codec draws.
    // FL10 drivers may defer an event until all later work in its batch drains.
    if(preexport&&export_tiles) {
        uint64_t export_start=dx10_now_ns();
        DX10_WAIT(j,PREEXPORT,hr=dx10_compact_preexport(p,j,config));if(FAILED(hr))goto done;
        j->output.export_submit_ns+=dx10_now_ns()-export_start;
    }
    dx10_profile_collect(p,j);
done:
    if(previous_locked){HRESULT released;DX10_WAIT(j,PREVIOUS_RELEASE,released=IDXGIKeyedMutex_ReleaseSync(p->dx10_previous_mutex,0));if(SUCCEEDED(hr))hr=released;}
    ID3D11DeviceContext_ClearState(p->context);return hr;
}
static HRESULT dx10_map_mrt8(bk_d3d_progressive *p,bk_d3d_frame_job *j) {
    uint64_t start=dx10_now_ns();HRESULT hr;
    for(UINT c=0;c<3;c++) {
        DX10_WAIT(j,MAP0+c,hr=ID3D11DeviceContext_Map(p->context,(ID3D11Resource*)j->dx10_export_readback,c,D3D11_MAP_READ,D3D11_MAP_FLAG_DO_NOT_WAIT,&j->dx10_mrt_planes[c]));
        DX10_WAIT_COUNT(j,MAP_COUNT);if(hr==DXGI_ERROR_WAS_STILL_DRAWING)DX10_WAIT_COUNT(j,MAP_BUSY_COUNT);
        if(FAILED(hr)) {
            for(UINT k=0;k<c;k++)ID3D11DeviceContext_Unmap(p->context,(ID3D11Resource*)j->dx10_export_readback,k);
            j->dx10_mrt_mapped=0;
            return hr==DXGI_ERROR_WAS_STILL_DRAWING?S_FALSE:hr;
        }
        j->dx10_mrt_mapped|=1u<<c;
    }
    bk_progressive_frame_pass *r=&j->output.passes[0];
#if BK_DX10_WAIT_PROFILE
    uint64_t descriptor_start=dx10_now_ns();
#endif
    r->bytes=r->count*sizeof(bk_ict8_planes);r->packed=calloc(r->count,sizeof(bk_ict8_planes));
    if(!r->packed)return E_OUTOFMEMORY;
    UINT rows=4096/j->dx10_export_row_bytes;
    bk_ict8_planes *planes=(bk_ict8_planes*)r->packed;
    for(UINT i=0;i<r->count;i++) {
        planes[i].rows=rows;r->lengths[i*6]=sizeof(bk_ict8_planes);
        for(UINT c=0;c<3;c++) {
            planes[i].pitch[c]=j->dx10_mrt_planes[c].RowPitch;
            planes[i].plane[c]=(const uint8_t*)j->dx10_mrt_planes[c].pData+(size_t)i*rows*planes[i].pitch[c];
        }
    }
#if BK_DX10_WAIT_PROFILE
    j->output.profile_wait[BK_WAIT_PLANE_DESCRIPTORS]+=dx10_now_ns()-descriptor_start;
#endif
    // Keep all slices mapped until GPU-frame release, after CPU worker release.
    j->output.readback_ns+=dx10_now_ns()-start;return S_OK;
}
static int dx10_copy_export(bk_d3d_progressive *p,bk_d3d_frame_job *j,unsigned pass,char *error,size_t capacity) {
    bk_progressive_frame_pass *r=&j->output.passes[pass];
    r->lengths=calloc((size_t)r->count*6,4);
    if(!r->lengths)return -1;
    if(pass)return 0; // Refinement uses retained CPU coefficients, not pixels.
    if(!j->dx10_compact_submitted){snprintf(error,capacity,"missing GPU Tile preexport");return -1;}
    return dx10_compact_copy(p,j,error,capacity);
}
static int dx10_finish_submit(bk_d3d_progressive *p,bk_d3d_frame_job *j,char *error,size_t capacity) {
    if(!j->output.passes[0].count&&!j->output.passes[1].count&&!j->output.passes[2].count&&!j->output.passes[3].count) {
        // The metadata checkpoint is complete and no effective pixels remain.
        // No codec work follows it, so an empty frame needs no new event.
        if(j->locked){HRESULT hr;DX10_WAIT(j,KEY_RELEASE,hr=IDXGIKeyedMutex_ReleaseSync(j->mutex,0));if(FAILED(hr)){snprintf(error,capacity,"SM4.1 empty-frame unlock: 0x%08lx",(unsigned long)hr);return -1;}j->locked=0;}
        j->phase=2;return 0;
    }
    D3D11_QUERY_DESC query={.Query=D3D11_QUERY_EVENT};HRESULT hr;DX10_WAIT(j,EVENT_CREATE,hr=ID3D11Device_CreateQuery(p->device,&query,&j->event));
    if(FAILED(hr)){snprintf(error,capacity,"SM4.1 event: 0x%08lx",(unsigned long)hr);return -1;}
    ID3D11DeviceContext_End(p->context,(ID3D11Asynchronous*)j->event);
    // MRT8 preprocessing may already be submitted by keyed-mutex release or the
    // next metadata checkpoint. Flush only if its first completion probe is
    // still pending; the poller guarantees progress even with one frame.
    if(!p->dx10_preprocessing||p->dx10_export_ict!=3) {
        DX10_WAIT(j,EVENT_FLUSH,ID3D11DeviceContext_Flush(p->context));
        j->dx10_event_flushed=1;
    }
    j->deadline=GetTickCount64()+30000;return 0;
}
static int dx10_frame_submit(bk_d3d_progressive *p,uintptr_t handle,const uint8_t *pixels,size_t bytes,
    const uint32_t *parameters,size_t words,uint32_t quant,uint32_t budget,uint32_t first,
    bk_d3d_frame_job **out,char *error,size_t capacity) {
    if(!p||!out)return -1;
    *out=NULL;int fresh=handle||pixels;HRESULT hr=S_OK;uint32_t admitted_budget=budget;
    if(quant<6||quant>15||(first!=25&&first!=50&&first!=100)||budget>16384||
       (fresh&&!bk_progressive_surface_moves_validate(parameters,words))||
       (!fresh&&(!p->dx10_width||!p->dx10_quality))) {snprintf(error,capacity,"invalid SM4.1 frame input");return -1;}
    uint32_t w=fresh?parameters[4]:p->dx10_width,h=fresh?parameters[5]:p->dx10_height,n=((w+63)/64)*((h+63)/64);
    UINT tile_limit=bk_d3d_progressive_tile_limit(p);
    if(n>tile_limit){snprintf(error,capacity,"SM4.1 frame exceeds %u tiles",tile_limit);return -2;}
    if(!fresh&&(!p->dx10_valid||p->dx10_quant!=quant||p->dx10_first!=first)){snprintf(error,capacity,"SM4.1 options require a new input frame");return -1;}
    int reset=!p->dx10_valid||p->dx10_width!=w||p->dx10_height!=h||p->dx10_quant!=quant||p->dx10_first!=first||(fresh&&parameters[10]);
    uint8_t changed[BK_DX10_MRT8_WIDE_TILE_LIMIT]={0};
    bk_d3d_frame_job *j=calloc(1,sizeof(*j));if(!j)return -1;j->dx10=1;j->tiles=n;
    j->output.tiles=n;j->output.ict=p->dx10_preprocessing&&p->dx10_export_ict==3?(p->dx10_mrt8_transpose?5:4):0;j->output.plan=calloc(n*2+3,4);if(!j->output.plan){hr=E_OUTOFMEMORY;goto done;}
    uint8_t *quality=malloc(n);if(!quality){hr=E_OUTOFMEMORY;goto done;}
    if(reset)memset(quality,0,n);else memcpy(quality,p->dx10_quality,n);
    uint32_t config[16]={n,quant,w,h,0,0,0,handle?2u:1u};
    if(fresh){memcpy(config+8,parameters,8);config[10]=parameters[3];memcpy(config+12,parameters+6,16);}
    if(fresh) {
        j->dx10_sampling_variant=dx10_sampling_variant(config);
        if(j->dx10_sampling_variant) {
            float rows[8];bk_progressive_sample_matrix(rows,parameters);
            D3D11_BUFFER_DESC d={.ByteWidth=sizeof(rows),.Usage=D3D11_USAGE_DEFAULT,.BindFlags=D3D11_BIND_CONSTANT_BUFFER};
            D3D11_SUBRESOURCE_DATA initial={.pSysMem=rows};
            hr=ID3D11Device_CreateBuffer(p->device,&d,&initial,&j->sampling_matrix);
            if(FAILED(hr)){free(quality);goto done;}
        }
    }
    if(fresh&&p->dx10_immutable_input&&(memcmp(config+8,p->dx10_input_settings+8,12)||memcmp(config+12,p->dx10_input_settings+12,16)))reset=1;
    config[11]=(uint32_t)reset;
    j->output.comparison_total=fresh?n:0;
    j->output.comparison_candidates=j->output.comparison_actual=fresh?(reset?n:bk_progressive_surface_comparisons(parameters)):0;
    if(fresh&&!reset&&(parameters[11]&2)&&j->output.comparison_actual<n)
        j->comparison_ids=parameters+bk_progressive_surface_hint_base(parameters)+1;
    if(fresh&&!reset&&(parameters[11]&32)) {
        UINT base=bk_progressive_surface_hint_base(parameters),count=parameters[base];
        j->dx10_rectangle_mode=1;j->dx10_dirty_count=count;
        if(count){j->dx10_dirty_rectangles=malloc((size_t)count*16);if(!j->dx10_dirty_rectangles){free(quality);hr=E_OUTOFMEMORY;goto done;}
            memcpy(j->dx10_dirty_rectangles,parameters+base+1,(size_t)count*16);}
        D3D11_BUFFER_DESC desc={.ByteWidth=16,.Usage=D3D11_USAGE_DEFAULT,.BindFlags=D3D11_BIND_CONSTANT_BUFFER};
        hr=ID3D11Device_CreateBuffer(p->device,&desc,NULL,&j->dx10_dirty_range);
        if(FAILED(hr)){free(quality);goto done;}
    }
    // History means the nominal per-tile displacement from the previous fresh
    // submission, not the previous image's pixels or a refinement-only job.
    if(fresh&&(reset||j->dx10_sampling_variant||(parameters[11]&8))){
        free(p->dx10_prior_sources);p->dx10_prior_sources=NULL;
    }
    j->dx10_explicit_second=fresh&&!reset&&(parameters[11]&16)!=0;
    j->dx10_trust_copy=fresh&&!reset&&(parameters[11]&4)!=0;
    if(fresh&&!reset&&p->dx10_immutable_input&&!j->dx10_sampling_variant&&
       (parameters[11]&1)&&words>=12+(size_t)n*2) {
        UINT columns=n<32?n:32,rows=(n+columns-1)/columns,slots=columns*rows;
        uint32_t *hints=malloc((size_t)slots*16);
        if(!hints){free(quality);hr=E_OUTOFMEMORY;goto done;}
        memset(hints,255,(size_t)slots*16);
        j->dx10_copy_candidates=hints;
        UINT cols=(w+63)/64,accepted=0;
        for(UINT i=0;i<n;i++) {
            UINT dx=i%cols*64,dy=i/cols*64;
            hints[i*2]=hints[(slots+i)*2]=dx;
            hints[i*2+1]=hints[(slots+i)*2+1]=dy;
            if(w<64||h<64||dx>w-64||dy>h-64){hints[(slots+i)*2]=hints[(slots+i)*2+1]=UINT32_MAX;continue;}
            for(UINT candidate=0;candidate<2;candidate++) {
                UINT x=parameters[12+i*2],y=parameters[13+i*2];
                if(candidate) {
                    if(parameters[11]&16){UINT base=bk_progressive_surface_second_base(parameters);x=parameters[base+i*2];y=parameters[base+i*2+1];}
                    else if(p->dx10_prior_policy!=1&&p->dx10_prior_sources){x=p->dx10_prior_sources[i*2];y=p->dx10_prior_sources[i*2+1];}
                    else {x=dx;y=dy;}
                }
                if(x>w-64||y>h-64){x=dx;y=dy;}
                int complete=1;
                if(!j->dx10_trust_copy && (x!=dx||y!=dy)) {
                    for(UINT yy=y/64;yy<=(y+63)/64;yy++)for(UINT xx=x/64;xx<=(x+63)/64;xx++)
                        if((first==25 && p->dx10_quality[yy*cols+xx]<75) ||
                           (p->dx10_quality[yy*cols+xx]!=25 && p->dx10_quality[yy*cols+xx]!=50 && p->dx10_quality[yy*cols+xx]!=75 && p->dx10_quality[yy*cols+xx]!=100))complete=0;
                }
                if(complete){UINT at=(candidate*slots+i)*2;hints[at]=x;hints[at+1]=y;accepted+=(x!=dx||y!=dy);}
                else if(!candidate){hints[i*2]=dx|0x40000000u;hints[i*2+1]=dy;accepted++;j->output.plan[n+3+i]=0x01000000u;}
            }
            // A zero secondary displacement detects unchanged translated tiles.
            // Do not repeat an identical address, and allow only two comparisons.
            if(((parameters[11]&8)&&!(parameters[11]&16)) || p->dx10_prior_policy==1 || (hints[i*2]==hints[(slots+i)*2]&&hints[i*2+1]==hints[(slots+i)*2+1])) {
                hints[(slots+i)*2]=hints[(slots+i)*2+1]=UINT32_MAX;
            }else j->dx10_has_prior=1;
        }
        if(accepted) {
            // Both grids share the existing checkpoint; no second GPU readback.
            if(!p->dx10_copy_hints || p->dx10_copy_columns!=columns || p->dx10_copy_rows!=rows*2) {
                DROP(ID3D11ShaderResourceView,p->dx10_copy_hints_view);DROP(ID3D11Texture2D,p->dx10_copy_hints);
                D3D11_TEXTURE2D_DESC d={.Width=columns,.Height=rows*2,.MipLevels=1,.ArraySize=1,.Format=DXGI_FORMAT_R32G32_UINT,.SampleDesc.Count=1,.Usage=D3D11_USAGE_DEFAULT,.BindFlags=D3D11_BIND_SHADER_RESOURCE};
                hr=ID3D11Device_CreateTexture2D(p->device,&d,NULL,&p->dx10_copy_hints);
                if(SUCCEEDED(hr))hr=ID3D11Device_CreateShaderResourceView(p->device,(ID3D11Resource*)p->dx10_copy_hints,NULL,&p->dx10_copy_hints_view);
                if(SUCCEEDED(hr)){p->dx10_copy_columns=columns;p->dx10_copy_rows=rows*2;}
            }
            if(SUCCEEDED(hr))ID3D11DeviceContext_UpdateSubresource(p->context,(ID3D11Resource*)p->dx10_copy_hints,0,NULL,hints,columns*8,0);
            config[5]=1;
        }
        if(FAILED(hr)){free(quality);goto done;}
    }
    if(pixels) {
        if(bytes!=(size_t)parameters[0]*parameters[1]*4){free(quality);hr=E_INVALIDARG;goto done;}
        D3D11_TEXTURE2D_DESC d={.Width=parameters[0],.Height=parameters[1],.MipLevels=1,.ArraySize=1,.Format=DXGI_FORMAT_B8G8R8A8_UNORM,.SampleDesc.Count=1,.Usage=D3D11_USAGE_DEFAULT,.BindFlags=D3D11_BIND_SHADER_RESOURCE};
        D3D11_SUBRESOURCE_DATA initial={pixels,parameters[0]*4,0};
        hr=ID3D11Device_CreateTexture2D(p->device,&d,&initial,&j->texture);
        if(SUCCEEDED(hr))DX10_WAIT(j,SOURCE_VIEW,hr=ID3D11Device_CreateShaderResourceView(p->device,(ID3D11Resource*)j->texture,NULL,&j->source));
        if(FAILED(hr)){free(quality);goto done;}
    }
    if(handle) {
        if(p->dx10_immutable_input&&handle==p->dx10_previous_handle&&p->dx10_previous_source){
            // Reuse the original import for the same immutable handle. The
            // HD 3000 driver miscompares two simultaneously bound imports.
            j->source=p->dx10_previous_source;ID3D11ShaderResourceView_AddRef(j->source);
            ID3D11Resource *resource=NULL;ID3D11ShaderResourceView_GetResource(j->source,&resource);
            hr=ID3D11Resource_QueryInterface(resource,&IID_ID3D11Texture2D,(void**)&j->texture);ID3D11Resource_Release(resource);
            if(SUCCEEDED(hr)){j->mutex=p->dx10_previous_mutex;IDXGIKeyedMutex_AddRef(j->mutex);}
        }else{
        DX10_WAIT(j,SOURCE_OPEN,hr=bk_d3d_open_shared(p->device,handle,&IID_ID3D11Texture2D,(void**)&j->texture));
        if(SUCCEEDED(hr))DX10_WAIT(j,SOURCE_VIEW,hr=ID3D11Device_CreateShaderResourceView(p->device,(ID3D11Resource*)j->texture,NULL,&j->source));
        if(SUCCEEDED(hr))hr=ID3D11Texture2D_QueryInterface(j->texture,&IID_IDXGIKeyedMutex,(void**)&j->mutex);
        }
        if(SUCCEEDED(hr)){
            D3D11_TEXTURE2D_DESC d;ID3D11Texture2D_GetDesc(j->texture,&d);
            if(d.Width!=parameters[0]||d.Height!=parameters[1]||d.ArraySize!=1||d.SampleDesc.Count!=1||(d.Format!=DXGI_FORMAT_B8G8R8A8_UNORM&&d.Format!=DXGI_FORMAT_R8G8B8A8_UNORM))hr=E_INVALIDARG;
        }
        if(SUCCEEDED(hr)){DX10_WAIT(j,SOURCE_ACQUIRE,hr=IDXGIKeyedMutex_AcquireSync(j->mutex,0,1000));if(hr==S_OK)j->locked=1;else hr=E_FAIL;}
        if(FAILED(hr)){free(quality);goto done;}
    }
    if(fresh){
        if(j->output.comparison_actual) {
            hr=dx10_compare(p,j,handle,config,changed);if(FAILED(hr)){free(quality);goto done;}
        }
        // Only pixel-verified Copy decisions authorize priority completion.
        // Promote the old sources before planning current-frame updates; CPU
        // emits their real cached upgrades before snapshot and Copy controls.
        for(UINT i=0;i<n;i++)if(changed[i]==3&&!(j->output.plan[n+3+i]&0x08000000u)) {
            UINT sx=j->output.copy_sources[i*2],sy=j->output.copy_sources[i*2+1],cols=(w+63)/64;
            for(UINT y=sy/64;y<=(sy+63)/64;y++)for(UINT x=sx/64;x<=(sx+63)/64;x++)quality[y*cols+x]=100;
        }
        // SolidFill is exact and completes the Tile even for q50. A later
        // non-solid change still starts a new FIRST and replaces this state.
        for(uint32_t i=0;i<n;i++)if(changed[i]>=2)quality[i]=100;
    }
    for(unsigned pass=0;pass<(first==25?4u:3u);pass++) {
        uint32_t count=0,*ids=malloc(n*4);if(!ids){free(quality);hr=E_OUTOFMEMORY;goto done;}
        if(fresh && pass==0){for(uint32_t i=0;i<n;i++)if(changed[i]==1)ids[count++]=i;}
        else if(pass){for(uint32_t i=0;i<n&&count<budget;i++)if(quality[i]==(first==25?pass*25:pass==1?50:75))ids[count++]=i;}
        if(!count){free(ids);continue;}
        bk_progressive_frame_pass *r=&j->output.passes[pass];r->tiles=ids;r->count=count;
        for(uint32_t i=0;i<count;i++){uint32_t id=ids[i];quality[id]=pass?(first==25?pass*25+25:pass==1?75:100):first;j->output.plan[id]=(pass?4u:3u)|((uint32_t)quality[id]<<8);}
        uint64_t export_start=dx10_now_ns();
        int failed=dx10_copy_export(p,j,pass,error,capacity);
        if(p->dx10_preprocessing&&pass==0)j->output.export_submit_ns+=dx10_now_ns()-export_start;
        if(failed){free(quality);hr=E_FAIL;goto done;}
        if(pass)budget-=count;
        // A tile is admitted to only one pass in each frame.
        for(uint32_t i=0;i<count;i++)if(pass==0)quality[ids[i]]=(uint8_t)(first+1);else quality[ids[i]]++;
    }
    for(uint32_t i=0;i<n;i++){if(quality[i]==26)quality[i]=25;if(quality[i]==76)quality[i]=75;if(quality[i]==51)quality[i]=50;if(quality[i]==101)quality[i]=100;if(quality[i]<100)j->output.plan[n+1]++;}
    j->output.plan[n+2]=admitted_budget;
    if(dx10_finish_submit(p,j,error,capacity)){free(quality);hr=E_FAIL;goto done;}
    // Release after enqueueing the final source use, as in the capture copy
    // path. This permits a queued frame to acquire the retained snapshot.
    if(p->dx10_immutable_input&&j->locked){DX10_WAIT(j,KEY_RELEASE,hr=IDXGIKeyedMutex_ReleaseSync(j->mutex,0));if(FAILED(hr)){free(quality);goto done;}j->locked=0;}
    if(fresh) {
        if(!reset&&!(parameters[11]&8)&&p->dx10_immutable_input&&!j->dx10_sampling_variant&&(parameters[11]&1)&&words>=12+(size_t)n*2) {
            if(!p->dx10_prior_sources)p->dx10_prior_sources=malloc((size_t)n*8);
            if(!p->dx10_prior_sources){free(quality);hr=E_OUTOFMEMORY;goto done;}
            memcpy(p->dx10_prior_sources,parameters+12,(size_t)n*8);
            for(UINT i=0;i<n;i++)if(p->dx10_prior_sources[i*2]!=UINT32_MAX)p->dx10_prior_sources[i*2]&=0x7fffffffu;
        }else {free(p->dx10_prior_sources);p->dx10_prior_sources=NULL;}
    }
    free(p->dx10_quality);p->dx10_quality=quality;p->dx10_width=w;p->dx10_height=h;
    p->dx10_quant=quant;p->dx10_first=first;p->dx10_valid=1;
    if(fresh&&p->dx10_immutable_input){
        DROP(ID3D11ShaderResourceView,p->dx10_previous_source);DROP(IDXGIKeyedMutex,p->dx10_previous_mutex);
        p->dx10_previous_source=j->source;ID3D11ShaderResourceView_AddRef(p->dx10_previous_source);
        p->dx10_previous_mutex=j->mutex;if(p->dx10_previous_mutex)IDXGIKeyedMutex_AddRef(p->dx10_previous_mutex);
        p->dx10_previous_handle=handle;memcpy(p->dx10_input_settings,config,64);
    }else if(fresh){
        ID3D11Texture2D *texture=p->dx10_history[0];p->dx10_history[0]=p->dx10_history[1];p->dx10_history[1]=texture;
        ID3D11ShaderResourceView *view=p->dx10_history_views[0];p->dx10_history_views[0]=p->dx10_history_views[1];p->dx10_history_views[1]=view;
        ID3D11RenderTargetView *target=p->dx10_history_targets[0];p->dx10_history_targets[0]=p->dx10_history_targets[1];p->dx10_history_targets[1]=target;
    }
    *out=j;return 0;
done:
    p->dx10_valid=0;
    ID3D11DeviceContext_ClearState(p->context);bk_d3d_frame_free(p,j);
    if(!error[0])snprintf(error,capacity,"SM4.1 frame submission: 0x%08lx",(unsigned long)hr);return -1;
}
static int dx10_tiles_submit(bk_d3d_progressive *p,const uint8_t *input,size_t bytes,const uint32_t *m,size_t words,
    bk_d3d_frame_job **out,char *error,size_t capacity) {
    (void)p;(void)input;(void)bytes;(void)m;(void)words;*out=NULL;
    snprintf(error,capacity,"SM4.1 requires native frame submission");return -1;
}
static int dx10_frame_poll(bk_d3d_progressive *p,bk_d3d_frame_job *j,bk_progressive_frame_output **out,char *error,size_t capacity) {
    if(j->phase==2){*out=&j->output;return 0;}
    HRESULT hr;DX10_WAIT(j,PIXEL_GETDATA,hr=ID3D11DeviceContext_GetData(p->context,(ID3D11Asynchronous*)j->event,NULL,0,D3D11_ASYNC_GETDATA_DONOTFLUSH));
    if(hr==S_FALSE)DX10_WAIT_COUNT(j,PIXEL_PENDING_COUNT);
    if(hr==S_FALSE&&p->dx10_preprocessing&&p->dx10_export_ict==3&&!j->dx10_event_flushed) {
        j->dx10_event_flushed=1;
        DX10_WAIT_COUNT(j,LAZY_FLUSH_COUNT);
        DX10_WAIT(j,EVENT_FLUSH,ID3D11DeviceContext_Flush(p->context));
        DX10_WAIT_COUNT(j,EVENT_RECHECK_COUNT);
        DX10_WAIT(j,PIXEL_GETDATA,hr=ID3D11DeviceContext_GetData(p->context,(ID3D11Asynchronous*)j->event,NULL,0,D3D11_ASYNC_GETDATA_DONOTFLUSH));
        if(hr==S_FALSE)DX10_WAIT_COUNT(j,PIXEL_PENDING_COUNT);

    }
    if(hr==S_FALSE){if(GetTickCount64()<j->deadline)return 1;snprintf(error,capacity,"SM4.1 GPU completion timed out");return -1;}
    if(FAILED(hr))goto done;
    dx10_profile_collect(p,j);
    if(j->locked){TRY(IDXGIKeyedMutex_ReleaseSync(j->mutex,0));j->locked=0;}
    if(!j->output.passes[0].count&&!j->output.passes[1].count&&!j->output.passes[2].count&&!j->output.passes[3].count){j->phase=2;*out=&j->output;return 0;}
    if(p->dx10_export_ict==3&&j->output.passes[0].count) {
        hr=dx10_map_mrt8(p,j);if(hr==S_FALSE)return 1;if(FAILED(hr))goto done;
        j->phase=2;*out=&j->output;return 0;
    }
    bk_progressive_frame_pass *r=&j->output.passes[0];
    if(r->count) {
        D3D11_MAPPED_SUBRESOURCE mapped;
        uint64_t readback_start=dx10_now_ns();
        DX10_WAIT(j,MAP0,hr=ID3D11DeviceContext_Map(p->context,(ID3D11Resource*)j->dx10_export_readback,0,D3D11_MAP_READ,D3D11_MAP_FLAG_DO_NOT_WAIT,&mapped));
        DX10_WAIT_COUNT(j,MAP_COUNT);if(hr==DXGI_ERROR_WAS_STILL_DRAWING)DX10_WAIT_COUNT(j,MAP_BUSY_COUNT);
        if(hr==DXGI_ERROR_WAS_STILL_DRAWING)return 1;
        if(FAILED(hr))goto done;
        UINT tile_bytes=16384;
        r->bytes=r->count*tile_bytes;r->packed=malloc(r->bytes);
        if(!r->packed){ID3D11DeviceContext_Unmap(p->context,(ID3D11Resource*)j->dx10_export_readback,0);hr=E_OUTOFMEMORY;goto done;}
        UINT row_bytes=j->dx10_export_row_bytes;
        if(mapped.RowPitch==row_bytes) {
            memcpy(r->packed,mapped.pData,r->bytes);j->output.readback_copies=1;
        }else for(UINT i=0;i<j->dx10_export_rows;i++) {
            memcpy(r->packed+(size_t)i*row_bytes,(const uint8_t*)mapped.pData+(size_t)i*mapped.RowPitch,row_bytes);
            j->output.readback_copies++;
        }
        for(UINT i=0;i<r->count;i++)r->lengths[i*6]=tile_bytes;
        DX10_WAIT(j,BGRA_UNMAP,ID3D11DeviceContext_Unmap(p->context,(ID3D11Resource*)j->dx10_export_readback,0));
        j->output.readback_ns+=dx10_now_ns()-readback_start;
    }
    j->phase=2;*out=&j->output;return 0;
done:
    if(!error[0])snprintf(error,capacity,"SM4.1 GPU completion: 0x%08lx",(unsigned long)hr);return -1;
}
