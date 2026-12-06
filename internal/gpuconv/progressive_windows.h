#ifndef BK_PROGRESSIVE_WINDOWS_H
#define BK_PROGRESSIVE_WINDOWS_H
#include <stdint.h>
#include <stddef.h>
typedef struct bk_d3d_progressive bk_d3d_progressive;
// Selected by matched 200-frame QPC tests; see tile-layout-threshold-results.md.
enum { BK_DX10_BGRA_NARROW_LIMIT = 61, BK_DX10_MRT8_WIDE_TILE_LIMIT = 4096 };
unsigned bk_d3d_progressive_tile_limit(const bk_d3d_progressive *);
#if BK_DX10_WAIT_PROFILE
void bk_d3d_wait_release(bk_d3d_progressive *,uint64_t *);
#endif
uint64_t bk_d3d_progressive_adapter(bk_d3d_progressive *);
int bk_d3d_progressive_dx10(bk_d3d_progressive *);
// -1 before DX10 shader initialization; otherwise actual selected path.
int bk_d3d_progressive_metadata_gather(bk_d3d_progressive *);
int bk_d3d_progressive_export_mrt8(bk_d3d_progressive *);
int bk_d3d_progressive_export_mrt8_transposed(bk_d3d_progressive *);
int bk_d3d_progressive_export_linear(bk_d3d_progressive *,int);
// Enable only when input textures remain immutable while retained by the codec.
void bk_d3d_progressive_immutable_input(bk_d3d_progressive *);
int bk_d3d_progressive_options(bk_d3d_progressive *,const char *,size_t,int,char *,size_t);
bk_d3d_progressive *bk_d3d_progressive_new(const char *,size_t,uint64_t,int,char *,size_t);
void bk_d3d_progressive_free(bk_d3d_progressive *);
int bk_d3d_progressive_surface_init(bk_d3d_progressive *,const char *,size_t,char *,size_t);
int bk_d3d_progressive_surface_prepare(bk_d3d_progressive *,uintptr_t,const uint32_t *,size_t,uint32_t *,char *,size_t);
int bk_d3d_progressive_surface_commit(bk_d3d_progressive *,char *,size_t);
#include "progressive_frame_native.h"
typedef struct bk_d3d_frame_job bk_d3d_frame_job;
void bk_d3d_progressive_prior_policy(bk_d3d_progressive *,int);
int bk_d3d_tiles_submit(bk_d3d_progressive *,const uint8_t *,size_t,const uint32_t *,size_t,bk_d3d_frame_job **,char *,size_t);
int bk_d3d_frame_submit(bk_d3d_progressive *,uintptr_t,const uint32_t *,size_t,uint32_t,uint32_t,uint32_t,bk_d3d_frame_job **,char *,size_t);
int bk_d3d_frame_submit_pixels(bk_d3d_progressive *,const uint8_t *,size_t,const uint32_t *,size_t,uint32_t,uint32_t,uint32_t,bk_d3d_frame_job **,char *,size_t);
int bk_d3d_frame_poll(bk_d3d_progressive *,bk_d3d_frame_job *,bk_progressive_frame_output **,char *,size_t);
void bk_d3d_frame_free(bk_d3d_progressive *,bk_d3d_frame_job *);
#endif
