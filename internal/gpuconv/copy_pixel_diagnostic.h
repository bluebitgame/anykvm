#ifndef BK_COPY_PIXEL_DIAGNOSTIC_H
#define BK_COPY_PIXEL_DIAGNOSTIC_H
#include <stdint.h>
#include <stddef.h>
typedef struct {
    unsigned mismatch, same_position_mismatch, interior, quadrant[4], max_delta;
    unsigned left, top, right, bottom, first_x, first_y;
    uint32_t first_current, first_source;
} bk_copy_pixel_difference;
// Diagnostics use the same RGB-only equality rule as the Copy shader.
static bk_copy_pixel_difference bk_copy_pixel_compare(const uint8_t *current,
    const uint8_t *source,const uint8_t *same,size_t stride) {
    bk_copy_pixel_difference d={0};d.left=d.top=64;
    for(unsigned y=0;y<64;y++)for(unsigned x=0;x<64;x++) {
        const uint8_t *a=current+y*stride+x*4,*b=source+y*stride+x*4,*c=same+y*stride+x*4;
        unsigned different=0,unchanged=0;
        for(unsigned k=0;k<3;k++) {
            unsigned delta=a[k]>b[k]?a[k]-b[k]:b[k]-a[k];
            if(delta>d.max_delta)d.max_delta=delta;
            different|=delta;unchanged|=a[k]^c[k];
        }
        d.same_position_mismatch+=unchanged!=0;
        if(!different)continue;
        if(!d.mismatch){d.first_x=x;d.first_y=y;
            d.first_current=a[0]|((uint32_t)a[1]<<8)|((uint32_t)a[2]<<16);
            d.first_source=b[0]|((uint32_t)b[1]<<8)|((uint32_t)b[2]<<16);}
        d.mismatch++;d.quadrant[(y>=32)*2+(x>=32)]++;
        d.interior+=x>=8&&x<56&&y>=8&&y<56;
        if(x<d.left)d.left=x;if(y<d.top)d.top=y;
        if(x+1>d.right)d.right=x+1;if(y+1>d.bottom)d.bottom=y+1;
    }
    return d;
}
#endif
