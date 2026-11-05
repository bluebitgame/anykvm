#import "../progressive_darwin.m"
#include <assert.h>

static CVPixelBufferRef picture(int variant) {
    CVPixelBufferRef image=NULL;
    NSDictionary *attrs=@{(id)kCVPixelBufferIOSurfacePropertiesKey:@{}};
    assert(!CVPixelBufferCreate(NULL,130,70,kCVPixelFormatType_32BGRA,(CFDictionaryRef)attrs,&image));
    CVPixelBufferLockBaseAddress(image,0);
    uint8_t *data=CVPixelBufferGetBaseAddress(image);size_t stride=CVPixelBufferGetBytesPerRow(image);
    for(uint y=0;y<70;y++)for(uint x=0;x<130;x++) {
        uint sx=variant==3 && x>=64 && x<128 && y<64?x-64:x;
        uint32_t v=((sx*3+y*7)&255)|(((sx*19+y*5)&255)<<8)|(((sx*11+y*17)&255)<<16)|0xff000000;
        if(variant==1 && x==129 && y==69)v^=63;
        if(variant==2)v=0xff234567;
        memcpy(data+y*stride+x*4,&v,4);
    }
    CVPixelBufferUnlockBaseAddress(image,0);return image;
}
static void finish(bk_metal_progressive **p,bk_metal_job *jobs[2][3],uint tiles) {
    char error[8192]={0};
    for(int phase=0;phase<3;phase++) {
        assert((jobs[0][phase]!=NULL)==(jobs[1][phase]!=NULL));if(!jobs[0][phase])continue;
        uint8_t *data[2]={0};size_t bytes[2]={0};uint32_t lengths[2][48]={0},ids[2][6]={0},counts[2]={0};
        for(int strategy=0;strategy<2;strategy++) {
            if(bk_metal_job_wait(jobs[strategy][phase],&data[strategy],&bytes[strategy],lengths[strategy],error,sizeof(error))) {
                fprintf(stderr,"completion: %s\n",error);abort();
            }
            counts[strategy]=bk_metal_job_selection(jobs[strategy][phase],ids[strategy],NULL);
        }
        assert(counts[0]==counts[1]&&bytes[0]==bytes[1]);
        assert(!memcmp(lengths[0],lengths[1],counts[0]*6*4));
        assert(!memcmp(ids[0],ids[1],counts[0]*4));
        assert(!bytes[0]||!memcmp(data[0],data[1],bytes[0]));
        free(data[0]);free(data[1]);
    }
    uint32_t plans[2][15]={0};
    for(int strategy=0;strategy<2;strategy++)bk_metal_job_selection(jobs[strategy][0],NULL,plans[strategy]);
    assert(!memcmp(plans[0],plans[1],(tiles*2+3)*4));
    for(int strategy=0;strategy<2;strategy++)for(int phase=0;phase<3;phase++)
        if(jobs[strategy][phase])bk_metal_job_recycle(p[strategy],jobs[strategy][phase]);
}
static void submit(bk_metal_progressive **p,bk_metal_job *jobs[2][3],CVPixelBufferRef image,uint32_t *params,size_t words,uint first,uint budget,bool immutable) {
    char error[8192]={0};
    for(int strategy=0;strategy<2;strategy++) {
        int result=strategy && immutable?bk_metal_frame_submit_snapshot(p[strategy],(uintptr_t)image,params,words,6,budget,first,jobs[strategy],error,sizeof(error)):
            bk_metal_frame_submit(p[strategy],(uintptr_t)image,params,words,6,budget,first,jobs[strategy],error,sizeof(error));
        if(result){fprintf(stderr,"submission: %s\n",error);abort();}
    }
}
// Delay analysis past encoder destruction after a SIMPLE pipeline fails.
// The queue retains its work, and Core Video mappings must retain their cache.
static void close_after_failed_submit(NSData *shader, NSData *surface) {
    char error[1024] = {0};
    bk_metal_progressive *p = bk_metal_progressive_new(shader.bytes, shader.length, error, sizeof(error));
    assert(p && !bk_metal_progressive_surface_init(p, surface.bytes, surface.length, error, sizeof(error)));
    id<MTLCommandQueue> queue = [p->queue retain];
    id<MTLSharedEvent> gate = [p->device newSharedEvent];
    id<MTLCommandBuffer> hold = [queue commandBuffer];
    [hold encodeWaitForEvent:gate value:1];
    [hold commit];

    CVPixelBufferRef image = picture(0);
    uint32_t params[12] = {130,70,0,0,132,70,1,0,130,70,1,0};
    bk_metal_job *jobs[3] = {0};
    // Bordered input selects this SIMPLE pipeline after analysis is queued.
    [p->source_transform[2] release];
    p->source_transform[2] = nil;
    assert(bk_metal_frame_submit_snapshot(p,(uintptr_t)image,params,12,6,0,100,jobs,error,sizeof(error)) < 0);
    assert(!jobs[0] && !jobs[1] && !jobs[2]);
    CFRelease(image);
    bk_metal_progressive_free(p);
    gate.signaledValue = 1;
    assert(!metal_wait([queue commandBuffer],error,sizeof(error)));
    [gate release];
    [queue release];
}

