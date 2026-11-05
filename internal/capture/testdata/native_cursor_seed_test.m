#import "../cursor_darwin.m"
#include <assert.h>
int bk_mainloop_active(void) { return 0; }
static int test_seed=1,test_visible=1,image_calls=0,test_failure=0,test_transparent=0;
static NSUInteger test_frames=1;
static CFArrayRef test_images,hidden_images;
static int seed_value(void) {return test_seed;}
static int connection_value(void) {return 1;}
static bool visible_value(void) {return test_visible!=0;}
static int copy_images(int connection,const char *name,CGSize *size,CGPoint *hot,NSUInteger *frames,CGFloat *duration,CFArrayRef *images) {
 (void)connection;assert(!strcmp(name,"com.apple.coregraphics.GlobalCurrent"));image_calls++;
 if(test_failure)return -1;
 *size=CGSizeMake(16,16);*hot=CGPointMake(3,4);*frames=test_frames;*duration=test_frames>1?.1:0;
 *images=CFRetain(test_transparent?hidden_images:test_images);return 0;
}
int main(void) {@autoreleasepool{
 cursor_symbols();cursor_seed=seed_value;cursor_connection=connection_value;cursor_images=copy_images;cursor_visible=visible_value;
 uint32_t pixels[16*32];for(int i=0;i<16*32;i++)pixels[i]=i<16*16?0xff0000ff:0xff00ff00;
 CGColorSpaceRef space=CGColorSpaceCreateDeviceRGB();
 CGContextRef ctx=CGBitmapContextCreate(pixels,16,32,8,64,space,kCGImageAlphaPremultipliedFirst|kCGBitmapByteOrder32Little);
 CGImageRef image=CGBitmapContextCreateImage(ctx);const void *objects[]={image};test_images=CFArrayCreate(NULL,objects,1,&kCFTypeArrayCallBacks);
 uint32_t transparent[16*32]={0};
 CGContextRef hidden_context=CGBitmapContextCreate(transparent,16,32,8,64,space,kCGImageAlphaPremultipliedFirst|kCGBitmapByteOrder32Little);
 CGImageRef hidden_image=CGBitmapContextCreateImage(hidden_context);const void *hidden_objects[]={hidden_image};
 hidden_images=CFArrayCreate(NULL,hidden_objects,1,&kCFTypeArrayCallBacks);
 cursor_native_cache *cache=cursor_cache_create();int unchanged=0;
 cursor_result_t *first=cursor_cached_on_main(cache,0,&unchanged);assert(first&&first->versioned&&!unchanged&&first->hot_x==3);cursor_free(first);
 assert(!cursor_cached_on_main(cache,0,&unchanged)&&unchanged&&image_calls==1);
 test_seed++;first=cursor_cached_on_main(cache,0,&unchanged);assert(first&&!unchanged&&image_calls==2);cursor_free(first);
 // Temporary typing hides are independent of the registered cursor bitmap.
 test_visible=0;test_seed++;first=cursor_cached_on_main(cache,0,&unchanged);assert(first&&!first->width&&!first->height&&!unchanged&&image_calls==2);cursor_free(first);
 assert(!cursor_cached_on_main(cache,0,&unchanged)&&unchanged);
 // Revealing the same registered cursor may not advance its seed. A snapshot
 // fetched during hiding may be transparent and must not survive the reveal.
 test_visible=1;
 first=cursor_cached_on_main(cache,0,&unchanged);assert(first&&!unchanged&&first->pixels[3]==255&&image_calls==3);cursor_free(first);
 assert(!cursor_cached_on_main(cache,0,&unchanged)&&unchanged);
 // Hiding retains the actual image, hotspot and animation metadata.
 int before_hide=image_calls;CFArrayRef retained_images=cache->images;
 test_visible=0;first=cursor_cached_on_main(cache,0,&unchanged);assert(first&&!first->width&&cache->images==retained_images&&cache->valid);cursor_free(first);
 test_visible=1;first=cursor_cached_on_main(cache,0,&unchanged);assert(first&&first->has_pixels&&first->hot_x==3&&image_calls==before_hide);cursor_free(first);
 // A real shape change during hiding may briefly expose transparent metadata.
 for(int native=0;native<2;native++) {
  test_visible=0;first=cursor_cached_on_main(cache,native,&unchanged);assert(first&&!first->width&&!first->height);cursor_free(first);
  test_visible=1;test_transparent=1;test_seed++;
  first=cursor_cached_on_main(cache,native,&unchanged);assert(first&&!unchanged&&first->pixels[3]==0&&!cache->valid);cursor_free(first);
  test_transparent=0;
  first=cursor_cached_on_main(cache,native,&unchanged);assert(first&&!unchanged&&first->pixels[3]==255);cursor_free(first);
  int calls_before_retry=image_calls;
  assert(!cursor_cached_on_main(cache,native,&unchanged)&&unchanged&&image_calls==calls_before_retry);
 }
 // A hide/reveal entirely between polls can likewise leave a temporary blank
 // image under the new seed, with no observed visible=false sample.
 test_seed++;test_transparent=1;
 first=cursor_cached_on_main(cache,0,&unchanged);assert(first&&first->pixels[3]==0&&!cache->valid);cursor_free(first);
 test_transparent=0;
 first=cursor_cached_on_main(cache,0,&unchanged);assert(first&&!unchanged&&first->pixels[3]==255);cursor_free(first);
 test_seed++;test_frames=2;
 first=cursor_cached_on_main(cache,0,&unchanged);assert(first&&!unchanged);uint8_t snapshot[16*16*4];memcpy(snapshot,first->pixels,sizeof(snapshot));cursor_free(first);
 cache->started=cursor_clock()-.12;
 first=cursor_cached_on_main(cache,0,&unchanged);assert(first&&!unchanged&&cache->slots[0].frame==1&&memcmp(snapshot,first->pixels,sizeof(snapshot)));cursor_free(first);
 // Transparent animation frames are legitimate and still advance from the
 // retained image strip; they must not restart the animation by reacquiring it.
 test_seed++;test_transparent=1;
 first=cursor_cached_on_main(cache,0,&unchanged);assert(first&&first->pixels[3]==0&&cache->valid);cursor_free(first);
 int animation_calls=image_calls;cache->started=cursor_clock()-.12;
 first=cursor_cached_on_main(cache,0,&unchanged);assert(first&&!unchanged&&cache->slots[0].frame==1&&cache->valid&&image_calls==animation_calls);cursor_free(first);
 test_transparent=0;
 // A consumer starting while hidden must not retain a hidden image baseline.
 test_visible=0;cursor_native_cache *hidden_cache=cursor_cache_create();int calls_before=image_calls;
 first=cursor_cached_on_main(hidden_cache,0,&unchanged);assert(first&&!first->width&&!first->height&&image_calls==calls_before);cursor_free(first);
 test_visible=1;
 first=cursor_cached_on_main(hidden_cache,0,&unchanged);assert(first&&!unchanged&&first->pixels[3]==255&&image_calls==calls_before+1);cursor_free(first);
 cursor_cache_destroy(hidden_cache);
 // The OS can remain hidden throughout multiple remote typing/movement cycles.
 // Client recovery must follow input ordering without writing the OS flag.
 test_visible=1;test_frames=1;test_transparent=0;
 cursor_native_cache *input_cache=cursor_cache_create();
 first=cursor_capture_cached_input(input_cache,0,&unchanged,0,0,0);assert(first&&first->has_pixels);cursor_free(first);
 test_visible=0;
 first=cursor_capture_cached_input(input_cache,0,&unchanged,1,0,1);assert(first&&!first->width);cursor_free(first);
 first=cursor_capture_cached_input(input_cache,0,&unchanged,1,2,0);assert(first&&first->width&&first->has_pixels&&first->recovering&&test_visible==0);cursor_free(first);
 int recovery_calls=image_calls;
 for(int i=0;i<100;i++)assert(!cursor_capture_cached_input(input_cache,0,&unchanged,1,2,0)&&unchanged&&image_calls==recovery_calls);
 first=cursor_capture_cached_input(input_cache,0,&unchanged,3,2,1);assert(first&&!first->width);cursor_free(first);
 first=cursor_capture_cached_input(input_cache,0,&unchanged,3,4,0);assert(first&&first->width&&test_visible==0);cursor_free(first);
 // An unrelated hide with no recent keyboard input must stay hidden on motion.
 test_visible=1;first=cursor_capture_cached_input(input_cache,0,&unchanged,3,4,1);assert(!first&&unchanged&&!input_cache->typing_hidden);
 test_visible=0;first=cursor_capture_cached_input(input_cache,0,&unchanged,3,5,1);assert(first&&!first->width);cursor_free(first);
 // Recovery keeps animation timing even while the OS flag stays hidden.
 test_frames=2;test_seed++;
 first=cursor_capture_cached_input(input_cache,0,&unchanged,6,5,1);cursor_free(first);
 first=cursor_capture_cached_input(input_cache,0,&unchanged,6,7,0);assert(first&&first->has_pixels);memcpy(snapshot,first->pixels,sizeof(snapshot));cursor_free(first);
 recovery_calls=image_calls;input_cache->started=cursor_clock()-.12;
 first=cursor_capture_cached_input(input_cache,0,&unchanged,6,7,0);assert(first&&!unchanged&&input_cache->slots[0].frame==1&&memcmp(snapshot,first->pixels,sizeof(snapshot))&&image_calls==recovery_calls);cursor_free(first);
 // A static transparent image during recovery is cached for the Go-side last
 // shape/default-pointer fallback instead of repeatedly reacquired at idle.
 test_frames=1;test_transparent=1;test_seed++;
 first=cursor_capture_cached_input(input_cache,0,&unchanged,8,7,1);cursor_free(first);
 first=cursor_capture_cached_input(input_cache,0,&unchanged,8,9,0);assert(first&&first->recovering&&!first->has_pixels&&input_cache->valid);cursor_free(first);
 recovery_calls=image_calls;
 assert(!cursor_capture_cached_input(input_cache,0,&unchanged,8,9,0)&&unchanged&&image_calls==recovery_calls);
 test_visible=1;test_transparent=0;
 first=cursor_capture_cached_input(input_cache,0,&unchanged,8,9,0);assert(first&&first->has_pixels&&!first->recovering);cursor_free(first);
 cursor_cache_destroy(input_cache);
 // An unreliable private provider must never report an unchanged snapshot.
 test_seed++;test_failure=1;first=cursor_cached_on_main(cache,0,&unchanged);assert(!unchanged&&!cache->valid);cursor_free(first);
 cursor_cache_destroy(cache);CFRelease(hidden_images);CGImageRelease(hidden_image);CGContextRelease(hidden_context);CFRelease(test_images);CGImageRelease(image);CGContextRelease(ctx);CGColorSpaceRelease(space);
 puts("seed cache, visibility, animation frames and failed-provider fallback passed");
 return 0;
}}
