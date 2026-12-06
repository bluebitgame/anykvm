#if BK_DX10_WAIT_PROFILE
static uint64_t dx10_now_ns(void);
void bk_d3d_wait_release(bk_d3d_progressive *p,uint64_t *v) {memcpy(v,p->dx10_release_profile,sizeof(p->dx10_release_profile));}
#endif
// Per-frame resources remain immutable until the final completion event. All
// SM5 planning and all three codec passes are enqueued before any CPU readback.
// SM4.1 reads a GPU-reduced tile-change map before admitting codec passes.
struct bk_d3d_frame_job {
    struct bk_d3d_frame_job *next;
    progressive_buffer plan,params,passes[3][4];
    ID3D11Buffer *matrix;
    ID3D11Buffer *sampling_matrix;
    ID3D11Buffer *rectangle_origin;
    uint32_t *dx10_copy_candidates;
    int dx10_has_prior,dx10_explicit_second;
    ID3D11Buffer *snapshot,*readback[3];
    ID3D11Query *event;
    ID3D11Texture2D *texture;
    ID3D11ShaderResourceView *source;
    IDXGIKeyedMutex *mutex;
    ID3D11ShaderResourceView *previous_source;
    IDXGIKeyedMutex *previous_mutex;
    int previous_locked;
    uint32_t tiles,phase,tile_mode,meta_words;
	const uint32_t *comparison_ids;
    int locked;
    unsigned mapped;
    bk_progressive_frame_output output;
    int dx10,dx10_compact_submitted,dx10_event_flushed;
    unsigned dx10_codec_variant,dx10_sampling_variant;
    int dx10_trust_copy;
    ID3D11Buffer *dx10_dirty_range;
    uint32_t *dx10_dirty_rectangles;
    uint32_t dx10_dirty_count;
    int dx10_rectangle_mode;
    ID3D11Texture2D *dx10_export_readback;
    ID3D11Query *dx10_metadata_event;
#if BK_DX10_RFX_PROFILE
    ID3D11Query *dx10_profile_disjoint[4],*dx10_profile_times[4][4];
    unsigned dx10_profile_started;
    unsigned dx10_profile_marks;
#endif
    UINT dx10_export_row_bytes,dx10_export_rows,dx10_compact_limit;
    unsigned dx10_mrt_mapped;
    D3D11_MAPPED_SUBRESOURCE dx10_mrt_planes[3];
    ULONGLONG deadline;
};
static void d3d_frame_unmap(bk_d3d_progressive *p,bk_d3d_frame_job *j){for(unsigned i=0;i<3;i++)if(j->mapped&(1u<<i))ID3D11DeviceContext_Unmap(p->context,(ID3D11Resource *)j->readback[i],0);j->mapped=0;}
static void d3d_frame_destroy(bk_d3d_progressive *p,bk_d3d_frame_job *j) {
    if(!j)return;
#if BK_DX10_WAIT_PROFILE
    uint64_t destroy_at=dx10_now_ns();memset(p->dx10_release_profile,0,sizeof(p->dx10_release_profile));
#endif
    d3d_frame_unmap(p,j);
    for(unsigned c=0;c<3;c++)if(j->dx10_mrt_mapped&(1u<<c)) {
#if BK_DX10_WAIT_PROFILE
        uint64_t at=dx10_now_ns();
#endif
        ID3D11DeviceContext_Unmap(p->context,(ID3D11Resource*)j->dx10_export_readback,c);
#if BK_DX10_WAIT_PROFILE
        p->dx10_release_profile[c]+=dx10_now_ns()-at;p->dx10_release_profile[4]++;
#endif
    }
    DROP(ID3D11Buffer,j->rectangle_origin);
    DROP(ID3D11Texture2D,j->dx10_export_readback);
    free(j->dx10_copy_candidates);
    DROP(ID3D11Buffer,j->dx10_dirty_range);free(j->dx10_dirty_rectangles);
    DROP(ID3D11Query,j->dx10_metadata_event);
#if BK_DX10_RFX_PROFILE
    for(unsigned s=0;s<4;s++) {
        DROP(ID3D11Query,j->dx10_profile_disjoint[s]);
        for(unsigned t=0;t<4;t++)DROP(ID3D11Query,j->dx10_profile_times[s][t]);
    }
#endif
    if(j->locked)IDXGIKeyedMutex_ReleaseSync(j->mutex,0);
    if(j->previous_locked)IDXGIKeyedMutex_ReleaseSync(j->previous_mutex,0);
    DROP(IDXGIKeyedMutex,j->previous_mutex);DROP(ID3D11ShaderResourceView,j->previous_source);
    DROP(IDXGIKeyedMutex,j->mutex);DROP(ID3D11ShaderResourceView,j->source);DROP(ID3D11Texture2D,j->texture);
    DROP(ID3D11Buffer,j->matrix);DROP(ID3D11Buffer,j->sampling_matrix);progressive_buffer_free(&j->plan);progressive_buffer_free(&j->params);
    for(int i=0;i<3;i++){for(int b=0;b<4;b++)progressive_buffer_free(&j->passes[i][b]);DROP(ID3D11Buffer,j->readback[i]);}
    DROP(ID3D11Buffer,j->snapshot);DROP(ID3D11Query,j->event);
    bk_progressive_frame_output_free(&j->output);free(j);
#if BK_DX10_WAIT_PROFILE
    p->dx10_release_profile[3]=dx10_now_ns()-destroy_at-p->dx10_release_profile[0]-p->dx10_release_profile[1]-p->dx10_release_profile[2];
#endif
}
static void d3d_frame_pool_free(bk_d3d_progressive *p) {
 while(p->frame_spares){bk_d3d_frame_job *j=p->frame_spares;p->frame_spares=j->next;d3d_frame_destroy(p,j);}
}
void bk_d3d_frame_free(bk_d3d_progressive *p,bk_d3d_frame_job *j) {
 if(!j)return;
 if(j->dx10){d3d_frame_destroy(p,j);return;}
 if(j->phase!=2){d3d_frame_destroy(p,j);return;}
 d3d_frame_unmap(p,j);
 if(j->locked){IDXGIKeyedMutex_ReleaseSync(j->mutex,0);j->locked=0;}
 DROP(IDXGIKeyedMutex,j->previous_mutex);DROP(ID3D11ShaderResourceView,j->previous_source);
 DROP(IDXGIKeyedMutex,j->mutex);DROP(ID3D11ShaderResourceView,j->source);DROP(ID3D11Texture2D,j->texture);
 bk_progressive_frame_output_free(&j->output);j->phase=0;j->next=p->frame_spares;p->frame_spares=j;
}
static void d3d_frame_copy(bk_d3d_progressive *p,ID3D11Buffer *to,UINT offset,ID3D11Buffer *from,UINT bytes) {
    D3D11_BOX box={.right=bytes,.bottom=1,.back=1};
    ID3D11DeviceContext_CopySubresourceRegion(p->context,(ID3D11Resource *)to,0,offset,0,0,(ID3D11Resource *)from,0,&box);
}
static HRESULT d3d_frame_staging(bk_d3d_progressive *p,UINT bytes,ID3D11Buffer **out) {
    if(*out){D3D11_BUFFER_DESC old;ID3D11Buffer_GetDesc(*out,&old);if(old.ByteWidth>=bytes)return S_OK;DROP(ID3D11Buffer,*out);}
    D3D11_BUFFER_DESC d={.ByteWidth=bytes,.Usage=D3D11_USAGE_STAGING,.CPUAccessFlags=D3D11_CPU_ACCESS_READ};
    return ID3D11Device_CreateBuffer(p->device,&d,NULL,out);
}

