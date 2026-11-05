//go:build cgo

#if defined(__aarch64__) || defined(_M_ARM64)
#define ANYKVM_RFX_CORE_SIMD 1
#define ANYKVM_RFX_CORE_SUFFIX _neon
#include "progressive_core.h"
#endif
