#include "../nvenc_gop.h"
#include <assert.h>
#include <stdio.h>

int main(void) {
    const struct { int num, den; uint32_t ordinary; } rates[] = {
        {24, 1, 48}, {30, 1, 60}, {60, 1, 120}, {240, 1, 480},
        {30000, 1001, 60}, {60000, 1001, 120}, {24000, 1001, 48},
    };
    for (size_t i = 0; i < sizeof(rates) / sizeof(rates[0]); ++i) {
        assert(bk_nvenc_gop_length(rates[i].num, rates[i].den, 1) == NVENC_INFINITE_GOPLENGTH);
        assert(bk_nvenc_gop_length(rates[i].num, rates[i].den, 0) == rates[i].ordinary);
    }
    puts("NVENC low-latency infinite GOP and ordinary rational-rate GOP policy passed");
    return 0;
}
