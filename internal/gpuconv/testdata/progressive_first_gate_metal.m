// Instrument ICT stores, not elapsed time: no non-FIRST tile may convert color.
#define main snapshot_fixture_main
#include "progressive_snapshot_metal.m"
#undef main

static void checkGate(NSData *shader,NSData *surface,bool immutable,uint first) {
    enum { Tiles=6, Counter=Tiles*3*128 };
    NSString *text=[[[NSString alloc] initWithData:surface encoding:NSUTF8StringEncoding] autorelease];
    NSString *counter=[NSString stringWithFormat:@"atomic_fetch_add_explicit(reinterpret_cast<device atomic_uint *>(info)+%u,1u,memory_order_relaxed)",Counter];
    NSString *sourceProbe=[NSString stringWithFormat:@"#define floatVerticalPrepare(...) (%@,floatVerticalPrepare(__VA_ARGS__))\n#define sourceComponent(...) (%@,sourceComponent(__VA_ARGS__))\nkernel void progressiveSourceTransform(",counter,counter];
    text=[text stringByReplacingOccurrencesOfString:@"kernel void progressiveSourceTransform(" withString:sourceProbe];
    NSData *instrumented=[text dataUsingEncoding:NSUTF8StringEncoding];
    char error[8192]={0};bk_metal_progressive *p=bk_metal_progressive_new(shader.bytes,shader.length,error,sizeof(error));assert(p);
    if(bk_metal_progressive_surface_init(p,instrumented.bytes,instrumented.length,error,sizeof(error))) {fprintf(stderr,"%s\n",error);abort();}


    const int variants[]={0,0,0,3,1,2,0};
    for(uint step=0;step<sizeof(variants)/sizeof(variants[0]);step++) {
        assert(!metal_buffer(p,&p->buffers[4],(Counter+1)*4,MTLResourceStorageModeShared,error,sizeof(error)));
        id<MTLCommandBuffer> clear=[p->queue commandBuffer];id<MTLBlitCommandEncoder> zero=[clear blitCommandEncoder];
        [zero fillBuffer:p->buffers[4] range:NSMakeRange(Counter*4,4) value:0];[zero endEncoding];[clear commit];
        uint32_t params[24]={130,70,0,0,130,70,0,0,130,70,0,0};
        if(step==3) {params[11]=1;for(int i=12;i<24;i++)params[i]=0xffffffff;params[14]=params[15]=0;}
        if(step==6)params[10]=1;
        CVPixelBufferRef image=picture(variants[step]);bk_metal_job *jobs[3]={0};
        int status=immutable?bk_metal_frame_submit_snapshot(p,(uintptr_t)image,params,params[11]?24:12,6,first==50?8:0,first,jobs,error,sizeof(error)):
            bk_metal_frame_submit(p,(uintptr_t)image,params,params[11]?24:12,6,first==50?8:0,first,jobs,error,sizeof(error));
        if(status){fprintf(stderr,"%s\n",error);abort();}CFRelease(image);
        uint selected=0;uint32_t plan[Tiles*2+3]={0};
        for(int phase=0;phase<3;phase++)if(jobs[phase]) {
            uint8_t *out=NULL;size_t bytes=0;uint32_t lengths[48]={0};
            assert(!bk_metal_job_wait(jobs[phase],&out,&bytes,lengths,error,sizeof(error)));free(out);
        }
        selected=bk_metal_job_selection(jobs[0],NULL,plan);
        if(step==1 || step==2 || step==3 || step==5)assert(selected==0);
        if(step==3)assert(plan[1]==2); // Completed source tiles produce COPY.
        uint calls=((uint32_t *)jobs[0]->buffers[4].contents)[Counter];
        if(!(selected?calls>0:calls==0)){fprintf(stderr,"immutable=%d first=%u step=%u selected=%u calls=%u\n",immutable,first,step,selected,calls);abort();}
        // SIMPLE shares each RGB sample across all three channels. Allow
        // stripe halos, but reject repeated full-component sampling/dispatch.
        if(first==100 && selected)assert(calls<selected*4096*2);
        for(int phase=0;phase<3;phase++)if(jobs[phase])bk_metal_job_recycle(p,jobs[phase]);
        printf("immutable=%d first=%u step=%u FIRST=%u ICT_calls=%u gate passed\n",immutable,first,step,selected,calls);
    }
    bk_metal_progressive_free(p);
}
int main(int argc,const char **argv){@autoreleasepool {
    assert(argc==3);NSData *shader=[NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[1]]];
    NSData *surface=[NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[2]]];
    for(int immutable=0;immutable<2;immutable++)for(uint first=50;first<=100;first+=50)checkGate(shader,surface,immutable,first);
}}
