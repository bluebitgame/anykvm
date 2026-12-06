//go:build cgo

// SIMPLE and layered Progressive encoder. The algorithm follows
// MS-RDPEGFX 2.2.4.2 / 3.2.8.1 and MS-RDPRFX 3.1.8.1, matching progressive.go.
#include "progressive_native.h"
#include "progressive_simd.h"
#include "progressive_quality.h"
#include "progressive_sse41.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

// A feature-specific core has one known SIMD algorithm. Constant selection
// removes repeated runtime dispatch and lets its helpers specialize together.
#if defined(ANYKVM_RFX_CORE_VARIANT)
#define RFX_SIMD(e) ANYKVM_RFX_CORE_SIMD
#define RFX_VECTOR_ENABLED(simd) (ANYKVM_RFX_CORE_SIMD != 0)
#else
#define RFX_SIMD(e) ((e)->simd)
#define RFX_VECTOR_ENABLED(simd) (simd)
#endif

#if defined(__SSE2__) && (defined(__x86_64__) || defined(_M_X64))
#include <emmintrin.h>
#define RFX_SSE2 1
#elif defined(__aarch64__) || defined(_M_ARM64)
#include <arm_neon.h>
#define RFX_NEON 1
#endif

#if defined(ANYKVM_RFX_AVX2)
#include "progressive_cpu_detect.h"

#endif

// Four signed fixed-point values. Both architectures provide arithmetic shifts
// with the same negative-value rounding as the scalar lifting equations.
#if defined(RFX_SSE2)
typedef __m128i rfx_vec;
static inline rfx_vec vload(const int32_t *p) { return _mm_loadu_si128((const __m128i *)p); }
static inline void vstore(int32_t *p, rfx_vec v) { _mm_storeu_si128((__m128i *)p, v); }
static inline rfx_vec vconstant(int32_t v) { return _mm_set1_epi32(v); }
static inline rfx_vec vadd(rfx_vec a, rfx_vec b) { return _mm_add_epi32(a, b); }
static inline rfx_vec vsub(rfx_vec a, rfx_vec b) { return _mm_sub_epi32(a, b); }
#define vshift(v, n) _mm_srai_epi32((v), (n))
static inline rfx_vec vquant_shift(rfx_vec v, unsigned bits) { return _mm_sra_epi32(v, _mm_cvtsi32_si128((int)bits)); }
static inline void veven_odd(const int32_t *p, rfx_vec *even, rfx_vec *odd) {
    rfx_vec a = vload(p), b = vload(p + 4);
    *even = _mm_unpacklo_epi64(_mm_shuffle_epi32(a, 0x88), _mm_shuffle_epi32(b, 0x88));
    *odd = _mm_unpacklo_epi64(_mm_shuffle_epi32(a, 0xdd), _mm_shuffle_epi32(b, 0xdd));
}
static inline rfx_vec vnext(rfx_vec v, int32_t next) {
    return _mm_or_si128(_mm_srli_si128(v, 4), _mm_slli_si128(_mm_cvtsi32_si128(next), 12));
}
static inline rfx_vec vprevious(rfx_vec v, int32_t previous) {
    return _mm_or_si128(_mm_slli_si128(v, 4), _mm_cvtsi32_si128(previous));
}
typedef __m128i rfx_short;
static inline rfx_short vpack16(rfx_vec a, rfx_vec b) { return _mm_packs_epi32(a, b); }
static inline void vstore16(int16_t *p, rfx_short v) { _mm_storeu_si128((__m128i *)p, v); }
static inline rfx_short vshift16(rfx_short v, unsigned bits) { return _mm_sra_epi16(v, _mm_cvtsi32_si128((int)bits)); }
static inline rfx_short vtruncate16(rfx_short v, unsigned bits) {
#if defined(ANYKVM_RFX_CORE_VARIANT)
    return _mm_sign_epi16(vshift16(_mm_abs_epi16(v), bits), v);
#else
    // Retain SSE2 arithmetic for the standalone scalar/reference translation unit.
    rfx_short sign = _mm_srai_epi16(v, 15);
    rfx_short magnitude = _mm_sub_epi16(_mm_xor_si128(v, sign), sign);
    rfx_short coarse = vshift16(magnitude, bits);
    return _mm_sub_epi16(_mm_xor_si128(coarse, sign), sign);
#endif
}
static inline rfx_vec vwide_low(rfx_short v) { return _mm_unpacklo_epi16(v, _mm_srai_epi16(v, 15)); }
static inline rfx_vec vwide_high(rfx_short v) { return _mm_unpackhi_epi16(v, _mm_srai_epi16(v, 15)); }
static inline void veven_odd16(const int16_t *p, rfx_vec *even, rfx_vec *odd) {
    rfx_short packed = _mm_loadu_si128((const __m128i *)p);
    *even = _mm_srai_epi32(_mm_slli_epi32(packed,16),16);
    *odd = _mm_srai_epi32(packed,16);
}
#elif defined(RFX_NEON)
typedef int32x4_t rfx_vec;
static inline rfx_vec vload(const int32_t *p) { return vld1q_s32(p); }
static inline void vstore(int32_t *p, rfx_vec v) { vst1q_s32(p, v); }
static inline rfx_vec vconstant(int32_t v) { return vdupq_n_s32(v); }
static inline rfx_vec vadd(rfx_vec a, rfx_vec b) { return vaddq_s32(a, b); }
static inline rfx_vec vsub(rfx_vec a, rfx_vec b) { return vsubq_s32(a, b); }
#define vshift(v, n) vshrq_n_s32((v), (n))
static inline rfx_vec vquant_shift(rfx_vec v, unsigned bits) { return vshlq_s32(v, vdupq_n_s32(-(int)bits)); }
static inline void veven_odd(const int32_t *p, rfx_vec *even, rfx_vec *odd) {
    int32x4x2_t values = vld2q_s32(p);
    *even = values.val[0]; *odd = values.val[1];
}
static inline rfx_vec vnext(rfx_vec v, int32_t next) { return vextq_s32(v, vdupq_n_s32(next), 1); }
static inline rfx_vec vprevious(rfx_vec v, int32_t previous) { return vextq_s32(vdupq_n_s32(previous), v, 3); }
typedef int16x8_t rfx_short;
static inline rfx_short vpack16(rfx_vec a, rfx_vec b) { return vcombine_s16(vmovn_s32(a), vmovn_s32(b)); }
static inline void vstore16(int16_t *p, rfx_short v) { vst1q_s16(p, v); }
static inline rfx_short vshift16(rfx_short v, unsigned bits) { return vshlq_s16(v, vdupq_n_s16(-(int16_t)bits)); }
static inline rfx_short vtruncate16(rfx_short v, unsigned bits) {
    rfx_short coarse = vshift16(vabsq_s16(v), bits);
    return vbslq_s16(vcltq_s16(v, vdupq_n_s16(0)), vnegq_s16(coarse), coarse);
}
static inline rfx_vec vwide_low(rfx_short v) { return vmovl_s16(vget_low_s16(v)); }
static inline rfx_vec vwide_high(rfx_short v) { return vmovl_s16(vget_high_s16(v)); }
static inline void veven_odd16(const int16_t *p, rfx_vec *even, rfx_vec *odd) {
    int16x4x2_t values = vld2_s16(p);
    *even = vmovl_s16(values.val[0]); *odd = vmovl_s16(values.val[1]);
}
#endif

#define MAX_OUTPUT (256u * 1024u)
typedef struct {
    int16_t planes[3][4096];
    bk_rfx_dwt_scratch vertical;
    int32_t bands[4096], coeffs[4096];
    uint8_t *output;
    size_t length, capacity, output_limit;
    uint64_t pending;
    unsigned used, quantization;
    int failed, simd;
} rfx_encoder;

// Explicit floor division makes the fixed-point math portable for negatives.
static inline int32_t shift(int32_t value, unsigned bits) {
#if ((-1 >> 1) == -1)
    return value >> bits;
#else
    if (value >= 0) return (int32_t)((uint32_t)value >> bits);
    return -1 - (int32_t)((uint32_t)(-1 - value) >> bits);
#endif
}

static int reserve_output(rfx_encoder *e, size_t bytes) {
    size_t limit = e->output_limit ? e->output_limit : MAX_OUTPUT;
    if (e->length > limit || bytes > limit - e->length) { e->failed = 1; return 0; }
    if (bytes > e->capacity - e->length) {
        size_t capacity = e->capacity * 2;
        if (capacity < e->length + bytes) capacity = e->length + bytes;
        if (capacity > limit) capacity = limit;
        uint8_t *output = realloc(e->output, capacity);
        if (!output) { e->failed = 1; return 0; }
        e->output = output;
        e->capacity = capacity;
    }
    return 1;
}
static inline void byte(rfx_encoder *e, uint8_t value) {
    if (!reserve_output(e, 1)) return;
    e->output[e->length++] = value;
}
static inline void word(rfx_encoder *e, uint16_t value) {
    byte(e, (uint8_t)value); byte(e, (uint8_t)(value >> 8));
}
static inline void dword(rfx_encoder *e, uint32_t value) {
    word(e, (uint16_t)value); word(e, (uint16_t)(value >> 16));
}
static void patch_word(rfx_encoder *e, size_t offset, uint16_t value) {
    e->output[offset] = (uint8_t)value;
    e->output[offset + 1] = (uint8_t)(value >> 8);
}
static void patch_dword(rfx_encoder *e, size_t offset, uint32_t value) {
    patch_word(e, offset, (uint16_t)value);
    patch_word(e, offset + 2, (uint16_t)(value >> 16));
}
static inline void block(rfx_encoder *e, uint16_t kind, uint32_t length) {
    word(e, kind); dword(e, length);
}

// Keep bits right-aligned until a complete MSB-first word is ready.
// Callers append at most 32 bits; each append can flush at most one word.
static inline void bits(rfx_encoder *e, uint32_t value, unsigned count) {
    if (!count) return;
    uint64_t incoming = value & ((UINT64_C(1) << count) - 1);
    unsigned total = e->used + count;
    if (total < 64) {
        e->pending = (e->pending << count) | incoming;
        e->used = total;
        return;
    }
    unsigned remaining = total - 64;
    uint64_t word = (e->pending << (64 - e->used)) | (incoming >> remaining);
    e->pending = incoming;
    e->used = remaining;
    if (!reserve_output(e, 8)) return;
#if defined(__BYTE_ORDER__) && __BYTE_ORDER__ == __ORDER_BIG_ENDIAN__
    memcpy(e->output + e->length, &word, sizeof(word));
#else
    uint64_t ordered = __builtin_bswap64(word);
    memcpy(e->output + e->length, &ordered, sizeof(ordered));
#endif
    e->length += 8;
}
static void finish_bits(rfx_encoder *e) {
    unsigned padding = (8 - (e->used & 7)) & 7;
    e->pending <<= padding;
    e->used += padding;
    while (e->used) {
        e->used -= 8;
        byte(e, (uint8_t)(e->pending >> e->used));
    }
    e->pending = 0;
}
static inline void ones(rfx_encoder *e, unsigned count) {
    while (count >= 32) { bits(e, UINT32_MAX, 32); count -= 32; }
    if (count) bits(e, UINT32_MAX, count);
}
static inline unsigned clamp80(unsigned value) { return value < 80 ? value : 80; }

