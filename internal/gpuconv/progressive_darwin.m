//go:build darwin && cgo

#import <Foundation/Foundation.h>
#import <Metal/Metal.h>
#import <CoreVideo/CoreVideo.h>
#include "progressive_darwin.h"
#include "progressive_layout.h"
#include "progressive_sampling.h"
#include <stdlib.h>
#include <stdio.h>
#include <string.h>
#include <time.h>
#define BK_FRAME_BUFFER id<MTLBuffer>
#include "frame_analyzer.h"
#undef BK_FRAME_BUFFER

#define BK_TILE_COMPARE_SHADER(...) #__VA_ARGS__
static const char *metal_tile_compare_body =
#include "tile_compare.h"
;
#undef BK_TILE_COMPARE_SHADER

#define BK_PIXEL_SAMPLER_SHADER(...) #__VA_ARGS__
static const char *metal_pixel_sampler_body =
#include "pixel_sampler.h"
;
#undef BK_PIXEL_SAMPLER_SHADER

#define BK_FRAME_SHADER(name,...) static const char *metal_frame_##name=#__VA_ARGS__;
#include "frame_analyzer_shader.h"
#undef BK_FRAME_SHADER

#define BK_FRAME_EXPORT_SHADER(...) #__VA_ARGS__
static const char *metal_frame_export_body =
#include "frame_export.h"
;
#undef BK_FRAME_EXPORT_SHADER

#define BK_PLANAR_SHADER(name,...) static const char *metal_planar_##name=#__VA_ARGS__;
#include "planar_export.h"
#undef BK_PLANAR_SHADER

#define BK_ICT8_SHADER(name,...) static const char *metal_ict8_##name=#__VA_ARGS__;
#include "ict8_export.h"
#undef BK_ICT8_SHADER

// Source BGRA specializes sampling and quality with source macros. Standalone
// transforms accept packed BGRA (0) or resident BGRA (2).
enum {
    BK_SOURCE_BGRA_SAMPLED=5,
    BK_SOURCE_BGRA_DIRECT=6,
    BK_SOURCE_BGRA_VERTICAL=9,
};
typedef id<MTLComputePipelineState> (*metal_pipeline_builder)(bk_metal_progressive *,NSString *,NSString *,int,bool,char *,size_t);
struct bk_metal_progressive {
    bool reduce_enabled;
    uint32_t building_quality;
    metal_pipeline_builder pipeline_builder;
    NSMutableDictionary *compiled_libraries,*compiled_pipelines;
    NSMutableArray *shader_sources;
    NSMutableSet *disabled_optional_profiles;
    NSString *root_source;
    id<MTLSamplerState> mirror_sampler,zero_sampler;
    id<MTLComputePipelineState> job_pipelines[3][8][8];
    bk_metal_job *recycled[2][2];
    int preprocessing;
    bool building_compare,building_source_first,building_borders;
    uint32_t source_shape;
    // Separate shape specializations keep FIRST in independent component
    // groups while SIMPLE shares RGB within a parallel component group.
    id<MTLComputePipelineState> source_first_transform[3],first_transform_inputs[4];
    id<MTLComputePipelineState> source_transform[3],source_compare[4];
    CVMetalTextureRef frame_texture;
    CVPixelBufferRef frame_pixel;
    id<MTLBuffer> frame_parameters;
    id<MTLBuffer> frame_metadata[3];
    NSString *transform_source;
    CVPixelBufferRef baseline_pixel;
    CVMetalTextureRef baseline_texture;
    bool building_snapshot;
    id<MTLComputePipelineState> surface_frame_nv12,export_nv12;
    id<MTLComputePipelineState> export_tiles,export_planar,export_ict8;
    id<MTLComputePipelineState> retained_export[2];
    id<MTLDevice> device;
    id<MTLComputePipelineState> surface_frame, idle_plan, select_tiles;
    id<MTLBuffer> frame_plan;
    bk_frame_analyzer analyzer;
    id<MTLCommandBuffer> frame_dependency;
    int selecting;
    id<MTLComputePipelineState> upgrade_prepare, upgrade_encode;
    id<MTLCommandQueue> queue, readback_queue;
    id<MTLComputePipelineState> stages[4], entropy[2], wide_entropy[3], surface;
    id<MTLComputePipelineState> transform_inputs[3];
    uint32_t building_input;
    id<MTLBuffer> buffers[6], output_readback, status_readback, parameters;
    CVMetalTextureCacheRef textures;
    uint32_t cache_tiles;
    uint8_t *first_valid;
    char upgrade_fallback[8192];
    int private_status, private_output;
    double timing_since;
    bk_metal_progressive_timing timing;
};

// A job owns every mutable dispatch buffer except the ordered coefficient cache.
// Completion handlers touch only the job, never the session or Go memory.
struct bk_metal_job {
    id<MTLBuffer> buffers[6], status_readback, output_readback;
    dispatch_semaphore_t done;
    uint32_t slots, bytes, pass, tiles;
 uint32_t comparison[3];
    double submitted, gpu_ms, elapsed_ms, copy_ms;
    int failed, selected;
    id<MTLBuffer> plan;
    id<MTLCommandBuffer> dependency;
    char error[1024];
};

// Completed jobs retain bounded, pass-sized resources until the next dispatch.
// FIRST must not repeatedly allocate its large buffers while UPGRADE owns the
// most recently recycled small buffers.
static void metal_job_resources_free(bk_metal_job *job) {
    if(!job)return;
    for(int i=0;i<6;i++)if(i!=2)[job->buffers[i] release];
    [job->status_readback release];[job->output_readback release];
    dispatch_release(job->done);free(job);
}
static void metal_job_resources_take(bk_metal_progressive *p,uint32_t pass) {
    unsigned bucket=pass==2;
    bk_metal_job *job=NULL;
    for(unsigned i=0;i<2;i++)if(p->recycled[bucket][i]){job=p->recycled[bucket][i];p->recycled[bucket][i]=NULL;break;}
    if(!job)return;
    for(int i=0;i<6;i++)if(i!=2 && !p->buffers[i]){p->buffers[i]=job->buffers[i];job->buffers[i]=nil;}
    if(!p->status_readback){p->status_readback=job->status_readback;job->status_readback=nil;}
    if(!p->output_readback){p->output_readback=job->output_readback;job->output_readback=nil;}
    metal_job_resources_free(job);
}

