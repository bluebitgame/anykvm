#ifndef ANYKVM_SOURCE_PROGRESSIVE_KERNEL_H
#define ANYKVM_SOURCE_PROGRESSIVE_KERNEL_H
/* Independent inverse of the local Progressive encoder; MS-RDPEGFX 3.3.8.2.
 * No pointers are retained. Coefficients are shared across codec contexts,
 * while sign/precision histories belong to each active progressive bitmap. */
#include "source_remotefx_entropy.h"
typedef struct { int32_t coefficients[12288]; uint32_t valid, reduced; } pg_reference;
typedef struct { int8_t sign[12288]; uint8_t bits[30], padding[2]; uint32_t valid, reduced; } pg_history;
_Static_assert(sizeof(pg_reference)==49160,"Progressive reference ABI");
_Static_assert(sizeof(pg_history)==12328,"Progressive history ABI");
static unsigned pg_u16(const uint8_t *p){return p[0]|((unsigned)p[1]<<8);}
static uint32_t pg_u32(const uint8_t *p){return pg_u16(p)|((uint32_t)pg_u16(p+2)<<16);}
static int pg_rlgr(const uint8_t *data,size_t bytes,int32_t *out){
    if(!bytes)return 0;memset(out,0,4096*sizeof(*out));fx_reader r={.data=data,.bytes=bytes};unsigned kp=8,rp=8,i=0;
    while(i<4096){unsigned run=kp>=8,sign=0;
        if(run){while(!fx_read(&r,1)){if(r.short_input)return 0;i+=1u<<(kp/8);kp=fx_min(80,kp+4);if(i>=4096)return 1;}
            i+=fx_read(&r,kp/8);if(r.short_input)return 0;if(i>=4096)return 1;sign=fx_read(&r,1);}
        unsigned quotient=fx_ones(&r);if(quotient>65535)return 0;unsigned code=(quotient<<(rp/8))|fx_read(&r,rp/8);
        if(r.short_input||code>(1u<<24))return 0;if(!quotient)rp=fx_sub(rp,2);else if(quotient>1)rp=fx_min(80,rp+quotient);
        if(run){kp=fx_sub(kp,6);out[i++]=sign?-(int32_t)(code+1):(int32_t)(code+1);}
        else{kp=code?fx_sub(kp,3):fx_min(80,kp+3);out[i++]=(code&1)?-(int32_t)((code+1)/2):(int32_t)(code/2);}
    }return 1;
}
typedef struct {fx_reader bits;unsigned kp,run,pending;} pg_srl;
static int pg_srl_next(pg_srl *s,unsigned width,int32_t *value){
    if(s->run){s->run--;*value=0;return 1;}
    if(!s->pending){
        unsigned prefix=fx_read(&s->bits,1);if(s->bits.short_input)return 0;
        if(!prefix){s->run=(1u<<(s->kp/8))-1;s->kp=fx_min(80,s->kp+4);*value=0;return 1;}
        s->run=fx_read(&s->bits,s->kp/8);if(s->bits.short_input)return 0;s->pending=1;
        if(s->run){s->run--;*value=0;return 1;}
    }
    unsigned sign=fx_read(&s->bits,1),v=1,maximum=(1u<<width)-1;s->kp=fx_sub(s->kp,6);
    while(v<maximum&&!fx_read(&s->bits,1))v++;
    if(s->bits.short_input)return 0;s->pending=0;*value=sign?-(int32_t)v:(int32_t)v;return 1;
}
static int pg_add(int32_t *dst,int32_t value,unsigned position){
    int64_t v=value;if(!position)v>>=1;else v*=INT64_C(1)<<(position-1);v+=*dst;
    if(v<-(1<<20)||v>(1<<20))return 0;*dst=(int32_t)v;return 1;
}
/* Original SIMPLE coefficients replace every band. Range-check in the input
 * domain, then use defined unsigned products instead of clearing/reloading the
 * reference and doing 64-bit additions. A failed tile is discarded by callers. */
