//go:build cgo

#if defined(__x86_64__) || defined(_M_X64)
#define FX_SUFFIX avx512
#define FX_WIDTH 16
#define FX_TARGET "avx2,avx512f,avx512bw,popcnt"
#include "source_remotefx_kernel.h"
#endif
