#ifndef ANYKVM_RFX_CPU_FEATURES_H
#define ANYKVM_RFX_CPU_FEATURES_H
#include "progressive_native.h"
/* Pure classifier: callers guard XGETBV and supply the OS ZMM-state decision. */
static inline unsigned bk_rfx_cpu_tiers(unsigned leaf1, unsigned leaf7,
                                         uint64_t xcr0, int avx512_os) {
    const unsigned ssse3 = (1u << 0) | (1u << 9);
    const unsigned sse4 = ssse3 | (1u << 19) | (1u << 20) | (1u << 23);
    const unsigned avx = (1u << 26) | (1u << 27) | (1u << 28);
    if ((leaf1 & ssse3) != ssse3) return 0;
    unsigned tiers = 1u << ANYKVM_RFX_SIMD_SSSE3;
    if ((leaf1 & (sse4 | avx)) != (sse4 | avx) || (xcr0 & 6) != 6) return tiers;
    tiers |= 1u << ANYKVM_RFX_SIMD_AVX;
    if (!(leaf7 & (1u << 5))) return tiers;
    tiers |= 1u << ANYKVM_RFX_SIMD_AVX2;
    if ((leaf7 & ((1u << 16) | (1u << 30))) == ((1u << 16) | (1u << 30)) && avx512_os)
        tiers |= 1u << ANYKVM_RFX_SIMD_AVX512;
    return tiers;
}
#endif
