//go:build linux && cgo

#include "../gpuconv/native_linux.h"
#include "progressive_gpu_stream.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
typedef struct {
  bk_vk *context;
  bk_vk_progressive *gpu;
  bk_gpu_stream_config config;
  uintptr_t source;
  int active;
} native_vk;
typedef struct {
  bk_vk_frame_job *gpu;
  bk_vk_image *image;
} native_vk_frame;
static void native_vk_drop_device(native_vk *p) {
  if (p->gpu)
    bk_vk_progressive_free(p->gpu);
  if (p->context)
    bk_vk_close(p->context);
  p->gpu = NULL;
  p->context = NULL;
}
static int native_vk_device(native_vk *p, bk_vk_image *image, char *error,
                            size_t cap) {
  native_vk_drop_device(p);
  bk_gpu_shader *s = p->config.stages;
  unsigned initial = p->config.preprocessing ? 12 : 0;
  p->context = image ? bk_vk_progressive_context(image, s[initial].data,
                                                 s[initial].bytes, error, cap)
                     : bk_vk_open(0, 0, s[initial].data, s[initial].bytes,
                                  BK_VK_PROGRESSIVE, error, cap);
  if (!p->context)
    return -1;
  p->gpu = p->config.preprocessing
               ? bk_vk_progressive_new(p->context, NULL, 0, NULL, 0, NULL, 0,
                                       NULL, 0, error, cap)
               : bk_vk_progressive_new(
                     p->context, s[0].data, s[0].bytes, s[1].data, s[1].bytes,
                     s[2].data, s[2].bytes, s[3].data, s[3].bytes, error, cap);
  if (!p->gpu)
    return -1;
  if (!p->config.preprocessing)
    for (unsigned i = 0; i < 5; i++)
      if (bk_vk_progressive_optimization_init(p->gpu, i, s[4 + i].data,
                                              s[4 + i].bytes, error, cap))
        return -1;
  if (!p->config.preprocessing)
    for (unsigned q = 0; q < 4; q++)
      for (unsigned i = 0; i < 11; i++) {
        unsigned index =
            19 + p->config.reduce * 44 + q * 11 + i;
        if (s[index].bytes &&
            bk_vk_progressive_variant_init(p->gpu, q, i, s[index].data,
                                           s[index].bytes, error, cap))
          return -1;
      }
  unsigned surface = p->config.preprocessing ? 12 : 107;
  if (bk_vk_progressive_surface_init(p->gpu, s[surface].data, s[surface].bytes,
                                     error, cap))
    return -1;
  for (unsigned i = 0; i < 3; i++)
    if (bk_vk_progressive_frame_init(
            p->gpu, i, s[p->config.preprocessing ? 9 + i : 108 + i].data,
            s[p->config.preprocessing ? 9 + i : 108 + i].bytes, error, cap))
      return -1;
  if (!p->config.preprocessing &&
      bk_vk_progressive_frame_init(p->gpu, 9, s[111].data, s[111].bytes, error,
                                   cap))
    return -1;
  if (p->config.preprocessing) {
    if(bk_vk_progressive_frame_init(p->gpu,10,s[112].data,s[112].bytes,error,cap))return -1;
    for(unsigned i=0;i<3;i++)if(bk_vk_progressive_frame_init(p->gpu,11+i,s[113+i].data,s[113+i].bytes,error,cap))return -1;
    if (bk_vk_progressive_frame_init(p->gpu, 3, s[13].data, s[13].bytes, error,
                                     cap))
      return -1;
    for (unsigned i = 0; i < 4; i++)
      if (bk_vk_progressive_frame_init(p->gpu, 4 + i, s[14 + i].data,
                                       s[14 + i].bytes, error, cap))
        return -1;
    if (bk_vk_progressive_frame_init(p->gpu, 8, s[18].data, s[18].bytes, error,
                                     cap))
      return -1;
  }
  return 0;
}
static int native_vk_submit(bk_gpu_backend *b, const bk_gpu_stream_input *in,
                            int quality, int budget, void **out, char *error,
                            size_t cap) {
  native_vk *p = b->context;
  bk_vk_image *image = (bk_vk_image *)in->handle;
  if (in->nv12 && !b->preprocessing) {
    snprintf(error, cap, "native Vulkan RemoteFX requires BGRA");
    return -1;
  }
  if (image && p->source != in->device) {
    if (p->active) {
      snprintf(error, cap, "Vulkan device change requires drained frames");
      return -1;
    }
    if (native_vk_device(p, image, error, cap))
      return -1;
    p->source = in->device;
    b->limit = (int)bk_vk_progressive_frame_capacity(p->gpu);
  }
  native_vk_frame *f = calloc(1, sizeof(*f));
  if (!f) {
    snprintf(error, cap, "native Vulkan frame allocation failed");
    return -1;
  }
  if (in->pixels)
    image =
        bk_vk_image_upload(p->context, in->pixels, in->bytes, in->source_width,
                           in->source_height, in->nv12, error, cap);
  else if (image)
    bk_vk_image_retain(image);
  if (in->pixels && !image) {
    free(f);
    return -1;
  }
  f->image = image;
  int status = bk_vk_frame_submit(
      p->gpu, image, in->parameters, in->words, b->quant, budget,
      quality | (in->nv12 ? 1u << 16 : (b->preprocessing&3)==2 ? 4u<<16 : 0), &f->gpu, error, cap);
  if (status) {
    if (image)
      bk_vk_image_free(image);
    free(f);
    return status;
  }
  p->active++;
  *out = f;
  return 0;
}
static int native_vk_poll(bk_gpu_backend *b, void *frame,
                          const bk_progressive_frame_output **out, char *error,
                          size_t cap) {
  native_vk *p = b->context;
  native_vk_frame *f = frame;
  bk_progressive_frame_output *view = NULL;
  int status = bk_vk_frame_poll(p->gpu, f->gpu, &view, error, cap);
  *out = view;
  return status;
}
static void native_vk_release(bk_gpu_backend *b, void *frame) {
  native_vk *p = b->context;
  native_vk_frame *f = frame;
  bk_vk_frame_free(p->gpu, f->gpu);
  if (f->image)
    bk_vk_image_free(f->image);
  p->active--;
  free(f);
}
static void native_vk_stats(bk_gpu_backend *b, char *out, size_t cap) {
  native_vk *p = b->context;
  snprintf(out, cap, "Vulkan pipeline=native-C-stream active=%d", p->active);
}
static void native_vk_close(bk_gpu_backend *b) {
  native_vk *p = b->context;
  native_vk_drop_device(p);
  for (unsigned i = 0; i < 256; i++)
    free((void *)p->config.stages[i].data);
  free(p);
  free(b);
}
bk_gpu_backend *bk_gpu_backend_open(const bk_gpu_stream_config *cfg,
                                    char *error, size_t cap) {
  native_vk *p = calloc(1, sizeof(*p));
  bk_gpu_backend *b = calloc(1, sizeof(*b));
  if (!p || !b) {
    free(p);
    free(b);
    snprintf(error, cap, "native Vulkan backend allocation failed");
    return NULL;
  }
  *b = (bk_gpu_backend){p,
                        cfg->preprocessing,
                        cfg->reduce,
                        cfg->preprocessing ? 16384 : 2728,
                        cfg->quant,
                        native_vk_submit,
                        native_vk_poll,
                        native_vk_release,
                        native_vk_stats,
                        native_vk_close};
  p->config = *cfg;
  for (unsigned i = 0; i < 256; i++)
    p->config.stages[i].data = NULL;
  for (unsigned i = 0; i < 256; i++)
    if (cfg->stages[i].bytes) {
      void *data = malloc(cfg->stages[i].bytes);
      if (!data) {
        native_vk_close(b);
        return NULL;
      }
      memcpy(data, cfg->stages[i].data, cfg->stages[i].bytes);
      p->config.stages[i] = (bk_gpu_shader){data, cfg->stages[i].bytes};
    }
  if (native_vk_device(p, NULL, error, cap)) {
    native_vk_close(b);
    return NULL;
  }
  b->limit = (int)bk_vk_progressive_frame_capacity(p->gpu);
  return b;
}
