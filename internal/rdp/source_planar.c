//go:build cgo

#include "source_planar.h"
/* Scalar RDPGFX Planar decoding. This is the sole pixel/RLE implementation.
 * Format and row rules: MS-RDPEGDI 2.2.2.5.1 and 3.1.9. CLL color order follows
 * the protocol's legacy RGB compensation, matching AnyKVM's C YCoCg encoder.
 * Every loop consumes input or a bounded output pixel; no state is retained. */
#include <stddef.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

typedef struct { const uint8_t *data; size_t bytes; } planar_reader;
static int take(planar_reader *r,size_t n,const uint8_t **out) {
    if(n>r->bytes)return 0;*out=r->data;r->data+=n;r->bytes-=n;return 1;
}
static uint8_t clamp(int value) {return value<0?0:value>255?255:(uint8_t)value;}
/* Instantiate color/subsampling/alpha choices outside the pixel loop. */
#define PAINT_YCOCG(NAME,INDEX,BLUE,RED,ALPHA) \
static void NAME(const uint8_t *y,const uint8_t *co,const uint8_t *cg,const uint8_t *a, \
                 uint8_t *pixels,unsigned width,unsigned height,unsigned cw,unsigned shift) { \
    (void)a;(void)cw; \
    for(unsigned row=0;row<height;row++)for(unsigned col=0;col<width;col++) { \
        size_t at=(size_t)row*width+col,ci=(INDEX);uint8_t *pixel=pixels+at*4; \
        int orange=(int8_t)((unsigned)co[ci]<<shift),green=(int8_t)((unsigned)cg[ci]<<shift); \
        pixel[0]=clamp(BLUE);pixel[1]=clamp(y[at]+green);pixel[2]=clamp(RED);pixel[3]=(ALPHA); \
    } \
}
#define RGB_BLUE (y[at]+orange-green)
#define RGB_RED (y[at]-orange-green)
#define INDEX_420 ((size_t)(row/2)*cw+col/2)
PAINT_YCOCG(paint_420_rgb,INDEX_420,RGB_BLUE,RGB_RED,255)
PAINT_YCOCG(paint_444_rgb,at,RGB_BLUE,RGB_RED,255)
PAINT_YCOCG(paint_420_argb,INDEX_420,RGB_RED,RGB_BLUE,a[at])
PAINT_YCOCG(paint_444_argb,at,RGB_RED,RGB_BLUE,a[at])
#undef INDEX_420
#undef RGB_RED
#undef RGB_BLUE
#undef PAINT_YCOCG
#define PAINT_RGB(NAME,ALPHA) \
static void NAME(const uint8_t *r,const uint8_t *g,const uint8_t *b,const uint8_t *a,uint8_t *pixels,size_t count) { \
    (void)a;for(size_t at=0;at<count;at++) {uint8_t *pixel=pixels+at*4; \
        pixel[0]=b[at];pixel[1]=g[at];pixel[2]=r[at];pixel[3]=(ALPHA);} \
}
PAINT_RGB(paint_rgb,255)
PAINT_RGB(paint_argb,a[at])
#undef PAINT_RGB
static uint8_t restore(uint8_t value,uint8_t previous,int delta) {
    if(!delta)return value;
    int difference=(value&1)?-(int)((value+1u)/2):(int)(value/2);
    return (uint8_t)(previous+difference);
}
static int plane(planar_reader *r,uint8_t *out,unsigned width,unsigned height,int rle) {
    const uint8_t *raw;
    if(!rle){size_t n=(size_t)width*height;if(!take(r,n,&raw))return 0;memcpy(out,raw,n);return 1;}
    for(unsigned y=0;y<height;y++) {
        unsigned x=0;uint8_t value=0;
        while(x<width) {
            if(!take(r,1,&raw)||!*raw)return 0;
            unsigned literals=*raw>>4,run=*raw&15;
            if(run==1||run==2){run=literals+(run==1?16:32);literals=0;}
            if(literals+run>width-x||!take(r,literals,&raw))return 0;
            for(unsigned i=0;i<literals;i++,x++) {
                value=raw[i];size_t at=(size_t)y*width+x;
                out[at]=restore(value,y?out[at-width]:0,y!=0);
            }
            for(unsigned i=0;i<run;i++,x++) {
                size_t at=(size_t)y*width+x;
                out[at]=restore(value,y?out[at-width]:0,y!=0);
            }
        }
    }
    return 1;
}
int bk_planar_decode(const uint8_t *wire,size_t bytes,unsigned width,unsigned height,
                         uint8_t *pixels,size_t capacity) {
    if(!wire||!bytes||bytes>16u*1024*1024||!pixels||!width||!height||width>8192||height>8192)return 0;
    size_t count=(size_t)width*height;if(count>16u*1024*1024||capacity<count*4)return 0;
    unsigned header=*wire,loss=header&7,sub=!!(header&8),rle=!!(header&16),alpha=!(header&32);
    if((header&0xc0)||(!loss&&sub))return 0;
    unsigned cw=sub?(width+1)/2:width,ch=sub?(height+1)/2:height;
    size_t chroma=(size_t)cw*ch,total=count*(1+alpha)+2*chroma;
    uint8_t *storage=malloc(total);if(!storage)return 0;
    uint8_t *a=alpha?storage:NULL,*y=storage+count*alpha,*co=y+count,*cg=co+chroma;
    planar_reader reader={wire+1,bytes-1};int ok=0;
    if(alpha&&!plane(&reader,a,width,height,rle))goto done;
    if(!plane(&reader,y,width,height,rle)||!plane(&reader,co,cw,ch,rle)||!plane(&reader,cg,cw,ch,rle))goto done;
    /* Raw streams allow one ignored padding byte; RLE streams have none. */
    if(reader.bytes>(rle?0u:1u))goto done;
    /* Alpha-bearing AYCoCg uses the inverse matrix directly. RGB without an
     * alpha plane uses the documented legacy R/B compensation. */
    if(loss) {
        if(sub) {
            if(alpha)paint_420_argb(y,co,cg,a,pixels,width,height,cw,loss-1);
            else paint_420_rgb(y,co,cg,a,pixels,width,height,cw,loss-1);
        } else {
            if(alpha)paint_444_argb(y,co,cg,a,pixels,width,height,cw,loss-1);
            else paint_444_rgb(y,co,cg,a,pixels,width,height,cw,loss-1);
        }
    } else if(alpha)paint_argb(y,co,cg,a,pixels,count);
    else paint_rgb(y,co,cg,a,pixels,count);
    ok=1;
done:
    free(storage);return ok;
}
