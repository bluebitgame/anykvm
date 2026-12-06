// A frame owns its command pool, descriptor sets, metadata and readback state.
// Coefficients/quality/images are shared only through the ordered device queue.
struct bk_vk_frame_job {
    struct bk_vk_frame_job *next;
    bk_vk view;
    VkFence fence;
    VkDescriptorPool pool;
    VkDescriptorSet sets[7];
    buffer plan,params,passes[3][4],snapshot,readback[3],matrix;
    progressive_sampled sampled;
    bk_vk_image *source_image,*previous_image;
    uint32_t tiles,phase,tile_mode,meta_words;
    bk_progressive_frame_output output;
};
static void vk_frame_destroy(bk_vk_progressive *p,bk_vk_frame_job *j) {
    if(!j)return;bk_vk *v=p->v;
    if(j->fence)v->DestroyFence(v->device,j->fence,NULL);
    if(j->view.commands)v->DestroyCommandPool(v->device,j->view.commands,NULL);
    if(j->pool)v->DestroyDescriptorPool(v->device,j->pool,NULL);
    bk_vk_image_free(j->source_image);bk_vk_image_free(j->previous_image);
    buffer_free(v,&j->matrix);progressive_sampled_free(v,&j->sampled);buffer_free(v,&j->plan);buffer_free(v,&j->params);buffer_free(v,&j->snapshot);
    for(int i=0;i<3;i++){for(int b=0;b<4;b++)buffer_free(v,&j->passes[i][b]);buffer_free(v,&j->readback[i]);}
    bk_progressive_frame_output_free(&j->output);free(j);
}
static void vk_frame_pool_free(bk_vk_progressive *p) {
 while(p->frame_spares){bk_vk_frame_job *j=p->frame_spares;p->frame_spares=j->next;vk_frame_destroy(p,j);}
}
void bk_vk_frame_free(bk_vk_progressive *p,bk_vk_frame_job *j) {
 if(!j)return;if(j->phase!=2){vk_frame_destroy(p,j);return;}
 bk_vk_image_free(j->source_image);bk_vk_image_free(j->previous_image);j->source_image=j->previous_image=NULL;
 bk_progressive_frame_output_free(&j->output);j->phase=0;
 j->next=p->frame_spares;p->frame_spares=j;
}
static void vk_frame_descriptors(bk_vk *v,VkDescriptorSet set,buffer **buffers) {
    VkDescriptorBufferInfo infos[6];VkWriteDescriptorSet writes[6];
    for(uint32_t i=0;i<6;i++) {
        infos[i]=(VkDescriptorBufferInfo){.buffer=buffers[i]->buffer,.range=buffers[i]->size};
        writes[i]=(VkWriteDescriptorSet){.sType=VK_STRUCTURE_TYPE_WRITE_DESCRIPTOR_SET,.dstSet=set,.dstBinding=i,
            .descriptorType=VK_DESCRIPTOR_TYPE_STORAGE_BUFFER,.descriptorCount=1,.pBufferInfo=&infos[i]};
    }
    v->UpdateDescriptorSets(v->device,6,writes,0,NULL);
}
static int vk_frame_enqueue(bk_vk_frame_job *j,char *error,size_t capacity) {
    bk_vk *v=&j->view;
    TRY(v->EndCommandBuffer(v->command));
    VkFenceCreateInfo fence={.sType=VK_STRUCTURE_TYPE_FENCE_CREATE_INFO};
    TRY(v->CreateFence(v->device,&fence,NULL,&j->fence));
    VkSubmitInfo submit={.sType=VK_STRUCTURE_TYPE_SUBMIT_INFO,.commandBufferCount=1,.pCommandBuffers=&v->command};
    TRY(vk_queue_submit(v,v->queue,1,&submit,j->fence));return 0;
failed:
    // Fatal submission errors must not release resources still referenced by
    // a driver which partially accepted the command buffer.
    vk_queue_wait(v,v->queue);return -1;
}
static void vk_frame_copy(bk_vk *v,buffer *to,VkDeviceSize offset,buffer *from,VkDeviceSize bytes) {
    VkBufferCopy copy={.dstOffset=offset,.size=bytes};v->CmdCopyBuffer(v->command,from->buffer,to->buffer,1,&copy);
}
// Both submission modes record exactly the same DWT/entropy/index/pack graph.
static void vk_dispatch_tiles(bk_vk_progressive *p,bk_vk *v,const uint32_t *m,buffer *arguments) {
    uint32_t n=m[0],q=m[4]==2?(m[3]==0x101?2:3):m[4]==1?1:0;VkPipeline *fixed=p->variants[q];int independent=m[4]==2?n>16:n>=128,compact=m[4]==2&&n>16;
    if(m[4]!=2) {
        uint32_t mode=m[6]?(m[1]&1?3:2):m[1];v->CmdBindPipeline(v->command,VK_PIPELINE_BIND_POINT_COMPUTE,p->native_float?fixed[mode?5:0]:(mode?p->transform_inputs[mode-1]:v->pipeline));
        if(arguments)v->CmdDispatchIndirect(v->command,arguments->buffer,bk_progressive_phase_dispatch_offset(m[5],m[4]==2?m[3]-0x100:0,0));
        else v->CmdDispatch(v->command,n,3,1);jpeg_compute_barrier(v);
    }
    if(compact){v->CmdBindPipeline(v->command,VK_PIPELINE_BIND_POINT_COMPUTE,(p->native_float?fixed[8]:p->optimizations[2]));v->CmdDispatch(v->command,n,3,1);jpeg_compute_barrier(v);}
    VkPipeline entropy=p->native_float?fixed[compact?(n<128?10:9):independent?(n<128?7:6):1]:compact?p->optimizations[n<128?4:3]:independent?p->optimizations[n<128?1:0]:p->entropy;
    v->CmdBindPipeline(v->command,VK_PIPELINE_BIND_POINT_COMPUTE,entropy);
    if(arguments)v->CmdDispatchIndirect(v->command,arguments->buffer,bk_progressive_phase_dispatch_offset(m[5],m[4]==2?m[3]-0x100:0,1));
    else v->CmdDispatch(v->command,independent&&n>=128?(n+63)/64:n,3,1);jpeg_compute_barrier(v);
    v->CmdBindPipeline(v->command,VK_PIPELINE_BIND_POINT_COMPUTE,(p->native_float?fixed[2]:p->index));v->CmdDispatch(v->command,1,1,1);jpeg_compute_barrier(v);
    v->CmdBindPipeline(v->command,VK_PIPELINE_BIND_POINT_COMPUTE,(p->native_float?fixed[3]:p->pack));
    if(arguments)v->CmdDispatchIndirect(v->command,arguments->buffer,bk_progressive_phase_dispatch_offset(m[5],m[4]==2?m[3]-0x100:0,2));
    else v->CmdDispatch(v->command,n*6<1024?n*6:1024,(n*6+1023)/1024,1);
}
uint32_t bk_vk_progressive_frame_capacity(bk_vk_progressive *p) {
 // FIRST needs bounded wire segments plus 128 nonzero-mask words per component.
 VkDeviceSize n=p->storage_limit/(p->entropy?3*(p->native_float?BK_PROGRESSIVE_FLOAT_SEGMENT_BYTES:32768)+3*128*4:16384);
 uint32_t limit=p->entropy?bk_progressive_cache_limit(p->native_float):16384;return n<limit?(uint32_t)n:limit;
}
int bk_vk_frame_submit(bk_vk_progressive *p,bk_vk_image *image,const uint32_t *parameters,size_t words,
    uint32_t quant,uint32_t budget,uint32_t first,bk_vk_frame_job **out,char *error,size_t capacity) {
    uint32_t mode=first>>16,nv12=mode&1,planar=(mode>>1)&1;first&=65535;
    if((nv12&&p&&p->entropy)||(mode>2&&mode!=4)||(mode==4&&p&&p->entropy)||(planar&&(nv12||!p||p->entropy||first!=100||budget)))return -1;
    if(!p||!out||!p->frame_pipelines[2]||quant<6||quant>15||budget>16384||(first!=50&&first!=100)||
       (image&&(!bk_progressive_surface_moves_validate(parameters,words)||image->context->device!=p->v->device||image->nv12!=(int)nv12||
        image->width!=parameters[0]||image->height!=parameters[1]||(!p->native_float&&parameters[3])))||(!image&&!p->analyzer.valid)) {
        snprintf(error,capacity,"invalid Vulkan frame submission");return -1;
    }
    int raw=p->entropy==VK_NULL_HANDLE;
    *out=NULL;bk_vk *v=p->v;
    if(first==100)budget=0;
    uint32_t pass_count=budget?3:1;
    uint32_t w=image?parameters[4]:p->analyzer.width,h=image?parameters[5]:p->analyzer.height,n=((w+63)/64)*((h+63)/64);
    if(n>bk_vk_progressive_frame_capacity(p)){snprintf(error,capacity,"Vulkan frame exceeds coefficient capacity");return -2;}
    bk_vk_frame_job *j=p->frame_spares;
    if(j&&(j->tiles!=n||j->tile_mode)){vk_frame_pool_free(p);j=NULL;}
    if(j)p->frame_spares=j->next;else {j=calloc(1,sizeof(*j));if(!j)return -1;j->view=*v;j->view.commands=VK_NULL_HANDLE;}
    j->next=NULL;j->tiles=n;
    if(j->fence){v->DestroyFence(v->device,j->fence,NULL);j->fence=VK_NULL_HANDLE;}
    uint32_t *values=NULL,meta[3][8]={0};size_t count=image?words:12;
    values=calloc(count+3,4);if(!values)goto failed;
    if(image){memcpy(values,parameters,words*4);values[2]=image->pitch;}else {values[4]=w;values[5]=h;}
    values[count]=budget;values[count+1]=first;values[count+2]=quant;
    int reset=0;
    int retained=raw&&!nv12&&!planar&&p->frame_pipelines[11]&&(image?bk_progressive_sample_direct(values):(p->analyzer.options&BK_FRAME_RETAINED)!=0);
    // Vulkan buffers cannot be destroyed while an earlier frame still uses
    // them. Only a materialized/retained transition needs this queue drain.
    if(image&&p->analyzer.width&&retained!=((p->analyzer.options&BK_FRAME_RETAINED)!=0))vk_queue_wait(v,v->queue);
    if(image&&bk_frame_surface_prepare(v,&p->analyzer,values,quant|(first<<8)|(nv12<<24),
        (retained?BK_FRAME_RETAINED:BK_FRAME_SEPARATE)|BK_FRAME_PROGRESSIVE|(p->native_float?BK_FRAME_FLOAT_PIXELS:0),0,&reset,error,capacity))goto failed;
    if(reset)values[10]=1;
    int direct=image&&p->native_float&&bk_progressive_sample_direct(values),sampled=image&&p->native_float&&!direct;
    if(image&&p->native_float){
      if(buffer_reserve(v,&j->matrix,32,1,VK_BUFFER_USAGE_UNIFORM_BUFFER_BIT,error,capacity))goto failed;
      bk_progressive_sample_matrix(j->matrix.mapped,values);if(flush_buffer(v,&j->matrix,error,capacity))goto failed;
      if(sampled&&progressive_sampled_new(v,&j->sampled,image->width,image->height,error,capacity))goto failed;
    }
    VkBufferUsageFlags storage=VK_BUFFER_USAGE_STORAGE_BUFFER_BIT,read=storage|VK_BUFFER_USAGE_TRANSFER_SRC_BIT;
    if((!raw&&buffer_reserve(v,&p->coefficients,(VkDeviceSize)bk_progressive_coefficient_bytes(n,p->native_float),0,storage,error,capacity)<0)||
       buffer_reserve(v,&j->plan,bk_progressive_frame_plan_words(n)*4,0,read|VK_BUFFER_USAGE_INDIRECT_BUFFER_BIT,error,capacity)<0||
       buffer_reserve(v,&j->params,(count+3)*4,1,storage,error,capacity)<0||
       buffer_reserve(v,&j->snapshot,bk_progressive_frame_snapshot_words(n)*4,1,VK_BUFFER_USAGE_TRANSFER_DST_BIT,error,capacity)<0)goto failed;
    memcpy(j->params.mapped,values,(count+3)*4);if(flush_buffer(v,&j->params,error,capacity)<0)goto failed;
    if(!j->pool) {
    VkCommandPoolCreateInfo cp={.sType=VK_STRUCTURE_TYPE_COMMAND_POOL_CREATE_INFO,.queueFamilyIndex=v->family};
    TRY(v->CreateCommandPool(v->device,&cp,NULL,&j->view.commands));
    VkCommandBufferAllocateInfo cb={.sType=VK_STRUCTURE_TYPE_COMMAND_BUFFER_ALLOCATE_INFO,.commandPool=j->view.commands,.level=VK_COMMAND_BUFFER_LEVEL_PRIMARY,.commandBufferCount=1};
    TRY(v->AllocateCommandBuffers(v->device,&cb,&j->view.command));
    VkDescriptorPoolSize sizes[]={{VK_DESCRIPTOR_TYPE_STORAGE_BUFFER,56},{VK_DESCRIPTOR_TYPE_SAMPLED_IMAGE,7},{VK_DESCRIPTOR_TYPE_SAMPLER,7},{VK_DESCRIPTOR_TYPE_UNIFORM_BUFFER,7}};
    VkDescriptorPoolCreateInfo pool={.sType=VK_STRUCTURE_TYPE_DESCRIPTOR_POOL_CREATE_INFO,.maxSets=7,.poolSizeCount=4,.pPoolSizes=sizes};
    TRY(v->CreateDescriptorPool(v->device,&pool,NULL,&j->pool));
    VkDescriptorSetLayout layouts[]={p->surface_descriptor_layout,p->surface_descriptor_layout,v->descriptor_layout,
        p->surface_descriptor_layout,v->descriptor_layout,p->surface_descriptor_layout,v->descriptor_layout};
    VkDescriptorSetAllocateInfo sets={.sType=VK_STRUCTURE_TYPE_DESCRIPTOR_SET_ALLOCATE_INFO,.descriptorPool=j->pool,.descriptorSetCount=7,.pSetLayouts=layouts};
    TRY(v->AllocateDescriptorSets(v->device,&sets,j->sets));
    }
    p->analyzer.inplace=image&&!retained&&!reset&&bk_progressive_surface_inplace(values);
    buffer *source=image?&image->output:retained?&p->baseline_image->output:&p->analyzer.previous;
    buffer *history=retained?(reset||!p->baseline_image?source:&p->baseline_image->output):&p->analyzer.previous;
    if(retained) {
        j->source_image=image?image:p->baseline_image;bk_vk_image_retain(j->source_image);
        j->previous_image=reset||!p->baseline_image?j->source_image:p->baseline_image;bk_vk_image_retain(j->previous_image);
    }
    buffer *surface[]={source,&j->params,retained?source:p->analyzer.inplace?&p->analyzer.previous:&p->analyzer.current,history,&j->plan,&p->analyzer.quality};
    vk_frame_descriptors(v,j->sets[0],surface);


    if(image&&p->native_float){
      VkDescriptorBufferInfo matrix={.buffer=j->matrix.buffer,.range=32};
      VkDescriptorImageInfo texture={.imageView=j->sampled.view,.imageLayout=VK_IMAGE_LAYOUT_SHADER_READ_ONLY_OPTIMAL},sampler={.sampler=bk_progressive_sample_black(values)?p->zero_sampler:p->mirror_sampler};
      VkWriteDescriptorSet writes[]={{.sType=VK_STRUCTURE_TYPE_WRITE_DESCRIPTOR_SET,.dstSet=j->sets[0],.dstBinding=10,.descriptorCount=1,.descriptorType=VK_DESCRIPTOR_TYPE_UNIFORM_BUFFER,.pBufferInfo=&matrix},
       {.sType=VK_STRUCTURE_TYPE_WRITE_DESCRIPTOR_SET,.dstSet=j->sets[0],.dstBinding=8,.descriptorCount=1,.descriptorType=VK_DESCRIPTOR_TYPE_SAMPLED_IMAGE,.pImageInfo=&texture},
       {.sType=VK_STRUCTURE_TYPE_WRITE_DESCRIPTOR_SET,.dstSet=j->sets[0],.dstBinding=9,.descriptorCount=1,.descriptorType=VK_DESCRIPTOR_TYPE_SAMPLER,.pImageInfo=&sampler}};
      v->UpdateDescriptorSets(v->device,sampled?3:1,writes,0,NULL);
    }
    for(uint32_t i=0;i<pass_count;i++) {
        uint32_t limit=i?(n<budget?n:budget):n,mwords=8+limit<16?16:8+limit;
        uint32_t *m=calloc(mwords,4);if(!m)goto failed;
        m[0]=limit;m[1]=mode;m[2]=raw?0:quant;m[3]=i?0x100+i:first==100?0:0x100;m[4]=i?2:first==100?0:1;m[5]=n;
        if(!i){m[6]=w*4;m[7]=h;}memcpy(meta[i],m,32);
        int bad=buffer_reserve(v,&j->passes[i][0],mwords*4,1,read,error,capacity)<0||
            buffer_reserve(v,&j->passes[i][1],(p->native_float?bk_progressive_float_work_bytes(m):bk_progressive_work_bytes(m)),0,storage,error,capacity)<0||
            buffer_reserve(v,&j->passes[i][2],bk_progressive_info_bytes(m),0,read|VK_BUFFER_USAGE_TRANSFER_DST_BIT,error,capacity)<0||
            buffer_reserve(v,&j->passes[i][3],(p->native_float?bk_progressive_float_scratch_bytes(m):bk_progressive_scratch_bytes(m)),0,read|VK_BUFFER_USAGE_TRANSFER_DST_BIT,error,capacity)<0;
        if(!bad){memcpy(j->passes[i][0].mapped,m,mwords*4);bad=flush_buffer(v,&j->passes[i][0],error,capacity)<0;}free(m);if(bad)goto failed;
        buffer *select[]={source,&j->params,&j->passes[i][0],history,&j->plan,&p->analyzer.quality};
        vk_frame_descriptors(v,j->sets[1+i*2],select);
        buffer *codec[]={image&&!p->analyzer.inplace?&p->analyzer.current:&p->analyzer.previous,&j->passes[i][0],&p->coefficients,&j->passes[i][1],&j->passes[i][2],&j->passes[i][3]};
        if(raw) {
            buffer *exported[]={source,&j->params,&j->passes[i][0],retained?source:image&&!p->analyzer.inplace?&p->analyzer.current:&p->analyzer.previous,&j->passes[i][3],&j->passes[i][2]};
            vk_frame_descriptors(v,j->sets[2+i*2],exported);
        } else {vk_frame_descriptors(v,j->sets[2+i*2],codec);
          }

    }
    VkDescriptorBufferInfo selected[2];VkWriteDescriptorSet selections[2];
    for(uint32_t i=0;i<2;i++) {
        buffer *b=&j->passes[pass_count>1?i+1:0][0];selected[i]=(VkDescriptorBufferInfo){.buffer=b->buffer,.range=b->size};
        selections[i]=(VkWriteDescriptorSet){.sType=VK_STRUCTURE_TYPE_WRITE_DESCRIPTOR_SET,.dstSet=j->sets[1],.dstBinding=6+i,.descriptorType=VK_DESCRIPTOR_TYPE_STORAGE_BUFFER,.descriptorCount=1,.pBufferInfo=&selected[i]};
    }
    v->UpdateDescriptorSets(v->device,2,selections,0,NULL);
    bk_vk *cmd=&j->view;if(begin(cmd,error,capacity)<0)goto failed;
    VkMemoryBarrier ready={.sType=VK_STRUCTURE_TYPE_MEMORY_BARRIER,
        .srcAccessMask=VK_ACCESS_HOST_WRITE_BIT|VK_ACCESS_SHADER_WRITE_BIT|VK_ACCESS_TRANSFER_READ_BIT,
        .dstAccessMask=VK_ACCESS_SHADER_READ_BIT|VK_ACCESS_SHADER_WRITE_BIT|VK_ACCESS_TRANSFER_READ_BIT|VK_ACCESS_TRANSFER_WRITE_BIT};
    v->CmdPipelineBarrier(cmd->command,VK_PIPELINE_STAGE_HOST_BIT|VK_PIPELINE_STAGE_COMPUTE_SHADER_BIT|VK_PIPELINE_STAGE_TRANSFER_BIT,
        VK_PIPELINE_STAGE_COMPUTE_SHADER_BIT|VK_PIPELINE_STAGE_TRANSFER_BIT,0,1,&ready,0,NULL,0,NULL);
    if(sampled)progressive_sampled_copy(cmd,&j->sampled,image);
    if(reset||values[10]){v->CmdFillBuffer(cmd->command,p->analyzer.quality.buffer,0,(n+1)*4,0);
        VkMemoryBarrier clear={.sType=VK_STRUCTURE_TYPE_MEMORY_BARRIER,.srcAccessMask=VK_ACCESS_TRANSFER_WRITE_BIT,.dstAccessMask=VK_ACCESS_SHADER_READ_BIT|VK_ACCESS_SHADER_WRITE_BIT};
        v->CmdPipelineBarrier(cmd->command,VK_PIPELINE_STAGE_TRANSFER_BIT,VK_PIPELINE_STAGE_COMPUTE_SHADER_BIT,0,1,&clear,0,NULL,0,NULL);}
    if(image&&!retained&&!reset&&(values[11]&(2|32))&&!values[10]&&!p->analyzer.inplace) {
        VkBufferCopy history={.size=(VkDeviceSize)w*h*((p->analyzer.options&BK_FRAME_FLOAT_PIXELS)?12:4)};
        v->CmdCopyBuffer(cmd->command,p->analyzer.previous.buffer,p->analyzer.current.buffer,1,&history);
        VkMemoryBarrier copied={.sType=VK_STRUCTURE_TYPE_MEMORY_BARRIER,.srcAccessMask=VK_ACCESS_TRANSFER_WRITE_BIT,.dstAccessMask=VK_ACCESS_SHADER_READ_BIT|VK_ACCESS_SHADER_WRITE_BIT};
        v->CmdPipelineBarrier(cmd->command,VK_PIPELINE_STAGE_TRANSFER_BIT,VK_PIPELINE_STAGE_COMPUTE_SHADER_BIT,0,1,&copied,0,NULL,0,NULL);
    }
    v->CmdBindDescriptorSets(cmd->command,VK_PIPELINE_BIND_POINT_COMPUTE,p->surface_layout,0,1,&j->sets[0],0,NULL);
    VkPipeline comparison=p->frame_pipelines[retained?11:direct?9:nv12?4:0];
    v->CmdBindPipeline(cmd->command,VK_PIPELINE_BIND_POINT_COMPUTE,image?comparison:p->frame_pipelines[1]);
    int sparse=image&&(values[11]&2)&&!values[10];
    if(sparse || (image && (values[11]&32) && !values[10])){v->CmdBindPipeline(cmd->command,VK_PIPELINE_BIND_POINT_COMPUTE,p->frame_pipelines[1]);v->CmdDispatch(cmd->command,(n+63)/64,1,1);jpeg_compute_barrier(cmd);v->CmdBindPipeline(cmd->command,VK_PIPELINE_BIND_POINT_COMPUTE,comparison);}
    uint32_t comparisons=image?bk_progressive_surface_comparisons(values):n;
    j->output.comparison_total=image?n:0;
    j->output.comparison_candidates=j->output.comparison_actual=image?comparisons:0;
    if(comparisons)v->CmdDispatch(cmd->command,image?(sparse?comparisons:(w+63)/64):(n+63)/64,image&&!sparse?(h+63)/64:1,1);jpeg_compute_barrier(cmd);
    v->CmdBindDescriptorSets(cmd->command,VK_PIPELINE_BIND_POINT_COMPUTE,p->surface_layout,0,1,&j->sets[1],0,NULL);
    v->CmdBindPipeline(cmd->command,VK_PIPELINE_BIND_POINT_COMPUTE,p->frame_pipelines[2]);v->CmdDispatch(cmd->command,1,1,1);jpeg_compute_barrier(cmd);
    for(uint32_t i=0;i<pass_count;i++) {
        VkMemoryBarrier dispatch_ready={.sType=VK_STRUCTURE_TYPE_MEMORY_BARRIER,
            .srcAccessMask=VK_ACCESS_SHADER_WRITE_BIT,.dstAccessMask=VK_ACCESS_INDIRECT_COMMAND_READ_BIT};
        v->CmdPipelineBarrier(cmd->command,VK_PIPELINE_STAGE_COMPUTE_SHADER_BIT,VK_PIPELINE_STAGE_DRAW_INDIRECT_BIT,0,1,&dispatch_ready,0,NULL,0,NULL);
        if(raw) {
            v->CmdFillBuffer(cmd->command,j->passes[i][2].buffer,0,j->passes[i][2].size,0);
            VkMemoryBarrier clear={.sType=VK_STRUCTURE_TYPE_MEMORY_BARRIER,.srcAccessMask=VK_ACCESS_TRANSFER_WRITE_BIT,.dstAccessMask=VK_ACCESS_SHADER_READ_BIT|VK_ACCESS_SHADER_WRITE_BIT};
            v->CmdPipelineBarrier(cmd->command,VK_PIPELINE_STAGE_TRANSFER_BIT,VK_PIPELINE_STAGE_COMPUTE_SHADER_BIT,0,1,&clear,0,NULL,0,NULL);
            v->CmdBindDescriptorSets(cmd->command,VK_PIPELINE_BIND_POINT_COMPUTE,p->surface_layout,0,1,&j->sets[2+i*2],0,NULL);
            v->CmdBindPipeline(cmd->command,VK_PIPELINE_BIND_POINT_COMPUTE,p->frame_pipelines[retained?(mode==4?13:12):mode==4?10:planar?8:nv12?7:3]);
            v->CmdDispatchIndirect(cmd->command,j->plan.buffer,bk_progressive_phase_dispatch_offset(n,i,2));jpeg_compute_barrier(cmd);continue;
        }
        v->CmdBindDescriptorSets(cmd->command,VK_PIPELINE_BIND_POINT_COMPUTE,v->layout,0,1,&j->sets[2+i*2],0,NULL);
        vk_dispatch_tiles(p,cmd,meta[i],&j->plan);jpeg_compute_barrier(cmd);
    }
    progressive_transfer_barrier(cmd);VkDeviceSize offset=(n*2+3)*4;vk_frame_copy(cmd,&j->snapshot,0,&j->plan,offset);
    for(uint32_t i=0;i<pass_count;i++)for(int b=0;b<2;b++) {buffer *src=&j->passes[i][b?2:0];vk_frame_copy(cmd,&j->snapshot,offset,src,src->size);offset+=src->size;}
    progressive_host_barrier(cmd);if(vk_frame_enqueue(j,error,capacity)<0)goto failed;
    if(image){
        bk_frame_analyzer_ready(&p->analyzer);bk_frame_analyzer_commit(&p->analyzer);
        bk_vk_image_free(p->baseline_image);p->baseline_image=retained?image:NULL;bk_vk_image_retain(p->baseline_image);
    }
    free(values);*out=j;return 0;
failed:free(values);bk_vk_frame_free(p,j);return -1;
}
int bk_vk_frame_poll(bk_vk_progressive *p,bk_vk_frame_job *j,bk_progressive_frame_output **out,char *error,size_t capacity) {
    if(j->phase==2){*out=&j->output;return 0;}
    bk_vk *v=&j->view;VkResult status=v->GetFenceStatus(v->device,j->fence);
    if(status==VK_NOT_READY)return 1;
    if(status!=VK_SUCCESS){vk_queue_wait(v,v->queue);snprintf(error,capacity,"Vulkan frame fence: %d",status);return -1;}
    if(!j->phase) {
        if(invalidate_buffer(v,&j->snapshot,error,capacity)<0||(j->tile_mode?bk_progressive_tiles_decode(&j->output,j->snapshot.mapped,j->meta_words,j->tiles):bk_progressive_frame_decode_mode(&j->output,j->snapshot.mapped,j->tiles,p->entropy==VK_NULL_HANDLE))<0){snprintf(error,capacity,"invalid Vulkan frame result");return -1;}
        if(!j->output.passes[0].bytes&&!j->output.passes[1].bytes&&!j->output.passes[2].bytes) {
            j->phase=2;*out=&j->output;return 0;
        }
        for(int i=0;i<3;i++)if(j->output.passes[i].bytes && buffer_reserve(v,&j->readback[i],j->output.passes[i].bytes,1,VK_BUFFER_USAGE_TRANSFER_DST_BIT,error,capacity)<0)return -1;
        v->DestroyFence(v->device,j->fence,NULL);j->fence=VK_NULL_HANDLE;
        if(begin(v,error,capacity)<0)return -1;
        progressive_transfer_barrier(v);
        for(int i=0;i<3;i++)if(j->output.passes[i].bytes)vk_frame_copy(v,&j->readback[i],0,&j->passes[i][3],j->output.passes[i].bytes);
        progressive_host_barrier(v);
        if(vk_frame_enqueue(j,error,capacity)<0)return -1;j->phase=1;return 1;
    }
    for(int i=0;i<3;i++)if(j->output.passes[i].bytes) {
        bk_progressive_frame_pass *r=&j->output.passes[i];
        if(invalidate_buffer(v,&j->readback[i],error,capacity)<0)return -1;
        r->packed=j->readback[i].mapped;r->borrowed=1;
    }
    if(bk_progressive_frame_ict8_view(&j->output,j->output.passes[0].packed)){snprintf(error,capacity,"invalid Vulkan ICT8 export");return -1;}
    j->phase=2;*out=&j->output;return 0;
}