static int pg_simple_original(int32_t *dst,const int32_t *decoded,const unsigned *positions,const unsigned *ends){
    unsigned start=0;
    for(unsigned b=0;b<10;b++){
        unsigned position=positions[b];uint32_t invalid=0;
        if(!position){
            for(unsigned i=start;i<ends[b];i++){int32_t v=decoded[i]>>1;invalid|=(uint32_t)v+(1u<<20)>(2u<<20);dst[i]=v;}
        }else{
            uint32_t scale=1u<<(position-1),limit=(1u<<20)>>(position-1);
            for(unsigned i=start;i<ends[b];i++){int32_t v=decoded[i];invalid|=(uint32_t)v+limit>2u*limit;uint32_t bits=(uint32_t)v*scale;memcpy(dst+i,&bits,sizeof(bits));}
        }
        if(invalid)return 0;start=ends[b];
    }
    return 1;
}
static int pg_decode(pg_reference *ref,pg_history *history,const uint8_t *tile,size_t bytes,
        const uint8_t *base,size_t base_bytes,const uint8_t *prog,size_t prog_bytes,unsigned reduced,unsigned diff_allowed){
    if(bytes<14)return 0;unsigned kind=pg_u16(tile),upgrade=kind==0xccc7,offset=22,length_offset=14,quality=255;
    if(kind==0xccc6){if(bytes<23)return 0;offset=23;length_offset=15;quality=tile[14];}
    else if(upgrade){offset=26;quality=tile[13];}else if(kind!=0xccc5)return 0;
    if(bytes<offset||pg_u32(tile+2)!=bytes)return 0;
    if(upgrade&&(!history->valid||history->reduced!=reduced||!ref->valid||ref->reduced!=reduced))return 0;
    unsigned simple=kind==0xccc5,original_simple=simple&&!(tile[13]&1);
    if(!upgrade){unsigned diff=tile[13]&1;if(diff&&(!diff_allowed||!ref->valid||ref->reduced!=reduced))return 0;
        if(!diff&&!original_simple)memset(ref->coefficients,0,sizeof(ref->coefficients));if(!simple)memset(history->sign,0,sizeof(history->sign));history->valid=0;}
    static const unsigned normal[10]={1024,2048,3072,3328,3584,3840,3904,3968,4032,4096};
    static const unsigned odd[10]={1023,2046,3007,3279,3551,3807,3879,3951,4015,4096};
    static const unsigned order[10]={7,8,9,4,5,6,1,2,3,0};const unsigned *ends=reduced?odd:normal;unsigned ll=ends[8];
    for(unsigned c=0;c<3;c++){
        unsigned q_offset=5u*tile[6+c];if(q_offset+5>base_bytes)return 0;const uint8_t *quant=base+q_offset,*extra=NULL;
        if(quality!=255){unsigned start=quality*16+1+c*5;if(start+5>prog_bytes)return 0;extra=prog+start;}
        unsigned positions[10];for(unsigned b=0;b<10;b++){unsigned index=order[b],q=(quant[index/2]>>(4*(index%2)))&15;
            if(extra){unsigned v=(extra[index/2]>>(4*(index%2)))&15;if(v>8)return 0;q+=v;}positions[b]=q;}
        int32_t *coeff=ref->coefficients+c*4096;int8_t *sign=history->sign+c*4096;
        if(!upgrade){unsigned n=pg_u16(tile+length_offset+2*c);if(n>bytes-offset)return 0;int32_t decoded[4096];
            if(!pg_rlgr(tile+offset,n,decoded))return 0;offset+=n;
            for(unsigned i=ll+1;i<4096;i++){int64_t v=(int64_t)decoded[i]+decoded[i-1];if(v<-(1<<24)||v>(1<<24))return 0;decoded[i]=(int32_t)v;}
            if(original_simple){if(!pg_simple_original(coeff,decoded,positions,ends))return 0;}
            else{unsigned start=0;for(unsigned b=0;b<10;b++){for(unsigned i=start;i<ends[b];i++){
                if(!pg_add(coeff+i,decoded[i],positions[b]))return 0;if(!simple&&i<ll)sign[i]=(decoded[i]>0)-(decoded[i]<0);}start=ends[b];}}
        }else{
            unsigned n=pg_u16(tile+14+4*c),m=pg_u16(tile+16+4*c);if(n+m>bytes-offset)return 0;
            pg_srl srl={.bits={.data=tile+offset,.bytes=n},.kp=8};fx_reader raw={.data=tile+offset+n,.bytes=m};offset+=n+m;
            unsigned start=0;for(unsigned b=0;b<10;b++){
                int width=(int)history->bits[c*10+b]-(int)positions[b];if(width<0||width>23)return 0;
                if(width)for(unsigned i=start;i<ends[b];i++){int32_t v;
                    if(i>=ll||sign[i]){v=(int32_t)fx_read(&raw,(unsigned)width);if(raw.short_input)return 0;if(i<ll&&sign[i]<0)v=-v;}
                    else{if(!pg_srl_next(&srl,(unsigned)width,&v))return 0;if(v)sign[i]=(v>0)-(v<0);}
                    if(!pg_add(coeff+i,v,positions[b]))return 0;
                }start=ends[b];
            }
        }
        if(!simple)for(unsigned b=0;b<10;b++)history->bits[c*10+b]=(uint8_t)positions[b];
    }
    if(!upgrade){unsigned tail=pg_u16(tile+length_offset+6);if(tail>bytes-offset)return 0;offset+=tail;}
    if(offset!=bytes)return 0;ref->valid=1;ref->reduced=reduced;history->reduced=reduced;if(kind!=0xccc5)history->valid=1;return 1;
}
static void pg_pack(const pg_reference *ref,int32_t *out){for(unsigned i=0;i<4096;i++){out[4*i]=ref->coefficients[i];out[4*i+1]=ref->coefficients[4096+i];out[4*i+2]=ref->coefficients[8192+i];out[4*i+3]=0;}}
/* This only narrows the upload representation. References and inverse lifting
 * remain int32. A caller must use pg_pack if any coefficient does not fit. */
static int pg_pack16(const pg_reference *ref,int16_t *out){
    for(unsigned i=0;i<4096;i++){
        int32_t y=ref->coefficients[i],cb=ref->coefficients[4096+i],cr=ref->coefficients[8192+i];
        if(((uint32_t)y+32768u>65535u)|((uint32_t)cb+32768u>65535u)|((uint32_t)cr+32768u>65535u))return 0;
        out[4*i]=(int16_t)y;out[4*i+1]=(int16_t)cb;out[4*i+2]=(int16_t)cr;out[4*i+3]=0;
    }
    return 1;
}
#endif
