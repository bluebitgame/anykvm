#ifndef BK_ICT8_PLANES_H
#define BK_ICT8_PLANES_H
#include <stdint.h>
// FIRST auxiliary metadata shared by GPU classification and CPU dispatch.
enum { BK_PROGRESSIVE_FIRST_GRAY = 0x04000000u };
// Borrowed mapped array slices. The GPU job outlives every CPU consumer.
typedef struct {
    const uint8_t *plane[3];
    uint32_t pitch[3];
    uint32_t rows;
} bk_ict8_planes;
#endif
