//go:build cgo

#include "progressive_quality.h"
#include "progressive_stream.h"
#include "progressive_packet.h"
#include "progressive_solid.h"
#include "progressive_copy.h"
#include "progressive_thread.h"
#include <stdatomic.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#ifdef __SSE2__
#include <emmintrin.h>
#endif
#define COEFF 12288
#define GROUP 8
#define TARGET 1400
#define ACT_SOLID 1
#define ACT_COPY 2
#define ACT_FIRST 3
#define ACT_UPGRADE 4
struct bk_rfx_stream_input {
  const uint8_t *pixels;
  size_t bytes;
  unsigned refs;
  atomic_int unused;
};
typedef struct buffer {
  uint8_t *data;
  size_t cap;
  struct buffer *next;
} buffer;
typedef struct {
  const uint8_t *data;
  size_t bytes;
  uint32_t id;
} tile_view;
typedef struct {
  anykvm_rfx_rect rects[GROUP];
  uint32_t ids[GROUP];
  int count, pass, ready;
  unsigned bits;
  bk_rfx_stream_input *source;
  size_t indices[GROUP];
  int format;
  uint8_t grayscale[GROUP];
  tile_view tiles[GROUP];
  buffer *storage[GROUP];
  int stores;
} group;
typedef struct packet {
  uint8_t *data;
  size_t bytes;
  int layered, kind;
  struct packet *next;
} packet;
struct bk_rfx_stream_frame {
  bk_rfx_stream_pool *pool;
  bk_rfx_stream_input *input;
  int w, h, quality, budget, force, tolerance, prepared, prepared_pass, format;
  unsigned prepared_bits;
  uint32_t *prepared_ids;
  size_t prepared_count;
  int prepared_three;
  bk_rfx_stream_prepared prep[4];
  bk_rfx_stream_input *sources[4];
  uint32_t provided_pending;
  rfx_mutex_t mutex;
  rfx_cond_t changed;
  group *groups;
  size_t groups_count, workers_left;
  uint8_t *actions, *targets;
  uint32_t *colors;
  bk_rfx_stream_stats stats;
  int analyzed, done, new_pixels;
  bk_rfx_damage damage;
  uint8_t *damage_tiles;
  uint32_t *copy_sources;
  int has_copy;
  bk_rfx_copy_rect copy_rectangle;
  packet *head, *tail, *leased, *staged_head, *staged_tail;
  unsigned staged_count;
  bk_rfx_stream_span *spans;
  size_t spans_cap;
  struct bk_rfx_stream_frame *next;
};
typedef struct {
  bk_rfx_stream_pool *pool;
  int slot;
  void *codec;
  rfx_thread_t thread;
} worker;
struct bk_rfx_stream_pool {
  rfx_mutex_t mutex;
  rfx_cond_t work, queued, available;
  rfx_thread_t coordinator;
  worker workers[4];
  int count, quant, priority, stop, workers_stop, resident, poisoned;
  bk_rfx_stream_frame *head, *tail, *active;
  unsigned epoch;
  atomic_size_t claim;
  buffer *buffers;
  bk_rfx_stream_input *previous;
  bk_rfx_damage_state damage_state;
  int width, height, quality, tolerance, cursor, prepared_mode, format;
  uint8_t *levels;
  uint16_t *difference;
  int16_t *cache;
  size_t tile_count, cache_count;
};
static uint64_t now_ns(void) { return rfx_now_ns(); }
static void input_release(bk_rfx_stream_input *i) {
  if (i && --i->refs == 0) {
    i->pixels = NULL;
    atomic_store_explicit(&i->unused, 1, memory_order_release);
  }
}
int bk_rfx_stream_input_unused(bk_rfx_stream_input *i) {
  return atomic_load_explicit(&i->unused, memory_order_acquire);
}
void bk_rfx_stream_input_free(bk_rfx_stream_input *i) {
  if (!i)
    return;
  if (bk_rfx_stream_input_unused(i))
    free(i);
}
static void policy(int priority) { rfx_thread_policy(priority); }
void bk_rfx_stream_thread_fixed(int n) { policy(n); }
static void fail(bk_rfx_stream_frame *f) {
  rfx_mutex_lock(&f->mutex);
  f->stats.error = 1;
  rfx_cond_broadcast(&f->changed);
  rfx_mutex_unlock(&f->mutex);
}
static buffer *get_buffer(bk_rfx_stream_pool *p) {
  rfx_mutex_lock(&p->mutex);
  buffer *b = p->buffers;
  if (b)
    p->buffers = b->next;
  rfx_mutex_unlock(&p->mutex);
  if (!b)
    b = calloc(1, sizeof(*b));
  return b;
}
static void put_buffer(bk_rfx_stream_pool *p, buffer *b) {
  rfx_mutex_lock(&p->mutex);
  b->next = p->buffers;
  p->buffers = b;
  rfx_mutex_unlock(&p->mutex);
}
static int same_bgr(const uint8_t *a, const uint8_t *b, int stride, int w,
                    int h) {
  for (int y = 0; y < h; y++, a += stride, b += stride) {
    int x = 0;
#ifdef __SSE2__
    const __m128i mask = _mm_set1_epi32(0x00ffffff);
    for (; x + 4 <= w; x += 4) {
      __m128i d = _mm_and_si128(
          _mm_xor_si128(_mm_loadu_si128((const __m128i *)(a + x * 4)),
                        _mm_loadu_si128((const __m128i *)(b + x * 4))),
          mask);
      if (_mm_movemask_epi8(_mm_cmpeq_epi8(d, _mm_setzero_si128())) != 65535)
        return 0;
    }
#endif
    for (; x < w; x++)
      if (a[x * 4] != b[x * 4] || a[x * 4 + 1] != b[x * 4 + 1] ||
          a[x * 4 + 2] != b[x * 4 + 2])
        return 0;
  }
  return 1;
}
static int max_difference(const uint8_t *a, const uint8_t *b, int stride, int w,
                          int h, int limit) {
  int maximum = 0;
  for (int y = 0; y < h; y++, a += stride, b += stride)
    for (int x = 0; x < w; x++) {
      int d = 0;
      for (int c = 0; c < 3; c++)
        d += abs((int)a[x * 4 + c] - b[x * 4 + c]);
      if (d > limit)
        return d;
      if (d > maximum)
        maximum = d;
    }
  return maximum;
}
static uint32_t bgr(const uint8_t *p) {
  return p[0] | (uint32_t)p[1] << 8 | (uint32_t)p[2] << 16;
}
static int solid(const uint8_t *p, int stride, int w, int h, uint32_t color) {
  for (int y = 0; y < h; y++, p += stride)
    for (int x = 0; x < w; x++)
      if (bgr(p + x * 4) != color)
        return 0;
  return 1;
}
/* NV12 comparisons use the original planes and exact chroma pairs, including
 * partial tiles. No compact tile pixels or RGB intermediates are allocated. */
