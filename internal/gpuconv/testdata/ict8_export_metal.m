#import "../progressive_darwin.m"
#include <assert.h>
#include <math.h>
#include <unistd.h>
int main(int argc,const char **argv){@autoreleasepool{
 assert(argc==2);char error[8192]={0};
 NSData *source=[NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[1]]];
 bk_metal_progressive *p=bk_metal_progressive_new(NULL,0,error,sizeof(error));assert(p);
 if(bk_metal_progressive_surface_init(p,source.bytes,source.length,error,sizeof(error))){fprintf(stderr,"%s\n",error);return 1;}
 const unsigned w=130,h=131;uint32_t params[12]={w,h,0,0,w,h,0,0,w,h,0,0};
 CVPixelBufferRef pixel=NULL;NSDictionary *attrs=@{(id)kCVPixelBufferIOSurfacePropertiesKey:@{},(id)kCVPixelBufferMetalCompatibilityKey:@YES};
 assert(!CVPixelBufferCreate(NULL,w,h,kCVPixelFormatType_32BGRA,(CFDictionaryRef)attrs,&pixel));
 CVPixelBufferLockBaseAddress(pixel,0);uint8_t *pixels=CVPixelBufferGetBaseAddress(pixel);size_t pitch=CVPixelBufferGetBytesPerRow(pixel);
 for(unsigned y=0;y<h;y++)for(unsigned x=0;x<w;x++){uint8_t *v=pixels+y*pitch+x*4;v[0]=x*17+y*13;v[1]=x*7+y*31;v[2]=x*29+y*3;v[3]=x+y;}
 CVPixelBufferUnlockBaseAddress(pixel,0);
 void *frame=NULL;const bk_progressive_frame_output *out=NULL;
 assert(!bk_metal_frame_view_submit(p,(uintptr_t)pixel,params,12,6,0,100|(4u<<16),&frame,error,sizeof(error)));
 int status;while((status=bk_metal_frame_view_poll(frame,&out,error,sizeof(error)))==1)usleep(100);
 if(status){fprintf(stderr,"%s\n",error);return 2;}
 assert(out->ict==5&&out->passes[0].count==9&&out->readback_bytes==9*12288);
 const bk_ict8_planes *planes=(const bk_ict8_planes*)out->passes[0].packed;
 const int weights[3][3]={{3735,19235,9798},{16403,-10868,-5535},{-2663,-13714,16377}};
 CVPixelBufferLockBaseAddress(pixel,kCVPixelBufferLock_ReadOnly);
 for(unsigned i=0;i<9;i++)for(unsigned x=0;x<64;x++)for(unsigned y=0;y<64;y++) {
  unsigned tile=out->passes[0].tiles[i],sx=tile%3*64+x,sy=tile/3*64+y;sx=sx<w?sx:w-1;sy=sy<h?sy:h-1;
  const uint8_t *rgb=pixels+sy*pitch+sx*4;
  for(unsigned c=0;c<3;c++) {
   double raw=floor((weights[c][0]*rgb[0]+weights[c][1]*rgb[1]+weights[c][2]*rgb[2])/1024.0)-(c==0?4096:0);
   int expected=(int)floor((raw+4112)/32.0);expected=expected<0?0:expected>255?255:expected;
   assert(planes[i].rows==1&&planes[i].pitch[c]==4096&&planes[i].plane[c][x*64+y]==expected);
  }
 }
 CVPixelBufferUnlockBaseAddress(pixel,kCVPixelBufferLock_ReadOnly);
 bk_metal_frame_view_free(p,frame);
 // An unchanged capture has no descriptors to free and retains a valid empty header.
 frame=NULL;assert(!bk_metal_frame_view_submit(p,(uintptr_t)pixel,params,12,6,0,100|(4u<<16),&frame,error,sizeof(error)));
 while((status=bk_metal_frame_view_poll(frame,&out,error,sizeof(error)))==1)usleep(100);
 assert(!status&&out->ict==5&&out->passes[0].count==0&&!out->passes[0].packed);
 bk_metal_frame_view_free(p,frame);
 assert((p->analyzer.options&BK_FRAME_RETAINED)&&!p->analyzer.current&&!p->analyzer.previous&&p->baseline_pixel==pixel);
 // Fitted captures use the materialized sampler, then return to retained
 // direct reads without comparing against a differently sampled baseline.
 params[4]=params[8]=65;params[5]=params[9]=67;frame=NULL;
 assert(!bk_metal_frame_view_submit(p,(uintptr_t)pixel,params,12,6,0,100|(4u<<16),&frame,error,sizeof(error)));
 while((status=bk_metal_frame_view_poll(frame,&out,error,sizeof(error)))==1)usleep(100);
 assert(!status&&out->passes[0].count==4&&!(p->analyzer.options&BK_FRAME_RETAINED)&&p->analyzer.current&&p->analyzer.previous);
 bk_metal_frame_view_free(p,frame);
 params[4]=params[8]=w;params[5]=params[9]=h;frame=NULL;
 assert(!bk_metal_frame_view_submit(p,(uintptr_t)pixel,params,12,6,0,100|(4u<<16),&frame,error,sizeof(error)));
 while((status=bk_metal_frame_view_poll(frame,&out,error,sizeof(error)))==1)usleep(100);
 assert(!status&&out->passes[0].count==9&&(p->analyzer.options&BK_FRAME_RETAINED)&&!p->analyzer.current&&!p->analyzer.previous);
 bk_metal_frame_view_free(p,frame);CVPixelBufferRelease(pixel);bk_metal_progressive_free(p);
 puts("ICT8 quantization, transposed addresses, partial tiles, empty export and retained/materialized transitions passed");return 0;
}}
