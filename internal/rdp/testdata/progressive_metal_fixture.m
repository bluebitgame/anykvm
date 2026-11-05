// Synthetic Core Video snapshots exercise the production Metal runtime.
// This IPC fixture uploads only test inputs; production captures retain IOSurfaces.
#import "../../gpuconv/progressive_darwin.m"
#include <assert.h>

static int read_bytes(void *p,size_t n) { return fread(p,1,n,stdin)==n; }
static int reject_wide_upgrade, reject_split_encode;
static id<MTLComputePipelineState> reject_upgrade_pipeline(bk_metal_progressive *p,NSString *library,
    NSString *name,int pass,bool wide,char *error,size_t capacity) {
    if((reject_split_encode && [name isEqualToString:@"progressiveUpgradeEncode"]) ||
       (!reject_split_encode && (([name isEqualToString:@"progressiveEntropy"] && pass==2 && (!wide || reject_wide_upgrade)) ||
        [name isEqualToString:@"progressiveUpgradePrepare"]))) {
        NSError *underlying=[NSError errorWithDomain:@"TestDriver" code:17 userInfo:@{NSLocalizedDescriptionKey:@"test driver detail"}];
        NSError *failure=[NSError errorWithDomain:@"CompilerError" code:2 userInfo:@{
            NSLocalizedDescriptionKey:@"Compiler encountered an internal error",
            NSDebugDescriptionErrorKey:@"test compiler detail\nsecond diagnostic line",NSUnderlyingErrorKey:underlying}];
        metal_error(error,capacity,metal_failure([NSString stringWithFormat:@"injected UPGRADE compiler error wide=%d",wide],failure));
        return nil;
    }
    return metal_pipeline(p,library,name,pass,wide,error,capacity);
}
// Output storage belongs to the submitted job until it returns to the pool.
static int run_checked(bk_metal_progressive *p, const uint8_t *input, size_t size,
    const uint32_t *meta, size_t words, uint8_t **output, size_t *bytes,
    uint32_t *lengths, char *error, size_t capacity) {
    bk_metal_job *job = NULL;
    int status = bk_metal_progressive_submit(p, input, size, meta, words, &job, error, capacity);
    if (status) return status;
    status = bk_metal_job_wait(job, output, bytes, lengths, error, capacity);
    if (!status) {
        assert(job->buffers[5]);
        assert(job->buffers[5].storageMode == (p->private_output ? MTLStorageModePrivate : MTLStorageModeShared));
        if (p->private_output) assert(job->output_readback && job->output_readback.length >= *bytes);
        else assert(!job->output_readback);
    }
    bk_metal_job_recycle(p, job);
    return status;
}
// Hold the compute queue behind a GPU event. All six jobs must be submitted
// before releasing it: any accidental wait in submit deadlocks this test.
static void async_parity(bk_metal_progressive *p) {
    for(uint32_t tiles=8;tiles<=128;tiles*=16) {
        size_t words=MAX(16,8+tiles),input_bytes=tiles*16384,slots=tiles*6;
        uint32_t *meta=calloc(words,4);uint8_t *input=malloc(input_bytes);
        assert(meta && input);
        meta[0]=tiles;meta[2]=6;meta[5]=tiles;
        for(uint32_t i=0;i<tiles;i++)meta[8+i]=i;
        uint8_t *expected[6]={0};size_t sizes[6]={0};uint32_t *lengths[6]={0};
        bk_metal_job *jobs[6]={0};char error[1024]={0};
        id<MTLSharedEvent> gate=nil,readback_gate=nil;
        for(int mode=0;mode<2;mode++) {
            if(mode) {
                if(p->private_output) {
                    readback_gate=[p->device newSharedEvent];assert(readback_gate);
                    id<MTLCommandBuffer> hold=[p->readback_queue commandBuffer];
                    [hold encodeWaitForEvent:readback_gate value:1];[hold commit];
                }
                gate=[p->device newSharedEvent];assert(gate);
                id<MTLCommandBuffer> barrier=[p->queue commandBuffer];
                [barrier encodeWaitForEvent:gate value:1];[barrier commit];
            }
            for(int i=0;i<6;i++) {
                meta[4]=i%3?2:1;meta[3]=0x100+i%3;
                // Different FIRST images exercise cache replacement while old
                // UPGRADE output is still in flight, plus dense entropy dispatch.
                for(size_t k=0;k<input_bytes;k++)input[k]=(uint8_t)(k*37+(k>>7)+(i/3)*113);
                size_t bytes=meta[4]==2?4:input_bytes;
                if(mode) {
                    assert(!bk_metal_progressive_submit(p,input,bytes,meta,words,&jobs[i],error,sizeof(error)));
                    // The caller may immediately overwrite input and metadata.
                    memset(input,0,input_bytes);
                } else {
                    lengths[i]=calloc(slots,4);assert(lengths[i]);
                    assert(!bk_metal_progressive_run_tiles(p,input,bytes,meta,words,&expected[i],&sizes[i],lengths[i],error,sizeof(error)));
                }
            }
        }
        gate.signaledValue=1;
        // Compute must finish even while every private-output readback is held.
        // This models preparing/submitting the next picture during PCIe readback.
        assert(!metal_wait([p->queue commandBuffer],error,sizeof(error)));
        readback_gate.signaledValue=1;
        // Consume in reverse completion order to detect buffer alias/reuse.
        for(int i=5;i>=0;i--) {
            uint8_t *out=NULL;size_t bytes=0;uint32_t *info=calloc(slots,4);assert(info);
            assert(!bk_metal_job_wait(jobs[i],&out,&bytes,info,error,sizeof(error)));
            assert(bytes==sizes[i] && !memcmp(out,expected[i],bytes) && !memcmp(info,lengths[i],slots*4));
            bk_metal_job_recycle(p,jobs[i]);free(out);free(info);free(expected[i]);free(lengths[i]);
        }
        [gate release];[readback_gate release];free(input);free(meta);
    }
}
int main(int argc,char **argv) {
    @autoreleasepool {
        assert(argc>=3 && argc<=7);
        bool reject_upgrade=false,private_status=false,private_output=false,async=false;
        for(int i=3;i<argc;i++) {
            if(!strcmp(argv[i],"--async-parity")) async=true;
            else if(!strcmp(argv[i],"--private-output")) private_output=true;
            else if(!strcmp(argv[i],"--private-status")) private_status=true;
            else {
                assert(!strcmp(argv[i],"--reject-small-upgrade") || !strcmp(argv[i],"--reject-all-upgrades") || !strcmp(argv[i],"--reject-split-encode"));
                reject_split_encode=!strcmp(argv[i],"--reject-split-encode");
                reject_upgrade=true;reject_wide_upgrade=!strcmp(argv[i],"--reject-all-upgrades");
            }
        }
        char error[8192]={0};
        NSData *source=[NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[1]]];
        bk_metal_progressive *p=metal_new_with_pipeline(source.bytes,source.length,
            reject_upgrade?reject_upgrade_pipeline:metal_pipeline,error,sizeof(error));
        if(!p) { fprintf(stderr,"%s\n",error);return 1; }
        // The UPGRADE threshold must not change FIRST/SIMPLE dispatch.
        uint32_t policy[8]={16,0,6,0x101,2,128,0,0};
        assert(metal_independent_entropy(p,policy)==!p->entropy[1]);
        policy[0]=17;
        assert(metal_independent_entropy(p,policy) && metal_entropy_width(p,policy)==1);
        for(uint32_t pass=0;pass<2;pass++) {
            policy[4]=pass;policy[0]=17;
            assert(!metal_independent_entropy(p,policy));
            policy[0]=128;assert(metal_independent_entropy(p,policy));
        }
        if(private_status)p->private_status=1;
        if(private_output)p->private_output=1;
        if(async) {async_parity(p);bk_metal_progressive_free(p);return 0;}
        if(reject_upgrade) {
            assert(!p->upgrade_prepare && !p->upgrade_encode);
        }
        if(reject_upgrade && !reject_split_encode) {
            assert(!p->entropy[1] && p->wide_entropy[2] && !error[0]);
            assert(strstr(bk_metal_progressive_upgrade_fallback(p),"injected UPGRADE compiler error"));
            assert(strstr(p->upgrade_fallback,"domain=CompilerError code=2"));
            assert(strstr(p->upgrade_fallback,"test driver detail") && strstr(p->upgrade_fallback,"second diagnostic line"));
            assert(!strchr(p->upgrade_fallback,'\n'));
            uint32_t meta[8]={8,0,6,0x101,2,8,0,0};
            assert(metal_independent_entropy(p,meta) && metal_entropy_width(p,meta)==1);
            meta[0]=128;
            assert(metal_independent_entropy(p,meta) && metal_entropy_width(p,meta)==64);
        }
        NSData *surface=[NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[2]]];
        if(bk_metal_progressive_surface_init(p,surface.bytes,surface.length,error,sizeof(error))) {
            fprintf(stderr,"%s\n",error);return 1;
        }
        uint32_t m[16];
        while(read_bytes(m,sizeof(m))) {
            @autoreleasepool {
                uint32_t n;assert(read_bytes(&n,4)&&n<=128*1024*1024);
                uint8_t *input=malloc(n?n:1);assert(input&&read_bytes(input,n));
                uint32_t lengths[48]={0};uint8_t *output=NULL;size_t bytes=0;
                int result=0;
                if(m[15]==0x54494c45) {
                    uint32_t words=m[14];assert(words>=16 && words<=16392 && n>=words*4);
                    uint32_t *metadata=(uint32_t *)input,slots=bk_progressive_slots(metadata);
                    uint32_t *allLengths=calloc(slots,4);assert(allLengths);
                    result=run_checked(p,input+words*4,n-words*4,metadata,words,
                        &output,&bytes,allLengths,error,sizeof(error));
                    if(!result) {
                        size_t prefix=slots*4;uint8_t *framed=malloc(prefix+bytes);assert(framed);
                        memcpy(framed,allLengths,prefix);memcpy(framed+prefix,output,bytes);
                        free(output);output=framed;bytes+=prefix;lengths[0]=slots;
                    }
                    free(allLengths);
                } else if(m[15]==0x53555246) {
                    size_t words=12+(size_t)m[14];
                    assert(words<=32780 && n>=m[14]*4);
                    uint32_t *params=malloc(words*4);assert(params);
                    memcpy(params,m,48);memcpy(params+12,input,m[14]*4);
                    size_t raw=(size_t)params[0]*params[1]*4;
                    assert(raw<=64*1024*1024 && n==m[14]*4+raw);
                    CVPixelBufferRef pixel=NULL;
                    NSDictionary *attrs=@{(id)kCVPixelBufferIOSurfacePropertiesKey:@{},(id)kCVPixelBufferMetalCompatibilityKey:@YES};
                    assert(!CVPixelBufferCreate(NULL,params[0],params[1],kCVPixelFormatType_32BGRA,(CFDictionaryRef)attrs,&pixel));
                    assert(!CVPixelBufferLockBaseAddress(pixel,0));
                    for(uint32_t y=0;y<params[1];y++)
                        memcpy((uint8_t *)CVPixelBufferGetBaseAddress(pixel)+y*CVPixelBufferGetBytesPerRow(pixel),input+m[14]*4+y*params[0]*4,params[0]*4);
                    CVPixelBufferUnlockBaseAddress(pixel,0);
                    uint32_t tiles=((params[4]+63)/64)*((params[5]+63)/64);
                    output=malloc((size_t)tiles*4);assert(output);bytes=(size_t)tiles*4;
                    int reset=0;
                    result=bk_metal_progressive_surface_prepare(p,(uintptr_t)pixel,params,words,(uint32_t *)output,&reset,error,sizeof(error));
                    lengths[0]=reset;lengths[1]=tiles;
                    CVPixelBufferRelease(pixel);free(params);
                } else if(m[15]==0x434f4d54) {
                    result=bk_metal_progressive_surface_commit(p,error,sizeof(error));
                    bytes=4;output=calloc(1,4);assert(output);
                } else {
                    result=run_checked(p,input,n,m,16,&output,&bytes,lengths,error,sizeof(error));
                }
                free(input);
                if(result) {fprintf(stderr,"Metal fixture: %s\n",error);free(output);bk_metal_progressive_free(p);return 1;}
                uint32_t size=(uint32_t)bytes;
                assert(fwrite(&size,4,1,stdout)==1 && fwrite(lengths,4,48,stdout)==48 && fwrite(output,1,bytes,stdout)==bytes);
                fflush(stdout);free(output);
            }
        }
        bk_metal_progressive_free(p);
        return 0;
    }
}
