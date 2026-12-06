#include "../progressive_native.c"
#include <time.h>
#if defined(_WIN32)
__declspec(dllimport) int __stdcall QueryPerformanceCounter(int64_t *);
__declspec(dllimport) int __stdcall QueryPerformanceFrequency(int64_t *);
__declspec(dllimport) int __stdcall QueryThreadCycleTime(void *,uint64_t *);
#endif

static int16_t caches[2][12288];
static uint8_t planes[3][4096], expected[65536];
static bk_ict8_planes mapped;
static anykvm_rfx_rect rect={0,0,64,64};
static int check(rfx_encoder *reference,rfx_encoder *fast,int format,int pass,unsigned bits,int repeat) {
    char error[512];const uint8_t *out;size_t bytes,expected_bytes;
    const uint8_t *pixels=format==ANYKVM_RFX_ICT?(const uint8_t*)reference->planes:(const uint8_t*)&mapped;
    size_t size=bk_rfx_input_tile_bytes(format);
    if(pass==ANYKVM_RFX_UPGRADE){pixels=NULL;size=0;}
    if(!bk_rfx_run_tiles(reference,pixels,size,format,64,64,&rect,1,pass,bits,caches[0],12288,&out,&expected_bytes,error,sizeof(error)))return fprintf(stderr,"reference: %s\n",error),0;
    memcpy(expected,out,expected_bytes);
    if(format==ANYKVM_RFX_ICT && pixels)pixels=(const uint8_t*)fast->planes;
    if(!bk_rfx_run_tiles(fast,pixels,size,format|ANYKVM_RFX_GRAYSCALE,64,64,&rect,1,pass,bits,caches[1],12288,&out,&bytes,error,sizeof(error)))return fprintf(stderr,"fast: %s\n",error),0;
    if(bytes!=expected_bytes || memcmp(out,expected,bytes) || (pass!=ANYKVM_RFX_SIMPLE && memcmp(caches[0],caches[1],sizeof(caches[0]))))
        return fprintf(stderr,"mismatch format=%d pass=%d bits=%x repeat=%d bytes=%zu/%zu\n",format,pass,bits,repeat,bytes,expected_bytes),0;
    return 1;
}
static double seconds(void) {
#if defined(_WIN32)
    int64_t t,f;QueryPerformanceCounter(&t);QueryPerformanceFrequency(&f);return (double)t/f;
#else
    struct timespec t;timespec_get(&t,TIME_UTC);return t.tv_sec+t.tv_nsec*1e-9;
#endif
}
static uint64_t cpu_cycles(void) {
#if defined(_WIN32)
    uint64_t value=0;QueryThreadCycleTime((void*)(intptr_t)-2,&value);return value;
#else
    return 0;
#endif
}
int main(int argc,char **argv) {
    char error[512];int tier=argc>1?atoi(argv[1]):0;
    rfx_encoder *reference=bk_rfx_open(error,sizeof(error)),*fast=bk_rfx_open(error,sizeof(error));
    if(!reference||!fast)return 2;
    if(!bk_rfx_set_simd(reference,tier)||!bk_rfx_set_simd(fast,tier))return 77;
    for(unsigned q=6;q<=15;q++) {
        bk_rfx_set_quantization(reference,q);bk_rfx_set_quantization(fast,q);
        for(unsigned rows=1;rows<=16;rows=rows==1?2:16) {
            mapped.rows=rows;
            for(unsigned c=0;c<3;c++){mapped.plane[c]=planes[c];mapped.pitch[c]=4096/rows;memset(planes[c],128,4096);}
            for(int format=ANYKVM_RFX_ICT;format<=ANYKVM_RFX_ICT8_TRANSPOSED;format++)if(format!=3) {
                for(unsigned pattern=0;pattern<4;pattern++) {
                    for(unsigned i=0;i<4096;i++){
                        planes[0][i]=(uint8_t)(i*37+(i/64)*19+pattern*11);
                        for(unsigned c=0;c<3;c++)reference->planes[c][i]=fast->planes[c][i]=c?0:(int16_t)((int)planes[0][i]*32-4096);
                    }
                    // Gray FIRST must replace previously colored coefficient caches.
                    memset(caches,0x37,sizeof(caches));
                    if(!check(reference,fast,format,ANYKVM_RFX_SIMPLE,0,0))return 3;
                    for(unsigned repeat=0;repeat<2;repeat++) {
                        if(!check(reference,fast,format,ANYKVM_RFX_FIRST,0x100,repeat) ||
                           !check(reference,fast,format,ANYKVM_RFX_UPGRADE,0x101,repeat) ||
                           !check(reference,fast,format,ANYKVM_RFX_UPGRADE,0x102,repeat) ||
                           !check(reference,fast,format,ANYKVM_RFX_UPGRADE,0x103,repeat))return 4;
                    }
                    for(unsigned bits=1;bits<=4;bits++)
                        if(!check(reference,fast,format,ANYKVM_RFX_FIRST,bits,0)||!check(reference,fast,format,ANYKVM_RFX_UPGRADE,bits,0))return 5;
                }
            }
            if(rows==16)break;
        }
    }
    // A flagged MRT8 tile must never need to read the two known-zero planes.
    bk_rfx_set_quantization(fast,6);
    mapped.plane[1]=mapped.plane[2]=NULL;
    const uint8_t *out;size_t bytes;
    if(!bk_rfx_run_tiles(fast,(const uint8_t*)&mapped,sizeof(mapped),ANYKVM_RFX_ICT8_TRANSPOSED|ANYKVM_RFX_GRAYSCALE,64,64,&rect,1,ANYKVM_RFX_FIRST,0x100,caches[1],12288,&out,&bytes,error,sizeof(error)))return 6;
    // Known-zero entropy must ignore stale, nonzero Y scratch rather than
    // clearing or reading it. The retained chroma cache must still be zero.
    unsigned nonzero=0;
    for(unsigned i=0;i<4096;i++)nonzero|=fast->coeffs[i]!=0;
    if(!nonzero)return 8;
    for(unsigned i=4096;i<12288;i++)if(caches[1][i])return 9;
    mapped.plane[1]=planes[1];mapped.plane[2]=planes[2];
    bk_rfx_set_quantization(reference,6);bk_rfx_set_quantization(fast,6);
    for(int pass=0;pass<3;pass++) {
        unsigned bits=pass==0?0:pass==1?0x100:0x101;
        double elapsed[2]={0};uint64_t cycles[2]={0};unsigned runs=2048;
        for(unsigned round=0;round<4;round++)for(unsigned order=0;order<2;order++){
            unsigned index=order^(round&1);rfx_encoder *e=index?fast:reference;
            double start=seconds();uint64_t start_cycles=cpu_cycles();
            for(unsigned i=0;i<runs;i++)if(!bk_rfx_run_tiles(e,pass==2?NULL:(const uint8_t*)&mapped,pass==2?0:sizeof(mapped),ANYKVM_RFX_ICT8_TRANSPOSED|(index?ANYKVM_RFX_GRAYSCALE:0),64,64,&rect,1,pass,bits,caches[index],12288,&out,&bytes,error,sizeof(error)))return 7;
            elapsed[index]+=seconds()-start;
            cycles[index]+=cpu_cycles()-start_cycles;
        }
        printf("tier=%d pass=%d reference_us=%.3f grayscale_us=%.3f speedup=%.3f reference_cycles=%.0f grayscale_cycles=%.0f cycle_speedup=%.3f\n",tier,pass,elapsed[0]*1e6/(runs*4),elapsed[1]*1e6/(runs*4),elapsed[0]/elapsed[1],(double)cycles[0]/(runs*4),(double)cycles[1]/(runs*4),cycles[1]?(double)cycles[0]/cycles[1]:0);
    }
    bk_rfx_close(reference);bk_rfx_close(fast);puts("grayscale packet and coefficient equivalence passed");return 0;
}
