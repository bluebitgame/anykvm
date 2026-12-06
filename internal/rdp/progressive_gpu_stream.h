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
// Capability-selected default: MRT8 on DX10, existing prepared pixels elsewhere.
enum { BK_GPU_PREPROCESS_DX10_MRT8_DEFAULT = 1 << 10 };
// Diagnostic comparison policies; production defaults to culled fallback.
enum { BK_GPU_PREPROCESS_NO_PREVIOUS = 1 << 11,
       BK_GPU_PREPROCESS_PREVIOUS_REFERENCE = 1 << 12 };
typedef struct {
  const char *source, *surface;
  size_t source_bytes, surface_bytes;
  bk_gpu_shader stages[256];
  int reduce, preprocessing, quant; // Low bits: format; bits2/3: contiguous/adaptive; bits8/9: two-row/single triangle.
} bk_gpu_stream_config;
typedef bk_rfx_copy_rect bk_gpu_move;

typedef struct {
  uint64_t stream, previous, sequence;
  int present, width, height, valid, coalesced;
  const bk_rfx_damage_rect *rects;
  size_t rect_count;
  int copy_present;
  uint64_t copy_previous;
  bk_gpu_move copy;
} bk_gpu_damage;
typedef struct {
  uintptr_t handle, device;
  uint64_t adapter;
  int width, height, source_width, source_height, rotation, nv12, force;
  int trust_full_tiles;
  int strict_copy_source;
  const uint8_t *pixels;
  size_t bytes;
  const bk_gpu_move *moves;
  size_t move_count;
  bk_gpu_damage damage;
  const uint32_t *parameters;
  size_t words;
} bk_gpu_stream_input;
typedef struct bk_gpu_backend bk_gpu_backend;
// Retry after outstanding jobs release their device-owned resources.
enum { BK_GPU_SUBMIT_DRAIN = -3 };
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
#if BK_DX10_WAIT_PROFILE
  void (*wait_release)(bk_gpu_backend *, uint64_t *);
#endif
  // Optional blocking completion; called without the stream mutex. It may
  // access only frame-owned state and must publish complete output or an error.
  int (*wait)(bk_gpu_backend *, void *, const bk_progressive_frame_output **,
              char *, size_t);
};
bk_gpu_backend *bk_gpu_backend_open(const bk_gpu_stream_config *, char *,
                                    size_t);
typedef struct bk_gpu_stream bk_gpu_stream;
typedef struct bk_gpu_stream_frame bk_gpu_stream_frame;
typedef struct {
  uint32_t first, solid, copies, upgrades, pending, copy_mismatch,
      copy_incomplete, comparisons;
  uint32_t copy_source_refinements;
  uint32_t copy_rectangles;
 uint32_t trusted_copies;
 uint32_t copy_reference_misses;
	uint32_t comparison_total,comparison_candidates,comparison_actual;
  uint32_t copy_previous_attempts,copy_previous_hits;
  uint32_t motion_non_solid,motion_unchanged;
    uint32_t pass_non_solid[2],pass_success[2];
    uint32_t dual_pass_non_solid[2],dual_pass_success[2];
  uint32_t gray_first;
  uint32_t gray_encoded;
  uint64_t compare_map_ns, export_submit_ns, pixel_copy_calls;
  uint64_t cpu_queue_ns,cpu_analyze_ns,cpu_output_ns;
  uint64_t gpu_ns[4],gpu_split_ns[2];
  uint32_t gpu_valid,gpu_split_valid;
    uint64_t readback_bytes, readback_ns, completion_ns, readback_copies;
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
void bk_gpu_stream_cancel(bk_gpu_stream *);
void bk_gpu_stream_close(bk_gpu_stream *);
#endif
