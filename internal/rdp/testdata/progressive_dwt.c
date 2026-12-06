#include "binary_stdio.h"
/* Check the narrow vertical plane before quantization can hide rounding errors. */
#include "../progressive_native.c"
#include "../progressive_avx2.c"
#include "../progressive_avx512.c"

int main(void) {
    if (!binary_stdio()) return 90;
    char error[256];
    rfx_encoder *e = bk_rfx_open(error,sizeof(error));
    if (!e) return 1;
    uint32_t request[3];
    int32_t plane[4096];
    while (fread(request,sizeof(request),1,stdin) == 1) {
        unsigned mode = request[0], reduced = request[1], quant = request[2];
        if (reduced > 1 || !bk_rfx_set_simd(e,(int)mode) || !bk_rfx_set_quantization(e,(int)quant)) return 2;
        if (fread(plane,sizeof(int32_t),4096,stdin) != 4096) return 3;
        for (unsigned i = 0; i < 4096; ++i)
            if (plane[i] < -4096 || plane[i] > 4096) return 4;
        for (unsigned i = 0; i < 4096; ++i) e->planes[0][i] = (int16_t)plane[i];
#if defined(ANYKVM_RFX_AVX2)
        if (mode == ANYKVM_RFX_SIMD_AVX512)
            first_vertical32(e->planes[0],e->vertical.narrow,(int)reduced,1);
        else if (mode == ANYKVM_RFX_SIMD_AVX2)
            first_vertical16(e->planes[0],e->vertical.narrow,(int)reduced,1);
        else
#endif
            first_vertical(e->planes[0],e->vertical.narrow,(int)reduced,(int)mode);
        if (fwrite(e->vertical.narrow,sizeof(int16_t),4096,stdout) != 4096) return 5;
        if (reduced) {
#if defined(ANYKVM_RFX_AVX2)
            if (mode == ANYKVM_RFX_SIMD_AVX512)
                bk_rfx_dwt_reduce_avx512(e->planes[0],&e->vertical,e->bands,e->coeffs,quant,1);
            else if (mode == ANYKVM_RFX_SIMD_AVX2)
                bk_rfx_dwt_reduce_avx2(e->planes[0],&e->vertical,e->bands,e->coeffs,quant,1);
            else
#endif
                dwt_reduce(e->planes[0],&e->vertical,e->bands,e->coeffs,quant,(int)mode);
        } else dwt(e,e->planes[0]);
        if (fwrite(e->coeffs,sizeof(int32_t),4096,stdout) != 4096) return 6;
    }
    bk_rfx_close(e);
    return feof(stdin) ? 0 : 7;
}