static void metal_error(char *error, size_t capacity, NSString *message) {
    snprintf(error, capacity, "%s", message.UTF8String ?: "Metal operation failed");
}
static NSString *metal_failure(NSString *context,NSError *failure) {
    if(!failure) return [context stringByAppendingString:@": unknown Metal error"];
    NSMutableString *message=[NSMutableString stringWithFormat:@"%@: domain=%@ code=%ld description=%@",
        context,failure.domain,(long)failure.code,failure.localizedDescription];
    if(failure.userInfo.count) [message appendFormat:@" userInfo=%@",failure.userInfo];
    return [[message componentsSeparatedByCharactersInSet:[NSCharacterSet newlineCharacterSet]] componentsJoinedByString:@" | "];
}
static double metal_clock_ms(void) {
    struct timespec t;clock_gettime(CLOCK_MONOTONIC,&t);
    return t.tv_sec*1000.0+t.tv_nsec/1000000.0;
}
static double metal_gpu_ms(id<MTLCommandBuffer> command) {
    double start=command.GPUStartTime,end=command.GPUEndTime;
    return start>0 && end>=start?(end-start)*1000.0:0;
}
static int metal_wait(id<MTLCommandBuffer> command, char *error, size_t capacity) {
    if (!command) { metal_error(error, capacity, @"cannot allocate Metal command buffer"); return -1; }
    // Wait on callback publication rather than the driver's completion wait,
    // which may actively poll. Register before commit to retain fast completions.
    dispatch_semaphore_t done=dispatch_semaphore_create(0);
    [command addCompletedHandler:^(id<MTLCommandBuffer> completed) {
        (void)completed;
        dispatch_semaphore_signal(done);
    }];
    [command commit];
    dispatch_semaphore_wait(done,DISPATCH_TIME_FOREVER);
    dispatch_release(done);
    if (command.status != MTLCommandBufferStatusCompleted) {
        metal_error(error, capacity, metal_failure(@"Metal command failed",command.error));
        return -1;
    }
    return 0;
}
static int metal_buffer(bk_metal_progressive *p, id<MTLBuffer> *buffer, size_t bytes,
                         MTLResourceOptions options, char *error, size_t capacity) {
    if(!bytes || bytes>p->device.maxBufferLength) {
        metal_error(error,capacity,@"Progressive tile job exceeds the Metal buffer capacity");return -2;
    }
    if (*buffer && (*buffer).length >= bytes) return 0;
    id<MTLBuffer> replacement = [p->device newBufferWithLength:bytes options:options];
    if (!replacement) { metal_error(error, capacity, @"Metal buffer allocation failed"); return -2; }
    [*buffer release];
    *buffer = replacement;
    return 0;
}
static int bk_frame_buffer_reserve(void *owner,id<MTLBuffer> *b,size_t bytes,int kind,char *error,size_t capacity) {
    return metal_buffer(owner,b,bytes,kind==BK_FRAME_FLAGS?MTLResourceStorageModeShared:MTLResourceStorageModePrivate,error,capacity);
}
static void bk_frame_buffer_free(void *owner,id<MTLBuffer> *b) {(void)owner;[*b release];*b=nil;}
// Two affine rows map output texel centers to normalized source coordinates.
// Pixel maps retain their public layout; the private matrix follows the map.
static void metal_sampling_parameters(uint32_t *out,const uint32_t *in,size_t words) {
    memcpy(out,in,words*4);
    bk_progressive_sample_matrix((float *)(out+words),in);
}
static id<MTLSamplerState> metal_sampling_state(bk_metal_progressive *p,const uint32_t *geometry) {
    bool black=bk_progressive_sample_black(geometry);
    return black?p->zero_sampler:p->mirror_sampler;
}
// Bind the uniform matrix separately; pixel loops never locate it through tile maps.
// Generic preprocessing needs this binding even for matching source/output sizes.
static void metal_bind_sampling(bk_metal_progressive *p,id<MTLComputeCommandEncoder> encoder,
    const uint32_t *parameters,size_t words) {
    [encoder setSamplerState:metal_sampling_state(p,parameters) atIndex:0];
    [encoder setBytes:parameters+words length:8*sizeof(float) atIndex:8];
}
static NSString *metal_shader_source(bk_metal_progressive *p, const char *source, size_t bytes,
                                    char *error, size_t capacity) {
    NSString *text = [[NSString alloc] initWithBytes:source length:bytes encoding:NSUTF8StringEncoding];
    if (!text) { metal_error(error, capacity, @"invalid Metal shader source"); return nil; }
    NSString *expanded=[text stringByReplacingOccurrencesOfString:@"// ANYKVM_FRAME_EXPORT"
        withString:[NSString stringWithUTF8String:metal_frame_export_body]];
    expanded=[expanded stringByReplacingOccurrencesOfString:@"// ANYKVM_PLANAR_COLOR"
        withString:[NSString stringWithUTF8String:metal_planar_COLOR]];
    expanded=[expanded stringByReplacingOccurrencesOfString:@"// ANYKVM_PLANAR_EXPORT"
        withString:[NSString stringWithUTF8String:metal_planar_EXPORT]];
    expanded=[expanded stringByReplacingOccurrencesOfString:@"// ANYKVM_ICT8_COLOR" withString:[NSString stringWithUTF8String:metal_ict8_COLOR]];
    expanded=[expanded stringByReplacingOccurrencesOfString:@"// ANYKVM_ICT8_EXPORT" withString:[NSString stringWithUTF8String:metal_ict8_EXPORT]];
    const char *sections[]={metal_frame_POLICY,metal_frame_ANALYZE,metal_frame_IDLE,metal_frame_COLLECT};
    NSArray *markers=@[@"POLICY",@"ANALYZE",@"IDLE",@"COLLECT"];
    for(NSUInteger i=0;i<4;i++)expanded=[expanded stringByReplacingOccurrencesOfString:[@"// ANYKVM_FRAME_" stringByAppendingString:markers[i]]
        withString:[NSString stringWithUTF8String:sections[i]]];
    expanded = [expanded stringByReplacingOccurrencesOfString:@"// ANYKVM_COMPARE_BODY"
        withString:[NSString stringWithUTF8String:metal_tile_compare_body]];
    expanded = [expanded stringByReplacingOccurrencesOfString:@"ANYKVM_COMPARE_BODY"
        withString:[NSString stringWithUTF8String:metal_tile_compare_body]];
    expanded = [expanded stringByReplacingOccurrencesOfString:@"// ANYKVM_PIXEL_SAMPLER"
        withString:[NSString stringWithUTF8String:metal_pixel_sampler_body]];
    [expanded retain];[p->shader_sources addObject:expanded];[text release];return expanded;
}
static id<MTLComputePipelineState> metal_pipeline(bk_metal_progressive *p,NSString *source,
    NSString *name,int pass,bool wide,char *error,size_t capacity) {
    bool capture=[name isEqualToString:@"progressiveSourceTransform"];
    bool transform=[name isEqualToString:@"progressiveTransform"] || capture;
    bool first=transform?p->building_source_first:pass==1;
    uint32_t input=transform?(capture?BK_SOURCE_BGRA_VERTICAL:p->building_input):0;
    uint32_t stage=transform?(first?1:0):pass>=0?(uint32_t)pass:0;
    bool compact=[name isEqualToString:@"progressiveUpgradeEncode"];
    bool quality=transform || [name isEqualToString:@"progressiveEntropy"] || [name hasPrefix:@"progressiveUpgrade"];
    uint32_t target=stage?(quality && p->building_quality?p->building_quality:stage==1?0x100:0x101):0;
    bool direct=capture || p->building_compare?p->building_input==BK_SOURCE_BGRA_DIRECT:false;
    bool borders=capture || p->building_compare?p->building_borders:true;
    NSUInteger thread_limit=p->building_compare?64:capture?(first?128:384):transform?128:64;
    NSString *key=[NSString stringWithFormat:@"%p:%@:%u:%u:%u:%u:%u:%u:%u:%u:%u:%u:%lu",(void *)source,name,stage,target,wide,compact,input,first,direct,p->building_snapshot,p->reduce_enabled && stage!=0,borders,(unsigned long)thread_limit];
    id<MTLComputePipelineState> cached=[p->compiled_pipelines objectForKey:key];if(cached)return [cached retain];
    NSString *preamble=[NSString stringWithFormat:@"#define BK_STAGE_PASS %u\n#define BK_QUALITY_STAGE %u\n#define BK_ENTROPY_WIDE %u\n#define BK_ENTROPY_COMPACT %u\n#define BK_TRANSFORM_INPUT %u\n#define BK_FIRST %u\n#define BK_SAMPLE_DIRECT %u\n#define BK_RETAINED_SOURCE %u\n#define BK_SAMPLE_BORDERS %u\n#define BK_PROGRESSIVE_REDUCE %u\n",stage,target,wide,compact,input,first,direct,p->building_snapshot,borders,p->reduce_enabled && stage!=0];
    NSString *text=[[preamble stringByAppendingFormat:@"#define BK_FRAME_GRAYSCALE %u\n",p->preprocessing!=0] stringByAppendingString:source];
    id<MTLLibrary> library=[p->compiled_libraries objectForKey:text];
    if(!library) {
        MTLCompileOptions *options=[MTLCompileOptions new];options.languageVersion=MTLLanguageVersion2_0;
#if __MAC_OS_X_VERSION_MAX_ALLOWED >= 150000
        if(@available(macOS 15.0,*))options.mathMode=MTLMathModeSafe;else
#endif
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
        options.fastMathEnabled=NO;
#pragma clang diagnostic pop
        NSError *failure=nil;library=[p->device newLibraryWithSource:text options:options error:&failure];[options release];
        if(!library){metal_error(error,capacity,metal_failure([NSString stringWithFormat:@"shader compilation (device=%@)",p->device.name],failure));return nil;}
        [p->compiled_libraries setObject:library forKey:text];[library release];
    }
    id<MTLFunction> function=[library newFunctionWithName:name];
    if(!function){metal_error(error,capacity,[@"missing Metal function " stringByAppendingString:name]);return nil;}
    NSError *failure = nil;
    MTLComputePipelineDescriptor *descriptor=[MTLComputePipelineDescriptor new];
    descriptor.computeFunction=function;
    descriptor.label=[NSString stringWithFormat:@"%@ pass=%d wide=%d",name,pass,wide];
    // Match actual dispatches instead of asking the compiler to support the
    // device-wide maximum. This leaves more register budget for each thread.
    descriptor.maxTotalThreadsPerThreadgroup=thread_limit;
    id<MTLComputePipelineState> pipeline = [p->device newComputePipelineStateWithDescriptor:descriptor
        options:MTLPipelineOptionNone reflection:NULL error:&failure];
    [descriptor release];
    [function release];
    if (!pipeline) metal_error(error, capacity, metal_failure([NSString stringWithFormat:@"pipeline %@ pass=%d wide=%d (device=%@)",
        name,pass,wide,p->device.name],failure));
    else if (pipeline.maxTotalThreadsPerThreadgroup < thread_limit) {
        metal_error(error, capacity, @"Metal pipeline cannot run the tile workgroup");
        [pipeline release]; pipeline = nil;
    }
    if(pipeline)[p->compiled_pipelines setObject:pipeline forKey:key];
    return pipeline;
}
void bk_metal_progressive_free(bk_metal_progressive *p) {
    if (!p) return;
    for(unsigned bucket=0;bucket<2;bucket++)for(unsigned i=0;i<2;i++)metal_job_resources_free(p->recycled[bucket][i]);
    for(int i=0;i<3;i++)[p->frame_metadata[i] release];
    if(p->baseline_pixel)CFRelease(p->baseline_pixel);
    if(p->baseline_texture)CFRelease(p->baseline_texture);
    for(int i=0;i<3;i++){[p->source_transform[i] release];[p->source_first_transform[i] release];}
    for(int i=0;i<4;i++)[p->source_compare[i] release];
    [p->transform_source release];
    [p->surface_frame_nv12 release];[p->export_nv12 release];
    [p->export_tiles release];
    [p->export_planar release];
    [p->export_ict8 release];
    for(int i=0;i<2;i++)[p->retained_export[i] release];
    [p->surface_frame release];[p->idle_plan release];[p->select_tiles release];
    bk_frame_analyzer_free(p,&p->analyzer);[p->frame_plan release];
    [p->upgrade_prepare release]; [p->upgrade_encode release];
    for (int i=0;i<4;i++) [p->stages[i] release];
    for (int i=0;i<3;i++) [p->transform_inputs[i] release];
    for (int i=0;i<4;i++) [p->first_transform_inputs[i] release];
    for (int i=0;i<2;i++) [p->entropy[i] release];
    for (int i=0;i<3;i++) [p->wide_entropy[i] release];
    for (int i=0;i<6;i++) [p->buffers[i] release];
    [p->status_readback release];
    [p->output_readback release];
    [p->surface release];[p->parameters release];
    if (p->textures) CFRelease(p->textures);
    [p->readback_queue release]; [p->queue release]; [p->device release];
    for(int pass=0;pass<3;pass++)for(int quality=0;quality<8;quality++)for(int role=0;role<8;role++)[p->job_pipelines[pass][quality][role] release];
    [p->mirror_sampler release];[p->zero_sampler release];
    [p->root_source release];[p->compiled_pipelines release];[p->compiled_libraries release];[p->shader_sources release];[p->disabled_optional_profiles release];
    free(p->first_valid); free(p);
}


