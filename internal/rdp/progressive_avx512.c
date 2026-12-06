//go:build cgo

/* Optional AVX-512F/BW kernels. Baseline feature detection and all callers stay
 * outside this translation unit's target functions. No VL/DQ/VBMI2 required. */
#include "progressive_simd.h"
#if defined(ANYKVM_RFX_AVX512)
#include <immintrin.h>
#include <string.h>
#include "progressive_quality.h"
#define TARGET512 ANYKVM_RFX_TARGET_AVX512

static inline TARGET512 __m512i load16(const int32_t *p) { return _mm512_loadu_si512(p); }
static inline TARGET512 void store16(int32_t *p,__m512i v) { _mm512_storeu_si512(p,v); }
static inline TARGET512 __m512i sign_words512(__m512i v,__m512i source) {
    return _mm512_mask_sub_epi16(v,_mm512_cmp_epi16_mask(source,_mm512_setzero_si512(),_MM_CMPINT_LT),
        _mm512_setzero_si512(),v);
}
TARGET512 void bk_rfx_prepare_first_avx512(int32_t *coeffs,int16_t *cache,unsigned quality,unsigned component) {
    unsigned start = 0;
    for (unsigned band = 0; band < 10; ++band) {
        unsigned end = bk_progressive_band_ends[band], i = start;
        unsigned n = bk_progressive_official(quality) ?
            bk_progressive_qbit(quality,component,bk_progressive_band_order[band]) : band == 9 ? 0 : quality;
        for (; i+32 <= end; i += 32) {
            __m256i lo = _mm512_cvtsepi32_epi16(load16(coeffs+i));
            __m256i hi = _mm512_cvtsepi32_epi16(load16(coeffs+i+16));
            __m512i v = _mm512_inserti64x4(_mm512_castsi256_si512(lo),hi,1);
            _mm512_storeu_si512(cache+i,v);
            if (n) {
                __m128i shift = _mm_cvtsi32_si128((int)n);
                v = band == 9 ? _mm512_sra_epi16(v,shift) :
                    sign_words512(_mm512_sra_epi16(_mm512_abs_epi16(v),shift),v);
                store16(coeffs+i,_mm512_cvtepi16_epi32(_mm512_castsi512_si256(v)));
                store16(coeffs+i+16,_mm512_cvtepi16_epi32(_mm512_extracti64x4_epi64(v,1)));
            }
        }
        for (; i < end; ++i) {
            int32_t v = coeffs[i]; cache[i] = (int16_t)v;
            coeffs[i] = band == 9 ? v>>n : v < 0 ? -((-v)>>n) : v>>n;
        }
        start = end;
    }
    for (unsigned i = 4080;; i -= 16) {
        store16(coeffs+i,_mm512_sub_epi32(load16(coeffs+i),load16(coeffs+i-1)));
        if (i == 4016) break;
    }
    _mm256_zeroupper();
}
TARGET512 size_t bk_rfx_zero_run_avx512(const int32_t *p,size_t count) {
    size_t i = 0;
    for (; i+16 <= count; i += 16) {
        unsigned equal = _mm512_cmpeq_epi32_mask(load16(p+i),_mm512_setzero_si512());
        if (equal != 65535) return i+(unsigned)__builtin_ctz((~equal)&65535);
    }
    while (i < count && !p[i]) ++i;
    return i;
}
TARGET512 size_t bk_rfx_zero_run16_avx512(const int16_t *p,size_t count) {
    size_t i = 0;
    for (; i+32 <= count; i += 32) {
        uint32_t equal = _mm512_cmpeq_epi16_mask(_mm512_loadu_si512(p+i),_mm512_setzero_si512());
        if (equal != UINT32_MAX) return i+(unsigned)__builtin_ctz(~equal);
    }
    while (i < count && !p[i]) ++i;
    return i;
}
static inline TARGET512 __m512i next16(__m512i v,int32_t next) {
    v = _mm512_permutexvar_epi32(_mm512_setr_epi32(1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,15),v);
    return _mm512_mask_mov_epi32(v,0x8000,_mm512_set1_epi32(next));
}
static inline TARGET512 __m512i previous16(__m512i v,int32_t previous) {
    v = _mm512_permutexvar_epi32(_mm512_setr_epi32(0,0,1,2,3,4,5,6,7,8,9,10,11,12,13,14),v);
    return _mm512_mask_mov_epi32(v,1,_mm512_set1_epi32(previous));
}
static inline TARGET512 void even_odd32narrow(const int16_t *p,__m512i *even,__m512i *odd) {
    __m512i v = _mm512_loadu_si512(p);
    *even = _mm512_srai_epi32(_mm512_slli_epi32(v,16),16);
    *odd = _mm512_srai_epi32(v,16);
}
/* Mask the final horizontal group instead of falling back to scalar on the
 * 31/17/9 reduce-extrapolate boundaries. Unused lanes never touch memory. */
