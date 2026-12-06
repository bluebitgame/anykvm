//go:build cgo

/* Classic RemoteFX decoding, independently derived from the existing Go
 * decoder and this project's encoder. Integer wrapping and RLGR termination
 * deliberately match the Go fallback, including implicitly zero-filled tails. */
#include "source_remotefx_decode.h"
#include "source_decode_budget.h"
#include "progressive_cpu_detect.h"
#include <string.h>

#include "source_remotefx_entropy.h"

/* The ABI keeps parsing/entropy common, dispatching a whole plane and row at
 * a time. The kernels have compile-time ISA/width and no per-coefficient mode. */
typedef void (*fx_transform)(int16_t *, const uint8_t *);
typedef void (*fx_paint)(uint8_t *, const int16_t *, const int16_t *, const int16_t *, unsigned);
#define FX_DECLARE(suffix) \
    void bk_fx_transform_##suffix(int16_t *, const uint8_t *); \
    void bk_fx_paint_##suffix(uint8_t *, const int16_t *, const int16_t *, const int16_t *, unsigned)
FX_DECLARE(scalar);
#if defined(__x86_64__) || defined(_M_X64)
FX_DECLARE(ssse3); FX_DECLARE(avx); FX_DECLARE(avx2); FX_DECLARE(avx512);
#elif defined(__aarch64__) || defined(_M_ARM64)
FX_DECLARE(neon);
#endif
typedef struct { fx_transform transform; fx_paint paint; const char *name; } fx_kernel;
static const fx_kernel fx_kernels[8] = {
    [0] = {bk_fx_transform_scalar, bk_fx_paint_scalar, "native C scalar"},
#if defined(__x86_64__) || defined(_M_X64)
    [4] = {bk_fx_transform_ssse3, bk_fx_paint_ssse3, "native C SSE3/SSSE3"},
    [7] = {bk_fx_transform_avx, bk_fx_paint_avx, "native C SSE4.2/AVX"},
    [2] = {bk_fx_transform_avx2, bk_fx_paint_avx2, "native C AVX2"},
    [3] = {bk_fx_transform_avx512, bk_fx_paint_avx512, "native C AVX-512"},
#elif defined(__aarch64__) || defined(_M_ARM64)
    [1] = {bk_fx_transform_neon, bk_fx_paint_neon, "native C NEON"},
#endif
};
int bk_fx_decode_select(int requested) {
    unsigned tiers = supported_tiers() | 1;
    if (requested >= 0) return requested < 8 && (tiers & (1u << requested)) ? requested : -1;
    const int order[] = {3, 2, 7, 4, 1, 0};
    for (unsigned i = 0; i < sizeof(order)/sizeof(*order); i++)
        if (tiers & (1u << order[i])) return order[i];
    return 0;
}
const char *bk_fx_decode_name(int tier) {
    return tier >= 0 && tier < 8 && fx_kernels[tier].name ? fx_kernels[tier].name : "unavailable";
}

static unsigned fx_u16(const uint8_t *p) { return p[0] | ((unsigned)p[1] << 8); }
static uint32_t fx_u32(const uint8_t *p) { return fx_u16(p) | ((uint32_t)fx_u16(p+2) << 16); }
/* Preflight the entire update before either output route writes anything.
 * Charge transforms and worst-case region painting, including duplicate tiles
 * and regions across multiple blocks. No allocation or entropy work here. */
static int fx_work_budget(const uint8_t *wire, size_t bytes) {
    size_t remaining=BK_RDP_DECODE_WORK_LIMIT;
    unsigned regions=1;
    for(size_t pos=17;pos<bytes;) {
        if(bytes-pos<6 || !bk_decode_charge(&remaining,1))return 0;
        const uint8_t *block=wire+pos;
        size_t size=fx_u32(block+2);
        if(size<6 || size>bytes-pos)return 0;
        if(fx_u16(block)==0xccc6) {
            if(size<15)return 0;
            regions=fx_u16(block+9);
            if(15u+(size_t)regions*8!=size || !bk_decode_charge(&remaining,regions))return 0;
            if(!regions)regions=1;
        } else if(fx_u16(block)==0xccc7) {
            if(size<22)return 0;
            size_t per_tile=(3u+(size_t)regions)*4096u;
            unsigned tiles=fx_u16(block+16);
            if(tiles>remaining/per_tile)return 0;
            remaining-=(size_t)tiles*per_tile;
        }
        pos+=size;
    }
    return 1;
}
typedef struct { unsigned left, top, right, bottom; } fx_rect;
static fx_rect fx_rectangle(const uint8_t *p) {
    return (fx_rect){fx_u16(p),fx_u16(p+2),fx_u16(p+4),fx_u16(p+6)};
}
static unsigned fx_max(unsigned a, unsigned b) { return a > b ? a : b; }
static void fx_blit(const fx_kernel *kernel, uint8_t *pixels, unsigned width,
                    const int16_t planes[3][4096], unsigned x, unsigned y,
                    fx_rect dest, const uint8_t *regions, unsigned count) {
    for (unsigned i = 0; i < (count ? count : 1); i++) {
        fx_rect r = dest;
        if (count) {
            const uint8_t *p = regions + 8*i;
            r.left = dest.left + fx_u16(p); r.top = dest.top + fx_u16(p+2);
            r.right = r.left + fx_u16(p+4); r.bottom = r.top + fx_u16(p+6);
        }
        unsigned left = fx_max(x, fx_max(dest.left, r.left));
        unsigned top = fx_max(y, fx_max(dest.top, r.top));
        unsigned right = fx_min(x+64, fx_min(dest.right, r.right));
        unsigned bottom = fx_min(y+64, fx_min(dest.bottom, r.bottom));
        if (right <= left || bottom <= top) continue;
        for (unsigned row = top; row < bottom; row++) {
            unsigned j = (row-y)*64 + left-x;
            kernel->paint(pixels + ((size_t)row*width+left)*4,
                          planes[0]+j, planes[1]+j, planes[2]+j, right-left);
        }
    }
}
static int fx_emit(void *context, bk_fx_tile_sink sink,
                   const int16_t planes[3][4096], unsigned x, unsigned y,
                   fx_rect dest, const uint8_t *regions, unsigned count) {
    for (unsigned i=0; i<(count?count:1); i++) {
        fx_rect r=dest;
        if (count) {
            const uint8_t *p=regions+8*i;
            r.left=dest.left+fx_u16(p); r.top=dest.top+fx_u16(p+2);
            r.right=r.left+fx_u16(p+4); r.bottom=r.top+fx_u16(p+6);
        }
        unsigned left=fx_max(x,fx_max(dest.left,r.left)),top=fx_max(y,fx_max(dest.top,r.top));
        unsigned right=fx_min(x+64,fx_min(dest.right,r.right)),bottom=fx_min(y+64,fx_min(dest.bottom,r.bottom));
        if (right>left && bottom>top && !sink(context,&planes[0][0],x,y,left,top,right,bottom)) return 0;
    }
    return 1;
}
#define FX_TILE_OUTPUT 0
#include "source_remotefx_parse.h"
#undef FX_TILE_OUTPUT
#define FX_TILE_OUTPUT 1
#include "source_remotefx_parse.h"
#undef FX_TILE_OUTPUT
