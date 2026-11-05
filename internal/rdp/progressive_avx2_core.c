//go:build cgo

#if defined(__x86_64__) || defined(_M_X64)
#define ANYKVM_RFX_CORE_SIMD 2
#define ANYKVM_RFX_CORE_SUFFIX _avx2
#define ANYKVM_RFX_CORE_TARGET "avx2,popcnt"
#include "progressive_core.h"
#endif
