//go:build cgo

#if defined(__x86_64__) || defined(_M_X64)
#define FX_SUFFIX avx2
#define FX_WIDTH 8
#define FX_TARGET "avx2,popcnt"
#include "source_remotefx_kernel.h"
#endif
