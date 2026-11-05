#ifndef ANYKVM_RFX_GPU_STREAM_H
#define ANYKVM_RFX_GPU_STREAM_H
#include "../gpuconv/progressive_frame_native.h"
#include "progressive_stream.h"
#include "progressive_damage.h"
/* Platform adapters receive immutable image handles and own all shader work. */
typedef struct {
  const void *data;
  size_t bytes;
} bk_gpu_shader;
typedef struct {
  const char *source, *surface;
  size_t source_bytes, surface_bytes;
  bk_gpu_shader stages[256];
  int reduce, preprocessing, quant;
} bk_gpu_stream_config;
typedef bk_rfx_damage_move bk_gpu_move;
typedef struct {
  int32_t dx, dy;
} bk_gpu_tile_offset;
typedef struct {
  uint64_t stream, previous, sequence, motion_previous;
  int present, width, height, valid, coalesced, motion_present;
  const bk_rfx_damage_rect *rects;
  size_t rect_count;
  const bk_gpu_tile_offset *offsets;
  size_t offset_count;
} bk_gpu_damage;
typedef struct {
  uintptr_t handle, device;
  uint64_t adapter;
  int width, height, source_width, source_height, rotation, nv12, force;
  const uint8_t *pixels;
  size_t bytes;
  const bk_gpu_move *moves;
  size_t move_count;
  bk_gpu_damage damage;
  const uint32_t *parameters;
  size_t words;
} bk_gpu_stream_input;
typedef struct bk_gpu_backend bk_gpu_backend;
struct bk_gpu_backend {
  void *context;
  int preprocessing, reduce, limit, quant;
  int (*submit)(bk_gpu_backend *, const bk_gpu_stream_input *, int, int,
                void **, char *, size_t);
  int (*poll)(bk_gpu_backend *, void *, const bk_progressive_frame_output **,
              char *, size_t);
  void (*release)(bk_gpu_backend *, void *);
  void (*stats)(bk_gpu_backend *, char *, size_t);
  void (*close)(bk_gpu_backend *);
};
bk_gpu_backend *bk_gpu_backend_open(const bk_gpu_stream_config *, char *,
                                    size_t);
typedef struct bk_gpu_stream bk_gpu_stream;
typedef struct bk_gpu_stream_frame bk_gpu_stream_frame;
typedef struct {
  uint32_t first, solid, copies, upgrades, pending, copy_mismatch,
      copy_incomplete, comparisons;
  int error;
} bk_gpu_stream_plan;
bk_gpu_stream *bk_gpu_stream_open(const bk_gpu_stream_config *,
                                  bk_rfx_stream_pool *, char *, size_t);
bk_gpu_stream_frame *bk_gpu_stream_submit(bk_gpu_stream *,
                                          const bk_gpu_stream_input *, int, int,
                                          char *, size_t);
int bk_gpu_stream_info(bk_gpu_stream_frame *, bk_gpu_stream_plan *, char *,
                       size_t);
// Complete RFX packets may borrow their encoded components directly from GPU
// readback storage. All packet/part views expire at the next output read.
typedef struct {
  const bk_rfx_stream_span *parts;
  size_t count, bytes;
  unsigned tiles;
  int kind;
} bk_gpu_stream_packet;
int bk_gpu_stream_next_parts(bk_gpu_stream_frame *, uint32_t, int,
                             const bk_gpu_stream_packet **, size_t *, int *,
                             char *, size_t);
// Returned encoded spans remain valid until the next read or frame release.
// Each read is bounded and contains only packets whose encoding is complete.
int bk_gpu_stream_next(bk_gpu_stream_frame *, uint32_t, int,
                       const bk_rfx_stream_span **, size_t *, int *, char *,
                       size_t);
void bk_gpu_stream_release(bk_gpu_stream_frame *);
void bk_gpu_stream_stats(bk_gpu_stream *, char *, size_t);
int bk_gpu_stream_tile_limit(bk_gpu_stream *);
void bk_gpu_stream_sync(bk_gpu_stream *);
void bk_gpu_stream_close(bk_gpu_stream *);
#endif
