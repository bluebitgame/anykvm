//go:build cgo

#if defined(__x86_64__) || defined(_M_X64)
#define FX_SUFFIX ssse3
#define FX_WIDTH 4
#define FX_TARGET "sse3,ssse3"
#include "source_remotefx_kernel.h"
#endif
