//go:build cgo

#if defined(__aarch64__) || defined(_M_ARM64)
#define FX_SUFFIX neon
#define FX_WIDTH 4
#define FX_NEON 1
#include "source_remotefx_kernel.h"
#endif
