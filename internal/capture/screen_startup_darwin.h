#pragma once

// Enumeration and preparation can overlap for a virtual desktop. These are
// individual phase durations, so their sum is not the total open time.
typedef struct {
    double enumeration_ms;
    double prepare_ms;
    double stream_ms;
} bk_screen_startup_info;

// Returns an owned future. open consumes it, including on failure. Cancelling
// abandons it without waiting; native work retains and cleans its own resources.
void *bk_screen_prepare_virtual(int source_width, int source_height, int fps, int codec,
    int bitrate, int disable_low_latency, int h264_profile, int encoder_buffer_frames,
    int rdp_full_range);
void bk_screen_cancel_preparation(void *preparation);

// Read-only enumeration can run during desktop takeover. Its owned result is
// consumed by open, after takeover has finished, or released on startup failure.
void *bk_screen_begin_enumeration(void);
void bk_screen_cancel_enumeration(void *enumeration);

void *bk_screen_cancel_new(void);
void bk_screen_cancel_trigger(void *cancel);
void bk_screen_cancel_free(void *cancel);
