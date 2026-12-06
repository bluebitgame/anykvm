//go:build cgo

// Original AVX2 implementations of the same fixed-point equations as
// progressive.go / progressive_native.c. No external codec code is used.
#include "progressive_simd.h"

#if defined(ANYKVM_RFX_AVX2)
#include <immintrin.h>
#include <string.h>
#include "progressive_quality.h"

// Quantized coefficients fit int16, unlike unquantized lifting intermediates.
// Pack 16 coefficients in order, retain them once, and truncate all 16 lanes.
// Entropy/LL differences stay int32 so subtraction never narrows prematurely.
ANYKVM_RFX_TARGET_AVX2 void bk_rfx_prepare_first_avx2(int32_t *coeffs, int16_t *cache,
                                                   unsigned quality, unsigned component) {
    unsigned start = 0;
    for (unsigned band = 0; band < 10; ++band) {
        unsigned end = bk_progressive_band_ends[band];
        unsigned n = bk_progressive_official(quality) ?
            bk_progressive_qbit(quality, component, bk_progressive_band_order[band]) : band == 9 ? 0 : quality;
        __m128i shift = _mm_cvtsi32_si128((int)n);
        unsigned i = start;
        for (; i + 16 <= end; i += 16) {
            __m256i a = _mm256_loadu_si256((const __m256i *)(coeffs + i));
            __m256i b = _mm256_loadu_si256((const __m256i *)(coeffs + i + 8));
            __m256i values = _mm256_permute4x64_epi64(_mm256_packs_epi32(a, b), 0xd8);
            _mm256_storeu_si256((__m256i *)(cache + i), values);
            if (n) {
                if (band == 9) values = _mm256_sra_epi16(values, shift);
                else values = _mm256_sign_epi16(_mm256_sra_epi16(_mm256_abs_epi16(values), shift), values);
                _mm256_storeu_si256((__m256i *)(coeffs + i),
                    _mm256_cvtepi16_epi32(_mm256_castsi256_si128(values)));
                _mm256_storeu_si256((__m256i *)(coeffs + i + 8),
                    _mm256_cvtepi16_epi32(_mm256_extracti128_si256(values, 1)));
            }
        }
        for (; i < end; ++i) {
            int32_t value = coeffs[i];
            cache[i] = (int16_t)value;
            coeffs[i] = band == 9 ? value >> n : value < 0 ? -((-value) >> n) : value >> n;
        }
        start = end;
    }
    // Descending writes preserve the original predecessor across vector edges.
    for (unsigned i = 4088;; i -= 8) {
        __m256i values = _mm256_loadu_si256((const __m256i *)(coeffs + i));
        __m256i previous = _mm256_loadu_si256((const __m256i *)(coeffs + i - 1));
        _mm256_storeu_si256((__m256i *)(coeffs + i), _mm256_sub_epi32(values, previous));
        if (i == 4016) break;
    }
    _mm256_zeroupper();
}

ANYKVM_RFX_TARGET_AVX2 size_t bk_rfx_zero_run_avx2(const int32_t *coeffs, size_t count) {
    size_t i = 0;
    for (; i + 8 <= count; i += 8) {
        __m256i values = _mm256_loadu_si256((const __m256i *)(coeffs + i));
        __m256i equal = _mm256_cmpeq_epi32(values, _mm256_setzero_si256());
        unsigned mask = (unsigned)_mm256_movemask_ps(_mm256_castsi256_ps(equal));
        if (mask != 255) return i + (unsigned)__builtin_ctz((~mask) & 255);
    }
    while (i < count && coeffs[i] == 0) i++;
    return i;
}
ANYKVM_RFX_TARGET_AVX2 size_t bk_rfx_zero_run16_avx2(const int16_t *coeffs, size_t count) {
    size_t i = 0;
    for (; i + 16 <= count; i += 16) {
        __m256i values = _mm256_loadu_si256((const __m256i *)(coeffs + i));
        __m256i equal = _mm256_cmpeq_epi16(values, _mm256_setzero_si256());
        unsigned mask = (unsigned)_mm256_movemask_epi8(equal);
        if (mask != UINT32_MAX) return i + (unsigned)__builtin_ctz(~mask)/2;
    }
    while (i < count && coeffs[i] == 0) i++;
    return i;
}