// Scan coefficients without changing the adaptive entropy state. The first
// scalar probe avoids entering a SIMD kernel for a run of length zero.
static size_t zero_run(rfx_encoder *e, size_t start, size_t end) {
    size_t i = start;
    if (i == end || e->coeffs[i] != 0) return 0;
#if defined(ANYKVM_RFX_AVX2)
    if (RFX_SIMD(e) == ANYKVM_RFX_SIMD_AVX512)
        return bk_rfx_zero_run_avx512(e->coeffs + i, end - i);
    if (RFX_SIMD(e) == ANYKVM_RFX_SIMD_AVX2)
        return bk_rfx_zero_run_avx2(e->coeffs + i, end - i);
#endif
#if defined(RFX_SSE2) || defined(RFX_NEON)
    if (RFX_SIMD(e)) for (; i + 4 <= end; i += 4) {
#if defined(RFX_SSE2)
        __m128i equal = _mm_cmpeq_epi32(vload(e->coeffs + i), _mm_setzero_si128());
        unsigned mask = (unsigned)_mm_movemask_ps(_mm_castsi128_ps(equal));
        if (mask != 15) return i - start + (unsigned)__builtin_ctz((~mask) & 15);
#else
        uint32x4_t equal = vceqq_s32(vload(e->coeffs + i), vdupq_n_s32(0));
        uint32x4_t positions = {0, 1, 2, 3};
        unsigned first = vminvq_u32(vbslq_u32(equal, vdupq_n_u32(4), positions));
        if (first != 4) return i - start + first;
#endif
    }
#endif
    while (i < end && e->coeffs[i] == 0) i++;
    return i - start;
}
static inline void rice(rfx_encoder *e, uint32_t value, unsigned *krp) {
    unsigned kr = *krp >> 3;
    unsigned quotient = value >> kr;
    unsigned count = quotient + 1 + kr;
    if (count <= 32) {
        // Pack the unary prefix, zero delimiter and Rice remainder into one
        // MSB-first write. Most coefficients take this path; adaptation and
        // wire bytes are identical to the separate writes below.
        uint32_t code = (UINT32_MAX << (kr + 1)) | (value & ((1u << kr) - 1));
        bits(e, code, count);
    } else {
        ones(e, quotient);
        bits(e, 0, 1);
        bits(e, value, kr);
    }
    if (quotient == 0) *krp = *krp > 2 ? *krp - 2 : 0;
    else if (quotient > 1) *krp = clamp80(*krp + quotient);
}
// RLGR-only writer. Keep common state local; synchronize the encoder on growth.
typedef struct {
    rfx_encoder *encoder;
    uint8_t *cursor, *end;
    uint64_t pending;
    unsigned used;
    int failed;
} rfx_writer;
static inline int writer_room(rfx_writer *w, size_t bytes) {
    if ((size_t)(w->end - w->cursor) >= bytes)
        return 1;
    rfx_encoder *e = w->encoder;
    e->length = (size_t)(w->cursor - e->output);
    if (!reserve_output(e, bytes)) {
        w->failed = 1;
        return 0;
    }
    w->cursor = e->output + e->length;
    size_t limit = e->output_limit ? e->output_limit : MAX_OUTPUT;
    w->end = e->output + (e->capacity < limit ? e->capacity : limit);
    return 1;
}
static inline void writer_word(rfx_writer *w, uint64_t value) {
    if (!writer_room(w, 8))
        return;
#if !defined(__BYTE_ORDER__) || __BYTE_ORDER__ != __ORDER_BIG_ENDIAN__
    value = __builtin_bswap64(value);
#endif
    memcpy(w->cursor, &value, 8);
    w->cursor += 8;
}
static inline void writer_bits(rfx_writer *w, uint64_t value, unsigned count) {
    if (!count || w->failed)
        return;
    if (count < 64)
        value &= (UINT64_C(1) << count) - 1;
    unsigned total = w->used + count;
    if (total < 64) {
        w->pending = (w->pending << count) | value;
        w->used = total;
        return;
    }
    unsigned remaining = total - 64;
    uint64_t word = w->used ? ((w->pending << (64 - w->used)) | (value >> remaining)) : value;
    writer_word(w, word);
    w->pending = value;
    w->used = remaining;
}
static inline void writer_ones(rfx_writer *w, unsigned n) {
    while (n >= 64 && !w->failed) {
        writer_bits(w, UINT64_MAX, 64);
        n -= 64;
    }
    if (n)
        writer_bits(w, UINT64_MAX, n);
}
static inline void writer_rice(rfx_writer *w, uint32_t value, unsigned *krp, uint64_t prefix,
                               unsigned prefix_bits) {
    unsigned kr = *krp >> 3, quotient = value >> kr, count = quotient + 1 + kr;
    if (count + prefix_bits <= 64) {
        uint64_t code = (UINT64_MAX << (kr + 1)) | (value & ((1u << kr) - 1));
        if (count < 64)
            code &= (UINT64_C(1) << count) - 1;
        writer_bits(w, prefix_bits ? (prefix << count) | code : code, count + prefix_bits);
    } else {
        writer_bits(w, prefix, prefix_bits);
        writer_ones(w, quotient);
        writer_bits(w, 0, 1);
        writer_bits(w, value, kr);
    }
    if (!quotient)
        *krp = *krp > 2 ? *krp - 2 : 0;
    else if (quotient > 1)
        *krp = clamp80(*krp + quotient);
}
// Constant-specialized entry points keep the known-zero case from reading or
// initializing coefficient scratch, without a branch per coefficient.
static inline __attribute__((always_inline)) void rlgr_impl(rfx_encoder *e,int all_zero) {
    size_t limit = e->output_limit ? e->output_limit : MAX_OUTPUT;
    rfx_writer w = {
        e, e->output + e->length, e->output + (e->capacity < limit ? e->capacity : limit), 0, 0, e->failed};
    unsigned kp = 8, krp = 8;
    for (size_t i = 0; i < 4096 && !w.failed; i++) {
        unsigned k = kp >> 3;
        if (k) {
            unsigned run = all_zero ? (unsigned)(4096-i) : (unsigned)zero_run(e, i, 4096), zeros = 0;
            i += run;
            while (run >= (1u << k)) {
                run -= 1u << k;
                kp = clamp80(kp + 4);
                k = kp >> 3;
                zeros++;
            }
            uint64_t prefix = (UINT64_C(1) << k) | run;
            if (i == 4096) {
                writer_bits(&w, prefix, zeros + 1 + k);
                break;
            }
            int32_t value = e->coeffs[i];
            prefix = (prefix << 1) | (value < 0);
            uint32_t magnitude = value < 0 ? -value : value;
            writer_rice(&w, magnitude - 1, &krp, prefix, zeros + k + 2);
            kp = kp > 6 ? kp - 6 : 0;
        } else {
            int32_t value = e->coeffs[i];
            uint32_t code = value < 0 ? -2 * value - 1 : 2 * value;
            writer_rice(&w, code, &krp, 0, 0);
            kp = code ? kp > 3 ? kp - 3 : 0 : clamp80(kp + 3);
        }
    }
    if (!w.failed && w.used) {
        unsigned bytes = (w.used + 7) / 8;
        uint64_t value = w.pending << (64 - w.used);
#if !defined(__BYTE_ORDER__) || __BYTE_ORDER__ != __ORDER_BIG_ENDIAN__
        value = __builtin_bswap64(value);
#endif
        if (writer_room(&w, bytes)) {
            memcpy(w.cursor, &value, bytes);
            w.cursor += bytes;
        }
    }
    e->length = (size_t)(w.cursor - e->output);
    e->pending = 0;
    e->used = 0;
}
static void rlgr(rfx_encoder *e) { rlgr_impl(e,0); }
static void rlgr_zero(rfx_encoder *e) { rlgr_impl(e,1); }


static void dwt_line(const int32_t *restrict input, int32_t *restrict low, int32_t *restrict high, unsigned size, int simd) {
    unsigned n = size / 2;
#if defined(RFX_SSE2) || defined(RFX_NEON)
    if (RFX_VECTOR_ENABLED(simd)) {
        for (unsigned i = 0; i < n; i += 4) {
            rfx_vec even, odd;
            veven_odd(input + 2 * i, &even, &odd);
            unsigned right = 2 * i + 8 < size ? 2 * i + 8 : size - 2;
            rfx_vec value = vsub(vsub(vadd(odd, odd), even), vnext(even, input[right]));
            rfx_vec current = vshift(vadd(value, vconstant(2)), 2);
            vstore(high + i, current);
            rfx_vec sum = vadd(vprevious(current, high[i ? i - 1 : 0]), current);
            vstore(low + i, vadd(even, vshift(vadd(sum, vconstant(1)), 1)));
        }
        return;
    }
#else
    (void)simd;
#endif
    for (unsigned i = 0; i < n; ++i) {
        unsigned right = 2 * i + 2;
        if (right >= size) right = size - 2;
        high[i] = shift(2 * input[2 * i + 1] - input[2 * i] - input[right] + 2, 2);
        low[i] = input[2 * i] + shift(high[i ? i - 1 : 0] + high[i] + 1, 1);
    }
}
#define ANYKVM_REDUCE_TARGET
#define ANYKVM_REDUCE_LINE dwt_reduce_line
#define ANYKVM_REDUCE_DWT dwt_reduce
#if defined(RFX_SSE2) || defined(RFX_NEON)
#define ANYKVM_REDUCE_LANES 4
#define ANYKVM_REDUCE_VEC rfx_vec
#define ANYKVM_REDUCE_LOAD vload
#define ANYKVM_REDUCE_STORE vstore
#define ANYKVM_REDUCE_CONST vconstant
#define ANYKVM_REDUCE_ADD vadd
#define ANYKVM_REDUCE_SUB vsub
#define ANYKVM_REDUCE_SHIFT vshift
#define ANYKVM_REDUCE_QUANT_SHIFT vquant_shift
#define ANYKVM_REDUCE_EVEN_ODD veven_odd
#define ANYKVM_REDUCE_NEXT vnext
#define ANYKVM_REDUCE_PREVIOUS vprevious
#else
#define ANYKVM_REDUCE_LANES 0
#endif
#define ANYKVM_FIRST_VERTICAL first_vertical
#define ANYKVM_FIRST_LINE first_line
#if defined(RFX_SSE2) || defined(RFX_NEON)
#define ANYKVM_FIRST_LANES 8
#define ANYKVM_FIRST_VEC rfx_short
#define ANYKVM_FIRST_LOAD32(p) ANYKVM_FIRST_LOAD(p)
#define ANYKVM_FIRST_EVEN_ODD veven_odd16
#if defined(RFX_SSE2)
#define ANYKVM_FIRST_LOAD(p) _mm_loadu_si128((const __m128i *)(p))
#define ANYKVM_FIRST_STORE(p,v) _mm_storeu_si128((__m128i *)(p),(v))
#define ANYKVM_FIRST_CONST _mm_set1_epi16
#define ANYKVM_FIRST_ADD _mm_add_epi16
#define ANYKVM_FIRST_SUB _mm_sub_epi16
#define ANYKVM_FIRST_SHIFT _mm_srai_epi16
#else
#define ANYKVM_FIRST_LOAD vld1q_s16
#define ANYKVM_FIRST_STORE vst1q_s16
#define ANYKVM_FIRST_CONST vdupq_n_s16
#define ANYKVM_FIRST_ADD vaddq_s16
#define ANYKVM_FIRST_SUB vsubq_s16
#define ANYKVM_FIRST_SHIFT vshrq_n_s16
#endif
#else
#define ANYKVM_FIRST_LANES 0
#endif
#if defined(ANYKVM_RFX_CORE_VARIANT)
#define ANYKVM_FIRST_SIMD (ANYKVM_RFX_CORE_SIMD != 0)
#endif
#include "progressive_first.h"
#define ANYKVM_REDUCE_FIRST_VERTICAL first_vertical
#define ANYKVM_REDUCE_FIRST_LINE first_line
#if defined(ANYKVM_RFX_CORE_VARIANT)
#define ANYKVM_REDUCE_SIMD (ANYKVM_RFX_CORE_SIMD != 0)
#endif
#include "progressive_reduce.h"

