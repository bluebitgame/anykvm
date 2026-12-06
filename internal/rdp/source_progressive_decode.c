//go:build cgo

#include "source_progressive_decode.h"
#include "source_progressive_kernel.h"

int bk_pg_decode(void *ref,void *history,const uint8_t *tile,size_t bytes,const uint8_t *base,size_t base_bytes,const uint8_t *prog,size_t prog_bytes,int reduced,int diff){
    return pg_decode((pg_reference *)ref,(pg_history *)history,tile,bytes,base,base_bytes,prog,prog_bytes,(unsigned)reduced,(unsigned)diff);
}
static int64_t pg_high(const int32_t *high,int i,int h,int final){if(final&&i>=h)return 0;return high[i<0?0:i>=h?h-1:i];}
static int64_t pg_even(const int32_t *low,const int32_t *high,int i,int l,int h,int final){if(i>=l)i=l-1;return low[i]-((pg_high(high,i-1,h,final)+pg_high(high,i,h,final)+1)>>1);}
static void pg_line(const int32_t *low,const int32_t *high,int32_t *dst,int size,int l,int h,int final){
    for(int i=0;i<size;i++){int k=i/2;int64_t v=pg_even(low,high,k,l,h,final);if(i&1)v=2*pg_high(high,k,h,final)+((v+pg_even(low,high,k+1,l,h,final))>>1);dst[i]=(int32_t)v;}
}
static void pg_inverse(int32_t *plane,int reduced){
    const int regular[3][4]={{16,8,8,3840},{32,16,16,3072},{64,32,32,0}};
    const int odd[3][4]={{17,9,8,3807},{33,17,16,3007},{64,33,31,0}};const int (*levels)[4]=reduced?odd:regular;
    int32_t tmp[4096],low[65],high[65],line[65];
    for(unsigned stage=0;stage<3;stage++){int size=levels[stage][0],l=levels[stage][1],h=levels[stage][2],final=reduced&&size==64,hl=l*h,hh=h*h;int32_t *block=plane+levels[stage][3];
        for(int y=0;y<l+h;y++){if(y<l)pg_line(block+2*hl+hh+y*l,block+y*h,tmp+y*size,size,l,h,final);else pg_line(block+hl+(y-l)*l,block+2*hl+(y-l)*h,tmp+y*size,size,l,h,final);}
        for(int x=0;x<size;x++){for(int y=0;y<l;y++)low[y]=tmp[y*size+x];for(int y=0;y<h;y++)high[y]=tmp[(l+y)*size+x];pg_line(low,high,line,size,l,h,final);for(int y=0;y<size;y++)block[y*size+x]=line[y];}
    }
}
static uint8_t pg_byte(int64_t value){return value<0?0:value>255?255:(uint8_t)value;}
void bk_pg_paint(const void *state,uint8_t *pixels,int width,int x,int y,int left,int top,int right,int bottom){
    const pg_reference *ref=(const pg_reference *)state;int32_t planes[3][4096];memcpy(planes,ref->coefficients,sizeof(planes));for(unsigned c=0;c<3;c++)pg_inverse(planes[c],ref->reduced);
    for(int row=top;row<bottom;row++)for(int col=left;col<right;col++){unsigned i=(unsigned)((row-y)*64+col-x);size_t k=((size_t)row*(unsigned)width+(unsigned)col)*4;
        int64_t yy=(int64_t)planes[0][i]+4096,cb=planes[1][i],cr=planes[2][i];pixels[k]=pg_byte((yy*65536+116130*cb)>>21);pixels[k+1]=pg_byte((yy*65536-22554*cb-46802*cr)>>21);pixels[k+2]=pg_byte((yy*65536+91881*cr)>>21);pixels[k+3]=255;
    }
}
int bk_pg_upload(const void *state,int x,int y,int left,int top,int right,int bottom,uintptr_t context,uintptr_t sink){
    const pg_reference *ref=(const pg_reference *)state;int32_t planes[3][4096];
    memcpy(planes,ref->coefficients,sizeof(planes));for(unsigned c=0;c<3;c++)pg_inverse(planes[c],ref->reduced);
    typedef int(*pg_sink)(void *,const int32_t *,unsigned,unsigned,unsigned,unsigned,unsigned,unsigned);
    return ((pg_sink)sink)((void *)context,&planes[0][0],x,y,left,top,right,bottom);
}
