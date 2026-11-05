#include "../progressive_cpu_features.h"
#include <stdio.h>
int main(void) {
    const unsigned ssse3 = (1u<<0)|(1u<<9);
    const unsigned sse4 = ssse3|(1u<<19)|(1u<<20)|(1u<<23);
    const unsigned avx = sse4|(1u<<26)|(1u<<27)|(1u<<28);
    const unsigned zmm = (1u<<5)|(1u<<16)|(1u<<30);
    const unsigned t1 = 1u<<ANYKVM_RFX_SIMD_SSSE3;
    const unsigned t2 = t1|(1u<<ANYKVM_RFX_SIMD_AVX);
    const unsigned t3 = t2|(1u<<ANYKVM_RFX_SIMD_AVX2);
    const unsigned t4 = t3|(1u<<ANYKVM_RFX_SIMD_AVX512);
    const struct { unsigned leaf1, leaf7; uint64_t xcr0; int os; unsigned want; } cases[] = {
        {0,0,0,0,0}, {1u<<0,0,0,0,0}, {1u<<9,0,0,0,0},
        {ssse3,0,0,0,t1}, {sse4,0,0,0,t1},
        {avx,0,0,0,t1}, {avx,0,2,0,t1},
        {avx&~(1u<<27),0,6,0,t1}, {avx&~(1u<<23),0,6,0,t1},
        {avx,0,6,0,t2}, {avx,1u<<5,6,0,t3},
        {avx,zmm,6,0,t3}, {avx,zmm,0xe6,1,t4},
        {avx,zmm,6,1,t4}, /* Darwin lazy ZMM state, validated by the OS probe. */
        {avx,zmm&~(1u<<30),0xe6,1,t3}, {avx,zmm,0xe2,1,t1}
    };
    for (unsigned i=0;i<sizeof(cases)/sizeof(*cases);++i) {
        unsigned got=bk_rfx_cpu_tiers(cases[i].leaf1,cases[i].leaf7,cases[i].xcr0,cases[i].os);
        if(got!=cases[i].want) { fprintf(stderr,"CPU feature case %u: got %x want %x\n",i,got,cases[i].want);return 1; }
    }
    return 0;
}
