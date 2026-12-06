/* Shared Progressive entropy/state core. Persistent references live in bounded
 * WASM memory; only dequantized coefficients cross to GPU reconstruction. */
#define FX_FREESTANDING 1
#include "../source_progressive_kernel.h"

static uint8_t input[524288];
static union {int32_t wide[4096*4];int16_t narrow[4096*4];} output;
extern uint8_t __heap_base;
static uint32_t arena;
void *memset(void *dst,int value,size_t n){uint8_t *p=dst;for(size_t i=0;i<n;i++)p[i]=(uint8_t)value;return dst;}
void *memcpy(void *dst,const void *src,size_t n){uint8_t *d=dst;const uint8_t *s=src;for(size_t i=0;i<n;i++)d[i]=s[i];return dst;}
uint32_t pg_input(void){return (uint32_t)(uintptr_t)input;}
uint32_t pg_output(void){return (uint32_t)(uintptr_t)&output;}
void pg_reset(void){arena=((uint32_t)(uintptr_t)&__heap_base+7u)&~7u;}
uint32_t pg_alloc(unsigned kind){
    if(kind>1)return 0;if(!arena)pg_reset();uint32_t n=kind?sizeof(pg_history):sizeof(pg_reference),p=arena,next=(p+n+7u)&~7u;
    if(next>128u*1024u*1024u)return 0;unsigned pages=(next+65535u)/65536u,current=__builtin_wasm_memory_size(0);
    if(pages>current&&__builtin_wasm_memory_grow(0,pages-current)==(size_t)-1)return 0;
    arena=next;memset((void *)(uintptr_t)p,0,n);return p;
}
int pg_zero(uint32_t p,unsigned kind){unsigned n=kind?sizeof(pg_history):sizeof(pg_reference);if(kind>1||p<(uint32_t)(uintptr_t)&__heap_base||p%8||p>arena||n>arena-p)return 0;memset((void *)(uintptr_t)p,0,n);return 1;}
int pg_decode_tile(uint32_t ref,uint32_t history,unsigned bytes,unsigned base,unsigned prog,unsigned reduced,unsigned diff){
    if(!ref||!history||ref>arena||history>arena||sizeof(pg_reference)>arena-ref||sizeof(pg_history)>arena-history||bytes>sizeof(input)||base>7||prog>255||bytes+base*5+prog*16>sizeof(input)||reduced>1||diff>1)return 0;
    return pg_decode((pg_reference *)(uintptr_t)ref,(pg_history *)(uintptr_t)history,input,bytes,input+bytes,base*5,input+bytes+base*5,prog*16,reduced,diff);
}
int pg_pack_ref(uint32_t p){if(!p||p>arena||sizeof(pg_reference)>arena-p)return 0;const pg_reference *r=(const pg_reference *)(uintptr_t)p;if(!r->valid)return 0;pg_pack(r,output.wide);return 1;}
int pg_pack_ref16(uint32_t p){if(!p||p>arena||sizeof(pg_reference)>arena-p)return 0;const pg_reference *r=(const pg_reference *)(uintptr_t)p;if(!r->valid)return 0;return pg_pack16(r,output.narrow);}
