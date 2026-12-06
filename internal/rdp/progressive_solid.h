#ifndef ANYKVM_RFX_SOLID_H
#define ANYKVM_RFX_SOLID_H
#include "progressive_native.h"
#include <stdlib.h>

typedef struct { anykvm_rfx_rect rect; uint32_t color; } bk_rfx_solid_rect;
typedef int (*bk_rfx_solid_read)(void *, size_t, uint32_t *);
enum { BK_SOLID_EMPTY=0x01000000u, BK_SOLID_MIXED=0x02000000u };
typedef struct {
    unsigned width,height,columns;
    const uint32_t *colors;
    bk_rfx_solid_rect *rects;
    size_t count;
} bk_rfx_solid_builder;

/* Collapse uniform quadrants without allocating tree nodes. Rectangular roots
 * and one-cell axes also handle odd grids and partial screen edges exactly. */
static uint32_t bk_rfx_solid_visit(bk_rfx_solid_builder *b,unsigned x,unsigned y,
                                  unsigned w,unsigned h) {
    uint32_t color=BK_SOLID_EMPTY;size_t begin=b->count;
    if(w==1&&h==1) {
        color=b->colors[(size_t)y*b->columns+x];
        if(color>0xffffffu)return BK_SOLID_EMPTY;
    }else {
        unsigned left=w>1?w/2:w,top=h>1?h/2:h;
        color=bk_rfx_solid_visit(b,x,y,left,top);
        if(w>1&&bk_rfx_solid_visit(b,x+left,y,w-left,top)!=color)color=BK_SOLID_MIXED;
        if(h>1&&bk_rfx_solid_visit(b,x,y+top,left,h-top)!=color)color=BK_SOLID_MIXED;
        if(w>1&&h>1&&bk_rfx_solid_visit(b,x+left,y+top,w-left,h-top)!=color)color=BK_SOLID_MIXED;
        if(color>0xffffffu)return color;
        b->count=begin;
    }
    unsigned px=x*64,py=y*64,pw=w*64,ph=h*64;
    if(pw>b->width-px)pw=b->width-px;if(ph>b->height-py)ph=b->height-py;
    b->rects[b->count++]=(bk_rfx_solid_rect){{px,py,pw,ph},color|0xff000000u};return color;
}

/* Join identical row spans using their starting column. A stale entry cannot
 * bridge a hole because its bottom must equal the current row's top. */
static size_t bk_rfx_solid_rows(bk_rfx_solid_builder *b,bk_rfx_solid_rect *runs) {
    size_t above[256],count=0;for(unsigned x=0;x<b->columns;x++)above[x]=SIZE_MAX;
    unsigned rows=(b->height+63)/64;
    for(unsigned y=0;y<rows;y++)for(unsigned x=0;x<b->columns;) {
        uint32_t color=b->colors[(size_t)y*b->columns+x];
        if(color>0xffffffu){x++;continue;}
        color|=0xff000000u;unsigned end=x+1;
        while(end<b->columns){uint32_t next=b->colors[(size_t)y*b->columns+end];if(next>0xffffffu||(next|0xff000000u)!=color)break;end++;}
        unsigned px=x*64,py=y*64,right=end*64;if(right>b->width)right=b->width;
        unsigned height=b->height-py<64?b->height-py:64;
        size_t index=above[x];
        if(index!=SIZE_MAX&&runs[index].color==color&&runs[index].rect.width==right-px&&
           runs[index].rect.y+runs[index].rect.height==py)runs[index].rect.height+=height;
        else{above[x]=count;runs[count++]=(bk_rfx_solid_rect){{px,py,right-px,height},color};}
        x=end;
    }
    return count;
}

/* Stable three-byte radix grouping avoids repeated per-color Tile scans and
 * comparison sorting. Alpha is fixed at 255 before this stage. */
