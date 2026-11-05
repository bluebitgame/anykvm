#import <Foundation/Foundation.h>
#include "../progressive_darwin.m"

static void require(int success,const char *message) {
    if(!success){fprintf(stderr,"%s\n",message);exit(2);}
}
int main(int argc,char **argv) {@autoreleasepool {
    require(argc==6,"usage: planar-export shader packed-bgra width height private");
    uint32_t w=atoi(argv[3]),h=atoi(argv[4]),n=((w+63)/64)*((h+63)/64),slots=MAX(48u,n*6);
    NSData *shader=[NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[1]]];
    NSData *pixels=[NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[2]]];
    require(w&&h&&pixels.length==(size_t)w*h*4,"invalid packed input");
    char error[8192]={0};
    bk_metal_progressive *p=bk_metal_progressive_new(NULL,0,error,sizeof(error));require(p!=NULL,error);
    require(bk_metal_progressive_surface_init(p,shader.bytes,shader.length,error,sizeof(error))==0,error);
    id<MTLBuffer> source=[p->device newBufferWithLength:(size_t)w*h*12 options:MTLResourceStorageModeShared];
    const uint8_t *packed=pixels.bytes;float *floating=source.contents;
    for(size_t i=0;i<(size_t)w*h;i++)for(int c=0;c<3;c++)floating[i*3+c]=packed[i*4+(2-c)]/255.0f;
    id<MTLBuffer> meta=[p->device newBufferWithLength:MAX(16u,8+n)*4 options:MTLResourceStorageModeShared];
    id<MTLBuffer> info=[p->device newBufferWithLength:(slots+2)*4 options:MTLResourceStorageModeShared];
    id<MTLBuffer> output=[p->device newBufferWithLength:n*6144 options:atoi(argv[5])?MTLResourceStorageModePrivate:MTLResourceStorageModeShared];
    id<MTLBuffer> readback=[p->device newBufferWithLength:n*6144 options:MTLResourceStorageModeShared];
    require(source&&meta&&info&&output&&readback,"buffer allocation");
    uint32_t *m=meta.contents;m[0]=n;m[1]=2;m[4]=0;
    // Export a reversed compact selection to exercise tile-index addressing.
    for(uint32_t i=0;i<n;i++)m[8+i]=n-1-i;
    uint32_t dimensions[6]={0,0,0,0,w,h};
    id<MTLCommandBuffer> command=[p->queue commandBuffer];
    id<MTLComputeCommandEncoder> e=[command computeCommandEncoder];
    [e setComputePipelineState:p->export_planar];[e setBytes:dimensions length:sizeof(dimensions) atIndex:0];
    [e setBuffer:meta offset:0 atIndex:1];[e setBuffer:source offset:0 atIndex:2];
    [e setBuffer:info offset:0 atIndex:3];[e setBuffer:output offset:0 atIndex:4];
    [e dispatchThreadgroups:MTLSizeMake(n,1,1) threadsPerThreadgroup:MTLSizeMake(64,1,1)];[e endEncoding];
    id<MTLBlitCommandEncoder> blit=[command blitCommandEncoder];
    [blit copyFromBuffer:output sourceOffset:0 toBuffer:readback destinationOffset:0 size:n*6144];[blit endEncoding];
    [command commit];[command waitUntilCompleted];
    require(command.status==MTLCommandBufferStatusCompleted,"Metal export failed");
    require(((uint32_t *)info.contents)[slots]==n*6144,"exported byte count");
    fwrite(readback.contents,1,n*6144,stdout);
    [source release];[meta release];[info release];[output release];[readback release];
    bk_metal_progressive_free(p);return 0;
}}
