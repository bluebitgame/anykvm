#pragma once
#include <stdint.h>

typedef struct {
    int width, height, pixel_width, pixel_height, usable;
    double refresh_rate;
} bk_display_mode;

uint32_t bk_display_index_id(int index);
int bk_display_find_physical(uint32_t excluded, int *index, uint32_t *display);
int bk_display_current_id(uint32_t display, bk_display_mode *mode);
