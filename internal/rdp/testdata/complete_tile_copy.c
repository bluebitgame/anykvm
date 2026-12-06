#include <assert.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>
#include "progressive_copy.h"

static void expect(bk_rfx_damage *d,int w,int h,int rotation,int sx,int sy,int dx,int dy,int width,int height) {
  bk_rfx_copy_rect m;
  assert(bk_rfx_copy_rectangle(&m,d,w,h,rotation));
  assert(m.source_x==sx && m.source_y==sy && m.destination_x==dx && m.destination_y==dy && m.width==width && m.height==height);
  assert((m.destination_x%64)==0 && (m.destination_y%64)==0 && (m.width%64)==0 && (m.height%64)==0);
}
int main(void) {
  bk_rfx_damage d={.width=384,.height=256,.copy_present=1,.copy={13,17,46,29,201,139}};
  expect(&d,384,256,0,31,52,64,64,128,64);
  expect(&d,256,384,90,140,31,128,64,64,128);
  expect(&d,768,512,0,62,40,128,64,320,256);
  expect(&d,800,512,0,62,40,128,64,320,256);
  uint32_t xy[6*4*2];bk_rfx_copy_candidates(xy,&d,384,256);
  unsigned count=0;for(unsigned i=0;i<24;i++)if(xy[i*2]!=UINT32_MAX){count++;assert(i==7||i==8);}
  assert(count==2);
  d.copy=(bk_rfx_copy_rect){13,17,20,26,101,79};
  bk_rfx_copy_rect m;assert(!bk_rfx_copy_rectangle(&m,&d,384,256,0));
  puts("PASS: native complete-Tile Copy, displacement, rotation, scaling, letterbox and empty interior");
  return 0;
}