#include "progressive_mrt8_vertical.h"

static inline __attribute__((always_inline))  void dwt_impl(rfx_encoder *e, const int16_t *first_input, int prepared) {
#if defined(ANYKVM_RFX_AVX2)
    if (RFX_SIMD(e) == ANYKVM_RFX_SIMD_AVX512) {
        (prepared ? bk_rfx_dwt_avx512_vertical : bk_rfx_dwt_avx512)(first_input, &e->vertical, e->bands, e->coeffs, e->quantization);
        return;
    }
    if (RFX_SIMD(e) == ANYKVM_RFX_SIMD_AVX2) {
        (prepared ? bk_rfx_dwt_avx2_vertical : bk_rfx_dwt_avx2)(first_input, &e->vertical, e->bands, e->coeffs, e->quantization);
        return;
    }
#endif
    const int32_t *input = NULL;
    int32_t low[32], high[32];
    size_t offset = 0;
    for (unsigned size = 64; size >= 16; size /= 2) {
        unsigned n = size / 2;
        if (size == 64) { if (!prepared) first_vertical(first_input, e->vertical.narrow, 0, RFX_SIMD(e)); }
        else {
            // Apply the column filter across contiguous rows. This preserves the
            // lifting equations while avoiding strided gathers into a temporary
            // column. Each SIMD lane operates on one adjacent column.
            for (unsigned y = 0; y < n; ++y) {
                unsigned right = 2 * y + 2 < size ? 2 * y + 2 : size - 2;
                unsigned x = 0;
#if defined(RFX_SSE2) || defined(RFX_NEON)
                if (RFX_SIMD(e)) for (; x < size; x += 4) {
                    rfx_vec even = vload(input + 2 * y * size + x);
                    rfx_vec odd = vload(input + (2 * y + 1) * size + x);
                    rfx_vec next = vload(input + right * size + x);
                    rfx_vec value = vsub(vsub(vadd(odd, odd), even), next);
                    vstore(e->vertical.wide + (n + y) * size + x, vshift(vadd(value, vconstant(2)), 2));
                }
#endif
                for (; x < size; ++x) {
                    e->vertical.wide[(n + y) * size + x] = shift(2 * input[(2 * y + 1) * size + x] -
                        input[2 * y * size + x] - input[right * size + x] + 2, 2);
                }
            }
            for (unsigned y = 0; y < n; ++y) {
                unsigned previous = y ? y - 1 : 0;
                unsigned x = 0;
#if defined(RFX_SSE2) || defined(RFX_NEON)
                if (RFX_SIMD(e)) for (; x < size; x += 4) {
                    rfx_vec a = vload(e->vertical.wide + (n + previous) * size + x);
                    rfx_vec b = vload(e->vertical.wide + (n + y) * size + x);
                    rfx_vec even = vload(input + 2 * y * size + x);
                    vstore(e->vertical.wide + y * size + x, vadd(even, vshift(vadd(vadd(a, b), vconstant(1)), 1)));
                }
#endif
                for (; x < size; ++x) {
                    e->vertical.wide[y * size + x] = input[2 * y * size + x] + shift(
                        e->vertical.wide[(n + previous) * size + x] + e->vertical.wide[(n + y) * size + x] + 1, 1);
                }
            }
        }
        for (unsigned y = 0; y < size; ++y) {
            if (size == 64) first_line(e->vertical.narrow+y*64, low, high, 0, RFX_SIMD(e));
            else dwt_line(e->vertical.wide + y * size, low, high, size, RFX_SIMD(e));
            unsigned low_band = y < n ? 3 : 1;
            unsigned high_band = y < n ? 0 : 2;
            memcpy(e->bands + low_band * n * n + (y % n) * n, low, n * sizeof(int32_t));
            memcpy(e->bands + high_band * n * n + (y % n) * n, high, n * sizeof(int32_t));
        }
        size_t count = 3 * n * n;
        memcpy(e->coeffs + offset, e->bands, count * sizeof(int32_t));
        offset += count;
        input = e->bands + count;
    }
    memcpy(e->coeffs + offset, input, 64 * sizeof(int32_t));
    if (e->quantization == 1) return; /* Raw scalar transform for C reference tests. */
    unsigned quant_bits = e->quantization - 1;
    int32_t round = (int32_t)(1u << (quant_bits - 1));
#if defined(RFX_SSE2) || defined(RFX_NEON)
    if (RFX_SIMD(e)) {
        for (size_t i = 0; i < 4096; i += 4) {
            vstore(e->coeffs + i, vquant_shift(vadd(vload(e->coeffs + i), vconstant(round)), quant_bits));
        }
        // Work backwards so every subtraction reads the original predecessor.
        for (size_t i = 4092; i >= 4036; i -= 4) {
            vstore(e->coeffs + i, vsub(vload(e->coeffs + i), vload(e->coeffs + i - 1)));
        }
        for (size_t i = 4035; i > 4032; --i) e->coeffs[i] -= e->coeffs[i - 1];
        return;
    }
#endif
    for (size_t i = 0; i < 4096; ++i) e->coeffs[i] = shift(e->coeffs[i] + round, quant_bits);
    for (size_t i = 4095; i > 4032; --i) e->coeffs[i] -= e->coeffs[i - 1];
}
static  void dwt(rfx_encoder *e, const int16_t *first_input) { dwt_impl(e, first_input,0); }
static  void dwt_vertical(rfx_encoder *e, const int16_t *first_input) { dwt_impl(e, first_input,1); }

// Continuations are constant-specialized to skip the already fused first step.
static void dwt_continue_vertical(rfx_encoder *e,unsigned component,
                                 int reduced,int16_t *cache,unsigned quality) {
    if(!reduced) {dwt_vertical(e,NULL);return;}
#if defined(ANYKVM_RFX_AVX2)
    if(RFX_SIMD(e)==ANYKVM_RFX_SIMD_AVX2) {
        bk_rfx_dwt_reduce_prepared_avx2_vertical(NULL,&e->vertical,e->bands,e->coeffs,e->quantization,1,cache,quality,component);
        return;
    }
    if(RFX_SIMD(e)==ANYKVM_RFX_SIMD_AVX512) {
        bk_rfx_dwt_reduce_avx512_vertical(NULL,&e->vertical,e->bands,e->coeffs,e->quantization,1);
        return;
    }
#endif
    dwt_reduce_vertical(NULL,&e->vertical,e->bands,e->coeffs,e->quantization,RFX_SIMD(e));
}
static void dwt_mrt8(rfx_encoder *e,const bk_ict8_planes *input,unsigned component,
                     int reduced,int16_t *cache,unsigned quality) {
    if(reduced) mrt8_vertical_reduced(input->plane[component],input->pitch[component],input->rows,e->vertical.narrow,RFX_SIMD(e));
    else mrt8_vertical(input->plane[component],input->pitch[component],input->rows,e->vertical.narrow,RFX_SIMD(e));
    dwt_continue_vertical(e,component,reduced,cache,quality);
}

