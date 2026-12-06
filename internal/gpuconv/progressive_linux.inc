#include "progressive_layout.h"
#include "progressive_sampling.h"
#include "progressive_sampled_linux.inc"
struct bk_vk_progressive {
    bk_vk *v;
    VkPipeline entropy, index, pack, transform_inputs[3], optimizations[5];
    VkDeviceSize storage_limit;
    VkPipeline variants[4][11];
    int native_float;
    buffer coefficients;
    VkDescriptorSetLayout surface_descriptor_layout;
    VkPipelineLayout surface_layout;
    VkPipeline surface_pipeline,frame_pipelines[14];
    bk_vk_image *baseline_image;
    VkSampler mirror_sampler,zero_sampler;
    bk_frame_analyzer analyzer;
    bk_vk_frame_job *frame_spares;
    VkDescriptorPool surface_pool;
    VkDescriptorSet surface_descriptor;
    buffer dirty_readback,surface_parameters;
};
static void vk_frame_pool_free(bk_vk_progressive *p);
void bk_vk_progressive_free(bk_vk_progressive *p) {
    if (!p) return;
    bk_vk *v=p->v;
    vk_device_wait(v);
    vk_frame_pool_free(p);
    bk_vk_image_free(p->baseline_image);
    buffer_free(v,&p->coefficients);
    bk_frame_analyzer_free(v,&p->analyzer);
    buffer_free(v,&p->dirty_readback);buffer_free(v,&p->surface_parameters);
    if(p->mirror_sampler)v->DestroySampler(v->device,p->mirror_sampler,NULL);if(p->zero_sampler)v->DestroySampler(v->device,p->zero_sampler,NULL);
    for(int i=0;i<14;i++)if(p->frame_pipelines[i])v->DestroyPipeline(v->device,p->frame_pipelines[i],NULL);
    if(p->surface_pool)v->DestroyDescriptorPool(v->device,p->surface_pool,NULL);
    if(p->surface_pipeline)v->DestroyPipeline(v->device,p->surface_pipeline,NULL);
    if(p->surface_layout)v->DestroyPipelineLayout(v->device,p->surface_layout,NULL);
    if(p->surface_descriptor_layout)v->DestroyDescriptorSetLayout(v->device,p->surface_descriptor_layout,NULL);
    for(int q=0;q<4;q++)for(int i=0;i<11;i++)if(p->variants[q][i])v->DestroyPipeline(v->device,p->variants[q][i],NULL);
    for(int i=0;i<5;i++)if(p->optimizations[i])v->DestroyPipeline(v->device,p->optimizations[i],NULL);
    if (p->entropy) v->DestroyPipeline(v->device,p->entropy,NULL);
    if (p->index) v->DestroyPipeline(v->device,p->index,NULL);
    if (p->pack) v->DestroyPipeline(v->device,p->pack,NULL);
    for(int i=0;i<3;i++) if(p->transform_inputs[i])v->DestroyPipeline(v->device,p->transform_inputs[i],NULL);
    free(p);
}
bk_vk_progressive *bk_vk_progressive_new(bk_vk *v,const void *transform,size_t transform_bytes,const void *entropy,size_t entropy_bytes,
    const void *index,size_t index_bytes,const void *pack,size_t pack_bytes,char *error,size_t capacity) {
    bk_vk_progressive *p=calloc(1,sizeof(*p));
    if (!p) { snprintf(error,capacity,"Progressive allocation failed"); return NULL; }
    p->v=v;
    VkPhysicalDeviceProperties2 properties={.sType=VK_STRUCTURE_TYPE_PHYSICAL_DEVICE_PROPERTIES_2};
    v->GetPhysicalDeviceProperties2(v->physical,&properties);
    p->storage_limit=properties.properties.limits.maxStorageBufferRange;
    if(!transform)return p;
    for(uint32_t input=2;input<=2;input++) {
        VkSpecializationMapEntry map={.constantID=0,.offset=0,.size=sizeof(input)};
        VkSpecializationInfo specialization={.mapEntryCount=1,.pMapEntries=&map,.dataSize=sizeof(input),.pData=&input};
        if(compute_create_pipeline(v,transform,transform_bytes,"main",&specialization,&p->transform_inputs[input-1],error,capacity)<0) {
            bk_vk_progressive_free(p);return NULL;
        }
    }
    if (jpeg_create_pipeline(v,entropy,entropy_bytes,"encodeTiles",&p->entropy,error,capacity)<0 ||
        jpeg_create_pipeline(v,index,index_bytes,"indexSegments",&p->index,error,capacity)<0 ||
        jpeg_create_pipeline(v,pack,pack_bytes,"packSegments",&p->pack,error,capacity)<0) {
        bk_vk_progressive_free(p); return NULL;
    }
    return p;
}