static inline ANYKVM_RFX_TARGET_AVX2 __m256i load8(const int32_t *p) {
    return _mm256_loadu_si256((const __m256i *)p);
}
static inline ANYKVM_RFX_TARGET_AVX2 void store8(int32_t *p, __m256i v) {
    _mm256_storeu_si256((__m256i *)p, v);
}
static inline ANYKVM_RFX_TARGET_AVX2 void even_odd8(const int32_t *p, __m256i *even, __m256i *odd) {
    __m256i a = load8(p), b = load8(p + 8);
    // Unpack is lane-local: reorder the four 64-bit groups to restore order.
    *even = _mm256_permute4x64_epi64(_mm256_unpacklo_epi64(
        _mm256_shuffle_epi32(a, 0x88), _mm256_shuffle_epi32(b, 0x88)), 0xd8);
    *odd = _mm256_permute4x64_epi64(_mm256_unpacklo_epi64(
        _mm256_shuffle_epi32(a, 0xdd), _mm256_shuffle_epi32(b, 0xdd)), 0xd8);
}
static inline ANYKVM_RFX_TARGET_AVX2 __m256i next8(__m256i v, int32_t next) {
    __m256i shifted = _mm256_permutevar8x32_epi32(v, _mm256_setr_epi32(1,2,3,4,5,6,7,7));
    return _mm256_blend_epi32(shifted, _mm256_set1_epi32(next), 0x80);
}
static inline ANYKVM_RFX_TARGET_AVX2 __m256i previous8(__m256i v, int32_t previous) {
    __m256i shifted = _mm256_permutevar8x32_epi32(v, _mm256_setr_epi32(0,0,1,2,3,4,5,6));
    return _mm256_blend_epi32(shifted, _mm256_set1_epi32(previous), 0x01);
}
static inline ANYKVM_RFX_TARGET_AVX2 void dwt_line8(const int32_t *input, int32_t *low, int32_t *high, unsigned size) {
    unsigned n = size / 2;
    for (unsigned i = 0; i < n; i += 8) {
        __m256i even, odd;
        even_odd8(input + 2 * i, &even, &odd);
        unsigned right = 2 * i + 16 < size ? 2 * i + 16 : size - 2;
        __m256i value = _mm256_sub_epi32(_mm256_sub_epi32(_mm256_add_epi32(odd, odd), even), next8(even, input[right]));
        __m256i current = _mm256_srai_epi32(_mm256_add_epi32(value, _mm256_set1_epi32(2)), 2);
        store8(high + i, current);
        __m256i sum = _mm256_add_epi32(previous8(current, high[i ? i - 1 : 0]), current);
        store8(low + i, _mm256_add_epi32(even, _mm256_srai_epi32(_mm256_add_epi32(sum, _mm256_set1_epi32(1)), 1)));
    }
}

static inline ANYKVM_RFX_TARGET_AVX2 void finish_coefficients(const int32_t *source, int32_t *output,
                                                              int16_t *cache, size_t count,
                                                              unsigned quantization, unsigned precision,
                                                              int ll, int simd) {
    unsigned bits = quantization - 1;
    int32_t round = (int32_t)(1u << (bits - 1));
    size_t i = 0;
    (void)simd;
    __m128i qshift = _mm_cvtsi32_si128(bits), pshift = _mm_cvtsi32_si128(precision);
    __m256i rounding = _mm256_set1_epi32(round);
    if (cache)
        for (; i + 16 <= count; i += 16) {
            __m256i a = _mm256_sra_epi32(
                _mm256_add_epi32(_mm256_loadu_si256((const __m256i *)(source + i)), rounding), qshift);
            __m256i b = _mm256_sra_epi32(
                _mm256_add_epi32(_mm256_loadu_si256((const __m256i *)(source + i + 8)), rounding), qshift);
            __m256i v = _mm256_permute4x64_epi64(_mm256_packs_epi32(a, b), 0xd8);
            _mm256_storeu_si256((__m256i *)(cache + i), v);
            if (precision) {
                v = ll ? _mm256_sra_epi16(v, pshift)
                       : _mm256_sign_epi16(_mm256_sra_epi16(_mm256_abs_epi16(v), pshift), v);
                a = _mm256_cvtepi16_epi32(_mm256_castsi256_si128(v));
                b = _mm256_cvtepi16_epi32(_mm256_extracti128_si256(v, 1));
            }
            _mm256_storeu_si256((__m256i *)(output + i), a);
            _mm256_storeu_si256((__m256i *)(output + i + 8), b);
        }
    if (!cache)
        for (; i + 8 <= count; i += 8)
            _mm256_storeu_si256(
                (__m256i *)(output + i),
                _mm256_sra_epi32(
                    _mm256_add_epi32(_mm256_loadu_si256((const __m256i *)(source + i)), rounding), qshift));
    for (; i < count; ++i) {
        int32_t v = (source[i] + round) >> bits;
        if (cache)
            cache[i] = (int16_t)v;
        output[i] = !cache ? v : ll ? v >> precision : v < 0 ? -((-v) >> precision) : v >> precision;
    }
}

