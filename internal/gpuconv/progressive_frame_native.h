#ifndef BK_PROGRESSIVE_FRAME_NATIVE_H
#define BK_PROGRESSIVE_FRAME_NATIVE_H
#include <stdint.h>
#include <stddef.h>
#include <stdlib.h>
#include <string.h>
typedef struct {
    uint32_t count,bytes;
    uint32_t *tiles,*lengths;
    uint8_t *packed;
    int borrowed;
} bk_progressive_frame_pass;
typedef struct {
    uint32_t tiles;
    uint32_t *plan;
    bk_progressive_frame_pass passes[3];
} bk_progressive_frame_output;
static void bk_progressive_frame_output_free(bk_progressive_frame_output *o) {
    free(o->plan);
    for(int i=0;i<3;i++){free(o->passes[i].tiles);free(o->passes[i].lengths);if(!o->passes[i].borrowed)free(o->passes[i].packed);}
    memset(o,0,sizeof(*o));
}
// The snapshot contains plan followed by admitted passes' metadata/info.
// A zero refinement budget omits both UPGRADE passes entirely.
// It is copied only after the complete GPU graph has finished.
static int bk_progressive_frame_decode_mode(bk_progressive_frame_output *o,const uint32_t *snapshot,uint32_t n,int raw) {
    o->tiles=n;o->plan=(uint32_t *)malloc((n*2+3)*4);if(!o->plan)return -1;
    memcpy(o->plan,snapshot,(n*2+3)*4);snapshot+=n*2+3;
    for(int i=0;i<(o->plan[n+2]?3:1);i++) {
        uint32_t budget=o->plan[n+2],limit=i?(n<budget?n:budget):n,words=8+limit<16?16:8+limit;
        uint32_t count=snapshot[0],slots=count*6<48?48:count*6;
        uint32_t maxslots=limit*6<48?48:limit*6;
        const uint32_t *info=snapshot+words;
        if(count>limit||info[slots+1]||info[slots]%4||info[slots]>(size_t)limit*3*(i?6144:32768))return -1;
        bk_progressive_frame_pass *p=&o->passes[i];p->count=count;p->bytes=info[slots];
        p->tiles=(uint32_t *)malloc((count?count:1)*4);p->lengths=(uint32_t *)malloc(slots*4);
        if(!p->tiles||!p->lengths)return -1;
        memcpy(p->tiles,snapshot+8,count*4);memcpy(p->lengths,info,slots*4);
        size_t total=0;
        for(uint32_t j=0;j<count;j++)if(p->tiles[j]>=n)return -1;
        for(uint32_t j=0;j<count*6;j++) {
            uint32_t cap=i?(j%2?2048:4096):(j%2?0:32768);
            if(p->lengths[j]>cap)return -1;total+=(p->lengths[j]+3u)&~3u;
        }
        if(raw) {
            if(snapshot[2]!=0 || p->bytes!=(i?0:count*(snapshot[1]?6144u:16384u)))return -1;
            for(uint32_t j=0;j<count*6;j++)if(p->lengths[j]!=(i||j%6?0:(snapshot[1]?6144u:16384u)))return -1;
        }
        if(total!=p->bytes)return -1;
        snapshot+=words+2*maxslots+16;
    }
    return 0;
}
static int bk_progressive_frame_decode(bk_progressive_frame_output *o,const uint32_t *snapshot,uint32_t n) {
    return bk_progressive_frame_decode_mode(o,snapshot,n,0);
}
// CPU-upload jobs have one pass; the same final snapshot carries its original
// metadata and all segment lengths. No coefficient/status read is needed until
// entropy/index/packing have completed.
static int bk_progressive_tiles_decode(bk_progressive_frame_output *o,const uint32_t *m,uint32_t words,uint32_t count) {
    if(!count || m[0]!=count || words!=(count>8?8+count:16))return -1;
    uint32_t slots=count*6<48?48:count*6;const uint32_t *info=m+words;
    uint32_t entropy=m[4]==2&&m[3]>=0x100?4096:32768,raw=m[4]==2?2048:0;
    if(info[slots+1]||!info[slots]||info[slots]%4||info[slots]>(size_t)count*3*(entropy+raw))return -1;
    bk_progressive_frame_pass *p=&o->passes[0];o->tiles=count;p->count=count;p->bytes=info[slots];
    p->tiles=(uint32_t *)malloc(count*4);p->lengths=(uint32_t *)malloc(slots*4);
    if(!p->tiles||!p->lengths)return -1;
    memcpy(p->tiles,m+8,count*4);memcpy(p->lengths,info,slots*4);
    size_t total=0;for(uint32_t i=0;i<count*6;i++) {
        if(p->lengths[i]>(i%2?raw:entropy))return -1;
        total+=(p->lengths[i]+3u)&~3u;
    }
    return total==p->bytes?0:-1;
}
static uint32_t bk_progressive_frame_snapshot_words(uint32_t n) {
    uint32_t size=n*2+3;
    for(int i=0;i<3;i++){uint32_t limit=n;size+=(8+limit<16?16:8+limit)+2*(limit*6<48?48:limit*6)+16;}
    return size;
}
#endif
