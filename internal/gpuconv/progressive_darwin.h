#ifndef BK_METAL_PROGRESSIVE_H
#define BK_METAL_PROGRESSIVE_H
#include <stdint.h>
#include <stddef.h>
#include "progressive_frame_native.h"
typedef struct bk_metal_progressive bk_metal_progressive;
typedef struct bk_metal_job bk_metal_job;
int bk_metal_progressive_submit(bk_metal_progressive *,const uint8_t *,size_t,const uint32_t *,size_t,bk_metal_job **,char *,size_t);
int bk_metal_job_wait(bk_metal_job *,uint8_t **,size_t *,uint32_t *,char *,size_t);
void bk_metal_job_recycle(bk_metal_progressive *,bk_metal_job *);
typedef struct {
    uint64_t jobs;
    uint64_t surface_jobs,base_jobs,upgrade_jobs,base_tiles,upgrade_tiles;
    int private_status,private_output;
    double surface_gpu_ms,surface_ms,base_gpu_ms,upgrade_gpu_ms,wait_ms,copy_ms;
    double elapsed_ms,surface_gpu_total_ms,base_gpu_total_ms,upgrade_gpu_total_ms,wait_extra_total_ms;
} bk_metal_progressive_timing;
bk_metal_progressive *bk_metal_progressive_new(const char *, size_t, char *, size_t);
// Compile the selected Reduce-Extrapolate shape for this session.
bk_metal_progressive *bk_metal_progressive_new_options(const char *,size_t,int,char *,size_t);
void bk_metal_progressive_free(bk_metal_progressive *);
const char *bk_metal_progressive_upgrade_fallback(bk_metal_progressive *);
void bk_metal_progressive_take_timing(bk_metal_progressive *,bk_metal_progressive_timing *);
int bk_metal_progressive_run(bk_metal_progressive *, const uint8_t *, size_t, const uint32_t *,
    uint8_t **, size_t *, uint32_t *, char *, size_t);
int bk_metal_progressive_run_tiles(bk_metal_progressive *, const uint8_t *, size_t, const uint32_t *,
    size_t, uint8_t **, size_t *, uint32_t *, char *, size_t);
int bk_metal_progressive_surface_init(bk_metal_progressive *, const char *, size_t, char *, size_t);
int bk_metal_progressive_surface_prepare(bk_metal_progressive *, uintptr_t, const uint32_t *, size_t,
    uint32_t *, int *, char *, size_t);
int bk_metal_progressive_surface_commit(bk_metal_progressive *, char *, size_t);
int bk_metal_frame_matches(const bk_metal_progressive *p, uint32_t width, uint32_t height);
int bk_metal_frame_submit(bk_metal_progressive *,uintptr_t,const uint32_t *,size_t,uint32_t,uint32_t,uint32_t,bk_metal_job **,char *,size_t);
// The supplied pixel buffer must remain immutable while retained by the encoder.
int bk_metal_frame_submit_snapshot(bk_metal_progressive *,uintptr_t,const uint32_t *,size_t,uint32_t,uint32_t,uint32_t,bk_metal_job **,char *,size_t);
void bk_metal_job_comparison(bk_metal_job *,uint32_t *);
uint32_t bk_metal_job_selection(bk_metal_job *,uint32_t *,uint32_t *);
/* Native streaming borrows completed GPU buffers; no full-frame CPU copy. */
int bk_metal_frame_view_submit(bk_metal_progressive *,uintptr_t,const uint32_t *,size_t,uint32_t,uint32_t,uint32_t,void **,char *,size_t);
int bk_metal_frame_view_poll(void *,const bk_progressive_frame_output **,char *,size_t);
// One completion owner may block without holding the submit/session lock.
int bk_metal_frame_view_wait(void *,const bk_progressive_frame_output **,char *,size_t);
void bk_metal_frame_view_free(bk_metal_progressive *,void *);
#endif
