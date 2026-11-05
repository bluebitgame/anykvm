#import "../progressive_darwin.m"
#include <assert.h>
static CVPixelBufferRef picture(uint mode) {
 CVPixelBufferRef image=NULL;NSDictionary *attrs=@{(id)kCVPixelBufferIOSurfacePropertiesKey:@{}};
 assert(!CVPixelBufferCreate(NULL,256,64,kCVPixelFormatType_32BGRA,(CFDictionaryRef)attrs,&image));
 CVPixelBufferLockBaseAddress(image,0);uint8_t *data=CVPixelBufferGetBaseAddress(image);size_t pitch=CVPixelBufferGetBytesPerRow(image);
 for(uint y=0;y<64;y++)for(uint x=0;x<256;x++) {
  uint32_t value=x|((255-x)<<8)|(((x*37+y*17)&255)<<16)|((mode==1?y*4:255)<<24);
  if(mode>=2 && x==255 && y==63)value^=1;
  memcpy(data+y*pitch+x*4,&value,4);
 }
 CVPixelBufferUnlockBaseAddress(image,0);return image;
}
static void check(bk_metal_progressive *p,bool immutable,uint mode,uint expected) {
 CVPixelBufferRef image=picture(mode);uint params[12]={256,64,0,0,256,64,0,0,256,64,0,0};
 bk_metal_job *jobs[3]={0};char error[8192]={0};
 int status=immutable?bk_metal_frame_submit_snapshot(p,(uintptr_t)image,params,12,6,0,100,jobs,error,sizeof(error)):
  bk_metal_frame_submit(p,(uintptr_t)image,params,12,6,0,100,jobs,error,sizeof(error));
 if(status){fprintf(stderr,"%s\n",error);abort();}CFRelease(image);
 uint8_t *output=NULL;size_t bytes=0;uint lengths[48]={0},plan[11]={0};
 assert(!bk_metal_job_wait(jobs[0],&output,&bytes,lengths,error,sizeof(error)));free(output);
 uint count=bk_metal_job_selection(jobs[0],NULL,plan);if(count!=expected){fprintf(stderr,"float=%d immutable=%d mode=%u count=%u expected=%u actions=%x/%x/%x/%x\n",1,immutable,mode,count,expected,plan[0],plan[1],plan[2],plan[3]);abort();}
 if(expected==1){assert(plan[0]==0 && plan[1]==0 && plan[2]==0 && plan[3]==(3|(100<<8)));}
 if(!expected)for(uint i=0;i<4;i++)assert(!plan[i]);
 bk_metal_job_recycle(p,jobs[0]);
}
int main(int argc,const char **argv){@autoreleasepool {
 assert(argc==3);NSData *shader=[NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[1]]];
 NSData *surface=[NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[2]]];
 for(int immutable=0;immutable<2;immutable++) {
  char error[8192]={0};bk_metal_progressive *p=bk_metal_progressive_new(shader.bytes,shader.length,error,sizeof(error));
  if(!p){fprintf(stderr,"%s\n",error);return 1;}
  if(bk_metal_progressive_surface_init(p,surface.bytes,surface.length,error,sizeof(error))){fprintf(stderr,"%s\n",error);return 2;}
  check(p,immutable,0,4);check(p,immutable,0,0);check(p,immutable,1,0);check(p,immutable,2,1);check(p,immutable,3,0);
  printf("immutable=%d all-byte RGB, alpha exclusion, last-byte difference and stable history passed\n",immutable);
  bk_metal_progressive_free(p);
 }
}}
