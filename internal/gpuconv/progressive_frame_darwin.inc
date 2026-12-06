int bk_metal_frame_matches(const bk_metal_progressive *p, uint32_t width, uint32_t height) {
    return p && p->analyzer.valid && (p->analyzer.options & BK_FRAME_PROGRESSIVE) && p->analyzer.width == width && p->analyzer.height == height;
}

// Entire capture graphs are submitted without reading intermediate GPU state.
// Metadata compaction precedes the existing encoders on the same ordered queue.
static int metal_frame_submit(bk_metal_progressive *p,uintptr_t handle,const uint32_t *parameters,
    size_t words,uint32_t quant,uint32_t budget,uint32_t first_quality,bk_metal_job **jobs,char *error,size_t capacity,bool immutable) {
    @autoreleasepool {
        uint32_t mode=first_quality>>16,nv12=mode&1,planar=(mode>>1)&1;first_quality&=65535;
        if((mode>2&&mode!=4) || (mode==4&&(!p||!p->preprocessing)) || (planar&&(nv12||!p||!p->preprocessing||first_quality!=100||budget)))return -1;
        if(!p || !p->select_tiles || !jobs || quant<6 || quant>15 || budget>16384 || (first_quality!=50 && first_quality!=100) ||
           (handle && !bk_progressive_surface_moves_validate(parameters,words)) ||
           (!handle && (!p->analyzer.valid || !(p->analyzer.options & BK_FRAME_PROGRESSIVE)))) {
            metal_error(error,capacity,@"invalid GPU frame submission");return -1;
        }
        if(nv12 && !p->preprocessing){metal_error(error,capacity,@"Metal RemoteFX requires BGRA input");return -1;}
        for(int i=0;i<3;i++)jobs[i]=NULL;
        if(first_quality==100)budget=0;
        uint32_t w=handle?parameters[4]:p->analyzer.width,h=handle?parameters[5]:p->analyzer.height;
        uint32_t tiles=((w+63)/64)*((h+63)/64);
        if(tiles>(p->preprocessing?16384u:bk_progressive_cache_limit(1))){metal_error(error,capacity,@"GPU frame exceeds coefficient cache capacity");return -2;}
        bool direct=handle && bk_progressive_sample_direct(parameters);
        bool source=handle && !p->preprocessing && !nv12 &&  p->source_transform[direct?1:0];
        bool retained=(source||p->preprocessing) && !nv12 && !planar && direct && immutable;
        uint32_t comparison_count=0;
 int reset=0;
        if(handle&&bk_frame_surface_prepare(p,&p->analyzer,parameters,quant|(first_quality<<8)|(nv12<<24),
            (retained?BK_FRAME_RETAINED:BK_FRAME_SEPARATE)|BK_FRAME_PROGRESSIVE|BK_FRAME_FLOAT_PIXELS,0,&reset,error,capacity))return -1;
        p->analyzer.inplace=handle&&!retained&&!reset&&bk_progressive_surface_inplace(parameters);
        // The result owns this capture's immutable plan until all passes finish.
        // Metal appends a fourth indirect record for cooperative sparse entropy.
        id<MTLBuffer> plan=[p->device newBufferWithLength:bk_progressive_frame_plan_words(tiles)*4 options:MTLResourceStorageModeShared];
        if(!plan){metal_error(error,capacity,@"GPU frame plan allocation failed");return -1;}
        [p->frame_plan release];p->frame_plan=plan;
        if(!budget)for(int i=1;i<3;i++){[p->frame_metadata[i] release];p->frame_metadata[i]=nil;}
        for(uint32_t stage=0;stage<(budget?3u:1u);stage++) {
            uint32_t n=stage?MIN(tiles,budget):tiles,count=MAX(16u,8+n);
            [p->frame_metadata[stage] release];p->frame_metadata[stage]=[p->device newBufferWithLength:count*4 options:MTLResourceStorageModeShared];
            if(!p->frame_metadata[stage]){metal_error(error,capacity,@"frame selection metadata allocation failed");return -1;}
            uint32_t *m=p->frame_metadata[stage].contents;memset(m,0,count*4);
            m[0]=n;m[1]=mode;m[2]=p->preprocessing?0:quant;m[3]=stage?0x100+stage:first_quality==100?0:0x100;m[4]=stage?2:first_quality==100?0:1;m[5]=tiles;
            if(!stage){m[6]=w*4;m[7]=h;}
        }
        id<MTLCommandBuffer> command=[p->queue commandBuffer];
        if (!command) { metal_error(error,capacity,@"Metal frame command buffer unavailable"); return -1; }
        if(reset || (handle && parameters[10])) {
            id<MTLBlitCommandEncoder> clear=[command blitCommandEncoder];
            if (!clear) { metal_error(error,capacity,@"Metal clear encoder unavailable"); return -1; }
            [clear fillBuffer:p->analyzer.quality range:NSMakeRange(0,(tiles+1)*4) value:0];[clear endEncoding];
        }

        if(handle&&!retained&&!reset&&(parameters[11]&(2|32))&&!parameters[10]&&!p->analyzer.inplace) {
            // COPY candidates read the old immutable history; preserve clean
            // pixels in the separate destination before sparse comparisons.
            id<MTLBlitCommandEncoder> copy=[command blitCommandEncoder];
            if (!copy) { metal_error(error,capacity,@"Metal copy encoder unavailable"); return -1; }
            [copy copyFromBuffer:p->analyzer.previous sourceOffset:0 toBuffer:p->analyzer.current destinationOffset:0 size:(size_t)w*h*12];[copy endEncoding];
        }

        CVMetalTextureRef next_texture=NULL;CVPixelBufferRef next_pixel=NULL;
        if(handle) {
            CVPixelBufferRef pixel=(CVPixelBufferRef)handle;
            if(CVPixelBufferGetWidth(pixel)!=parameters[0] || CVPixelBufferGetHeight(pixel)!=parameters[1] ||
               CVPixelBufferGetPixelFormatType(pixel)!=(nv12?kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange:kCVPixelFormatType_32BGRA)) {
                metal_error(error,capacity,@"GPU frame requires BGRA CVPixelBuffer");return -1;
            }
            id<MTLBuffer> params=[p->device newBufferWithLength:(words+8)*4 options:MTLResourceStorageModeShared];
            if(!params){metal_error(error,capacity,@"GPU frame parameter allocation failed");return -1;}
            uint32_t *values=params.contents;metal_sampling_parameters(values,parameters,words);values[2]=budget|(first_quality<<16);if(reset)values[10]=1;
            CVMetalTextureRef mapped=NULL;
            NSDictionary *attrs=@{(id)kCVMetalTextureUsage:@(MTLTextureUsageShaderRead)};
            CVReturn status=CVMetalTextureCacheCreateTextureFromImage(NULL,p->textures,pixel,(CFDictionaryRef)attrs,
                nv12?MTLPixelFormatR8Unorm:MTLPixelFormatBGRA8Unorm,parameters[0],parameters[1],0,&mapped);
            if(status || !mapped){[params release];metal_error(error,capacity,@"GPU frame texture mapping failed");return -1;}
            CVMetalTextureRef uv=NULL;
            if(nv12) {
                status=CVMetalTextureCacheCreateTextureFromImage(NULL,p->textures,pixel,(CFDictionaryRef)attrs,
                    MTLPixelFormatRG8Unorm,(parameters[0]+1)/2,(parameters[1]+1)/2,1,&uv);
                if(status||!uv){CFRelease(mapped);[params release];metal_error(error,capacity,@"NV12 chroma mapping failed");return -1;}
            }
            bool sparse=(values[11]&2)&&!values[10];
            if(sparse || ((values[11]&32) && !values[10])) {
                uint32_t options[2]={tiles,budget};id<MTLComputeCommandEncoder> idle=[command computeCommandEncoder];
                if (!idle) { if (uv) CFRelease(uv); CFRelease(mapped); [params release]; metal_error(error,capacity,@"Metal idle encoder unavailable"); return -1; }
                [idle setComputePipelineState:p->idle_plan];[idle setBuffer:plan offset:0 atIndex:0];
                [idle setBuffer:p->analyzer.quality offset:0 atIndex:1];[idle setBytes:options length:sizeof(options) atIndex:2];[idle setBuffer:params offset:0 atIndex:3];
                [idle dispatchThreadgroups:MTLSizeMake((tiles+63)/64,1,1) threadsPerThreadgroup:MTLSizeMake(64,1,1)];[idle endEncoding];
            }
            id<MTLComputeCommandEncoder> e=[command computeCommandEncoder];
            if (!e) { if (uv) CFRelease(uv); CFRelease(mapped); [params release]; metal_error(error,capacity,@"Metal frame encoder unavailable"); return -1; }
            id<MTLComputePipelineState> pipeline=nv12?p->surface_frame_nv12:p->surface_frame;
            bool borders=!nv12 && bk_progressive_sample_black(values);
            uint32_t shape=direct?1:borders?2:0;
            if(source||retained)pipeline=p->source_compare[retained?2:borders?3:shape];

            [e setComputePipelineState:pipeline];
            // Generic preprocessing always uses its matrix-sampling pipeline.
            if(!(direct && (source||retained)))metal_bind_sampling(p,e,values,words);
            CVMetalTextureRef old_texture = retained ? p->baseline_texture : NULL;
            CVPixelBufferRef old_pixel = retained ? p->baseline_pixel : NULL;
            if(retained) {
                // Reset skips old pixels; bind this frame as an unused fallback.
                [e setTexture:CVMetalTextureGetTexture(old_texture?:mapped) atIndex:1];
                if(old_texture)CFRetain(old_texture);
                if(old_pixel)CFRetain(old_pixel);
                next_texture=(CVMetalTextureRef)CFRetain(mapped);
                next_pixel=(CVPixelBufferRef)CFRetain(pixel);
            }
            if(uv)[e setTexture:CVMetalTextureGetTexture(uv) atIndex:1];[e setTexture:CVMetalTextureGetTexture(mapped) atIndex:0];
            [e setBuffer:params offset:0 atIndex:0];[e setBuffer:p->analyzer.inplace?p->analyzer.previous:p->analyzer.current offset:0 atIndex:1];
            [e setBuffer:p->analyzer.previous offset:0 atIndex:2];[e setBuffer:plan offset:0 atIndex:3];
            [e setBuffer:p->analyzer.quality offset:0 atIndex:4];

            uint32_t comparisons=bk_progressive_surface_comparisons(values);comparison_count=comparisons;
            if(comparisons)[e dispatchThreadgroups:sparse?MTLSizeMake(comparisons,1,1):MTLSizeMake((w+63)/64,(h+63)/64,1) threadsPerThreadgroup:MTLSizeMake(64,1,1)];
            [e endEncoding];
            if(source||retained) {
                p->frame_texture=(CVMetalTextureRef)CFRetain(mapped);
                p->frame_pixel=(CVPixelBufferRef)CFRetain(pixel);
                p->frame_parameters=[params retain];p->source_shape=shape;
            }
            [params release];
            CFRetain(pixel);
            // A failed submission can leave analysis queued with no published
            // job. Keep its cache alive until the last mapped texture is freed.
            CVMetalTextureCacheRef cache = (CVMetalTextureCacheRef)CFRetain(p->textures);
            [command addCompletedHandler:^(id<MTLCommandBuffer> completed) {
                if (old_texture) CFRelease(old_texture);
                if (old_pixel) CFRelease(old_pixel);
                if (uv) CFRelease(uv);
                CFRelease(mapped);
                CFRelease(pixel);
                CFRelease(cache);
            }];
        } else {
            uint32_t options[2]={tiles,budget};
            id<MTLComputeCommandEncoder> e=[command computeCommandEncoder];
            if (!e) { metal_error(error,capacity,@"Metal frame encoder unavailable"); return -1; }
            [e setComputePipelineState:p->idle_plan];[e setBuffer:plan offset:0 atIndex:0];
            [e setBuffer:p->analyzer.quality offset:0 atIndex:1];[e setBytes:options length:sizeof(options) atIndex:2];uint32_t no_capture[12]={0};[e setBytes:no_capture length:sizeof(no_capture) atIndex:3];
            [e dispatchThreadgroups:MTLSizeMake((tiles+63)/64,1,1) threadsPerThreadgroup:MTLSizeMake(64,1,1)];[e endEncoding];
        }
        // FIRST50 appends its encoders and commits this command. SIMPLE100
        // keeps separate submission; its latency benefit was not consistent.
        // Mappings remain owned until the command's completion handlers run.
        if(first_quality==100)[command commit];
        bk_frame_analyzer_ready(&p->analyzer);
        p->selecting=1;p->frame_dependency=command;
        int result=0;uint8_t dummy[4]={0};
        for(uint32_t stage=0;stage<(budget?3u:1u);stage++) {
            uint32_t n=stage?MIN(tiles,budget):tiles,count=MAX(16u,8+n);
            uint32_t *m=calloc(count,4);
            if(!m){metal_error(error,capacity,@"GPU frame metadata allocation failed");result=-1;break;}
            m[0]=n;m[1]=mode;m[2]=p->preprocessing?0:quant;m[3]=stage?0x100+stage:first_quality==100?0:0x100;m[4]=stage?2:first_quality==100?0:1;m[5]=tiles;
            if(!stage){m[6]=w*4;m[7]=h;}
            for(uint32_t i=0;i<n;i++)m[8+i]=i;
            result=bk_metal_progressive_submit(p,dummy,4,m,count,&jobs[stage],error,capacity);
            free(m);if(result)break;
 if(!stage){jobs[0]->comparison[0]=handle?tiles:0;jobs[0]->comparison[1]=jobs[0]->comparison[2]=comparison_count;}
        }
        // Preserve cleanup if allocation/validation failed before submission:
        // the analysis completion handlers release their retained mappings.
        if(result && command.status==MTLCommandBufferStatusNotEnqueued)[command commit];
        if(p->frame_texture)CFRelease(p->frame_texture);
        if(p->frame_pixel)CFRelease(p->frame_pixel);
        [p->frame_parameters release];p->frame_parameters=nil;p->frame_texture=NULL;p->frame_pixel=NULL;
        p->selecting=0;p->frame_dependency=nil;
        if(result)bk_frame_analyzer_invalidate(&p->analyzer);
        else if(handle) {
            bk_frame_analyzer_commit(&p->analyzer);
            if(p->baseline_texture)CFRelease(p->baseline_texture);
            if(p->baseline_pixel)CFRelease(p->baseline_pixel);
            p->baseline_texture=next_texture;p->baseline_pixel=next_pixel;
            next_texture=NULL;next_pixel=NULL;
        }
        if(next_texture)CFRelease(next_texture);
        if(next_pixel)CFRelease(next_pixel);
        // Command buffers retain GPU resources. Flush only the mapping cache;
        // explicit mapped/pixel references above survive until GPU completion.
        if(handle)CVMetalTextureCacheFlush(p->textures,0);
        return result;
    }
}
// Legacy callers may reuse their CVPixelBuffer after this frame completes.
int bk_metal_frame_submit(bk_metal_progressive *p,uintptr_t handle,const uint32_t *parameters,
    size_t words,uint32_t quant,uint32_t budget,uint32_t first_quality,bk_metal_job **jobs,char *error,size_t capacity) {
    return metal_frame_submit(p,handle,parameters,words,quant,budget,first_quality,jobs,error,capacity,false);
}
int bk_metal_frame_submit_snapshot(bk_metal_progressive *p,uintptr_t handle,const uint32_t *parameters,
    size_t words,uint32_t quant,uint32_t budget,uint32_t first_quality,bk_metal_job **jobs,char *error,size_t capacity) {
    return metal_frame_submit(p,handle,parameters,words,quant,budget,first_quality,jobs,error,capacity,true);
}

