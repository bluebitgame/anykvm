#ifndef ANYKVM_REMOTEFX_COMPOSER_WINDOWS_H
#define ANYKVM_REMOTEFX_COMPOSER_WINDOWS_H
#include <stdint.h>
#include <stddef.h>
typedef struct bk_rfx_gpu bk_rfx_gpu;
typedef struct { int32_t x,y; } bk_rfx_point;
bk_rfx_gpu *bk_rfx_gpu_new(const char *,size_t,char *,size_t);
void bk_rfx_gpu_close(bk_rfx_gpu *);
void bk_rfx_gpu_release(bk_rfx_gpu *);
uint64_t bk_rfx_gpu_adapter(bk_rfx_gpu *);
 unsigned bk_rfx_gpu_vendor(bk_rfx_gpu *);
int bk_rfx_gpu_surface(bk_rfx_gpu *,unsigned,int,int);
void bk_rfx_gpu_delete(bk_rfx_gpu *,unsigned);
int bk_rfx_gpu_begin(bk_rfx_gpu *,unsigned);
int bk_rfx_gpu_start_frame(bk_rfx_gpu *);
int bk_rfx_gpu_end_frame(bk_rfx_gpu *);
uintptr_t bk_rfx_gpu_upload_function(void);
uintptr_t bk_rfx_gpu_upload32_function(void);
int bk_rfx_gpu_pixels(bk_rfx_gpu *,unsigned,int,int,int,int,const uint8_t *,size_t);
int bk_rfx_gpu_planes(bk_rfx_gpu *,unsigned,const int16_t *,unsigned,unsigned,unsigned,unsigned,unsigned,unsigned);
int bk_rfx_gpu_planes32(bk_rfx_gpu *,unsigned,const int32_t *,unsigned,unsigned,unsigned,unsigned,unsigned,unsigned);
int bk_rfx_gpu_fill(bk_rfx_gpu *,unsigned,int,int,int,int,uint32_t);
int bk_rfx_gpu_copy(bk_rfx_gpu *,unsigned,unsigned,int,int,int,int,int,int);
int bk_rfx_gpu_copy_regions(bk_rfx_gpu *,unsigned,unsigned,int,int,int,int,const bk_rfx_point *,size_t);
int bk_rfx_gpu_store(bk_rfx_gpu *,unsigned,unsigned,int,int,int,int);
int bk_rfx_gpu_cursor(bk_rfx_gpu *,const uint8_t *,const uint8_t *,int,int,int);
uintptr_t bk_rfx_gpu_snapshot(bk_rfx_gpu *,unsigned,unsigned,int,int,int,int,int,int);
const char *bk_rfx_gpu_error(bk_rfx_gpu *);
/* Test diagnostics only; production snapshots never map or read back pixels. */
int bk_rfx_gpu_readback(bk_rfx_gpu *,unsigned,uint8_t *,size_t);
#endif