static bk_rfx_solid_rect *bk_rfx_solid_group(bk_rfx_solid_rect *rects,
    bk_rfx_solid_rect *scratch,size_t count) {
    for(unsigned shift=0;shift<24;shift+=8) {
        size_t offset[256]={0},total=0;
        for(size_t i=0;i<count;i++)offset[(rects[i].color>>shift)&255]++;
        for(unsigned i=0;i<256;i++){size_t n=offset[i];offset[i]=total;total+=n;}
        for(size_t i=0;i<count;i++)scratch[offset[(rects[i].color>>shift)&255]++]=rects[i];
        bk_rfx_solid_rect *swap=rects;rects=scratch;scratch=swap;
    }
    return rects;
}
static bk_rfx_solid_rect *bk_rfx_solid_merge(unsigned width,unsigned height,
    bk_rfx_solid_read read,void *owner,size_t *count) {
    *count=0;if(!width||!height||width>16384||height>16384)return NULL;
    unsigned columns=(width+63)/64,rows=(height+63)/64;
    size_t n=(size_t)columns*rows,active=0;
    uint32_t *colors=malloc(n*sizeof(*colors));if(!colors)return NULL;
    unsigned left=columns,top=rows,right=0,bottom=0;uint32_t common=0;int uniform=1;
    for(unsigned y=0;y<rows;y++)for(unsigned x=0;x<columns;x++) {
        size_t i=(size_t)y*columns+x;uint32_t color=0;
        if(!read(owner,i,&color)){colors[i]=BK_SOLID_EMPTY;continue;}
        colors[i]=color&0xffffffu;
        if(!active)common=colors[i];else if(common!=colors[i])uniform=0;
        active++;if(x<left)left=x;if(y<top)top=y;if(x+1>right)right=x+1;if(y+1>bottom)bottom=y+1;
    }
    /* Uniform rectangular coverage is a complete tree node even when it is
     * offset from the root. Count plus bounds proves there are no holes. */
    if(!active||(uniform&&active==(size_t)(right-left)*(bottom-top))) {
        bk_rfx_solid_rect *one=malloc(sizeof(*one));free(colors);if(!one)return NULL;
        if(active){unsigned x=left*64,y=top*64,r=right*64,b=bottom*64;
            if(r>width)r=width;if(b>height)b=height;
            *one=(bk_rfx_solid_rect){{x,y,r-x,b-y},common|0xff000000u};*count=1;}
        return one;
    }
    bk_rfx_solid_rect *rects=malloc(active*sizeof(*rects));
    if(!rects){free(colors);return NULL;}
    bk_rfx_solid_builder b={width,height,columns,colors,rects,0};
    bk_rfx_solid_visit(&b,0,0,columns,rows);
    if(b.count<2){free(colors);*count=b.count;return rects;}
    bk_rfx_solid_rect *runs=malloc(active*sizeof(*runs));
    if(!runs){free(colors);free(rects);return NULL;}
    size_t row_count=bk_rfx_solid_rows(&b,runs),merged=b.count;free(colors);
    /* Row joining handles long spans across quadrant boundaries and guarantees
     * no more rectangles than the former horizontal-only implementation. */
    if(row_count<merged){bk_rfx_solid_rect *swap=rects;rects=runs;runs=swap;merged=row_count;}
    if(merged<2){free(runs);*count=merged;return rects;}
    bk_rfx_solid_rect *grouped=bk_rfx_solid_group(rects,runs,merged);
    free(grouped==rects?runs:rects);rects=grouped;
    size_t out=0;
    for(size_t i=0;i<merged;i++) {
        bk_rfx_solid_rect *last=out?rects+out-1:NULL,*next=rects+i;
        if(last&&last->color==next->color&&last->rect.y==next->rect.y&&
           last->rect.height==next->rect.height&&last->rect.x+last->rect.width==next->rect.x)
            last->rect.width+=next->rect.width;
        else rects[out++]=*next;
    }
    *count=out;return rects;
}
#endif