#if defined(RFX_SSE2)
// PMADDWD forms the BG and RA products for two pixels. Sum their pairs,
// then join the two halves to obtain four full fixed-point color values.
static inline rfx_vec color4(rfx_vec a, rfx_vec b, rfx_vec weights) {
    a = _mm_madd_epi16(a, weights); b = _mm_madd_epi16(b, weights);
    a = _mm_add_epi32(a, _mm_shuffle_epi32(a, 0xb1));
    b = _mm_add_epi32(b, _mm_shuffle_epi32(b, 0xb1));
    return _mm_unpacklo_epi64(_mm_shuffle_epi32(a, 0x88), _mm_shuffle_epi32(b, 0x88));
}
#elif defined(RFX_NEON)
static inline rfx_vec color4(int16x4_t b, int16x4_t g, int16x4_t r, int16_t wb, int16_t wg, int16_t wr) {
    return vmlal_n_s16(vmlal_n_s16(vmull_n_s16(b, wb), g, wg), r, wr);
}
#endif
#if defined(RFX_SSE2) || defined(RFX_NEON)
static inline void ict_store4(int16_t *p, rfx_vec value) {
#if defined(RFX_SSE2)
    _mm_storel_epi64((__m128i *)p,_mm_packs_epi32(value,value));
#else
    vst1_s16(p,vmovn_s32(value));
#endif
}
#endif
static void ict(rfx_encoder *e, const uint8_t *pixels, unsigned width, unsigned height, unsigned x, unsigned y) {
#if defined(ANYKVM_RFX_AVX2)
    if (RFX_SIMD(e) == ANYKVM_RFX_SIMD_AVX512) {
        bk_rfx_ict_avx512(e->planes, pixels, width, height, x, y);
        return;
    }
    if (RFX_SIMD(e) == ANYKVM_RFX_SIMD_AVX2) {
        bk_rfx_ict_avx2(e->planes, pixels, width, height, x, y);
        return;
    }
#endif
#if defined(ANYKVM_RFX_SSSE3)
    if (RFX_SIMD(e) == ANYKVM_RFX_SIMD_SSSE3 ||
        (RFX_SIMD(e) == ANYKVM_RFX_SIMD_SSE41 || RFX_SIMD(e) == ANYKVM_RFX_SIMD_SSE42)) {
        bk_rfx_ict_ssse3(e->planes,pixels,width,height,x,y);return;
    }
#endif
    unsigned columns = width - x < 64 ? width - x : 64;
    for (unsigned yy = 0; yy < 64; ++yy) {
        unsigned row = y + yy < height ? y + yy : height - 1;
        const uint8_t *source = pixels + ((size_t)row * width + x) * 4;
        unsigned offset = yy * 64;
        unsigned xx = 0;
#if defined(RFX_SSE2)
        if (RFX_SIMD(e)) for (; xx + 4 <= columns; xx += 4) {
            rfx_vec bgra = _mm_loadu_si128((const __m128i *)(source + 4 * xx));
            rfx_vec a = _mm_unpacklo_epi8(bgra, _mm_setzero_si128());
            rfx_vec b = _mm_unpackhi_epi8(bgra, _mm_setzero_si128());
            rfx_vec yv = color4(a, b, _mm_setr_epi16(3735, 19235, 9798, 0, 3735, 19235, 9798, 0));
            rfx_vec uv = color4(a, b, _mm_setr_epi16(16403, -10868, -5535, 0, 16403, -10868, -5535, 0));
            rfx_vec vv = color4(a, b, _mm_setr_epi16(-2663, -13714, 16377, 0, -2663, -13714, 16377, 0));
            ict_store4(e->planes[0] + offset + xx, vsub(vshift(yv, 10), vconstant(4096)));
            ict_store4(e->planes[1] + offset + xx, vshift(uv, 10));
            ict_store4(e->planes[2] + offset + xx, vshift(vv, 10));
        }
#elif defined(RFX_NEON)
        if (RFX_SIMD(e)) for (; xx + 8 <= columns; xx += 8) {
            uint8x8x4_t bgra = vld4_u8(source + 4 * xx);
            int16x8_t b = vreinterpretq_s16_u16(vmovl_u8(bgra.val[0]));
            int16x8_t g = vreinterpretq_s16_u16(vmovl_u8(bgra.val[1]));
            int16x8_t r = vreinterpretq_s16_u16(vmovl_u8(bgra.val[2]));
            rfx_vec yl = color4(vget_low_s16(b), vget_low_s16(g), vget_low_s16(r), 3735, 19235, 9798);
            rfx_vec yh = color4(vget_high_s16(b), vget_high_s16(g), vget_high_s16(r), 3735, 19235, 9798);
            rfx_vec ul = color4(vget_low_s16(b), vget_low_s16(g), vget_low_s16(r), 16403, -10868, -5535);
            rfx_vec uh = color4(vget_high_s16(b), vget_high_s16(g), vget_high_s16(r), 16403, -10868, -5535);
            rfx_vec vl = color4(vget_low_s16(b), vget_low_s16(g), vget_low_s16(r), -2663, -13714, 16377);
            rfx_vec vh = color4(vget_high_s16(b), vget_high_s16(g), vget_high_s16(r), -2663, -13714, 16377);
            ict_store4(e->planes[0] + offset + xx, vsub(vshift(yl, 10), vconstant(4096)));
            ict_store4(e->planes[0] + offset + xx + 4, vsub(vshift(yh, 10), vconstant(4096)));
            ict_store4(e->planes[1] + offset + xx, vshift(ul, 10));
            ict_store4(e->planes[1] + offset + xx + 4, vshift(uh, 10));
            ict_store4(e->planes[2] + offset + xx, vshift(vl, 10));
            ict_store4(e->planes[2] + offset + xx + 4, vshift(vh, 10));
        }
#endif
        for (; xx < columns; ++xx) {
            int32_t b = source[4 * xx], g = source[4 * xx + 1], r = source[4 * xx + 2];
            e->planes[0][offset + xx] = shift(9798 * r + 19235 * g + 3735 * b, 10) - 4096;
            e->planes[1][offset + xx] = shift(-5535 * r - 10868 * g + 16403 * b, 10);
            e->planes[2][offset + xx] = shift(16377 * r - 13714 * g - 2663 * b, 10);
        }
        for (unsigned xx = columns; xx < 64; ++xx) {
            for (unsigned c = 0; c < 3; ++c) e->planes[c][offset + xx] = e->planes[c][offset + columns - 1];
        }
    }
}


static inline int32_t clamp255(int32_t v) { return v < 0 ? 0 : v > 255 ? 255 : v; }
#if defined(RFX_SSE2)
static inline rfx_vec multiply16(rfx_vec v, int16_t weight) {
    return _mm_madd_epi16(_mm_unpacklo_epi16(v, _mm_setzero_si128()), _mm_set1_epi32((uint16_t)weight));
}
static inline rfx_vec nv12_rgb4(rfx_vec v) {
    v = vshift(vadd(v, vconstant(128)), 8);
    v = _mm_packus_epi16(_mm_packs_epi32(v, _mm_setzero_si128()), _mm_setzero_si128());
    return _mm_unpacklo_epi8(v, _mm_setzero_si128());
}
#elif defined(RFX_NEON)
static inline int16x8_t nv12_rgb8(int32x4_t low, int32x4_t high) {
    uint16x8_t v = vcombine_u16(vqmovun_s32(vshrq_n_s32(vaddq_s32(low, vdupq_n_s32(128)), 8)),
                              vqmovun_s32(vshrq_n_s32(vaddq_s32(high, vdupq_n_s32(128)), 8)));
    return vreinterpretq_s16_u16(vmovl_u8(vqmovn_u16(v)));
}
#endif

// Consume NV12 directly; retain the old RGB clipping/rounding in registers so
// wire bytes match bitmapBGRA followed by ICT, without an RGB frame buffer.
static void ict_nv12(rfx_encoder *e, const uint8_t *pixels, unsigned width, unsigned height, unsigned x, unsigned y) {
#if defined(ANYKVM_RFX_AVX2)
    if (RFX_SIMD(e) == ANYKVM_RFX_SIMD_AVX512) {
        bk_rfx_ict_nv12_avx512(e->planes, pixels, width, height, x, y);
        return;
    }
    if (RFX_SIMD(e) == ANYKVM_RFX_SIMD_AVX2) {
        bk_rfx_ict_nv12_avx2(e->planes, pixels, width, height, x, y);
        return;
    }
#endif
    unsigned columns = width - x < 64 ? width - x : 64;
    size_t uv_stride = 2 * ((width + 1) / 2);
    for (unsigned yy = 0; yy < 64; ++yy) {
        unsigned row = y + yy < height ? y + yy : height - 1;
        const uint8_t *luma = pixels + (size_t)row * width + x;
        const uint8_t *chroma = pixels + (size_t)width * height + (row / 2) * uv_stride + x;
        unsigned offset = yy * 64, xx = 0;
#if defined(RFX_SSE2)
        if (RFX_SIMD(e)) for (; xx + 4 <= columns; xx += 4) {
            uint32_t yl, uv;
            memcpy(&yl, luma + xx, 4); memcpy(&uv, chroma + xx, 4);
            rfx_vec y16 = _mm_sub_epi16(_mm_unpacklo_epi8(_mm_cvtsi32_si128((int32_t)yl), _mm_setzero_si128()), _mm_set1_epi16(16));
            rfx_vec uv16 = _mm_unpacklo_epi8(_mm_cvtsi32_si128((int32_t)uv), _mm_setzero_si128());
            rfx_vec u16 = _mm_sub_epi16(_mm_shufflelo_epi16(uv16, 0xa0), _mm_set1_epi16(128));
            rfx_vec v16 = _mm_sub_epi16(_mm_shufflelo_epi16(uv16, 0xf5), _mm_set1_epi16(128));
            rfx_vec yv = multiply16(y16, 298);
            rfx_vec b16 = nv12_rgb4(vadd(yv, multiply16(u16, 541)));
            rfx_vec g16 = nv12_rgb4(vsub(vsub(yv, multiply16(u16, 55)), multiply16(v16, 136)));
            rfx_vec r16 = nv12_rgb4(vadd(yv, multiply16(v16, 459)));
            rfx_vec bg = _mm_unpacklo_epi16(b16, g16), rz = _mm_unpacklo_epi16(r16, _mm_setzero_si128());
            rfx_vec a = _mm_unpacklo_epi32(bg, rz), b = _mm_unpackhi_epi32(bg, rz);
            ict_store4(e->planes[0] + offset + xx, vsub(vshift(color4(a, b, _mm_setr_epi16(3735,19235,9798,0,3735,19235,9798,0)), 10), vconstant(4096)));
            ict_store4(e->planes[1] + offset + xx, vshift(color4(a, b, _mm_setr_epi16(16403,-10868,-5535,0,16403,-10868,-5535,0)), 10));
            ict_store4(e->planes[2] + offset + xx, vshift(color4(a, b, _mm_setr_epi16(-2663,-13714,16377,0,-2663,-13714,16377,0)), 10));
        }
#elif defined(RFX_NEON)
        if (RFX_SIMD(e)) for (; xx + 8 <= columns; xx += 8) {
            uint8x8_t uv = vld1_u8(chroma + xx);
            int16x8_t y16 = vsubq_s16(vreinterpretq_s16_u16(vmovl_u8(vld1_u8(luma + xx))), vdupq_n_s16(16));
            int16x8_t u16 = vsubq_s16(vreinterpretq_s16_u16(vmovl_u8(vtbl1_u8(uv, vcreate_u8(UINT64_C(0x0606040402020000))))), vdupq_n_s16(128));
            int16x8_t v16 = vsubq_s16(vreinterpretq_s16_u16(vmovl_u8(vtbl1_u8(uv, vcreate_u8(UINT64_C(0x0707050503030101))))), vdupq_n_s16(128));
            int16x4_t ul = vget_low_s16(u16), uh = vget_high_s16(u16), vl = vget_low_s16(v16), vh = vget_high_s16(v16);
            rfx_vec yl = vmull_n_s16(vget_low_s16(y16), 298), yh = vmull_n_s16(vget_high_s16(y16), 298);
            int16x8_t b = nv12_rgb8(vmlal_n_s16(yl, ul, 541), vmlal_n_s16(yh, uh, 541));
            int16x8_t g = nv12_rgb8(vmlsl_n_s16(vmlsl_n_s16(yl, ul, 55), vl, 136), vmlsl_n_s16(vmlsl_n_s16(yh, uh, 55), vh, 136));
            int16x8_t r = nv12_rgb8(vmlal_n_s16(yl, vl, 459), vmlal_n_s16(yh, vh, 459));
            ict_store4(e->planes[0] + offset + xx, vsub(vshift(color4(vget_low_s16(b), vget_low_s16(g), vget_low_s16(r), 3735,19235,9798), 10), vconstant(4096)));
            ict_store4(e->planes[0] + offset + xx + 4, vsub(vshift(color4(vget_high_s16(b), vget_high_s16(g), vget_high_s16(r), 3735,19235,9798), 10), vconstant(4096)));
            ict_store4(e->planes[1] + offset + xx, vshift(color4(vget_low_s16(b), vget_low_s16(g), vget_low_s16(r), 16403,-10868,-5535), 10));
            ict_store4(e->planes[1] + offset + xx + 4, vshift(color4(vget_high_s16(b), vget_high_s16(g), vget_high_s16(r), 16403,-10868,-5535), 10));
            ict_store4(e->planes[2] + offset + xx, vshift(color4(vget_low_s16(b), vget_low_s16(g), vget_low_s16(r), -2663,-13714,16377), 10));
            ict_store4(e->planes[2] + offset + xx + 4, vshift(color4(vget_high_s16(b), vget_high_s16(g), vget_high_s16(r), -2663,-13714,16377), 10));
        }
#endif
        for (; xx < columns; ++xx) {
            int32_t yv = 298 * ((int32_t)luma[xx] - 16);
            int32_t u = (int32_t)chroma[xx / 2 * 2] - 128, v = (int32_t)chroma[xx / 2 * 2 + 1] - 128;
            int32_t b = clamp255(shift(yv + 541*u + 128, 8));
            int32_t g = clamp255(shift(yv - 55*u - 136*v + 128, 8));
            int32_t r = clamp255(shift(yv + 459*v + 128, 8));
            e->planes[0][offset + xx] = shift(9798*r + 19235*g + 3735*b, 10) - 4096;
            e->planes[1][offset + xx] = shift(-5535*r - 10868*g + 16403*b, 10);
            e->planes[2][offset + xx] = shift(16377*r - 13714*g - 2663*b, 10);
        }
        for (; xx < 64; ++xx) {
            for (unsigned c = 0; c < 3; ++c) e->planes[c][offset + xx] = e->planes[c][offset + columns - 1];
        }
    }
}

