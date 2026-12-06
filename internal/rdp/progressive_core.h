/* Instantiate the shared encoder with one fixed ISA, outside the safe dispatcher. */
#include "progressive_simd.h"
#if defined(ANYKVM_RFX_AVX2) || defined(__aarch64__) || defined(_M_ARM64)
#if defined(ANYKVM_RFX_AVX2)
#include <cpuid.h>
#include <immintrin.h>
#endif
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#if defined(__APPLE__)
#include <sys/sysctl.h>
#endif
#define RFX_JOIN_(a,b) a##b
#define RFX_JOIN(a,b) RFX_JOIN_(a,b)
#define RFX_CORE_NAME(name) RFX_JOIN(name,ANYKVM_RFX_CORE_SUFFIX)
#define ANYKVM_RFX_CORE_VARIANT 1
#define dwt_reduce RFX_CORE_NAME(bk_rfx_dwt_reduce_core)
#define dwt_reduce_vertical RFX_JOIN(RFX_CORE_NAME(bk_rfx_dwt_reduce_core),_vertical)
#if defined(ANYKVM_RFX_AVX2)
#define bk_rfx_ict_ssse3 RFX_CORE_NAME(bk_rfx_ict_core)
#if ANYKVM_RFX_CORE_SIMD == 7
#define bk_rfx_prepare_first_sse41 RFX_CORE_NAME(bk_rfx_prepare_first_core)
#undef ANYKVM_RFX_TARGET_SSE41
#define ANYKVM_RFX_TARGET_SSE41 __attribute__((target(ANYKVM_RFX_CORE_TARGET)))
#endif
#undef ANYKVM_RFX_TARGET_SSSE3
#ifndef ANYKVM_RFX_CORE_ICT_TARGET
#define ANYKVM_RFX_CORE_ICT_TARGET ANYKVM_RFX_CORE_TARGET
#endif
#define ANYKVM_RFX_TARGET_SSSE3 __attribute__((target(ANYKVM_RFX_CORE_ICT_TARGET)))
// Keep the ICT helper target separate from the integer/entropy core target.
#include "progressive_sse41.h"
#define RFX_PRAGMA_(x) _Pragma(#x)
#define RFX_PRAGMA(x) RFX_PRAGMA_(x)
#if defined(__clang__)
RFX_PRAGMA(clang attribute push(__attribute__((target(ANYKVM_RFX_CORE_TARGET))), apply_to = function))
#else
#pragma GCC push_options
RFX_PRAGMA(GCC target(ANYKVM_RFX_CORE_TARGET))
#endif
#endif // x86 target attributes
#define bk_rfx_run_pass RFX_CORE_NAME(bk_rfx_run_pass)
#define bk_rfx_run_tiles RFX_CORE_NAME(bk_rfx_run_tiles)
#define bk_rfx_run_packets RFX_CORE_NAME(bk_rfx_run_packets)
#define bk_rfx_run_format RFX_CORE_NAME(bk_rfx_run_format)
#define bk_rfx_run RFX_CORE_NAME(bk_rfx_run)
#include "progressive_native.c"
#if defined(ANYKVM_RFX_AVX2)
#if defined(__clang__)
#pragma clang attribute pop
#else
#pragma GCC pop_options
#endif
#endif // x86 target attributes
#endif