#include "progressive_dx10_windows.inc"
// Resident frame graphs and CPU uploads use one codec dispatch sequence.
static void d3d_dispatch_tiles(bk_d3d_progressive *p,const uint32_t *m,
    ID3D11ShaderResourceView **srvs,ID3D11UnorderedAccessView **uavs,ID3D11Buffer *arguments) {
    uint32_t n=m[0];int independent=m[4]==2?n>16:n>=128,compact=m[4]==2&&n>16;
    if(compact) {
        ID3D11DeviceContext_CSSetShaderResources(p->context,0,2,srvs);
        ID3D11DeviceContext_CSSetUnorderedAccessViews(p->context,0,4,uavs,NULL);

        ID3D11DeviceContext_CSSetShader(p->context,(p->native_float?p->variants[m[3]==0x101?2:3][8]:p->stages[8]),NULL,0);
        ID3D11DeviceContext_Dispatch(p->context,n,3,1);ID3D11DeviceContext_ClearState(p->context);
    }
    for(int stage=m[4]==2?1:0;stage<4;stage++) {
        int shader=stage==0?(m[6]?5:m[1]?4:0):stage==1&&independent?(compact?(n<128?10:9):(n<128?7:6)):stage;
        ID3D11DeviceContext_CSSetShaderResources(p->context,0,2,srvs);
        ID3D11DeviceContext_CSSetUnorderedAccessViews(p->context,0,4,uavs,NULL);

        ID3D11DeviceContext_CSSetShader(p->context,(p->native_float?p->variants[m[4]==2?(m[3]==0x101?2:3):m[4]==1?1:0][shader]:p->stages[shader]),NULL,0);
        if(arguments&&stage!=2)ID3D11DeviceContext_DispatchIndirect(p->context,arguments,
            bk_progressive_phase_dispatch_offset(m[5],m[4]==2?m[3]-0x100:0,stage==3?2:stage));
        else ID3D11DeviceContext_Dispatch(p->context,stage==2?1:stage==3?(n*6<1024?n*6:1024):stage==1&&independent&&n>=128?(n+63)/64:n,
                stage<2?3:stage==3?(n*6+1023)/1024:1,1);
        ID3D11DeviceContext_ClearState(p->context);
    }
}
int bk_d3d_frame_submit(bk_d3d_progressive *p,uintptr_t handle,const uint32_t *parameters,size_t words,
    uint32_t quant,uint32_t budget,uint32_t first,bk_d3d_frame_job **out,char *error,size_t capacity) {
    if(p&&p->dx10)return dx10_frame_submit(p,handle,NULL,0,parameters,words,quant,budget,first,out,error,capacity);
    uint32_t mode=first>>16,planar=mode==2;first&=65535;
    if((mode!=0&&mode!=2&&mode!=4)||(mode==4&&(!p||p->stages[0]))||(planar&&(!p||p->stages[0]||first!=100||budget)))return -1;
    if(!p||!out||!p->frame_shaders[2]||quant<6||quant>15||budget>16384||(first!=50&&first!=100)||
       (handle&&!bk_progressive_surface_moves_validate(parameters,words))||(!handle&&!p->analyzer.valid)) {
        snprintf(error,capacity,"invalid D3D frame submission");return -1;
    }
    int raw=p->stages[0]==NULL;
    int retained=raw&&!planar&&p->dx10_immutable_input&&(handle?bk_progressive_sample_direct(parameters):(p->analyzer.options&BK_FRAME_RETAINED)!=0);
    *out=NULL;HRESULT hr=S_OK;
    if(first==100)budget=0;
    uint32_t pass_count=budget?3:1;
    uint32_t w=handle?parameters[4]:p->analyzer.width,h=handle?parameters[5]:p->analyzer.height,n=((w+63)/64)*((h+63)/64);
    if(n>(raw?16384u:bk_progressive_cache_limit(p->native_float))){snprintf(error,capacity,"D3D frame exceeds coefficient cache capacity");return -2;}
    bk_d3d_frame_job *j=p->frame_spares;
    if(j&&(j->tiles!=n||j->tile_mode)){d3d_frame_pool_free(p);j=NULL;}
    if(j)p->frame_spares=j->next;else j=calloc(1,sizeof(*j));if(!j)return -1;j->next=NULL;j->tiles=n;
    uint32_t *values=NULL,meta[3][8]={0};
    size_t count=handle?words:12;values=calloc(count+3,4);if(!values){hr=E_OUTOFMEMORY;goto done;}
    if(handle)memcpy(values,parameters,words*4);else {values[4]=w;values[5]=h;}
    values[count]=budget;values[count+1]=first;values[count+2]=quant;
    int reset=0;
    if(handle&&bk_frame_surface_prepare(p->device,&p->analyzer,values,quant|(first<<8),
        (retained?BK_FRAME_RETAINED:BK_FRAME_SEPARATE)|BK_FRAME_PROGRESSIVE|(p->native_float?BK_FRAME_FLOAT_PIXELS:0),0,&reset,error,capacity)) {hr=E_FAIL;goto done;}
    if(reset)values[10]=1;
    if(p->native_float&&handle){
        if(!j->matrix){D3D11_BUFFER_DESC d={.ByteWidth=32,.Usage=D3D11_USAGE_DEFAULT,.BindFlags=D3D11_BIND_CONSTANT_BUFFER};TRY(ID3D11Device_CreateBuffer(p->device,&d,NULL,&j->matrix));}
        float matrix[8];bk_progressive_sample_matrix(matrix,values);ID3D11DeviceContext_UpdateSubresource(p->context,(ID3D11Resource *)j->matrix,0,NULL,matrix,0,0);
    }
    if(!raw)TRY(surface_buffer_ensure(p,&p->coefficients,bk_progressive_coefficient_bytes(n,p->native_float),0,1,1));
    TRY(bk_d3d_buffer_reserve(p->device,&j->plan,bk_progressive_frame_plan_words(n)*4,D3D11_BIND_UNORDERED_ACCESS,
        D3D11_RESOURCE_MISC_BUFFER_STRUCTURED|D3D11_RESOURCE_MISC_DRAWINDIRECT_ARGS,0));
    TRY(surface_buffer_ensure(p,&j->params,(UINT)(count+3)*4,1,0,0));
    TRY(d3d_frame_staging(p,bk_progressive_frame_snapshot_words(n)*4,&j->snapshot));
    D3D11_QUERY_DESC query={.Query=D3D11_QUERY_EVENT};if(!j->event)TRY(ID3D11Device_CreateQuery(p->device,&query,&j->event));
    if(handle) {
        TRY(bk_d3d_open_shared(p->device,handle,&IID_ID3D11Texture2D,(void **)&j->texture));
        D3D11_TEXTURE2D_DESC d;ID3D11Texture2D_GetDesc(j->texture,&d);
        if(d.Width!=values[0]||d.Height!=values[1]||d.ArraySize!=1||d.SampleDesc.Count!=1||
           (d.Format!=DXGI_FORMAT_B8G8R8A8_UNORM&&d.Format!=DXGI_FORMAT_R8G8B8A8_UNORM)) {hr=E_INVALIDARG;goto done;}
        TRY(ID3D11Texture2D_QueryInterface(j->texture,&IID_IDXGIKeyedMutex,(void **)&j->mutex));
        TRY(ID3D11Device_CreateShaderResourceView(p->device,(ID3D11Resource *)j->texture,NULL,&j->source));
    }
    for(uint32_t i=0;i<pass_count;i++) {
        uint32_t limit=i?(n<budget?n:budget):n,mwords=8+limit<16?16:8+limit;
        uint32_t *m=calloc(mwords,4);if(!m){hr=E_OUTOFMEMORY;goto done;}
        m[0]=limit;m[1]=mode;m[2]=raw?0:quant;m[3]=i?0x100+i:first==100?0:0x100;m[4]=i?2:first==100?0:1;m[5]=n;
        if(!i){m[6]=w*4;m[7]=h;}
        memcpy(meta[i],m,32);
        hr=surface_buffer_ensure(p,&j->passes[i][0],mwords*4,1,1,0);
        if(SUCCEEDED(hr))hr=surface_buffer_ensure(p,&j->passes[i][1],(UINT)(p->native_float?bk_progressive_float_work_bytes(m):bk_progressive_work_bytes(m)),0,1,1);
        if(SUCCEEDED(hr))hr=surface_buffer_ensure(p,&j->passes[i][2],(UINT)bk_progressive_info_bytes(m),0,1,1);
        if(SUCCEEDED(hr))hr=surface_buffer_ensure(p,&j->passes[i][3],(UINT)(p->native_float?bk_progressive_float_scratch_bytes(m):bk_progressive_scratch_bytes(m)),0,1,1);
        if(SUCCEEDED(hr))ID3D11DeviceContext_UpdateSubresource(p->context,(ID3D11Resource *)j->passes[i][0].buffer,0,NULL,m,0,0);
        free(m);if(FAILED(hr))goto done;
    }
    D3D11_BOX param_box={.right=(UINT)(count+3)*4,.bottom=1,.back=1};
    ID3D11DeviceContext_UpdateSubresource(p->context,(ID3D11Resource *)j->params.buffer,0,&param_box,values,0,0);
    if(handle) {hr=IDXGIKeyedMutex_AcquireSync(j->mutex,0,1000);if(hr!=S_OK){hr=E_FAIL;goto done;}j->locked=1;}
    if(handle&&retained) {
        j->previous_source=!reset&&p->dx10_previous_source?p->dx10_previous_source:j->source;
        ID3D11ShaderResourceView_AddRef(j->previous_source);
        if(!reset&&p->dx10_previous_mutex&&p->dx10_previous_handle!=handle) {
            j->previous_mutex=p->dx10_previous_mutex;IDXGIKeyedMutex_AddRef(j->previous_mutex);
            hr=IDXGIKeyedMutex_AcquireSync(j->previous_mutex,0,1000);if(hr!=S_OK){hr=E_FAIL;goto done;}j->previous_locked=1;
        }
    }
    // D3D11 does not bind overlapping history UAVs. Preserve clean pixels
    // with one device copy, then compare only the dirty candidate grid.
    p->analyzer.inplace=0;
    if(handle&&!retained&&!reset&&(values[11]&(2|32))&&!values[10]) {
        D3D11_BOX history={.right=w*h*((p->analyzer.options&BK_FRAME_FLOAT_PIXELS)?12:4),.bottom=1,.back=1};
        ID3D11DeviceContext_CopySubresourceRegion(p->context,(ID3D11Resource *)p->analyzer.current.buffer,0,0,0,0,(ID3D11Resource *)p->analyzer.previous.buffer,0,&history);
    }
    if(reset||values[10])ID3D11DeviceContext_ClearUnorderedAccessViewUint(p->context,p->analyzer.quality.uav,(UINT[4]){0});
    ID3D11ShaderResourceView *srvs[]={j->source,j->params.srv};
    ID3D11UnorderedAccessView *uavs[]={(p->analyzer.inplace?p->analyzer.previous.uav:p->analyzer.current.uav),p->analyzer.previous.uav,j->plan.uav,p->analyzer.quality.uav};
    ID3D11DeviceContext_CSSetShaderResources(p->context,0,2,srvs);
    ID3D11DeviceContext_CSSetUnorderedAccessViews(p->context,0,4,uavs,NULL);
    if(retained)ID3D11DeviceContext_CSSetShaderResources(p->context,2,1,&j->previous_source);

    ID3D11ComputeShader *comparison=retained?p->retained_frame[0]:p->native_float&&handle&&bk_progressive_sample_direct(values)?p->direct_frame_shader:p->frame_shaders[0];
    ID3D11DeviceContext_CSSetShader(p->context,handle?comparison:p->frame_shaders[1],NULL,0);
    if(p->native_float&&handle){ID3D11SamplerState *sampler=bk_progressive_sample_black(values)?p->zero_sampler:p->mirror_sampler;ID3D11DeviceContext_CSSetSamplers(p->context,0,1,&sampler);ID3D11DeviceContext_CSSetConstantBuffers(p->context,0,1,&j->matrix);}
    int sparse=handle&&(values[11]&2)&&!values[10];
    int rectangles=handle&&(values[11]&32)&&!values[10];
    if(sparse || (handle && (values[11]&32) && !values[10])) {
        ID3D11DeviceContext_CSSetShader(p->context,p->frame_shaders[1],NULL,0);
        ID3D11DeviceContext_Dispatch(p->context,(n+63)/64,1,1);
        ID3D11DeviceContext_CSSetShader(p->context,comparison,NULL,0);
    }
    uint32_t comparisons=handle?bk_progressive_surface_comparisons(values):n;
    j->output.comparison_total=handle?n:0;
    j->output.comparison_candidates=j->output.comparison_actual=handle?comparisons:0;
    if(rectangles) {
        if(!j->rectangle_origin){D3D11_BUFFER_DESC desc={.ByteWidth=16,.Usage=D3D11_USAGE_DEFAULT,.BindFlags=D3D11_BIND_CONSTANT_BUFFER};TRY(ID3D11Device_CreateBuffer(p->device,&desc,NULL,&j->rectangle_origin));}
        ID3D11DeviceContext_CSSetShader(p->context,retained?p->retained_frame[1]:p->rectangle_frame[p->native_float&&bk_progressive_sample_direct(values)?1:0],NULL,0);
        ID3D11DeviceContext_CSSetConstantBuffers(p->context,1,1,&j->rectangle_origin);
        uint32_t base=bk_progressive_surface_hint_base(values);
        for(uint32_t r=0;r<values[base];r++) {
            const uint32_t *a=values+base+1+r*4;uint32_t origin[4]={a[0]/64,a[1]/64,0,0};
            uint32_t nx=(a[2]+63)/64-origin[0],ny=(a[3]+63)/64-origin[1];
            if(!nx||!ny)continue;
            ID3D11DeviceContext_UpdateSubresource(p->context,(ID3D11Resource*)j->rectangle_origin,0,NULL,origin,0,0);
            ID3D11DeviceContext_Dispatch(p->context,nx,ny,1);
        }
    } else if(comparisons)ID3D11DeviceContext_Dispatch(p->context,handle?(sparse?comparisons:(w+63)/64):(n+63)/64,handle&&!sparse?(h+63)/64:1,1);
    ID3D11DeviceContext_ClearState(p->context);
    ID3D11UnorderedAccessView *selection[]={j->passes[0][0].uav,NULL,j->plan.uav,p->analyzer.quality.uav,
        pass_count>1?j->passes[1][0].uav:NULL,pass_count>1?j->passes[2][0].uav:NULL};
    ID3D11DeviceContext_CSSetUnorderedAccessViews(p->context,0,6,selection,NULL);
    ID3D11DeviceContext_CSSetShader(p->context,p->frame_shaders[2],NULL,0);
    ID3D11DeviceContext_Dispatch(p->context,1,1,1);ID3D11DeviceContext_ClearState(p->context);
    for(uint32_t i=0;i<pass_count;i++) {
        progressive_buffer *b=j->passes[i];
        if(raw) {
            ID3D11DeviceContext_ClearUnorderedAccessViewUint(p->context,b[2].uav,(UINT[4]){0});
            srvs[0]=retained?j->source:NULL;srvs[1]=j->params.srv;
            uavs[0]=b[0].uav;uavs[1]=handle&&!p->analyzer.inplace?p->analyzer.current.uav:p->analyzer.previous.uav;
            uavs[2]=b[3].uav;uavs[3]=b[2].uav;
            ID3D11DeviceContext_CSSetShaderResources(p->context,0,2,srvs);
            ID3D11DeviceContext_CSSetUnorderedAccessViews(p->context,0,4,uavs,NULL);
            ID3D11DeviceContext_CSSetShader(p->context,retained?p->retained_export[mode==4]:p->frame_shaders[mode==4?5:planar?4:3],NULL,0);
            ID3D11DeviceContext_DispatchIndirect(p->context,j->plan.buffer,bk_progressive_phase_dispatch_offset(n,i,2));ID3D11DeviceContext_ClearState(p->context);
            continue;
        }
        srvs[0]=handle&&!p->analyzer.inplace?p->analyzer.current.srv:p->analyzer.previous.srv;srvs[1]=b[0].srv;
        uavs[0]=p->coefficients.uav;uavs[1]=b[1].uav;uavs[2]=b[2].uav;uavs[3]=b[3].uav;
        d3d_dispatch_tiles(p,meta[i],srvs,uavs,j->plan.buffer);
    }
    UINT offset=(n*2+3)*4;d3d_frame_copy(p,j->snapshot,0,j->plan.buffer,offset);
    for(uint32_t i=0;i<pass_count;i++)for(int b=0;b<2;b++) {
        progressive_buffer *src=&j->passes[i][b?2:0];
        d3d_frame_copy(p,j->snapshot,offset,src->buffer,src->bytes);offset+=src->bytes;
    }
    ID3D11DeviceContext_End(p->context,(ID3D11Asynchronous *)j->event);ID3D11DeviceContext_Flush(p->context);
    if(j->previous_locked){TRY(IDXGIKeyedMutex_ReleaseSync(j->previous_mutex,0));j->previous_locked=0;}
    if(retained&&j->locked){TRY(IDXGIKeyedMutex_ReleaseSync(j->mutex,0));j->locked=0;}
    if(handle){
        bk_frame_analyzer_ready(&p->analyzer);bk_frame_analyzer_commit(&p->analyzer);
        DROP(ID3D11ShaderResourceView,p->dx10_previous_source);DROP(IDXGIKeyedMutex,p->dx10_previous_mutex);
        if(retained){p->dx10_previous_source=j->source;ID3D11ShaderResourceView_AddRef(p->dx10_previous_source);p->dx10_previous_mutex=j->mutex;IDXGIKeyedMutex_AddRef(p->dx10_previous_mutex);p->dx10_previous_handle=handle;}
    }
    *out=j;j=NULL;
done:
    free(values);if(j)bk_d3d_frame_free(p,j);
    if(FAILED(hr)&&!error[0])snprintf(error,capacity,"D3D frame submit: 0x%08lx",(unsigned long)hr);
    return FAILED(hr)?-1:0;
}
// 1 = pending, 0 = immutable completed output, -1 = error. Never blocks on GPU.
int bk_d3d_frame_poll(bk_d3d_progressive *p,bk_d3d_frame_job *j,bk_progressive_frame_output **out,char *error,size_t capacity) {
    if(j&&j->phase==2&&!j->dx10){*out=&j->output;return 0;}
    if(j&&j->dx10){int status=dx10_frame_poll(p,j,out,error,capacity);if(status<0)p->dx10_valid=0;return status;}
    HRESULT hr=ID3D11DeviceContext_GetData(p->context,(ID3D11Asynchronous *)j->event,NULL,0,D3D11_ASYNC_GETDATA_DONOTFLUSH);
    if(hr==S_FALSE)return 1;if(FAILED(hr))goto done;
    D3D11_MAPPED_SUBRESOURCE mapped;
    if(!j->phase) {
        if(j->locked){TRY(IDXGIKeyedMutex_ReleaseSync(j->mutex,0));j->locked=0;}
        hr=ID3D11DeviceContext_Map(p->context,(ID3D11Resource *)j->snapshot,0,D3D11_MAP_READ,D3D11_MAP_FLAG_DO_NOT_WAIT,&mapped);
        if(hr==DXGI_ERROR_WAS_STILL_DRAWING)return 1;if(FAILED(hr))goto done;
        int invalid=(j->tile_mode?bk_progressive_tiles_decode(&j->output,mapped.pData,j->meta_words,j->tiles):bk_progressive_frame_decode_mode(&j->output,mapped.pData,j->tiles,p->stages[0]==NULL));
        ID3D11DeviceContext_Unmap(p->context,(ID3D11Resource *)j->snapshot,0);
        if(invalid){snprintf(error,capacity,"invalid D3D frame result");return -1;}
        if(!j->output.passes[0].bytes&&!j->output.passes[1].bytes&&!j->output.passes[2].bytes) {
            j->phase=2;*out=&j->output;return 0;
        }
        for(int i=0;i<3;i++)if(j->output.passes[i].bytes)TRY(d3d_frame_staging(p,j->output.passes[i].bytes,&j->readback[i]));
        for(int i=0;i<3;i++)if(j->output.passes[i].bytes)d3d_frame_copy(p,j->readback[i],0,j->passes[i][3].buffer,j->output.passes[i].bytes);
        ID3D11DeviceContext_End(p->context,(ID3D11Asynchronous *)j->event);ID3D11DeviceContext_Flush(p->context);j->phase=1;return 1;
    }
    for(int i=0;i<3;i++)if(j->output.passes[i].bytes) {
        bk_progressive_frame_pass *r=&j->output.passes[i];
        if(j->mapped&(1u<<i))continue;
        hr=ID3D11DeviceContext_Map(p->context,(ID3D11Resource *)j->readback[i],0,D3D11_MAP_READ,D3D11_MAP_FLAG_DO_NOT_WAIT,&mapped);
        if(hr==DXGI_ERROR_WAS_STILL_DRAWING)return 1;if(FAILED(hr))goto done;
        r->packed=mapped.pData;r->borrowed=1;j->mapped|=1u<<i;
    }
    if(bk_progressive_frame_ict8_view(&j->output,j->output.passes[0].packed)){snprintf(error,capacity,"invalid D3D ICT8 export");return -1;}
    j->phase=2;*out=&j->output;return 0;
done:
    snprintf(error,capacity,"D3D frame completion: 0x%08lx",(unsigned long)hr);return -1;
}