#if !defined(ANYKVM_RFX_CORE_VARIANT)
void *bk_rfx_open(char *message, size_t capacity) {
    rfx_encoder *e = calloc(1, sizeof(*e));
    if (e) {
        e->quantization = 6;
#if defined(RFX_SSE2) || defined(RFX_NEON)
        RFX_SIMD(e) = ANYKVM_RFX_SIMD_BASELINE;
#endif
#if defined(ANYKVM_RFX_AVX2)
        unsigned tiers = supported_tiers();
        if (!tiers) {
            free(e);
            snprintf(message, capacity, "native x86 encoder requires SSE3 and SSSE3");
            return NULL;
        }
        RFX_SIMD(e) = tiers & (1u << ANYKVM_RFX_SIMD_AVX512) ? ANYKVM_RFX_SIMD_AVX512 :
                      tiers & (1u << ANYKVM_RFX_SIMD_AVX2) ? ANYKVM_RFX_SIMD_AVX2 :
                      tiers & (1u << ANYKVM_RFX_SIMD_AVX) ? ANYKVM_RFX_SIMD_AVX :
                      ANYKVM_RFX_SIMD_SSSE3;
#endif
        e->capacity = 64 * 1024;
        e->output = malloc(e->capacity);
        if (e->output) return e;
        free(e);
    }
    snprintf(message, capacity, "could not allocate encoder context");
    return NULL;
}
void bk_rfx_disable_simd(void *context) {
    (void)bk_rfx_set_simd(context, ANYKVM_RFX_SIMD_SCALAR);
}
int bk_rfx_set_quantization(void *context, int quantization) {
    if (!context || quantization < 6 || quantization > 15) return 0;
    ((rfx_encoder *)context)->quantization = (unsigned)quantization;
    return 1;
}
int bk_rfx_set_simd(void *context, int mode) {
    if (!context) return 0;
    if (mode == ANYKVM_RFX_SIMD_SCALAR) {
        ((rfx_encoder *)context)->simd = mode;
        return 1;
    }
#if defined(ANYKVM_RFX_AVX2)
    // Legacy SSE2/SSE4.1 selections alias the SSE3/SSSE3 tier.
    if (mode == ANYKVM_RFX_SIMD_BASELINE || mode == ANYKVM_RFX_SIMD_SSE41)
        mode = ANYKVM_RFX_SIMD_SSSE3;
    if ((mode == ANYKVM_RFX_SIMD_SSSE3 || mode == ANYKVM_RFX_SIMD_AVX ||
         mode == ANYKVM_RFX_SIMD_AVX2 || mode == ANYKVM_RFX_SIMD_AVX512) &&
        (supported_tiers() & (1u << mode))) {
        ((rfx_encoder *)context)->simd = mode;
        return 1;
    }
#elif defined(RFX_NEON)
    if (mode == ANYKVM_RFX_SIMD_BASELINE) {
        ((rfx_encoder *)context)->simd = mode;
        return 1;
    }
#endif
    return 0;
}
const char *bk_rfx_backend(void *context) {
    if (!context || !((rfx_encoder *)context)->simd) return "native C scalar";
#if defined(ANYKVM_RFX_AVX2)
    if (((rfx_encoder *)context)->simd == ANYKVM_RFX_SIMD_AVX512) return "native C AVX-512";
    if (((rfx_encoder *)context)->simd == ANYKVM_RFX_SIMD_AVX2) return "native C AVX2";
#endif
#if defined(RFX_SSE2)
    if (((rfx_encoder *)context)->simd == ANYKVM_RFX_SIMD_SSE42)
        return "native C SSE4.2/AVX";
    if (((rfx_encoder *)context)->simd==ANYKVM_RFX_SIMD_SSE41) return "native C SSE3/SSSE3";
    if (((rfx_encoder *)context)->simd==ANYKVM_RFX_SIMD_SSSE3) return "native C SSE3/SSSE3";
    return "native C SSE3/SSSE3";
#elif defined(RFX_NEON)
    return "native C NEON";
#else
    return "native C scalar";
#endif
}
void bk_rfx_close(void *context) {
    rfx_encoder *e = context;
    if (e) { free(e->output); free(e); }
}

#endif // !ANYKVM_RFX_CORE_VARIANT

// Fuse retained cache writes with FIRST precision preparation. Subband shifts
// are invariant across each range, including on scalar/SSE2/NEON backends.
static void prepare_first(rfx_encoder *e, int16_t *cache, unsigned quality, unsigned component) {
#if defined(ANYKVM_RFX_SSSE3)
    if ((RFX_SIMD(e) == ANYKVM_RFX_SIMD_SSE41 || RFX_SIMD(e) == ANYKVM_RFX_SIMD_SSE42)) {
        bk_rfx_prepare_first_sse41(e->coeffs, cache, quality, component);
        return;
    }
#endif
#if defined(ANYKVM_RFX_AVX2)
    if (RFX_SIMD(e) == ANYKVM_RFX_SIMD_AVX512) {
        bk_rfx_prepare_first_avx512(e->coeffs, cache, quality, component);
        return;
    }
    if (RFX_SIMD(e) == ANYKVM_RFX_SIMD_AVX2) {
        bk_rfx_prepare_first_avx2(e->coeffs, cache, quality, component);
        return;
    }
#endif
    unsigned start = 0;
    for (unsigned band = 0; band < 10; ++band) {
        unsigned end = bk_progressive_band_ends[band];
        unsigned n = bk_progressive_official(quality) ?
            bk_progressive_qbit(quality, component, bk_progressive_band_order[band]) : band == 9 ? 0 : quality;
        unsigned i = start;
#if defined(RFX_SSE2) || defined(RFX_NEON)
        if ((RFX_SIMD(e) == ANYKVM_RFX_SIMD_BASELINE || RFX_SIMD(e) == ANYKVM_RFX_SIMD_SSSE3)) {
            for (; i + 8 <= end; i += 8) {
                // Retained values fit int16; entropy input and LL differences
                // remain int32. SSE2 and NEON both prepare eight lanes here.
                rfx_short values = vpack16(vload(e->coeffs + i), vload(e->coeffs + i + 4));
                vstore16(cache + i, values);
                if (n) {
                    values = band == 9 ? vshift16(values, n) : vtruncate16(values, n);
                    vstore(e->coeffs + i, vwide_low(values));
                    vstore(e->coeffs + i + 4, vwide_high(values));
                }
            }
        }
#endif
        for (; i < end; ++i) {
            int32_t value = e->coeffs[i];
            cache[i] = (int16_t)value;
            e->coeffs[i] = band == 9 ? shift(value, n) : value < 0 ? -shift(-value, n) : shift(value, n);
        }
        start = end;
    }
#if defined(RFX_SSE2) || defined(RFX_NEON)
    if ((RFX_SIMD(e) == ANYKVM_RFX_SIMD_BASELINE || RFX_SIMD(e) == ANYKVM_RFX_SIMD_SSSE3)) {
        for (unsigned i = 4092;; i -= 4) {
            vstore(e->coeffs + i, vsub(vload(e->coeffs + i), vload(e->coeffs + i - 1)));
            if (i == 4016) break;
        }
        return;
    }
#endif
    for (unsigned i = 4095; i > 4015; --i) e->coeffs[i] -= e->coeffs[i - 1];
}

// SRL from MS-RDPEGFX 3.1.8.1.5, not an RLGR variant with K=0.
static void srl(rfx_encoder *e, size_t count, unsigned extra_bits, const uint8_t *counts) {
    unsigned kp = 8, maximum = (1u << extra_bits) - 1;
    e->pending = 0; e->used = 0;
    for (size_t i = 0; i < count && !e->failed;) {
        unsigned run = (unsigned)zero_run(e, i, count);
        i += run;
        unsigned k = kp >> 3;
        while (run >= (1u << k)) {
            bits(e, 0, 1); run -= 1u << k;
            kp = clamp80(kp + 4); k = kp >> 3;
        }
        bits(e, 1, 1); bits(e, run, k); kp = kp > 6 ? kp - 6 : 0;
        if (i == count) break;
        if (counts) maximum=(1u<<counts[i])-1;
        int32_t value = e->coeffs[i++];
        bits(e, value < 0, 1);
        unsigned magnitude = (unsigned)(value < 0 ? -value : value);
        bits(e, 0, magnitude - 1);
        if (magnitude < maximum) bits(e, 1, 1);
    }
    finish_bits(e);
    byte(e, 0); // Required lookahead byte, including an empty SRL stream.
}

