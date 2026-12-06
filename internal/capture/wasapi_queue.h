#ifndef BK_WASAPI_QUEUE_H
#define BK_WASAPI_QUEUE_H
#include <stdint.h>
#include <stddef.h>
#include <string.h>
#ifndef BK_PCM_FRAME_BYTES
#define BK_PCM_FRAME_BYTES 4u
#endif
#define BK_PCM_QUEUE_FRAMES 4800u
#define BK_PCM_QUEUE_BYTES (BK_PCM_QUEUE_FRAMES * BK_PCM_FRAME_BYTES)
typedef struct {
    uint8_t data[BK_PCM_QUEUE_BYTES];
    uint64_t captured[BK_PCM_QUEUE_FRAMES]; // Native monotonic time in 100 ns units.
    int64_t presentation[BK_PCM_QUEUE_FRAMES]; // Source presentation microseconds.
    size_t start, count;
    uint64_t epoch;
} bk_pcm_queue;
static inline void bk_pcm_queue_reset(bk_pcm_queue *q) {
    q->start = q->count = 0;
    q->epoch++;
}
// All queue operations require the caller's lock. Every unit is a complete
// stereo frame (S16LE or Float32), so wrapping cannot separate sample channels.
static inline int bk_pcm_queue_push_timed(bk_pcm_queue *q, const uint8_t *data, size_t size, int silent,
                                    int discontinuity, uint64_t captured, int64_t presentation) {
    if (size % BK_PCM_FRAME_BYTES || (!silent && !data && size) || size/BK_PCM_FRAME_BYTES > UINT64_MAX/10000000u)
        return -1;
    uint64_t duration=(uint64_t)(size/BK_PCM_FRAME_BYTES)*10000000u/48000u;
    if(captured>UINT64_MAX-duration || presentation>INT64_MAX-(int64_t)(duration/10))return -1;
    size_t skipped=0;
    if (discontinuity)
        bk_pcm_queue_reset(q);
    if (size > BK_PCM_QUEUE_BYTES) {
        size_t skip = size - BK_PCM_QUEUE_BYTES;
        skipped=skip/BK_PCM_FRAME_BYTES;
        if (data)
            data += skip;
        size = BK_PCM_QUEUE_BYTES;
        bk_pcm_queue_reset(q);
    }
    if (q->count + size > BK_PCM_QUEUE_BYTES) {
        size_t drop = q->count + size - BK_PCM_QUEUE_BYTES;
        q->start = (q->start + drop) % BK_PCM_QUEUE_BYTES;
        q->count -= drop;
        q->epoch++;
    }
    size_t offset = (q->start + q->count) % BK_PCM_QUEUE_BYTES;
    size_t first = BK_PCM_QUEUE_BYTES - offset;
    if (first > size)
        first = size;
    if (silent) {
        memset(q->data + offset, 0, first);
        memset(q->data, 0, size - first);
    } else if (size) {
        memcpy(q->data + offset, data, first);
        memcpy(q->data, data + first, size - first);
    }
    q->count += size;
    for(size_t i=0;i<size/BK_PCM_FRAME_BYTES;i++) {
        size_t at=(offset/BK_PCM_FRAME_BYTES+i)%BK_PCM_QUEUE_FRAMES;
        q->captured[at]=captured?captured+(uint64_t)(skipped+i)*10000000u/48000u:0;
        q->presentation[at]=presentation+(int64_t)((uint64_t)(skipped+i)*1000000u/48000u);
    }
    return 0;
}
static inline size_t bk_pcm_queue_read_timed(bk_pcm_queue *q, uint8_t *data, size_t capacity,
                                       uint64_t *epoch, uint64_t *captured, int64_t *presentation) {
    size_t size = q->count < capacity ? q->count : capacity;
    size -= size % BK_PCM_FRAME_BYTES;
    *captured=size?q->captured[q->start/BK_PCM_FRAME_BYTES]:0;
    *presentation=size?q->presentation[q->start/BK_PCM_FRAME_BYTES]:0;
    *epoch=q->epoch;
    if(!size || !data)return size;
    size_t first = BK_PCM_QUEUE_BYTES - q->start;
    if (first > size)
        first = size;
    memcpy(data, q->data + q->start, first);
    memcpy(data + first, q->data, size - first);
    q->start = (q->start + size) % BK_PCM_QUEUE_BYTES;
    q->count -= size;
    *epoch = q->epoch;
    return size;
}
static inline int bk_pcm_queue_push(bk_pcm_queue *q,const uint8_t *data,size_t size,int silent,int gap) {
    return bk_pcm_queue_push_timed(q,data,size,silent,gap,0,0);
}
static inline size_t bk_pcm_queue_read(bk_pcm_queue *q,uint8_t *data,size_t capacity,uint64_t *epoch) {
    uint64_t captured;int64_t presentation;
    return bk_pcm_queue_read_timed(q,data,capacity,epoch,&captured,&presentation);
}
// Clock supplied by the backend (or fixture), never inferred from queue reads.
static inline uint64_t bk_pcm_capture_age(uint64_t now,uint64_t captured) {
    return !captured?UINT64_MAX:(now>captured?now-captured:0);
}
#endif
