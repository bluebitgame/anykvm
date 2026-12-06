#include "binary_stdio.h"
/* Exercise narrowing and FIRST preparation without the transform masking errors. */
#include "../progressive_native.c"

int main(void) {
    if (!binary_stdio()) return 90;
    char error[256];
    rfx_encoder *e = bk_rfx_open(error, sizeof(error));
    if (!e) return 1;
    uint32_t request[3];
    int16_t cache[4096];
    while (fread(request, sizeof(request), 1, stdin) == 1) {
        if (!bk_rfx_set_simd(e, (int)request[0]) || request[2] > 2) return 2;
        if (fread(e->coeffs, sizeof(int32_t), 4096, stdin) != 4096) return 3;
        prepare_first(e, cache, request[1], request[2]);
        if (fwrite(cache, sizeof(int16_t), 4096, stdout) != 4096 ||
            fwrite(e->coeffs, sizeof(int32_t), 4096, stdout) != 4096) return 4;
    }
    bk_rfx_close(e);
    return feof(stdin) ? 0 : 5;
}
