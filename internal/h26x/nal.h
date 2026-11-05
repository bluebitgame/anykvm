#ifndef ANYKVM_H26X_NAL_H
#define ANYKVM_H26X_NAL_H
#include <stdint.h>

// Offset and size include the canonical four-byte Annex-B start code.
typedef struct {
    uint32_t offset, size;
} bk_h26x_nal;
_Static_assert(sizeof(bk_h26x_nal) == 8, "NAL metadata layout must match Go");
#endif
