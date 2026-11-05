//go:build cgo

#if defined(__x86_64__) || defined(_M_X64)
#define ANYKVM_RFX_CORE_SIMD 3
#define ANYKVM_RFX_CORE_SUFFIX _avx512
#define ANYKVM_RFX_CORE_TARGET "avx2,avx512f,avx512bw,popcnt"
#include "progressive_core.h"
#endif
