#ifndef BK_NVENC_GOP_H
#define BK_NVENC_GOP_H

#include "third_party/nvenc/nvEncodeAPI.h"

static inline uint32_t bk_nvenc_gop_length(int num, int den, int low_latency) {
    // Periodic full IDRs compete with a one-frame CBR/VBV budget. Streaming
    // requests recovery explicitly; ordinary encoding keeps its finite GOP.
    return low_latency ? NVENC_INFINITE_GOPLENGTH
                       : (uint32_t)(((uint64_t)num * 2 + den - 1) / den);
}

#endif