// Cheap host-side capacity admission must precede any coefficient-cache drain.
// Otherwise an oversized grid could wait for prior work on every split retry.
int bk_vk_tiles_check(bk_vk_progressive *p,const uint32_t *m,size_t words,size_t input_bytes,char *error,size_t capacity) {
    if(!p||!bk_progressive_validate_tiles(m,words,input_bytes)){snprintf(error,capacity,"invalid Vulkan tile metadata");return -1;}
    VkDeviceSize sizes[]={input_bytes,words*4,(VkDeviceSize)bk_progressive_coefficient_bytes(m[5],p->native_float),bk_progressive_work_bytes(m),bk_progressive_info_bytes(m),bk_progressive_scratch_bytes(m)};
    for(int i=0;i<6;i++)if(sizes[i]>p->storage_limit){snprintf(error,capacity,"Vulkan tile job exceeds storage capacity");return -2;}
    return 0;
}
int bk_vk_tiles_submit(bk_vk_progressive *p,const uint8_t *input,size_t input_bytes,const uint32_t *m,size_t words,
    bk_vk_frame_job **out,char *error,size_t capacity) {
    if(!p||!out||!input||!bk_progressive_validate_tiles(m,words,input_bytes)||
       (m[6]&&(!p->analyzer.prepared||m[6]!=p->analyzer.width*4||m[7]!=p->analyzer.height))) {
        snprintf(error,capacity,"invalid Vulkan tile submission");return -1;
    }
    int raw=p->entropy==VK_NULL_HANDLE;
    *out=NULL;bk_vk *v=p->v;uint32_t n=m[0];
    VkDeviceSize sizes[]={input_bytes,words*4,(VkDeviceSize)bk_progressive_coefficient_bytes(m[5],p->native_float),bk_progressive_work_bytes(m),bk_progressive_info_bytes(m),bk_progressive_scratch_bytes(m)};
    int admitted=bk_vk_tiles_check(p,m,words,input_bytes,error,capacity);if(admitted)return admitted;
    bk_vk_frame_job *j=p->frame_spares;
    if(j&&!j->tile_mode){vk_frame_pool_free(p);j=NULL;}
    if(j)p->frame_spares=j->next;else {j=calloc(1,sizeof(*j));if(!j)return -1;j->view=*v;j->view.commands=VK_NULL_HANDLE;}
    j->next=NULL;j->tiles=n;j->tile_mode=1;j->meta_words=(uint32_t)words;
    if(j->fence){v->DestroyFence(v->device,j->fence,NULL);j->fence=VK_NULL_HANDLE;}
    VkBufferUsageFlags storage=VK_BUFFER_USAGE_STORAGE_BUFFER_BIT,read=storage|VK_BUFFER_USAGE_TRANSFER_SRC_BIT;
    if(buffer_reserve(v,&j->params,sizes[0],1,storage,error,capacity)<0||
       buffer_reserve(v,&p->coefficients,sizes[2],0,storage,error,capacity)<0||
       buffer_reserve(v,&j->passes[0][0],sizes[1],1,read,error,capacity)<0||
       buffer_reserve(v,&j->passes[0][1],sizes[3],0,storage,error,capacity)<0||
       buffer_reserve(v,&j->passes[0][2],sizes[4],0,read,error,capacity)<0||
       buffer_reserve(v,&j->passes[0][3],sizes[5],0,read,error,capacity)<0||
       buffer_reserve(v,&j->snapshot,sizes[1]+sizes[4],1,VK_BUFFER_USAGE_TRANSFER_DST_BIT,error,capacity)<0)goto failed;
    memcpy(j->params.mapped,input,input_bytes);memcpy(j->passes[0][0].mapped,m,words*4);
    if(flush_buffer(v,&j->params,error,capacity)<0||flush_buffer(v,&j->passes[0][0],error,capacity)<0)goto failed;
    if(!j->pool) {
        VkCommandPoolCreateInfo cp={.sType=VK_STRUCTURE_TYPE_COMMAND_POOL_CREATE_INFO,.queueFamilyIndex=v->family};
        TRY(v->CreateCommandPool(v->device,&cp,NULL,&j->view.commands));
        VkCommandBufferAllocateInfo cb={.sType=VK_STRUCTURE_TYPE_COMMAND_BUFFER_ALLOCATE_INFO,.commandPool=j->view.commands,.level=VK_COMMAND_BUFFER_LEVEL_PRIMARY,.commandBufferCount=1};
        TRY(v->AllocateCommandBuffers(v->device,&cb,&j->view.command));
        VkDescriptorPoolSize size={VK_DESCRIPTOR_TYPE_STORAGE_BUFFER,8};
        VkDescriptorPoolCreateInfo pool={.sType=VK_STRUCTURE_TYPE_DESCRIPTOR_POOL_CREATE_INFO,.maxSets=1,.poolSizeCount=1,.pPoolSizes=&size};
        TRY(v->CreateDescriptorPool(v->device,&pool,NULL,&j->pool));
        VkDescriptorSetAllocateInfo set={.sType=VK_STRUCTURE_TYPE_DESCRIPTOR_SET_ALLOCATE_INFO,.descriptorPool=j->pool,.descriptorSetCount=1,.pSetLayouts=&v->descriptor_layout};
        TRY(v->AllocateDescriptorSets(v->device,&set,&j->sets[0]));
    }
    buffer *picture=m[6]?(p->analyzer.committed?&p->analyzer.previous:&p->analyzer.current):&j->params;
    buffer *buffers[]={picture,&j->passes[0][0],&p->coefficients,&j->passes[0][1],&j->passes[0][2],&j->passes[0][3]};
    vk_frame_descriptors(v,j->sets[0],buffers);
    bk_vk *cmd=&j->view;if(begin(cmd,error,capacity)<0)goto failed;
    VkMemoryBarrier ready={.sType=VK_STRUCTURE_TYPE_MEMORY_BARRIER,.srcAccessMask=VK_ACCESS_HOST_WRITE_BIT|VK_ACCESS_SHADER_WRITE_BIT,
        .dstAccessMask=VK_ACCESS_SHADER_READ_BIT|VK_ACCESS_SHADER_WRITE_BIT};
    v->CmdPipelineBarrier(cmd->command,VK_PIPELINE_STAGE_HOST_BIT|VK_PIPELINE_STAGE_COMPUTE_SHADER_BIT,VK_PIPELINE_STAGE_COMPUTE_SHADER_BIT,0,1,&ready,0,NULL,0,NULL);
    v->CmdBindDescriptorSets(cmd->command,VK_PIPELINE_BIND_POINT_COMPUTE,v->layout,0,1,&j->sets[0],0,NULL);
    vk_dispatch_tiles(p,cmd,m,NULL);
    progressive_transfer_barrier(cmd);
    vk_frame_copy(cmd,&j->snapshot,0,&j->passes[0][0],words*4);vk_frame_copy(cmd,&j->snapshot,words*4,&j->passes[0][2],sizes[4]);
    progressive_host_barrier(cmd);if(vk_frame_enqueue(j,error,capacity)<0)goto failed;
    *out=j;return 0;
failed:bk_vk_frame_free(p,j);return -1;
}