static inline TARGET512 __mmask16 lane_mask16(unsigned count) {
    return (__mmask16)((1u<<count)-1);
}
static TARGET512 void dwt_line16(const int32_t *input,int32_t *low,int32_t *high,unsigned size) {
    unsigned n = size/2,lo = (size+1)/2;
    for (unsigned i = 0; i < n; i += 16) {
        unsigned take = n-i < 16 ? n-i : 16, words = 2*take;
        __m512i a = _mm512_maskz_loadu_epi32(lane_mask16(words < 16 ? words : 16),input+2*i);
        __m512i b = _mm512_maskz_loadu_epi32(lane_mask16(words > 16 ? words-16 : 0),input+2*i+16);
        __m512i even = _mm512_permutex2var_epi32(a,_mm512_setr_epi32(0,2,4,6,8,10,12,14,16,18,20,22,24,26,28,30),b);
        __m512i odd = _mm512_permutex2var_epi32(a,_mm512_setr_epi32(1,3,5,7,9,11,13,15,17,19,21,23,25,27,29,31),b);
        unsigned right = 2*(i+take) < size ? 2*(i+take) : size-2;
        __m512i next = _mm512_mask_mov_epi32(next16(even,0),(__mmask16)(1u<<(take-1)),_mm512_set1_epi32(input[right]));
        __m512i v = _mm512_sub_epi32(_mm512_sub_epi32(_mm512_add_epi32(odd,odd),even),next);
        _mm512_mask_storeu_epi32(high+i,lane_mask16(take),_mm512_srai_epi32(_mm512_add_epi32(v,_mm512_set1_epi32(2)),2));
    }
    for (unsigned i = 0; i < n; i += 16) {
        unsigned take = n-i < 16 ? n-i : 16;
        // Extracting evens through the same bounded loads avoids gather loads.
        __m512i a = _mm512_maskz_loadu_epi32(lane_mask16(2*take < 16 ? 2*take : 16),input+2*i);
        __m512i b = _mm512_maskz_loadu_epi32(lane_mask16(2*take > 16 ? 2*take-16 : 0),input+2*i+16);
        __m512i even = _mm512_permutex2var_epi32(a,_mm512_setr_epi32(0,2,4,6,8,10,12,14,16,18,20,22,24,26,28,30),b);
        __m512i h = _mm512_maskz_loadu_epi32(lane_mask16(take),high+i);
        __m512i sum = _mm512_add_epi32(previous16(h,high[i ? i-1 : 0]),h);
        _mm512_mask_storeu_epi32(low+i,lane_mask16(take),_mm512_add_epi32(even,
            _mm512_srai_epi32(_mm512_add_epi32(sum,_mm512_set1_epi32(1)),1)));
    }
    if (lo > n) low[n] = input[2*n]+high[n-1];
}
static TARGET512 void dwt_reduce_line16(const int32_t *input,int32_t *low,int32_t *high,unsigned size,int simd) {
    (void)simd; dwt_line16(input,low,high,size);
}
static TARGET512 void first_line32(const int16_t *input,int32_t *low,int32_t *high,int reduced,int simd) {
    (void)simd;
    unsigned n = reduced ? 31 : 32,lo = reduced ? 33 : 32;
    for (unsigned i = 0; i < n; i += 16) {
        unsigned take = n-i < 16 ? n-i : 16;
        __m512i even,odd; even_odd32narrow(input+2*i,&even,&odd);
        unsigned right = 2*(i+16) < 64 ? 2*(i+16) : 62;
        __m512i v = _mm512_sub_epi32(_mm512_sub_epi32(_mm512_add_epi32(odd,odd),even),next16(even,input[right]));
        _mm512_mask_storeu_epi32(high+i,lane_mask16(take),_mm512_srai_epi32(_mm512_add_epi32(v,_mm512_set1_epi32(2)),2));
    }
    for (unsigned i = 0; i < n; i += 16) {
        unsigned take = n-i < 16 ? n-i : 16;
        __m512i even,odd; even_odd32narrow(input+2*i,&even,&odd);
        __m512i h = _mm512_maskz_loadu_epi32(lane_mask16(take),high+i);
        __m512i sum = _mm512_add_epi32(previous16(h,high[i ? i-1 : 0]),h);
        _mm512_mask_storeu_epi32(low+i,lane_mask16(take),_mm512_add_epi32(even,
            _mm512_srai_epi32(_mm512_add_epi32(sum,_mm512_set1_epi32(1)),1)));
    }
    for (unsigned i = n; i < lo; ++i) {
        int32_t v = 2*i < 64 ? input[2*i] : 2*(int32_t)input[63]-input[62];
        int32_t left = i <= n ? high[i ? i-1 : 0] : 0;
        int32_t right = i < n ? high[i] : 0;
        low[i] = v+((left+right+1)>>1);
    }
}
#define ANYKVM_REDUCE_LINE_CUSTOM 1
#define ANYKVM_FIRST_LINE_CUSTOM 1
#define ANYKVM_REDUCE_TARGET TARGET512
#define ANYKVM_REDUCE_LINE dwt_reduce_line16
#define ANYKVM_REDUCE_DWT bk_rfx_dwt_reduce_avx512
#define ANYKVM_REDUCE_LANES 16
#define ANYKVM_REDUCE_VEC __m512i
#define ANYKVM_REDUCE_LOAD load16
#define ANYKVM_REDUCE_STORE store16
#define ANYKVM_REDUCE_CONST _mm512_set1_epi32
#define ANYKVM_REDUCE_ADD _mm512_add_epi32
#define ANYKVM_REDUCE_SUB _mm512_sub_epi32
#define ANYKVM_REDUCE_SHIFT _mm512_srai_epi32
#define ANYKVM_REDUCE_QUANT_SHIFT(v,n) _mm512_sra_epi32(v,_mm_cvtsi32_si128((int)n))
#define ANYKVM_REDUCE_NEXT next16
#define ANYKVM_REDUCE_PREVIOUS previous16
#define ANYKVM_FIRST_VERTICAL first_vertical32
#define ANYKVM_FIRST_LINE first_line32
#define ANYKVM_FIRST_LANES 32
#define ANYKVM_FIRST_VEC __m512i
#define ANYKVM_FIRST_LOAD32(p) ANYKVM_FIRST_LOAD(p)
#define ANYKVM_FIRST_EVEN_ODD even_odd32narrow
#define ANYKVM_FIRST_LOAD(p) _mm512_loadu_si512(p)
#define ANYKVM_FIRST_STORE(p,v) _mm512_storeu_si512(p,v)
#define ANYKVM_FIRST_CONST _mm512_set1_epi16
#define ANYKVM_FIRST_ADD _mm512_add_epi16
#define ANYKVM_FIRST_SUB _mm512_sub_epi16
#define ANYKVM_FIRST_SHIFT _mm512_srai_epi16
#define ANYKVM_FIRST_SIMD 1
#include "progressive_first.h"
#define ANYKVM_REDUCE_FIRST_VERTICAL first_vertical32
#define ANYKVM_REDUCE_FIRST_LINE first_line32
#define ANYKVM_REDUCE_SIMD 1
#include "progressive_reduce.h"

