/* Intentionally included once by each compile-time ISA translation unit.
 * Like the encoder, keep int16 coefficient storage and widen lifting sums.
 * Narrowing wraps; saturating an intermediate would change malformed/extreme
 * streams and even valid overshooting wavelets relative to the Go fallback. */
#include "source_remotefx_decode.h"
#include <string.h>
#define FX_JOIN_(a,b) a##b
#define FX_JOIN(a,b) FX_JOIN_(a,b)
#define FX_NAME(a) FX_JOIN(a,FX_SUFFIX)
#ifdef FX_TARGET
#define FX_ATTR __attribute__((target(FX_TARGET)))
#else
#define FX_ATTR
#endif

#if FX_WIDTH == 16
#include <immintrin.h>
typedef __m512i fx_vec;
#define FX_ADD _mm512_add_epi32
#define FX_SUB _mm512_sub_epi32
#define FX_MUL _mm512_mullo_epi32
#define FX_SET _mm512_set1_epi32
#define FX_SAR _mm512_srai_epi32
#define FX_SHL _mm512_slli_epi32
#define FX_OR _mm512_or_si512
static inline FX_ATTR fx_vec fx_load(const int16_t *p) { return _mm512_cvtepi16_epi32(_mm256_loadu_si256((const __m256i *)p)); }
static inline FX_ATTR void fx_store(int16_t *p,fx_vec v) { _mm256_storeu_si256((__m256i *)p,_mm512_cvtepi32_epi16(v)); }
static inline FX_ATTR void fx_store_pixels(uint8_t *p,fx_vec v) { _mm512_storeu_si512(p,v); }
static inline FX_ATTR fx_vec fx_clamp(fx_vec v) { return _mm512_min_epi32(_mm512_max_epi32(v,FX_SET(0)),FX_SET(255)); }
static inline FX_ATTR int fx_safe(fx_vec y,fx_vec cb,fx_vec cr) {
    fx_vec lo=FX_SET(-8192),hi=FX_SET(8191);
    return !(_mm512_cmpgt_epi32_mask(lo,y)|_mm512_cmpgt_epi32_mask(y,hi)|
             _mm512_cmpgt_epi32_mask(lo,cb)|_mm512_cmpgt_epi32_mask(cb,hi)|
             _mm512_cmpgt_epi32_mask(lo,cr)|_mm512_cmpgt_epi32_mask(cr,hi));
}
#elif FX_WIDTH == 8
#include <immintrin.h>
typedef __m256i fx_vec;
#define FX_ADD _mm256_add_epi32
#define FX_SUB _mm256_sub_epi32
#define FX_MUL _mm256_mullo_epi32
#define FX_SET _mm256_set1_epi32
#define FX_SAR _mm256_srai_epi32
#define FX_SHL _mm256_slli_epi32
#define FX_OR _mm256_or_si256
static inline FX_ATTR fx_vec fx_load(const int16_t *p) { return _mm256_cvtepi16_epi32(_mm_loadu_si128((const __m128i *)p)); }
static inline FX_ATTR void fx_store(int16_t *p,fx_vec v) {
    v=FX_SAR(FX_SHL(v,16),16);
    _mm_storeu_si128((__m128i *)p,_mm_packs_epi32(_mm256_castsi256_si128(v),_mm256_extracti128_si256(v,1)));
}
static inline FX_ATTR void fx_store_pixels(uint8_t *p,fx_vec v) { _mm256_storeu_si256((__m256i *)p,v); }
static inline FX_ATTR fx_vec fx_clamp(fx_vec v) { return _mm256_min_epi32(_mm256_max_epi32(v,FX_SET(0)),FX_SET(255)); }
static inline FX_ATTR int fx_safe(fx_vec y,fx_vec cb,fx_vec cr) {
    fx_vec lo=FX_SET(-8192),hi=FX_SET(8191);
    fx_vec bad=FX_OR(FX_OR(_mm256_cmpgt_epi32(lo,y),_mm256_cmpgt_epi32(y,hi)),
                    FX_OR(FX_OR(_mm256_cmpgt_epi32(lo,cb),_mm256_cmpgt_epi32(cb,hi)),
                          FX_OR(_mm256_cmpgt_epi32(lo,cr),_mm256_cmpgt_epi32(cr,hi))));
    return !_mm256_movemask_epi8(bad);
}
#elif FX_WIDTH == 4 && !defined(FX_NEON)
#include <immintrin.h>
typedef __m128i fx_vec;
#define FX_ADD _mm_add_epi32
#define FX_SUB _mm_sub_epi32
#define FX_SET _mm_set1_epi32
#define FX_SAR _mm_srai_epi32
#define FX_SHL _mm_slli_epi32
#define FX_OR _mm_or_si128
static inline FX_ATTR fx_vec fx_load(const int16_t *p) {
    __m128i v=_mm_loadl_epi64((const __m128i *)p);
    return _mm_unpacklo_epi16(v,_mm_srai_epi16(v,15));
}
static inline FX_ATTR void fx_store(int16_t *p,fx_vec v) {
    v=FX_SAR(FX_SHL(v,16),16);
    _mm_storel_epi64((__m128i *)p,_mm_packs_epi32(v,v));
}
static inline FX_ATTR void fx_store_pixels(uint8_t *p,fx_vec v) { _mm_storeu_si128((__m128i *)p,v); }
static inline FX_ATTR fx_vec fx_clamp(fx_vec v) {
    v=_mm_andnot_si128(_mm_cmpgt_epi32(FX_SET(0),v),v);
    __m128i high=_mm_cmpgt_epi32(v,FX_SET(255));
    return FX_OR(_mm_and_si128(high,FX_SET(255)),_mm_andnot_si128(high,v));
}
static inline FX_ATTR fx_vec fx_mul(fx_vec a,fx_vec b) {
#ifdef FX_SSE4
    return _mm_mullo_epi32(a,b);
#else
    __m128i even=_mm_mul_epu32(a,b),odd=_mm_mul_epu32(_mm_srli_si128(a,4),_mm_srli_si128(b,4));
    return _mm_unpacklo_epi32(_mm_shuffle_epi32(even,0x88),_mm_shuffle_epi32(odd,0x88));
#endif
}
#define FX_MUL fx_mul
static inline FX_ATTR int fx_safe(fx_vec y,fx_vec cb,fx_vec cr) {
    fx_vec lo=FX_SET(-8192),hi=FX_SET(8191);
    fx_vec bad=FX_OR(FX_OR(_mm_cmpgt_epi32(lo,y),_mm_cmpgt_epi32(y,hi)),
                    FX_OR(FX_OR(_mm_cmpgt_epi32(lo,cb),_mm_cmpgt_epi32(cb,hi)),
                          FX_OR(_mm_cmpgt_epi32(lo,cr),_mm_cmpgt_epi32(cr,hi))));
    return !_mm_movemask_epi8(bad);
}
#elif defined(FX_NEON)
#include <arm_neon.h>
typedef int32x4_t fx_vec;
#define FX_ADD vaddq_s32
#define FX_SUB vsubq_s32
#define FX_MUL vmulq_s32
#define FX_SET vdupq_n_s32
#define FX_SAR vshrq_n_s32
#define FX_SHL vshlq_n_s32
#define FX_OR vorrq_s32
static inline fx_vec fx_load(const int16_t *p) { return vmovl_s16(vld1_s16(p)); }
static inline void fx_store(int16_t *p,fx_vec v) { vst1_s16(p,vmovn_s32(v)); }
static inline void fx_store_pixels(uint8_t *p,fx_vec v) { vst1q_u8(p,vreinterpretq_u8_s32(v)); }
static inline fx_vec fx_clamp(fx_vec v) { return vminq_s32(vmaxq_s32(v,FX_SET(0)),FX_SET(255)); }
static inline int fx_safe(fx_vec y,fx_vec cb,fx_vec cr) {
    return vminvq_s32(vminq_s32(y,vminq_s32(cb,cr))) >= -8192 &&
           vmaxvq_s32(vmaxq_s32(y,vmaxq_s32(cb,cr))) <= 8191;
}
#endif

