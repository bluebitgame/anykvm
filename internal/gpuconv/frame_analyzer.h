#ifndef BK_FRAME_ANALYZER_H
#define BK_FRAME_ANALYZER_H
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <stdio.h>

enum { BK_FRAME_PIXELS, BK_FRAME_QUALITY, BK_FRAME_FLAGS };
enum { BK_FRAME_SEPARATE=1, BK_FRAME_PROGRESSIVE=2, BK_FRAME_RETAINED=4, BK_FRAME_FLOAT_PIXELS=8 };
static int bk_frame_buffer_reserve(void *,BK_FRAME_BUFFER *,size_t,int,char *,size_t);
static void bk_frame_buffer_free(void *,BK_FRAME_BUFFER *);

// Owns the pixel baseline and its complete transaction state. Encoders retain
// only coefficient/entropy caches. Resource operations are backend adapters.
typedef struct {
    BK_FRAME_BUFFER current,previous,quality,flags;
    uint32_t width,height,mode,options;
    int valid,prepared,committed,inplace;
    void *key;
    size_t key_bytes;
} bk_frame_analyzer;

static void bk_frame_analyzer_invalidate(bk_frame_analyzer *a) {
    a->valid=a->prepared=a->committed=0;
}
static void bk_frame_analyzer_free(void *owner,bk_frame_analyzer *a) {
    bk_frame_buffer_free(owner,&a->current);bk_frame_buffer_free(owner,&a->previous);
    bk_frame_buffer_free(owner,&a->quality);bk_frame_buffer_free(owner,&a->flags);
    free(a->key);memset(a,0,sizeof(*a));
}
static int bk_frame_analyzer_prepare(void *owner,bk_frame_analyzer *a,uint32_t w,uint32_t h,
    const void *key,size_t bytes,uint32_t mode,uint32_t options,size_t flags_bytes,int force,
    int *reset,char *error,size_t capacity) {
    if(!w||!h||w>8192||h>8192||(uint64_t)w*h*4>64u*1024*1024||bytes>1024*1024||(bytes&&!key)) {
        snprintf(error,capacity,"invalid frame analysis geometry or key");return -1;
    }
    int changed=a->width!=w||a->height!=h||a->mode!=mode||a->options!=options||
        a->key_bytes!=bytes||(bytes&&memcmp(a->key,key,bytes));
    if(changed) {
        void *next=bytes?malloc(bytes):NULL;
        if(bytes&&!next){snprintf(error,capacity,"frame analysis key allocation failed");return -1;}
        if(bytes)memcpy(next,key,bytes);
        free(a->key);a->key=next;a->key_bytes=bytes;
        a->width=w;a->height=h;a->mode=mode;a->options=options;a->valid=0;
    }
    *reset=force||!a->valid;
    a->prepared=a->committed=a->inplace=0;
    // An in-place encoder cannot roll back pixels after any later failure.
    // A separate current image leaves the committed baseline untouched.
    if(!(options&(BK_FRAME_SEPARATE|BK_FRAME_RETAINED)))a->valid=0;
    size_t pixels=(size_t)w*h*((options&BK_FRAME_FLOAT_PIXELS)?12:4),tiles=((w+63)/64)*((h+63)/64);
    // A retained immutable source supplies pixels directly. Backends own its
    // lease; this common state still tracks geometry, quality and commit order.
    if(options&BK_FRAME_RETAINED) {
        bk_frame_buffer_free(owner,&a->current);bk_frame_buffer_free(owner,&a->previous);
    }
    if((!(options&BK_FRAME_RETAINED)&&bk_frame_buffer_reserve(owner,&a->previous,pixels,BK_FRAME_PIXELS,error,capacity)<0)||
       ((options&BK_FRAME_SEPARATE)&&bk_frame_buffer_reserve(owner,&a->current,pixels,BK_FRAME_PIXELS,error,capacity)<0)||
       ((options&BK_FRAME_PROGRESSIVE)&&bk_frame_buffer_reserve(owner,&a->quality,(tiles+1)*4,BK_FRAME_QUALITY,error,capacity)<0)||
       (flags_bytes&&bk_frame_buffer_reserve(owner,&a->flags,flags_bytes,BK_FRAME_FLAGS,error,capacity)<0)) {
        bk_frame_analyzer_invalidate(a);return -1;
    }
    return 0;
}
static int bk_frame_surface_prepare(void *owner,bk_frame_analyzer *a,const uint32_t *p,
    uint32_t mode,uint32_t options,size_t flags_bytes,int *reset,char *error,size_t capacity) {
    // Pitch, force and movement hints do not change the meaning of fitted RGB.
    uint32_t key[]={p[0],p[1],p[3],p[4],p[5],p[6],p[7],p[8],p[9]};
    return bk_frame_analyzer_prepare(owner,a,p[4],p[5],key,sizeof(key),mode,options,
        flags_bytes,p[10]!=0,reset,error,capacity);
}
static void bk_frame_analyzer_ready(bk_frame_analyzer *a) {a->prepared=1;}
static int bk_frame_analyzer_commit(bk_frame_analyzer *a) {
    if(!a->prepared)return -1;
    if(!a->committed) {
        if((a->options&BK_FRAME_SEPARATE)&&!a->inplace){BK_FRAME_BUFFER swap=a->previous;a->previous=a->current;a->current=swap;}
        a->valid=a->committed=1;
    }
    return 0;
}
#endif
