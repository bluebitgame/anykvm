//go:build darwin && cgo

#include "../gpuconv/progressive_darwin.h"
#include "progressive_gpu_stream.h"
#import <CoreVideo/CoreVideo.h>
#import <Foundation/Foundation.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
static int native_metal_submit(bk_gpu_backend *b, const bk_gpu_stream_input *in,
                               int quality, int budget, void **job, char *error,
                               size_t cap) {
  @autoreleasepool {
    CVPixelBufferRef owned = NULL, pixel = (CVPixelBufferRef)in->handle;
    if (in->pixels) {
      if (in->nv12) {
        snprintf(error, cap, "native Metal pixel upload requires BGRA");
        return -1;
      }
      int w = in->source_width, h = in->source_height;
      if (w < 1 || h < 1 || in->bytes != (size_t)w * h * 4) {
        snprintf(error, cap, "invalid native Metal pixel input");
        return -1;
      }
      NSDictionary *attributes = @{
        (id)kCVPixelBufferIOSurfacePropertiesKey : @{},
        (id)kCVPixelBufferMetalCompatibilityKey : @YES
      };
      if (CVPixelBufferCreate(NULL, w, h, kCVPixelFormatType_32BGRA,
                              (CFDictionaryRef)attributes, &owned)) {
        snprintf(error, cap, "native Metal pixel upload allocation failed");
        return -1;
      }
      CVPixelBufferLockBaseAddress(owned, 0);
      uint8_t *dst = CVPixelBufferGetBaseAddress(owned);
      size_t pitch = CVPixelBufferGetBytesPerRow(owned);
      for (int y = 0; y < h; y++)
        memcpy(dst + y * pitch, in->pixels + (size_t)y * w * 4, (size_t)w * 4);
      CVPixelBufferUnlockBaseAddress(owned, 0);
      pixel = owned;
    }
    uint32_t local[12] = {0};
    const uint32_t *params = in->parameters;
    size_t words = in->words;
    if (pixel && !params) {
      unsigned sw = (unsigned)CVPixelBufferGetWidth(pixel),
               sh = (unsigned)CVPixelBufferGetHeight(pixel);
      unsigned rw = in->source_width > 0
                        ? (unsigned)in->source_width
                        : (in->rotation == 90 || in->rotation == 270 ? sh : sw),
               rh = in->source_height > 0
                        ? (unsigned)in->source_height
                        : (in->rotation == 90 || in->rotation == 270 ? sw : sh);
      unsigned w = in->width, h = in->height, fw = w, fh = h;
      if ((uint64_t)rw * h > (uint64_t)rh * w)
        fh = MAX(1u, (uint32_t)((uint64_t)rh * w / rw));
      else
        fw = MAX(1u, (uint32_t)((uint64_t)rw * h / rh));
      uint32_t value[12] = {
          sw,           sh, 0,  in->rotation,   w, h, (w - fw) / 2,
          (h - fh) / 2, fw, fh, in->force != 0, 0};
      memcpy(local, value, sizeof(local));
      params = local;
      words = 12;
    }
    int result = bk_metal_frame_view_submit(
        b->context, (uintptr_t)pixel, params, words, (uint32_t)b->quant,
        (uint32_t)budget, (uint32_t)quality | (in->nv12 ? 1u << 16 : (b->preprocessing&3)==2 ? 4u<<16 : 0), job,
        error, cap);
    if (owned)
      CVPixelBufferRelease(owned);
    return result;
  }
}
static int native_metal_poll(bk_gpu_backend *b, void *job,
                             const bk_progressive_frame_output **out,
                             char *error, size_t cap) {
  (void)b;
  return bk_metal_frame_view_poll(job, out, error, cap);
}
static int native_metal_wait(bk_gpu_backend *b, void *job,
                             const bk_progressive_frame_output **out,
                             char *error, size_t cap) {
  (void)b;
  return bk_metal_frame_view_wait(job, out, error, cap);
}
static void native_metal_release(bk_gpu_backend *b, void *job) {
  bk_metal_frame_view_free(b->context, job);
}
static void native_metal_stats(bk_gpu_backend *b, char *out, size_t cap) {
  bk_metal_progressive_timing t = {0};
  bk_metal_progressive_take_timing(b->context, &t);
  snprintf(
      out, cap,
      "Metal pipeline=native-C-stream jobs=%llu gpu_avg_ms=%.2f/%.2f "
      "completion_max_ms=%.2f completion_extra_avg_ms=%.2f copy_max_ms=%.2f",
      (unsigned long long)t.jobs, t.base_gpu_total_ms / MAX(1ull, t.base_jobs),
      t.upgrade_gpu_total_ms / MAX(1ull, t.upgrade_jobs), t.wait_ms,
      t.wait_extra_total_ms / MAX(1ull, t.jobs), t.copy_ms);
}
static void native_metal_close(bk_gpu_backend *b) {
  bk_metal_progressive_free(b->context);
  free(b);
}
bk_gpu_backend *bk_gpu_backend_open(const bk_gpu_stream_config *config,
                                    char *error, size_t cap) {
  bk_gpu_backend *b = calloc(1, sizeof(*b));
  if (!b) {
    snprintf(error, cap, "native Metal backend allocation failed");
    return NULL;
  }
  bk_metal_progressive *p = bk_metal_progressive_new_options(
      config->preprocessing ? NULL : config->source,
      config->preprocessing ? 0 : config->source_bytes,
      config->reduce, error, cap);
  if (!p) {
    free(b);
    return NULL;
  }
  if (bk_metal_progressive_surface_init(p, config->surface,
                                        config->surface_bytes, error, cap)) {
    bk_metal_progressive_free(p);
    free(b);
    return NULL;
  }
  *b = (bk_gpu_backend){p,
                        config->preprocessing,
                        config->reduce,
                        config->preprocessing ? 16384 : 2728,
                        config->quant,
                        native_metal_submit,
                        native_metal_poll,
                        native_metal_release,
                        native_metal_stats,
                        native_metal_close};
  b->wait = native_metal_wait;
  return b;
}