static size_t zero_run16(rfx_encoder *e, const int16_t *p, size_t count) {
    size_t i = 0;
    if (!count || p[0]) return 0;
#if defined(ANYKVM_RFX_AVX2)
    if (RFX_SIMD(e) == ANYKVM_RFX_SIMD_AVX512) return bk_rfx_zero_run16_avx512(p,count);
    if (RFX_SIMD(e) == ANYKVM_RFX_SIMD_AVX2) return bk_rfx_zero_run16_avx2(p,count);
#endif
#if defined(RFX_SSE2) || defined(RFX_NEON)
    if (RFX_SIMD(e)) for (; i+8 <= count; i += 8) {
#if defined(RFX_SSE2)
        unsigned mask = (unsigned)_mm_movemask_epi8(_mm_cmpeq_epi16(
            _mm_loadu_si128((const __m128i *)(p+i)),_mm_setzero_si128()));
        if (mask != 65535) return i+(unsigned)__builtin_ctz((~mask)&65535)/2;
#else
        uint16x8_t equal = vceqq_s16(vld1q_s16(p+i),vdupq_n_s16(0));
        uint16x8_t positions = {0,1,2,3,4,5,6,7};
        unsigned first = vminvq_u16(vbslq_u16(equal,vdupq_n_u16(8),positions));
        if (first != 8) return i+first;
#endif
    }
#endif
    while (i < count && !p[i]) ++i;
    return i;
}
// SRL from MS-RDPEGFX 3.1.8.1.5, not an RLGR variant with K=0.
// Preparation supplies packed sign/unary codes and their lengths. Keep the
// direct transition's local reservoir outside the ordinary hot path.
#define ANYKVM_SRL_DECL static __attribute__((noinline))
#define ANYKVM_SRL_FUNCTION srl_symbols
#include "progressive_srl_symbols.h"
#define ANYKVM_SRL_DECL static __attribute__((noinline))
#define ANYKVM_SRL_FUNCTION srl_symbols_one_bit
#define ANYKVM_SRL_ONE_BIT 1
#include "progressive_srl_symbols.h"
#define ANYKVM_SRL_DECL static __attribute__((noinline,flatten))
#define ANYKVM_SRL_FUNCTION srl_symbols_local
#define ANYKVM_SRL_LOCAL 1
#include "progressive_srl_symbols.h"

static void upgrade_component(rfx_encoder *e, const int16_t *base, unsigned extra_bits,
                              size_t length_offset) {
    unsigned mask = (1u << extra_bits) - 1;
    size_t count = 0, start = e->length;
    for (size_t i = 0; i < 4015; ++i) {
        int32_t v = base[i];
        unsigned magnitude = (unsigned)(v < 0 ? -v : v);
        if (magnitude <= mask) e->coeffs[count++] = v;
    }
    srl(e, count, extra_bits, NULL);
    patch_word(e, length_offset, (uint16_t)(e->length - start));
    start = e->length;
    // LL3 is already at target precision in FIRST: transmit no raw LL3 bits.
    for (size_t i = 0; i < 4015; ++i) {
        int32_t v = base[i];
        unsigned magnitude = (unsigned)(v < 0 ? -v : v);
        if (magnitude > mask) bits(e, magnitude & mask, extra_bits);
    }
    finish_bits(e);
    patch_word(e, length_offset + 2, (uint16_t)(e->length - start));
}

#if defined(RFX_SSE2) || defined(RFX_NEON)
static inline rfx_short upgrade_abs16(rfx_short v) {
#if defined(RFX_SSE2) && defined(ANYKVM_RFX_CORE_VARIANT) && ANYKVM_RFX_CORE_SIMD != 0
    return _mm_abs_epi16(v);
#elif defined(RFX_SSE2)
    rfx_short sign = _mm_srai_epi16(v,15);
    return _mm_sub_epi16(_mm_xor_si128(v,sign),sign);
#else
    return vabsq_s16(v);
#endif
}
static inline rfx_short upgrade_sign16(rfx_short delta, rfx_short source) {
#if defined(RFX_SSE2) && defined(ANYKVM_RFX_CORE_VARIANT) && ANYKVM_RFX_CORE_SIMD != 0
    // A zero source has zero delta; PSIGNW preserves the scalar result.
    return _mm_sign_epi16(delta, source);
#elif defined(RFX_SSE2)
    rfx_short sign = _mm_srai_epi16(source,15);
    return _mm_sub_epi16(_mm_xor_si128(delta,sign),sign);
#else
    return vbslq_s16(vcltq_s16(source,vdupq_n_s16(0)),vnegq_s16(delta),delta);
#endif
}
static inline uint32_t upgrade_pack8(const int16_t *p, unsigned n) {
#if defined(RFX_SSE2)
    __m128i weights = n == 1 ? _mm_setr_epi16(128,64,32,16,8,4,2,1) :
        _mm_setr_epi16(16384,4096,1024,256,64,16,4,1);
    __m128i sum = _mm_madd_epi16(_mm_loadu_si128((const __m128i *)p),weights);
    sum = _mm_add_epi32(sum,_mm_shuffle_epi32(sum,0x4e));
    sum = _mm_add_epi32(sum,_mm_shuffle_epi32(sum,0xb1));
    return (uint32_t)_mm_cvtsi128_si32(sum);
#else
    int16x8_t weights = n == 1 ? (int16x8_t){128,64,32,16,8,4,2,1} :
        (int16x8_t){16384,4096,1024,256,64,16,4,1};
    int16x8_t values = vld1q_s16(p);
    return (uint32_t)vaddvq_s32(vaddq_s32(vmull_s16(vget_low_s16(values),vget_low_s16(weights)),
        vmull_s16(vget_high_s16(values),vget_high_s16(weights))));
#endif
}
#if defined(RFX_NEON)
static inline unsigned upgrade_mask8(uint16x8_t mask) {
    const uint16x8_t weights = {1,4,16,64,256,1024,4096,16384};
    return vaddvq_u16(vandq_u16(mask,weights));
}
#endif
#endif
#if defined(RFX_SSE2) || defined(RFX_NEON)
#if defined(RFX_SSE2) && (!defined(ANYKVM_RFX_CORE_VARIANT) || ANYKVM_RFX_CORE_SIMD == 0)
__attribute__((target("ssse3")))
#endif
static inline rfx_short upgrade_symbols8(rfx_short values, unsigned n) {
#if defined(RFX_SSE2)
    __m128i index = _mm_add_epi16(values,_mm_set1_epi16(-32765));
    return _mm_shuffle_epi8(_mm_loadu_si128((const __m128i *)bk_progressive_srl_symbols[n-1]),index);
#else
    uint8x16_t index = vreinterpretq_u8_s16(vaddq_s16(values,vdupq_n_s16(-32765)));
    return vreinterpretq_s16_u8(vqtbl1q_u8(vld1q_u8(bk_progressive_srl_symbols[n-1]),index));
#endif
}
#endif
#define ANYKVM_UPGRADE_TARGET static
#define ANYKVM_UPGRADE_PREPARE prepare_upgrade_profile
#define ANYKVM_UPGRADE_PREPARE_DIRECT prepare_upgrade_direct
#if defined(ANYKVM_RFX_CORE_VARIANT)
#define ANYKVM_UPGRADE_SIMD (ANYKVM_RFX_CORE_SIMD != 0)
#else
#define ANYKVM_UPGRADE_SIMD simd
#endif
#if defined(RFX_SSE2) || defined(RFX_NEON)
#define ANYKVM_UPGRADE_LANES 8
#define ANYKVM_UPGRADE_VEC rfx_short
#define ANYKVM_UPGRADE_ABS upgrade_abs16
#define ANYKVM_UPGRADE_SIGN upgrade_sign16
#define ANYKVM_UPGRADE_SYMBOLS upgrade_symbols8
#define ANYKVM_UPGRADE_SHIFT vshift16
#define ANYKVM_UPGRADE_PACK upgrade_pack8
#define ANYKVM_UPGRADE_ALL 0x5555u
#if defined(RFX_SSE2)
#define ANYKVM_UPGRADE_LOAD(p) _mm_loadu_si128((const __m128i *)(p))
#define ANYKVM_UPGRADE_STORE(p,v) _mm_storeu_si128((__m128i *)(p),(v))
#define ANYKVM_UPGRADE_AND _mm_and_si128
#define ANYKVM_UPGRADE_CONST _mm_set1_epi16
#define ANYKVM_UPGRADE_GREATER _mm_cmpgt_epi16
#define ANYKVM_UPGRADE_MASK(v) ((unsigned)_mm_movemask_epi8(v)&0x5555u)
#else
#define ANYKVM_UPGRADE_LOAD vld1q_s16
#define ANYKVM_UPGRADE_STORE vst1q_s16
#define ANYKVM_UPGRADE_AND vandq_s16
#define ANYKVM_UPGRADE_CONST vdupq_n_s16
#define ANYKVM_UPGRADE_GREATER vcgtq_s16
#define ANYKVM_UPGRADE_MASK upgrade_mask8
#endif
#else
#define ANYKVM_UPGRADE_LANES 0
#endif
#include "progressive_upgrade.h"

// Both transitions share output assembly and per-ISA dispatch. Keep separate
// specializations so direct completion stays out of the ordinary hot path.
#if defined(ANYKVM_RFX_CORE_UPGRADE_NOINLINE)
#define ANYKVM_UPGRADE_EMIT_TARGET static __attribute__((noinline))
#else
#define ANYKVM_UPGRADE_EMIT_TARGET static
#endif
#define ANYKVM_UPGRADE_SRL_FIXED 1
#define ANYKVM_UPGRADE_EMIT upgrade_component_profile
#define ANYKVM_UPGRADE_PREPARE_BASE prepare_upgrade_profile
#define ANYKVM_UPGRADE_PREPARE_AVX2 bk_rfx_prepare_upgrade_avx2
#define ANYKVM_UPGRADE_PREPARE_AVX512 bk_rfx_prepare_upgrade_avx512
#include "progressive_upgrade_emit.h"

