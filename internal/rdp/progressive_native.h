#ifndef ANYKVM_RDP_PROGRESSIVE_NATIVE_H
#define ANYKVM_RDP_PROGRESSIVE_NATIVE_H

#include <stddef.h>
#include <stdint.h>
#include "../gpuconv/ict8_planes.h"

/* Independently implemented from MS-RDPEGFX / the existing Go encoder. */
typedef struct {
    uint16_t x, y, width, height;
} anykvm_rfx_rect;

#define ANYKVM_RFX_MAX_TILES 8
#define ANYKVM_RFX_MAX_PACKETS 16
#define ANYKVM_RFX_CACHE_INT16 1

/* ICT input is one 64x64 Tile: three contiguous int16 planes in CPU ICT range.
 * ICT8_PLANES borrows three mapped RGBA8 slices via bk_ict8_planes until CPU
 * frame release. Workers expand directly into their DWT scratch planes.
 * ICT8_TRANSPOSED has column-major bytes and fuses expansion with vertical DWT.
 * Input value3 is retired and rejected.
 * All ICT formats are prepared Tile inputs, never raw capture inputs. */
enum { ANYKVM_RFX_BGRA = 0, ANYKVM_RFX_NV12 = 1, ANYKVM_RFX_ICT = 2, ANYKVM_RFX_ICT8_PLANES = 4, ANYKVM_RFX_ICT8_TRANSPOSED = 5 };
// Internal trusted prepared-tile flag: both chroma coefficient planes are zero.
// It is never a wire flag and never inferred from sampled pixels.
#define ANYKVM_RFX_GRAYSCALE 0x100

static inline size_t bk_rfx_input_tile_bytes(int format) {
    format&=~ANYKVM_RFX_GRAYSCALE;
    return (format==ANYKVM_RFX_ICT8_PLANES||format==ANYKVM_RFX_ICT8_TRANSPOSED)?sizeof(bk_ict8_planes):format==ANYKVM_RFX_ICT?24576:format==ANYKVM_RFX_NV12?6144:16384;
}

void *bk_rfx_open(char *message, size_t capacity);
/* Four native x86 tiers. Scalar is a correctness reference; BASELINE is NEON
 * on ARM64 and an SSSE3 alias on x86. SSE41 is also an SSSE3 alias. */
enum {
    ANYKVM_RFX_SIMD_SCALAR = 0,
    ANYKVM_RFX_SIMD_BASELINE = 1,
    ANYKVM_RFX_SIMD_AVX2 = 2,
    ANYKVM_RFX_SIMD_AVX512 = 3,
    ANYKVM_RFX_SIMD_SSSE3 = 4,
    ANYKVM_RFX_SIMD_SSE41 = 5,
    ANYKVM_RFX_SIMD_AVX = 7,
    ANYKVM_RFX_SIMD_SSE42 = ANYKVM_RFX_SIMD_AVX
};
/* A forced optional backend is rejected when CPU/OS support is absent. */
int bk_rfx_set_simd(void *context, int mode);
/* Uniform scalar quantization for all bands/components, 6..15; default is 6. */
int bk_rfx_set_quantization(void *context, int quantization);
void bk_rfx_disable_simd(void *context);
const char *bk_rfx_backend(void *context);
int bk_rfx_run(void *context, const uint8_t *pixels, size_t pixel_bytes,
               uint32_t width, uint32_t height, const anykvm_rfx_rect *rects,
               size_t count, uint32_t frame, int first, const uint8_t **output,
               size_t *output_bytes, char *message, size_t capacity);
/* NV12 is tightly packed Y + UV with ceil(width/2)*2 UV stride, BT.709 video range. */
int bk_rfx_run_format(void *context, const uint8_t *pixels, size_t pixel_bytes, int format,
               uint32_t width, uint32_t height, const anykvm_rfx_rect *rects,
               size_t count, uint32_t frame, int first, const uint8_t **output,
               size_t *output_bytes, char *message, size_t capacity);
void bk_rfx_close(void *context);
int bk_rfx_simd(void *context);
/* Transfer output ownership to a stream batch and recycle its prior allocation. */
void bk_rfx_exchange_output(void *context, uint8_t **data, size_t *capacity);

enum { ANYKVM_RFX_SIMPLE = 0, ANYKVM_RFX_FIRST = 1, ANYKVM_RFX_UPGRADE = 2 };
/* Synchronous, caller-owned full tile-grid cache: 3*4096 int16 coefficients
 * per tile, row-major. FIRST writes base quantization before LL differencing;
 * 8-bit ICT and quantization >= 6 bound retained values to +/-18432.
 * UPGRADE reads it without retaining any pointers. extra_bits selects FIRST 50%
 * (0x100), UPGRADE 75% (0x101), UPGRADE 100% from 75% (0x102), or direct
 * UPGRADE 100% from FIRST 50% (0x103), FIRST 25% (0x104), or UPGRADE 50%
 * from 25% (0x105). Values 1..4 retain the
 * legacy uniform precision ABI used by entropy fixtures. */
int bk_rfx_run_pass(void *context, const uint8_t *pixels, size_t pixel_bytes, int format,
               uint32_t width, uint32_t height, const anykvm_rfx_rect *rects,
               size_t count, uint32_t frame, int first, int pass, unsigned extra_bits,
               int16_t *cache, size_t cache_count, const uint8_t **output,
               size_t *output_bytes, char *message, size_t capacity);

/* Tile blocks only; the caller builds one region after ordered collection. */
int bk_rfx_run_tiles(void *context, const uint8_t *pixels, size_t pixel_bytes, int format,
               uint32_t width, uint32_t height, const anykvm_rfx_rect *rects,
               size_t count, int pass, unsigned extra_bits, int16_t *cache, size_t cache_count,
               const uint8_t **output, size_t *output_bytes, char *message, size_t capacity);

/* Consecutive independently framed packets, at most eight tiles each. ends[]
 * contains cumulative rectangle counts; lengths[] receives packet byte sizes. */
int bk_rfx_run_packets(void *context, const uint8_t *pixels, size_t pixel_bytes, int format,
               uint32_t width, uint32_t height, const anykvm_rfx_rect *rects, size_t count,
               const size_t *ends, size_t packet_count, uint32_t frame, int first, int pass,
               unsigned extra_bits, int16_t *cache, size_t cache_count,
               const uint8_t **output, size_t *output_bytes, size_t *lengths,
               char *message, size_t capacity);

#endif
