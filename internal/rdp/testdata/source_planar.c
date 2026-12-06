#include "../source_planar.c"
#include <assert.h>
#include <stdio.h>

int main(void) {
    uint8_t out[64];
    const uint8_t rgb[]={0x20,0x11,0x22,0x33,0};
    const uint8_t alpha[]={0,0x44,0x11,0x22,0x33,0};
    assert(bk_planar_decode(rgb,sizeof(rgb),1,1,out,sizeof(out)));
    assert(!memcmp(out,(uint8_t[]){0x33,0x22,0x11,255},4));
    assert(bk_planar_decode(alpha,sizeof(alpha),1,1,out,sizeof(out)));
    assert(!memcmp(out,(uint8_t[]){0x33,0x22,0x11,0x44},4));
    const uint8_t rle[]={0x30,0x20,10,20,0x20,4,3,0x20,30,40,0x20,4,3,0x20,50,60,0x20,4,3};
    assert(bk_planar_decode(rle,sizeof(rle),2,2,out,sizeof(out)));
    assert(!memcmp(out,(uint8_t[]){50,30,10,255,60,40,20,255,52,32,12,255,58,38,18,255},16));
    const uint8_t ycocg[]={0x29,100,10,246,0};
    assert(bk_planar_decode(ycocg,sizeof(ycocg),1,1,out,sizeof(out)));
    assert(!memcmp(out,(uint8_t[]){120,90,100,255},4));
    const uint8_t aycocg[]={0x09,128,100,10,246,0};
    assert(bk_planar_decode(aycocg,sizeof(aycocg),1,1,out,sizeof(out)));
    assert(!memcmp(out,(uint8_t[]){100,90,120,128},4));
    for(size_t n=0;n<sizeof(rle);n++) {
        memset(out,0xa5,sizeof(out));
        assert(!bk_planar_decode(rle,n,2,2,out,sizeof(out)));
        for(size_t i=0;i<sizeof(out);i++)assert(out[i]==0xa5);
    }
    assert(!bk_planar_decode(rgb,sizeof(rgb),8193,1,out,sizeof(out)));
    assert(!bk_planar_decode(rgb,sizeof(rgb),1,1,out,3));
    const uint8_t badRun[]={0x30,0x11};
    assert(!bk_planar_decode(badRun,sizeof(badRun),1,1,out,sizeof(out)));
    const uint8_t reserved[]={0xe0,1,2,3};
    assert(!bk_planar_decode(reserved,sizeof(reserved),1,1,out,sizeof(out)));
    puts("Planar raw/RLE, alpha, color and bounded malformed inputs: PASS");return 0;
}