// CPU bytes are copied into job-owned buffers before returning. GPU completion
// and both readback steps use the same nonblocking poller as resident frames.
int bk_d3d_tiles_submit(bk_d3d_progressive *p,const uint8_t *input,size_t input_bytes,const uint32_t *m,size_t words,
    bk_d3d_frame_job **out,char *error,size_t capacity) {
    if(p&&p->dx10)return dx10_tiles_submit(p,input,input_bytes,m,words,out,error,capacity);
    if(!p||!out||!input||!bk_progressive_validate_tiles(m,words,input_bytes)||
       (m[6]&&(!p->analyzer.prepared||m[6]!=p->analyzer.width*4||m[7]!=p->analyzer.height))) {
        snprintf(error,capacity,"invalid D3D tile submission");return -1;
    }
    int raw=p->stages[0]==NULL;
    *out=NULL;HRESULT hr=S_OK;uint32_t n=m[0];
    bk_d3d_frame_job *j=p->frame_spares;
    if(j&&!j->tile_mode){d3d_frame_pool_free(p);j=NULL;}
    if(j)p->frame_spares=j->next;else j=calloc(1,sizeof(*j));if(!j)return -1;
    j->next=NULL;j->tiles=n;j->tile_mode=1;j->meta_words=(uint32_t)words;
    progressive_buffer *b=j->passes[0];
    hr=surface_buffer_ensure(p,&j->params,(UINT)input_bytes,1,0,0);
    if(SUCCEEDED(hr))hr=surface_buffer_ensure(p,&p->coefficients,bk_progressive_coefficient_bytes(m[5],p->native_float),0,1,1);
    if(SUCCEEDED(hr))hr=surface_buffer_ensure(p,&b[0],(UINT)words*4,1,1,0);
    if(SUCCEEDED(hr))hr=surface_buffer_ensure(p,&b[1],(UINT)(p->native_float?bk_progressive_float_work_bytes(m):bk_progressive_work_bytes(m)),0,1,1);
    if(SUCCEEDED(hr))hr=surface_buffer_ensure(p,&b[2],(UINT)bk_progressive_info_bytes(m),0,1,1);
    if(SUCCEEDED(hr))hr=surface_buffer_ensure(p,&b[3],(UINT)(p->native_float?bk_progressive_float_scratch_bytes(m):bk_progressive_scratch_bytes(m)),0,1,1);
    if(FAILED(hr)){bk_d3d_frame_free(p,j);snprintf(error,capacity,"D3D tile allocation: 0x%08lx",(unsigned long)hr);return hr==E_OUTOFMEMORY||hr==E_INVALIDARG?-2:-1;}
    TRY(d3d_frame_staging(p,(UINT)(words*4+bk_progressive_info_bytes(m)),&j->snapshot));
    D3D11_QUERY_DESC query={.Query=D3D11_QUERY_EVENT};if(!j->event)TRY(ID3D11Device_CreateQuery(p->device,&query,&j->event));
    D3D11_BOX box={.right=(UINT)input_bytes,.bottom=1,.back=1};
    ID3D11DeviceContext_UpdateSubresource(p->context,(ID3D11Resource *)j->params.buffer,0,&box,input,0,0);
    box.right=(UINT)words*4;ID3D11DeviceContext_UpdateSubresource(p->context,(ID3D11Resource *)b[0].buffer,0,&box,m,0,0);
    ID3D11ShaderResourceView *srvs[]={m[6]?(p->analyzer.committed?p->analyzer.previous.srv:p->analyzer.current.srv):j->params.srv,b[0].srv};
    ID3D11UnorderedAccessView *uavs[]={p->coefficients.uav,b[1].uav,b[2].uav,b[3].uav};
    d3d_dispatch_tiles(p,m,srvs,uavs,NULL);
    d3d_frame_copy(p,j->snapshot,0,b[0].buffer,(UINT)words*4);
    d3d_frame_copy(p,j->snapshot,(UINT)words*4,b[2].buffer,(UINT)bk_progressive_info_bytes(m));
    ID3D11DeviceContext_End(p->context,(ID3D11Asynchronous *)j->event);ID3D11DeviceContext_Flush(p->context);
    *out=j;return 0;
done:
    bk_d3d_frame_free(p,j);if(!error[0])snprintf(error,capacity,"D3D tile submit: 0x%08lx",(unsigned long)hr);return -1;
}

