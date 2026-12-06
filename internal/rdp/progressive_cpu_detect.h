#ifndef ANYKVM_RFX_CPU_DETECT_H
#define ANYKVM_RFX_CPU_DETECT_H
#include "progressive_cpu_features.h"
#if (defined(__x86_64__) || defined(_M_X64)) && (defined(__GNUC__) || defined(__clang__))
#include <cpuid.h>
#if defined(__APPLE__)
#include <sys/sysctl.h>
#include <stdio.h>
#endif
static unsigned supported_tiers(void) {
    unsigned a, b, c, d, leaf1 = 0, leaf7 = 0;
    uint64_t xcr0 = 0;
    if (__get_cpuid(1, &a, &b, &c, &d)) leaf1 = c;
    if (__get_cpuid_count(7, 0, &a, &b, &c, &d)) leaf7 = b;
    const unsigned avx = (1u << 26) | (1u << 27) | (1u << 28);
    if ((leaf1 & avx) == avx) {
        uint32_t lower, upper;
        __asm__ volatile("xgetbv" : "=a"(lower), "=d"(upper) : "c"(0));
        xcr0 = ((uint64_t)upper << 32) | lower;
    }
    int zmm = (xcr0 & 0xe6) == 0xe6;
#if defined(__APPLE__)
    // Darwin enables ZMM state lazily; preserve the encoder's kernel gate.
    int enabled = 0; size_t size = sizeof(enabled);
    char release[128]; size_t length = sizeof(release);
    unsigned major = 0, minor = 0;
    zmm = !sysctlbyname("hw.optional.avx512f", &enabled, &size, NULL, 0) && enabled &&
          !sysctlbyname("kern.osrelease", release, &length, NULL, 0);
    release[sizeof(release) - 1] = 0;
    if (zmm) zmm = sscanf(release, "%u.%u", &major, &minor) == 2 &&
                   (major > 21 || (major == 21 && minor >= 3));
#endif
    return bk_rfx_cpu_tiers(leaf1, leaf7, xcr0, zmm);
}
#elif defined(__aarch64__) || defined(_M_ARM64)
static unsigned supported_tiers(void) { return 1u << ANYKVM_RFX_SIMD_BASELINE; }
#else
static unsigned supported_tiers(void) { return 0; }
#endif
#endif