void bk_metal_job_comparison(bk_metal_job *job,uint32_t *stats){memcpy(stats,job->comparison,12);}
uint32_t bk_metal_job_selection(bk_metal_job *job,uint32_t *indices,uint32_t *plan) {
    // Caller has waited for ALL frame passes before inspecting the final plan.
    uint32_t *m=job->buffers[1].contents,n=m[0];
    if(indices && n)memcpy(indices,m+8,n*4);
    if(plan)memcpy(plan,job->plan.contents,(m[5]*2+3)*4);
    return n;
}

// A native stream owns jobs through their final encoded output read. Polling
// publishes views only after every selector has finished the shared frame plan.
typedef struct {
    bk_metal_job *jobs[3];
    int waited[3];
    uint32_t tiles;
    bk_progressive_frame_output output;
} bk_metal_frame_view;
int bk_metal_frame_view_submit(bk_metal_progressive *p,uintptr_t handle,const uint32_t *parameters,
    size_t words,uint32_t quant,uint32_t budget,uint32_t first,void **result,char *error,size_t capacity) {
    if (!result) { metal_error(error,capacity,@"missing Metal frame result"); return -1; }
    *result = NULL;
    bk_metal_frame_view *f=calloc(1,sizeof(*f));
    if(!f){metal_error(error,capacity,@"native Metal frame allocation failed");return -1;}
    int status=bk_metal_frame_submit_snapshot(p,handle,parameters,words,quant,budget,first,f->jobs,error,capacity);
    if(status){bk_metal_frame_view_free(p,f);return status;}
    f->tiles=((p->analyzer.width+63)/64)*((p->analyzer.height+63)/64);
    *result=f;return 0;
}
static int metal_frame_view_complete(void *frame,const bk_progressive_frame_output **output,char *error,size_t capacity,dispatch_time_t deadline) {
    bk_metal_frame_view *f=frame;
    if(f->output.ict==5){*output=&f->output;return 0;}
    for(int stage=0;stage<3;stage++) {
        bk_metal_job *job=f->jobs[stage];if(!job)continue;
        if(!f->waited[stage]) {
            if(dispatch_semaphore_wait(job->done,deadline))return 1;
            f->waited[stage]=1;
        }
        if(job->failed){snprintf(error,capacity,"%s",job->error);return -1;}
    }
    if(!f->jobs[0]){metal_error(error,capacity,@"missing native Metal frame plan");return -1;}
    f->output.comparison_total=f->jobs[0]->comparison[0];f->output.comparison_candidates=f->jobs[0]->comparison[1];f->output.comparison_actual=f->jobs[0]->comparison[2];
 f->output.tiles=f->tiles;f->output.plan=f->jobs[0]->plan.contents;f->output.gray_first=0;f->output.readback_bytes=0;
    for(int stage=0;stage<3;stage++) {
        bk_metal_job *job=f->jobs[stage];if(!job)continue;
        uint32_t *m=job->buffers[1].contents;
        if(!stage&&!m[2]&&m[1]!=1)for(uint32_t i=0;i<m[0];i++)f->output.gray_first+=(f->output.plan[f->tiles+3+m[8+i]]&BK_PROGRESSIVE_FIRST_GRAY)!=0;
        id<MTLBuffer> data=job->buffers[5].storageMode==MTLStorageModePrivate?job->output_readback:job->buffers[5];
        f->output.passes[stage]=(bk_progressive_frame_pass){m[0],job->bytes,m+8,(job->status_readback?:job->buffers[4]).contents,data.contents};
        if(!stage&&m[1]==4) {
            f->output.ict=5;
            if(bk_progressive_frame_ict8_view(&f->output,data.contents)){f->output.ict=0;metal_error(error,capacity,@"invalid ICT8 frame export");return -1;}
        }
        f->output.readback_bytes+=job->bytes;
    }
    *output=&f->output;return 0;
}
int bk_metal_frame_view_poll(void *frame,const bk_progressive_frame_output **output,char *error,size_t capacity) {
    return metal_frame_view_complete(frame,output,error,capacity,DISPATCH_TIME_NOW);
}
int bk_metal_frame_view_wait(void *frame,const bk_progressive_frame_output **output,char *error,size_t capacity) {
    return metal_frame_view_complete(frame,output,error,capacity,DISPATCH_TIME_FOREVER);
}
void bk_metal_frame_view_free(bk_metal_progressive *p,void *frame) {
    bk_metal_frame_view *f=frame;if(!f)return;
    if(f->output.ict==5)free(f->output.passes[0].packed);
    for(int stage=0;stage<3;stage++)if(f->jobs[stage]) {
        if(!f->waited[stage])dispatch_semaphore_wait(f->jobs[stage]->done,DISPATCH_TIME_FOREVER);
        bk_metal_job_recycle(p,f->jobs[stage]);
    }
    free(f);
}
