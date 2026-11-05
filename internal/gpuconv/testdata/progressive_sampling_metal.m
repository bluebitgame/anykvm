#import "../progressive_darwin.m"
#include <assert.h>
#include <math.h>

static uint32_t sourcePixel(uint x,uint y) {
    return ((x*73+y*151+x*y*5)&255)|(((x*29+y*43+x*y*7)&255)<<8)|
        (((x*113+y*19+x*y*11)&255)<<16)|(((x+y)&255)<<24);
}
static uint32_t referencePixel(const uint32_t *p,uint x,uint y) {
    if(x<p[6]||y<p[7]||x>=p[6]+p[8]||y>=p[7]+p[9])return 0xff000000u;
    bool swap=p[3]==90||p[3]==270;
    double rw=swap?p[1]:p[0],rh=swap?p[0]:p[1];
    double rx=((double)(x-p[6])+0.5)*rw/p[8]-0.5;
    double ry=((double)(y-p[7])+0.5)*rh/p[9]-0.5;
    double sx=rx,sy=ry;
    if(p[3]==90){sx=ry;sy=p[1]-1-rx;}
    else if(p[3]==180){sx=p[0]-1-rx;sy=p[1]-1-ry;}
    else if(p[3]==270){sx=p[0]-1-ry;sy=rx;}
    int x0=(int)floor(sx),y0=(int)floor(sy),x1=x0+1,y1=y0+1;
    double wx=sx-x0,wy=sy-y0;uint32_t corners[4],pixel=0xff000000u;
    bool black=p[6] || p[7] || p[8]!=p[4] || p[9]!=p[5];
    int xs[4]={x0,x1,x0,x1},ys[4]={y0,y0,y1,y1};
    // Linear clamp-to-zero blends black border texels; mirror repeats the
    // endpoint for the one-texel footprint of valid image coordinates.
    for(int i=0;i<4;i++) {
        bool outside=xs[i]<0 || ys[i]<0 || xs[i]>=(int)p[0] || ys[i]>=(int)p[1];
        corners[i]=black && outside?0:sourcePixel(MAX(0,MIN(xs[i],(int)p[0]-1)),MAX(0,MIN(ys[i],(int)p[1]-1)));
    }
    for(uint c=0;c<3;c++) {
        double top=((corners[0]>>(c*8))&255)*(1-wx)+((corners[1]>>(c*8))&255)*wx;
        double bottom=((corners[2]>>(c*8))&255)*(1-wx)+((corners[3]>>(c*8))&255)*wx;
        pixel|=(uint32_t)floor(top*(1-wy)+bottom*wy+0.5)<<(c*8);
    }
    return pixel;
}
static uint32_t *sampleFrame(bk_metal_progressive *p,CVPixelBufferRef image,uint32_t *params) {
    char error[8192]={0};bk_metal_job *jobs[3]={0};
    if(bk_metal_frame_submit(p,(uintptr_t)image,params,12,6,0,100,jobs,error,sizeof(error))) {
        fprintf(stderr,"sample submission: %s\n",error);abort();
    }
    uint32_t n=((params[4]+63)/64)*((params[5]+63)/64);
    for(uint stage=0;stage<3;stage++)if(jobs[stage]) {
        uint8_t *out=NULL;size_t bytes=0;uint32_t *lengths=calloc(MAX(48,n*6),4);
        if(bk_metal_job_wait(jobs[stage],&out,&bytes,lengths,error,sizeof(error))) {
            fprintf(stderr,"sample completion: %s\n",error);abort();
        }
        free(out);free(lengths);bk_metal_job_recycle(p,jobs[stage]);
    }
    size_t bytes=(size_t)params[4]*params[5]*12;
    id<MTLBuffer> readback=[p->device newBufferWithLength:bytes options:MTLResourceStorageModeShared];assert(readback);
    id<MTLCommandBuffer> command=[p->queue commandBuffer];id<MTLBlitCommandEncoder> blit=[command blitCommandEncoder];
    [blit copyFromBuffer:p->analyzer.previous sourceOffset:0 toBuffer:readback destinationOffset:0 size:bytes];[blit endEncoding];
    assert(!metal_wait(command,error,sizeof(error)));
    uint32_t *result=malloc(bytes/3);assert(result);const float *rgb=readback.contents;
    for(size_t i=0;i<bytes/12;i++)result[i]=0xff000000u|((uint)lrintf(rgb[i*3]*255)<<16)|((uint)lrintf(rgb[i*3+1]*255)<<8)|(uint)lrintf(rgb[i*3+2]*255);[readback release];return result;
}
int main(int argc,const char **argv){@autoreleasepool {
    assert(argc==3);NSData *shader=[NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[1]]];
    NSData *surface=[NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[2]]];
    CVPixelBufferRef image=NULL;NSDictionary *attrs=@{(id)kCVPixelBufferIOSurfacePropertiesKey:@{},(id)kCVPixelBufferMetalCompatibilityKey:@YES};
    assert(!CVPixelBufferCreate(NULL,67,65,kCVPixelFormatType_32BGRA,(CFDictionaryRef)attrs,&image));
    CVPixelBufferLockBaseAddress(image,0);uint8_t *data=CVPixelBufferGetBaseAddress(image);size_t stride=CVPixelBufferGetBytesPerRow(image);
    for(uint y=0;y<65;y++)for(uint x=0;x<67;x++){uint32_t pixel=sourcePixel(x,y);memcpy(data+y*stride+x*4,&pixel,4);}
    CVPixelBufferUnlockBaseAddress(image,0);

    {
        char error[8192]={0};bk_metal_progressive *p=bk_metal_progressive_new(shader.bytes,shader.length,error,sizeof(error));assert(p);
        if(bk_metal_progressive_surface_init(p,surface.bytes,surface.length,error,sizeof(error))){fprintf(stderr,"sample initialization: %s\n",error);abort();}
        for(uint rotation=0;rotation<4;rotation++)for(uint mode=0;mode<5;mode++) {
            uint rw=rotation%2?65:67,rh=rotation%2?67:65;
            uint32_t params[12]={67,65,0,rotation*90,rw,rh,0,0,rw,rh,1,0};
            if(mode==1){params[4]=params[8]=47;params[5]=params[9]=39;}
            if(mode==2){params[4]=params[8]=101;params[5]=params[9]=83;}
            if(mode==3){params[4]=101;params[5]=97;params[6]=7;params[7]=9;params[8]=87;params[9]=79;}
            if(mode==4){params[4]=rw+8;params[5]=rh+6;params[6]=4;params[7]=3;}
            uint32_t *pixels=sampleFrame(p,image,params);uint maximum=0,differences=0;
            for(uint y=0;y<params[5];y++)for(uint x=0;x<params[4];x++) {
                uint32_t actual=pixels[y*params[4]+x],expected=referencePixel(params,x,y);assert((actual>>24)==255);
                if((mode==0||mode==4)&&actual!=expected&&!differences)
                    fprintf(stderr,"ratio-1 mismatch rotation=%u mode=%u x=%u y=%u actual=%08x expected=%08x\n",rotation*90,mode,x,y,actual,expected);
                for(uint c=0;c<3;c++) {
                    uint delta=abs((int)((actual>>(c*8))&255)-(int)((expected>>(c*8))&255));
                    maximum=MAX(maximum,delta);differences+=delta!=0;
                }
            }
            // Ratio 1, including all rotations and letterboxing, must be exact.
            // Scaled pixels may differ slightly from ideal real-valued bilinear
            // interpolation because the hardware quantizes filter weights.
            assert(maximum<=(mode==0||mode==4?0u:2u));
            free(pixels);
            printf("rotation=%u mode=%u max_channel_error=%u differing_channels=%u passed\n",rotation*90,mode,maximum,differences);
        }
        bk_metal_progressive_free(p);
    }
    CFRelease(image);return 0;
}}
