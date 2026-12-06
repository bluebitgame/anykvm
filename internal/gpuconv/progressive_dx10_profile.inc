// Host-only diagnostics include failed nonblocking attempts; production has no clocks.
#if BK_DX10_WAIT_PROFILE
#define DX10_WAIT(j,field,call) do { uint64_t bk_wait_at=dx10_now_ns(); call; (j)->output.profile_wait[BK_WAIT_##field]+=dx10_now_ns()-bk_wait_at; } while(0)
#define DX10_WAIT_COUNT(j,field) ((j)->output.profile_wait[BK_WAIT_##field]++)
#else
#define DX10_WAIT(j,field,call) do { call; } while(0)
#define DX10_WAIT_COUNT(j,field) ((void)0)
#endif
// Diagnostic-only GPU timeline scopes. They never span a host metadata wait.
static void dx10_profile_begin(bk_d3d_progressive *p,bk_d3d_frame_job *j,unsigned s) {
#if BK_DX10_RFX_PROFILE
    D3D11_QUERY_DESC d={.Query=D3D11_QUERY_TIMESTAMP_DISJOINT};
    HRESULT hr=ID3D11Device_CreateQuery(p->device,&d,&j->dx10_profile_disjoint[s]);
    d.Query=D3D11_QUERY_TIMESTAMP;
    for(unsigned t=0;t<(s?2u:4u)&&SUCCEEDED(hr);t++)hr=ID3D11Device_CreateQuery(p->device,&d,&j->dx10_profile_times[s][t]);
    if(FAILED(hr))return;
    ID3D11DeviceContext_Begin(p->context,(ID3D11Asynchronous*)j->dx10_profile_disjoint[s]);
    ID3D11DeviceContext_End(p->context,(ID3D11Asynchronous*)j->dx10_profile_times[s][0]);
    j->dx10_profile_started|=1u<<s;
#else
    (void)p;(void)j;(void)s;
#endif
}
// Boundaries inside comparison share its disjoint/frequency interval. They
// never introduce another host wait, metadata map or pixel readback.
static void dx10_profile_mark(bk_d3d_progressive *p,bk_d3d_frame_job *j,unsigned at) {
#if BK_DX10_RFX_PROFILE
    if(!(j->dx10_profile_started&1u))return;
    ID3D11DeviceContext_End(p->context,(ID3D11Asynchronous*)j->dx10_profile_times[0][at]);
    j->dx10_profile_marks|=1u<<at;
#else
    (void)p;(void)j;(void)at;
#endif
}
static void dx10_profile_end(bk_d3d_progressive *p,bk_d3d_frame_job *j,unsigned s) {
#if BK_DX10_RFX_PROFILE
    if(!(j->dx10_profile_started&(1u<<s)))return;
    ID3D11DeviceContext_End(p->context,(ID3D11Asynchronous*)j->dx10_profile_times[s][1]);
    ID3D11DeviceContext_End(p->context,(ID3D11Asynchronous*)j->dx10_profile_disjoint[s]);
#else
    (void)p;(void)j;(void)s;
#endif
}
static void dx10_profile_collect(bk_d3d_progressive *p,bk_d3d_frame_job *j) {
#if BK_DX10_RFX_PROFILE
    for(unsigned s=0;s<4;s++)if(j->dx10_profile_started&(1u<<s)) {
        D3D11_QUERY_DATA_TIMESTAMP_DISJOINT d;UINT64 a,b;
        if(ID3D11DeviceContext_GetData(p->context,(ID3D11Asynchronous*)j->dx10_profile_disjoint[s],&d,sizeof(d),D3D11_ASYNC_GETDATA_DONOTFLUSH)!=S_OK||d.Disjoint||!d.Frequency)continue;
        if(ID3D11DeviceContext_GetData(p->context,(ID3D11Asynchronous*)j->dx10_profile_times[s][0],&a,sizeof(a),D3D11_ASYNC_GETDATA_DONOTFLUSH)!=S_OK||
           ID3D11DeviceContext_GetData(p->context,(ID3D11Asynchronous*)j->dx10_profile_times[s][1],&b,sizeof(b),D3D11_ASYNC_GETDATA_DONOTFLUSH)!=S_OK||b<a)continue;
        j->output.profile_gpu_ns[s]=(b-a)*1000000000u/d.Frequency;
        j->output.profile_gpu_valid|=1u<<s;
        if(s==0&&(j->dx10_profile_marks&12u)==12u) {
            UINT64 first,second;
            if(ID3D11DeviceContext_GetData(p->context,(ID3D11Asynchronous*)j->dx10_profile_times[0][2],&first,sizeof(first),D3D11_ASYNC_GETDATA_DONOTFLUSH)==S_OK&&
               ID3D11DeviceContext_GetData(p->context,(ID3D11Asynchronous*)j->dx10_profile_times[0][3],&second,sizeof(second),D3D11_ASYNC_GETDATA_DONOTFLUSH)==S_OK&&first>=a&&second>=first&&b>=second) {
                j->output.profile_gpu_split_ns[0]=(first-a)*1000000000u/d.Frequency;
                j->output.profile_gpu_split_ns[1]=j->dx10_has_prior?(second-first)*1000000000u/d.Frequency:0;
                j->output.profile_gpu_split_valid=1;
            }
        }
    }
#else
    (void)p;(void)j;
#endif
}