int bk_vk_progressive_variant_init(bk_vk_progressive *p,uint32_t quality,uint32_t stage,const void *spirv,size_t bytes,char *error,size_t capacity) {
 static const char *entries[]={"main","encodeTiles","indexSegments","packSegments",NULL,"mainResident","encodeIndependent","encodeIndependentSparse","prepareUpgrade","encodeUpgrade","encodeUpgradeSparse"};
 if(!p||quality>=4||stage>=11||!entries[stage]||p->variants[quality][stage])return -1;
 if(jpeg_create_pipeline(p->v,spirv,bytes,entries[stage],&p->variants[quality][stage],error,capacity))return -1;
 p->native_float=1;return 0;
}
int bk_vk_progressive_optimization_init(bk_vk_progressive *p,uint32_t stage,const void *spirv,size_t bytes,char *error,size_t capacity) {
    static const char *entries[]={"encodeIndependent","encodeIndependentSparse","prepareUpgrade","encodeUpgrade","encodeUpgradeSparse"};
    if(!p || stage>=5 || p->optimizations[stage]) {snprintf(error,capacity,"invalid Progressive optimization stage");return -1;}
    return jpeg_create_pipeline(p->v,spirv,bytes,entries[stage],&p->optimizations[stage],error,capacity);
}
static void progressive_transfer_barrier(bk_vk *v) {
    VkMemoryBarrier barrier={.sType=VK_STRUCTURE_TYPE_MEMORY_BARRIER,.srcAccessMask=VK_ACCESS_SHADER_WRITE_BIT,
        .dstAccessMask=VK_ACCESS_TRANSFER_READ_BIT};
    v->CmdPipelineBarrier(v->command,VK_PIPELINE_STAGE_COMPUTE_SHADER_BIT,VK_PIPELINE_STAGE_TRANSFER_BIT,0,1,&barrier,0,NULL,0,NULL);
}
static void progressive_host_barrier(bk_vk *v) {
    VkMemoryBarrier barrier={.sType=VK_STRUCTURE_TYPE_MEMORY_BARRIER,.srcAccessMask=VK_ACCESS_TRANSFER_WRITE_BIT,
        .dstAccessMask=VK_ACCESS_HOST_READ_BIT};
    v->CmdPipelineBarrier(v->command,VK_PIPELINE_STAGE_TRANSFER_BIT,VK_PIPELINE_STAGE_HOST_BIT,0,1,&barrier,0,NULL,0,NULL);
}
// A child has its own pipelines/descriptors/command pool, while its immutable
// input Image and Go Converter lease retain the original GPU device/loader.
// All parent/child queue access is serialized by Converter.mu in Go.
bk_vk *bk_vk_progressive_context(bk_vk_image *image,const void *spirv,size_t bytes,char *error,size_t capacity) {
    if(!image){snprintf(error,capacity,"Progressive requires a BGRA GPU snapshot");return NULL;}
    bk_vk *parent=image->context,*v=calloc(1,sizeof(*v));if(!v)return NULL;
    if(vk_lifetime_init(v,parent)){free(v);return NULL;}
    v->device=parent->device;v->physical=parent->physical;v->queue=parent->queue;v->family=parent->family;v->memory=parent->memory;v->major=parent->major;v->minor=parent->minor;v->borrowed_device=1;
#define COPY_NATIVE_FUNCTION(name) v->name=parent->name;
    FUNCTIONS(COPY_NATIVE_FUNCTION)
#undef COPY_NATIVE_FUNCTION
    v->descriptor_layout=VK_NULL_HANDLE;v->layout=VK_NULL_HANDLE;v->pipeline=VK_NULL_HANDLE;
    v->jpeg_entropy=v->jpeg_index=v->jpeg_pack=VK_NULL_HANDLE;
    v->jpeg_select_entropy=v->jpeg_prepare_entropy=VK_NULL_HANDLE;
    v->descriptor_pool=VK_NULL_HANDLE;v->descriptor=VK_NULL_HANDLE;
    v->commands=VK_NULL_HANDLE;v->command=VK_NULL_HANDLE;v->sampler=VK_NULL_HANDLE;
    VkPhysicalDeviceProperties2 properties={.sType=VK_STRUCTURE_TYPE_PHYSICAL_DEVICE_PROPERTIES_2};
    v->GetPhysicalDeviceProperties2(v->physical,&properties);
    if(properties.properties.limits.maxPerStageDescriptorStorageBuffers<8||properties.properties.limits.maxDescriptorSetStorageBuffers<8){
        snprintf(error,capacity,"capture GPU lacks eight compute storage bindings");goto failed;
    }
    VkDescriptorSetLayoutBinding bindings[11]={0};
    for(uint32_t i=0;i<11;i++)bindings[i]=(VkDescriptorSetLayoutBinding){.binding=i,.descriptorType=i==8?VK_DESCRIPTOR_TYPE_SAMPLED_IMAGE:i==9?VK_DESCRIPTOR_TYPE_SAMPLER:i==10?VK_DESCRIPTOR_TYPE_UNIFORM_BUFFER:VK_DESCRIPTOR_TYPE_STORAGE_BUFFER,.descriptorCount=1,.stageFlags=VK_SHADER_STAGE_COMPUTE_BIT};
    VkDescriptorSetLayoutCreateInfo dl={.sType=VK_STRUCTURE_TYPE_DESCRIPTOR_SET_LAYOUT_CREATE_INFO,.bindingCount=11,.pBindings=bindings};
    TRY(v->CreateDescriptorSetLayout(v->device,&dl,NULL,&v->descriptor_layout));
    VkPipelineLayoutCreateInfo pl={.sType=VK_STRUCTURE_TYPE_PIPELINE_LAYOUT_CREATE_INFO,.setLayoutCount=1,.pSetLayouts=&v->descriptor_layout};
    TRY(v->CreatePipelineLayout(v->device,&pl,NULL,&v->layout));
    if(jpeg_create_pipeline(v,spirv,bytes,"main",&v->pipeline,error,capacity)<0)goto failed;
    VkDescriptorPoolSize sizes[]={{VK_DESCRIPTOR_TYPE_STORAGE_BUFFER,8},{VK_DESCRIPTOR_TYPE_SAMPLED_IMAGE,1},{VK_DESCRIPTOR_TYPE_SAMPLER,1},{VK_DESCRIPTOR_TYPE_UNIFORM_BUFFER,1}};
    VkDescriptorPoolCreateInfo pool={.sType=VK_STRUCTURE_TYPE_DESCRIPTOR_POOL_CREATE_INFO,.maxSets=1,.poolSizeCount=4,.pPoolSizes=sizes};
    TRY(v->CreateDescriptorPool(v->device,&pool,NULL,&v->descriptor_pool));
    VkDescriptorSetAllocateInfo set={.sType=VK_STRUCTURE_TYPE_DESCRIPTOR_SET_ALLOCATE_INFO,.descriptorPool=v->descriptor_pool,.descriptorSetCount=1,.pSetLayouts=&v->descriptor_layout};
    TRY(v->AllocateDescriptorSets(v->device,&set,&v->descriptor));
    VkCommandPoolCreateInfo cp={.sType=VK_STRUCTURE_TYPE_COMMAND_POOL_CREATE_INFO,.queueFamilyIndex=v->family};
    TRY(v->CreateCommandPool(v->device,&cp,NULL,&v->commands));
    VkCommandBufferAllocateInfo cb={.sType=VK_STRUCTURE_TYPE_COMMAND_BUFFER_ALLOCATE_INFO,.commandPool=v->commands,.level=VK_COMMAND_BUFFER_LEVEL_PRIMARY,.commandBufferCount=1};
    TRY(v->AllocateCommandBuffers(v->device,&cb,&v->command));
    return v;
failed:bk_vk_close(v);return NULL;
}

