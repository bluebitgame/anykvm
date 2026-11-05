#include <algorithm>
#include <cassert>
#include <cstdint>
using uint=uint32_t;
using std::min;using std::clamp;
uint width=7,height=5,rotation=0,ow=7,oh=5;
uint cropX=11,cropY=13,fitX=0,fitY=0,fitW=7,fitH=5;
#define BK_SAMPLE_OUT(name) uint &name
#define BK_SAMPLE_WIDTH width
#define BK_SAMPLE_HEIGHT height
#define BK_SAMPLE_ROTATION rotation
#define BK_SAMPLE_OUTPUT_WIDTH ow
#define BK_SAMPLE_OUTPUT_HEIGHT oh
#define BK_SAMPLE_CROP_X cropX
#define BK_SAMPLE_CROP_Y cropY
#define BK_SAMPLE_FIT_X fitX
#define BK_SAMPLE_FIT_Y fitY
#define BK_SAMPLE_FIT_WIDTH fitW
#define BK_SAMPLE_FIT_HEIGHT fitH
// A constant field makes bilinear preservation and black letterboxing exact.
#define BK_SAMPLE_READ(x,y) 0x00395a7b
#define BK_PIXEL_SAMPLER_SHADER(...) __VA_ARGS__
#include "../pixel_sampler.h"

int main() {
    // Labeled 3x2 corners after each clockwise display rotation. Crop origin
    // and edge replication must be applied in unrotated source coordinates.
    width=3;height=2;
    const uint corners[4][8]={
        {0,0,2,0,0,1,2,1}, {0,1,0,0,2,1,2,0},
        {2,1,0,1,2,0,0,0}, {2,0,2,1,0,0,0,1}};
    for(uint r=0;r<4;r++) {
        rotation=r*90;ow=r%2?2:3;oh=r%2?3:2;
        for(uint i=0;i<4;i++) {
            uint x,y;sampleNearest(i%2?ow-1:0,i/2?oh-1:0,x,y);
            assert(x==cropX+corners[r][i*2]&&y==cropY+corners[r][i*2+1]);
        }
        uint a,b,x,y;sampleNearest(ow-1,oh-1,a,b);sampleNearest(ow+15,oh+15,x,y);assert(a==x&&b==y);
    }
    rotation=0;width=5;height=3;ow=3;oh=2;
    const uint xs[]={0,2,4},ys[]={0,2};
    for(uint j=0;j<oh;j++)for(uint i=0;i<ow;i++) {
        uint x,y;sampleNearest(i,j,x,y);assert(x==cropX+xs[i]&&y==cropY+ys[j]);
    }
    cropX=cropY=0;fitX=2;fitY=1;fitW=8;fitH=7;
    for(uint y=0;y<10;y++)for(uint x=0;x<12;x++)
        assert(fittedPixel(x,y)==(x>=2&&x<10&&y>=1&&y<8?0xff395a7b:0xff000000));
}
