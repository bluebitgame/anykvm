#include <math.h>
// Independent scalar reference for floating CDF 5/3 with either DWT layout.
// Test the half-precision boundary and all 12,288 cached quantized coefficients.
static void floatReferencePair(const float *v,uint size,uint i,bool reduced,float *low,float *high) {
    uint hi=reduced && size==64?31:size/2;
    if(reduced && size==64 && i==32){*low=2*v[63]-v[62];*high=0;return;}
    if(reduced && i==hi){
        if(size==64)*low=0.875f*v[62]+0.25f*v[61]-0.125f*v[60];
        else *low=0.75f*v[2*i]+0.5f*v[2*i-1]-0.25f*v[2*i-2];
        *high=0;return;
    }
    float even=v[2*i],odd=v[2*i+1],leftOdd=v[i?2*i-1:1];
    float leftEven=v[i?2*i-2:2],rightEven=v[!reduced && i==size/2-1?2*i:2*i+2];
    *high=0.5f*fmaf(-0.5f,even+rightEven,odd);
    *low=fmaf(-0.125f,leftEven+rightEven,fmaf(0.25f,leftOdd+odd,0.75f*even));
}
static void checkFloatingCoefficientsAt(bk_metal_progressive *p,const uint8_t *pixels,uint quant,bool first) {
    const float scale=exp2f(6.0f-(float)quant);double squaredError=0;uint count=0;
    const size_t bytes=bk_progressive_coefficient_bytes(1,1);
    id<MTLBuffer> readback=[p->device newBufferWithLength:bytes options:MTLResourceStorageModeShared];assert(readback);
    id<MTLCommandBuffer> command=[p->queue commandBuffer];id<MTLBlitCommandEncoder> blit=[command blitCommandEncoder];
    [blit copyFromBuffer:p->buffers[2] sourceOffset:0 toBuffer:readback destinationOffset:0 size:bytes];[blit endEncoding];
    char error[8192]={0};assert(!metal_wait(command,error,sizeof(error)));
    const uint32_t *actual=readback.contents;
    const float weights[3][3]={{0.299f,0.587f,0.114f},{-0.168935f,-0.331665f,0.50059f},{0.499813f,-0.418531f,-0.081282f}};
    for(uint component=0;component<3;component++) {
        float current[4096],verticalLow[4096],verticalHigh[4096],column[64];int expected[4096];
        for(uint i=0;i<4096;i++) {
            float v=pixels[4*i+1]*weights[component][1];
            v=fmaf(pixels[4*i+2],weights[component][0],v);v=fmaf(pixels[4*i],weights[component][2],v);
            if(!component)v-=128.0f;current[i]=v;
        }
        uint offset=0;
        for(uint level=0,size=64;level<3;level++) {
            bool reduced=p->reduce_enabled && first;uint hi=reduced && size==64?31:size/2,half=reduced?(size==64?33:(size+1)/2):size/2;
            uint hl=hi*half,lh=half*hi,hh=hi*hi;
            for(uint x=0;x<size;x++) {
                for(uint y=0;y<size;y++)column[y]=current[y*size+x];
                for(uint y=0;y<half;y++) {
                    floatReferencePair(column,size,y,reduced,&verticalLow[y*size+x],&verticalHigh[y*size+x]);
                    if(size==64) {
                        verticalLow[y*size+x]=(float)(_Float16)verticalLow[y*size+x];
                        verticalHigh[y*size+x]=(float)(_Float16)verticalHigh[y*size+x];
                    }
                }
            }
            for(uint y=0;y<half;y++)for(uint x=0;x<half;x++) {
                float ll,horizontalHigh,verticalLowValue,diagonal;floatReferencePair(verticalLow+y*size,size,x,reduced,&ll,&horizontalHigh);floatReferencePair(verticalHigh+y*size,size,x,reduced,&verticalLowValue,&diagonal);
                uint i=y*half+x;current[i]=ll;
                if(x<hi)expected[offset+y*hi+x]=(int)lrintf(horizontalHigh*scale);
                if(y<hi){expected[offset+hl+y*half+x]=(int)lrintf(verticalLowValue*scale);if(x<hi)expected[offset+hl+lh+y*hi+x]=(int)lrintf(diagonal*scale);}
            }
            offset+=hl+lh+hh;size=half;
        }
        for(uint i=0;i<(p->reduce_enabled && first?81u:64u);i++)expected[offset+i]=(int)lrintf(current[i]*scale);
        for(uint i=0;i<4096;i++) {
            int got=(int16_t)actual[bk_progressive_coefficient_index(0,component,i,1)];
            int error=abs(got-expected[i]);squaredError+=(double)error*error;count++;
            if(error>1 || abs(got)>5832){fprintf(stderr,"floating coefficient c=%u i=%u got=%d expected=%d\n",component,i,got,expected[i]);abort();}
        }
    }
    double rms=sqrt(squaredError/count);assert(rms<=0.25);
    [readback release];printf("floating coefficient reference reduced=%d first=%d quant=%u RMS=%.6f passed (12288 values, peak tolerance 1)\n",p->reduce_enabled,first,quant,rms);
}

static void checkFloatingCoefficients(bk_metal_progressive *p,const uint8_t *pixels) {checkFloatingCoefficientsAt(p,pixels,6,true);}
