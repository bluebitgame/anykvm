#ifndef CURSOR_DARWIN_H
#define CURSOR_DARWIN_H

#include <stdint.h>

typedef struct {
    uint8_t *pixels;
    int      width;
    int      height;
    int      hot_x;
    int      hot_y;
    int      source_width;
    int      source_height;
    int      versioned;
    int      has_pixels;
    int      recovering;
} cursor_result_t;

int              cursor_available(void);
cursor_result_t *cursor_capture(void);
cursor_result_t *cursor_capture_native(void);
void             cursor_free(cursor_result_t *cr);


// Per-capture cache; all native access is serialized on the AppKit main queue.
void *cursor_cache_create(void);
void cursor_cache_destroy(void *cache);
cursor_result_t *cursor_capture_cached(void *cache, int native, int *unchanged);
cursor_result_t *cursor_capture_cached_input(void *cache, int native, int *unchanged,
    uint64_t keyboard, uint64_t motion, int recent_keyboard);

#endif