// CPU input is uploaded natively. The Go caller never extracts or uploads Tiles.
int bk_d3d_frame_submit_pixels(bk_d3d_progressive *p,const uint8_t *pixels,size_t bytes,const uint32_t *parameters,
    size_t words,uint32_t quant,uint32_t budget,uint32_t quality,bk_d3d_frame_job **job,char *error,size_t capacity) {
    if(p&&p->dx10)return dx10_frame_submit(p,0,pixels,bytes,parameters,words,quant,budget,quality,job,error,capacity);
    if(!p||!pixels||!parameters||words<12||bytes!=(size_t)parameters[0]*parameters[1]*4){snprintf(error,capacity,"invalid D3D pixel source");return -1;}
    D3D11_TEXTURE2D_DESC desc={0};desc.Width=parameters[0];desc.Height=parameters[1];desc.MipLevels=desc.ArraySize=1;desc.Format=DXGI_FORMAT_B8G8R8A8_UNORM;desc.SampleDesc.Count=1;desc.Usage=D3D11_USAGE_DEFAULT;desc.BindFlags=D3D11_BIND_SHADER_RESOURCE;desc.MiscFlags=D3D11_RESOURCE_MISC_SHARED_KEYEDMUTEX;
    D3D11_SUBRESOURCE_DATA initial={pixels,parameters[0]*4,0};ID3D11Texture2D *texture=NULL;IDXGIResource *resource=NULL;HANDLE handle=NULL;
    HRESULT hr=ID3D11Device_CreateTexture2D(p->device,&desc,&initial,&texture);
    if(SUCCEEDED(hr))hr=ID3D11Texture2D_QueryInterface(texture,&IID_IDXGIResource,(void **)&resource);
    if(SUCCEEDED(hr))hr=IDXGIResource_GetSharedHandle(resource,&handle);
    int status=-1;
    if(SUCCEEDED(hr))status=bk_d3d_frame_submit(p,(uintptr_t)handle,parameters,words,quant,budget,quality,job,error,capacity);
    else snprintf(error,capacity,"D3D native pixel upload failed: 0x%08lx",(unsigned long)hr);
    if(resource)IDXGIResource_Release(resource);if(texture)ID3D11Texture2D_Release(texture);return status;
}
