//go:build cgo

#if defined(__x86_64__) || defined(_M_X64)
#define ANYKVM_RFX_CORE_SIMD 7
#define ANYKVM_RFX_CORE_SUFFIX _sse42
#define ANYKVM_RFX_CORE_TARGET "sse4.2,popcnt"
#define ANYKVM_RFX_CORE_ICT_TARGET "sse4.2,popcnt,avx"
#include "progressive_core.h"
#endif
