/* Exercise mixed significance masks, subband tails and packed raw words. */
#include "../progressive_native.c"
#include "../progressive_avx2.c"
#include "../progressive_avx512.c"
#ifdef _WIN32
#include <fcntl.h>
#include <io.h>
#endif

int main(void) {
#ifdef _WIN32
    // Coefficients and entropy payloads are binary; text-mode pipes translate
    // CR/LF and treat 0x1a as EOF on the Windows CRT.
    if (_setmode(_fileno(stdin), _O_BINARY) == -1 ||
        _setmode(_fileno(stdout), _O_BINARY) == -1) return 6;
#endif
    char error[256];
    rfx_encoder *e = bk_rfx_open(error,sizeof(error));
    if (!e) return 1;
    uint32_t request[3];
    int16_t base[4096];
    while (fread(request,sizeof(request),1,stdin) == 1) {
        if (!bk_rfx_set_simd(e,(int)request[0]) || request[1] < 0x101 ||
            request[1] > 0x103 || request[2] > 2) return 2;
        if (fread(base,sizeof(base),1,stdin) != 1) return 3;
        e->length = e->pending = e->used = e->failed = 0;
        dword(e,0);
        if (request[1] == 0x103) upgrade_component_direct(e,base,request[1],request[2],0);
        else upgrade_component_profile(e,base,request[1],request[2],0);
        if (e->failed || fwrite(e->output,e->length,1,stdout) != 1) return 4;
    }
    bk_rfx_close(e);
    return feof(stdin) ? 0 : 5;
}