int bk_vk_progressive_surface_init(bk_vk_progressive *p,const void *spirv,size_t bytes,char *error,size_t capacity) {
    bk_vk *v=p->v;
    if(p->native_float){VkSamplerCreateInfo sampler={.sType=VK_STRUCTURE_TYPE_SAMPLER_CREATE_INFO,.magFilter=VK_FILTER_LINEAR,.minFilter=VK_FILTER_LINEAR,.mipmapMode=VK_SAMPLER_MIPMAP_MODE_NEAREST,.addressModeU=VK_SAMPLER_ADDRESS_MODE_MIRRORED_REPEAT,.addressModeV=VK_SAMPLER_ADDRESS_MODE_MIRRORED_REPEAT,.addressModeW=VK_SAMPLER_ADDRESS_MODE_MIRRORED_REPEAT,.maxLod=1};
      TRY(v->CreateSampler(v->device,&sampler,NULL,&p->mirror_sampler));sampler.addressModeU=sampler.addressModeV=sampler.addressModeW=VK_SAMPLER_ADDRESS_MODE_CLAMP_TO_BORDER;sampler.borderColor=VK_BORDER_COLOR_FLOAT_TRANSPARENT_BLACK;TRY(v->CreateSampler(v->device,&sampler,NULL,&p->zero_sampler));}
    VkDescriptorSetLayoutBinding bindings[11]={0};
    for(uint32_t i=0;i<11;i++)bindings[i]=(VkDescriptorSetLayoutBinding){.binding=i,.descriptorType=i==8?VK_DESCRIPTOR_TYPE_SAMPLED_IMAGE:i==9?VK_DESCRIPTOR_TYPE_SAMPLER:i==10?VK_DESCRIPTOR_TYPE_UNIFORM_BUFFER:VK_DESCRIPTOR_TYPE_STORAGE_BUFFER,.descriptorCount=1,.stageFlags=VK_SHADER_STAGE_COMPUTE_BIT};
    VkDescriptorSetLayoutCreateInfo dl={.sType=VK_STRUCTURE_TYPE_DESCRIPTOR_SET_LAYOUT_CREATE_INFO,.bindingCount=11,.pBindings=bindings};
    TRY(v->CreateDescriptorSetLayout(v->device,&dl,NULL,&p->surface_descriptor_layout));
    VkPipelineLayoutCreateInfo pl={.sType=VK_STRUCTURE_TYPE_PIPELINE_LAYOUT_CREATE_INFO,.setLayoutCount=1,.pSetLayouts=&p->surface_descriptor_layout};
    TRY(v->CreatePipelineLayout(v->device,&pl,NULL,&p->surface_layout));
    bk_vk view=*v;view.layout=p->surface_layout;
    if(jpeg_create_pipeline(&view,spirv,bytes,"main",&p->surface_pipeline,error,capacity)<0)goto failed;
    VkDescriptorPoolSize sizes[]={{VK_DESCRIPTOR_TYPE_STORAGE_BUFFER,8},{VK_DESCRIPTOR_TYPE_SAMPLED_IMAGE,1},{VK_DESCRIPTOR_TYPE_SAMPLER,1},{VK_DESCRIPTOR_TYPE_UNIFORM_BUFFER,1}};
    VkDescriptorPoolCreateInfo pool={.sType=VK_STRUCTURE_TYPE_DESCRIPTOR_POOL_CREATE_INFO,.maxSets=1,.poolSizeCount=4,.pPoolSizes=sizes};
    TRY(v->CreateDescriptorPool(v->device,&pool,NULL,&p->surface_pool));
    VkDescriptorSetAllocateInfo set={.sType=VK_STRUCTURE_TYPE_DESCRIPTOR_SET_ALLOCATE_INFO,.descriptorPool=p->surface_pool,.descriptorSetCount=1,.pSetLayouts=&p->surface_descriptor_layout};
    TRY(v->AllocateDescriptorSets(v->device,&set,&p->surface_descriptor));return 0;
failed:return -1;
}
int bk_vk_progressive_surface_prepare(bk_vk_progressive *p,bk_vk_image *image,const uint32_t *parameters,size_t words,uint32_t *flags,char *error,size_t capacity) {
    if(!p||!image||!parameters||!flags||!p->surface_pipeline||!bk_progressive_surface_moves_validate(parameters,words)||
       image->context->device!=p->v->device||image->nv12||image->width!=parameters[0]||image->height!=parameters[1]||parameters[3]) {
        snprintf(error,capacity,"invalid GPU surface context or geometry");return -1;
    }
    bk_vk *v=p->v;uint32_t values[12];memcpy(values,parameters,sizeof(values));values[2]=image->pitch;
    uint32_t w=values[4],h=values[5],tiles=((w+63)/64)*((h+63)/64);int reset=0;
    if(bk_frame_surface_prepare(v,&p->analyzer,values,0,BK_FRAME_SEPARATE,tiles*4,&reset,error,capacity))return -1;
    if(reset)values[10]=1;
    if(buffer_reserve(v,&p->dirty_readback,tiles*4,1,VK_BUFFER_USAGE_TRANSFER_DST_BIT,error,capacity)<0||
       buffer_reserve(v,&p->surface_parameters,words*4,1,VK_BUFFER_USAGE_STORAGE_BUFFER_BIT,error,capacity)<0)return -1;
    memcpy(p->surface_parameters.mapped,parameters,words*4);
    memcpy(p->surface_parameters.mapped,values,48);
    if(flush_buffer(v,&p->surface_parameters,error,capacity)<0)return -1;
    buffer *buffers[]={&image->output,&p->surface_parameters,&p->analyzer.current,&p->analyzer.previous,&p->analyzer.flags};
    VkDescriptorBufferInfo infos[5];VkWriteDescriptorSet writes[5];
    for(uint32_t i=0;i<5;i++) {
        infos[i]=(VkDescriptorBufferInfo){.buffer=buffers[i]->buffer,.range=buffers[i]->size};
        writes[i]=(VkWriteDescriptorSet){.sType=VK_STRUCTURE_TYPE_WRITE_DESCRIPTOR_SET,.dstSet=p->surface_descriptor,.dstBinding=i,.descriptorType=VK_DESCRIPTOR_TYPE_STORAGE_BUFFER,.descriptorCount=1,.pBufferInfo=&infos[i]};
    }
    v->UpdateDescriptorSets(v->device,5,writes,0,NULL);
    if(begin(v,error,capacity)<0)return -1;
    VkMemoryBarrier ready={.sType=VK_STRUCTURE_TYPE_MEMORY_BARRIER,.srcAccessMask=VK_ACCESS_SHADER_WRITE_BIT|VK_ACCESS_HOST_WRITE_BIT|VK_ACCESS_TRANSFER_WRITE_BIT,.dstAccessMask=VK_ACCESS_SHADER_READ_BIT|VK_ACCESS_SHADER_WRITE_BIT};
    v->CmdPipelineBarrier(v->command,VK_PIPELINE_STAGE_COMPUTE_SHADER_BIT|VK_PIPELINE_STAGE_HOST_BIT|VK_PIPELINE_STAGE_TRANSFER_BIT,VK_PIPELINE_STAGE_COMPUTE_SHADER_BIT,0,1,&ready,0,NULL,0,NULL);
    uint32_t *full_values=p->surface_parameters.mapped;
 int sparse=(values[11]&2)&&!values[10];
 if(sparse || ((values[11]&32)&&!values[10])){VkBufferCopy history={.size=w*h*4};v->CmdCopyBuffer(v->command,p->analyzer.previous.buffer,p->analyzer.current.buffer,1,&history);v->CmdFillBuffer(v->command,p->analyzer.flags.buffer,0,tiles*4,0);jpeg_compute_barrier(v);}
 v->CmdBindPipeline(v->command,VK_PIPELINE_BIND_POINT_COMPUTE,p->surface_pipeline);
    v->CmdBindDescriptorSets(v->command,VK_PIPELINE_BIND_POINT_COMPUTE,p->surface_layout,0,1,&p->surface_descriptor,0,NULL);
    uint32_t comparisons=bk_progressive_surface_comparisons(full_values);
 if(comparisons)v->CmdDispatch(v->command,sparse?comparisons:(w+63)/64,sparse?1:(h+63)/64,1);
    progressive_transfer_barrier(v);
    VkBufferCopy copy={.size=tiles*4};v->CmdCopyBuffer(v->command,p->analyzer.flags.buffer,p->dirty_readback.buffer,1,&copy);
    progressive_host_barrier(v);
    if(submit(v,-1,error,capacity)<0||invalidate_buffer(v,&p->dirty_readback,error,capacity)<0)return -1;
    memcpy(flags,p->dirty_readback.mapped,tiles*4);bk_frame_analyzer_ready(&p->analyzer);return 0;
}
int bk_vk_progressive_surface_commit(bk_vk_progressive *p,char *error,size_t capacity) {
    if(!p||!p->analyzer.prepared){snprintf(error,capacity,"no prepared Progressive surface");return -1;}
    return bk_frame_analyzer_commit(&p->analyzer);
}

int bk_vk_progressive_frame_init(bk_vk_progressive *p,uint32_t stage,const void *spirv,size_t bytes,char *error,size_t capacity) {
 const char *entries[]={"framePlan","idlePlan","selectTiles","exportTiles"};
 if(!p||stage>=14||p->frame_pipelines[stage]||!p->surface_layout)return -1;
 bk_vk view=*p->v;view.layout=p->surface_layout;
 return jpeg_create_pipeline(&view,spirv,bytes,stage==13||stage==10?"exportICT8Tiles":stage==12?"exportTiles":stage==11||stage==9?"framePlan":stage==8?"exportPlanarTiles":entries[stage%4],&p->frame_pipelines[stage],error,capacity);
}
#include "progressive_frame_linux.inc"