static inline FX_ATTR int16_t fx_even(int16_t l,int16_t h,int16_t prev) {
    return (int16_t)((int32_t)l-(((int32_t)h+prev+1)>>1));
}
static inline FX_ATTR int16_t fx_odd(int16_t h,int16_t a,int16_t b) {
    return (int16_t)(2*(int32_t)h+(((int32_t)a+b)>>1));
}
static FX_ATTR void fx_horizontal(const int16_t *low,const int16_t *high,int16_t *dst,unsigned n) {
    int16_t even[33];
    unsigned i=0;
#if FX_WIDTH > 0
    /* First lane needs the edge-extended predecessor. All remaining loads
     * are contiguous, including the final unaligned vector. */
    even[i++]=fx_even(low[0],high[0],high[0]);
    for (;i+FX_WIDTH<=n;i+=FX_WIDTH)
        fx_store(even+i,FX_SUB(fx_load(low+i),FX_SAR(FX_ADD(FX_ADD(fx_load(high+i),fx_load(high+i-1)),FX_SET(1)),1)));
#endif
    for (;i<n;i++) even[i]=fx_even(low[i],high[i],high[i?i-1:0]);
    even[n]=even[n-1];
    i=0;
#if FX_WIDTH > 0
    for (;i+FX_WIDTH<=n;i+=FX_WIDTH) {
        int16_t odd[FX_WIDTH];
        fx_store(odd,FX_ADD(FX_SHL(fx_load(high+i),1),FX_SAR(FX_ADD(fx_load(even+i),fx_load(even+i+1)),1)));
        /* Compilers interleave these bounded int16 arrays into packed stores.
         * This also avoids architecture-specific lane-order permutations. */
        for (unsigned j=0;j<FX_WIDTH;j++) { dst[2*(i+j)]=even[i+j]; dst[2*(i+j)+1]=odd[j]; }
    }
#endif
    for (;i<n;i++) { dst[2*i]=even[i]; dst[2*i+1]=fx_odd(high[i],even[i],even[i+1]); }
}
static FX_ATTR void fx_vertical(const int16_t *low,const int16_t *high,int16_t *dst,unsigned n) {
    unsigned stride=2*n;
    for (unsigned y=0;y<n;y++) {
        const int16_t *h=high+y*stride,*prev=high+(y?y-1:0)*stride,*l=low+y*stride;
        int16_t *d=dst+2*y*stride;
        unsigned x=0;
#if FX_WIDTH > 0
        for (;x+FX_WIDTH<=stride;x+=FX_WIDTH)
            fx_store(d+x,FX_SUB(fx_load(l+x),FX_SAR(FX_ADD(FX_ADD(fx_load(h+x),fx_load(prev+x)),FX_SET(1)),1)));
#endif
        for (;x<stride;x++) d[x]=fx_even(l[x],h[x],prev[x]);
    }
    for (unsigned y=0;y<n;y++) {
        const int16_t *h=high+y*stride,*a=dst+2*y*stride,*b=dst+2*(y+1<n?y+1:y)*stride;
        int16_t *d=dst+(2*y+1)*stride;
        unsigned x=0;
#if FX_WIDTH > 0
        for (;x+FX_WIDTH<=stride;x+=FX_WIDTH)
            fx_store(d+x,FX_ADD(FX_SHL(fx_load(h+x),1),FX_SAR(FX_ADD(fx_load(a+x),fx_load(b+x)),1)));
#endif
        for (;x<stride;x++) d[x]=fx_odd(h[x],a[x],b[x]);
    }
}
FX_ATTR void FX_NAME(bk_fx_transform_)(int16_t *plane,const uint8_t *quant) {
    for (unsigned i=4033;i<4096;i++) plane[i]=(int16_t)((int32_t)plane[i]+plane[i-1]);
    const unsigned order[10]={8,7,9,5,4,6,2,1,3,0};
    unsigned offset=0;
    for (unsigned band=0;band<10;band++) {
        unsigned index=order[band],level=band/3<2?band/3:2;
        unsigned size=1024u>>(2*level),shift=((quant[index/2]>>(4*(index%2)))&15)-1;
        unsigned i=0;
        /* Unsigned multiplication specifies the same modulo-16-bit result
         * as Go shifts even for negative input and high quantization. */
        for (;i<size;i++) plane[offset+i]=(int16_t)((uint32_t)(int32_t)plane[offset+i]*(1u<<shift));
        offset+=size;
    }
    int16_t tmp[4096];
    for (unsigned n=8;n<=32;n*=2) {
        unsigned area=n*n;
        int16_t *block=plane+4096-4*area;
        for (unsigned y=0;y<n;y++) {
            unsigned i=y*n;
            fx_horizontal(block+3*area+i,block+i,tmp+2*i,n);
            fx_horizontal(block+area+i,block+2*area+i,tmp+2*area+2*i,n);
        }
        fx_vertical(tmp,tmp+2*area,block,n);
    }
}
static inline FX_ATTR uint8_t fx_byte(int64_t v) { return (uint8_t)(v<0?0:v>255?255:v); }
static inline FX_ATTR void fx_pixel(uint8_t *dst,int16_t y,int16_t cb,int16_t cr) {
    int64_t yy=((int64_t)y+4096)*65536;
    dst[0]=fx_byte((yy+116130*(int64_t)cb)>>21);
    dst[1]=fx_byte((yy-22554*(int64_t)cb-46802*(int64_t)cr)>>21);
    dst[2]=fx_byte((yy+91881*(int64_t)cr)>>21); dst[3]=255;
}
FX_ATTR void FX_NAME(bk_fx_paint_)(uint8_t *dst,const int16_t *y,const int16_t *cb,const int16_t *cr,unsigned count) {
    unsigned i=0;
#if FX_WIDTH > 0
    for (;i+FX_WIDTH<=count;i+=FX_WIDTH) {
        fx_vec vy=fx_load(y+i),vcb=fx_load(cb+i),vcr=fx_load(cr+i);
        /* The full int16 domain needs 64-bit color arithmetic. Ordinary ICT
         * values fit the proven int32 bound; preserve exact extreme behavior
         * with a scalar escape rather than saturating or wrapping products. */
        if (!fx_safe(vy,vcb,vcr)) {
            for (unsigned j=0;j<FX_WIDTH;j++) fx_pixel(dst+4*(i+j),y[i+j],cb[i+j],cr[i+j]);
            continue;
        }
        fx_vec yy=FX_SHL(FX_ADD(vy,FX_SET(4096)),16);
        fx_vec b=fx_clamp(FX_SAR(FX_ADD(yy,FX_MUL(vcb,FX_SET(116130))),21));
        fx_vec g=fx_clamp(FX_SAR(FX_SUB(FX_SUB(yy,FX_MUL(vcb,FX_SET(22554))),FX_MUL(vcr,FX_SET(46802))),21));
        fx_vec r=fx_clamp(FX_SAR(FX_ADD(yy,FX_MUL(vcr,FX_SET(91881))),21));
        fx_store_pixels(dst+4*i,FX_OR(FX_OR(b,FX_SHL(g,8)),FX_OR(FX_SHL(r,16),FX_SET((int32_t)0xff000000u))));
    }
#endif
    for (;i<count;i++) fx_pixel(dst+4*i,y[i],cb[i],cr[i]);
}
