#ifndef ANYKVM_SOURCE_REMOTEFX_DECODE_H
#define ANYKVM_SOURCE_REMOTEFX_DECODE_H
#include <stddef.h>
#include <stdint.h>

/* Independent MS-RDPRFX classic decoding; no encoder state or external codec.
 * Tiers use the same numbers and CPU/OS safety gates as progressive_native.h. */
int bk_fx_decode_select(int requested);
const char *bk_fx_decode_name(int tier);
int bk_fx_decode(int tier, const uint8_t *wire, size_t bytes,
                 uint8_t *pixels, size_t capacity, int width, int height);
/* The sink consumes three contiguous signed 64x64 planes synchronously.
 * x/y are tile origin; the remaining coordinates are the clipped dirty area. */
typedef int (*bk_fx_tile_sink)(void *, const int16_t *, unsigned, unsigned,
                              unsigned, unsigned, unsigned, unsigned);
int bk_fx_decode_tiles(int tier, const uint8_t *wire, size_t bytes,
                       int width, int height, uintptr_t context, uintptr_t sink);
#endif