static inline __attribute__((always_inline)) TARGET512 void bk_rfx_dwt_avx512_impl(const int16_t *first_input, bk_rfx_dwt_scratch *scratch, int32_t *bands, int32_t *coeffs, unsigned quantization, int prepared) {
    const int32_t *input = NULL;
    int32_t low[32], high[32];
    int32_t *vertical = scratch->wide;
    size_t offset = 0;
    for (unsigned size = 64; size >= 16; size /= 2) {
        unsigned n = size / 2;
        if (size == 64) { if (!prepared) first_vertical32(first_input, scratch->narrow, 0, 1); }
        else {
            for (unsigned y = 0; y < n; ++y) {
                unsigned right = 2 * y + 2 < size ? 2 * y + 2 : size - 2;
                for (unsigned x = 0; x < size; x += 16) {
                    __m512i even = load16(input + 2 * y * size + x);
                    __m512i odd = load16(input + (2 * y + 1) * size + x);
                    __m512i next = load16(input + right * size + x);
                    __m512i value = _mm512_sub_epi32(_mm512_sub_epi32(_mm512_add_epi32(odd, odd), even), next);
                    store16(vertical + (n + y) * size + x, _mm512_srai_epi32(_mm512_add_epi32(value, _mm512_set1_epi32(2)), 2));
                }
            }
            for (unsigned y = 0; y < n; ++y) {
                unsigned previous = y ? y - 1 : 0;
                for (unsigned x = 0; x < size; x += 16) {
                    __m512i a = load16(vertical + (n + previous) * size + x);
                    __m512i b = load16(vertical + (n + y) * size + x);
                    __m512i even = load16(input + 2 * y * size + x);
                    __m512i sum = _mm512_add_epi32(_mm512_add_epi32(a, b), _mm512_set1_epi32(1));
                    store16(vertical + y * size + x, _mm512_add_epi32(even, _mm512_srai_epi32(sum, 1)));
                }
            }
        }
        for (unsigned y = 0; y < size; ++y) {
            if (size == 64) first_line32(scratch->narrow+y*64, low, high, 0, 1);
            else dwt_line16(vertical + y * size, low, high, size);
            unsigned low_band = y < n ? 3 : 1, high_band = y < n ? 0 : 2;
            memcpy(bands + low_band * n * n + (y % n) * n, low, n * sizeof(int32_t));
            memcpy(bands + high_band * n * n + (y % n) * n, high, n * sizeof(int32_t));
        }
        size_t count = 3 * n * n;
        memcpy(coeffs + offset, bands, count * sizeof(int32_t));
        offset += count;
        input = bands + count;
    }
    memcpy(coeffs + offset, input, 64 * sizeof(int32_t));
    unsigned quant_bits = quantization - 1;
    __m128i quant_shift = _mm_cvtsi32_si128((int)quant_bits);
    __m512i round = _mm512_set1_epi32((int)(1u << (quant_bits - 1)));
    for (size_t i = 0; i < 4096; i += 16) {
        store16(coeffs + i, _mm512_sra_epi32(_mm512_add_epi32(load16(coeffs + i), round), quant_shift));
    }
    for (size_t i = 4080; i >= 4048; i -= 16) {
        store16(coeffs + i, _mm512_sub_epi32(load16(coeffs + i), load16(coeffs + i - 1)));
    }
    for (size_t i = 4047; i > 4032; --i) coeffs[i] -= coeffs[i - 1];
    _mm256_zeroupper();
}
TARGET512 void bk_rfx_dwt_avx512(const int16_t *first_input, bk_rfx_dwt_scratch *scratch, int32_t *bands, int32_t *coeffs, unsigned quantization) { bk_rfx_dwt_avx512_impl(first_input,scratch,bands,coeffs,quantization,0); }
TARGET512 void bk_rfx_dwt_avx512_vertical(const int16_t *first_input, bk_rfx_dwt_scratch *scratch, int32_t *bands, int32_t *coeffs, unsigned quantization) { bk_rfx_dwt_avx512_impl(first_input,scratch,bands,coeffs,quantization,1); }