static bk_metal_progressive *metal_new_options(const char *source,size_t bytes,
    metal_pipeline_builder build,bool reduced,char *error,size_t capacity) {
    @autoreleasepool {

        bk_metal_progressive *p = calloc(1,sizeof(*p));
        if (!p) { metal_error(error, capacity, @"Metal encoder allocation failed"); return NULL; }
        p->reduce_enabled=reduced && source && bytes;
        p->pipeline_builder=build;p->compiled_libraries=[NSMutableDictionary new];p->compiled_pipelines=[NSMutableDictionary new];p->shader_sources=[NSMutableArray new];p->disabled_optional_profiles=[NSMutableSet new];
        p->device = MTLCreateSystemDefaultDevice();
        if (!p->device || p->device.maxThreadgroupMemoryLength < 32768) {
            metal_error(error, capacity, @"Metal device with 32 KiB threadgroup memory unavailable");
            bk_metal_progressive_free(p); return NULL;
        }
        MTLSamplerDescriptor *sampling=[MTLSamplerDescriptor new];
        sampling.normalizedCoordinates=YES;sampling.minFilter=sampling.magFilter=MTLSamplerMinMagFilterLinear;
        sampling.sAddressMode=sampling.tAddressMode=MTLSamplerAddressModeMirrorRepeat;
        p->mirror_sampler=[p->device newSamplerStateWithDescriptor:sampling];
        sampling.sAddressMode=sampling.tAddressMode=MTLSamplerAddressModeClampToZero;
        p->zero_sampler=[p->device newSamplerStateWithDescriptor:sampling];[sampling release];
        if(!p->mirror_sampler || !p->zero_sampler){metal_error(error,capacity,@"Metal sampling state unavailable");bk_metal_progressive_free(p);return NULL;}
        p->queue = [p->device newCommandQueue];
        p->readback_queue = [p->device newCommandQueue];
        p->private_status=!p->device.hasUnifiedMemory;
        p->private_output=!p->device.hasUnifiedMemory;
        if(!source && !bytes) {
            p->preprocessing=1;
            if(p->device && p->queue && p->readback_queue)return p;
            metal_error(error,capacity,@"Metal preprocessing device unavailable");bk_metal_progressive_free(p);return NULL;
        }
        {
            NSString *base=[[[NSString alloc] initWithBytes:source length:bytes encoding:NSUTF8StringEncoding] autorelease];
            if(!base){metal_error(error,capacity,@"invalid Metal shader source");bk_metal_progressive_free(p);return NULL;}
            NSString *variant=base;
            p->transform_source=[variant retain];
            source=p->transform_source.UTF8String;bytes=strlen(source);
        }
        NSString *library = metal_shader_source(p,source,bytes,error,capacity);
        if (library) {
            p->root_source=[library retain];
            NSArray *names = @[@"progressiveTransform",@"progressiveEntropy",@"progressiveIndex",@"progressivePack"];
            for (int i=0;i<4;i++) {
                p->stages[i] = build(p,library,names[i],i==1?0:-1,false,error,capacity);
                if (!p->stages[i]) break;
            }
            if(p->stages[3]) for(uint32_t input=2;input<=2;input++) {
                p->building_input=input;
                p->transform_inputs[input-1]=build(p,library,@"progressiveTransform",-1,false,error,capacity);
                if(!p->transform_inputs[input-1]) break;
            }
            if(p->stages[3] && p->reduce_enabled) {
                p->building_source_first=true;
                for(uint32_t input=0;input<=2;input+=2) {
                    p->building_input=input;
                    p->first_transform_inputs[input]=build(p,library,@"progressiveTransform",-1,false,error,capacity);
                    if(!p->first_transform_inputs[input]){[library release];bk_metal_progressive_free(p);return NULL;}
                }
                p->building_source_first=false;p->building_input=0;
            }
            if(p->stages[3]) for(int pass=1;pass<=2;pass++) {
                p->entropy[pass-1]=build(p,library,@"progressiveEntropy",pass,false,error,capacity);
                if(!p->entropy[pass-1]) {
                    if(pass==2) snprintf(p->upgrade_fallback,sizeof(p->upgrade_fallback),"%s",error);
                    break;
                }
            }
            // Cooperative UPGRADE is optional: some drivers reject that
            // specialization. Independent streams use no atomics or LDS scratch.
            if(p->entropy[0]) for(int pass=0;pass<3;pass++) {
                p->wide_entropy[pass]=build(p,library,@"progressiveEntropy",pass,true,error,capacity);
                if(!p->wide_entropy[pass]) break;
            }
            // Optional split preparation must never disable the independent fallback.
            if(p->wide_entropy[2]) {
                p->upgrade_prepare=build(p,library,@"progressiveUpgradePrepare",2,false,error,capacity);
                if(p->upgrade_prepare) p->upgrade_encode=build(p,library,@"progressiveUpgradeEncode",2,true,error,capacity);
                if(!p->upgrade_prepare || !p->upgrade_encode) {
                    snprintf(p->upgrade_fallback,sizeof(p->upgrade_fallback),"%s",error);
                    [p->upgrade_prepare release];p->upgrade_prepare=nil;
                    [p->upgrade_encode release];p->upgrade_encode=nil;
                }
            }
            if(p->wide_entropy[2]) {
                for(int phase=1;phase<=2;phase++)for(NSString *name in @[@"progressiveIndex",@"progressivePack"]) {
                    id<MTLComputePipelineState> warm=build(p,library,name,phase,false,error,capacity);
                    if(!warm){[library release];bk_metal_progressive_free(p);return NULL;}[warm release];
                }
                p->building_quality=0x102;
                id<MTLComputePipelineState> required=build(p,library,@"progressiveEntropy",2,true,error,capacity);
                if(!required){[library release];bk_metal_progressive_free(p);return NULL;}[required release];
                id<MTLComputePipelineState> optional=build(p,library,@"progressiveEntropy",2,false,error,capacity);[optional release];
                optional=build(p,library,@"progressiveUpgradePrepare",2,false,error,capacity);[optional release];
                optional=build(p,library,@"progressiveUpgradeEncode",2,true,error,capacity);[optional release];
                p->building_quality=0;
            }
            [library release];
        }
        if (!p->queue || !p->readback_queue || !p->stages[3] || !p->transform_inputs[1] || !p->entropy[0] || !p->wide_entropy[2]) {
            if (!error[0]) metal_error(error,capacity,@"Metal command queue unavailable");
            bk_metal_progressive_free(p); return NULL;
        }
        if(capacity) error[0]=0;
        p->timing_since=metal_clock_ms();
        return p;
    }
}
static bk_metal_progressive *metal_new_with_pipeline(const char *source,size_t bytes,
    metal_pipeline_builder build,char *error,size_t capacity) {
    return metal_new_options(source,bytes,build,false,error,capacity);
}
bk_metal_progressive *bk_metal_progressive_new_options(const char *source,size_t bytes,int reduced,char *error,size_t capacity) {
    return metal_new_options(source,bytes,metal_pipeline,reduced!=0,error,capacity);
}

