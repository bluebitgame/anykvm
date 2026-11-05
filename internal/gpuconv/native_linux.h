#ifndef BK_GPUCONV_LINUX_H
#define BK_GPUCONV_LINUX_H
#include <stddef.h>
#include <stdint.h>
typedef struct bk_vk bk_vk;
typedef struct bk_vk_image bk_vk_image;
typedef struct {
    uint32_t planes, pitches[4], offsets[4];
    int fd;
    uint32_t width, height, fourcc, pitch, offset;
    uint64_t modifier, size;
    uint32_t x, y, crop_width, crop_height;
    int rotation, flip_y;
} bk_vk_source;
enum { BK_VK_DESKTOP = 0, BK_VK_VIDEO = 1, BK_VK_JPEG = 2, BK_VK_JPEG_DECODE = 3, BK_VK_VIDEO_HEVC = 4, BK_VK_VIDEO_AV1 = 5, BK_VK_PROGRESSIVE = 6, BK_VK_QUERY_HEVC = 7, BK_VK_QUERY_AV1 = 8 };
bk_vk *bk_vk_open(uint32_t, uint32_t, const void *, size_t, int, char *, size_t);
void bk_vk_close(bk_vk *);
void bk_vk_retain(bk_vk *);
void bk_vk_drm_device(bk_vk *, uint32_t *, uint32_t *);
bk_vk_image *bk_vk_convert(bk_vk *, const bk_vk_source *, int, int, int, char *, size_t);
uint32_t bk_vk_image_pitch(bk_vk_image *);
int bk_vk_readback(bk_vk_image *, void **, size_t *, char *, size_t);
void bk_vk_image_free(bk_vk_image *);
void bk_vk_image_retain(bk_vk_image *);
bk_vk_image *bk_vk_image_upload(bk_vk *,const uint8_t *,size_t,uint32_t,uint32_t,int,char *,size_t);
int bk_vk_jpeg_init(bk_vk *, const void *, size_t, const void *, size_t, const void *, size_t, const void *, size_t, const void *, size_t,
                   const void *, size_t, const void *, size_t, const void *, size_t, const void *, size_t, char *, size_t);
int bk_vk_jpeg_encode(bk_vk *, const bk_vk_source *, int, int, const uint32_t *, const uint32_t *,
    const uint8_t *, size_t, uint8_t **, size_t *, char *, size_t);
int bk_vk_jpeg_encode_mode(bk_vk *, const bk_vk_source *, int, int, const uint32_t *, const uint32_t *,
    const uint8_t *, size_t, int, uint8_t **, size_t *, char *, size_t);
typedef struct bk_vk_encoder bk_vk_encoder;
int bk_vk_encoder_supports(bk_vk *);
bk_vk_encoder *bk_vk_encoder_new(bk_vk *, int, int, int, int, int, int, char *, size_t);
int bk_vk_encoder_encode(bk_vk_encoder *, const bk_vk_source *, const uint8_t *, size_t, int, uint8_t **, size_t *,
                         char *, size_t);
void bk_vk_encoder_free(bk_vk_encoder *);
typedef struct bk_vk_jpeg_decoder bk_vk_jpeg_decoder;
bk_vk_jpeg_decoder *bk_vk_jpeg_decoder_new(bk_vk *,const void *,size_t,const void *,size_t,char *,size_t);
int bk_vk_jpeg_decoder_decode(bk_vk_jpeg_decoder *,const uint8_t *,size_t,const uint32_t *,size_t,uint8_t *,size_t,char *,size_t);
void bk_vk_jpeg_decoder_free(bk_vk_jpeg_decoder *);
typedef struct bk_vk_progressive bk_vk_progressive;
int bk_vk_progressive_variant_init(bk_vk_progressive *,uint32_t,uint32_t,const void *,size_t,char *,size_t);
int bk_vk_progressive_optimization_init(bk_vk_progressive *,uint32_t,const void *,size_t,char *,size_t);
bk_vk_progressive *bk_vk_progressive_new(bk_vk *, const void *, size_t, const void *, size_t, const void *, size_t, const void *, size_t, char *, size_t);
void bk_vk_progressive_free(bk_vk_progressive *);
bk_vk *bk_vk_progressive_context(bk_vk_image *,const void *,size_t,char *,size_t);
uint32_t bk_vk_progressive_frame_capacity(bk_vk_progressive *);
int bk_vk_progressive_frame_init(bk_vk_progressive *,uint32_t,const void *,size_t,char *,size_t);
int bk_vk_progressive_surface_init(bk_vk_progressive *,const void *,size_t,char *,size_t);
int bk_vk_progressive_surface_prepare(bk_vk_progressive *,bk_vk_image *,const uint32_t *,size_t,uint32_t *,char *,size_t);
int bk_vk_progressive_surface_commit(bk_vk_progressive *,char *,size_t);
#include "progressive_frame_native.h"
typedef struct bk_vk_frame_job bk_vk_frame_job;
int bk_vk_tiles_check(bk_vk_progressive *,const uint32_t *,size_t,size_t,char *,size_t);
int bk_vk_tiles_submit(bk_vk_progressive *,const uint8_t *,size_t,const uint32_t *,size_t,bk_vk_frame_job **,char *,size_t);
int bk_vk_frame_submit(bk_vk_progressive *,bk_vk_image *,const uint32_t *,size_t,uint32_t,uint32_t,uint32_t,bk_vk_frame_job **,char *,size_t);
int bk_vk_frame_poll(bk_vk_progressive *,bk_vk_frame_job *,bk_progressive_frame_output **,char *,size_t);
void bk_vk_frame_free(bk_vk_progressive *,bk_vk_frame_job *);
#endif
