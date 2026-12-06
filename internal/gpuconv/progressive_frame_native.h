#ifndef BK_PROGRESSIVE_FRAME_NATIVE_H
#define BK_PROGRESSIVE_FRAME_NATIVE_H
#include <stdint.h>
#include "ict8_planes.h"
#include <stddef.h>
#include <stdlib.h>
#include <string.h>
#ifndef BK_DX10_RFX_PROFILE
#define BK_DX10_RFX_PROFILE 0
#endif
#ifndef BK_DX10_WAIT_PROFILE
#define BK_DX10_WAIT_PROFILE 0
#endif
#if BK_DX10_WAIT_PROFILE
enum { BK_WAIT_META_FLUSH, BK_WAIT_PREEXPORT, BK_WAIT_EXPORT_FLUSH, BK_WAIT_META_GETDATA, BK_WAIT_META_MAP, BK_WAIT_META_YIELD, BK_WAIT_META_PENDING_COUNT, BK_WAIT_META_MAP_BUSY_COUNT, BK_WAIT_STAGING_CREATE, BK_WAIT_COPY_ENQUEUE, BK_WAIT_EVENT_CREATE, BK_WAIT_EVENT_FLUSH, BK_WAIT_KEY_RELEASE, BK_WAIT_PIXEL_GETDATA, BK_WAIT_PIXEL_PENDING_COUNT, BK_WAIT_MAP0, BK_WAIT_MAP1, BK_WAIT_MAP2, BK_WAIT_MAP_COUNT, BK_WAIT_MAP_BUSY_COUNT, BK_WAIT_BGRA_UNMAP, BK_WAIT_PLANE_DESCRIPTORS, BK_WAIT_SOURCE_OPEN, BK_WAIT_SOURCE_VIEW, BK_WAIT_SOURCE_ACQUIRE, BK_WAIT_PREVIOUS_ACQUIRE, BK_WAIT_PREVIOUS_RELEASE, BK_WAIT_LAZY_FLUSH_COUNT, BK_WAIT_EVENT_RECHECK_COUNT, BK_WAIT_FAST_POLL, BK_WAIT_FAST_POLL_EXHAUSTED_COUNT, BK_WAIT_COUNT };
#endif
typedef struct {
    uint32_t count,bytes;
    uint32_t *tiles,*lengths;
    uint8_t *packed;
    int borrowed;
} bk_progressive_frame_pass;
typedef struct {
    uint32_t tiles;
	uint32_t comparison_total,comparison_candidates,comparison_actual;
    int ict; // 0 BGRA, 1 ICT, 4/5 MRT8 planes.
    uint64_t compare_map_ns, export_submit_ns, pixel_copy_calls;
    uint64_t readback_bytes, readback_ns, readback_copies;
    uint64_t profile_gpu_ns[4]; // Diagnostic compare/prefix/export/copy scopes.
    uint32_t profile_gpu_valid;
    uint64_t profile_gpu_split_ns[2];
    uint32_t profile_gpu_split_valid;
#if BK_DX10_WAIT_PROFILE
    uint64_t profile_wait[BK_WAIT_COUNT];
#endif
    uint32_t *plan;
    uint32_t *copy_sources; // Optional pixel-verified source coordinates per tile.
    uint32_t copy_previous_attempts,copy_previous_hits;
    uint32_t motion_non_solid,motion_unchanged;
    uint32_t pass_non_solid[2],pass_success[2];
    uint32_t dual_pass_non_solid[2],dual_pass_success[2];
    uint32_t gray_first;
    bk_progressive_frame_pass passes[4];
} bk_progressive_frame_output;
static void bk_progressive_frame_output_free(bk_progressive_frame_output *o) {
    free(o->plan);
    free(o->copy_sources);
    for(int i=0;i<4;i++){free(o->passes[i].tiles);free(o->passes[i].lengths);if(!o->passes[i].borrowed)free(o->passes[i].packed);}
    memset(o,0,sizeof(*o));
}
// The snapshot contains plan followed by admitted passes' metadata/info.
// A zero refinement budget omits both UPGRADE passes entirely.
// It is copied only after the complete GPU graph has finished.
static int bk_progressive_frame_decode_mode(bk_progressive_frame_output *o,const uint32_t *snapshot,uint32_t n,int raw) {
    o->copy_sources=NULL;o->copy_previous_attempts=o->copy_previous_hits=0;
    o->motion_non_solid=o->motion_unchanged=0;
    o->gray_first=0;
    memset(o->dual_pass_non_solid,0,sizeof(o->dual_pass_non_solid));memset(o->dual_pass_success,0,sizeof(o->dual_pass_success));
    memset(o->pass_non_solid,0,sizeof(o->pass_non_solid));memset(o->pass_success,0,sizeof(o->pass_success));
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
            uint32_t tile_bytes=snapshot[1]==4?12288u:snapshot[1]?6144u:16384u;
            if(snapshot[1]!=0&&snapshot[1]!=1&&snapshot[1]!=2&&snapshot[1]!=4)return -1;
            if(snapshot[2]!=0 || p->bytes!=(i?0:count*tile_bytes))return -1;
            for(uint32_t j=0;j<count*6;j++)if(p->lengths[j]!=(i||j%6?0:tile_bytes))return -1;
            if(!i)o->ict=snapshot[1]==4?5:0;
        }
        if(raw&&!i&&snapshot[1]!=1)for(uint32_t j=0;j<count;j++)o->gray_first+=(o->plan[n+3+p->tiles[j]]&BK_PROGRESSIVE_FIRST_GRAY)!=0;
        if(total!=p->bytes)return -1;
        snapshot+=words+2*maxslots+16;
    }
    return 0;
}
// The completed GPU bytes remain mapped/leased while CPU workers borrow these
// descriptors. Their allocation is job-owned; no pixel copy or unpack is needed.
static int bk_progressive_frame_ict8_view(bk_progressive_frame_output *o,const uint8_t *pixels) {
    if(o->ict!=5)return 0;
    bk_progressive_frame_pass *p=&o->passes[0];
    if(!p->count){p->packed=NULL;return 0;}
    if(!pixels||p->bytes!=(size_t)p->count*12288u)return -1;
    bk_ict8_planes *views=(bk_ict8_planes*)calloc(p->count,sizeof(*views));if(!views)return -1;
    for(uint32_t i=0;i<p->count;i++) {
        views[i].rows=1;
        for(unsigned c=0;c<3;c++){views[i].plane[c]=pixels+(size_t)i*12288u+c*4096u;views[i].pitch[c]=4096;}
        p->lengths[i*6]=sizeof(*views);
    }
    p->packed=(uint8_t*)views;p->bytes=p->count*sizeof(*views);p->borrowed=0;return 0;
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