int main(int argc,const char **argv){@autoreleasepool {
    assert(argc==3);NSData *shader=[NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[1]]];
    NSData *surface=[NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[2]]];
    close_after_failed_submit(shader, surface);
    for(int private=0;private<2;private++) {
        bk_metal_progressive *p[2]={0};char error[8192]={0};
        for(int i=0;i<2;i++) {
            p[i]=bk_metal_progressive_new(shader.bytes,shader.length,error,sizeof(error));assert(p[i]);
            assert(!bk_metal_progressive_surface_init(p[i],surface.bytes,surface.length,error,sizeof(error)));
            p[i]->private_output=p[i]->private_status=private;
        }
        // Hold both queues while four immutable capture graphs are submitted.
        // No intermediate wait can complete until all submissions return.
        id<MTLSharedEvent> gates[2];
        for(int i=0;i<2;i++) {
            gates[i]=[p[i]->device newSharedEvent];id<MTLCommandBuffer> gate=[p[i]->queue commandBuffer];
            [gate encodeWaitForEvent:gates[i] value:1];[gate commit];
        }
        bk_metal_job *queued[4][2][3]={0};
        uint32_t params[24]={130,70,0,0,130,70,0,0,130,70,0,0};
        for(int frame=0;frame<4;frame++) {
            CVPixelBufferRef image=picture(frame/2);
            submit(p,queued[frame],image,params,12,50,8,true);
            assert(p[1]->baseline_pixel==image && p[1]->baseline_texture);
            assert(!p[1]->analyzer.current && !p[1]->analyzer.previous);
            CFRelease(image); // Both the command and next comparison own leases.
        }
        for(int i=0;i<2;i++){gates[i].signaledValue=1;[gates[i] release];}
        for(int frame=0;frame<4;frame++)finish(p,queued[frame],6);
        bk_metal_job *jobs[2][3]={0};
        submit(p,jobs,NULL,NULL,0,50,8,true);finish(p,jobs,6);
        // Invalid parameters cannot replace the retained snapshot.
        CVPixelBufferRef kept=p[1]->baseline_pixel;
        uint32_t bad[12]={0};bk_metal_job *unused[3]={0};
        assert(bk_metal_frame_submit_snapshot(p[1],(uintptr_t)kept,bad,12,6,0,100,unused,error,sizeof(error))<0);
        assert(p[1]->baseline_pixel==kept);
        for(int step=0;step<7;step++) {
            params[3]=step==3?180:0;params[4]=params[8]=step==2?129:130;
            params[10]=step==5;params[11]=step==1;
            for(int i=12;i<24;i++)params[i]=0xffffffff;
            if(step==1){params[14]=0;params[15]=0;}
            CVPixelBufferRef image=picture(step==1?3:step==6?2:0);
            bool immutable=step!=4;
            submit(p,jobs,image,params,params[11]?24:12,100,0,immutable);
            bool retained=immutable && step!=2 && step!=3;
            assert((p[1]->baseline_pixel!=NULL)==retained);
            assert(retained?(!p[1]->analyzer.current&&!p[1]->analyzer.previous):(p[1]->analyzer.current&&p[1]->analyzer.previous));
            CFRelease(image);finish(p,jobs,6);
        }
        for(int i=0;i<2;i++)bk_metal_progressive_free(p[i]);
        printf("private=%d retained snapshots: queued FIRST/UPGRADE, exact bytes, edges, idle, copy, refresh and fallback transitions passed\n",private);
    }
    return 0;
}}
