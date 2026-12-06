//go:build cgo

/* Independent MS-RDPEGFX 2.2.4.1 and MS-RDPNSC decoder. State belongs to the
 * connection, not the surface or an individual bitmap encoding context. */
#include "source_clearcodec.h"
#include "source_decode_budget.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

typedef struct { const uint8_t *p;size_t n; } cc_reader;
typedef struct { uint32_t color[52];unsigned count,valid; } cc_bar;
typedef struct { uint32_t *color;unsigned count; } cc_glyph;
struct bk_clear_decoder {
    cc_bar bars[32768],shorts[16384];
    cc_glyph glyphs[4000];
    unsigned bar_cursor,short_cursor;
    uint8_t sequence;
    uint32_t *pixels;size_t capacity,work;
    char error[160];
};
static int cc_fail(bk_clear_decoder *d,const char *message){snprintf(d->error,sizeof(d->error),"ClearCodec %s",message);return 0;}
const char *bk_clear_error(bk_clear_decoder *d){return d->error;}
bk_clear_decoder *bk_clear_new(void){return calloc(1,sizeof(bk_clear_decoder));}
void bk_clear_free(bk_clear_decoder *d){if(d){for(unsigned i=0;i<4000;i++)free(d->glyphs[i].color);free(d->pixels);free(d);}}
static unsigned cc_u16(const uint8_t *p){return p[0]|(unsigned)p[1]<<8;}
static uint32_t cc_u32(const uint8_t *p){return cc_u16(p)|(uint32_t)cc_u16(p+2)<<16;}
static int cc_take(cc_reader *r,size_t n,const uint8_t **p){if(n>r->n)return 0;*p=r->p;r->p+=n;r->n-=n;return 1;}
static uint32_t cc_color(const uint8_t *p){return p[0]|(uint32_t)p[1]<<8|(uint32_t)p[2]<<16|0xff000000u;}
static int cc_run(cc_reader *r,uint32_t *run){
    const uint8_t *p;if(!cc_take(r,1,&p))return 0;*run=*p;
    if(*run==255){if(!cc_take(r,2,&p))return 0;*run=cc_u16(p);if(*run==65535){if(!cc_take(r,4,&p))return 0;*run=cc_u32(p);}}
    return 1;
}
static uint8_t cc_byte(int v){return v<0?0:v>255?255:(uint8_t)v;}
static int cc_residual(cc_reader r,uint32_t *pixels,size_t count){
    size_t out=0;while(r.n){const uint8_t *p;uint32_t run;if(!cc_take(&r,3,&p)||!cc_run(&r,&run)||!run||run>count-out)return 0;
        uint32_t color=cc_color(p);for(uint32_t i=0;i<run;i++)pixels[out++]=color;
    }return 1;
}
static int cc_bands(bk_clear_decoder *d,cc_reader r,unsigned width,unsigned height){
    while(r.n){const uint8_t *p;if(!cc_take(&r,11,&p))return 0;
        unsigned x=cc_u16(p),right=cc_u16(p+2),y=cc_u16(p+4),bottom=cc_u16(p+6);
        if(x>right||y>bottom||right>=width||bottom>=height||bottom-y>=52)return 0;
        unsigned h=bottom-y+1;uint32_t background=cc_color(p+8);
        if(!bk_decode_charge(&d->work,3*(size_t)(right-x+1)*h))return 0;
        for(;x<=right;x++){
            if(!cc_take(&r,2,&p))return 0;unsigned header=cc_u16(p);cc_bar *bar;
            if(header&0x8000){bar=&d->bars[header&0x7fff];if(!bar->valid||bar->count!=h)return 0;}
            else {
                cc_bar *short_bar;unsigned on;
                if(header&0x4000){short_bar=&d->shorts[header&0x3fff];if(!cc_take(&r,1,&p)||!short_bar->valid)return 0;on=*p;}
                else {
                    unsigned off=header>>8;on=header&255;
                    if(on>off||off>h||!cc_take(&r,(off-on)*3,&p))return 0;
                    short_bar=&d->shorts[d->short_cursor];d->short_cursor=(d->short_cursor+1)&16383;short_bar->count=off-on;short_bar->valid=1;
                    for(unsigned i=0;i<off-on;i++)short_bar->color[i]=cc_color(p+3*i);
                }
                if(on>h||short_bar->count>h-on)return 0;
                bar=&d->bars[d->bar_cursor];d->bar_cursor=(d->bar_cursor+1)&32767;bar->count=h;bar->valid=1;
                for(unsigned i=0;i<h;i++)bar->color[i]=i>=on&&i-on<short_bar->count?short_bar->color[i-on]:background;
            }
            for(unsigned row=0;row<h;row++)d->pixels[(size_t)(y+row)*width+x]=bar->color[row];
        }
    }return 1;
}
static int cc_rlex(cc_reader r,uint32_t *pixels,unsigned width,unsigned x,unsigned y,unsigned w,unsigned h){
    const uint8_t *p;if(!cc_take(&r,1,&p))return 0;unsigned colors=*p;if(!colors||colors>127||!cc_take(&r,3*colors,&p))return 0;
    uint32_t palette[127];for(unsigned i=0;i<colors;i++)palette[i]=cc_color(p+i*3);
    unsigned bits=1;while((1u<<bits)<colors)bits++;unsigned mask=(1u<<bits)-1;size_t out=0,count=(size_t)w*h;
    while(r.n){uint32_t run;if(!cc_take(&r,1,&p))return 0;unsigned stop=*p&mask,depth=*p>>bits;
        if(stop>=colors||depth>stop||!cc_run(&r,&run)||run>count-out||depth+1>count-out-run)return 0;
        unsigned start=stop-depth;size_t end=out+run;
        for(;out<end;out++)pixels[(y+out/w)*width+x+out%w]=palette[start];
        for(unsigned i=start;i<=stop;i++,out++)pixels[(y+out/w)*width+x+out%w]=palette[i];
    }return out==count;
}
static int cc_nsc_plane(cc_reader encoded,uint8_t *out,size_t count){
    if(encoded.n==count){memcpy(out,encoded.p,count);return 1;}
    if(encoded.n<4||count<4||encoded.n>count)return 0;
    cc_reader r=encoded;size_t offset=0;
    while(offset<count){const uint8_t *p;size_t left=count-offset;
        if(left<=4){if(r.n!=left)return 0;memcpy(out+offset,r.p,left);return 1;}
        if(!cc_take(&r,1,&p))return 0;uint8_t value=*p;uint32_t run=1;
        if(r.n>4&&*r.p==value){r.p++;r.n--;if(!cc_take(&r,1,&p))return 0;run=(uint32_t)*p+2;
            if(*p==255){if(!cc_take(&r,4,&p))return 0;run=cc_u32(p);if(!run)return 0;}}
        if(run>left)return 0;memset(out+offset,value,run);offset+=run;
    }
    return r.n==0;
}
static int cc_nsc(bk_clear_decoder *d,cc_reader r,uint32_t *pixels,unsigned width,unsigned x,unsigned y,unsigned w,unsigned h){
    const uint8_t *p;if(!cc_take(&r,20,&p))return 0;
    unsigned loss=p[16],sub=p[17];if(loss<1||loss>7||sub>1)return 0;
    size_t stride=sub?(w+7u)&~7u:w,cs=sub?stride/2:w;
    size_t counts[]={stride*h,sub?cs*((h+1)/2):(size_t)w*h,sub?cs*((h+1)/2):(size_t)w*h,(size_t)w*h};
    size_t total=counts[0]+counts[1]+counts[2]+counts[3];
    if(!bk_decode_charge(&d->work,total))return 0;
    uint8_t *storage=malloc(total);if(!storage)return 0;
    uint8_t *planes[4];size_t offset=0;int ok=0;
    for(unsigned c=0;c<4;c++){size_t n=cc_u32(p+c*4);const uint8_t *data;planes[c]=storage+offset;offset+=counts[c];
        if(!n&&c==3){memset(planes[c],255,counts[c]);continue;}
        if(!n||!cc_take(&r,n,&data)||!cc_nsc_plane((cc_reader){data,n},planes[c],counts[c]))goto done;
    }
    if(r.n)goto done;
    for(unsigned row=0;row<h;row++)for(unsigned col=0;col<w;col++){
        size_t ci=sub?(row/2)*cs+col/2:(size_t)row*w+col;
        int yy=planes[0][row*stride+col];
        int co=(int8_t)((unsigned)planes[1][ci]<<(loss-1)),cg=(int8_t)((unsigned)planes[2][ci]<<(loss-1));
        /* NSCodec embedded in ClearCodec uses the 32-bpp AYCoCg convention.
         * Chroma recovery includes the half-scale of the inverse matrix. */
        pixels[(size_t)(y+row)*width+x+col]=(uint32_t)cc_byte(yy-co-cg)|(uint32_t)cc_byte(yy+cg)<<8|(uint32_t)cc_byte(yy+co-cg)<<16|0xff000000u;
    }
    ok=1;
done:free(storage);return ok;
}
static int cc_subcodecs(bk_clear_decoder *d,cc_reader r,unsigned width,unsigned height){
    while(r.n){const uint8_t *p,*data;if(!cc_take(&r,13,&p))return 0;
        unsigned x=cc_u16(p),y=cc_u16(p+2),w=cc_u16(p+4),h=cc_u16(p+6);size_t n=cc_u32(p+8);
        if(!w||!h||x>width||y>height||w>width-x||h>height-y||n>(size_t)w*h*3||!cc_take(&r,n,&data))return 0;
        if(!bk_decode_charge(&d->work,(size_t)w*h))return 0;
        if(p[12]==0){if(n!=(size_t)w*h*3)return 0;for(unsigned row=0;row<h;row++)for(unsigned col=0;col<w;col++)d->pixels[(size_t)(y+row)*width+x+col]=cc_color(data+((size_t)row*w+col)*3);}
        else if(p[12]==1){if(!cc_nsc(d,(cc_reader){data,n},d->pixels,width,x,y,w,h))return 0;}
        else if(p[12]==2){if(!cc_rlex((cc_reader){data,n},d->pixels,width,x,y,w,h))return 0;}
        else return 0;
    }return 1;
}
int bk_clear_decode(bk_clear_decoder *d,const uint8_t *wire,size_t bytes,unsigned width,unsigned height,const uint8_t **out){
    if(!d||!out)return 0;*out=NULL;d->error[0]=0;
    if(!wire||bytes<2||!width||!height||width>8192||height>8192||(size_t)width*height>16u<<20)return cc_fail(d,"invalid bitmap geometry/header");
    d->work=BK_RDP_DECODE_WORK_LIMIT;
    cc_reader r={wire,bytes};const uint8_t *p;if(!cc_take(&r,2,&p))return 0;unsigned flags=p[0],glyph=0;size_t count=(size_t)width*height;
    if(flags&~7u||(flags&2&&!(flags&1))||p[1]!=d->sequence)return cc_fail(d,"invalid flags or sequence");
    if(flags&4)d->bar_cursor=d->short_cursor=0;
    if(flags&1){if(count>1024||!cc_take(&r,2,&p)||(glyph=cc_u16(p))>=4000)return cc_fail(d,"invalid glyph index");}
    if(flags&2){if(r.n||d->glyphs[glyph].count!=count||!d->glyphs[glyph].color)return cc_fail(d,"invalid glyph cache hit");*out=(const uint8_t *)d->glyphs[glyph].color;d->sequence++;return 1;}
    /* Initialization, residual expansion and possible glyph copy are bounded
     * by bitmap size; repeated bands/subcodecs are charged independently. */
    if(!bk_decode_charge(&d->work,count*(flags&1?3:2)))return cc_fail(d,"work budget exceeded");
    if(count>d->capacity){uint32_t *pixels=realloc(d->pixels,count*4);if(!pixels)return cc_fail(d,"out of memory");d->pixels=pixels;d->capacity=count;}
    for(size_t i=0;i<count;i++)d->pixels[i]=0xff000000u;
    if(!cc_take(&r,12,&p))return cc_fail(d,"truncated composite header");
    size_t residual=cc_u32(p),bands=cc_u32(p+4),subcodecs=cc_u32(p+8);const uint8_t *data;
    if(!cc_take(&r,residual,&data)||!cc_residual((cc_reader){data,residual},d->pixels,count))return cc_fail(d,"invalid residual layer");
    if(!cc_take(&r,bands,&data)||!cc_bands(d,(cc_reader){data,bands},width,height))return cc_fail(d,"invalid bands/cache layer");
    if(!cc_take(&r,subcodecs,&data)||!cc_subcodecs(d,(cc_reader){data,subcodecs},width,height)||r.n)return cc_fail(d,"invalid subcodec layer");
    if(flags&1){uint32_t *color=realloc(d->glyphs[glyph].color,count*4);if(!color)return cc_fail(d,"out of glyph memory");memcpy(color,d->pixels,count*4);d->glyphs[glyph]=(cc_glyph){color,(unsigned)count};}
    d->sequence++;*out=(const uint8_t *)d->pixels;return 1;
}
