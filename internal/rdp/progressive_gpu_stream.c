//go:build cgo

#include "progressive_gpu_stream.h"
#include "progressive_packet.h"
#include "../gpuconv/progressive_layout.h"
#include "progressive_thread.h"
#include <stdio.h>
#include <stdatomic.h>
#include <stdlib.h>
#include <string.h>
struct bk_gpu_stream {
  bk_gpu_backend *backend;
  bk_rfx_stream_pool *cpu;
  rfx_mutex_t mutex;
  rfx_cond_t queued, changed;
  rfx_thread_t worker;
  int closed, quant, poisoned, last_nv12;
  uint64_t submitted, admitted;
  uint64_t damage_stream, damage_sequence;
  int damage_width, damage_height;
#ifdef _WIN32
  HANDLE poll_timer;
#endif
  struct bk_gpu_stream_frame *head, *tail;
  struct bk_gpu_stream_frame *frames;
};
static void gpu_pause(bk_gpu_stream *p) {
#ifdef _WIN32
  LARGE_INTEGER due;
  due.QuadPart = -10000;
  if (p->poll_timer &&
      SetWaitableTimer(p->poll_timer, &due, 0, NULL, NULL, FALSE))
    WaitForSingleObject(p->poll_timer, INFINITE);
  else
    Sleep(1);
#else
  (void)p;
  struct timespec t = {0, 1000000};
  nanosleep(&t, NULL);
#endif
}
enum { GPU_OUTPUT_PACKETS = 8, GPU_OUTPUT_BYTES = 256 * 1024 - 512 };
struct bk_gpu_stream_frame {
  bk_gpu_stream *pool;
  void *job;
  bk_gpu_stream_input input;
  uint32_t *parameters;
  const bk_progressive_frame_output *output;
  bk_rfx_stream_frame *cpu;
  bk_rfx_stream_input *cpu_inputs[3];
  bk_gpu_stream_plan plan;
  int quality, failed, stage, controls_sent;
  _Atomic int prepared;
  uint64_t sequence;
  char error[4096];
  uint32_t cursor, refinement_budget;
  size_t offset;
  uint8_t *controls, *packet;
  size_t controls_bytes, controls_cap, packet_cap;
  bk_rfx_stream_span packet_spans[GPU_OUTPUT_PACKETS],
      wire_parts[GPU_OUTPUT_PACKETS * 58];
  bk_gpu_stream_packet wire_packets[GPU_OUTPUT_PACKETS];
  size_t wire_header_bytes,wire_part_count;
  uint8_t *flat;size_t flat_cap;
  struct bk_gpu_stream_frame *next, *queued_next;
};
static int gpu_error(char *error, size_t cap, const char *message) {
  if (error && cap)
    snprintf(error, cap, "%s", message);
  return -1;
}
static int reserve(uint8_t **p, size_t *capacity, size_t n) {
  if (n <= *capacity)
    return 1;
  size_t size = n < 4096 ? 4096 : n;
  uint8_t *q = realloc(*p, size);
  if (!q)
    return 0;
  *p = q;
  *capacity = size;
  return 1;
}
static uint8_t *command(bk_gpu_stream_frame *f, unsigned kind, size_t bytes) {
  if (bytes > UINT32_MAX || f->controls_bytes > SIZE_MAX - bytes ||
      !reserve(&f->controls, &f->controls_cap, f->controls_bytes + bytes))
    return NULL;
  uint8_t *p = f->controls + f->controls_bytes;
  memset(p, 0, bytes);
  bk_rfx_packet_u16(p, kind);
  bk_rfx_packet_u32(p + 4, (uint32_t)bytes);
  f->controls_bytes += bytes;
  return p;
}
static int copy_command(bk_gpu_stream_frame *f, unsigned source, unsigned dest,
                        unsigned x, unsigned y, unsigned w, unsigned h,
                        unsigned dx, unsigned dy) {
  uint8_t *p = command(f, 5, 26);
  if (!p)
    return 0;
  bk_rfx_packet_u16(p + 8, source);
  bk_rfx_packet_u16(p + 10, dest);
  bk_rfx_packet_u16(p + 12, x);
  bk_rfx_packet_u16(p + 14, y);
  bk_rfx_packet_u16(p + 16, x + w);
  bk_rfx_packet_u16(p + 18, y + h);
  bk_rfx_packet_u16(p + 20, 1);
  bk_rfx_packet_u16(p + 22, dx);
  bk_rfx_packet_u16(p + 24, dy);
  return 1;
}
static int controls(bk_gpu_stream_frame *f) {
  unsigned n = f->output->tiles, cols = (f->input.width + 63) / 64;
  const uint32_t *plan = f->output->plan;
  if (f->plan.copies) {
    uint8_t *p = command(f, 9, 15);
    if (!p)
      return 0;
    bk_rfx_packet_u16(p + 8, 0xfffe);
    bk_rfx_packet_u16(p + 10, f->input.width);
    bk_rfx_packet_u16(p + 12, f->input.height);
    p[14] = 0x20;
    if (!copy_command(f, 1, 0xfffe, 0, 0, f->input.width, f->input.height, 0,
                      0))
      return 0;
    for (unsigned i = 0; i < n; i++)
      if ((plan[i] & 255) == 2) {
        unsigned dx = i % cols * 64, dy = i / cols * 64,
                 sx = f->parameters[12 + i * 2], sy = f->parameters[13 + i * 2],
                 w = 64;
        while (i + 1 < n && (i + 1) / cols == i / cols &&
               (plan[i + 1] & 255) == 2 &&
               f->parameters[12 + (i + 1) * 2] == sx + w &&
               f->parameters[13 + (i + 1) * 2] == sy) {
          w += 64;
          i++;
        }
        if (!copy_command(f, 0xfffe, 1, sx, sy, w, 64, dx, dy))
          return 0;
      }
    p = command(f, 10, 10);
    if (!p)
      return 0;
    bk_rfx_packet_u16(p + 8, 0xfffe);
  }
  uint8_t *used = calloc(n, 1);
  anykvm_rfx_rect *rects = malloc(n * sizeof(*rects));
  if (!used || !rects) {
    free(used);
    free(rects);
    return 0;
  }
  for (unsigned i = 0; i < n; i++)
    if (!used[i] && (plan[i] & 255) == 1) {
      uint32_t color = plan[n + 3 + i] | 0xff000000u;
      unsigned count = 0;
      for (unsigned j = i; j < n; j++)
        if (!used[j] && (plan[j] & 255) == 1 &&
            (plan[n + 3 + j] | 0xff000000u) == color) {
          used[j] = 1;
          unsigned x = j % cols * 64, y = j / cols * 64,
                   w = f->input.width - x < 64 ? f->input.width - x : 64,
                   h = f->input.height - y < 64 ? f->input.height - y : 64;
          if (count && rects[count - 1].y == y &&
              rects[count - 1].height == h &&
              rects[count - 1].x + rects[count - 1].width == x)
            rects[count - 1].width += w;
          else
            rects[count++] = (anykvm_rfx_rect){x, y, w, h};
        }
      uint8_t *p = command(f, 4, 16 + count * 8);
      if (!p) {
        free(used);
        free(rects);
        return 0;
      }
      bk_rfx_packet_u16(p + 8, 1);
      bk_rfx_packet_u32(p + 10, color);
      bk_rfx_packet_u16(p + 14, count);
      for (unsigned j = 0; j < count; j++) {
        bk_rfx_packet_u16(p + 16 + j * 8, rects[j].x);
        bk_rfx_packet_u16(p + 18 + j * 8, rects[j].y);
        bk_rfx_packet_u16(p + 20 + j * 8, rects[j].x + rects[j].width);
        bk_rfx_packet_u16(p + 22 + j * 8, rects[j].y + rects[j].height);
      }
    }
  free(used);
  free(rects);
  return 1;
}
static int validate(bk_gpu_stream_frame *f, char *error, size_t cap) {
  const bk_progressive_frame_output *o = f->output;
  unsigned w = f->input.width, h = f->input.height,
           n = ((w + 63) / 64) * ((h + 63) / 64), cols = (w + 63) / 64;
  if (!o || o->tiles != n || !o->plan || o->plan[n + 1] > n)
    return gpu_error(error, cap, "invalid native GPU frame plan");
  uint8_t *encoded = calloc(n, 1);
  if (!encoded)
    return gpu_error(error, cap, "native GPU plan allocation failed");
  f->plan.pending = o->plan[n + 1];
  for (unsigned i = 0; i < n; i++) {
    unsigned action = o->plan[i] & 255, quality = (o->plan[i] >> 8) & 255;
    if (o->plan[i] >> 16)
      goto bad;
    if (action <= 2 && quality)
      goto bad;
    if (action == 1)
      f->plan.solid++;
    else if (action == 2) {
      if (!f->parameters || f->input.words < 12 + (size_t)n * 2 ||
          !(f->parameters[11]&1))
        goto bad;
      unsigned sx = f->parameters[12 + i * 2], sy = f->parameters[13 + i * 2],
               dx = i % cols * 64, dy = i / cols * 64;
      if (sx > w || sy > h || w - sx < 64 || h - sy < 64 || w - dx < 64 ||
          h - dy < 64)
        goto bad;
      f->plan.copies++;
    } else if (action == 3) {
      if (quality != 50 && quality != 100)
        goto bad;
      unsigned value = o->plan[n + 3 + i];
      f->plan.copy_mismatch += value == 0x02000000;
      f->plan.copy_incomplete += value == 0x01000000;
    } else if (action == 4) {
      if (quality != 75 && quality != 100)
        goto bad;
    } else if (action != 0)
      goto bad;
  }
  for (unsigned stage = 0; stage < 3; stage++) {
    const bk_progressive_frame_pass *p = &o->passes[stage];
    /* Both UPGRADE passes share the budget admitted for this frame. */
    unsigned limit = stage ? f->refinement_budget - f->plan.upgrades : n;
    if (p->count > n || p->count > limit || (!p->count && p->bytes) ||
        (p->count && (!p->tiles || !p->lengths || (p->bytes && !p->packed))))
      goto bad;
    size_t bytes = 0;
    for (unsigned i = 0; i < p->count; i++) {
      unsigned id = p->tiles[i],
               expected = (stage ? 4 : 3) |
                          ((stage ? stage == 1 ? 75 : 100 : f->quality) << 8);
      if (id >= n || encoded[id] || o->plan[id] != expected)
        goto bad;
      encoded[id] = 1;
      for (unsigned j = 0; j < 6; j++) {
        uint32_t length = p->lengths[i * 6 + j],
                 limit = f->pool->backend->preprocessing
                             ? (stage || j      ? 0
                                : f->input.nv12 ? 6144
                                                : 16384)
                         : stage ? (j % 2 ? 2048 : 4096)
                                 : (j % 2 ? 0 : 32768);
        if (length > limit || bytes > SIZE_MAX - ((length + 3u) & ~3u))
          goto bad;
        bytes += (length + 3u) & ~3u;
      }
    }
    if (bytes != p->bytes)
      goto bad;
    if (stage)
      f->plan.upgrades += p->count;
    else
      f->plan.first = p->count;
  }
  for (unsigned i = 0; i < n; i++)
    if ((o->plan[i] & 255) >= 3 && !encoded[i])
      goto bad;
  free(encoded);
  return 0;
bad:
  free(encoded);
  return gpu_error(error, cap,
                   "invalid native GPU tile selection or component bounds");
}
static int prepare_native(bk_gpu_stream_frame *f, char *error, size_t cap) {
  if (f->failed)
    return gpu_error(error, cap, "native GPU frame failed");
  int status;
  do {
    rfx_mutex_lock(&f->pool->mutex);
    status = f->pool->backend->poll(f->pool->backend, f->job, &f->output, error,
                                    cap);
    rfx_mutex_unlock(&f->pool->mutex);
    if (status == 1)
      gpu_pause(f->pool);
  } while (status == 1);
  if (status || validate(f, error, cap)) {
    f->failed = 1;
    return -1;
  }
  rfx_mutex_lock(&f->pool->mutex);
  int poisoned = f->pool->poisoned;
  rfx_mutex_unlock(&f->pool->mutex);
  if (poisoned) {
    f->failed = 1;
    return gpu_error(error, cap, "native GPU dependency failed");
  }
  if (f->pool->cpu) {
    unsigned n = f->output->tiles;
    uint8_t *pairs = malloc(n * 2);
    if (!pairs) {
      f->failed = 1;
      return gpu_error(error, cap,
                       "native preprocessing metadata allocation failed");
    }
    for (unsigned i = 0; i < n; i++) {
      pairs[i * 2] = (uint8_t)f->output->plan[i];
      pairs[i * 2 + 1] = (uint8_t)(f->output->plan[i] >> 8);
    }
    bk_rfx_stream_prepared prepared[3];
    memset(prepared, 0, sizeof(prepared));
    for (int i = 0; i < 3; i++) {
      const bk_progressive_frame_pass *p = &f->output->passes[i];
      prepared[i] = (bk_rfx_stream_prepared){
          p->packed,
          p->bytes,
          p->tiles,
          p->count,
          i                   ? ANYKVM_RFX_UPGRADE
          : f->quality == 100 ? ANYKVM_RFX_SIMPLE
                              : ANYKVM_RFX_FIRST,
          i                   ? 0x100u + i
          : f->quality == 100 ? 0
                              : 0x100,
          f->input.nv12 ? ANYKVM_RFX_NV12 : ANYKVM_RFX_BGRA,
          i ? 4 : 3,
          i ? i == 1 ? 75 : 100 : (unsigned)f->quality};
    }
    f->cpu = bk_rfx_stream_submit_prepared3(
        f->pool->cpu, f->input.width, f->input.height, f->quality, prepared,
        pairs, f->output->plan + n + 3, f->plan.pending, f->cpu_inputs);
    free(pairs);
    if (!f->cpu) {
      f->failed = 1;
      return gpu_error(error, cap, "native CPU preprocessing handoff failed");
    }
  } else if (!controls(f)) {
    f->failed = 1;
    return gpu_error(error, cap, "native GPU command allocation failed");
  }
  return 0;
}
static void *gpu_worker(void *arg) {
  bk_gpu_stream *p = arg;
  rfx_thread_policy(0);
#ifdef _WIN32
  // Avoid default system timer granularity in the native completion poller.
  p->poll_timer = CreateWaitableTimerExW(
      NULL, NULL, CREATE_WAITABLE_TIMER_HIGH_RESOLUTION, TIMER_ALL_ACCESS);
#endif
  rfx_mutex_lock(&p->mutex);
  for (;;) {
    while (!p->head && !p->closed)
      rfx_cond_wait(&p->queued, &p->mutex);
    if (!p->head && p->closed)
      break;
    bk_gpu_stream_frame *f = p->head;
    p->head = f->queued_next;
    if (!p->head)
      p->tail = NULL;
    rfx_mutex_unlock(&p->mutex);
    int failed = prepare_native(f, f->error, sizeof(f->error));
    rfx_mutex_lock(&p->mutex);
    f->failed = failed != 0;
    atomic_store_explicit(&f->prepared, 1, memory_order_release);
    p->admitted = f->sequence;
    if (failed)
      p->poisoned = 1;
    rfx_cond_broadcast(&p->changed);
  }
  rfx_mutex_unlock(&p->mutex);
#ifdef _WIN32
  if (p->poll_timer)
    CloseHandle(p->poll_timer);
#endif
  return NULL;
}
static int ready(bk_gpu_stream_frame *f, char *error, size_t cap) {
  // Completion publishes immutable output. Packet reads must not wait for a
  // later frame's resource submission while holding the session mutex.
  if (atomic_load_explicit(&f->prepared, memory_order_acquire))
    return f->failed ? gpu_error(error, cap, f->error) : 0;
  bk_gpu_stream *p = f->pool;
  rfx_mutex_lock(&p->mutex);
  while (!f->prepared)
    rfx_cond_wait(&p->changed, &p->mutex);
  int failed = f->failed;
  if (failed)
    gpu_error(error, cap, f->error);
  rfx_mutex_unlock(&p->mutex);
  return failed ? -1 : 0;
}
bk_gpu_stream *bk_gpu_stream_open(const bk_gpu_stream_config *config,
                                  bk_rfx_stream_pool *cpu, char *error,
                                  size_t cap) {
  if (!config || config->quant < 6 || config->quant > 15 ||
      ((cpu != NULL) != (config->preprocessing != 0))) {
    gpu_error(error, cap, "invalid native GPU stream configuration");
    return NULL;
  }
  bk_gpu_stream *p = calloc(1, sizeof(*p));
  if (!p) {
    gpu_error(error, cap, "native GPU stream allocation failed");
    return NULL;
  }
  p->backend = bk_gpu_backend_open(config, error, cap);
  if (!p->backend) {
    free(p);
    return NULL;
  }
  p->cpu = cpu;
  p->quant = config->quant;
  rfx_mutex_init(&p->mutex, NULL);
  rfx_cond_init(&p->queued, NULL);
  rfx_cond_init(&p->changed, NULL);
  if (rfx_thread_create(&p->worker, NULL, gpu_worker, p)) {
    p->backend->close(p->backend);
    rfx_cond_destroy(&p->queued);
    rfx_cond_destroy(&p->changed);
    rfx_mutex_destroy(&p->mutex);
    free(p);
    gpu_error(error, cap, "native GPU worker initialization failed");
    return NULL;
  }
  return p;
}
// Only rectangle hints cross the Go boundary. The native encoder constructs
// and owns the per-Tile map for both texture handles and CPU byte uploads.
static int native_moves(bk_gpu_stream_frame *f,
                        const bk_gpu_stream_input *input, char *error,
                        size_t cap) {
  if (!input->move_count)
    return 0;
  int w = input->width, h = input->height;
  size_t columns = (w + 63) / 64, n = columns * ((h + 63) / 64);
  if (!input->moves || input->move_count > n || !f->parameters ||
      f->input.words != 12 || w < 64 || h < 64 || f->pool->cpu)
    return gpu_error(error, cap, "invalid native GPU copy candidates");
  uint32_t *map = realloc(f->parameters, (12 + n * 2) * 4);
  if (!map)
    return gpu_error(error, cap, "native GPU copy-map allocation failed");
  f->parameters = map;
  f->input.parameters = map;
  f->input.words = 12 + n * 2;
  map[11] = 1;
  for (size_t i = 0; i < n * 2; i++)
    map[12 + i] = UINT32_MAX;
  for (size_t i = 0; i < input->move_count; i++) {
    const bk_gpu_move *m = input->moves + i;
    if (m->width != 64 || m->height != 64 || m->destination_x < 0 ||
        m->destination_y < 0 || m->destination_x % 64 ||
        m->destination_y % 64 || m->destination_x > w - 64 ||
        m->destination_y > h - 64 || m->source_x < 0 || m->source_y < 0 ||
        m->source_x > w - 64 || m->source_y > h - 64)
      return gpu_error(error, cap, "invalid native GPU copy candidate");
    size_t offset =
        12 + 2 * ((m->destination_y / 64) * columns + m->destination_x / 64);
    if (map[offset] != UINT32_MAX)
      return gpu_error(error, cap, "duplicate native GPU copy destination");
    map[offset] = (uint32_t)m->source_x;
    map[offset + 1] = (uint32_t)m->source_y;
  }
  return 0;
}
// Capture hints remain advisory. Construct the fitted Tile map here, without
// exporting GPU decisions or expanding dense motion metadata in Go.
static int native_damage_moves(bk_gpu_stream_frame *f,
                               const bk_gpu_stream_input *input, char *error,
                               size_t cap) {
  const bk_gpu_damage *d = &input->damage;
  bk_gpu_stream *pool = f->pool;
  int w = input->width, h = input->height, sw = d->width, sh = d->height;
  if (pool->cpu || input->force || !d->present || !d->stream ||
      d->stream != pool->damage_stream ||
      d->sequence <= pool->damage_sequence || sw != pool->damage_width ||
      sh != pool->damage_height || sw < 1 || sh < 1 || sw > 8192 || sh > 8192 ||
      !f->parameters || f->input.words != 12)
    return 0;
  int motion = d->motion_present;
  size_t source_cols = (sw + 63) / 64;
  if (motion) {
    if (!d->offsets || d->motion_previous != pool->damage_sequence ||
        d->offset_count != source_cols * ((sh + 63) / 64))
      return 0;
  } else if (!d->valid || d->coalesced ||
             d->previous != pool->damage_sequence || !input->moves ||
             !input->move_count || input->move_count > 64) {
    return 0;
  }
  int fw = w, fh = h;
  if ((int64_t)sw * h > (int64_t)sh * w)
    fh = (int64_t)sh * w / sw;
  else
    fw = (int64_t)sw * h / sh;
  if (!fw)
    fw = 1;
  if (!fh)
    fh = 1;
  int left = (w - fw) / 2, top = (h - fh) / 2;
  size_t cols = (w + 63) / 64, n = cols * ((h + 63) / 64);
  uint32_t *map = realloc(f->parameters, (12 + n * 2) * sizeof(*map));
  if (!map)
    return gpu_error(error, cap, "native GPU motion-map allocation failed");
  f->parameters = map;
  f->input.parameters = map;
  f->input.words = 12 + n * 2;
  map[11] = 1;
  for (size_t i = 0; i < n * 2; i++)
    map[12 + i] = UINT32_MAX;
  if (motion) {
    for (int y = 0; y <= h - 64; y += 64) {
      for (int x = 0; x <= w - 64; x += 64) {
        if (x >= left + fw || x + 64 <= left || y >= top + fh || y + 64 <= top)
          continue;
        int cx = x + 32, cy = y + 32;
        if (cx < left)
          cx = left;
        if (cx >= left + fw)
          cx = left + fw - 1;
        if (cy < top)
          cy = top;
        if (cy >= top + fh)
          cy = top + fh - 1;
        int sx = (int64_t)(cx - left) * sw / fw;
        int sy = (int64_t)(cy - top) * sh / fh;
        bk_gpu_tile_offset delta =
            d->offsets[(sy / 64) * source_cols + sx / 64];
        if (delta.dx == INT32_MIN || delta.dy == INT32_MIN)
          continue;
        int64_t dx = (int64_t)delta.dx * fw, dy = (int64_t)delta.dy * fh;
        if (dx % sw || dy % sh)
          continue;
        dx /= sw;
        dy /= sh;
        if ((!dx && !dy) || x - dx < 0 || y - dy < 0 || x - dx > w - 64 ||
            y - dy > h - 64)
          continue;
        size_t at = 12 + 2 * ((y / 64) * cols + x / 64);
        map[at] = (uint32_t)(x - dx);
        map[at + 1] = (uint32_t)(y - dy);
      }
    }
  } else {
    for (size_t i = 0; i < input->move_count; i++) {
      const bk_gpu_move *m = &input->moves[i];
      if (m->width <= 0 || m->height <= 0 || m->width > sw || m->height > sh ||
          m->source_x < 0 || m->source_y < 0 || m->destination_x < 0 ||
          m->destination_y < 0 || m->source_x > sw - m->width ||
          m->destination_x > sw - m->width || m->source_y > sh - m->height ||
          m->destination_y > sh - m->height ||
          (m->source_x == m->destination_x && m->source_y == m->destination_y))
        continue;
      int values[6] = {m->source_x,      m->source_y, m->destination_x,
                       m->destination_y, m->width,    m->height},
          exact = 1;
      for (int j = 0; j < 6; j++) {
        int numerator = j % 2 ? fh : fw, denominator = j % 2 ? sh : sw;
        int64_t value = (int64_t)values[j] * numerator;
        if (value % denominator)
          exact = 0;
        values[j] = value / denominator;
      }
      if (!exact)
        continue;
      int dx = values[2] + left, dy = values[3] + top;
      for (int y = (dy + 63) / 64 * 64; y + 64 <= dy + values[5]; y += 64) {
        for (int x = (dx + 63) / 64 * 64; x + 64 <= dx + values[4]; x += 64) {
          size_t at = 12 + 2 * ((y / 64) * cols + x / 64);
          if (map[at] == UINT32_MAX) {
            map[at] = values[0] + left + x - dx;
            map[at + 1] = values[1] + top + y - dy;
          }
        }
      }
    }
  }
  return 0;
}
// Rectangles cover the acquisition interval, including coalesced intervals.
// The same C geometry policy serves CPU encoding and all GPU backends.
static int native_damage_rectangles(bk_gpu_stream_frame *f,const bk_gpu_stream_input *input,char *error,size_t cap) {
 const bk_gpu_damage *d=&input->damage;bk_gpu_stream *p=f->pool;
 if(!d->present||!d->valid||input->force||!f->parameters||!(input->handle||input->pixels))return 0;
 bk_rfx_damage_state state={p->damage_stream,p->damage_sequence,p->damage_width,p->damage_height};
 bk_rfx_damage hint={d->stream,d->previous,d->sequence,d->width,d->height,d->valid,d->rects,d->rect_count,
     (const bk_rfx_damage_move *)input->moves,input->move_count};
 uint32_t *params=f->parameters,n=((input->width+63)/64)*((input->height+63)/64);
 if(d->rect_count==1&&d->rects&&d->rects[0].x0==0&&d->rects[0].y0==0&&d->rects[0].x1==d->width&&d->rects[0].y1==d->height&&!params[6]&&!params[7]&&params[8]==params[4]&&params[9]==params[5])return 0;
 uint8_t *mask=malloc(n);if(!mask)return gpu_error(error,cap,"native damage allocation failed");
 int dw=(input->rotation==90||input->rotation==270)?d->height:d->width,dh=(input->rotation==90||input->rotation==270)?d->width:d->height;
 int fw=input->width,fh=input->height;
 if(dw>0&&dh>0){if((int64_t)dw*fh>(int64_t)dh*fw)fh=(int64_t)dh*fw/dw;else fw=(int64_t)dw*fh/dh;}
 if(fw<1)fw=1;if(fh<1)fh=1;
 int valid=bk_rfx_damage_candidates(mask,&state,&hint,input->width,input->height,input->rotation,
     (input->width-fw)/2,(input->height-fh)/2,fw,fh,input->force);
 uint32_t count=0;if(valid)for(uint32_t i=0;i<n;i++)count+=mask[i]!=0;
 if(valid&&count<n) {
  size_t base=f->input.words;uint32_t *next=realloc(f->parameters,(base+1+count)*4);
  if(!next){free(mask);return gpu_error(error,cap,"native comparison-list allocation failed");}
  f->parameters=next;f->input.parameters=next;next[11]|=2;next[base]=count;
  for(uint32_t i=0,j=0;i<n;i++)if(mask[i])next[base+1+j++]=i;
  f->input.words=base+1+count;
 }
 free(mask);return 0;
}
bk_gpu_stream_frame *bk_gpu_stream_submit(bk_gpu_stream *p,
                                          const bk_gpu_stream_input *input,
                                          int quality, int budget, char *error,
                                          size_t cap) {
  if (!p || !input || (quality != 50 && quality != 100) || budget < 0 ||
      budget > 16384 || input->width < 1 || input->height < 1 ||
      input->width > 8192 || input->height > 8192) {
    gpu_error(error, cap, "invalid native GPU stream input");
    return NULL;
  }
  bk_gpu_stream_frame *f = calloc(1, sizeof(*f));
  if (!f) {
    gpu_error(error, cap, "native GPU frame allocation failed");
    return NULL;
  }
  atomic_init(&f->prepared,0);
  f->pool = p;
  f->input = *input;
  f->quality = quality;
  f->refinement_budget = quality == 50 ? (uint32_t)budget : 0;
  if (input->words &&
      (!input->parameters ||
       (input->words != 12 &&
        input->words != 12 + (size_t)((input->width + 63) / 64) *
                                 ((input->height + 63) / 64) * 2))) {
    free(f);
    gpu_error(error, cap, "invalid native GPU geometry metadata");
    return NULL;
  }
  if (!input->words && (input->handle || input->pixels)) {
    if (input->source_width < 1 || input->source_height < 1) {
      free(f);
      gpu_error(error, cap, "invalid native GPU source dimensions");
      return NULL;
    }
    uint32_t sw = input->source_width, sh = input->source_height,
             w = input->width, h = input->height, fw = w, fh = h;
    if ((uint64_t)sw * h > (uint64_t)sh * w)
      fh = (uint32_t)((uint64_t)sh * w / sw);
    else
      fw = (uint32_t)((uint64_t)sw * h / sh);
    if (!fw)
      fw = 1;
    if (!fh)
      fh = 1;
    uint32_t p[12] = {
        sw,           sh, 0,  input->rotation,   w, h, (w - fw) / 2,
        (h - fh) / 2, fw, fh, input->force != 0, 0};
    if (input->rotation == 90 || input->rotation == 270) {
      p[0] = sh;
      p[1] = sw;
    }
    f->parameters = malloc(sizeof(p));
    if (!f->parameters) {
      free(f);
      gpu_error(error, cap, "native GPU geometry allocation failed");
      return NULL;
    }
    memcpy(f->parameters, p, sizeof(p));
    f->input.parameters = f->parameters;
    f->input.words = 12;
  }
  if (input->words) {
    f->parameters = malloc(input->words * 4);
    if (!f->parameters) {
      free(f);
      gpu_error(error, cap, "native GPU geometry allocation failed");
      return NULL;
    }
    memcpy(f->parameters, input->parameters, input->words * 4);
    f->input.parameters = f->parameters;
  }
  if (!input->damage.present && native_moves(f, input, error, cap)) {
    free(f->parameters);
    free(f);
    return NULL;
  }
  rfx_mutex_lock(&p->mutex);
  if (native_damage_moves(f, input, error, cap) || native_damage_rectangles(f,input,error,cap)) {
    rfx_mutex_unlock(&p->mutex);
    free(f->parameters);
    free(f);
    return NULL;
  }
  f->input.moves = NULL;
  f->input.move_count = 0;
  f->input.damage.rects=NULL;f->input.damage.rect_count=0;
  f->input.damage.offsets = NULL;
  f->input.damage.offset_count = 0;
  if (!input->handle && !input->pixels)
    f->input.nv12 = p->last_nv12;
  int status = p->closed || p->poisoned
                   ? -1
                   : p->backend->submit(p->backend, &f->input, quality, budget,
                                        &f->job, error, cap);
  if (status) {
    rfx_mutex_unlock(&p->mutex);
    free(f->parameters);
    free(f);
    if (status == -2)
      gpu_error(error, cap, "native GPU frame capacity exceeded");
    return NULL;
  }
  if (input->handle || input->pixels) {
    p->last_nv12 = input->nv12;
    p->damage_stream = input->damage.stream;
    p->damage_sequence = input->damage.sequence;
    p->damage_width = input->damage.width;
    p->damage_height = input->damage.height;
  }
  f->input.pixels = NULL;
  f->input.bytes = 0;
  f->next = p->frames;
  p->frames = f;
  f->sequence = ++p->submitted;
  if (p->tail)
    p->tail->queued_next = f;
  else
    p->head = f;
  p->tail = f;
  rfx_cond_signal(&p->queued);
  rfx_mutex_unlock(&p->mutex);
  return f;
}
int bk_gpu_stream_info(bk_gpu_stream_frame *f, bk_gpu_stream_plan *out,
                       char *error, size_t cap) {
  if (!f || ready(f, error, cap))
    return -1;
  *out = f->plan;
  out->comparisons =
      f->parameters ? bk_progressive_surface_comparisons(f->parameters) : 0;
  return 0;
}
static void wire_part(bk_gpu_stream_frame *f, const void *data, size_t bytes) {
  if (bytes)
    f->wire_parts[f->wire_part_count++] = (bk_rfx_stream_span){data, bytes, 0};
}
static int next_packet_parts(bk_gpu_stream_frame *f, uint32_t frame, int first,
                             bk_gpu_stream_packet *packet, int *done,
                             char *error, size_t cap, size_t batch_bytes) {
  *done = 0;
  memset(packet, 0, sizeof(*packet));
  unsigned columns = (f->input.width + 63) / 64;
  while (f->stage < 3 && f->cursor == f->output->passes[f->stage].count) {
    f->stage++;
    f->cursor = 0;
    f->offset = 0;
  }
  if (f->stage == 3) {
    *done = 1;
    return 0;
  }
  const bk_progressive_frame_pass *pass = &f->output->passes[f->stage];
  unsigned count = 0, ids[8],
           tile_header = f->stage            ? 26
                         : f->quality == 100 ? 22
                                             : 23;
  size_t payload = 0;
  while (f->cursor + count < pass->count && count < 8) {
    unsigned tile = f->cursor + count;
    size_t bytes = tile_header;
    for (unsigned c = 0; c < 6; c++)
      if (f->stage || !(c & 1))
        bytes += pass->lengths[tile * 6 + c];
    payload += bytes;
    ids[count++] = pass->tiles[tile];
    if (64 + count * 34 + payload >= 32768)
      break;
  }
  int layered = f->stage || f->quality == 50;
  unsigned bits = f->stage ? 0x100 + f->stage : f->quality == 100 ? 0 : 0x100;
  size_t prefix = (first ? 22 : 0) + 12 + 6 + 12 + count * 8 + 5 +
                  (layered ? 16 : 0),
         total = prefix + payload + 6;
  if (batch_bytes && batch_bytes + total > GPU_OUTPUT_BYTES)
    return 0;
  if (f->wire_header_bytes + prefix + count * tile_header + 6 > 4096 ||
      f->wire_part_count + count * 7 + 2 > GPU_OUTPUT_PACKETS * 58)
    return gpu_error(error, cap, "native encoded fragment bounds exceeded");
  size_t start = f->wire_part_count;
  uint8_t *header = f->packet + f->wire_header_bytes;
  size_t at = first ? bk_rfx_packet_context(header, layered) : 0;
  at += bk_rfx_packet_region(
      header + at, f->input.width, f->input.height, f->pool->quant, bits,
      layered, f->pool->backend->reduce, frame, ids, count, payload);
  wire_part(f, header, at);
  f->wire_header_bytes += at;
  size_t offset = f->offset;
  for (unsigned j = 0; j < count; j++) {
    unsigned tile = f->cursor + j, id = ids[j];
    header = f->packet + f->wire_header_bytes;
    memset(header, 0, tile_header);
    bk_rfx_packet_u16(header, f->stage            ? 0xccc7
                              : f->quality == 100 ? 0xccc5
                                                  : 0xccc6);
    bk_rfx_packet_u16(header + 9, id % columns);
    bk_rfx_packet_u16(header + 11, id / columns);
    size_t bytes = tile_header;
    unsigned length_at = f->stage || f->quality == 100 ? 14 : 15, index = 0;
    for (unsigned c = 0; c < 6; c++)
      if (f->stage || !(c & 1)) {
        unsigned length = pass->lengths[tile * 6 + c];
        bk_rfx_packet_u16(header + length_at + index++ * 2, length);
        bytes += length;
      }
    bk_rfx_packet_u32(header + 2, (uint32_t)bytes);
    wire_part(f, header, tile_header);
    f->wire_header_bytes += tile_header;
    for (unsigned c = 0; c < 6; c++) {
      unsigned length = pass->lengths[tile * 6 + c];
      if (f->stage || !(c & 1))
        wire_part(f, pass->packed + offset, length);
      offset += (length + 3u) & ~3u;
    }
  }
  header = f->packet + f->wire_header_bytes;
  bk_rfx_packet_end(header);
  wire_part(f, header, 6);
  f->wire_header_bytes += 6;
  *packet = (bk_gpu_stream_packet){f->wire_parts + start,
                                   f->wire_part_count - start, total, count, 0};
  f->cursor += count;
  f->offset = offset;
  *done = f->cursor == pass->count;
  for (int stage = f->stage + 1; stage < 3; stage++)
    if (f->output->passes[stage].count)
      *done = 0;
  return 0;
}
int bk_gpu_stream_next_parts(bk_gpu_stream_frame *f, uint32_t frame, int first,
                             const bk_gpu_stream_packet **packets,
                             size_t *count, int *done, char *error,
                             size_t cap) {
  *count = 0;
  *done = 0;
  if (!f || ready(f, error, cap))
    return -1;
  if (f->cpu)
    return gpu_error(error, cap,
                     "fragment output is unavailable for preprocessing");
  if (!reserve(&f->packet, &f->packet_cap, 4096))
    return gpu_error(error, cap, "native packet header allocation failed");
  f->wire_header_bytes = f->wire_part_count = 0;
  if (!f->controls_sent) {
    f->controls_sent = 1;
    if (f->controls_bytes) {
      f->wire_parts[0] =
          (bk_rfx_stream_span){f->controls, f->controls_bytes, 1};
      f->wire_packets[0] =
          (bk_gpu_stream_packet){f->wire_parts, 1, f->controls_bytes, 0, 1};
      *packets = f->wire_packets;
      *count = 1;
      return 0;
    }
  }
  size_t n = 0, bytes = 0;
  do {
    bk_gpu_stream_packet *packet = f->wire_packets + n;
    int status =
        next_packet_parts(f, frame, first, packet, done, error, cap, bytes);
    if (status)
      return status;
    if (!packet->count)
      break;
    bytes += packet->bytes;
    n++;
    first = 0;
  } while (!*done && n < GPU_OUTPUT_PACKETS && bytes < GPU_OUTPUT_BYTES);
  *packets = f->wire_packets;
  *count = n;
  return 0;
}
// The contiguous compatibility API materializes the same encoded fragments.
// Production sends their borrowed views directly through the vector API.
int bk_gpu_stream_next(bk_gpu_stream_frame *f, uint32_t frame, int first,
                       const bk_rfx_stream_span **spans, size_t *count,
                       int *done, char *error, size_t cap) {
  *count = 0;
  *done = 0;
  if (!f || ready(f, error, cap))
    return -1;
  if (f->cpu) {
    if (!bk_rfx_stream_next(f->cpu, frame, first, spans, count, done))
      return gpu_error(error, cap, "native preprocessed CPU output failed");
    return 0;
  }
  const bk_gpu_stream_packet *packets = NULL;
  size_t n = 0;
  int status =
      bk_gpu_stream_next_parts(f, frame, first, &packets, &n, done, error, cap);
  if (status)
    return status;
  size_t bytes = 0;
  for (size_t i = 0; i < n; i++)
    bytes += packets[i].bytes;
  if (!reserve(&f->flat, &f->flat_cap, bytes))
    return gpu_error(error, cap, "native flat packet allocation failed");
  size_t at = 0;
  for (size_t i = 0; i < n; i++) {
    size_t start = at;
    for (size_t j = 0; j < packets[i].count; j++) {
      const bk_rfx_stream_span *part = packets[i].parts + j;
      memcpy(f->flat + at, part->data, part->bytes);
      at += part->bytes;
    }
    f->packet_spans[i] =
        (bk_rfx_stream_span){f->flat + start, at - start, packets[i].kind};
  }
  *spans = f->packet_spans;
  *count = n;
  return 0;
}
void bk_gpu_stream_release(bk_gpu_stream_frame *f) {
  if (!f)
    return;
  char error[256];
  ready(f, error, sizeof(error));
  if (f->cpu)
    bk_rfx_stream_release(f->cpu);
  for (int i = 0; i < 3; i++)
    if (f->cpu_inputs[i])
      bk_rfx_stream_input_free(f->cpu_inputs[i]);
  bk_gpu_stream *p = f->pool;
  rfx_mutex_lock(&p->mutex);
  if (f->job)
    p->backend->release(p->backend, f->job);
  bk_gpu_stream_frame **it = &p->frames;
  while (*it && *it != f)
    it = &(*it)->next;
  if (*it)
    *it = f->next;
  rfx_mutex_unlock(&p->mutex);
  free(f->parameters);
  free(f->controls);
  free(f->packet);
  free(f->flat);
  free(f);
}
void bk_gpu_stream_stats(bk_gpu_stream *p, char *out, size_t cap) {
  rfx_mutex_lock(&p->mutex);
  if (p->backend->stats)
    p->backend->stats(p->backend, out, cap);
  else if (cap)
    *out = 0;
  if (cap) {
    size_t used = strlen(out);
    snprintf(out + used, cap - used, " variant=%s reduce_extrapolate=%d",
             p->backend->preprocessing ? "preprocessing"
                                       : "standard-float",
             p->backend->reduce);
  }
  rfx_mutex_unlock(&p->mutex);
}
int bk_gpu_stream_tile_limit(bk_gpu_stream *p) {
  return p ? p->backend->limit : 0;
}
void bk_gpu_stream_sync(bk_gpu_stream *p) {
  rfx_mutex_lock(&p->mutex);
  uint64_t target = p->submitted;
  while (p->admitted < target)
    rfx_cond_wait(&p->changed, &p->mutex);
  rfx_mutex_unlock(&p->mutex);
}
void bk_gpu_stream_close(bk_gpu_stream *p) {
  if (!p)
    return;
  rfx_mutex_lock(&p->mutex);
  p->closed = 1;
  rfx_cond_signal(&p->queued);
  rfx_mutex_unlock(&p->mutex);
  rfx_thread_join(p->worker, NULL);
  while (p->frames)
    bk_gpu_stream_release(p->frames);
  p->backend->close(p->backend);
  rfx_cond_destroy(&p->queued);
  rfx_cond_destroy(&p->changed);
  rfx_mutex_destroy(&p->mutex);
  free(p);
}