bk_metal_progressive *bk_metal_progressive_new(const char *source,size_t bytes,char *error,size_t capacity) {
    return metal_new_with_pipeline(source,bytes,metal_pipeline,error,capacity);
}
const char *bk_metal_progressive_upgrade_fallback(bk_metal_progressive *p) {
    return p?p->upgrade_fallback:"";
}
void bk_metal_progressive_take_timing(bk_metal_progressive *p,bk_metal_progressive_timing *timing) {
    *timing=p->timing;timing->private_status=p->private_status;timing->private_output=p->private_output;memset(&p->timing,0,sizeof(p->timing));
    double now=metal_clock_ms();timing->elapsed_ms=now-p->timing_since;p->timing_since=now;
}

enum { BK_JOB_TRANSFORM, BK_JOB_RESIDENT_TRANSFORM, BK_JOB_ENTROPY, BK_JOB_ENTROPY_WIDE,
       BK_JOB_UPGRADE_PREPARE, BK_JOB_UPGRADE_ENCODE, BK_JOB_INDEX, BK_JOB_PACK };
static id<MTLComputePipelineState> metal_job_pipeline(bk_metal_progressive *,uint32_t,const uint32_t *,char *,size_t);
static bool metal_independent_entropy(bk_metal_progressive *p,const uint32_t *m) {
    // Reserve cooperative UPGRADE preparation for clearly beneficial tiny jobs.
    if(m[4]==2) {
        if(m[0]>16 || !p->entropy[1])return true;
        NSString *key=[NSString stringWithFormat:@"scalar:%u",m[3]];
        if([p->disabled_optional_profiles containsObject:key])return true;
        char detail[8192]={0};
        if(metal_job_pipeline(p,BK_JOB_ENTROPY,m,detail,sizeof(detail)))return false;
        [p->disabled_optional_profiles addObject:key];snprintf(p->upgrade_fallback,sizeof(p->upgrade_fallback),"%s",detail);return true;
    }
    return m[0]>=128;
}
static uint32_t metal_entropy_width(bk_metal_progressive *p,const uint32_t *m) {
    // Sparse independent streams each get a group so they can spread across
    // compute units; a partially occupied 64-thread group would bottleneck them.
    return metal_independent_entropy(p,m) && m[0]<128?1:64;
}
// Hot jobs index fixed C slots. Source expansion, NSString keys and compiler
// work occur only on the first use of an uncommon profile.
static id<MTLComputePipelineState> metal_job_pipeline(bk_metal_progressive *p,uint32_t role,const uint32_t *m,char *error,size_t capacity) {
    uint32_t quality=m[3]>=0x100?m[3]-0x100+5:m[3];
    if(role==BK_JOB_TRANSFORM && m[6])role=BK_JOB_RESIDENT_TRANSFORM;
    if(m[4]>2 || quality>=8 || role>=8){metal_error(error,capacity,@"invalid macro job profile");return nil;}
    id<MTLComputePipelineState> state=p->job_pipelines[m[4]][quality][role];if(state)return state;
    static NSString *names[]={@"progressiveTransform",@"progressiveTransform",@"progressiveEntropy",@"progressiveEntropy",@"progressiveUpgradePrepare",@"progressiveUpgradeEncode",@"progressiveIndex",@"progressivePack"};
    uint32_t input=p->building_input,target=p->building_quality;bool first=p->building_source_first;
    p->building_input=m[6]?2:0;p->building_source_first=m[4]==1;p->building_quality=m[3];
    state=p->pipeline_builder(p,p->root_source,names[role],(int)m[4],role==BK_JOB_ENTROPY_WIDE || role==BK_JOB_UPGRADE_ENCODE,error,capacity);
    p->building_input=input;p->building_source_first=first;p->building_quality=target;
    if(state)p->job_pipelines[m[4]][quality][role]=state;
    return state;
}
static bool metal_compact_upgrade(bk_metal_progressive *p,const uint32_t *m) {
    if(m[4]!=2 || m[0]<=16 || !p->upgrade_encode)return false;
    NSString *key=[NSString stringWithFormat:@"compact:%u",m[3]];
    if([p->disabled_optional_profiles containsObject:key])return false;
    char detail[8192]={0};
    if(metal_job_pipeline(p,BK_JOB_UPGRADE_PREPARE,m,detail,sizeof(detail)) &&
       metal_job_pipeline(p,BK_JOB_UPGRADE_ENCODE,m,detail,sizeof(detail)))return true;
    [p->disabled_optional_profiles addObject:key];snprintf(p->upgrade_fallback,sizeof(p->upgrade_fallback),"%s",detail);return false;
}
static size_t metal_work_bytes(const uint32_t *m) {
    // Prepared values share coefficient high halves; transient scratch keeps
    // only 128 nonzero bitmaps per component for dense FIRST/SIMPLE.
    return bk_progressive_scratch_bytes(m)+(m[4]!=2 && m[0]>=128?(size_t)m[0]*3*128*4:0);
}
// Every dirty tile is dispatched in one grid; only compact payloads and status
// return to the CPU. Segment capacity depends on the pass, not a worst-case raw
// allocation for every possible stream.
int bk_metal_progressive_submit(bk_metal_progressive *p,const uint8_t *input,size_t input_bytes,
    const uint32_t *m,size_t words,bk_metal_job **out_job,char *error,size_t capacity) {
    @autoreleasepool {
        int raw=p && p->preprocessing && p->selecting;
        if(!p || !input || !out_job || (!raw && !p->selecting && !bk_progressive_validate_tiles(m,words,input_bytes))) {
            metal_error(error,capacity,@"invalid Metal tile job");return -1;
        }
        if(!raw && (m[1]&1)) {metal_error(error,capacity,@"Metal RemoteFX requires BGRA input");return -1;}
        if(!raw && m[5]>bk_progressive_cache_limit(1))return -2;
        *out_job=NULL;
        if(m[6] && (!p->analyzer.prepared || m[6]!=p->analyzer.width*4 || m[7]!=p->analyzer.height)) {
            metal_error(error,capacity,@"Metal surface not prepared");return -1;
        }
        if(!raw && m[4]==2) {
            if(p->cache_tiles!=m[5] || !p->first_valid) {
                metal_error(error,capacity,@"missing Metal FIRST coefficient cache");return -1;
            }
            for(uint32_t i=0;!p->selecting && i<m[0];i++) if(!p->first_valid[m[8+i]]) {
                metal_error(error,capacity,@"UPGRADE references an uninitialized FIRST tile");return -1;
            }
        } else if(!raw && p->cache_tiles!=m[5]) {
            uint8_t *valid=calloc(m[5],1);
            if(!valid) {metal_error(error,capacity,@"coefficient index allocation failed");return -1;}
            free(p->first_valid);p->first_valid=valid;p->cache_tiles=m[5];
        }
        metal_job_resources_take(p,m[4]);
        uint32_t phase=m[4]==2?m[3]-0x100:0;
        if(p->selecting){[p->buffers[1] release];p->buffers[1]=[p->frame_metadata[phase] retain];}
        size_t sizes[6]={input_bytes,words*4,bk_progressive_coefficient_bytes(m[5],1),
            metal_work_bytes(m)+(metal_compact_upgrade(p,m)?(size_t)m[0]*3*4098*4:0),bk_progressive_info_bytes(m),bk_progressive_scratch_bytes(m)};
        if(raw){sizes[2]=4;sizes[3]=4;sizes[5]=bk_progressive_scratch_bytes(m);}
        for(int i=0;i<6;i++) {
            MTLResourceOptions storage=i==0 || i==1 || (i==4 && !p->private_status) || (i==5 && !p->private_output)
                ?MTLResourceStorageModeShared:MTLResourceStorageModePrivate;
            int status=metal_buffer(p,&p->buffers[i],sizes[i],storage,error,capacity);
            if(status) return status;
        }
        size_t status_bytes=((size_t)bk_progressive_slots(m)+2)*4;
        if(p->private_status) {
            int status=metal_buffer(p,&p->status_readback,status_bytes,MTLResourceStorageModeShared,error,capacity);
            if(status) return status;
        }
        memcpy(p->buffers[0].contents,input,input_bytes);if(!p->selecting)memcpy(p->buffers[1].contents,m,words*4);
        // The frame analyzer leaves its command open for FIRST50. Append
        // selection and encoding so a frame has no inter-command queue gap.
        bool append_analysis=p->selecting && m[4]==1 && p->frame_dependency &&
            p->frame_dependency.status==MTLCommandBufferStatusNotEnqueued;
        id<MTLCommandBuffer> command=append_analysis?p->frame_dependency:[p->queue commandBuffer];
        if (!command) { metal_error(error,capacity,@"Metal command buffer unavailable"); return -1; }
        if(p->selecting && phase==0) {
            id<MTLComputeCommandEncoder> select=[command computeCommandEncoder];
            if (!select) { metal_error(error,capacity,@"Metal select encoder unavailable"); return -1; }
            [select setComputePipelineState:p->select_tiles];
            [select setBuffer:p->frame_plan offset:0 atIndex:0];
            [select setBuffer:p->analyzer.quality offset:0 atIndex:1];
            for(int i=0;i<3;i++)[select setBuffer:p->frame_metadata[i]?:p->frame_metadata[0] offset:0 atIndex:2+i];
            [select dispatchThreadgroups:MTLSizeMake(1,1,1) threadsPerThreadgroup:MTLSizeMake(64,1,1)];
            [select endEncoding];
        }
        if(raw) {
            id<MTLBlitCommandEncoder> clear=[command blitCommandEncoder];
            if (!clear) { metal_error(error,capacity,@"Metal clear encoder unavailable"); return -1; }
            [clear fillBuffer:p->buffers[4] range:NSMakeRange(0,p->buffers[4].length) value:0];[clear endEncoding];
            id<MTLComputeCommandEncoder> exporter=[command computeCommandEncoder];
            if (!exporter) { metal_error(error,capacity,@"Metal exporter encoder unavailable"); return -1; }
            bool retained=(p->analyzer.options&BK_FRAME_RETAINED)&&p->frame_texture;
            [exporter setComputePipelineState:retained?p->retained_export[(m[1]&4)!=0]:m[1]&4?p->export_ict8:m[1]&2?p->export_planar:m[1]&1?p->export_nv12:p->export_tiles];
            if(retained)[exporter setTexture:CVMetalTextureGetTexture(p->frame_texture) atIndex:0];
            uint32_t dimensions[6]={0,0,0,0,p->analyzer.width,p->analyzer.height};
            [exporter setBytes:dimensions length:sizeof(dimensions) atIndex:0];
            [exporter setBuffer:p->buffers[1] offset:0 atIndex:1];
            id<MTLBuffer> pixels=(p->analyzer.committed||p->analyzer.inplace)?p->analyzer.previous:p->analyzer.current;
            [exporter setBuffer:pixels?:p->buffers[0] offset:0 atIndex:2];
            [exporter setBuffer:p->buffers[4] offset:0 atIndex:3];[exporter setBuffer:p->buffers[5] offset:0 atIndex:4];
            // One group always writes a valid empty header; payload groups return immediately when unselected.
            [exporter dispatchThreadgroupsWithIndirectBuffer:p->frame_plan indirectBufferOffset:bk_progressive_frame_dispatch_offset(m[5],2) threadsPerThreadgroup:MTLSizeMake(64,1,1)];
            [exporter endEncoding];
        }
        bool independent=metal_independent_entropy(p,m);
        uint32_t entropy_width=metal_entropy_width(p,m);
        bool compact=metal_compact_upgrade(p,m);
        if(!raw && compact) {
            id<MTLComputeCommandEncoder> prep=[command computeCommandEncoder];
            if(!prep) {metal_error(error,capacity,@"Metal upgrade preparation encoder unavailable");return -1;}
            id<MTLComputePipelineState> prepState=metal_job_pipeline(p,BK_JOB_UPGRADE_PREPARE,m,error,capacity);
            if(!prepState){[prep endEncoding];return -1;}[prep setComputePipelineState:prepState];
            for(int i=0;i<6;i++) [prep setBuffer:p->buffers[i] offset:0 atIndex:i];
            [prep dispatchThreadgroups:MTLSizeMake(m[0],3,1) threadsPerThreadgroup:MTLSizeMake(64,1,1)];
            [prep endEncoding];
        }
        for(int stage=m[4]==2?1:0;!raw && stage<4;stage++) {
            id<MTLComputeCommandEncoder> encoder=[command computeCommandEncoder];
            if(!encoder) {metal_error(error,capacity,@"Metal compute encoder unavailable");return -1;}
            bool capture=stage==0 && p->frame_texture;
            id<MTLComputePipelineState> state=capture?(m[4]==1?p->source_first_transform[p->source_shape]:p->source_transform[p->source_shape]):metal_job_pipeline(p,stage==0?BK_JOB_TRANSFORM:stage==1 && compact?BK_JOB_UPGRADE_ENCODE:stage==1?(independent?BK_JOB_ENTROPY_WIDE:BK_JOB_ENTROPY):stage==2?BK_JOB_INDEX:BK_JOB_PACK,m,error,capacity);
            if(!state){[encoder endEncoding];return -1;}[encoder setComputePipelineState:state];
            for(int i=0;i<6;i++) [encoder setBuffer:i==0 && m[6] && !(p->analyzer.options&BK_FRAME_RETAINED)?((p->analyzer.committed||p->analyzer.inplace)?p->analyzer.previous:p->analyzer.current):p->buffers[i] offset:0 atIndex:i];
            if(capture) {
                [encoder setTexture:CVMetalTextureGetTexture(p->frame_texture) atIndex:0];
                if(p->source_shape!=1)metal_bind_sampling(p,encoder,p->frame_parameters.contents,p->frame_parameters.length/4-8);
                [encoder setBuffer:p->frame_parameters offset:0 atIndex:7];
            }
            bool shared=capture && m[4]==0;
            MTLSize groups=MTLSizeMake(stage==2?1:stage==3?MIN(m[0]*6,1024u):stage==1 && independent?(m[0]+entropy_width-1)/entropy_width:m[0],(shared?1:stage<2?3:stage==3?(m[0]*6+1023)/1024:1),1);
            MTLSize threads=MTLSizeMake(shared?384:stage==0?128:stage==1?entropy_width:64,1,1);
            if(p->selecting && stage!=2) {
                uint32_t argument=stage==3?2:stage;
                [encoder dispatchThreadgroupsWithIndirectBuffer:p->frame_plan
                    indirectBufferOffset:bk_progressive_phase_dispatch_offset(m[5],phase,argument) threadsPerThreadgroup:threads];
            } else [encoder dispatchThreadgroups:groups threadsPerThreadgroup:threads];
            [encoder endEncoding];
            if(p->selecting && stage==1 && m[4]!=2 && m[0]>=128) {
                id<MTLComputeCommandEncoder> sparse=[command computeCommandEncoder];
                if(!sparse) {metal_error(error,capacity,@"Metal sparse entropy encoder unavailable");return -1;}
                id<MTLComputePipelineState> sparseState=metal_job_pipeline(p,BK_JOB_ENTROPY,m,error,capacity);
                if(!sparseState){[sparse endEncoding];return -1;}[sparse setComputePipelineState:sparseState];
                for(int i=0;i<6;i++)[sparse setBuffer:p->buffers[i] offset:0 atIndex:i];
                [sparse dispatchThreadgroupsWithIndirectBuffer:p->frame_plan
                    indirectBufferOffset:bk_progressive_phase_dispatch_offset(m[5],phase,3)
                    threadsPerThreadgroup:MTLSizeMake(64,1,1)];
                [sparse endEncoding];
            }
        }
        if(p->private_status) {
            id<MTLBlitCommandEncoder> blit=[command blitCommandEncoder];
            if(!blit) {metal_error(error,capacity,@"Metal status readback encoder unavailable");return -1;}
            [blit copyFromBuffer:p->buffers[4] sourceOffset:0 toBuffer:p->status_readback destinationOffset:0 size:status_bytes];
            [blit endEncoding];
        }
        bk_metal_job *job=calloc(1,sizeof(*job));
        if(!job) {metal_error(error,capacity,@"job allocation failed");return -1;}
        job->done=dispatch_semaphore_create(0);
        if (!job->done) { free(job); metal_error(error,capacity,@"Metal completion semaphore unavailable"); return -1; }
        job->selected=p->selecting;
        if(job->selected) {
            job->plan=[p->frame_plan retain];
            // A combined command already reports analysis failures and timing.
            if(!append_analysis)job->dependency=[p->frame_dependency retain];
        }
        job->slots=bk_progressive_slots(m);job->pass=m[4];job->tiles=m[0];
        job->submitted=metal_clock_ms();
        for(int i=0;i<6;i++) if(i!=2) {job->buffers[i]=p->buffers[i];p->buffers[i]=nil;}
        job->status_readback=p->status_readback;p->status_readback=nil;
        job->output_readback=p->output_readback;p->output_readback=nil;
        bool private_status=p->private_status,private_output=p->private_output;
        id<MTLCommandQueue> readback_queue=p->readback_queue;
        // Job completion can unblock Close immediately. Release the source
        // mapping before signaling the consumer or starting private readback.
        CVMetalTextureRef texture = m[4]!=2 ? p->frame_texture : NULL;
        CVPixelBufferRef pixel = texture ? p->frame_pixel : NULL;
        if (texture) CFRetain(texture);
        if (pixel) CFRetain(pixel);
        [command addCompletedHandler:^(id<MTLCommandBuffer> completed) {
            @autoreleasepool {
                if (texture) CFRelease(texture);
                if (pixel) CFRelease(pixel);
                job->gpu_ms=metal_gpu_ms(completed);
                if(completed.status!=MTLCommandBufferStatusCompleted || (job->dependency && job->dependency.status!=MTLCommandBufferStatusCompleted)) {
                    metal_error(job->error,sizeof(job->error),metal_failure(@"Metal compute failed",completed.error));
                    job->failed=1;
                } else {
                    uint32_t *status=(private_status?job->status_readback:job->buffers[4]).contents;
                    if(job->selected) {
                        uint32_t count=((uint32_t *)job->buffers[1].contents)[0];
                        if(count>job->tiles){metal_error(job->error,sizeof(job->error),@"Progressive Metal tile selection overflow");job->failed=1;}
                        else {job->tiles=count;job->slots=MAX(48u,count*6);}
                    }
                    if(!job->failed)job->bytes=status[job->slots];
                    if(status[job->slots+1] || (!job->bytes && (!job->selected || (job->tiles && !raw))) || job->bytes>job->buffers[5].length || job->bytes%4) {
                        metal_error(job->error,sizeof(job->error),@"Progressive Metal segment overflow");job->failed=1;
                    }
                }
                if(!job->failed && private_output && job->bytes) {
                    if(!job->output_readback || job->output_readback.length<job->bytes) {
                        [job->output_readback release];
                        job->output_readback=[readback_queue.device newBufferWithLength:job->bytes options:MTLResourceStorageModeShared];
                    }
                    id<MTLCommandBuffer> readback=[readback_queue commandBuffer];
                    id<MTLBlitCommandEncoder> blit=job->output_readback?[readback blitCommandEncoder]:nil;
                    if(blit) {
                        [blit copyFromBuffer:job->buffers[5] sourceOffset:0 toBuffer:job->output_readback destinationOffset:0 size:job->bytes];
                        [blit endEncoding];
                        [readback addCompletedHandler:^(id<MTLCommandBuffer> copied) {
                            if(copied.status!=MTLCommandBufferStatusCompleted) {
                                metal_error(job->error,sizeof(job->error),metal_failure(@"Metal readback failed",copied.error));job->failed=1;
                            }
                            job->gpu_ms+=metal_gpu_ms(copied);
                            job->elapsed_ms=metal_clock_ms()-job->submitted;
                            dispatch_semaphore_signal(job->done);
                        }];
                        [readback commit];
                        return;
                    }
                    metal_error(job->error,sizeof(job->error),@"Metal output readback allocation failed");job->failed=1;
                }
                job->elapsed_ms=metal_clock_ms()-job->submitted;
                dispatch_semaphore_signal(job->done);
            }
        }];
        // Cache validity is speculative until completion. A failed submitted job
        // terminates the stream; it must never be retried out of order.
        for(uint32_t i=0;!raw && i<m[0];i++) {
            if(m[4]==1) p->first_valid[m[8+i]]=1;
            else if(m[4]==0) p->first_valid[i]=0;
        }
        [command commit];
        *out_job=job;return 0;
    }
}
// Wait and CPU copy run on the completion worker, without holding the session
// lock. In particular, neither blocks submission of the next FIRST or UPGRADE.
int bk_metal_job_wait(bk_metal_job *job,uint8_t **output,size_t *bytes,uint32_t *lengths,char *error,size_t capacity) {
    dispatch_semaphore_wait(job->done,DISPATCH_TIME_FOREVER);
    *output=NULL;*bytes=0;
    if(job->failed) {snprintf(error,capacity,"%s",job->error);return -1;}
    double copying=metal_clock_ms();
    uint8_t *result=malloc(MAX(1u,job->bytes));
    if(!result) {metal_error(error,capacity,@"output allocation failed");return -1;}
    id<MTLBuffer> readable=job->buffers[5].storageMode==MTLStorageModePrivate?job->output_readback:job->buffers[5];
    if(job->bytes)memcpy(result,readable.contents,job->bytes);
    memcpy(lengths,(job->status_readback?:job->buffers[4]).contents,job->slots*4);
    job->copy_ms=metal_clock_ms()-copying;
    *output=result;*bytes=job->bytes;return 0;
}
// Called under the owner lock after wait, including on errors. Recycle storage
// only once the consumer has copied its result.
void bk_metal_job_recycle(bk_metal_progressive *p,bk_metal_job *job) {
    p->timing.jobs++;
    p->timing.copy_ms=MAX(p->timing.copy_ms,job->copy_ms);
    if(job->pass==2) {
        p->timing.upgrade_gpu_ms=MAX(p->timing.upgrade_gpu_ms,job->gpu_ms);
        p->timing.upgrade_gpu_total_ms+=job->gpu_ms;p->timing.upgrade_jobs++;p->timing.upgrade_tiles+=job->tiles;
    } else {
        p->timing.base_gpu_ms=MAX(p->timing.base_gpu_ms,job->gpu_ms);
        p->timing.base_gpu_total_ms+=job->gpu_ms;p->timing.base_jobs++;p->timing.base_tiles+=job->tiles;
    }
    // End-to-end GPU completion latency, not blocking time on the submit thread.
    p->timing.wait_ms=MAX(p->timing.wait_ms,job->elapsed_ms);
    p->timing.wait_extra_total_ms+=MAX(0,job->elapsed_ms-job->gpu_ms);
    [job->plan release];job->plan=nil;[job->dependency release];job->dependency=nil;
    unsigned bucket=job->pass==2;
    for(unsigned i=0;i<2;i++)if(!p->recycled[bucket][i]){p->recycled[bucket][i]=job;return;}
    metal_job_resources_free(job);
}
int bk_metal_progressive_run_tiles(bk_metal_progressive *p,const uint8_t *input,size_t input_bytes,
    const uint32_t *m,size_t words,uint8_t **output,size_t *output_bytes,uint32_t *lengths,char *error,size_t capacity) {
    bk_metal_job *job=NULL;
    int result=bk_metal_progressive_submit(p,input,input_bytes,m,words,&job,error,capacity);
    if(result)return result;
    result=bk_metal_job_wait(job,output,output_bytes,lengths,error,capacity);
    bk_metal_job_recycle(p,job);return result;
}

