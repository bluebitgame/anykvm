//go:build cgo

#if defined(__x86_64__) || defined(_M_X64)
#define FX_SUFFIX avx
#define FX_WIDTH 4
#define FX_TARGET "sse4.2,avx,popcnt"
#define FX_SSE4 1
#include "source_remotefx_kernel.h"
#endif
