#import "../progressive_darwin.m"
#include <assert.h>

// Check sampled edge tiles, both input formats and coefficient reuse against
// the independent resident-input path, including SIMPLE's compact cache mapping.
static void checkFrame(NSData *shader,NSData *surface,bool nv12,uint32_t quality,uint32_t quant,uint32_t rotation,bool direct,bool reduced) {
    char error[8192]={0};
    bk_metal_progressive *p=bk_metal_progressive_new_options(shader.bytes,shader.length,reduced,error,sizeof(error));assert(p);
    if(bk_metal_progressive_surface_init(p,surface.bytes,surface.length,error,sizeof(error))) {
        fprintf(stderr,"surface initialization: %s\n",error);abort();
    }
    bk_metal_progressive *oracle=bk_metal_progressive_new_options(shader.bytes,shader.length,reduced,error,sizeof(error));assert(oracle);
    uint32_t sw=130,sh=70,w=131,h=73,n=6;
    if(direct){assert(!nv12 && !rotation);w=sw;h=sh;}
    CVPixelBufferRef image=NULL;NSDictionary *attrs=@{(id)kCVPixelBufferIOSurfacePropertiesKey:@{}};
    assert(!CVPixelBufferCreate(NULL,sw,sh,nv12?kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange:kCVPixelFormatType_32BGRA,(CFDictionaryRef)attrs,&image));
    CVPixelBufferLockBaseAddress(image,0);
    uint8_t *data=nv12?CVPixelBufferGetBaseAddressOfPlane(image,0):CVPixelBufferGetBaseAddress(image);
    size_t stride=nv12?CVPixelBufferGetBytesPerRowOfPlane(image,0):CVPixelBufferGetBytesPerRow(image);
    for(uint32_t y=0;y<sh;y++)for(uint32_t x=0;x<sw;x++) {
        uint32_t v=0xff000000|((x*3+y*7)&255)|(((x*19+y*5)&255)<<8)|(((x*11+y*17)&255)<<16);
        if(direct) {
            // Saturated alternating colors exercise signed lifting and quality
            // truncation in the unscaled pipeline, including partial edge tiles.
            const uint32_t colors[]={0xff000000,0xffffffff,0xffff00ff,0xff00ff00};
            v=colors[(x+2*y)&3];
        }
        if(nv12)data[y*stride+x]=16+(v&255)*219/255;else memcpy(data+y*stride+x*4,&v,4);
    }
    if(nv12) {
        uint8_t *uv=CVPixelBufferGetBaseAddressOfPlane(image,1);size_t pitch=CVPixelBufferGetBytesPerRowOfPlane(image,1);
        for(uint32_t y=0;y<sh/2;y++)for(uint32_t x=0;x<sw/2;x++){uv[y*pitch+x*2]=64+(x*3+y*7)%128;uv[y*pitch+x*2+1]=64+(x*5+y)%128;}
    }
    CVPixelBufferUnlockBaseAddress(image,0);
    uint32_t params[12]={sw,sh,0,rotation,w,h,0,0,w,h,0,0};
    uint8_t *packed=NULL;size_t frameBytes=(size_t)w*h*12;
    for(uint32_t stage=0;stage<(quality==50?3u:1u);stage++) {
        bk_metal_job *jobs[3]={0};
        if(bk_metal_frame_submit(p,stage?0:(uintptr_t)image,stage?NULL:params,stage?0:12,quant,stage?8:0,quality|(nv12?1u<<16:0),jobs,error,sizeof(error))){fprintf(stderr,"%s\n",error);abort();}
        // FIRST uses zero refinement budget. Idle submits all phases, but only
        // the single quality captured at analysis time can be selected.
        uint8_t *out=NULL;size_t bytes=0;uint32_t lengths[48]={0},indices[6]={0};
        for(uint32_t job=0;job<3;job++)if(jobs[job]) {
            uint8_t *value=NULL;size_t size=0;uint32_t sizes[48]={0};
            if(bk_metal_job_wait(jobs[job],&value,&size,sizes,error,sizeof(error))){fprintf(stderr,"%s\n",error);abort();}
            if(job==stage){out=value;bytes=size;memcpy(lengths,sizes,sizeof(lengths));assert(bk_metal_job_selection(jobs[job],indices,NULL)==n);}else free(value);
        }
        if(!stage) {
            id<MTLBuffer> readback=[p->device newBufferWithLength:frameBytes options:MTLResourceStorageModeShared];
            id<MTLCommandBuffer> command=[p->queue commandBuffer];id<MTLBlitCommandEncoder> blit=[command blitCommandEncoder];
            [blit copyFromBuffer:p->analyzer.previous sourceOffset:0 toBuffer:readback destinationOffset:0 size:frameBytes];[blit endEncoding];assert(!metal_wait(command,error,sizeof(error)));
            packed=malloc(frameBytes);memcpy(packed,readback.contents,frameBytes);
            oracle->analyzer.prepared=oracle->analyzer.committed=1;oracle->analyzer.width=w;oracle->analyzer.height=h;
            oracle->analyzer.previous=[oracle->device newBufferWithBytes:packed length:frameBytes options:MTLResourceStorageModeShared];
            [readback release];
        }
        uint32_t metadata[16]={n,nv12,quant,quality==100?0:0x100+stage,stage?2:quality==100?0:1,n};
        if(!stage){metadata[6]=w*4;metadata[7]=h;}for(uint32_t i=0;i<n;i++)metadata[8+i]=indices[i];
        uint8_t *expected=NULL;size_t expectedBytes=0;uint32_t expectedLengths[48]={0};
        if(bk_metal_progressive_run_tiles(oracle,packed,4,metadata,16,&expected,&expectedBytes,expectedLengths,error,sizeof(error))){fprintf(stderr,"%s\n",error);abort();}
        if(nv12 && !stage) {
            // Equivalent float evaluation orders may move a quantized value by
            // one. Check every coefficient, then validate entropy against the
            // exact retained cache rather than requiring bit-identical math.
            size_t cacheBytes=(size_t)n*12288*4;
            id<MTLBuffer> caches[2];bk_metal_progressive *encoders[2]={p,oracle};
            for(int j=0;j<2;j++) {
                caches[j]=[encoders[j]->device newBufferWithLength:cacheBytes options:MTLResourceStorageModeShared];
                id<MTLCommandBuffer> command=[encoders[j]->queue commandBuffer];id<MTLBlitCommandEncoder> blit=[command blitCommandEncoder];
                [blit copyFromBuffer:encoders[j]->buffers[2] sourceOffset:0 toBuffer:caches[j] destinationOffset:0 size:cacheBytes];[blit endEncoding];assert(!metal_wait(command,error,sizeof(error)));
            }
            const uint32_t *actual=caches[0].contents,*reference=caches[1].contents;
            for(size_t i=0;i<(size_t)n*12288;i++)assert(abs((int16_t)actual[i]-(int16_t)reference[i])<=1);
            id<MTLCommandBuffer> command=[oracle->queue commandBuffer];id<MTLBlitCommandEncoder> blit=[command blitCommandEncoder];
            [blit copyFromBuffer:caches[0] sourceOffset:0 toBuffer:oracle->buffers[2] destinationOffset:0 size:cacheBytes];[blit endEncoding];assert(!metal_wait(command,error,sizeof(error)));
            free(expected);expected=NULL;
            assert(!bk_metal_progressive_run_tiles(oracle,packed,4,metadata,16,&expected,&expectedBytes,expectedLengths,error,sizeof(error)));
            for(int j=0;j<2;j++)[caches[j] release];
        }
        assert(bytes==expectedBytes && !memcmp(out,expected,bytes));assert(!memcmp(lengths,expectedLengths,n*6*4));
        free(out);free(expected);for(int j=0;j<3;j++)if(jobs[j])bk_metal_job_recycle(p,jobs[j]);
    }
    free(packed);CFRelease(image);bk_metal_progressive_free(p);bk_metal_progressive_free(oracle);
    printf("format=%s quality=%u quant=%u rotation=%u direct=%d parity passed\n",nv12?"NV12":"BGRA",quality,quant,rotation,direct);
}
int main(int argc,const char **argv){@autoreleasepool {
    assert(argc==3 || argc==4);bool reduced=argc==4;NSData *shader=[NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[1]]];NSData *surface=[NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[2]]];
    for(int format=0;format<1;format++)for(int q=0;q<2;q++)for(int quant=6;quant<=15;quant+=9)checkFrame(shader,surface,format,q?100:50,quant,q?90:0,false,reduced);
    for(int q=0;q<2;q++)for(int quant=6;quant<=15;quant+=9)checkFrame(shader,surface,false,q?100:50,quant,0,true,reduced);
    for(int q=0;q<2;q++)for(int angle=180;angle<=270;angle+=90)checkFrame(shader,surface,false,q?100:50,6,angle,false,reduced);
    return 0;
}}
