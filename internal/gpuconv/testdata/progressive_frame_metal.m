#import "../progressive_darwin.m"
#include <assert.h>
#include "progressive_float_reference.inc"
static uint32_t *framePlanOptions(bk_metal_progressive *p,CVPixelBufferRef pixel,uint32_t *params,size_t words,uint32_t n,uint32_t quality,uint32_t budget) {
 char error[8192]={0};bk_metal_job *jobs[3]={0};
 if(bk_metal_frame_submit(p,(uintptr_t)pixel,params,words,6,budget,quality,jobs,error,sizeof(error))){fprintf(stderr,"%s\n",error);abort();}
 if(!budget||quality==100)assert(jobs[0]&&!jobs[1]&&!jobs[2]);
 for(int stage=0;stage<3;stage++){uint8_t *out=NULL;size_t bytes=0;uint32_t *lengths=calloc(MAX(48,n*6),4);
  if(jobs[stage]&&bk_metal_job_wait(jobs[stage],&out,&bytes,lengths,error,sizeof(error))){fprintf(stderr,"%s\n",error);abort();}free(out);free(lengths);}
 uint32_t *plan=calloc(n*2+3,4);bk_metal_job_selection(jobs[0],NULL,plan);
 for(int stage=0;stage<3;stage++)if(jobs[stage])bk_metal_job_recycle(p,jobs[stage]);return plan;
}
static uint32_t *framePlanQuality(bk_metal_progressive *p,CVPixelBufferRef pixel,uint32_t *params,size_t words,uint32_t n,uint32_t quality) {return framePlanOptions(p,pixel,params,words,n,quality,8);}
static uint32_t *framePlan(bk_metal_progressive *p,CVPixelBufferRef pixel,uint32_t *params,size_t words,uint32_t n) {return framePlanQuality(p,pixel,params,words,n,50);}
static void checkLargeRefinementBudget(bk_metal_progressive *p) {
 uint32_t w=768,h=64,n=12,params[12]={w,h,0,0,w,h,0,0,w,h,1,0};
 CVPixelBufferRef pixel=NULL;NSDictionary *attrs=@{(id)kCVPixelBufferIOSurfacePropertiesKey:@{}};
 assert(!CVPixelBufferCreate(NULL,w,h,kCVPixelFormatType_32BGRA,(CFDictionaryRef)attrs,&pixel));
 CVPixelBufferLockBaseAddress(pixel,0);uint8_t *data=CVPixelBufferGetBaseAddress(pixel);size_t stride=CVPixelBufferGetBytesPerRow(pixel);
 for(uint32_t y=0;y<h;y++)for(uint32_t x=0;x<w;x++){uint32_t c=0xff000000|((x*17+y*3)&255)|(((x*7+y*11)&255)<<8)|(((x*5+y*13)&255)<<16);memcpy(data+y*stride+x*4,&c,4);}
 CVPixelBufferUnlockBaseAddress(pixel,0);
 uint32_t *plan=framePlanOptions(p,pixel,params,12,n,50,0);
 for(uint i=0;i<n;i++)assert(plan[i]==(3|(50<<8)));free(plan);
 for(uint target=75;target<=100;target+=25) {
  plan=framePlanOptions(p,NULL,NULL,0,n,50,64);
  for(uint i=0;i<n;i++)assert(plan[i]==(4|(target<<8)));
  assert(plan[n]==n && plan[n+1]==(target==100?0:n));free(plan);
 }
 CVPixelBufferRelease(pixel);
 puts("12-tile idle refinement completes each quality stage in one job");
}
static void checkComparisonEdges(bk_metal_progressive *p) {
 uint32_t w=65,h=65,n=4,params[12]={w,h,0,0,w,h,0,0,w,h,0,0};
 CVPixelBufferRef pixel=NULL;NSDictionary *attrs=@{(id)kCVPixelBufferIOSurfacePropertiesKey:@{}};
 assert(!CVPixelBufferCreate(NULL,w,h,kCVPixelFormatType_32BGRA,(CFDictionaryRef)attrs,&pixel));
 CVPixelBufferLockBaseAddress(pixel,0);uint8_t *data=CVPixelBufferGetBaseAddress(pixel);size_t stride=CVPixelBufferGetBytesPerRow(pixel);
 for(uint32_t y=0;y<h;y++)for(uint32_t x=0;x<w;x++){uint32_t c=0xff123456;memcpy(data+y*stride+x*4,&c,4);}
 CVPixelBufferUnlockBaseAddress(pixel,0);
 uint32_t *plan=framePlanOptions(p,pixel,params,12,n,100,0);for(int i=0;i<4;i++)assert(plan[i]==1);free(plan);
 // The full tile changes only in its last pixel, owned by a later SIMD group.
 // The bottom-right tile has one valid pixel and many entirely inactive lanes.
 CVPixelBufferLockBaseAddress(pixel,0);uint32_t c=0xffabcdef;memcpy(data+63*stride+63*4,&c,4);
 c=0xff778899;memcpy(data+64*stride+64*4,&c,4);CVPixelBufferUnlockBaseAddress(pixel,0);
 plan=framePlanOptions(p,pixel,params,12,n,100,0);assert(plan[0]==(3|(100<<8)) && plan[1]==0 && plan[2]==0 && plan[3]==1);free(plan);
 plan=framePlanOptions(p,pixel,params,12,n,100,0);for(int i=0;i<4;i++)assert(plan[i]==0);free(plan);
 // Early flags must not stop current-frame stores: the identical next frame
 // must compare equal even after every lane finds a difference immediately.
 CVPixelBufferLockBaseAddress(pixel,0);
 for(uint32_t y=0;y<64;y++)for(uint32_t x=0;x<64;x++){c=0xff000000|((x*17+y*3)&255)|(((x*7+y*11)&255)<<8)|(((x*5+y*13)&255)<<16);memcpy(data+y*stride+x*4,&c,4);}
 CVPixelBufferUnlockBaseAddress(pixel,0);
 plan=framePlanOptions(p,pixel,params,12,n,100,0);assert(plan[0]==(3|(100<<8)));free(plan);
 plan=framePlanOptions(p,pixel,params,12,n,100,0);for(int i=0;i<4;i++)assert(plan[i]==0);free(plan);
 CVPixelBufferLockBaseAddress(pixel,0);
 for(uint32_t y=0;y<h;y++)for(uint32_t x=0;x<w;x++){c=0xff123456;memcpy(data+y*stride+x*4,&c,4);}
 CVPixelBufferUnlockBaseAddress(pixel,0);
 plan=framePlanOptions(p,pixel,params,12,n,100,0);assert(plan[0]==1 && plan[3]==1);free(plan);
 CVPixelBufferLockBaseAddress(pixel,0);c=0x00123456;memcpy(data,&c,4);CVPixelBufferUnlockBaseAddress(pixel,0);
 plan=framePlanOptions(p,pixel,params,12,n,100,0);for(int i=0;i<4;i++)assert(plan[i]==0);free(plan);
 params[10]=1;plan=framePlanOptions(p,pixel,params,12,n,100,0);for(int i=0;i<4;i++)assert(plan[i]==1);free(plan);
 CFRelease(pixel);printf("late difference, one-pixel edge, complete baseline stores, alpha and forced-solid comparison passed\n");
}
int main(int argc, const char **argv){@autoreleasepool{
 assert(argc>=3 && argc<=7);bool reduced=false,private_output=false;
 for(int i=3;i<argc;i++){if(!strcmp(argv[i],"--reduce"))reduced=true;else {assert(!strcmp(argv[i],"private"));private_output=true;}}
 char error[8192]={0};NSData *shader=[NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[1]]];
 bk_metal_progressive *p=bk_metal_progressive_new_options(shader.bytes,shader.length,reduced,error,sizeof(error));if(!p){fprintf(stderr,"%s\n",error);return 1;}
 NSData *surf=[NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[2]]];
 if(bk_metal_progressive_surface_init(p,surf.bytes,surf.length,error,sizeof(error))){fprintf(stderr,"%s\n",error);return 2;}
 if(private_output){p->private_status=1;p->private_output=1;}

 uint32_t w=1088,h=1024,n=((w+63)/64)*((h+63)/64);
 CVPixelBufferRef pixel=NULL;NSDictionary *attrs=@{(id)kCVPixelBufferIOSurfacePropertiesKey:@{}};
 assert(CVPixelBufferCreate(NULL,w,h,kCVPixelFormatType_32BGRA,(CFDictionaryRef)attrs,&pixel)==0);
 CVPixelBufferLockBaseAddress(pixel,0);uint8_t *data=CVPixelBufferGetBaseAddress(pixel);size_t stride=CVPixelBufferGetBytesPerRow(pixel);
 for(uint32_t y=0;y<h;y++)for(uint32_t x=0;x<w;x++){uint32_t color=x<64 && y<64?0xff000000|((x*5+y*3)<<8)|(x*3):0xff234567;memcpy(data+y*stride+x*4,&color,4);}
 uint8_t original[64*64*4];for(int y=0;y<64;y++)memcpy(original+y*256,data+y*stride,256);
 CVPixelBufferUnlockBaseAddress(pixel,0);
 uint32_t params[12]={w,h,0,0,w,h,0,0,w,h,0,0};bk_metal_job *jobs[4][3]={0};
 id<MTLSharedEvent> gate=[p->device newSharedEvent];id<MTLCommandBuffer> blocked=[p->queue commandBuffer];[blocked encodeWaitForEvent:gate value:1];[blocked commit];
 for(int frame=0;frame<4;frame++)if(bk_metal_frame_submit(p,(uintptr_t)pixel,params,12,6,8,50,jobs[frame],error,sizeof(error))){fprintf(stderr,"%s\n",error);return 3;}
 printf("four frames submitted behind GPU gate without waiting\n");fflush(stdout);gate.signaledValue=1;
 for(int frame=0;frame<4;frame++){
  for(int stage=0;stage<3;stage++){uint8_t *out=NULL;size_t bytes=0;uint32_t *lengths=calloc(MAX(48,n*6),4);
   if(bk_metal_job_wait(jobs[frame][stage],&out,&bytes,lengths,error,sizeof(error))){fprintf(stderr,"%s\n",error);return 4;}

   free(out);free(lengths);}
  uint32_t *plan=calloc(n*2+3,4);bk_metal_job_selection(jobs[frame][0],NULL,plan);
  // action and target occupy separate bytes; NONE/SolidFill have no target.
  uint32_t expected[]={3|(50<<8),4|(75<<8),4|(100<<8),0};
  assert(plan[0]==expected[frame]);assert(plan[1]==(frame==0?1:0));
  assert(plan[n+1]==(frame<2?1:0));
  assert(plan[n+4]==0xff234567);
  for(int stage=0;stage<3;stage++){uint32_t count=bk_metal_job_selection(jobs[frame][stage],NULL,NULL);assert(count==(frame<3 && stage==frame?1:0));bk_metal_job_recycle(p,jobs[frame][stage]);}
  printf("frame=%d action=%u solid=%u pending=%u passed\n",frame,plan[0],plan[1],plan[n+1]);free(plan);
 }
 checkFloatingCoefficients(p,original);
 // Switching a refined tile to solid clears pending work; a subsequent
 // texture must restart FIRST. Copying an unfinished source must be rejected.
 CVPixelBufferLockBaseAddress(pixel,0);
 for(int y=0;y<64;y++)for(int x=0;x<64;x++){uint32_t c=0xffabcdef;memcpy(data+y*stride+x*4,&c,4);}
 CVPixelBufferUnlockBaseAddress(pixel,0);
 uint32_t *plan=framePlan(p,pixel,params,12,n);assert(plan[0]==1 && plan[n+1]==0);free(plan);
 plan=framePlan(p,pixel,params,12,n);assert(plan[0]==0);free(plan);
 CVPixelBufferLockBaseAddress(pixel,0);for(int y=0;y<64;y++)memcpy(data+y*stride,original+y*256,256);CVPixelBufferUnlockBaseAddress(pixel,0);
 plan=framePlan(p,pixel,params,12,n);assert(plan[0]==(3|(50<<8)));free(plan);
 uint32_t *moving=calloc(12+n*2,4);memcpy(moving,params,sizeof(params));moving[11]=1;
 for(uint32_t i=0;i<n*2;i++)moving[12+i]=0xffffffff;moving[14]=0;moving[15]=0;
 CVPixelBufferLockBaseAddress(pixel,0);for(int y=0;y<64;y++)memcpy(data+y*stride+256,original+y*256,256);CVPixelBufferUnlockBaseAddress(pixel,0);
 plan=framePlan(p,pixel,moving,12+n*2,n);assert(plan[1]==(3|(50<<8)));free(plan);
 plan=framePlan(p,pixel,params,12,n);assert(plan[0]==(4|(100<<8)) && plan[1]==(4|(75<<8)));free(plan);
 plan=framePlan(p,pixel,params,12,n);assert(plan[1]==(4|(100<<8)));free(plan);
 plan=framePlan(p,pixel,moving,12+n*2,n);assert(plan[1]==2 && plan[n+1]==0);free(plan);free(moving);
 // A forced capture must use FIRST/SolidFill rather than stale copy/upgrade state.
 params[10]=1;plan=framePlan(p,pixel,params,12,n);assert(plan[0]==(3|(50<<8)) && plan[2]==1);free(plan);
 plan=framePlan(p,NULL,NULL,0,n);assert(plan[0]==(4|(75<<8)) && plan[2]==0);free(plan);
 plan=framePlan(p,NULL,NULL,0,n);assert(plan[0]==(4|(100<<8)) && plan[n+1]==0);free(plan);
 plan=framePlanQuality(p,pixel,params,12,n,100);assert(plan[0]==(3|(100<<8)) && plan[2]==1 && plan[n+1]==0);free(plan);
 params[10]=0;plan=framePlanQuality(p,pixel,params,12,n,100);assert(plan[0]==0 && plan[n+1]==0);free(plan);
 // Omitted refinement passes must still finalize decisions and retain pending
 // quality. Resuming idle refinement then consumes the same cached coefficients.
 plan=framePlanOptions(p,pixel,params,12,n,50,0);assert(plan[0]==(3|(50<<8))&&plan[1]==(3|(50<<8))&&plan[n+1]==2);free(plan);
 plan=framePlanOptions(p,pixel,params,12,n,50,0);assert(plan[0]==0&&plan[1]==0&&plan[n+1]==2);free(plan);
 plan=framePlan(p,NULL,NULL,0,n);assert(plan[0]==(4|(75<<8))&&plan[1]==(4|(75<<8))&&plan[n+1]==2);free(plan);
 plan=framePlan(p,NULL,NULL,0,n);assert(plan[0]==(4|(100<<8))&&plan[1]==(4|(100<<8))&&plan[n+1]==0);free(plan);
 printf("frame stages, solid/texture transitions, copy qualification, refresh, idle and SIMPLE mode passed\n");
 checkComparisonEdges(p);
 checkLargeRefinementBudget(p);
 // RemoteFX admits BGRA only; generic preprocessing owns any NV12 support.
 bk_metal_job *unsupported[3]={0},*nvjob=NULL;uint32_t nvmeta[16]={1,1,6,0x100,1,1};
 assert(bk_metal_frame_submit(p,(uintptr_t)pixel,params,12,6,0,50|(1u<<16),unsupported,error,sizeof(error))==-1 && strstr(error,"BGRA"));
 assert(bk_metal_progressive_submit(p,original,6144,nvmeta,16,&nvjob,error,sizeof(error))==-1 && error[0]);

 {
  uint32_t large[12]={4096,4096,0,0,4096,4096,0,0,4096,4096,0,0};bk_metal_job *rejected[3]={0};
  uint32_t meta[16]={1,0,6,0x100,1,1};bk_metal_job *job=NULL;
  params[10]=1;
  assert(!bk_metal_frame_submit_snapshot(p,(uintptr_t)pixel,params,12,6,8,50,rejected,error,sizeof(error)));
  for(int stage=0;stage<3;stage++) {
   uint8_t *out=NULL;size_t bytes=0;uint32_t *lengths=calloc(MAX(48,n*6),4);
   assert(!bk_metal_job_wait(rejected[stage],&out,&bytes,lengths,error,sizeof(error)));
   free(out);free(lengths);bk_metal_job_recycle(p,rejected[stage]);
  }
  checkFloatingCoefficients(p,original);
  printf("immutable direct BGRA floating source passed\n");
 }

 [gate release];CFRelease(pixel);bk_metal_progressive_free(p);return 0;
}}
