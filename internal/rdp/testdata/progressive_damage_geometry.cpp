#include "../progressive_damage.h"
#include "../../gpuconv/progressive_layout.h"
#include <cassert>
#include <vector>
#include <cmath>
#include <algorithm>
int main() {
    const int sw=17,sh=9;bk_rfx_damage_state state={7,1,sw,sh};
    for(int rotation:{0,90,180,270})for(auto size:{std::pair<int,int>{65,67},{193,131},{1024,768},{8,8}}) {
        int width=size.first,height=size.second,dw=rotation%180?sh:sw,dh=rotation%180?sw:sh,fw=width,fh=height;
        if((int64_t)dw*fh>(int64_t)dh*fw)fh=(int64_t)dh*fw/dw;else fw=(int64_t)dw*fh/dh;
        fw=std::max(1,fw);fh=std::max(1,fh);int left=(width-fw)/2,top=(height-fh)/2;
        for(auto r:{bk_rfx_damage_rect{0,0,1,1},{8,4,9,5},{16,8,17,9}}) {
            bk_rfx_damage hint={7,1,2,sw,sh,1,&r,1,nullptr,0};
            std::vector<uint8_t> mask(((width+63)/64)*((height+63)/64));
            assert(bk_rfx_damage_candidates(mask.data(),&state,&hint,width,height,rotation,left,top,fw,fh,0));
            for(int y=top;y<top+fh;y++)for(int x=left;x<left+fw;x++) {
                double rx=(x-left+0.5)*dw/fw-0.5,ry=(y-top+0.5)*dh/fh-0.5,sx=rx,sy=ry;
                if(rotation==90){sx=ry;sy=sh-1-rx;}else if(rotation==180){sx=sw-1-rx;sy=sh-1-ry;}else if(rotation==270){sx=sw-1-ry;sy=rx;}
                for(int by=0;by<2;by++)for(int bx=0;bx<2;bx++) {
                    int px=std::clamp(int(std::floor(sx))+bx,0,sw-1),py=std::clamp(int(std::floor(sy))+by,0,sh-1);
                    if(px>=r.x0&&px<r.x1&&py>=r.y0&&py<r.y1)assert(mask[(y/64)*((width+63)/64)+x/64]);
                }
            }
            hint.previous=99;assert(!bk_rfx_damage_candidates(mask.data(),&state,&hint,width,height,rotation,left,top,fw,fh,0));
        }
    }
    uint32_t p[17]={193,131,0,0,193,131,0,0,193,131,0,2,2,0,11};
    assert(bk_progressive_surface_moves_validate(p,15));assert(bk_progressive_surface_comparisons(p)==2);
    p[14]=0;assert(!bk_progressive_surface_moves_validate(p,15));p[14]=12;assert(!bk_progressive_surface_moves_validate(p,15));
    p[12]=0;assert(bk_progressive_surface_moves_validate(p,13));assert(!bk_progressive_surface_comparisons(p));
    p[10]=1;assert(bk_progressive_surface_comparisons(p)==12);
}
