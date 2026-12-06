/* Browser entropy stage shares the native decoder's independently written
 * bounded RLGR implementation. All wavelet reconstruction stays on the GPU. */
#define FX_FREESTANDING 1
#include "../source_remotefx_entropy.h"
#ifdef FX_WASM_SIMD
#include <wasm_simd128.h>
#endif

static uint8_t input[200000];
static int16_t planes[3][4096], packed[4096*4];
static int32_t shifts[10*4];
void *memset(void *dst,int value,size_t n){uint8_t *p=dst;size_t i=0;
#ifdef FX_WASM_SIMD
    v128_t v=wasm_i8x16_splat((int8_t)value);for(;i+16<=n;i+=16)wasm_v128_store(p+i,v);
#endif
    for(;i<n;i++)p[i]=(uint8_t)value;return dst;}
void *memcpy(void *dst,const void *src,size_t n){uint8_t *d=dst;const uint8_t *s=src;for(size_t i=0;i<n;i++)d[i]=s[i];return dst;}
uint32_t fx_input(void){return (uint32_t)(uintptr_t)input;}
uint32_t fx_output(void){return (uint32_t)(uintptr_t)packed;}
uint32_t fx_shifts(void){return (uint32_t)(uintptr_t)shifts;}
static unsigned u16(const uint8_t *p){return p[0]|((unsigned)p[1]<<8);}

#ifdef FX_WASM_SIMD
static void differential(int16_t *p){
#ifdef FX_WASM_SIMD
    v128_t zero=wasm_i32x4_splat(0);int carry=0;
    for(unsigned i=4032;i<4096;i+=8){v128_t v=wasm_v128_load(p+i);
        v=wasm_i16x8_add(v,wasm_i16x8_shuffle(zero,v,0,8,9,10,11,12,13,14));
        v=wasm_i16x8_add(v,wasm_i16x8_shuffle(zero,v,0,1,8,9,10,11,12,13));
        v=wasm_i16x8_add(v,wasm_i16x8_shuffle(zero,v,0,1,2,3,8,9,10,11));
        v=wasm_i16x8_add(v,wasm_i16x8_splat(carry));wasm_v128_store(p+i,v);carry=wasm_i16x8_extract_lane(v,7);}
#else
    for(unsigned i=4033;i<4096;i++)p[i]=(int16_t)((int32_t)p[i]+p[i-1]);
#endif
}
static void pack(int16_t *out){
#ifdef FX_WASM_SIMD
    const v128_t zero=wasm_i32x4_splat(0);
    for(unsigned i=0;i<4096;i+=8){const v128_t y=wasm_v128_load(planes[0]+i),cb=wasm_v128_load(planes[1]+i),cr=wasm_v128_load(planes[2]+i);
        const v128_t a=wasm_i16x8_shuffle(y,cb,0,8,1,9,2,10,3,11),b=wasm_i16x8_shuffle(y,cb,4,12,5,13,6,14,7,15);
        const v128_t c=wasm_i16x8_shuffle(cr,zero,0,8,1,8,2,8,3,8),d=wasm_i16x8_shuffle(cr,zero,4,8,5,8,6,8,7,8);
        wasm_v128_store(out+4*i,wasm_i16x8_shuffle(a,c,0,1,8,9,2,3,10,11));
        wasm_v128_store(out+4*i+8,wasm_i16x8_shuffle(a,c,4,5,12,13,6,7,14,15));
        wasm_v128_store(out+4*i+16,wasm_i16x8_shuffle(b,d,0,1,8,9,2,3,10,11));
        wasm_v128_store(out+4*i+24,wasm_i16x8_shuffle(b,d,4,5,12,13,6,7,14,15));}
#else
    for(unsigned i=0;i<4096;i++){out[4*i]=planes[0][i];out[4*i+1]=planes[1][i];out[4*i+2]=planes[2][i];out[4*i+3]=0;}
#endif
}
#endif

/* input = one complete classic tile followed by its quantization tables. */
int fx_tile(unsigned bytes,unsigned tables,int mode){
    if(bytes<19||bytes>196624||tables>1275||bytes+tables>sizeof(input)||(mode!=1&&mode!=4))return 0;
    const unsigned order[10]={8,7,9,5,4,6,2,1,3,0};
    unsigned offset=19;
    for(unsigned c=0;c<3;c++){
        unsigned n=u16(input+13+2*c),index=5u*input[6+c];
        if(n>bytes-offset||index+5>tables)return 0;
        const uint8_t *q=input+bytes+index;
        for(unsigned k=0;k<5;k++)if(!(q[k]&15)||!(q[k]>>4))return 0;
        if(!fx_entropy(input+offset,n,mode,planes[c]))return 0;
#ifdef FX_WASM_SIMD
        differential(planes[c]);
#else
        for(unsigned i=4033;i<4096;i++)planes[c][i]=(int16_t)((int32_t)planes[c][i]+planes[c][i-1]);
        for(unsigned i=0;i<4096;i++)packed[4*i+c]=planes[c][i];
#endif
        for(unsigned i=0;i<10;i++)shifts[4*i+c]=((q[order[i]/2]>>(4*(order[i]%2)))&15)-1;
        offset+=n;
    }
#ifdef FX_WASM_SIMD
    pack(packed);
#endif
    return offset==bytes;
}