static inline TARGET512 __m512i color16(__m512i a,__m512i b,int16_t wb,int16_t wg,int16_t wr) {
    __m512i weights = _mm512_broadcast_i32x4(_mm_setr_epi16(wb,wg,wr,0,wb,wg,wr,0));
    a = _mm512_madd_epi16(a,weights); b = _mm512_madd_epi16(b,weights);
    a = _mm512_add_epi32(a,_mm512_shuffle_epi32(a,0xb1));
    b = _mm512_add_epi32(b,_mm512_shuffle_epi32(b,0xb1));
    return _mm512_unpacklo_epi64(_mm512_shuffle_epi32(a,0x88),_mm512_shuffle_epi32(b,0x88));
}
static inline TARGET512 void ict_store16(int16_t *p,__m512i v) {
    _mm256_storeu_si256((__m256i *)p,_mm512_cvtsepi32_epi16(v));
}
TARGET512 void bk_rfx_ict_avx512(int16_t planes[3][4096],const uint8_t *pixels,
        unsigned width,unsigned height,unsigned x,unsigned y) {
    unsigned columns = width-x < 64 ? width-x : 64;
    for (unsigned yy = 0; yy < 64; ++yy) {
        unsigned row = y+yy < height ? y+yy : height-1, offset = yy*64, xx = 0;
        const uint8_t *p = pixels+((size_t)row*width+x)*4;
        for (; xx+16 <= columns; xx += 16) {
            __m512i v = _mm512_loadu_si512(p+4*xx);
            __m512i a = _mm512_unpacklo_epi8(v,_mm512_setzero_si512());
            __m512i b = _mm512_unpackhi_epi8(v,_mm512_setzero_si512());
            ict_store16(planes[0]+offset+xx,_mm512_sub_epi32(_mm512_srai_epi32(color16(a,b,3735,19235,9798),10),_mm512_set1_epi32(4096)));
            ict_store16(planes[1]+offset+xx,_mm512_srai_epi32(color16(a,b,16403,-10868,-5535),10));
            ict_store16(planes[2]+offset+xx,_mm512_srai_epi32(color16(a,b,-2663,-13714,16377),10));
        }
        for (; xx < columns; ++xx) {
            int32_t b = p[4*xx],g = p[4*xx+1],r = p[4*xx+2];
            planes[0][offset+xx] = ((9798*r+19235*g+3735*b)>>10)-4096;
            planes[1][offset+xx] = (-5535*r-10868*g+16403*b)>>10;
            planes[2][offset+xx] = (16377*r-13714*g-2663*b)>>10;
        }
        for (; xx < 64; ++xx) for (unsigned c = 0; c < 3; ++c) planes[c][offset+xx] = planes[c][offset+columns-1];
    }
    _mm256_zeroupper();
}
static inline TARGET512 __m512i nv12_rgb16(__m512i v) {
    v = _mm512_srai_epi32(_mm512_add_epi32(v,_mm512_set1_epi32(128)),8);
    return _mm512_min_epi32(_mm512_max_epi32(v,_mm512_setzero_si512()),_mm512_set1_epi32(255));
}
TARGET512 void bk_rfx_ict_nv12_avx512(int16_t planes[3][4096],const uint8_t *pixels,
        unsigned width,unsigned height,unsigned x,unsigned y) {
    unsigned columns = width-x < 64 ? width-x : 64;
    size_t uv_stride = 2*((width+1)/2);
    for (unsigned yy = 0; yy < 64; ++yy) {
        unsigned row = y+yy < height ? y+yy : height-1, offset = yy*64, xx = 0;
        const uint8_t *luma = pixels+(size_t)row*width+x;
        const uint8_t *chroma = pixels+(size_t)width*height+(row/2)*uv_stride+x;
        for (; xx+16 <= columns; xx += 16) {
            __m128i uv = _mm_loadu_si128((const __m128i *)(chroma+xx));
            __m512i yp = _mm512_mullo_epi32(_mm512_sub_epi32(_mm512_cvtepu8_epi32(
                _mm_loadu_si128((const __m128i *)(luma+xx))),_mm512_set1_epi32(16)),_mm512_set1_epi32(298));
            __m512i u = _mm512_sub_epi32(_mm512_cvtepu8_epi32(_mm_shuffle_epi8(uv,
                _mm_setr_epi8(0,0,2,2,4,4,6,6,8,8,10,10,12,12,14,14))),_mm512_set1_epi32(128));
            __m512i v = _mm512_sub_epi32(_mm512_cvtepu8_epi32(_mm_shuffle_epi8(uv,
                _mm_setr_epi8(1,1,3,3,5,5,7,7,9,9,11,11,13,13,15,15))),_mm512_set1_epi32(128));
            __m512i b = nv12_rgb16(_mm512_add_epi32(yp,_mm512_mullo_epi32(u,_mm512_set1_epi32(541))));
            __m512i g = nv12_rgb16(_mm512_sub_epi32(_mm512_sub_epi32(yp,
                _mm512_mullo_epi32(u,_mm512_set1_epi32(55))),_mm512_mullo_epi32(v,_mm512_set1_epi32(136))));
            __m512i r = nv12_rgb16(_mm512_add_epi32(yp,_mm512_mullo_epi32(v,_mm512_set1_epi32(459))));
            __m512i yl = _mm512_add_epi32(_mm512_add_epi32(_mm512_mullo_epi32(r,_mm512_set1_epi32(9798)),
                _mm512_mullo_epi32(g,_mm512_set1_epi32(19235))),_mm512_mullo_epi32(b,_mm512_set1_epi32(3735)));
            __m512i ul = _mm512_add_epi32(_mm512_add_epi32(_mm512_mullo_epi32(r,_mm512_set1_epi32(-5535)),
                _mm512_mullo_epi32(g,_mm512_set1_epi32(-10868))),_mm512_mullo_epi32(b,_mm512_set1_epi32(16403)));
            __m512i vl = _mm512_add_epi32(_mm512_add_epi32(_mm512_mullo_epi32(r,_mm512_set1_epi32(16377)),
                _mm512_mullo_epi32(g,_mm512_set1_epi32(-13714))),_mm512_mullo_epi32(b,_mm512_set1_epi32(-2663)));
            ict_store16(planes[0]+offset+xx,_mm512_sub_epi32(_mm512_srai_epi32(yl,10),_mm512_set1_epi32(4096)));
            ict_store16(planes[1]+offset+xx,_mm512_srai_epi32(ul,10));
            ict_store16(planes[2]+offset+xx,_mm512_srai_epi32(vl,10));
        }
        for (; xx < columns; ++xx) {
            int32_t yp = 298*((int32_t)luma[xx]-16);
            int32_t u = (int32_t)chroma[xx/2*2]-128,v = (int32_t)chroma[xx/2*2+1]-128;
            int32_t b = (yp+541*u+128)>>8,g = (yp-55*u-136*v+128)>>8,r = (yp+459*v+128)>>8;
            b = b < 0 ? 0 : b > 255 ? 255 : b; g = g < 0 ? 0 : g > 255 ? 255 : g; r = r < 0 ? 0 : r > 255 ? 255 : r;
            planes[0][offset+xx] = ((9798*r+19235*g+3735*b)>>10)-4096;
            planes[1][offset+xx] = (-5535*r-10868*g+16403*b)>>10;
            planes[2][offset+xx] = (16377*r-13714*g-2663*b)>>10;
        }
        for (; xx < 64; ++xx) for (unsigned c = 0; c < 3; ++c) planes[c][offset+xx] = planes[c][offset+columns-1];
    }
    _mm256_zeroupper();
}
/* Classification spans 32 int16 lanes; a packed raw word is limited to 32 bits,
 * so raw emission deliberately uses 16 lanes for the two-bit quality bands. */