#define ANYKVM_UPGRADE_EMIT_TARGET static __attribute__((noinline))
// Reservoir placement changes compiler inlining pressure in the AVX core.
// Both choices instantiate the same SRL symbol loop.
#if defined(ANYKVM_RFX_CORE_SIMD) && ANYKVM_RFX_CORE_SIMD == 7
#define ANYKVM_UPGRADE_SRL srl_symbols
#else
#define ANYKVM_UPGRADE_SRL srl_symbols_local
#endif
#define ANYKVM_UPGRADE_EMIT upgrade_component_direct
#define ANYKVM_UPGRADE_PREPARE_BASE prepare_upgrade_direct
#define ANYKVM_UPGRADE_PREPARE_AVX2 bk_rfx_prepare_upgrade_direct_avx2
#define ANYKVM_UPGRADE_PREPARE_AVX512 bk_rfx_prepare_upgrade_direct_avx512
#include "progressive_upgrade_emit.h"

// MaxCompression 25 -> 50 has up to four residual bits in a subband.
// Dispatch once per component; preserve the ordinary SIMD upgrade kernels.
static void upgrade_component_50(rfx_encoder *e, const int16_t *base,
                                 unsigned component, size_t length_offset) {
    uint8_t widths[4096];
    size_t count=0,start=e->length;
    for(unsigned i=0;i<4015;i++) {
        unsigned band=bk_progressive_band(i);
        unsigned from=bk_progressive_qbit(0x104,component,band);
        unsigned to=bk_progressive_qbit(0x100,component,band), n=from-to;
        int v=base[i];unsigned m=v<0?-v:v;
        if(n && !(m>>from)) {
            int delta=(m>>to)&((1u<<n)-1);
            widths[count]=n;e->coeffs[count++]=v<0?-delta:delta;
        }
    }
    srl(e,count,4,widths);
    patch_word(e,length_offset,(uint16_t)(e->length-start));
    start=e->length;
    for(unsigned i=0;i<4096;i++) {
        unsigned band=bk_progressive_band(i);
        unsigned from=bk_progressive_qbit(0x104,component,band);
        unsigned to=bk_progressive_qbit(0x100,component,band), n=from-to;
        int v=base[i];unsigned m=v<0?-v:v;
        if(n && (i>=4015 || (m>>from)))
            bits(e,((i>=4015?(unsigned)(v>>to):m>>to)&((1u<<n)-1)),n);
    }
    finish_bits(e);
    patch_word(e,length_offset+2,(uint16_t)(e->length-start));
}

static int run_pass(void *context, const uint8_t *pixels, size_t pixel_bytes, int format,
                              uint32_t width, uint32_t height, const anykvm_rfx_rect *rects, size_t count,
                              uint32_t frame, int first, int pass, unsigned extra_bits, int16_t *cache,
                              size_t cache_count, const uint8_t **output, size_t *output_bytes, char *message,
                              size_t capacity, int tiles_only, int append_output) {
    rfx_encoder *e = context;
    int grayscale=(format&ANYKVM_RFX_GRAYSCALE)!=0;
    format&=~ANYKVM_RFX_GRAYSCALE;
    if (!e || (pass != ANYKVM_RFX_UPGRADE && !pixels) || !rects || !output || !output_bytes || count == 0 || count > ANYKVM_RFX_MAX_TILES ||
        width == 0 || height == 0 || width > 8192 || height > 8192 ||
        (format < ANYKVM_RFX_BGRA || format > ANYKVM_RFX_ICT8_TRANSPOSED || format == 3) ||
        (grayscale && format==ANYKVM_RFX_NV12) ||
        (format >= ANYKVM_RFX_ICT && (width != 64 || height != 64 || count != 1))) {
        snprintf(message, capacity, "invalid frame or batch"); return 0;
    }
    size_t expected = (format == ANYKVM_RFX_ICT8_PLANES || format == ANYKVM_RFX_ICT8_TRANSPOSED) ? sizeof(bk_ict8_planes) : format == ANYKVM_RFX_ICT ? 24576 : format == ANYKVM_RFX_BGRA ? (size_t)width * height * 4 :
        (size_t)width * height + 2 * (size_t)((width + 1) / 2) * ((height + 1) / 2);
    if (pass != ANYKVM_RFX_UPGRADE && pixel_bytes != expected) {
        snprintf(message, capacity, "invalid pixel buffer"); return 0;
    }
    size_t required_cache = (size_t)((width + 63) / 64) * ((height + 63) / 64) * 3 * 4096;
    if (pass < ANYKVM_RFX_SIMPLE || pass > ANYKVM_RFX_UPGRADE ||
        (pass != ANYKVM_RFX_SIMPLE && (!cache || cache_count != required_cache ||
          ((extra_bits < 1 || extra_bits > 4) && !bk_progressive_valid(extra_bits,pass==ANYKVM_RFX_UPGRADE))))) {
        snprintf(message, capacity, "invalid progressive pass or coefficient cache"); return 0;
    }
    uint16_t tile_count = 0;
    for (size_t i = 0; i < count; ++i) {
        const anykvm_rfx_rect *r = &rects[i];
        if (!r->width || !r->height || r->width > 128 || r->height > 128 || r->x % 64 || r->y % 64 ||
            (uint32_t)r->x + r->width > width || (uint32_t)r->y + r->height > height) {
            snprintf(message, capacity, "invalid dirty rectangle"); return 0;
        }
        tile_count += (uint16_t)(((r->width + 63) / 64) * ((r->height + 63) / 64));
    }
    if (tile_count > ANYKVM_RFX_MAX_TILES) {
        snprintf(message, capacity, "batch exceeds eight tiles"); return 0;
    }
    if (!append_output) { e->length = 0; e->failed = 0; }
    size_t packet_start = e->length;
    size_t region = 0;
    if (!tiles_only) {
        if (first) {
            block(e, 0xccc0, 12); dword(e, 0xcaccacca); word(e, 0x100);
            block(e, 0xccc3, 10); byte(e, 0); word(e, 64); byte(e, pass != ANYKVM_RFX_SIMPLE);
        }
        // One WIRETOSURFACE_2 payload has one frame and region. A decoder may
        // reject concatenated frames or retain only the last clipping list.
        block(e, 0xccc1, 12); dword(e, frame); word(e, 1);
        region = e->length;
        block(e, 0xccc4, 0);
        byte(e, 64); word(e, (uint16_t)count); byte(e, 1); byte(e, pass == ANYKVM_RFX_FIRST || bk_progressive_official(extra_bits)); byte(e, pass != ANYKVM_RFX_SIMPLE);
        word(e, tile_count); dword(e, 0);
        for (size_t i = 0; i < count; ++i) {
            const anykvm_rfx_rect *r = &rects[i];
            word(e, r->x); word(e, r->y); word(e, r->width); word(e, r->height);
        }
        for (unsigned q = 0; q < 5; ++q) byte(e, (uint8_t)(e->quantization | (e->quantization << 4)));
        if (bk_progressive_official(extra_bits)) {
            byte(e,bk_progressive_pass_quality(extra_bits));
            for(unsigned c=0;c<3;++c) for(unsigned b=0;b<10;b+=2)
                byte(e,(uint8_t)(bk_progressive_qbit(extra_bits,c,b)|(bk_progressive_qbit(extra_bits,c,b+1)<<4)));
        } else if (pass == ANYKVM_RFX_FIRST) {
            byte(e, 50);
            // Keep LL3 (first low nibble of each component table) at full precision.
            for (unsigned q = 0; q < 15; ++q)
                byte(e, (uint8_t)((extra_bits << 4) | (q % 5 ? extra_bits : 0)));
        }
    }
    size_t tiles = e->length;
    for (size_t i = 0; i < count && !e->failed; ++i) {
        const anykvm_rfx_rect *r = &rects[i];
        for (unsigned y = r->y; y < (unsigned)r->y + r->height && !e->failed; y += 64) {
            for (unsigned x = r->x; x < (unsigned)r->x + r->width && !e->failed; x += 64) {
                if (pass != ANYKVM_RFX_UPGRADE) {
                    if (format == ANYKVM_RFX_ICT8_PLANES || format == ANYKVM_RFX_ICT8_TRANSPOSED) {
                        const bk_ict8_planes *input=(const bk_ict8_planes*)pixels;
                        if(input->rows!=1&&input->rows!=2&&input->rows!=16) {snprintf(message,capacity,"invalid MRT8 rows");return 0;}
                        unsigned row_bytes=4096/input->rows;
                        for(unsigned c=0;c<(grayscale?1u:3u);c++) {
                            if(!input->plane[c]||input->pitch[c]<row_bytes) {snprintf(message,capacity,"invalid MRT8 plane");return 0;}
                            if(format==ANYKVM_RFX_ICT8_PLANES) for(unsigned row=0;row<input->rows;row++) {
                                const uint8_t *src=input->plane[c]+(size_t)row*input->pitch[c];
                                int16_t *dst=e->planes[c]+row*row_bytes;
                                for(unsigned x=0;x<row_bytes;x++)dst[x]=(int16_t)((int)src[x]*32-4096);
                            }
                        }
                    }
                    else if (format == ANYKVM_RFX_ICT) memcpy(e->planes,pixels,grayscale?sizeof(e->planes[0]):sizeof(e->planes));
                    else if (format == ANYKVM_RFX_NV12) ict_nv12(e, pixels, width, height, x, y);
                    else if (grayscale) {
                        // Audited equal RGB channels have exact Y=32*gray-4096
                        // and zero chroma. Only luma enters the transform.
                        for(unsigned yy=0;yy<64;yy++) {
                            const uint8_t *row=pixels+(size_t)(y+yy<height?y+yy:height-1)*width*4;
                            for(unsigned xx=0;xx<64;xx++)e->planes[0][yy*64+xx]=(int16_t)((int)row[(x+xx<width?x+xx:width-1)*4]*32-4096);
                        }
                    }
                    else ict(e, pixels, width, height, x, y);
                }
                size_t cache_offset = ((size_t)(y / 64) * ((width + 63) / 64) + x / 64) * 3 * 4096;
                size_t tile = e->length;
                block(e, pass == ANYKVM_RFX_SIMPLE ? 0xccc5 : pass == ANYKVM_RFX_FIRST ? 0xccc6 : 0xccc7, 0);
                byte(e, 0); byte(e, 0); byte(e, 0);
                word(e, (uint16_t)(x / 64)); word(e, (uint16_t)(y / 64));
                if (pass != ANYKVM_RFX_UPGRADE) byte(e, 0); // Original tile flags.
                if (pass != ANYKVM_RFX_SIMPLE) byte(e, pass == ANYKVM_RFX_UPGRADE && !bk_progressive_official(extra_bits) ? 255 : 0);
                for (unsigned c = 0; c < (pass == ANYKVM_RFX_UPGRADE ? 6u : 4u); ++c) word(e, 0);
                for (unsigned c = 0; c < 3 && !e->failed; ++c) {
                    if (pass == ANYKVM_RFX_UPGRADE) {
                        if(extra_bits == 0x105) upgrade_component_50(e,cache+cache_offset+c*4096,c,tile+14+4*c);
                        else if(extra_bits == 0x103) upgrade_component_direct(e,cache+cache_offset+c*4096,extra_bits,c,tile+14+4*c);
                        else if(bk_progressive_official(extra_bits)) upgrade_component_profile(e,cache+cache_offset+c*4096,extra_bits,c,tile+14+4*c);
                        else upgrade_component(e, cache + cache_offset + c * 4096, extra_bits, tile + 14 + 4 * c);
                        continue;
                    }
                    if (grayscale && c) {
                        // The exact GPU audit proves both chroma planes are zero.
                        // No transform or scratch initialization is needed.
                        // Retained FIRST coefficients must still replace old color.
                        if(pass==ANYKVM_RFX_FIRST)
                            memset(cache+cache_offset+c*4096,0,4096*sizeof(*cache));
                    } else {
                        if (pass == ANYKVM_RFX_FIRST) {
                            if(format==ANYKVM_RFX_ICT8_TRANSPOSED)
                                dwt_mrt8(e,(const bk_ict8_planes*)pixels,c,1,cache+cache_offset+c*4096,extra_bits);
                            else
#if defined(ANYKVM_RFX_AVX2)
                            if (RFX_SIMD(e) == ANYKVM_RFX_SIMD_AVX512)
                                bk_rfx_dwt_reduce_avx512(e->planes[c], &e->vertical, e->bands, e->coeffs, e->quantization, 1);
                            else if (RFX_SIMD(e) == ANYKVM_RFX_SIMD_AVX2)
                                bk_rfx_dwt_reduce_prepared_avx2(e->planes[c], &e->vertical, e->bands, e->coeffs,
                                    e->quantization, 1, cache + cache_offset + c * 4096, extra_bits, c);
                            else
#endif
                                dwt_reduce(e->planes[c], &e->vertical, e->bands, e->coeffs, e->quantization, RFX_SIMD(e));
                        } else if(format==ANYKVM_RFX_ICT8_TRANSPOSED)
                            dwt_mrt8(e,(const bk_ict8_planes*)pixels,c,0,NULL,0);
                        else dwt(e, e->planes[c]);
                        if (pass == ANYKVM_RFX_FIRST && RFX_SIMD(e) != ANYKVM_RFX_SIMD_AVX2) {
                            prepare_first(e, cache + cache_offset + c * 4096, extra_bits, c);
                        }
                    }
                    size_t component = e->length;
                    if(grayscale && c)rlgr_zero(e);else rlgr(e);
                    size_t length = e->length - component;
                    if (length > UINT16_MAX) e->failed = 1;
                    if (!e->failed)
                        patch_word(e, tile + (pass == ANYKVM_RFX_FIRST ? 15 : 14) + 2 * c, (uint16_t)length);
                }
                if (!e->failed)
                    patch_dword(e, tile + 2, (uint32_t)(e->length - tile));
            }
        }
    }
    if (!e->failed && !tiles_only) {
        patch_dword(e, region + 2, (uint32_t)(e->length - region));
        patch_dword(e, region + 14, (uint32_t)(e->length - tiles));
        block(e, 0xccc2, 6);
    }
    if (e->failed || e->length - packet_start > MAX_OUTPUT) {
        snprintf(message, capacity, "allocation failed or batch exceeds 256 KiB");
        return 0;
    }
    *output = e->output + packet_start;
    *output_bytes = e->length - packet_start;
    return 1;
}