static int same_nv12(const uint8_t *a, const uint8_t *b, int w, int h, int x,
                     int y, int tw, int th) {
  for (int row = 0; row < th; row++)
    if (memcmp(a + (size_t)(y + row) * w + x, b + (size_t)(y + row) * w + x,
               tw))
      return 0;
  int stride = ((w + 1) / 2) * 2;
  size_t base = (size_t)w * h + (size_t)(y / 2) * stride + x;
  for (int row = 0; row < (th + 1) / 2; row++)
    if (memcmp(a + base + (size_t)row * stride, b + base + (size_t)row * stride,
               ((tw + 1) / 2) * 2))
      return 0;
  return 1;
}
static uint32_t nv12_color(const uint8_t *a, int w, int h, int x, int y) {
  size_t uv = (size_t)w * h + (size_t)(y / 2) * (((w + 1) / 2) * 2) + x;
  return a[(size_t)y * w + x] | (uint32_t)a[uv] << 8 |
         (uint32_t)a[uv + 1] << 16;
}
static int solid_nv12(const uint8_t *a, int w, int h, int x, int y, int tw,
                      int th, uint32_t color) {
  for (int row = 0; row < th; row++)
    for (int col = 0; col < tw; col++)
      if (a[(size_t)(y + row) * w + x + col] != (uint8_t)color)
        return 0;
  int stride = ((w + 1) / 2) * 2;
  size_t base = (size_t)w * h + (size_t)(y / 2) * stride + x;
  for (int row = 0; row < (th + 1) / 2; row++)
    for (int col = 0; col < ((tw + 1) / 2) * 2; col += 2)
      if (a[base + (size_t)row * stride + col] != (uint8_t)(color >> 8) ||
          a[base + (size_t)row * stride + col + 1] != (uint8_t)(color >> 16))
        return 0;
  return 1;
}
static int copy_pixels_equal(bk_rfx_stream_frame *f, int sx, int sy, int dx, int dy) {
  const uint8_t *old=f->pool->previous->pixels,*pixels=f->input->pixels;
  int w=f->w;
  if(f->format==ANYKVM_RFX_BGRA)
    return same_bgr(old+((size_t)sy*w+sx)*4,pixels+((size_t)dy*w+dx)*4,w*4,64,64);
  // NV12 translations must preserve the chroma sample grid.
  if((sx|sy)&1)return 0;
  for(int y=0;y<64;y++)
    if(memcmp(old+(size_t)(sy+y)*w+sx,pixels+(size_t)(dy+y)*w+dx,64))return 0;
  int stride=((w+1)/2)*2;size_t base=(size_t)w*f->h;
  for(int y=0;y<32;y++)
    if(memcmp(old+base+(size_t)(sy/2+y)*stride+sx,pixels+base+(size_t)(dy/2+y)*stride+dx,64))return 0;
  return 1;
}
static int prepare_copies(bk_rfx_stream_frame *f) {
  bk_rfx_stream_pool *p=f->pool;
  if(f->prepared||!f->new_pixels||f->force||f->w<64||f->h<64||!p->previous)return 1;
  int ordinary=bk_rfx_copy_available(&f->damage,&p->damage_state);
  bk_rfx_damage rectangles=f->damage;
  int trust=f->damage.trust_full_tiles&&(ordinary||bk_rfx_copy_available(&rectangles,&p->damage_state));
  if(!ordinary&&!trust)return 1;
  f->has_copy=bk_rfx_copy_rectangle(&f->copy_rectangle,&f->damage,f->w,f->h,0);
  if(!f->has_copy)return 1;
  size_t n=p->tile_count;int cols=(f->w+63)/64;
  f->copy_sources=malloc(n*2*sizeof(*f->copy_sources));
  if(!f->copy_sources)return 0;
  if(ordinary)bk_rfx_copy_candidates(f->copy_sources,&f->damage,f->w,f->h);
  else memset(f->copy_sources,255,n*8);
  if(trust) {
    uint32_t *trusted=malloc(n*8);if(!trusted)return 0;
    if(bk_rfx_trusted_candidates(trusted,&f->damage,&p->damage_state,f->w,f->h,0))for(size_t i=0;i<n;i++)if(trusted[i*2]!=UINT32_MAX&&(!f->damage_tiles||f->damage_tiles[i])) {
      f->copy_sources[i*2]=trusted[i*2];f->copy_sources[i*2+1]=trusted[i*2+1];
      f->actions[i]=ACT_COPY;f->colors[i]=0x08000000u;
    }
    free(trusted);
  }
  // Validate every source against the old quality state before any destination
  // changes it. MaxCompression may complete 75% sources before the snapshot.
  for(size_t i=0;i<n;i++) {
	if(f->colors[i]&0x08000000u)continue;
	if(f->damage_tiles && !f->damage_tiles[i])continue;
    uint32_t sx=f->copy_sources[i*2],sy=f->copy_sources[i*2+1];
    if(sx==UINT32_MAX||sx>(unsigned)f->w-64||sy>(unsigned)f->h-64)continue;
    int complete=1;
    for(unsigned y=sy/64;y<=(sy+63)/64;y++)for(unsigned x=sx/64;x<=(sx+63)/64;x++)
      if((p->levels[y*cols+x]!=100 && !(f->quality==25 && p->levels[y*cols+x]==75 && p->cache))||p->difference[y*cols+x])complete=0;
    if(!complete||!copy_pixels_equal(f,sx,sy,(int)(i%cols)*64,(int)(i/cols)*64))continue;
    f->actions[i]=ACT_COPY;
  }
  return 1;
}
static int complete_copy_sources(bk_rfx_stream_frame *f);
static int analyze(bk_rfx_stream_frame *f) {
  bk_rfx_stream_pool *p = f->pool;
  if (!f->prepared && !f->input->pixels) {
    if (!p->previous || p->prepared_mode || p->width != f->w ||
        p->height != f->h || p->quality != f->quality ||
        p->format != f->format || f->force)
      return 0;
    input_release(f->input);
    f->input = p->previous;
    f->input->refs++;
  }
  int cols = (f->w + 63) / 64, n = cols * ((f->h + 63) / 64);
  int reset = p->width != f->w || p->height != f->h ||
              p->quality != f->quality || p->tolerance != f->tolerance ||
              p->prepared_mode != f->prepared || p->format != f->format;
  if (reset) {
    free(p->levels);
    free(p->difference);
    free(p->cache);
    p->levels = calloc(n, 1);
    p->difference = calloc(n, sizeof(uint16_t));
    p->cache = NULL;
    p->cache_count = 0;
    p->cursor = 0;
    p->tile_count = n;
    f->force = 1;
  }
  if (!p->levels || !p->difference)
    return 0;
  if (reset && f->prepared) {
    input_release(p->previous);
    p->previous = NULL;
  }
  if (f->quality < 100 && !p->cache) {
    p->cache_count = (size_t)n * COEFF;
    p->cache = calloc(p->cache_count, sizeof(int16_t));
    if (!p->cache)
      return 0;
  }
  if (f->force) {
    memset(p->levels, 0, n);
    memset(p->difference, 0, n * sizeof(uint16_t));
    p->cursor = 0;
  }
  if(!f->prepared&&f->new_pixels&&!f->force&&f->damage.valid) {
    int fw=f->w,fh=f->h,sw=f->damage.width,sh=f->damage.height;
    if(sw>0&&sh>0){if((int64_t)sw*f->h>(int64_t)sh*f->w)fh=(int64_t)sh*f->w/sw;else fw=(int64_t)sw*f->h/sh;}
    if(fw<1)fw=1;if(fh<1)fh=1;
    f->damage_tiles=malloc(n);
    if(!f->damage_tiles)return 0;
    if(!bk_rfx_damage_candidates(f->damage_tiles,&p->damage_state,&f->damage,f->w,f->h,0,(f->w-fw)/2,(f->h-fh)/2,fw,fh,f->force)) {free(f->damage_tiles);f->damage_tiles=NULL;}
  }
  if(!f->prepared && f->new_pixels) {
    f->stats.comparison_total=n;
    for(int id=0;id<n;id++)if(!f->damage_tiles||f->damage_tiles[id])f->stats.comparison_candidates++;
  }
  if (!f->prepared_three) {
    f->actions = calloc(n, 1);
    f->targets = calloc(n, 1);
    f->colors = calloc(n, sizeof(uint32_t));
  }
  f->groups = calloc(((size_t)n + GROUP - 1) / GROUP + 4, sizeof(group));
  if (!f->actions || !f->targets || !f->colors || !f->groups)
    return 0;
  if(!prepare_copies(f))return 0;
  f->stats.copy_rectangles=f->has_copy;
  if(!f->prepared_three && f->quality==25 && !complete_copy_sources(f))return 0;
  if (f->prepared_three) {
    if(!complete_copy_sources(f))return 0;
    // Check all old sources before any destination or refinement changes state.
    for (int id = 0; id < n; id++) if (f->actions[id] == ACT_COPY && !(f->colors[id]&0x08000000u)) {
      unsigned sx=f->copy_sources[id*2],sy=f->copy_sources[id*2+1];
      for(unsigned y=sy/64;y<=(sy+63)/64;y++)
        for(unsigned x=sx/64;x<=(sx+63)/64;x++)
          if(p->levels[y*cols+x]!=100 || p->difference[y*cols+x])return 0;
    }
    for (int pass = 0; pass < (int)bk_progressive_pass_count(f->quality); pass++) {
      bk_rfx_stream_prepared *d = &f->prep[pass];
      group *g = NULL;
      for (size_t i = 0; i < d->count; i++) {
        unsigned id = d->ids[i];
        if (d->pass == ANYKVM_RFX_UPGRADE &&
            p->levels[id] != bk_progressive_previous_quality(d->bits))
          return 0;
        if (!g || g->count == GROUP) {
          g = &f->groups[f->groups_count++];
          g->pass = d->pass;
          g->bits = d->bits;
          g->source = f->sources[pass];
          g->format = d->format;
        }
        int x = id % cols * 64, y = id / cols * 64;
        g->grayscale[g->count]=d->pass!=ANYKVM_RFX_UPGRADE &&
            (d->format==ANYKVM_RFX_BGRA||d->format==ANYKVM_RFX_ICT8_PLANES||d->format==ANYKVM_RFX_ICT8_TRANSPOSED) &&
            (f->colors[id]&BK_PROGRESSIVE_FIRST_GRAY)!=0;
        f->stats.gray_first+=g->grayscale[g->count];
        g->indices[g->count] = i;
        g->ids[g->count] = id;
        g->rects[g->count++] = (anykvm_rfx_rect){
            x, y, f->w - x < 64 ? f->w - x : 64, f->h - y < 64 ? f->h - y : 64};
        p->levels[id] = bk_progressive_pass_quality(d->bits);
        f->stats.encoded++;
      }
    }
    f->stats.pending = f->provided_pending;
    for (int id = 0; id < n; id++)
      if (f->actions[id] == ACT_SOLID || f->actions[id] == ACT_COPY) {
        p->levels[id] = 100;
        p->difference[id] = 0;
        if (f->actions[id] == ACT_COPY) {
          f->stats.copies++;
          if(f->colors[id]&0x08000000u)f->stats.trusted_copies++;
          if(p->cache)memset(p->cache+(size_t)id*COEFF,0,COEFF*sizeof(*p->cache));
        } else f->stats.solid++;
      }
  } else {
    if (f->prepared) {
      for (size_t j = 0; j < f->prepared_count; j++) {
        unsigned id = f->prepared_ids[j];
        if (id >= (unsigned)n)
          return 0;
        f->actions[id] =
            f->prepared_pass == ANYKVM_RFX_UPGRADE ? ACT_UPGRADE : ACT_FIRST;
        f->targets[id] = bk_progressive_pass_quality(f->prepared_bits);
      }
    } else
      for (int id = 0; id < n; id++) {
        if(f->actions[id]==ACT_COPY&&(f->colors[id]&0x08000000u)) {
          p->levels[id]=100;p->difference[id]=0;f->stats.copies++;f->stats.trusted_copies++;
          if(f->stats.comparison_candidates)f->stats.comparison_candidates--;
          continue;
        }
        if(f->new_pixels&&(!f->damage_tiles||f->damage_tiles[id]))f->stats.comparison_actual++;
        int copy_candidate=f->actions[id]==ACT_COPY;
        if(copy_candidate){p->levels[id]=100;p->difference[id]=0;f->stats.copies++;continue;}
        f->actions[id]=0;
        int x = id % cols * 64, y = id / cols * 64,
            tw = f->w - x < 64 ? f->w - x : 64,
            th = f->h - y < 64 ? f->h - y : 64;
        const uint8_t *src =
            f->input->pixels +
            ((size_t)y * f->w + x) * (f->format == ANYKVM_RFX_NV12 ? 1 : 4);
        int changed = f->force || !p->previous || reset ||
            (f->has_copy && f->copy_sources && f->copy_sources[id*2]!=UINT32_MAX);
        int delta = 0;
        if(!changed&&(!f->new_pixels||(f->damage_tiles&&!f->damage_tiles[id])))delta=p->difference[id];
        else if (!changed) {
          f->stats.compared_tiles++;
          const uint8_t *old =
              p->previous->pixels +
              ((size_t)y * f->w + x) * (f->format == ANYKVM_RFX_NV12 ? 1 : 4);
          if (f->format == ANYKVM_RFX_NV12
                  ? !same_nv12(p->previous->pixels, f->input->pixels, f->w,
                               f->h, x, y, tw, th)
                  : !same_bgr(old, src, f->w * 4, tw, th)) {
            if (!f->tolerance)
              changed = 1;
            else {
              delta = p->difference[id] +
                      max_difference(old, src, f->w * 4, tw, th,
                                     f->tolerance - p->difference[id]);
              changed = delta > f->tolerance;
            }
          } else
            delta = p->difference[id];
        }
        p->difference[id] =
            (uint16_t)(delta > f->tolerance ? f->tolerance + 1 : delta);
        if (changed) {
          uint32_t color = f->format == ANYKVM_RFX_NV12
                               ? nv12_color(f->input->pixels, f->w, f->h, x, y)
                               : bgr(src);
          f->colors[id] = color;
          p->difference[id] = 0;
          if (f->format == ANYKVM_RFX_NV12
                  ? solid_nv12(f->input->pixels, f->w, f->h, x, y, tw, th,
                               color)
                  : solid(src, f->w * 4, tw, th, color)) {
            f->actions[id] = ACT_SOLID;
            p->levels[id] = 100;
            f->stats.solid++;
          } else if(copy_candidate) {
            f->actions[id]=ACT_COPY;
            p->levels[id]=100;
            f->stats.copies++;
          } else {
            f->actions[id] = ACT_FIRST;
            f->targets[id] = f->quality;
          }
        } else if(copy_candidate&&p->levels[id]!=100) {
          // Copy can complete an unchanged partial-quality destination. Stale
          // destination coefficients remain unreachable until a new FIRST.
          f->actions[id]=ACT_COPY;p->levels[id]=100;p->difference[id]=0;
          f->stats.copies++;
        } else if (p->levels[id] == 25 || p->levels[id] == 50 || p->levels[id] == 75) {
          f->actions[id] = ACT_UPGRADE;
          f->targets[id] = p->levels[id] + 25;
        }
      }
    int budget = f->quality == 100 ? 0 : f->budget;
    for (int pass = 0; pass < (int)bk_progressive_pass_count(f->quality); pass++) {
      int target = bk_progressive_pass_target(f->quality,pass);
      int start = pass ? p->cursor : 0;
      group *g = NULL;
      for (int j = 0; j < n; j++) {
        int id = (start + j) % n;
        if (f->actions[id] != (pass ? ACT_UPGRADE : ACT_FIRST) ||
            f->targets[id] != target || (!f->prepared && pass && budget == 0))
          continue;
        if (!g || g->count == GROUP) {
          g = &f->groups[f->groups_count++];
          g->pass = pass               ? ANYKVM_RFX_UPGRADE
                    : f->quality < 100 ? ANYKVM_RFX_FIRST
                                       : ANYKVM_RFX_SIMPLE;
          g->bits = pass               ? bk_progressive_pass_bits(f->quality,pass)
                    : f->quality < 100 ? bk_progressive_pass_bits(f->quality,0)
                                       : 0;
        }
        int x = id % cols * 64, y = id / cols * 64;
        g->ids[g->count] = id;
        g->rects[g->count++] = (anykvm_rfx_rect){
            x, y, f->w - x < 64 ? f->w - x : 64, f->h - y < 64 ? f->h - y : 64};
        p->levels[id] = target;
        f->stats.encoded++;
        if (pass && !f->prepared) {
          budget--;
          p->cursor = (id + 1) % n;
        }
      }
    }
    for (int id = 0; id < n; id++) {
      if (p->levels[id] == 25 || p->levels[id] == 50 || p->levels[id] == 75)
        f->stats.pending++;
      if (f->actions[id] == ACT_UPGRADE && p->levels[id] != f->targets[id]) {
        f->actions[id] = 0;
        f->targets[id] = 0;
      }
    }
  }
  if (!f->prepared) {
    if(f->new_pixels)bk_rfx_damage_commit(&p->damage_state,&f->damage);
    f->input->refs++;
    bk_rfx_stream_input *old = p->previous;
    p->previous = f->input;
    input_release(old);
  }
  p->width = f->w;
  p->height = f->h;
  p->quality = f->quality;
  p->tolerance = f->tolerance;
  p->prepared_mode = f->prepared;
  p->format = f->format;
  f->stats.tiles = n;
  for (int id = 0; id < n; id++)
    if (f->actions[id] == ACT_UPGRADE)
      f->stats.upgrades++;
  return 1;
}
static uint32_t u32(const uint8_t *p) {
  return p[0] | (uint32_t)p[1] << 8 | (uint32_t)p[2] << 16 |
         (uint32_t)p[3] << 24;
}
static void w16(uint8_t *p, unsigned n) {
  p[0] = n;
  p[1] = n >> 8;
}
static void w32(uint8_t *p, uint32_t n) {
  w16(p, n);
  w16(p + 2, n >> 16);
}
static int execute(worker *w, bk_rfx_stream_frame *f, group *g) {
  bk_rfx_stream_pool *p = w->pool;
  const uint8_t *out = NULL;
  size_t bytes = 0;
  char error[512];
  int ok;
  if (!f->prepared) {
    ok = bk_rfx_run_tiles(w->codec, f->input->pixels, f->input->bytes,
                          f->format, f->w, f->h, g->rects, g->count, g->pass,
                          g->bits, p->cache, p->cache_count, &out, &bytes,
                          error, sizeof(error));
    if (!ok)
      return 0;
    buffer *b = get_buffer(p);
    if (!b)
      return 0;
    bk_rfx_exchange_output(w->codec, &b->data, &b->cap);
    g->storage[g->stores++] = b;
    size_t pos = 0;
    for (int i = 0; i < g->count; i++) {
      if (bytes - pos < 6)
        return 0;
      size_t n = u32(b->data + pos + 2);
      if (n < 6 || n > bytes - pos)
        return 0;
      g->tiles[i] = (tile_view){b->data + pos, n, g->ids[i]};
      pos += n;
    }
    return pos == bytes;
  }
  for (int i = 0; i < g->count; i++) {
    size_t index = 0;
    if (f->prepared_three)
      index = g->indices[i];
    else {
      while (index < f->prepared_count && f->prepared_ids[index] != g->ids[i])
        index++;
      if (index == f->prepared_count)
        return 0;
    }
    anykvm_rfx_rect rect = {0, 0, 64, 64};
    int16_t *cache = g->bits ? p->cache + (size_t)g->ids[i] * COEFF : NULL;
    size_t tile_bytes = bk_rfx_input_tile_bytes(g->format);
    bk_rfx_stream_input *source = f->prepared_three ? g->source : f->input;
    const uint8_t *src = g->pass == ANYKVM_RFX_UPGRADE
                             ? NULL
                             : source->pixels + index * tile_bytes;
    ok =
        bk_rfx_run_tiles(w->codec, src, src ? tile_bytes : 0,
                         g->format|(g->grayscale[i]?ANYKVM_RFX_GRAYSCALE:0), 64, 64,
                         &rect, 1, g->pass, g->bits, cache, cache ? COEFF : 0,
                         &out, &bytes, error, sizeof(error));
    if (!ok)
      return 0;
    buffer *b = get_buffer(p);
    if (!b)
      return 0;
    bk_rfx_exchange_output(w->codec, &b->data, &b->cap);
    g->storage[g->stores++] = b;
    w16(b->data + 9, g->rects[i].x / 64);
    w16(b->data + 11, g->rects[i].y / 64);
    g->tiles[i] = (tile_view){b->data, bytes, g->ids[i]};
  }
  return 1;
}
static void *worker_main(void *arg) {
  worker *w = arg;
  bk_rfx_stream_pool *p = w->pool;
  policy(p->priority);
  unsigned epoch = 0;
  rfx_mutex_lock(&p->mutex);
  for (;;) {
    while (!p->workers_stop && epoch == p->epoch)
      rfx_cond_wait(&p->work, &p->mutex);
    if (p->workers_stop)
      break;
    epoch = p->epoch;
    bk_rfx_stream_frame *f = p->active;
    rfx_mutex_unlock(&p->mutex);
    for (;;) {
      size_t index = atomic_fetch_add(&p->claim, 1);
      if (index >= f->groups_count)
        break;
      group *g = &f->groups[index];
      int ok = execute(w, f, g);
      rfx_mutex_lock(&f->mutex);
      if (!ok)
        f->stats.error = 1;
      g->ready = 1;
      rfx_cond_broadcast(&f->changed);
      rfx_mutex_unlock(&f->mutex);
    }
    rfx_mutex_lock(&f->mutex);
    f->workers_left--;
    rfx_cond_broadcast(&f->changed);
    rfx_mutex_unlock(&f->mutex);
    rfx_mutex_lock(&p->mutex);
  }
  rfx_mutex_unlock(&p->mutex);
  return NULL;
}
static int publish(bk_rfx_stream_frame *f, tile_view *tiles, int count,
                   int pass, unsigned bits) {
  if (!count)
    return 1;
  int layered = pass != ANYKVM_RFX_SIMPLE;
  size_t payload = 0;
  for (int i = 0; i < count; i++)
    payload += tiles[i].bytes;
  size_t header = 12 + 6 + 12 + 8 * count + 5 + (layered ? 16 : 0),
         bytes = header + payload + 6;
  packet *q = calloc(1, sizeof(*q));
  if (!q)
    return 0;
  q->data = malloc(bytes + 22);
  if (!q->data) {
    free(q);
    return 0;
  }
  q->bytes = bytes;
  q->layered = layered;
  uint8_t *d = q->data + 22;
  uint32_t ids[GROUP];
  for(int i=0;i<count;i++)ids[i]=tiles[i].id;
  size_t o=bk_rfx_packet_region(d,f->w,f->h,f->pool->quant,bits,layered,1,0,ids,(size_t)count,payload);
  for (int i = 0; i < count; i++) {
    memcpy(d + o, tiles[i].data, tiles[i].bytes);
    o += tiles[i].bytes;
  }
  w16(d + o, 0xccc2);
  w32(d + o + 2, 6);
  if (f->staged_tail)
    f->staged_tail->next = q;
  else
    f->staged_head = q;
  f->staged_tail = q;
  f->staged_count++;
  return 1;
}
static void commit_packets(bk_rfx_stream_frame *f) {
  if (!f->staged_head)
    return;
  rfx_mutex_lock(&f->mutex);
  if (f->tail)
    f->tail->next = f->staged_head;
  else
    f->head = f->staged_head;
  f->tail = f->staged_tail;
  f->stats.packets += f->staged_count;
  f->staged_head = f->staged_tail = NULL;
  f->staged_count = 0;
  rfx_cond_broadcast(&f->changed);
  rfx_mutex_unlock(&f->mutex);
}
static unsigned clamp8(int x) { return x < 0 ? 0 : x > 255 ? 255 : x; }
// The previous frame's workers have finished. Complete only verified Copy
// sources before new FIRST jobs can overwrite their coefficient caches.
static int complete_copy_sources(bk_rfx_stream_frame *f) {
  bk_rfx_stream_pool *p=f->pool;
  size_t n=p->tile_count;unsigned cols=(f->w+63)/64;
  int have_copy=0;for(size_t i=0;i<n;i++)have_copy|=f->actions[i]==ACT_COPY&&!(f->colors[i]&0x08000000u);
  if(!have_copy)return 1;
  uint8_t *needed=calloc(n,1);if(!needed)return 0;
  for(size_t i=0;i<n;i++)if(f->actions[i]==ACT_COPY && !(f->colors[i]&0x08000000u)) {
    if(!f->copy_sources){free(needed);return 0;}
    unsigned sx=f->copy_sources[i*2],sy=f->copy_sources[i*2+1];
    for(unsigned y=sy/64;y<=(sy+63)/64;y++)for(unsigned x=sx/64;x<=(sx+63)/64;x++) {
      size_t id=y*cols+x;
      if(p->difference[id] || (f->quality==25 && p->levels[id]<75) || (p->levels[id]!=25 && p->levels[id]!=50 && p->levels[id]!=75 && p->levels[id]!=100)) {free(needed);return 0;}
      if(p->levels[id]!=100)needed[id]=1;
    }
  }
  for(size_t i=0;i<n;i++)if(needed[i])f->stats.copy_source_refinements++;
  if(f->stats.copy_source_refinements&&!p->cache){free(needed);return 0;}
  for(unsigned stage=1;stage<bk_progressive_pass_count(f->quality);stage++) {
    tile_view tiles[GROUP];buffer *storage[GROUP];int count=0,ok=1;
    for(size_t id=0;id<n;id++)if(needed[id]&&p->levels[id]==(f->quality==25?stage*25:stage==1?50:75)) {
      const uint8_t *out=NULL;size_t bytes=0;char error[512];
      anykvm_rfx_rect rect={0,0,64,64};
      if(!bk_rfx_run_tiles(p->workers[0].codec,NULL,0,f->format,64,64,&rect,1,
          ANYKVM_RFX_UPGRADE,bk_progressive_pass_bits(f->quality,stage),p->cache+id*COEFF,COEFF,&out,&bytes,error,sizeof(error))) {ok=0;break;}
      buffer *b=get_buffer(p);if(!b){ok=0;break;}
      bk_rfx_exchange_output(p->workers[0].codec,&b->data,&b->cap);
      w16(b->data+9,id%cols);w16(b->data+11,id/cols);
      storage[count]=b;tiles[count++]=(tile_view){b->data,bytes,(uint32_t)id};
      p->levels[id]=bk_progressive_pass_target(f->quality,stage);
      if(count==GROUP) {
        ok=publish(f,tiles,count,ANYKVM_RFX_UPGRADE,bk_progressive_pass_bits(f->quality,stage));
        commit_packets(f);
        for(int i=0;i<count;i++)put_buffer(p,storage[i]);count=0;
        if(!ok)break;
      }
    }
    if(ok&&count)ok=publish(f,tiles,count,ANYKVM_RFX_UPGRADE,bk_progressive_pass_bits(f->quality,stage));
    commit_packets(f);
    for(int i=0;i<count;i++)put_buffer(p,storage[i]);
    if(!ok){free(needed);return 0;}
  }
  free(needed);return 1;
}
static uint32_t solid_color(bk_rfx_stream_frame *f, size_t id) {
  uint32_t c = f->colors[id];
  if (f->format == ANYKVM_RFX_NV12) {
    int y = 298 * ((int)(c & 255) - 16), u = (int)((c >> 8) & 255) - 128,
        v = (int)((c >> 16) & 255) - 128;
    return 0xff000000 | clamp8((y + 541 * u + 128) >> 8) |
           (clamp8((y - 55 * u - 136 * v + 128) >> 8) << 8) |
           (clamp8((y + 459 * v + 128) >> 8) << 16);
  }
  return c | 0xff000000;
}
static int pack_copies(bk_rfx_stream_frame *f) {
  if(!f->has_copy)return 1;
  packet *q=calloc(1,sizeof(*q));if(!q)return 0;
  q->data=calloc(22+26,1);if(!q->data){free(q);return 0;}
  bk_rfx_copy_rect m=f->copy_rectangle;
  q->kind=1;q->bytes=26;
  bk_rfx_packet_copy(q->data+22,1,1,m.source_x,m.source_y,m.width,m.height,m.destination_x,m.destination_y);
  f->staged_head=f->staged_tail=q;f->staged_count=1;commit_packets(f);return 1;
}
static int stream_solid_read(void *owner,size_t id,uint32_t *color) {
  bk_rfx_stream_frame *f=owner;
  if(f->actions[id]!=ACT_SOLID)return 0;
  *color=solid_color(f,id);return 1;
}
static int pack_solids(bk_rfx_stream_frame *f) {
  if(!f->stats.solid)return 1;
  size_t count=0;
  bk_rfx_solid_rect *rects=bk_rfx_solid_merge(f->w,f->h,stream_solid_read,f,&count);
  if(!rects)return 0;
  for(size_t begin=0;begin<count;) {
    size_t end=begin+1;while(end<count&&rects[end].color==rects[begin].color)end++;
    packet *q=calloc(1,sizeof(*q));
    if(!q){free(rects);return 0;}
    q->bytes=16+(end-begin)*8;q->data=calloc(q->bytes+22,1);
    if(!q->data){free(q);free(rects);return 0;}
    q->kind=1;uint8_t *d=q->data+22;
    w16(d,4);w16(d+2,0);w32(d+4,q->bytes);w16(d+8,1);
    w32(d+10,rects[begin].color);w16(d+14,end-begin);
    for(size_t i=begin;i<end;i++) {
      anykvm_rfx_rect a=rects[i].rect;size_t offset=16+(i-begin)*8;
      w16(d+offset,a.x);w16(d+offset+2,a.y);
      w16(d+offset+4,a.x+a.width);w16(d+offset+6,a.y+a.height);
    }
    if(f->staged_tail)f->staged_tail->next=q;else f->staged_head=q;
    f->staged_tail=q;f->staged_count++;begin=end;
  }
  free(rects);commit_packets(f);return 1;
}
static int pack_frame(bk_rfx_stream_frame *f) {
  tile_view pending[GROUP];
  int count = 0, pass = -1;
  unsigned bits = 0;
  size_t payload = 0;
  for (size_t index = 0; index < f->groups_count; index++) {
    group *g = &f->groups[index];
    rfx_mutex_lock(&f->mutex);
    int ready = g->ready;
    rfx_mutex_unlock(&f->mutex);
    if (count && (!ready || g->pass != pass || g->bits != bits)) {
      if (!publish(f, pending, count, pass, bits))
        return 0;
      count = 0;
      payload = 0;
    }
    commit_packets(f);
    rfx_mutex_lock(&f->mutex);
    while (!g->ready)
      rfx_cond_wait(&f->changed, &f->mutex);
    int error = f->stats.error;
    rfx_mutex_unlock(&f->mutex);
    if (error)
      return 0;
    for (int i = 0; i < g->count; i++) {
      pending[count++] = g->tiles[i];
      payload += g->tiles[i].bytes;
      pass = g->pass;
      bits = g->bits;
      if (count == GROUP || 64 + count * 34 + payload >= TARGET) {
        if (!publish(f, pending, count, pass, bits))
          return 0;
        count = 0;
        payload = 0;
      }
    }
    commit_packets(f); /* Publish all packets from an already-ready group in one
                          handoff. */
  }
  int ok = !count || publish(f, pending, count, pass, bits);
  commit_packets(f);
  return ok;
}
static void *coordinate(void *arg) {
  bk_rfx_stream_pool *p = arg;
  policy(p->priority);
  rfx_mutex_lock(&p->mutex);
  for (;;) {
    while (!p->head && !p->stop)
      rfx_cond_wait(&p->queued, &p->mutex);
    if (!p->head && p->stop)
      break;
    bk_rfx_stream_frame *f = p->head;
    p->head = f->next;
    if (!p->head)
      p->tail = NULL;
    rfx_mutex_unlock(&p->mutex);
    f->stats.started = now_ns();
    int ok = !p->poisoned && analyze(f);
    f->stats.compared = now_ns();
    rfx_mutex_lock(&f->mutex);
    f->analyzed = 1;
    if (!ok)
      f->stats.error = 1;
    rfx_cond_broadcast(&f->changed);
    rfx_mutex_unlock(&f->mutex);
    if (ok && (!pack_copies(f) || !pack_solids(f))) {
      fail(f);
      ok = 0;
    }
    if (ok) {
      rfx_mutex_lock(&p->mutex);
      p->active = f;
      atomic_store(&p->claim, 0);
      f->workers_left = p->count;
      p->epoch++;
      rfx_cond_broadcast(&p->work);
      rfx_mutex_unlock(&p->mutex);
      if (!pack_frame(f))
        fail(f);
      rfx_mutex_lock(&f->mutex);
      while (f->workers_left)
        rfx_cond_wait(&f->changed, &f->mutex);
      rfx_mutex_unlock(&f->mutex);
    }
    for (size_t g = 0; g < f->groups_count; g++)
      for (int j = 0; j < f->groups[g].stores; j++)
        put_buffer(p, f->groups[g].storage[j]);
    if (f->prepared_three) {
      for (int i = 0; i < 4; i++) {
        input_release(f->sources[i]);
        f->sources[i] = NULL;
      }
    } else
      input_release(f->input);
    f->input = NULL;
    rfx_mutex_lock(&f->mutex);
    f->stats.finished = now_ns();
    f->done = 1;
    int failed = f->stats.error;
    rfx_cond_broadcast(&f->changed);
    rfx_mutex_unlock(&f->mutex);
    rfx_mutex_lock(&p->mutex);
    if (failed) {
      p->poisoned = 1;
      rfx_cond_broadcast(&p->available);
    }
  }
  input_release(p->previous);
  p->previous = NULL;
  rfx_mutex_unlock(&p->mutex);
  return NULL;
}
bk_rfx_stream_pool *bk_rfx_stream_open(int count, int simd, int quant,
                                       int priority) {
  if (count < 1 || count > 4 || quant < 6 || quant > 15)
    return NULL;
  bk_rfx_stream_pool *p = calloc(1, sizeof(*p));
  if (!p)
    return NULL;
  p->quant = quant;
  p->priority = priority;
  rfx_mutex_init(&p->mutex, NULL);
  rfx_cond_init(&p->work, NULL);
  rfx_cond_init(&p->queued, NULL);
  rfx_cond_init(&p->available, NULL);
  for (int i = 0; i < count; i++) {
    worker *w = &p->workers[i];
    w->pool = p;
    w->slot = i;
    char error[512];
    w->codec = bk_rfx_open(error, sizeof(error));
    if (!w->codec || !bk_rfx_set_simd(w->codec, simd) ||
        !bk_rfx_set_quantization(w->codec, quant))
      goto bad;
    if (rfx_thread_create(&w->thread, NULL, worker_main, w))
      goto bad;
    p->count++;
  }
  if (rfx_thread_create(&p->coordinator, NULL, coordinate, p))
    goto bad;
  return p;
bad:
  rfx_mutex_lock(&p->mutex);
  p->workers_stop = 1;
  rfx_cond_broadcast(&p->work);
  rfx_mutex_unlock(&p->mutex);
  for (int i = 0; i < p->count; i++)
    rfx_thread_join(p->workers[i].thread, NULL);
  for (int i = 0; i < count; i++)
    if (p->workers[i].codec)
      bk_rfx_close(p->workers[i].codec);
  rfx_cond_destroy(&p->work);
  rfx_cond_destroy(&p->queued);
  rfx_cond_destroy(&p->available);
  rfx_mutex_destroy(&p->mutex);
  free(p);
  return NULL;
}
static bk_rfx_stream_frame *
submit(bk_rfx_stream_pool *p, const uint8_t *pixels, size_t bytes, int w, int h,
       int quality, int budget, int force, int tolerance, int prepared,
       int pass, unsigned bits, int format, const uint32_t *ids, size_t count,
       bk_rfx_stream_input **input, const bk_rfx_damage *damage, int enqueue) {
  if (!p || w < 1 || h < 1 || w > 8192 || h > 8192 ||
      w * (size_t)h > 16 * 1024 * 1024 || (quality != 25 && quality != 50 && quality != 100) ||
      budget < 0 || budget > 16384 || tolerance < 0 || tolerance > 765 ||
      format < 0 || format == 3 || format > (prepared ? ANYKVM_RFX_ICT8_TRANSPOSED : ANYKVM_RFX_NV12) || (format == ANYKVM_RFX_NV12 && tolerance) ||
      bytes != (prepared ? count * 16384
                : pixels
                    ? (format == ANYKVM_RFX_NV12
                           ? (size_t)w * h + 2 * ((w + 1) / 2) * ((h + 1) / 2)
                           : (size_t)w * h * 4)
                    : 0))
    return NULL;
  bk_rfx_stream_frame *f = calloc(1, sizeof(*f));
  bk_rfx_stream_input *i = calloc(1, sizeof(*i));
  if (!f || !i) {
    if(f){free((void *)f->damage.rects);free(f->damage_tiles);free(f->copy_sources);}
    free(f);
    free(i);
    return NULL;
  }
  i->pixels = pixels;
  i->bytes = bytes;
  i->refs = 1;
  f->input = i;
  f->pool = p;
  f->w = w;
  f->h = h;
  f->quality = quality;
  f->budget = budget;
  f->force = force;
  f->tolerance = tolerance;
  f->prepared = prepared;
  f->format = format;
  f->prepared_pass = pass;
  f->prepared_bits = bits;
  f->prepared_count = count;
  f->stats.submitted = now_ns();
  if (count) {
    f->prepared_ids = malloc(count * sizeof(uint32_t));
    if (!f->prepared_ids) {
      free(i);
      free((void *)f->damage.rects);free(f->damage_tiles);free(f->copy_sources);
  free(f);
      return NULL;
    }
    memcpy(f->prepared_ids, ids, count * sizeof(uint32_t));
  }
  f->new_pixels=pixels!=NULL;
  if(damage&&pixels) {
    f->damage=*damage;f->damage.rects=NULL;
    if(damage->rect_count<=16384&&(!damage->rect_count||damage->rects)) {
      if(damage->rect_count){f->damage.rects=malloc(damage->rect_count*sizeof(*damage->rects));if(f->damage.rects)memcpy((void *)f->damage.rects,damage->rects,damage->rect_count*sizeof(*damage->rects));else f->damage.valid=0;}
    } else f->damage.valid=0;
  }
  rfx_mutex_init(&f->mutex, NULL);
  rfx_cond_init(&f->changed, NULL);
  if (!enqueue) {
    *input = i;
    return f;
  }
  rfx_mutex_lock(&p->mutex);
  if (p->stop || p->resident >= 2) {
    rfx_mutex_unlock(&p->mutex);
    rfx_mutex_destroy(&f->mutex);
    rfx_cond_destroy(&f->changed);
    free(f->prepared_ids);
    free((void *)f->damage.rects);free(f->damage_tiles);free(f->copy_sources);
  free(f);
    free(i);
    return NULL;
  }
  p->resident++;
  if (p->tail)
    p->tail->next = f;
  else
    p->head = f;
  p->tail = f;
  rfx_cond_signal(&p->queued);
  rfx_mutex_unlock(&p->mutex);
  *input = i;
  return f;
}
int bk_rfx_stream_available(bk_rfx_stream_pool *p) {
  if (!p) return -1;
  rfx_mutex_lock(&p->mutex);
  int status = p->stop || p->poisoned ? -1 : p->resident < 2;
  rfx_mutex_unlock(&p->mutex);
  return status;
}
// The ordered GPU producer waits on the same mutex that protects residency.
// The cancellation token belongs to this producer and is protected by the CPU
// pool mutex. Cancelling it leaves other producers and queued CPU work intact.
int bk_rfx_stream_wait_available(bk_rfx_stream_pool *p, const int *cancelled) {
  if (!p) return -1;
  rfx_mutex_lock(&p->mutex);
  while (p->resident >= 2 && !p->stop && !p->poisoned && !(cancelled && *cancelled))
    rfx_cond_wait(&p->available, &p->mutex);
  int status = p->stop || p->poisoned || (cancelled && *cancelled) ? -1 : 1;
  rfx_mutex_unlock(&p->mutex);
  return status;
}
void bk_rfx_stream_cancel_admission(bk_rfx_stream_pool *p, int *cancelled) {
  if (!p || !cancelled) return;
  rfx_mutex_lock(&p->mutex);
  *cancelled = 1;
  rfx_cond_broadcast(&p->available);
  rfx_mutex_unlock(&p->mutex);
}
bk_rfx_stream_frame *bk_rfx_stream_submit(bk_rfx_stream_pool *p,
                                          const uint8_t *pixels, size_t bytes,
                                          int w, int h, int quality, int budget,
                                          int force, int tolerance, int format,
                                          bk_rfx_stream_input **input) {
  return submit(p, pixels, bytes, w, h, quality, budget, force, tolerance, 0, 0,
                0, format, NULL, 0, input, NULL, 1);
}
bk_rfx_stream_frame *bk_rfx_stream_submit_damage(bk_rfx_stream_pool *p,const uint8_t *pixels,size_t bytes,int w,int h,int quality,int budget,int force,int tolerance,int format,const bk_rfx_damage *damage,bk_rfx_stream_input **input) {
 return submit(p,pixels,bytes,w,h,quality,budget,force,tolerance,0,0,0,format,NULL,0,input,damage,1);
}
bk_rfx_stream_frame *
bk_rfx_stream_submit_prepared(bk_rfx_stream_pool *p, const uint8_t *pixels,
                              size_t bytes, int w, int h, int quality, int pass,
                              unsigned bits, const uint32_t *ids, size_t count,
                              bk_rfx_stream_input **input) {
  return submit(p, pixels, bytes, w, h, quality, 8, 0, 0, 1, pass, bits,
                ANYKVM_RFX_BGRA, ids, count, input, NULL, 1);
}
bk_rfx_stream_frame *
bk_rfx_stream_submit_prepared3(bk_rfx_stream_pool *p, int w, int h, int quality,
                               const bk_rfx_stream_prepared *prep,
                               const uint8_t *decisions, const uint32_t *colors,
                               uint32_t pending, bk_rfx_stream_input **inputs) {
  return bk_rfx_stream_submit_prepared3_copies(p,w,h,quality,prep,decisions,colors,pending,NULL,NULL,inputs);
}
bk_rfx_stream_frame *
bk_rfx_stream_submit_prepared3_copies(bk_rfx_stream_pool *p, int w, int h, int quality,
                               const bk_rfx_stream_prepared *prep,
                               const uint8_t *decisions, const uint32_t *colors,
                               uint32_t pending, const uint32_t *copy_sources, const bk_rfx_copy_rect *copy_rectangle,
                               bk_rfx_stream_input **inputs) {
  if (!prep || !decisions || !colors)
    return NULL;
  size_t n = ((w + 63) / 64) * (size_t)((h + 63) / 64);
  bk_rfx_stream_input *unused = NULL;
  bk_rfx_stream_frame *f = submit(p, NULL, 0, w, h, quality, 8, 0, 0, 1, 0, 0,
                                  prep[0].format, NULL, 0, &unused, NULL, 0);
  if (!f)
    return NULL;
  f->prepared_three = 1;
  if(copy_rectangle){f->has_copy=1;f->copy_rectangle=*copy_rectangle;}
  f->provided_pending = pending;
  f->sources[0] = f->input;
  f->actions = calloc(n, 1);
  f->targets = calloc(n, 1);
  f->colors = malloc(n * sizeof(uint32_t));
  uint8_t *seen = calloc(n, 1);
  if (!f->actions || !f->targets || !f->colors || !seen)
    goto bad;
  memcpy(f->colors, colors, n * sizeof(uint32_t));
  if(copy_sources) {
    f->copy_sources=malloc(n*2*sizeof(uint32_t));
    if(!f->copy_sources)goto bad;
    memcpy(f->copy_sources,copy_sources,n*2*sizeof(uint32_t));
  }
  for (size_t i = 0; i < n; i++) {
    f->actions[i] = decisions[i * 2];
    f->targets[i] = decisions[i * 2 + 1];
    if (f->actions[i] == ACT_COPY) {
      unsigned dx=(i%((w+63)/64))*64,dy=(i/((w+63)/64))*64;
      if(!copy_sources || w<64 || h<64 || dx>(unsigned)w-64 || dy>(unsigned)h-64 ||
         copy_sources[i*2]>(unsigned)w-64 || copy_sources[i*2+1]>(unsigned)h-64)goto bad;
    }
    if (f->actions[i] > ACT_UPGRADE ||
        (f->actions[i] <= ACT_COPY && f->targets[i] != 0) ||
        (f->actions[i] == ACT_FIRST && f->targets[i] != quality) ||
        (f->actions[i] == ACT_UPGRADE && f->targets[i] != 50 && f->targets[i] != 75 &&
         f->targets[i] != 100))
      goto bad;
  }
  for (int j = 0; j < (int)bk_progressive_pass_count(quality); j++) {
    bk_rfx_stream_prepared translated = prep[j];
    if (translated.action == ACT_FIRST && translated.quality == 100) {
      translated.pass = ANYKVM_RFX_SIMPLE;
      translated.bits = 0;
    } else if (translated.action == ACT_FIRST && (translated.quality == 25 || translated.quality == 50)) {
      translated.pass = ANYKVM_RFX_FIRST;
      translated.bits = bk_progressive_pass_bits(quality,0);
    } else if (translated.action == ACT_UPGRADE &&
               (translated.quality == 50 || translated.quality == 75 || translated.quality == 100)) {
      translated.pass = ANYKVM_RFX_UPGRADE;
      translated.bits = translated.quality == 50 ? 0x105 : translated.quality == 75 ? 0x101 : 0x102;
    } else
      goto bad;
    const bk_rfx_stream_prepared *d = &translated;
    if (d->count > n || d->format < 0 || d->format == 3 || d->format > ANYKVM_RFX_ICT8_TRANSPOSED || d->pass < 0 ||
        d->pass > 2)
      goto bad;
    size_t expected =
        d->pass == ANYKVM_RFX_UPGRADE
            ? 0
            : d->count * bk_rfx_input_tile_bytes(d->format);
    if (d->bytes != expected || (expected && !d->data) || (d->count && !d->ids))
      goto bad;
    if (d->count &&
        ((d->pass == 0 && d->bits) || (d->pass == 1 && d->bits != 0x100 && d->bits != 0x104) ||
         (d->pass == 2 && (d->bits != 0x105 && d->bits != 0x101 && d->bits != 0x102))))
      goto bad;
    if (j) {
      f->sources[j] = calloc(1, sizeof(bk_rfx_stream_input));
      if (!f->sources[j])
        goto bad;
      f->sources[j]->refs = 1;
    }
    f->sources[j]->pixels = d->data;
    f->sources[j]->bytes = d->bytes;
    f->prep[j] = *d;
    f->prep[j].data = NULL;
    f->prep[j].ids = NULL;
    if (d->count) {
      uint32_t *ids = malloc(d->count * sizeof(uint32_t));
      if (!ids)
        goto bad;
      f->prep[j].ids = ids;
      memcpy(ids, d->ids, d->count * sizeof(uint32_t));
      for (size_t k = 0; k < d->count; k++) {
        if (ids[k] >= n || seen[ids[k]] || f->actions[ids[k]] != d->action ||
            f->targets[ids[k]] != d->quality)
          goto bad;
        seen[ids[k]] = 1;
      }
    }
  }
  for (size_t id = 0; id < n; id++)
    if ((f->actions[id] == ACT_FIRST || f->actions[id] == ACT_UPGRADE) &&
        !seen[id])
      goto bad;
  free(seen);
  seen = NULL;
  rfx_mutex_lock(&p->mutex);
  if (p->stop || p->resident >= 2) {
    rfx_mutex_unlock(&p->mutex);
    goto bad;
  }
  p->resident++;
  if (p->tail)
    p->tail->next = f;
  else
    p->head = f;
  p->tail = f;
  for (int j = 0; j < (int)bk_progressive_pass_count(quality); j++)
    inputs[j] = f->sources[j];
  rfx_cond_signal(&p->queued);
  rfx_mutex_unlock(&p->mutex);
  return f;
bad:
  free(seen);
  for (int j = 0; j < (int)bk_progressive_pass_count(quality); j++) {
    free((void *)f->prep[j].ids);
    free(f->sources[j]);
  }
  free(f->actions);
  free(f->targets);
  free(f->colors);
  rfx_cond_destroy(&f->changed);
  rfx_mutex_destroy(&f->mutex);
  free((void *)f->damage.rects);free(f->damage_tiles);free(f->copy_sources);
  free(f);
  return NULL;
}
static void release_packets(packet *q) {
  while (q) {
    packet *n = q->next;
    free(q->data);
    free(q);
    q = n;
  }
}
int bk_rfx_stream_next(bk_rfx_stream_frame *f, uint32_t frame, int first,
                       const bk_rfx_stream_span **spans, size_t *count,
                       int *done) {
  release_packets(f->leased);
  f->leased = NULL;
  rfx_mutex_lock(&f->mutex);
  while (!f->head && !f->done)
    rfx_cond_wait(&f->changed, &f->mutex);
  size_t bytes = 0, n = 0;
  packet *q = f->head;
  while (q && (bytes < 256 * 1024 || n == 0)) {
    bytes += q->bytes + (first && n == 0 ? 22 : 0);
    n++;
    q = q->next;
  }
  if (n > f->spans_cap) {
    bk_rfx_stream_span *a = realloc(f->spans, n * sizeof(*a));
    if (!a) {
      rfx_mutex_unlock(&f->mutex);
      return 0;
    }
    f->spans = a;
    f->spans_cap = n;
  }
  packet *last = NULL;
  for (size_t j = 0; j < n; j++) {
    packet *t = f->head;
    f->head = t->next;
    uint8_t *src = t->data + 22;
    size_t size = t->bytes;
    if (!t->kind)
      w32(src + 6, frame);
    if (first && !t->kind) {
      src = t->data;
      size += 22;
      bk_rfx_packet_context(src,t->layered);
      first = 0;
    }
    f->spans[j] = (bk_rfx_stream_span){src, size, t->kind};
    if (last)
      last->next = t;
    else
      f->leased = t;
    last = t;
  }
  if (last)
    last->next = NULL;
  if (!f->head)
    f->tail = NULL;
  *spans = f->spans;
  *count = n;
  *done = f->done && !f->head;
  int ok = !f->stats.error;
  rfx_mutex_unlock(&f->mutex);
  return ok;
}

