#ifndef ANYKVM_RFX_DAMAGE_H
#define ANYKVM_RFX_DAMAGE_H
#include <stdint.h>
#include <stddef.h>
#include <string.h>

typedef struct { int32_t x0,y0,x1,y1; } bk_rfx_damage_rect;
typedef struct { int source_x,source_y,destination_x,destination_y,width,height; } bk_rfx_damage_move;
typedef struct {
    uint64_t stream,previous,sequence;
    int width,height,valid;
    const bk_rfx_damage_rect *rects;
    size_t rect_count;
    const bk_rfx_damage_move *moves;
    size_t move_count;
} bk_rfx_damage;
typedef struct { uint64_t stream,sequence;int width,height; } bk_rfx_damage_state;
static void bk_rfx_damage_commit(bk_rfx_damage_state *state,const bk_rfx_damage *damage) {
    if(damage)*state=(bk_rfx_damage_state){damage->stream,damage->sequence,damage->width,damage->height};
    else memset(state,0,sizeof(*state));
}
static int bk_rfx_damage_rectangle(uint8_t *tiles,const bk_rfx_damage *d,bk_rfx_damage_rect r,
    int width,int height,int rotation,int left,int top,int fitw,int fith) {
    int sw=d->width,sh=d->height,dw=sw,dh=sh;
    if(r.x0<0||r.y0<0||r.x1>sw||r.y1>sh||r.x1<=r.x0||r.y1<=r.y0)return 0;
    int x0=r.x0,y0=r.y0,x1=r.x1,y1=r.y1;
    if(rotation==90){x0=sh-r.y1;y0=r.x0;x1=sh-r.y0;y1=r.x1;dw=sh;dh=sw;}
    else if(rotation==180){x0=sw-r.x1;y0=sh-r.y1;x1=sw-r.x0;y1=sh-r.y0;}
    else if(rotation==270){x0=r.y0;y0=sw-r.x1;x1=r.y1;y1=sw-r.x0;dw=sh;dh=sw;}
    // A source-pixel halo covers bilinear footprints even for large upscales.
    // Identity geometry remains exact, including Tile and clipped boundaries.
    if(fitw!=dw){if(x0)x0--;if(x1<dw)x1++;}
    if(fith!=dh){if(y0)y0--;if(y1<dh)y1++;}
    int a=left+(int)((int64_t)x0*fitw/dw),b=top+(int)((int64_t)y0*fith/dh);
    int c=left+(int)(((int64_t)x1*fitw+dw-1)/dw),e=top+(int)(((int64_t)y1*fith+dh-1)/dh);
    if(fitw!=dw){a--;c++;}if(fith!=dh){b--;e++;}
    if(a<0)a=0;if(b<0)b=0;if(c>width)c=width;if(e>height)e=height;
    int cols=(width+63)/64;
    for(int y=b/64;y<(e+63)/64;y++)for(int x=a/64;x<(c+63)/64;x++)tiles[y*cols+x]=1;
    return 1;
}
// Return zero for an untrusted acquisition interval, not an empty dirty list.
// A trusted empty list still permits refinement of retained coefficients.
static int bk_rfx_damage_candidates(uint8_t *tiles,const bk_rfx_damage_state *state,const bk_rfx_damage *d,
    int width,int height,int rotation,int left,int top,int fitw,int fith,int force) {
    if(force||!d||!d->valid||!state->stream||d->stream!=state->stream||d->previous!=state->sequence||
       !d->sequence||d->sequence<d->previous||d->width!=state->width||d->height!=state->height||
       d->width<1||d->height<1||d->width>16384||d->height>16384||width<1||height<1||width>8192||height>8192||
       fitw<1||fith<1||left<0||top<0||fitw>width-left||fith>height-top||
       (rotation!=0&&rotation!=90&&rotation!=180&&rotation!=270)||d->rect_count>16384||d->move_count>64||
       (d->rect_count&&!d->rects)||(d->move_count&&!d->moves))return 0;
    memset(tiles,0,(size_t)((width+63)/64)*((height+63)/64));
    for(size_t i=0;i<d->rect_count;i++)if(!bk_rfx_damage_rectangle(tiles,d,d->rects[i],width,height,rotation,left,top,fitw,fith))return 0;
    for(size_t i=0;i<d->move_count;i++) {
        const bk_rfx_damage_move *m=d->moves+i;
        if(m->width<1||m->height<1||m->width>d->width||m->height>d->height||
           m->source_x<0||m->source_y<0||m->destination_x<0||m->destination_y<0||
           m->source_x>d->width-m->width||m->destination_x>d->width-m->width||
           m->source_y>d->height-m->height||m->destination_y>d->height-m->height)return 0;
        bk_rfx_damage_rect a={m->source_x,m->source_y,m->source_x+m->width,m->source_y+m->height};
        bk_rfx_damage_rect b={m->destination_x,m->destination_y,m->destination_x+m->width,m->destination_y+m->height};
        if(!bk_rfx_damage_rectangle(tiles,d,a,width,height,rotation,left,top,fitw,fith)||
           !bk_rfx_damage_rectangle(tiles,d,b,width,height,rotation,left,top,fitw,fith))return 0;
    }
    return 1;
}
#endif
