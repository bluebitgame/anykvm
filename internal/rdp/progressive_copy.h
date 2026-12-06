#ifndef ANYKVM_RFX_COPY_H
#define ANYKVM_RFX_COPY_H
#include "progressive_damage.h"

static int bk_rfx_copy_available(const bk_rfx_damage *d,const bk_rfx_damage_state *s) {
  return d && d->copy_present && s->stream && s->sequence &&
    d->stream==s->stream && d->copy_previous==s->sequence && d->sequence>s->sequence &&
    d->width==s->width && d->height==s->height && d->width>0 && d->height>0 &&
    d->width<=16384 && d->height<=16384;
}
/* Map exactly, then retain only complete destination tiles in output space. */
static int bk_rfx_copy_rectangle(bk_rfx_copy_rect *out,const bk_rfx_damage *d,int w,int h,int rotation) {
  if(!d || !d->copy_present || w<1 || h<1)return 0;
  int sw=d->width,sh=d->height;
  bk_rfx_copy_rect m=d->copy;
  if(sw<1||sh<1||sw>16384||sh>16384||m.width<1||m.height<1||m.width>sw||m.height>sh||
    m.source_x<0||m.source_y<0||m.destination_x<0||m.destination_y<0||
    m.source_x>sw-m.width||m.destination_x>sw-m.width||m.source_y>sh-m.height||m.destination_y>sh-m.height)return 0;
  if(rotation==90)m=(bk_rfx_copy_rect){sh-m.source_y-m.height,m.source_x,sh-m.destination_y-m.height,m.destination_x,m.height,m.width};
  else if(rotation==180)m=(bk_rfx_copy_rect){sw-m.source_x-m.width,sh-m.source_y-m.height,sw-m.destination_x-m.width,sh-m.destination_y-m.height,m.width,m.height};
  else if(rotation==270)m=(bk_rfx_copy_rect){m.source_y,sw-m.source_x-m.width,m.destination_y,sw-m.destination_x-m.width,m.height,m.width};
  else if(rotation!=0)return 0;
  if(rotation==90||rotation==270){int t=sw;sw=sh;sh=t;}
  int fw=w,fh=h;
  if((int64_t)sw*h>(int64_t)sh*w)fh=(int64_t)sh*w/sw;else fw=(int64_t)sw*h/sh;
  if(fw<1)fw=1;if(fh<1)fh=1;
  int v[6]={m.source_x,m.source_y,m.destination_x,m.destination_y,m.width,m.height};
  for(int i=0;i<6;i++){int den=i%2?sh:sw;int64_t n=(int64_t)v[i]*(i%2?fh:fw);if(n%den)return 0;v[i]=n/den;}
  if(v[4]<1||v[5]<1||(v[0]==v[2]&&v[1]==v[3]))return 0;
  bk_rfx_copy_rect mapped={v[0]+(w-fw)/2,v[1]+(h-fh)/2,v[2]+(w-fw)/2,v[3]+(h-fh)/2,v[4],v[5]};
  int x0=(mapped.destination_x+63)/64*64,y0=(mapped.destination_y+63)/64*64;
  int x1=(mapped.destination_x+mapped.width)/64*64,y1=(mapped.destination_y+mapped.height)/64*64;
  if(x0>=x1||y0>=y1)return 0;
  mapped.source_x+=x0-mapped.destination_x;mapped.source_y+=y0-mapped.destination_y;
  mapped.destination_x=x0;mapped.destination_y=y0;mapped.width=x1-x0;mapped.height=y1-y0;
  *out=mapped;
  return 1;
}
static void bk_rfx_copy_candidates_rotated(uint32_t *xy,const bk_rfx_damage *d,int w,int h,int rotation) {
  int cols=(w+63)/64;
  memset(xy,255,(size_t)cols*((h+63)/64)*8);
  bk_rfx_copy_rect m;
  if(!bk_rfx_copy_rectangle(&m,d,w,h,rotation))return;
  for(int y=(m.destination_y+63)/64*64;y+64<=m.destination_y+m.height;y+=64)
    for(int x=(m.destination_x+63)/64*64;x+64<=m.destination_x+m.width;x+=64){
      size_t i=((y/64)*cols+x/64)*2;
      xy[i]=m.source_x+x-m.destination_x;xy[i+1]=m.source_y+y-m.destination_y;
    }
}
static void bk_rfx_copy_candidates(uint32_t *xy,const bk_rfx_damage *d,int w,int h) {
  bk_rfx_copy_candidates_rotated(xy,d,w,h,0);
}
static int bk_rfx_trusted_candidates(uint32_t *xy,const bk_rfx_damage *d,
    const bk_rfx_damage_state *s,int w,int h,int rotation) {
  if(!d||!d->trust_full_tiles||!bk_rfx_copy_available(d,s))return 0;
  bk_rfx_copy_candidates_rotated(xy,d,w,h,rotation);return 1;
}
#endif
