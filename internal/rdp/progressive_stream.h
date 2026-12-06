#ifndef ANYKVM_RFX_STREAM_H
#define ANYKVM_RFX_STREAM_H
#include "progressive_native.h"
#include "progressive_damage.h"

#include <stdint.h>
typedef struct bk_rfx_stream_pool bk_rfx_stream_pool;
// Advisory admission status for the single ordered GPU producer: -1 stopped,
// 0 full, 1 available. The producer must serialize submissions to this pool.
int bk_rfx_stream_available(bk_rfx_stream_pool *pool);
// Blocking admission for the single GPU producer; cancel before joining it.
int bk_rfx_stream_wait_available(bk_rfx_stream_pool *pool, const int *cancelled);
void bk_rfx_stream_cancel_admission(bk_rfx_stream_pool *pool, int *cancelled);
typedef struct bk_rfx_stream_frame bk_rfx_stream_frame;
typedef struct bk_rfx_stream_input bk_rfx_stream_input;
typedef struct {
  const uint8_t *data;
  size_t bytes;
  int kind;
} bk_rfx_stream_span;
typedef struct {
  const uint8_t *data;
  size_t bytes;
  const uint32_t *ids;
  size_t count;
  int pass;
  unsigned bits;
  int format;
  int action;
  unsigned quality;
} bk_rfx_stream_prepared;
typedef struct {
  uint64_t submitted, started, compared, finished;
  uint32_t tiles, encoded, solid, pending, packets, upgrades, compared_tiles, copies;
  uint32_t copy_source_refinements;
  uint32_t copy_rectangles;
  uint32_t trusted_copies;
	uint32_t comparison_total,comparison_candidates,comparison_actual;
  uint32_t gray_first;
  int error;
} bk_rfx_stream_stats;
/* Inputs are borrowed until input_unused. Output spans expire at the next read
 * or release; the consumer must finish sending each batch before advancing. */
bk_rfx_stream_pool *bk_rfx_stream_open(int workers, int simd, int quant,
                                       int priority);
bk_rfx_stream_frame *bk_rfx_stream_submit(bk_rfx_stream_pool *, const uint8_t *,
                                          size_t, int w, int h, int quality,
                                          int budget, int force, int tolerance,
                                          int format, bk_rfx_stream_input **);
bk_rfx_stream_frame *bk_rfx_stream_submit_damage(bk_rfx_stream_pool *,const uint8_t *,size_t,int,int,int,int,int,int,int,const bk_rfx_damage *,bk_rfx_stream_input **);
/* Prepared tile input bypasses the native comparator. Metadata is copied; pixel
 * bytes are borrowed. */
bk_rfx_stream_frame *bk_rfx_stream_submit_prepared(
    bk_rfx_stream_pool *, const uint8_t *, size_t, int w, int h, int quality,
    int pass, unsigned bits, const uint32_t *, size_t, bk_rfx_stream_input **);
bk_rfx_stream_frame *bk_rfx_stream_submit_prepared3(
    bk_rfx_stream_pool *, int w, int h, int quality,
    const bk_rfx_stream_prepared *, const uint8_t *decision_pairs,
    const uint32_t *colors, uint32_t pending, bk_rfx_stream_input **inputs);
// Copies are pixel-validated unless auxiliary bit 27 explicitly marks a trusted
// rectangle. Trusted copies bypass source completion; coordinates still refer
// to the preceding client surface and must satisfy structural bounds.
bk_rfx_stream_frame *bk_rfx_stream_submit_prepared3_copies(
    bk_rfx_stream_pool *, int w, int h, int quality,
    const bk_rfx_stream_prepared *, const uint8_t *decision_pairs,
    const uint32_t *colors, uint32_t pending, const uint32_t *copy_sources,
    const bk_rfx_copy_rect *copy_rectangle,
    bk_rfx_stream_input **inputs);
int bk_rfx_stream_next(bk_rfx_stream_frame *, uint32_t frame, int first,
                       const bk_rfx_stream_span **, size_t *, int *done);
int bk_rfx_stream_info(bk_rfx_stream_frame *, bk_rfx_stream_stats *,
                       const uint8_t **actions, const uint8_t **qualities,
                       const uint32_t **colors);
const int16_t *bk_rfx_stream_cache(bk_rfx_stream_pool *, size_t *);
int bk_rfx_stream_input_unused(bk_rfx_stream_input *);
void bk_rfx_stream_input_free(bk_rfx_stream_input *);
void bk_rfx_stream_release(bk_rfx_stream_frame *);
void bk_rfx_stream_stop(bk_rfx_stream_pool *);
void bk_rfx_stream_close(bk_rfx_stream_pool *);
void bk_rfx_stream_thread_fixed(int);

#endif
