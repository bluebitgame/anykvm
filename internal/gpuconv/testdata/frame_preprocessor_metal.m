#import <Foundation/Foundation.h>
#import <CoreVideo/CoreVideo.h>
#include "../progressive_darwin.m"

static void emit32(uint32_t value){fwrite(&value,4,1,stdout);}
static void require(int success,const char *message){if(!success){fprintf(stderr,"%s\n",message);exit(2);}}
int main(int argc,char **argv){@autoreleasepool{
 require(argc==4||argc==5,"usage: preprocessor shader nv12 private [first100|planar|planar-odd-copy|odd-copy|odd-reject]");
 int nv12=atoi(argv[2]),private=atoi(argv[3]);const uint32_t w=130,h=70,n=6;
 int odd=argc==5&&(!strcmp(argv[4],"odd-copy")||!strcmp(argv[4],"odd-reject")||!strcmp(argv[4],"planar-odd-copy"));
 int reject=odd&&!strcmp(argv[4],"odd-reject");
 int planar=argc==5&&!strncmp(argv[4],"planar",6);
 uint32_t first=argc==5&&(!strcmp(argv[4],"first100")||odd||planar)?100:50;
 NSData *shader=[NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[1]]];
 char error[8192]={0};bk_metal_progressive *p=bk_metal_progressive_new(NULL,0,error,sizeof(error));require(p!=NULL,error);require(p->preprocessing,"expected CPU preprocessing context");
 require(bk_metal_progressive_surface_init(p,shader.bytes,shader.length,error,sizeof(error))==0,error);
 p->private_status=private;p->private_output=private;
 CVPixelBufferRef pixel=NULL;
 NSDictionary *attrs=@{(id)kCVPixelBufferIOSurfacePropertiesKey:@{},(id)kCVPixelBufferMetalCompatibilityKey:@YES};
 require(CVPixelBufferCreate(NULL,w,h,nv12?kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange:kCVPixelFormatType_32BGRA,(CFDictionaryRef)attrs,&pixel)==0,"pixel allocation");
 CVPixelBufferLockBaseAddress(pixel,0);
 if(!nv12){uint8_t *data=CVPixelBufferGetBaseAddress(pixel);size_t pitch=CVPixelBufferGetBytesPerRow(pixel);
  for(uint32_t y=0;y<h;y++)for(uint32_t x=0;x<w;x++){uint8_t *d=data+y*pitch+x*4;d[0]=x*17+y*7;d[1]=x*11+y*23;d[2]=x*3+y*29;d[3]=255;if(odd){d[0]=x%63;d[1]=(x%63)*3;d[2]=(x%63)*7;}}
 }else{
  uint8_t *y=CVPixelBufferGetBaseAddressOfPlane(pixel,0),*uv=CVPixelBufferGetBaseAddressOfPlane(pixel,1);
  size_t ys=CVPixelBufferGetBytesPerRowOfPlane(pixel,0),us=CVPixelBufferGetBytesPerRowOfPlane(pixel,1);
  for(uint32_t row=0;row<h;row++)for(uint32_t x=0;x<w;x++)y[row*ys+x]=16+((row*w+x)*17)%220;
  for(uint32_t row=0;row<h/2;row++)for(uint32_t x=0;x<w;x++)uv[row*us+x]=16+((w*h+row*w+x)*13)%224;
  if(odd){
   for(uint32_t row=0;row<h;row++)memset(y+row*ys,53,w);
   for(uint32_t row=0;row<h/2;row++)for(uint32_t x=0;x<w;x+=2){uv[row*us+x]=101+(reject?(x/2)%2:0);uv[row*us+x+1]=171;}
  }
 }
 CVPixelBufferUnlockBaseAddress(pixel,0);
 uint32_t params[12]={w,h,0,0,w,h,0,0,w,h,0,0};bk_metal_job *jobs[4][3]={{0}};
 if (argc == 5 && !strcmp(argv[4], "missing-queue")) {
  // A missing command buffer must fail submission before publishing a job.
  id<MTLCommandQueue> queue = p->queue;
  p->queue = nil;
  require(bk_metal_frame_submit(p,(uintptr_t)pixel,params,12,6,0,100,jobs[0],error,sizeof(error)) < 0, "frame accepted a missing queue");
  require(!jobs[0][0], "failed frame published a job");
  p->selecting = 1;
  uint8_t dummy[4] = {0};
  uint32_t meta[16] = {1,0,0,0,0,1};
  require(bk_metal_progressive_submit(p,dummy,sizeof(dummy),meta,16,&jobs[0][0],error,sizeof(error)) < 0, "export accepted a missing queue");
  require(!jobs[0][0], "failed export published a job");
  p->queue = queue;
  CVPixelBufferRelease(pixel);
  bk_metal_progressive_free(p);
  return 0;
 }
 uint32_t moved[12+n*2];memcpy(moved,params,sizeof(params));moved[11]=1;
 for(uint32_t i=0;i<n*2;i++)moved[12+i]=UINT32_MAX;
 moved[14]=1;moved[15]=1;
 // All captures are submitted before waiting for any result.
 for(int frame=0;frame<4;frame++)require(bk_metal_frame_submit(p,(uintptr_t)pixel,odd&&frame?moved:params,odd&&frame?12+n*2:12,6,planar?0:8,first|(nv12<<16)|(planar<<17),jobs[frame],error,sizeof(error))==0,error);
 for(int frame=0;frame<4;frame++){
  uint32_t plan[n*2+3];
  for(int stage=0;stage<3;stage++){
   if(!jobs[frame][stage]){emit32(0);emit32(0);continue;}
   uint8_t *data=NULL;size_t bytes=0;uint32_t lengths[48]={0},indices[n];
   require(bk_metal_job_wait(jobs[frame][stage],&data,&bytes,lengths,error,sizeof(error))==0,error);
   uint32_t count=bk_metal_job_selection(jobs[frame][stage],indices,NULL);
   emit32(count);for(uint32_t j=0;j<count;j++)emit32(indices[j]);emit32((uint32_t)bytes);if(bytes)fwrite(data,1,bytes,stdout);free(data);
  }
  bk_metal_job_selection(jobs[frame][0],NULL,plan);
  if(odd&&frame)require(plan[1]==(reject?(3u|(100u<<8)):2u),"odd NV12 copy did not require exact chroma equality");
  for(uint32_t i=0;i<n*2+3;i++)emit32(plan[i]);
  for(int stage=0;stage<3;stage++)if(jobs[frame][stage])bk_metal_job_recycle(p,jobs[frame][stage]);
 }
 CVPixelBufferRelease(pixel);bk_metal_progressive_free(p);return 0;
}}
