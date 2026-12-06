#ifndef ANYKVM_RDP_PROGRESSIVE_SIMD_H
#define ANYKVM_RDP_PROGRESSIVE_SIMD_H

#include "progressive_native.h"
#include <stddef.h>
#include <stdint.h>

#define ANYKVM_RFX_DWT_INT16 1
#define ANYKVM_RFX_ICT_INT16 1
/* The 64x64 first vertical plane is bounded by +/-12288. Later planes need
 * int32, but contain at most 33x33 values. Reuse the same 8 KiB allocation. */
typedef union {
    int16_t narrow[4096];
    int32_t wide[2048];
} bk_rfx_dwt_scratch;

/* Keep optional instructions confined to SSSE3, SSE4.1, AVX2 or AVX-512F/BW targets.
 * The ordinary C translation units retain the x86-64/SSE2 baseline. */
#if (defined(__x86_64__) || defined(_M_X64)) && (defined(__GNUC__) || defined(__clang__))
#define ANYKVM_RFX_SSSE3 1
#define ANYKVM_RFX_TARGET_SSSE3 __attribute__((target("ssse3")))
#define ANYKVM_RFX_TARGET_SSE41 __attribute__((target("sse4.1")))
void bk_rfx_ict_ssse3(int16_t planes[3][4096], const uint8_t *pixels,
                     unsigned width, unsigned height, unsigned x, unsigned y);
void bk_rfx_prepare_first_sse41(int32_t *coeffs, int16_t *cache, unsigned quality, unsigned component);

// Four macro-specialized cores share one implementation and a fixed ISA.
#define ANYKVM_RFX_DECLARE_CORE(suffix, features) \
    __typeof__(bk_rfx_run_pass) bk_rfx_run_pass_##suffix __attribute__((target(features))); \
    __typeof__(bk_rfx_run_tiles) bk_rfx_run_tiles_##suffix __attribute__((target(features))); \
    __typeof__(bk_rfx_run_packets) bk_rfx_run_packets_##suffix __attribute__((target(features)));
ANYKVM_RFX_DECLARE_CORE(ssse3, "sse3,ssse3")
ANYKVM_RFX_DECLARE_CORE(sse42, "sse4.2,popcnt")
ANYKVM_RFX_DECLARE_CORE(avx2, "avx2,popcnt")
ANYKVM_RFX_DECLARE_CORE(avx512, "avx2,avx512f,avx512bw,popcnt")
#undef ANYKVM_RFX_DECLARE_CORE

#define ANYKVM_RFX_AVX2 1
#define ANYKVM_RFX_TARGET_AVX2 __attribute__((target("avx2")))
#define ANYKVM_RFX_AVX512 1
#define ANYKVM_RFX_TARGET_AVX512 __attribute__((target("avx2,avx512f,avx512bw")))
size_t bk_rfx_prepare_upgrade_avx2(const int16_t *base, int16_t *srl, uint8_t *counts,
        int16_t *raw, uint32_t *words, size_t *word_count, unsigned stage, unsigned component, int simd);
size_t bk_rfx_prepare_upgrade_direct_avx2(const int16_t *base, int16_t *srl, uint8_t *counts,
        int16_t *raw, uint32_t *words, size_t *word_count, unsigned stage, unsigned component, int simd);
void bk_rfx_prepare_first_avx2(int32_t *coeffs, int16_t *cache, unsigned quality, unsigned component);
size_t bk_rfx_zero_run16_avx2(const int16_t *coeffs, size_t count);
size_t bk_rfx_zero_run_avx2(const int32_t *coeffs, size_t count);
void bk_rfx_ict_avx2(int16_t planes[3][4096], const uint8_t *pixels,
                     unsigned width, unsigned height, unsigned x, unsigned y);
void bk_rfx_ict_nv12_avx2(int16_t planes[3][4096], const uint8_t *pixels,
                     unsigned width, unsigned height, unsigned x, unsigned y);
void bk_rfx_dwt_avx2(const int16_t *input, bk_rfx_dwt_scratch *scratch, int32_t *bands, int32_t *coeffs,
                      unsigned quantization);
void bk_rfx_dwt_reduce_avx2(const int16_t *input, bk_rfx_dwt_scratch *scratch, int32_t *bands, int32_t *coeffs,
                      unsigned quantization, int simd);
void bk_rfx_dwt_reduce_prepared_avx2(const int16_t *input, bk_rfx_dwt_scratch *scratch, int32_t *bands,
                                     int32_t *coeffs, unsigned quantization, int simd, int16_t *cache,
                                     unsigned quality, unsigned component);
void bk_rfx_dwt_avx2_vertical(const int16_t *input,bk_rfx_dwt_scratch *scratch,int32_t *bands,int32_t *coeffs,unsigned quantization);
void bk_rfx_dwt_avx512_vertical(const int16_t *input,bk_rfx_dwt_scratch *scratch,int32_t *bands,int32_t *coeffs,unsigned quantization);
void bk_rfx_dwt_reduce_avx2_vertical(const int16_t *input,bk_rfx_dwt_scratch *scratch,int32_t *bands,int32_t *coeffs,unsigned quantization,int simd);
void bk_rfx_dwt_reduce_avx512_vertical(const int16_t *input,bk_rfx_dwt_scratch *scratch,int32_t *bands,int32_t *coeffs,unsigned quantization,int simd);
void bk_rfx_dwt_reduce_prepared_avx2_vertical(const int16_t *input,bk_rfx_dwt_scratch *scratch,int32_t *bands,int32_t *coeffs,unsigned quantization,int simd,int16_t *cache,unsigned quality,unsigned component);
size_t bk_rfx_prepare_upgrade_avx512(const int16_t *base, int16_t *srl, uint8_t *counts,
        int16_t *raw, uint32_t *words, size_t *word_count, unsigned stage, unsigned component, int simd);
size_t bk_rfx_prepare_upgrade_direct_avx512(const int16_t *base, int16_t *srl, uint8_t *counts,
        int16_t *raw, uint32_t *words, size_t *word_count, unsigned stage, unsigned component, int simd);
void bk_rfx_prepare_first_avx512(int32_t *coeffs, int16_t *cache, unsigned quality, unsigned component);
size_t bk_rfx_zero_run16_avx512(const int16_t *coeffs, size_t count);
size_t bk_rfx_zero_run_avx512(const int32_t *coeffs, size_t count);
void bk_rfx_ict_avx512(int16_t planes[3][4096], const uint8_t *pixels,
                     unsigned width, unsigned height, unsigned x, unsigned y);
void bk_rfx_ict_nv12_avx512(int16_t planes[3][4096], const uint8_t *pixels,
                     unsigned width, unsigned height, unsigned x, unsigned y);
void bk_rfx_dwt_avx512(const int16_t *input, bk_rfx_dwt_scratch *scratch, int32_t *bands, int32_t *coeffs,
                      unsigned quantization);
void bk_rfx_dwt_reduce_avx512(const int16_t *input, bk_rfx_dwt_scratch *scratch, int32_t *bands, int32_t *coeffs,
                      unsigned quantization, int simd);
#endif

#if defined(__aarch64__) || defined(_M_ARM64)
__typeof__(bk_rfx_run_pass) bk_rfx_run_pass_neon;
__typeof__(bk_rfx_run_tiles) bk_rfx_run_tiles_neon;
__typeof__(bk_rfx_run_packets) bk_rfx_run_packets_neon;
#endif

#endif