int bk_rfx_stream_info(bk_rfx_stream_frame *f, bk_rfx_stream_stats *s,
                       const uint8_t **actions, const uint8_t **qualities,
                       const uint32_t **colors) {
  rfx_mutex_lock(&f->mutex);
  while (!f->analyzed)
    rfx_cond_wait(&f->changed, &f->mutex);
  *s = f->stats;
  *actions = f->actions;
  *qualities = f->targets;
  *colors = f->colors;
  rfx_mutex_unlock(&f->mutex);
  return !s->error;
}
const int16_t *bk_rfx_stream_cache(bk_rfx_stream_pool *p, size_t *n) {
  *n = p->cache_count;
  return p->cache;
}
void bk_rfx_stream_release(bk_rfx_stream_frame *f) {
  if (!f)
    return;
  rfx_mutex_lock(&f->mutex);
  while (!f->done)
    rfx_cond_wait(&f->changed, &f->mutex);
  rfx_mutex_unlock(&f->mutex);
  for (packet *q = f->head; q;) {
    packet *n = q->next;
    free(q->data);
    free(q);
    q = n;
  }
  rfx_mutex_lock(&f->pool->mutex);
  f->pool->resident--;
  rfx_cond_broadcast(&f->pool->available);
  rfx_mutex_unlock(&f->pool->mutex);
  free(f->prepared_ids);
  for (int j = 0; j < 4; j++)
    free((void *)f->prep[j].ids);
  free(f->actions);
  free(f->targets);
  free(f->colors);
  free(f->groups);
  release_packets(f->leased);
  release_packets(f->staged_head);
  free(f->spans);
  rfx_cond_destroy(&f->changed);
  rfx_mutex_destroy(&f->mutex);
  free((void *)f->damage.rects);free(f->damage_tiles);free(f->copy_sources);
  free(f);
}
void bk_rfx_stream_stop(bk_rfx_stream_pool *p) {
  if (!p)
    return;
  rfx_mutex_lock(&p->mutex);
  p->stop = 1;
  rfx_cond_broadcast(&p->queued);
  rfx_cond_broadcast(&p->available);
  rfx_mutex_unlock(&p->mutex);
  rfx_thread_join(p->coordinator, NULL);
  rfx_mutex_lock(&p->mutex);
  p->workers_stop = 1;
  rfx_cond_broadcast(&p->work);
  rfx_mutex_unlock(&p->mutex);
  for (int i = 0; i < p->count; i++)
    rfx_thread_join(p->workers[i].thread, NULL);
}
void bk_rfx_stream_close(bk_rfx_stream_pool *p) {
  if (!p)
    return;
  for (int i = 0; i < p->count; i++)
    bk_rfx_close(p->workers[i].codec);
  for (buffer *b = p->buffers; b;) {
    buffer *n = b->next;
    free(b->data);
    free(b);
    b = n;
  }
  free(p->levels);
  free(p->difference);
  free(p->cache);
  rfx_cond_destroy(&p->work);
  rfx_cond_destroy(&p->queued);
  rfx_cond_destroy(&p->available);
  rfx_mutex_destroy(&p->mutex);
  free(p);
}
