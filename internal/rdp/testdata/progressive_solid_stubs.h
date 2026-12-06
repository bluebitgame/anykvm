/* The isolated packet fixture must never open a GPU or enter the CPU worker.
 * Keep these external dependencies fail-fast on linkers retaining public APIs. */
bk_gpu_backend *bk_gpu_backend_open(const bk_gpu_stream_config *c,char *e,size_t n){abort();}
int bk_rfx_stream_available(bk_rfx_stream_pool *p){abort();}
int bk_rfx_stream_wait_available(bk_rfx_stream_pool *p,const int *cancelled){abort();}
void bk_rfx_stream_cancel_admission(bk_rfx_stream_pool *p,int *cancelled){abort();}
bk_rfx_stream_frame *bk_rfx_stream_submit_prepared3_copies(bk_rfx_stream_pool *p,
    int w,int h,int q,const bk_rfx_stream_prepared *d,const uint8_t *a,
    const uint32_t *c,uint32_t n,const uint32_t *s,const bk_rfx_copy_rect *rect,bk_rfx_stream_input **i){abort();}
int bk_rfx_stream_next(bk_rfx_stream_frame *f,uint32_t id,int first,
    const bk_rfx_stream_span **s,size_t *n,int *done){abort();}
int bk_rfx_stream_info(bk_rfx_stream_frame *f,bk_rfx_stream_stats *s,
    const uint8_t **a,const uint8_t **q,const uint32_t **c){abort();}
void bk_rfx_stream_release(bk_rfx_stream_frame *f){abort();}
void bk_rfx_stream_input_free(bk_rfx_stream_input *i){abort();}