#define ANYKVM_REDUCE_PREPARED bk_rfx_dwt_reduce_prepared_avx2
#define ANYKVM_REDUCE_PREPARED_STORAGE
#define ANYKVM_REDUCE_FINISH finish_coefficients
#define ANYKVM_REDUCE_TARGET ANYKVM_RFX_TARGET_AVX2
#define ANYKVM_REDUCE_LINE dwt_reduce_line8
#define ANYKVM_REDUCE_DWT bk_rfx_dwt_reduce_avx2
#define ANYKVM_REDUCE_LANES 8
#define ANYKVM_REDUCE_VEC __m256i
#define ANYKVM_REDUCE_LOAD load8
#define ANYKVM_REDUCE_STORE store8
#define ANYKVM_REDUCE_CONST _mm256_set1_epi32
#define ANYKVM_REDUCE_ADD _mm256_add_epi32
#define ANYKVM_REDUCE_SUB _mm256_sub_epi32
#define ANYKVM_REDUCE_SHIFT _mm256_srai_epi32
#define ANYKVM_REDUCE_QUANT_SHIFT(v,n) _mm256_sra_epi32(v,_mm_cvtsi32_si128((int)n))
#define ANYKVM_REDUCE_EVEN_ODD even_odd8
#define ANYKVM_REDUCE_NEXT next8
#define ANYKVM_REDUCE_PREVIOUS previous8
static inline ANYKVM_RFX_TARGET_AVX2 void even_odd16(const int16_t *p, __m256i *even, __m256i *odd) {
    __m256i packed = _mm256_loadu_si256((const __m256i *)p);
    *even = _mm256_srai_epi32(_mm256_slli_epi32(packed,16),16);
    *odd = _mm256_srai_epi32(packed,16);
}
#define ANYKVM_FIRST_VERTICAL first_vertical16
#define ANYKVM_FIRST_LINE first_line16
#define ANYKVM_FIRST_LANES 16
#define ANYKVM_FIRST_VEC __m256i
#define ANYKVM_FIRST_LOAD32(p) ANYKVM_FIRST_LOAD(p)
#define ANYKVM_FIRST_EVEN_ODD even_odd16
#define ANYKVM_FIRST_LOAD(p) _mm256_loadu_si256((const __m256i *)(p))
#define ANYKVM_FIRST_STORE(p,v) _mm256_storeu_si256((__m256i *)(p),(v))
#define ANYKVM_FIRST_CONST _mm256_set1_epi16
#define ANYKVM_FIRST_ADD _mm256_add_epi16
#define ANYKVM_FIRST_SUB _mm256_sub_epi16
#define ANYKVM_FIRST_SHIFT _mm256_srai_epi16
#define ANYKVM_FIRST_SIMD 1
#include "progressive_first.h"
#define ANYKVM_REDUCE_FIRST_VERTICAL first_vertical16
#define ANYKVM_REDUCE_FIRST_LINE first_line16
#define ANYKVM_REDUCE_SIMD 1
#include "progressive_reduce.h"

