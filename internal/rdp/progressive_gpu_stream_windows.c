//go:build windows && cgo

#include "../gpuconv/progressive_windows.h"
#include "progressive_gpu_stream.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
typedef struct {
  bk_d3d_progressive *gpu;
  char *source, *surface;
  size_t source_bytes, surface_bytes;
  uint64_t adapter;
  int adapter_set, active, preprocessing, reduce;
} native_d3d;
static int native_d3d_open_device(native_d3d *p, uint64_t adapter, int set,
                                  char *error, size_t cap) {
  if (p->gpu)
    bk_d3d_progressive_free(p->gpu);
  p->gpu = bk_d3d_progressive_new(p->preprocessing ? NULL : p->source,
                                  p->preprocessing ? 0 : p->source_bytes,
                                  adapter, set, error, cap);
  if (!p->gpu)
    return -1;
  if (!p->preprocessing &&
      bk_d3d_progressive_options(p->gpu, p->source, p->source_bytes, p->reduce,
                                 error, cap))
    return -1;
  if (bk_d3d_progressive_surface_init(p->gpu, p->surface, p->surface_bytes,
                                      error, cap)) {
    bk_d3d_progressive_free(p->gpu);
    p->gpu = NULL;
    return -1;
  }
  p->adapter = adapter;
  p->adapter_set = set;
  return 0;
}
static int native_d3d_submit(bk_gpu_backend *b, const bk_gpu_stream_input *in,
                             int quality, int budget, void **out, char *error,
                             size_t cap) {
  native_d3d *p = b->context;
  if (in->nv12) {
    snprintf(error, cap, "native D3D surface input requires BGRA");
    return -1;
  }
  if (in->handle && (!p->adapter_set || p->adapter != in->adapter)) {
    if (p->active) {
      snprintf(error, cap, "D3D adapter change requires drained frames");
      return -1;
    }
    if (native_d3d_open_device(p, in->adapter, 1, error, cap))
      return -1;
  }
  int result =
      in->pixels
          ? bk_d3d_frame_submit_pixels(
                p->gpu, in->pixels, in->bytes, in->parameters, in->words,
                b->quant, budget, quality, (bk_d3d_frame_job **)out, error, cap)
          : bk_d3d_frame_submit(p->gpu, in->handle, in->parameters, in->words,
                                b->quant, budget, quality,
                                (bk_d3d_frame_job **)out, error, cap);
  if (!result)
    p->active++;
  return result;
}
static int native_d3d_poll(bk_gpu_backend *b, void *job,
                           const bk_progressive_frame_output **out, char *error,
                           size_t cap) {
  native_d3d *p = b->context;
  bk_progressive_frame_output *view = NULL;
  int result = bk_d3d_frame_poll(p->gpu, job, &view, error, cap);
  *out = view;
  return result;
}
static void native_d3d_release(bk_gpu_backend *b, void *job) {
  native_d3d *p = b->context;
  bk_d3d_frame_free(p->gpu, job);
  p->active--;
}
static void native_d3d_stats(bk_gpu_backend *b, char *out, size_t cap) {
  native_d3d *p = b->context;
  snprintf(out, cap, "D3D11 pipeline=native-C-stream active=%d", p->active);
}
static void native_d3d_close(bk_gpu_backend *b) {
  native_d3d *p = b->context;
  if (p->gpu)
    bk_d3d_progressive_free(p->gpu);
  free(p->source);
  free(p->surface);
  free(p);
  free(b);
}
bk_gpu_backend *bk_gpu_backend_open(const bk_gpu_stream_config *cfg,
                                    char *error, size_t cap) {
  native_d3d *p = calloc(1, sizeof(*p));
  bk_gpu_backend *b = calloc(1, sizeof(*b));
  if (!p || !b) {
    free(p);
    free(b);
    snprintf(error, cap, "native D3D backend allocation failed");
    return NULL;
  }
  *b = (bk_gpu_backend){p,
                        cfg->preprocessing,
                        cfg->reduce,
                        cfg->preprocessing ? 16384 : 2728,
                        cfg->quant,
                        native_d3d_submit,
                        native_d3d_poll,
                        native_d3d_release,
                        native_d3d_stats,
                        native_d3d_close};
  p->source = malloc(cfg->source_bytes + 1);
  p->surface = malloc(cfg->surface_bytes + 1);
  if (!p->source || !p->surface) {
    native_d3d_close(b);
    snprintf(error, cap, "native D3D shader allocation failed");
    return NULL;
  }
  memcpy(p->source, cfg->source, cfg->source_bytes);
  p->source[cfg->source_bytes] = 0;
  p->source_bytes = cfg->source_bytes;
  memcpy(p->surface, cfg->surface, cfg->surface_bytes);
  p->surface[cfg->surface_bytes] = 0;
  p->surface_bytes = cfg->surface_bytes;
  p->preprocessing = cfg->preprocessing;
  p->reduce = cfg->reduce;
  if (native_d3d_open_device(p, 0, 0, error, cap)) {
    native_d3d_close(b);
    return NULL;
  }
  return b;
}
