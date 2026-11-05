#ifndef ANYKVM_YCOCG_NATIVE_H
#define ANYKVM_YCOCG_NATIVE_H
#include <stdint.h>
/* AMD64: 0=SSE2, 1=AVX2, 2=AVX-512F/BW. ARM64 uses NEON. */
void bk_ycocg420(int simd, int nv12, uint8_t *dst, const uint8_t *first,
    const uint8_t *uv, int first_stride, int uv_stride, int width, int height);
void bk_planar_delta(int simd, uint8_t *dst, const uint8_t *row,
    const uint8_t *previous, int size);
#endif