static inline __attribute__((always_inline)) ANYKVM_RFX_TARGET_AVX2 void bk_rfx_dwt_avx2_impl(const int16_t *first_input, bk_rfx_dwt_scratch *scratch, int32_t *bands, int32_t *coeffs, unsigned quantization, int prepared) {
    const int32_t *input = NULL;
    int32_t low[32], high[32];
    int32_t *vertical = scratch->wide;
    size_t offset = 0;
    for (unsigned size = 64; size >= 16; size /= 2) {
        unsigned n = size / 2;
        if (size == 64) { if (!prepared) first_vertical16(first_input, scratch->narrow, 0, 1); }
        else {
            for (unsigned y = 0; y < n; ++y) {
                unsigned right = 2 * y + 2 < size ? 2 * y + 2 : size - 2;
                for (unsigned x = 0; x < size; x += 8) {
                    __m256i even = load8(input + 2 * y * size + x);
                    __m256i odd = load8(input + (2 * y + 1) * size + x);
                    __m256i next = load8(input + right * size + x);
                    __m256i value = _mm256_sub_epi32(_mm256_sub_epi32(_mm256_add_epi32(odd, odd), even), next);
                    store8(vertical + (n + y) * size + x, _mm256_srai_epi32(_mm256_add_epi32(value, _mm256_set1_epi32(2)), 2));
                }
            }
            for (unsigned y = 0; y < n; ++y) {
                unsigned previous = y ? y - 1 : 0;
                for (unsigned x = 0; x < size; x += 8) {
                    __m256i a = load8(vertical + (n + previous) * size + x);
                    __m256i b = load8(vertical + (n + y) * size + x);
                    __m256i even = load8(input + 2 * y * size + x);
                    __m256i sum = _mm256_add_epi32(_mm256_add_epi32(a, b), _mm256_set1_epi32(1));
                    store8(vertical + y * size + x, _mm256_add_epi32(even, _mm256_srai_epi32(sum, 1)));
                }
            }
        }
        for (unsigned y = 0; y < size; ++y) {
            if (size == 64) first_line16(scratch->narrow+y*64, low, high, 0, 1);
            else dwt_line8(vertical + y * size, low, high, size);
            unsigned low_band = y < n ? 3 : 1, high_band = y < n ? 0 : 2;
            memcpy(bands + low_band * n * n + (y % n) * n, low, n * sizeof(int32_t));
            memcpy(bands + high_band * n * n + (y % n) * n, high, n * sizeof(int32_t));
        }
        size_t count = 3 * n * n;
        finish_coefficients(bands, coeffs + offset, NULL, count, quantization, 0, 0, 1);
        offset += count;
        input = bands + count;
    }
    finish_coefficients(input, coeffs + offset, NULL, 64, quantization, 0, 1, 1);
    for (size_t i = 4088; i >= 4040; i -= 8) {
        store8(coeffs + i, _mm256_sub_epi32(load8(coeffs + i), load8(coeffs + i - 1)));
    }
    for (size_t i = 4039; i > 4032; --i) coeffs[i] -= coeffs[i - 1];
    _mm256_zeroupper();
}
ANYKVM_RFX_TARGET_AVX2 void bk_rfx_dwt_avx2(const int16_t *first_input, bk_rfx_dwt_scratch *scratch, int32_t *bands, int32_t *coeffs, unsigned quantization) { bk_rfx_dwt_avx2_impl(first_input,scratch,bands,coeffs,quantization,0); }
ANYKVM_RFX_TARGET_AVX2 void bk_rfx_dwt_avx2_vertical(const int16_t *first_input, bk_rfx_dwt_scratch *scratch, int32_t *bands, int32_t *coeffs, unsigned quantization) { bk_rfx_dwt_avx2_impl(first_input,scratch,bands,coeffs,quantization,1); }

static inline ANYKVM_RFX_TARGET_AVX2 __m256i color8(__m256i a, __m256i b, int16_t wb, int16_t wg, int16_t wr) {
    __m128i four_weights = _mm_setr_epi16(wb, wg, wr, 0, wb, wg, wr, 0);
    __m256i weights = _mm256_broadcastsi128_si256(four_weights);
    a = _mm256_madd_epi16(a, weights); b = _mm256_madd_epi16(b, weights);
    a = _mm256_add_epi32(a, _mm256_shuffle_epi32(a, 0xb1));
    b = _mm256_add_epi32(b, _mm256_shuffle_epi32(b, 0xb1));
    return _mm256_unpacklo_epi64(_mm256_shuffle_epi32(a, 0x88), _mm256_shuffle_epi32(b, 0x88));
}

static inline ANYKVM_RFX_TARGET_AVX2 void ict_store8(int16_t *p, __m256i value) {
    _mm_storeu_si128((__m128i *)p,_mm_packs_epi32(_mm256_castsi256_si128(value),
        _mm256_extracti128_si256(value,1)));
}