static inline TARGET512 uint32_t upgrade_pack512(const int16_t *p,unsigned n) {
    __m256i weights = n == 1 ? _mm256_setr_epi16(128,64,32,16,8,4,2,1,128,64,32,16,8,4,2,1) :
        _mm256_setr_epi16(16384,4096,1024,256,64,16,4,1,16384,4096,1024,256,64,16,4,1);
    __m256i sum = _mm256_madd_epi16(_mm256_loadu_si256((const __m256i *)p),weights);
    sum = _mm256_hadd_epi32(sum,sum); sum = _mm256_hadd_epi32(sum,sum);
    uint32_t lo = (uint32_t)_mm_cvtsi128_si32(_mm256_castsi256_si128(sum));
    uint32_t hi = (uint32_t)_mm_cvtsi128_si32(_mm256_extracti128_si256(sum,1));
    return (lo<<(8*n))|hi;
}
TARGET512 static inline __m512i upgrade_symbols32(__m512i values, unsigned n) {
    __m512i index = _mm512_add_epi16(values,_mm512_set1_epi16(-32765));
    __m512i table = _mm512_broadcast_i32x4(_mm_loadu_si128((const __m128i *)bk_progressive_srl_symbols[n-1]));
    return _mm512_shuffle_epi8(table,index);
}
#define ANYKVM_UPGRADE_TARGET TARGET512
#define ANYKVM_UPGRADE_PREPARE bk_rfx_prepare_upgrade_avx512
#define ANYKVM_UPGRADE_PREPARE_DIRECT bk_rfx_prepare_upgrade_direct_avx512
#define ANYKVM_UPGRADE_SIMD 1
#define ANYKVM_UPGRADE_LANES 32
#define ANYKVM_UPGRADE_PACK_LANES 16
#define ANYKVM_UPGRADE_MASK_STRIDE 1
#define ANYKVM_UPGRADE_VEC __m512i
#define ANYKVM_UPGRADE_LOAD(p) _mm512_loadu_si512(p)
#define ANYKVM_UPGRADE_STORE(p,v) _mm512_storeu_si512(p,v)
#define ANYKVM_UPGRADE_AND _mm512_and_si512
#define ANYKVM_UPGRADE_SHIFT(v,n) _mm512_sra_epi16(v,_mm_cvtsi32_si128((int)n))
#define ANYKVM_UPGRADE_CONST _mm512_set1_epi16
#define ANYKVM_UPGRADE_ABS _mm512_abs_epi16
#define ANYKVM_UPGRADE_GREATER _mm512_cmpgt_epi16_mask
#define ANYKVM_UPGRADE_MASK(v) (v)
#define ANYKVM_UPGRADE_ALL UINT32_MAX
#define ANYKVM_UPGRADE_SYMBOLS upgrade_symbols32
#define ANYKVM_UPGRADE_SIGN sign_words512
#define ANYKVM_UPGRADE_PACK upgrade_pack512
#include "progressive_upgrade.h"
#endif
