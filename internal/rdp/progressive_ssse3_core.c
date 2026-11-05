//go:build cgo

#if defined(__x86_64__) || defined(_M_X64)
#define ANYKVM_RFX_CORE_SIMD 4
// Keep the small-target UPGRADE frame independent of FIRST/packet state.
#define ANYKVM_RFX_CORE_UPGRADE_NOINLINE 1
#define ANYKVM_RFX_CORE_SUFFIX _ssse3
#define ANYKVM_RFX_CORE_TARGET "sse3,ssse3"
#include "progressive_core.h"
#endif