static inline ANYKVM_RFX_TARGET_AVX2 __m256i split16(__m256i a, __m256i b, __m256i hiWeights,
                                                     __m256i loWeights) {
    __m256i hi = _mm256_hadd_epi16(_mm256_maddubs_epi16(a, hiWeights), _mm256_maddubs_epi16(b, hiWeights));
    __m256i lo = _mm256_hadd_epi16(_mm256_maddubs_epi16(a, loWeights), _mm256_maddubs_epi16(b, loWeights));
    __m256i residue = _mm256_add_epi16(lo, _mm256_slli_epi16(_mm256_and_si256(hi, _mm256_set1_epi16(3)), 8));
    return _mm256_permute4x64_epi64(
        _mm256_add_epi16(_mm256_srai_epi16(hi, 2), _mm256_srai_epi16(residue, 10)), 0xd8);
}
ANYKVM_RFX_TARGET_AVX2 void bk_rfx_ict_avx2(int16_t planes[3][4096], const uint8_t *p, unsigned w, unsigned h,
                                            unsigned x, unsigned y) {
    unsigned n = w - x < 64 ? w - x : 64;
    const __m256i yh = _mm256_broadcastsi128_si256(
                      _mm_setr_epi8(15, 75, 38, 0, 15, 75, 38, 0, 15, 75, 38, 0, 15, 75, 38, 0)),
                  yl = _mm256_broadcastsi128_si256(
                      _mm_setr_epi8(-105, 35, 70, 0, -105, 35, 70, 0, -105, 35, 70, 0, -105, 35, 70, 0));
    const __m256i uh = _mm256_broadcastsi128_si256(
                      _mm_setr_epi8(64, -42, -22, 0, 64, -42, -22, 0, 64, -42, -22, 0, 64, -42, -22, 0)),
                  ul = _mm256_broadcastsi128_si256(
                      _mm_setr_epi8(19, -116, 97, 0, 19, -116, 97, 0, 19, -116, 97, 0, 19, -116, 97, 0));
    const __m256i vh = _mm256_broadcastsi128_si256(
                      _mm_setr_epi8(-10, -54, 64, 0, -10, -54, 64, 0, -10, -54, 64, 0, -10, -54, 64, 0)),
                  vl = _mm256_broadcastsi128_si256(
                      _mm_setr_epi8(-103, 110, -7, 0, -103, 110, -7, 0, -103, 110, -7, 0, -103, 110, -7, 0));
    for (unsigned yy = 0; yy < 64; yy++) {
        const uint8_t *s = p + ((size_t)(y + yy < h ? y + yy : h - 1) * w + x) * 4;
        unsigned off = yy * 64, i = 0;
        for (; i + 16 <= n; i += 16) {
            __m256i a = _mm256_loadu_si256((const __m256i *)(s + i * 4)),
                    b = _mm256_loadu_si256((const __m256i *)(s + i * 4 + 32));
            _mm256_storeu_si256((__m256i *)(planes[0] + off + i),
                                _mm256_sub_epi16(split16(a, b, yh, yl), _mm256_set1_epi16(4096)));
            _mm256_storeu_si256((__m256i *)(planes[1] + off + i), split16(a, b, uh, ul));
            _mm256_storeu_si256((__m256i *)(planes[2] + off + i), split16(a, b, vh, vl));
        }
        if (i + 8 <= n) {
            __m256i v = _mm256_loadu_si256((const __m256i *)(s + i * 4));
            __m256i a = _mm256_unpacklo_epi8(v, _mm256_setzero_si256()),
                    b = _mm256_unpackhi_epi8(v, _mm256_setzero_si256());
            ict_store8(planes[0] + off + i,
                       _mm256_sub_epi32(_mm256_srai_epi32(color8(a, b, 3735, 19235, 9798), 10),
                                        _mm256_set1_epi32(4096)));
            ict_store8(planes[1] + off + i, _mm256_srai_epi32(color8(a, b, 16403, -10868, -5535), 10));
            ict_store8(planes[2] + off + i, _mm256_srai_epi32(color8(a, b, -2663, -13714, 16377), 10));
            i += 8;
        }
        for (; i < n; i++) {
            int b = s[i * 4], g = s[i * 4 + 1], r = s[i * 4 + 2];
            planes[0][off + i] = ((9798 * r + 19235 * g + 3735 * b) >> 10) - 4096;
            planes[1][off + i] = (-5535 * r - 10868 * g + 16403 * b) >> 10;
            planes[2][off + i] = (16377 * r - 13714 * g - 2663 * b) >> 10;
        }
        for (; i < 64; i++)
            for (int c = 0; c < 3; c++)
                planes[c][off + i] = planes[c][off + n - 1];
    }
    _mm256_zeroupper();
}
static inline ANYKVM_RFX_TARGET_AVX2 __m256i nv12_rgb8(__m256i value) {
    value = _mm256_srai_epi32(_mm256_add_epi32(value, _mm256_set1_epi32(128)), 8);
    return _mm256_min_epi32(_mm256_max_epi32(value, _mm256_setzero_si256()), _mm256_set1_epi32(255));
}

