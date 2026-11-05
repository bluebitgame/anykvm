#ifndef ANYKVM_RFX_SSE41_IMPL_H
#define ANYKVM_RFX_SSE41_IMPL_H
#include "progressive_simd.h"
#if defined(ANYKVM_RFX_SSSE3)
#include "progressive_quality.h"
#include <immintrin.h>

// Split each exact ICT coefficient into signed bytes: 256*high+low.
// PMADDUBSW pair sums and PHADDW channel sums stay within int16. For Y,
// high is 0..32640 and low is +/-26775; Cb/Cr stay within +/-29580.
// Decompose high into quotient/remainder before adding low, preserving the
// original arithmetic >>10 without narrowing a 32-bit product or rounding.
static inline ANYKVM_RFX_TARGET_SSSE3 __m128i split8(__m128i a, __m128i b, __m128i hiWeights,
                                                     __m128i loWeights) {
    __m128i hi = _mm_hadd_epi16(_mm_maddubs_epi16(a, hiWeights), _mm_maddubs_epi16(b, hiWeights));
    __m128i lo = _mm_hadd_epi16(_mm_maddubs_epi16(a, loWeights), _mm_maddubs_epi16(b, loWeights));
    __m128i residue = _mm_add_epi16(lo, _mm_slli_epi16(_mm_and_si128(hi, _mm_set1_epi16(3)), 8));
    return _mm_add_epi16(_mm_srai_epi16(hi, 2), _mm_srai_epi16(residue, 10));
}
ANYKVM_RFX_TARGET_SSSE3 void bk_rfx_ict_ssse3(int16_t planes[3][4096], const uint8_t *p, unsigned w,
                                              unsigned h, unsigned x, unsigned y) {
    unsigned n = w - x < 64 ? w - x : 64;
    const __m128i yh = _mm_setr_epi8(15, 75, 38, 0, 15, 75, 38, 0, 15, 75, 38, 0, 15, 75, 38, 0),
                  yl = _mm_setr_epi8(-105, 35, 70, 0, -105, 35, 70, 0, -105, 35, 70, 0, -105, 35, 70, 0);
    const __m128i uh = _mm_setr_epi8(64, -42, -22, 0, 64, -42, -22, 0, 64, -42, -22, 0, 64, -42, -22, 0),
                  ul = _mm_setr_epi8(19, -116, 97, 0, 19, -116, 97, 0, 19, -116, 97, 0, 19, -116, 97, 0);
    const __m128i vh = _mm_setr_epi8(-10, -54, 64, 0, -10, -54, 64, 0, -10, -54, 64, 0, -10, -54, 64, 0),
                  vl = _mm_setr_epi8(-103, 110, -7, 0, -103, 110, -7, 0, -103, 110, -7, 0, -103, 110, -7, 0);
    for (unsigned yy = 0; yy < 64; yy++) {
        const uint8_t *s = p + ((size_t)(y + yy < h ? y + yy : h - 1) * w + x) * 4;
        unsigned off = yy * 64, i = 0;
        for (; i + 8 <= n; i += 8) {
            __m128i a = _mm_loadu_si128((const __m128i *)(s + i * 4)),
                    b = _mm_loadu_si128((const __m128i *)(s + i * 4 + 16));
            _mm_storeu_si128((__m128i *)(planes[0] + off + i),
                             _mm_sub_epi16(split8(a, b, yh, yl), _mm_set1_epi16(4096)));
            _mm_storeu_si128((__m128i *)(planes[1] + off + i), split8(a, b, uh, ul));
            _mm_storeu_si128((__m128i *)(planes[2] + off + i), split8(a, b, vh, vl));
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
}

#if !defined(ANYKVM_RFX_CORE_VARIANT) || ANYKVM_RFX_CORE_SIMD == 7
ANYKVM_RFX_TARGET_SSE41 void bk_rfx_prepare_first_sse41(int32_t *coeffs, int16_t *cache, unsigned quality,
                                                        unsigned component) {
    unsigned start = 0;
    for (unsigned band = 0; band < 10; band++) {
        unsigned end = bk_progressive_band_ends[band],
                 n = bk_progressive_official(quality)
                         ? bk_progressive_qbit(quality, component, bk_progressive_band_order[band])
                     : band == 9 ? 0
                                 : quality;
        __m128i shift = _mm_cvtsi32_si128(n);
        unsigned i = start;
        for (; i + 8 <= end; i += 8) {
            __m128i values = _mm_packs_epi32(_mm_loadu_si128((const __m128i *)(coeffs + i)),
                                             _mm_loadu_si128((const __m128i *)(coeffs + i + 4)));
            _mm_storeu_si128((__m128i *)(cache + i), values);
            if (n) {
                values = band == 9 ? _mm_sra_epi16(values, shift)
                                   : _mm_sign_epi16(_mm_sra_epi16(_mm_abs_epi16(values), shift), values);
                _mm_storeu_si128((__m128i *)(coeffs + i), _mm_cvtepi16_epi32(values));
                _mm_storeu_si128((__m128i *)(coeffs + i + 4), _mm_cvtepi16_epi32(_mm_srli_si128(values, 8)));
            }
        }
        for (; i < end; i++) {
            int32_t v = coeffs[i];
            cache[i] = v;
            coeffs[i] = band == 9 ? v >> n : v < 0 ? -((-v) >> n) : v >> n;
        }
        start = end;
    }
    for (unsigned i = 4092;; i -= 4) {
        __m128i a = _mm_loadu_si128((const __m128i *)(coeffs + i)),
                b = _mm_loadu_si128((const __m128i *)(coeffs + i - 1));
        _mm_storeu_si128((__m128i *)(coeffs + i), _mm_sub_epi32(a, b));
        if (i == 4016)
            break;
    }
}

#endif // reference FIRST preparation

#endif

#endif
