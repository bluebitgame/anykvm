#import "../progressive_darwin.m"
#include <assert.h>

enum { Width=1009, Height=565, Tiles=144, Slots=Tiles*6 };
static CVPixelBufferRef picture(uint selected,uint pattern) {
    CVPixelBufferRef image=NULL;
    NSDictionary *attrs=@{(id)kCVPixelBufferIOSurfacePropertiesKey:@{}};
    assert(!CVPixelBufferCreate(NULL,Width,Height,kCVPixelFormatType_32BGRA,(CFDictionaryRef)attrs,&image));
    bool active[Tiles]={0};for(uint i=0;i<selected;i++)active[(i*37)%Tiles]=true;
    CVPixelBufferLockBaseAddress(image,0);
    uint8_t *data=CVPixelBufferGetBaseAddress(image);size_t pitch=CVPixelBufferGetBytesPerRow(image);
    uint random=123;
    for(uint y=0;y<Height;y++)for(uint x=0;x<Width;x++) {
        uint32_t pixel=0xff234567;
        if(active[(y/64)*16+x/64])pixel=0xff000000|((x*13+y*7)&255)|(((x*3+y*11)&255)<<8)|(((x+y*5)&255)<<16);
        if(active[(y/64)*16+x/64] && pattern==1) {
            uint v=(x%64+y%64)*2;pixel=0xff000000u|v|((v/2)<<8)|((255-v)<<16);
        }
        if(active[(y/64)*16+x/64] && pattern==2) {
            random=random*1664525+1013904223;pixel=0xff000000u|(random>>8);
        }
        memcpy(data+y*pitch+x*4,&pixel,4);
    }
    CVPixelBufferUnlockBaseAddress(image,0);return image;
}
static void discard(bk_metal_progressive *p,bk_metal_job **jobs) {
    char error[8192]={0};uint32_t lengths[Slots]={0};
    for(int i=0;i<3;i++)if(jobs[i]) {
        uint8_t *out=NULL;size_t bytes=0;
        assert(!bk_metal_job_wait(jobs[i],&out,&bytes,lengths,error,sizeof(error)));
        free(out);bk_metal_job_recycle(p,jobs[i]);jobs[i]=NULL;
    }
}
static void check(NSData *shader,NSData *surface,uint first,bool privateOutput,bool reduced) {
    char error[8192]={0};bk_metal_progressive *p[2]={0};
    for(int i=0;i<2;i++) {
        p[i]=bk_metal_progressive_new_options(shader.bytes,shader.length,reduced,error,sizeof(error));assert(p[i]);
        assert(!bk_metal_progressive_surface_init(p[i],surface.bytes,surface.length,error,sizeof(error)));
        p[i]->private_output=p[i]->private_status=privateOutput;
    }
    // The reference keeps the strided coefficient reader. Full and compacted
    // lists must match it byte for byte, including retained UPGRADE state.
    NSMutableData *reference=[NSMutableData dataWithData:[@"#undef BK_COEFFICIENT_TILED\n#define BK_COEFFICIENT_TILED 0\n" dataUsingEncoding:NSUTF8StringEncoding]];
    [reference appendData:shader];
    bk_metal_progressive *oracle=bk_metal_progressive_new_options(reference.bytes,reference.length,reduced,error,sizeof(error));assert(oracle);
    bk_metal_progressive *noiseOracle[2]={0};
    uint32_t params[12]={Width,Height,0,0,Width,Height,0,0,Width,Height,0,0};
    const uint counts[]={0,1,7,8,9,32,64,127,128,129,Tiles,Tiles,Tiles};
    for(uint test=0;test<sizeof(counts)/sizeof(counts[0]);test++) {
        uint selected=counts[test],pattern=test>=11?test-10:0;
        // Reset the shared UPGRADE cursor when comparing newly created
        // controls against the contexts reused by the earlier sparse cases.
        params[10]=pattern==2;
        CVPixelBufferRef clear=picture(0,pattern),image=picture(selected,pattern);
        bk_metal_job *jobs[2][3]={0},*referenceJobs[2][3]={0};
        if(pattern==2)for(int i=0;i<2;i++) {
            noiseOracle[i]=bk_metal_progressive_new_options(reference.bytes,reference.length,reduced,error,sizeof(error));assert(noiseOracle[i]);
            assert(!bk_metal_progressive_surface_init(noiseOracle[i],surface.bytes,surface.length,error,sizeof(error)));
            assert(!bk_metal_frame_submit_snapshot(noiseOracle[i],(uintptr_t)clear,params,12,6,0,first,referenceJobs[i],error,sizeof(error)));discard(noiseOracle[i],referenceJobs[i]);
            assert(!bk_metal_frame_submit_snapshot(noiseOracle[i],(uintptr_t)image,params,12,6,0,first,referenceJobs[i],error,sizeof(error)));
        }
        for(int i=0;i<2;i++) {
            assert(!bk_metal_frame_submit_snapshot(p[i],(uintptr_t)clear,params,12,6,0,first,jobs[i],error,sizeof(error)));
            discard(p[i],jobs[i]);
            assert(!bk_metal_frame_submit_snapshot(p[i],(uintptr_t)image,params,12,6,0,first,jobs[i],error,sizeof(error)));
        }
        CFRelease(clear);
        for(uint phase=0;phase<(first==50 && selected?2u:1u);phase++) {
            if(phase)for(int i=0;i<2;i++)
                assert(!bk_metal_frame_submit_snapshot(p[i],0,NULL,0,6,8,50,jobs[i],error,sizeof(error)));
            if(phase && pattern==2)for(int i=0;i<2;i++)assert(!bk_metal_frame_submit_snapshot(noiseOracle[i],0,NULL,0,6,8,50,referenceJobs[i],error,sizeof(error)));
            uint32_t ids[2][Tiles]={0},lengths[2][Slots]={0},count[2]={0};
            uint8_t *out[2]={0};size_t bytes[2]={0};
            for(int i=0;i<2;i++) {
                // All phases must finish before reading the shared plan.
                for(int j=0;j<3;j++)if(jobs[i][j]) {
                    uint8_t *data=NULL;size_t size=0;uint32_t sizes[Slots]={0};
                    assert(!bk_metal_job_wait(jobs[i][j],&data,&size,sizes,error,sizeof(error)));
                    if(j==phase){out[i]=data;bytes[i]=size;memcpy(lengths[i],sizes,sizeof(sizes));}
                    else free(data);
                }
                count[i]=bk_metal_job_selection(jobs[i][phase],ids[i],NULL);

            }
            assert(count[0]==(phase?MIN(selected,8u):selected) && count[1]==count[0]);
            bool active[Tiles]={0};for(uint i=0;i<selected;i++)active[(i*37)%Tiles]=true;
            for(uint i=0;i<count[0];i++)assert(ids[0][i]<Tiles && active[ids[0][i]]);
            assert(!memcmp(ids[0],ids[1],count[0]*4));
            if(pattern!=2) {
                assert(bytes[0]==bytes[1] && !memcmp(lengths[0],lengths[1],count[0]*6*4));
                assert(!bytes[0] || !memcmp(out[0],out[1],bytes[0]));
            } else for(int i=0;i<2;i++) {
                // Check noisy coefficients against the original strided cache.
                // Memory-layout changes must preserve every emitted bit.
                for(int j=0;j<3;j++)if(referenceJobs[i][j]) {
                    uint8_t *expected=NULL;size_t expectedBytes=0;uint expectedLengths[Slots]={0},expectedIds[Tiles]={0};
                    assert(!bk_metal_job_wait(referenceJobs[i][j],&expected,&expectedBytes,expectedLengths,error,sizeof(error)));
                    if(j==phase) {
                        assert(bk_metal_job_selection(referenceJobs[i][j],expectedIds,NULL)==count[i]);
                        assert(!memcmp(expectedIds,ids[i],count[i]*4));
                        assert(expectedBytes==bytes[i] && !memcmp(expectedLengths,lengths[i],count[i]*6*4));
                        assert(!expectedBytes || !memcmp(expected,out[i],expectedBytes));
                    }
                    free(expected);bk_metal_job_recycle(noiseOracle[i],referenceJobs[i][j]);referenceJobs[i][j]=NULL;
                }
            }
            if(count[0] && pattern!=2) {
                uint n=count[0],words=MAX(16u,8+n);uint32_t *m=calloc(words,4);
                m[0]=n;m[2]=6;m[3]=first==100?0:0x100+phase;m[4]=phase?2:first==100?0:1;m[5]=Tiles;
                memcpy(m+8,ids[0],n*4);uint8_t dummy[4]={0};
                if(!phase) {
                    [oracle->analyzer.previous release];
                    oracle->analyzer.previous=[oracle->device newBufferWithLength:(size_t)Width*Height*12 options:MTLResourceStorageModeShared];
                    oracle->analyzer.width=Width;oracle->analyzer.height=Height;oracle->analyzer.prepared=oracle->analyzer.committed=1;
                    float *rgb=oracle->analyzer.previous.contents;
                    CVPixelBufferLockBaseAddress(image,kCVPixelBufferLock_ReadOnly);
                    const uint8_t *data=CVPixelBufferGetBaseAddress(image);size_t pitch=CVPixelBufferGetBytesPerRow(image);
                    for(uint y=0;y<Height;y++)for(uint x=0;x<Width;x++)for(uint c=0;c<3;c++)rgb[(y*Width+x)*3+c]=data[y*pitch+x*4+2-c]/255.0f;
                    CVPixelBufferUnlockBaseAddress(image,kCVPixelBufferLock_ReadOnly);m[6]=Width*4;m[7]=Height;
                }
                uint8_t *expected=NULL;size_t expectedBytes=0;uint32_t expectedLengths[Slots]={0};
                assert(!bk_metal_progressive_run_tiles(oracle,dummy,4,m,words,&expected,&expectedBytes,expectedLengths,error,sizeof(error)));
                assert(expectedBytes==bytes[0] && !memcmp(expected,out[0],bytes[0]));
                assert(!memcmp(expectedLengths,lengths[0],n*6*4));
                free(m);free(expected);
            }
            for(int i=0;i<2;i++) {
                free(out[i]);
                for(int j=0;j<3;j++)if(jobs[i][j]){bk_metal_job_recycle(p[i],jobs[i][j]);jobs[i][j]=NULL;}
            }
        }
        CFRelease(image);
        printf("quality=%u private=%d selected=%u exact sparse/dense and UPGRADE parity passed\n",first,privateOutput,selected);
    }
    for(int i=0;i<2;i++){bk_metal_progressive_free(p[i]);bk_metal_progressive_free(noiseOracle[i]);}bk_metal_progressive_free(oracle);
}
int main(int argc,const char **argv){@autoreleasepool {
    assert(argc==3 || argc==4);bool reduced=argc==4;NSData *shader=[NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[1]]];
    NSData *surface=[NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[2]]];
    for(int storage=0;storage<2;storage++)for(uint first=50;first<=100;first+=50)check(shader,surface,first,storage,reduced);
    return 0;
}}
