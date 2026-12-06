/* Standalone ASan/UBSan and full-int16 SIMD differential fixture. */
#include "../source_remotefx_decode.c"
#include <stdio.h>
#include <stdlib.h>
static uint32_t state=7351;
static uint32_t next(void) { state=state*1664525u+1013904223u; return state; }
int main(void) {
    unsigned tiers=supported_tiers()|1u;
    uint8_t encoded[8192],quant[5],expected[64*4],actual[64*4];
    int16_t input[4096],reference[3][4096],candidate[3][4096];
    for (unsigned trial=0;trial<512;trial++) {
        for (unsigned i=0;i<sizeof(encoded);i++) encoded[i]=(uint8_t)(next()>>24);
        for (unsigned c=0;c<3;c++) {
            for (unsigned i=0;i<4096;i++) input[i]=(int16_t)(next()>>16);
            for (unsigned i=0;i<5;i++) quant[i]=(uint8_t)((1+next()%15)|((1+next()%15)<<4));
            memcpy(reference[c],input,sizeof(input));
            bk_fx_transform_scalar(reference[c],quant);
            for (int tier=0;tier<8;tier++) if (tiers&(1u<<tier)) {
                memcpy(candidate[c],input,sizeof(input));
                fx_kernels[tier].transform(candidate[c],quant);
                if (memcmp(reference[c],candidate[c],sizeof(input))) { fprintf(stderr,"transform mismatch tier%d trial%u\n",tier,trial); return 1; }
            }
            /* Every byte alignment and short reservoir tail, RLGR1/RLGR3. */
            if (!fx_entropy(encoded+trial%8,trial%sizeof(encoded),trial%2?1:4,input)) memset(input,0,sizeof(input));
        }
        for (unsigned n=1;n<=64;n++) {
            bk_fx_paint_scalar(expected,reference[0],reference[1],reference[2],n);
            for (int tier=0;tier<8;tier++) if (tiers&(1u<<tier)) {
                fx_kernels[tier].paint(actual,reference[0],reference[1],reference[2],n);
                if (memcmp(expected,actual,n*4)) {fprintf(stderr,"paint mismatch tier%d trial%u count%u\n",tier,trial,n);return 1;}
            }
        }
        for (size_t size=0;size<sizeof(encoded);size+=127)
            (void)bk_fx_decode(0,encoded,size,actual,sizeof(actual),1,1);
    }
    printf("512 full-int16 transform cases, all paint lengths, RLGR tails and bounded parser fuzz passed; tiers=%#x\n",tiers);
    return 0;
}
