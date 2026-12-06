/* Ordinary small vectors with an injected limit; no pathological allocation. */
#define BK_RDP_DECODE_WORK_LIMIT 32770u
#include "../source_clearcodec.c"
#include "../source_remotefx_decode.c"
#include <assert.h>
#include <stdio.h>

static void put16(uint8_t *p, unsigned v) { p[0]=(uint8_t)v; p[1]=(uint8_t)(v>>8); }
static void put32(uint8_t *p, unsigned v) { put16(p,v); put16(p+2,v>>16); }
static int calls;
static int tile_sink(void *ctx,const int16_t *planes,unsigned x,unsigned y,
                     unsigned l,unsigned t,unsigned r,unsigned b) {
    (void)ctx;(void)planes;(void)x;(void)y;(void)l;(void)t;(void)r;(void)b;
    calls++; return 1;
}
static size_t fx_wire(uint8_t *wire,unsigned blocks) {
    memset(wire,0,256);
    put16(wire+2,3);wire[4]=0x20;put16(wire+9,64);put16(wire+11,64);
    for(unsigned i=0;i<blocks;i++) {
        uint8_t *b=wire+17+49*i;
        put16(b,0xccc7);put32(b+2,49);put16(b+8,0xcac2);
        put16(b+12,1<<10);b[14]=1;b[15]=64;put16(b+16,1);put32(b+18,22);
        memset(b+22,0x66,5);
        uint8_t *t=b+27;put16(t,0xcac3);put32(t+2,22);
        put16(t+13,1);put16(t+15,1);put16(t+17,1);
        // One zero RLGR byte per plane; the production decoder zero-fills tails.
    }
    put32(wire+13,49*blocks);
    return 17+49*blocks;
}
int main(void) {
    uint8_t wire[256],pixels[64*64*4];
    size_t n=fx_wire(wire,1);
    assert(bk_fx_decode(0,wire,n,pixels,sizeof(pixels),64,64));
    assert(bk_fx_decode_tiles(0,wire,n,64,64,1,(uintptr_t)tile_sink));assert(calls==1);
    // Three individually valid blocks exceed the cumulative budget. Neither
    // the RGB route nor the native sink may expose even the first tile.
    n=fx_wire(wire,3);memset(pixels,0xa5,sizeof(pixels));calls=0;
    assert(!bk_fx_decode(0,wire,n,pixels,sizeof(pixels),64,64));
    for(unsigned i=0;i<sizeof(pixels);i++)assert(pixels[i]==0xa5);
    assert(!bk_fx_decode_tiles(0,wire,n,64,64,1,(uintptr_t)tile_sink));assert(!calls);
    // Region fan-out is charged as well, even when rectangles overlap.
    n=fx_wire(wire,1);memmove(wire+72,wire+17,n-17);memset(wire+17,0,55);
    put16(wire+17,0xccc6);put32(wire+19,55);put16(wire+26,5);
    for(unsigned i=0;i<5;i++){put16(wire+28+8*i+4,64);put16(wire+28+8*i+6,64);}
    n+=55;put32(wire+13,(unsigned)n-17);calls=0;
    assert(!bk_fx_decode_tiles(0,wire,n,64,64,1,(uintptr_t)tile_sink));assert(!calls);

    bk_clear_decoder *d=bk_clear_new();assert(d);
    const uint8_t *out=NULL;
    uint8_t clear[128]={0};
    // Initialization and three ordinary full raw subcodecs fit the budget.
    uint8_t *large=calloc(1,14+3*(13+64*64*3));assert(large);
    put32(large+10,3*(13+64*64*3));
    for(unsigned i=0;i<3;i++) {
        uint8_t *p=large+14+i*(13+64*64*3);
        put16(p+4,64);put16(p+6,64);put32(p+8,64*64*3);
    }
    assert(bk_clear_decode(d,large,14+3*(13+64*64*3),64,64,&out));assert(out);
    // Seven repeated overwrites exceed the remaining pixel work.
    bk_clear_free(d);d=bk_clear_new();
    free(large);large=calloc(1,14+7*(13+64*64*3));assert(large);
    put32(large+10,7*(13+64*64*3));
    for(unsigned i=0;i<7;i++) {
        uint8_t *p=large+14+i*(13+64*64*3);
        put16(p+4,64);put16(p+6,64);put32(p+8,64*64*3);
    }
    out=(const uint8_t *)1;
    assert(!bk_clear_decode(d,large,14+7*(13+64*64*3),64,64,&out));assert(!out);
    free(large);bk_clear_free(d);
    // Repeated bands have their own cumulative charge.
    d=bk_clear_new();put32(clear+6,26);
    for(unsigned i=0;i<2;i++) { uint8_t *p=clear+14+i*13;put16(p+6,51);put16(p+11,0); }
    assert(bk_clear_decode(d,clear,40,1,52,&out));bk_clear_free(d);
    d=bk_clear_new();large=calloc(1,14+210*13);assert(large);put32(large+6,210*13);
    for(unsigned i=0;i<210;i++) { uint8_t *p=large+14+i*13;put16(p+6,51); }
    assert(!bk_clear_decode(d,large,14+210*13,1,52,&out));assert(!out);
    free(large);bk_clear_free(d);
    puts("ClearCodec and RemoteFX injected work budgets: PASS");
    return 0;
}