#if (defined(ANYKVM_RFX_AVX2) || defined(RFX_NEON)) && !defined(ANYKVM_RFX_CORE_VARIANT)
typedef struct {
    __typeof__(bk_rfx_run_pass) *pass;
    __typeof__(bk_rfx_run_tiles) *tiles;
    __typeof__(bk_rfx_run_packets) *packets;
} rfx_core;
#define RFX_CORE(suffix) {bk_rfx_run_pass_##suffix, bk_rfx_run_tiles_##suffix, bk_rfx_run_packets_##suffix}
static const rfx_core rfx_cores[] = {
#if defined(ANYKVM_RFX_AVX2)
    [ANYKVM_RFX_SIMD_BASELINE] = RFX_CORE(ssse3),
    [ANYKVM_RFX_SIMD_SSSE3] = RFX_CORE(ssse3),
    [ANYKVM_RFX_SIMD_SSE41] = RFX_CORE(ssse3),
    [ANYKVM_RFX_SIMD_AVX] = RFX_CORE(sse42),
    [ANYKVM_RFX_SIMD_AVX2] = RFX_CORE(avx2),
    [ANYKVM_RFX_SIMD_AVX512] = RFX_CORE(avx512),
#else
    [ANYKVM_RFX_SIMD_BASELINE] = RFX_CORE(neon),
#endif
};
#undef RFX_CORE
static const rfx_core *selected_core(void *context) {
    const rfx_encoder *e = context;
    if (!e || e->simd <= 0 || (unsigned)e->simd >= sizeof(rfx_cores) / sizeof(*rfx_cores)) return NULL;
    return &rfx_cores[e->simd];
}
#endif

int bk_rfx_run_pass(void *context, const uint8_t *pixels, size_t pixel_bytes, int format, uint32_t width,
                    uint32_t height, const anykvm_rfx_rect *rects, size_t count, uint32_t frame, int first,
                    int pass, unsigned extra_bits, int16_t *cache, size_t cache_count, const uint8_t **output,
                    size_t *output_bytes, char *message, size_t capacity) {
#if (defined(ANYKVM_RFX_AVX2) || defined(RFX_NEON)) && !defined(ANYKVM_RFX_CORE_VARIANT)
    const rfx_core *core = selected_core(context);
    if (core) return core->pass(context, pixels, pixel_bytes, format, width, height, rects, count, frame,
                               first, pass, extra_bits, cache, cache_count, output, output_bytes, message, capacity);
#endif

    return run_pass(context, pixels, pixel_bytes, format, width, height, rects, count, frame, first, pass,
                    extra_bits, cache, cache_count, output, output_bytes, message, capacity, 0, 0);
}

int bk_rfx_run_tiles(void *context, const uint8_t *pixels, size_t pixel_bytes, int format, uint32_t width,
                     uint32_t height, const anykvm_rfx_rect *rects, size_t count, int pass,
                     unsigned extra_bits, int16_t *cache, size_t cache_count, const uint8_t **output,
                     size_t *output_bytes, char *message, size_t capacity) {
#if (defined(ANYKVM_RFX_AVX2) || defined(RFX_NEON)) && !defined(ANYKVM_RFX_CORE_VARIANT)
    const rfx_core *core = selected_core(context);
    if (core) return core->tiles(context, pixels, pixel_bytes, format, width, height, rects, count,
                                pass, extra_bits, cache, cache_count, output, output_bytes, message, capacity);
#endif

    return run_pass(context, pixels, pixel_bytes, format, width, height, rects, count, 0, 0, pass, extra_bits,
                    cache, cache_count, output, output_bytes, message, capacity, 1, 0);
}

/* Keep a worker in native code across consecutive packets. Packet lengths let
 * Go copy the contiguous result once and retain each original wire boundary. */
int bk_rfx_run_packets(void *context, const uint8_t *pixels, size_t pixel_bytes, int format,
               uint32_t width, uint32_t height, const anykvm_rfx_rect *rects, size_t count,
               const size_t *ends, size_t packet_count, uint32_t frame, int first, int pass,
               unsigned extra_bits, int16_t *cache, size_t cache_count,
               const uint8_t **output, size_t *output_bytes, size_t *lengths,
               char *message, size_t capacity) {
#if (defined(ANYKVM_RFX_AVX2) || defined(RFX_NEON)) && !defined(ANYKVM_RFX_CORE_VARIANT)
    const rfx_core *core = selected_core(context);
    if (core) return core->packets(context, pixels, pixel_bytes, format, width, height, rects, count, ends,
                                  packet_count, frame, first, pass, extra_bits, cache, cache_count,
                                  output, output_bytes, lengths, message, capacity);
#endif

    rfx_encoder *e = context;
    if (!e || !rects || !ends || !lengths || !output || !output_bytes ||
        packet_count == 0 || packet_count > ANYKVM_RFX_MAX_PACKETS) {
        snprintf(message, capacity, "invalid packet group"); return 0;
    }
    size_t start = 0;
    for (size_t i = 0; i < packet_count; ++i) {
        if (ends[i] <= start || ends[i] - start > ANYKVM_RFX_MAX_TILES || ends[i] > count) {
            snprintf(message, capacity, "invalid packet boundary"); return 0;
        }
        start = ends[i];
    }
    if (start != count) { snprintf(message, capacity, "incomplete packet group"); return 0; }
    e->length = 0; e->failed = 0;
    e->output_limit = packet_count * MAX_OUTPUT;
    start = 0;
    int ok = 1;
    for (size_t i = 0; i < packet_count && ok; ++i) {
        ok = run_pass(e, pixels, pixel_bytes, format, width, height, rects + start,
            ends[i] - start, frame, first && i == 0, pass, extra_bits, cache,
            cache_count, output, &lengths[i], message, capacity, 0, 1);
        start = ends[i];
    }
    e->output_limit = 0;
    if (ok) { *output = e->output; *output_bytes = e->length; }
    return ok;
}

int bk_rfx_run_format(void *context, const uint8_t *pixels, size_t pixel_bytes, int format,
               uint32_t width, uint32_t height, const anykvm_rfx_rect *rects,
               size_t count, uint32_t frame, int first, const uint8_t **output,
               size_t *output_bytes, char *message, size_t capacity) {
    return bk_rfx_run_pass(context, pixels, pixel_bytes, format, width, height, rects,
        count, frame, first, ANYKVM_RFX_SIMPLE, 0, NULL, 0, output, output_bytes, message, capacity);
}

int bk_rfx_run(void *context, const uint8_t *pixels, size_t pixel_bytes,
               uint32_t width, uint32_t height, const anykvm_rfx_rect *rects,
               size_t count, uint32_t frame, int first, const uint8_t **output,
               size_t *output_bytes, char *message, size_t capacity) {
    return bk_rfx_run_format(context, pixels, pixel_bytes, ANYKVM_RFX_BGRA, width, height,
        rects, count, frame, first, output, output_bytes, message, capacity);
}

#if !defined(ANYKVM_RFX_CORE_VARIANT)
int bk_rfx_simd(void *context) { return ((rfx_encoder *)context)->simd; }
void bk_rfx_exchange_output(void *context, uint8_t **data, size_t *capacity) {
    rfx_encoder *e = context;
    uint8_t *old_data = e->output;
    size_t old_capacity = e->capacity;
    e->output = *data;
    e->capacity = *capacity;
    e->length = 0;
    *data = old_data;
    *capacity = old_capacity;
}
#endif