int bk_metal_progressive_run(bk_metal_progressive *p,const uint8_t *input,size_t input_bytes,
    const uint32_t *m,uint8_t **output,size_t *output_bytes,uint32_t *lengths,char *error,size_t capacity) {
    return bk_metal_progressive_run_tiles(p,input,input_bytes,m,16,output,output_bytes,lengths,error,capacity);
}
int bk_metal_progressive_surface_init(bk_metal_progressive *p,const char *source,size_t bytes,
                                      char *error,size_t capacity) {
    @autoreleasepool {
        if (!p || p->surface || !source || !bytes) {
            metal_error(error,capacity,@"invalid Metal surface shader configuration"); return -1;
        }
        NSString *library = metal_shader_source(p,source,bytes,error,capacity);
        if (!library) return -1;
        p->surface = metal_pipeline(p,library,@"progressiveSurface",-1,false,error,capacity);
        p->surface_frame=metal_pipeline(p,library,@"progressiveSurfaceFrame",-1,false,error,capacity);
        p->idle_plan=metal_pipeline(p,library,@"progressiveIdlePlan",-1,false,error,capacity);
        p->select_tiles=metal_pipeline(p,library,@"progressiveSelect",-1,false,error,capacity);
        if(p->preprocessing)p->export_tiles=metal_pipeline(p,library,@"frameExport",-1,false,error,capacity);
        if(p->preprocessing)p->export_ict8=metal_pipeline(p,library,@"frameExportICT8",-1,false,error,capacity);
        [library release];
        if(p->preprocessing) {
            NSString *nv12=[@"#define BK_FRAME_NV12 1\n" stringByAppendingString:[[[NSString alloc] initWithBytes:source length:bytes encoding:NSUTF8StringEncoding] autorelease]];
            library=metal_shader_source(p,nv12.UTF8String,strlen(nv12.UTF8String),error,capacity);
            if(library) {
                p->surface_frame_nv12=metal_pipeline(p,library,@"progressiveSurfaceFrame",-1,false,error,capacity);
                p->export_nv12=metal_pipeline(p,library,@"frameExport",-1,false,error,capacity);
                [library release];
            }
            if (!p->surface_frame_nv12 || !p->export_nv12)return -1;
        }
        if(p->preprocessing) {
            NSString *planar=[@"#define BK_EXPORT_PLANAR 1\n" stringByAppendingString:[[[NSString alloc] initWithBytes:source length:bytes encoding:NSUTF8StringEncoding] autorelease]];
            library=metal_shader_source(p,planar.UTF8String,strlen(planar.UTF8String),error,capacity);
            if(!library)return -1;
            p->export_planar=metal_pipeline(p,library,@"frameExport",-1,false,error,capacity);
            [library release];
            if(!p->export_planar)return -1;
        }
        if(p->preprocessing) {
            NSString *surface=[[[NSString alloc] initWithBytes:source length:bytes encoding:NSUTF8StringEncoding] autorelease];
            NSString *joined=[@"#define BK_RETAINED_COMPARE 1\n" stringByAppendingString:surface];
            library=metal_shader_source(p,joined.UTF8String,strlen(joined.UTF8String),error,capacity);
            if(!library)return -1;
            p->building_compare=true;p->building_snapshot=true;p->building_input=BK_SOURCE_BGRA_DIRECT;p->building_borders=false;
            p->source_compare[2]=metal_pipeline(p,library,@"progressiveSurfaceFrame",-1,false,error,capacity);
            p->retained_export[0]=metal_pipeline(p,library,@"frameExport",-1,false,error,capacity);
            p->retained_export[1]=metal_pipeline(p,library,@"frameExportICT8",-1,false,error,capacity);
            p->building_compare=false;p->building_snapshot=false;p->building_input=0;
            [library release];
            if(!p->source_compare[2]||!p->retained_export[0]||!p->retained_export[1])return -1;
        }
        if(!p->preprocessing) {
            NSString *surface=[[[NSString alloc] initWithBytes:source length:bytes encoding:NSUTF8StringEncoding] autorelease];
            NSString *joined=[NSString stringWithFormat:@"#define BK_RETAINED_COMPARE 1\n#define BK_STANDARD_SOURCE 1\n%@\n%@",p->transform_source,surface];
            library=metal_shader_source(p,joined.UTF8String,strlen(joined.UTF8String),error,capacity);
            if(!library)return -1;
            for(int direct=0;direct<3;direct++) {
                p->building_borders=direct==2;
                p->building_input=direct==1?BK_SOURCE_BGRA_DIRECT:BK_SOURCE_BGRA_SAMPLED;
                p->source_transform[direct]=metal_pipeline(p,library,@"progressiveSourceTransform",-1,false,error,capacity);
                if(!p->source_transform[direct]){[library release];return -1;}
                p->building_source_first=true;
                p->source_first_transform[direct]=metal_pipeline(p,library,@"progressiveSourceTransform",-1,false,error,capacity);
                p->building_source_first=false;
                if(!p->source_first_transform[direct]){[library release];return -1;}
            }
            p->building_compare=true;
            for(int policy=0;policy<4;policy++) {
                p->building_borders=policy==3;
                p->building_input=(policy==1 || policy==2)?BK_SOURCE_BGRA_DIRECT:BK_SOURCE_BGRA_SAMPLED;
                p->building_snapshot=policy==2;
                p->source_compare[policy]=metal_pipeline(p,library,@"progressiveSurfaceFrame",-1,false,error,capacity);
                if(!p->source_compare[policy]){p->building_compare=false;p->building_snapshot=false;[library release];return -1;}
            }
            p->building_compare=false;p->building_snapshot=false;p->building_borders=false;p->building_input=0;
            [library release];
        }

        if (!p->surface || !p->surface_frame || !p->idle_plan || !p->select_tiles || (p->preprocessing && (!p->export_tiles||!p->export_ict8))) return -1;
        CVReturn status = CVMetalTextureCacheCreate(NULL,NULL,p->device,NULL,&p->textures);
        if (status) { metal_error(error,capacity,@"CVMetalTextureCache unavailable"); return -1; }
        return 0;
    }
}
int bk_metal_progressive_surface_prepare(bk_metal_progressive *p,uintptr_t handle,const uint32_t *parameters,
    size_t words,uint32_t *flags,int *reset,char *error,size_t capacity) {
    @autoreleasepool {
        if (!p || !p->surface || !p->textures || !handle || !flags || !reset ||
            !bk_progressive_surface_moves_validate(parameters,words)) {
            metal_error(error,capacity,@"invalid immutable Metal surface"); return -1;
        }
        double preparing=metal_clock_ms();
        CVPixelBufferRef pixel = (CVPixelBufferRef)handle;
        if (CVPixelBufferGetWidth(pixel)!=parameters[0] || CVPixelBufferGetHeight(pixel)!=parameters[1] ||
            CVPixelBufferGetPixelFormatType(pixel)!=kCVPixelFormatType_32BGRA) {
            metal_error(error,capacity,@"Metal snapshot must be a matching BGRA CVPixelBuffer"); return -1;
        }
        uint32_t w=parameters[4],h=parameters[5],tiles=((w+63)/64)*((h+63)/64);
        if(bk_frame_surface_prepare(p,&p->analyzer,parameters,0,BK_FRAME_SEPARATE|BK_FRAME_FLOAT_PIXELS,(size_t)tiles*4,reset,error,capacity))return -1;
        if(*reset&&p->first_valid)memset(p->first_valid,0,p->cache_tiles);
        if(metal_buffer(p,&p->parameters,(words+8)*4,MTLResourceStorageModeShared,error,capacity))return -1;
        uint32_t *values=p->parameters.contents;
        metal_sampling_parameters(values,parameters,words);
        if(*reset)values[10]=1;
        CVMetalTextureRef mapped = NULL;
        NSDictionary *attrs=@{(id)kCVMetalTextureUsage:@(MTLTextureUsageShaderRead)};
        CVReturn status = CVMetalTextureCacheCreateTextureFromImage(NULL,p->textures,pixel,(CFDictionaryRef)attrs,
            MTLPixelFormatBGRA8Unorm,parameters[0],parameters[1],0,&mapped);
        if (status || !mapped) { metal_error(error,capacity,@"cannot map IOSurface to a Metal texture"); return -1; }
        // Keep the CVMetalTexture reference alive until its GPU commands finish.
        id<MTLCommandBuffer> command=[p->queue commandBuffer];
        bool sparse=(values[11]&2)&&!values[10];
 if(sparse || ((values[11]&32)&&!values[10])){id<MTLBlitCommandEncoder> blit=[command blitCommandEncoder];
 [blit copyFromBuffer:p->analyzer.previous sourceOffset:0 toBuffer:p->analyzer.current destinationOffset:0 size:w*h*12];
 [blit fillBuffer:p->analyzer.flags range:NSMakeRange(0,tiles*4) value:0];[blit endEncoding];}
 id<MTLComputeCommandEncoder> encoder=[command computeCommandEncoder];
        if (!encoder) { CFRelease(mapped); metal_error(error,capacity,@"Metal surface encoder unavailable"); return -1; }
        [encoder setComputePipelineState:p->surface];
        [encoder setTexture:CVMetalTextureGetTexture(mapped) atIndex:0];
        metal_bind_sampling(p,encoder,values,words);
        [encoder setBuffer:p->parameters offset:0 atIndex:0];
        [encoder setBuffer:p->analyzer.current offset:0 atIndex:1];
        [encoder setBuffer:p->analyzer.previous offset:0 atIndex:2];
        [encoder setBuffer:p->analyzer.flags offset:0 atIndex:3];
        uint32_t comparisons=bk_progressive_surface_comparisons(values);
 if(comparisons)[encoder dispatchThreadgroups:sparse?MTLSizeMake(comparisons,1,1):MTLSizeMake((w+63)/64,(h+63)/64,1) threadsPerThreadgroup:MTLSizeMake(64,1,1)];
        [encoder endEncoding];
        int result=metal_wait(command,error,capacity);
        CFRelease(mapped);
        if (result) return -1;
        double gpu_ms=metal_gpu_ms(command);
        p->timing.surface_gpu_ms=MAX(p->timing.surface_gpu_ms,gpu_ms);
        p->timing.surface_gpu_total_ms+=gpu_ms;p->timing.surface_jobs++;
        memcpy(flags,p->analyzer.flags.contents,(size_t)tiles*4);
        bk_frame_analyzer_ready(&p->analyzer);
        // All commands are complete; discard cache-only mappings so released
        // capture leases cannot pin an unbounded number of producer surfaces.
        CVMetalTextureCacheFlush(p->textures,0);
        p->timing.surface_ms=MAX(p->timing.surface_ms,metal_clock_ms()-preparing);
        return 0;
    }
}
int bk_metal_progressive_surface_commit(bk_metal_progressive *p,char *error,size_t capacity) {
    @autoreleasepool {
        if (!p || !p->analyzer.prepared) { metal_error(error,capacity,@"no prepared Metal surface"); return -1; }
        return bk_frame_analyzer_commit(&p->analyzer);
    }
}

#include "progressive_frame_darwin.inc"