ANYKVM_RFX_TARGET_AVX2 void bk_rfx_ict_nv12_avx2(int16_t planes[3][4096], const uint8_t *pixels,
                                         unsigned width, unsigned height, unsigned x, unsigned y) {
    unsigned columns = width - x < 64 ? width - x : 64;
    size_t uv_stride = 2 * ((width + 1) / 2);
    for (unsigned yy = 0; yy < 64; ++yy) {
        unsigned row = y + yy < height ? y + yy : height - 1;
        const uint8_t *luma = pixels + (size_t)row * width + x;
        const uint8_t *chroma = pixels + (size_t)width * height + (row / 2) * uv_stride + x;
        unsigned offset = yy * 64, xx = 0;
        for (; xx + 8 <= columns; xx += 8) {
            __m128i uv = _mm_loadl_epi64((const __m128i *)(chroma + xx));
            __m256i yv = _mm256_sub_epi32(_mm256_cvtepu8_epi32(_mm_loadl_epi64((const __m128i *)(luma + xx))), _mm256_set1_epi32(16));
            yv = _mm256_mullo_epi32(yv, _mm256_set1_epi32(298));
            __m256i u = _mm256_sub_epi32(_mm256_cvtepu8_epi32(_mm_shuffle_epi8(uv,
                _mm_setr_epi8(0,0,2,2,4,4,6,6,-128,-128,-128,-128,-128,-128,-128,-128))), _mm256_set1_epi32(128));
            __m256i v = _mm256_sub_epi32(_mm256_cvtepu8_epi32(_mm_shuffle_epi8(uv,
                _mm_setr_epi8(1,1,3,3,5,5,7,7,-128,-128,-128,-128,-128,-128,-128,-128))), _mm256_set1_epi32(128));
            __m256i b = nv12_rgb8(_mm256_add_epi32(yv, _mm256_mullo_epi32(u, _mm256_set1_epi32(541))));
            __m256i g = nv12_rgb8(_mm256_sub_epi32(_mm256_sub_epi32(yv,
                _mm256_mullo_epi32(u, _mm256_set1_epi32(55))), _mm256_mullo_epi32(v, _mm256_set1_epi32(136))));
            __m256i r = nv12_rgb8(_mm256_add_epi32(yv, _mm256_mullo_epi32(v, _mm256_set1_epi32(459))));
            __m256i yp = _mm256_add_epi32(_mm256_add_epi32(_mm256_mullo_epi32(r, _mm256_set1_epi32(9798)),
                _mm256_mullo_epi32(g, _mm256_set1_epi32(19235))), _mm256_mullo_epi32(b, _mm256_set1_epi32(3735)));
            __m256i up = _mm256_add_epi32(_mm256_add_epi32(_mm256_mullo_epi32(r, _mm256_set1_epi32(-5535)),
                _mm256_mullo_epi32(g, _mm256_set1_epi32(-10868))), _mm256_mullo_epi32(b, _mm256_set1_epi32(16403)));
            __m256i vp = _mm256_add_epi32(_mm256_add_epi32(_mm256_mullo_epi32(r, _mm256_set1_epi32(16377)),
                _mm256_mullo_epi32(g, _mm256_set1_epi32(-13714))), _mm256_mullo_epi32(b, _mm256_set1_epi32(-2663)));
            ict_store8(planes[0] + offset + xx, _mm256_sub_epi32(_mm256_srai_epi32(yp, 10), _mm256_set1_epi32(4096)));
            ict_store8(planes[1] + offset + xx, _mm256_srai_epi32(up, 10));
            ict_store8(planes[2] + offset + xx, _mm256_srai_epi32(vp, 10));
        }
        for (; xx < columns; ++xx) {
            int32_t yv = 298 * ((int32_t)luma[xx] - 16);
            int32_t u = (int32_t)chroma[xx / 2 * 2] - 128, v = (int32_t)chroma[xx / 2 * 2 + 1] - 128;
            int32_t b = (yv + 541*u + 128) >> 8, g = (yv - 55*u - 136*v + 128) >> 8, r = (yv + 459*v + 128) >> 8;
            b = b < 0 ? 0 : b > 255 ? 255 : b;
            g = g < 0 ? 0 : g > 255 ? 255 : g;
            r = r < 0 ? 0 : r > 255 ? 255 : r;
            planes[0][offset + xx] = ((9798*r + 19235*g + 3735*b) >> 10) - 4096;
            planes[1][offset + xx] = (-5535*r - 10868*g + 16403*b) >> 10;
            planes[2][offset + xx] = (16377*r - 13714*g - 2663*b) >> 10;
        }
        for (; xx < 64; ++xx) {
            for (unsigned c = 0; c < 3; ++c) planes[c][offset + xx] = planes[c][offset + columns - 1];
        }
    }
    _mm256_zeroupper();
}
static inline ANYKVM_RFX_TARGET_AVX2 uint32_t upgrade_pack16(const int16_t *p,unsigned n) {
    __m128i weights = n == 1 ? _mm_setr_epi16(128,64,32,16,8,4,2,1) :
        _mm_setr_epi16(16384,4096,1024,256,64,16,4,1);
    __m256i sum = _mm256_madd_epi16(_mm256_loadu_si256((const __m256i *)p),_mm256_broadcastsi128_si256(weights));
    sum = _mm256_hadd_epi32(sum,sum); sum = _mm256_hadd_epi32(sum,sum);
    uint32_t lo = (uint32_t)_mm_cvtsi128_si32(_mm256_castsi256_si128(sum));
    uint32_t hi = (uint32_t)_mm_cvtsi128_si32(_mm256_extracti128_si256(sum,1));
    return (lo<<(8*n))|hi;
}
ANYKVM_RFX_TARGET_AVX2 static inline __m256i upgrade_symbols16(__m256i values, unsigned n) {
    __m256i index = _mm256_add_epi16(values,_mm256_set1_epi16(-32765));
    __m256i table = _mm256_broadcastsi128_si256(_mm_loadu_si128((const __m128i *)bk_progressive_srl_symbols[n-1]));
    return _mm256_shuffle_epi8(table,index);
}
#define ANYKVM_UPGRADE_TARGET ANYKVM_RFX_TARGET_AVX2
#define ANYKVM_UPGRADE_PREPARE bk_rfx_prepare_upgrade_avx2
#define ANYKVM_UPGRADE_PREPARE_DIRECT bk_rfx_prepare_upgrade_direct_avx2
#define ANYKVM_UPGRADE_SIMD 1
#define ANYKVM_UPGRADE_LANES 16
#define ANYKVM_UPGRADE_VEC __m256i
#define ANYKVM_UPGRADE_LOAD(p) _mm256_loadu_si256((const __m256i *)(p))
#define ANYKVM_UPGRADE_STORE(p,v) _mm256_storeu_si256((__m256i *)(p),(v))
#define ANYKVM_UPGRADE_AND _mm256_and_si256
#define ANYKVM_UPGRADE_SHIFT(v,n) _mm256_sra_epi16(v,_mm_cvtsi32_si128((int)n))
#define ANYKVM_UPGRADE_CONST _mm256_set1_epi16
#define ANYKVM_UPGRADE_ABS _mm256_abs_epi16
#define ANYKVM_UPGRADE_GREATER _mm256_cmpgt_epi16
#define ANYKVM_UPGRADE_MASK(v) ((unsigned)_mm256_movemask_epi8(v)&0x55555555u)
#define ANYKVM_UPGRADE_ALL 0x55555555u
#define ANYKVM_UPGRADE_SYMBOLS upgrade_symbols16
#define ANYKVM_UPGRADE_SIGN _mm256_sign_epi16
#define ANYKVM_UPGRADE_PACK upgrade_pack16
#include "progressive_upgrade.h"

#endif
