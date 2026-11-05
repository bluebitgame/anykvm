#import <AppKit/AppKit.h>
#import <ApplicationServices/ApplicationServices.h>
#import "cursor_darwin.h"
#include "mainloop_darwin.h"
#include <stdlib.h>
#include <string.h>
#include <math.h>
#include <dlfcn.h>
#include <time.h>

int cursor_available(void) {
    __block int available = 0;
    void (^read)(void) = ^{
        @autoreleasepool {
            if ([NSApplication sharedApplication] == nil) return;
            [NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
            available = 1;
        }
    };
    if (bk_mainloop_active() && ![NSThread isMainThread]) dispatch_sync(dispatch_get_main_queue(), read);
    else read();
    return available;
}

// Rasterization is independent of the live cursor and display queries so that
// Retina dimensions, pixels and hotspots can be verified with synthetic images.
static cursor_result_t *rasterize_cursor(NSImage *img, NSPoint hotspot, int native,
    double scaleX, double scaleY, int sourceWidth, int sourceHeight) {
    NSSize size = [img size];
    int w = native ? (int)lround(size.width * scaleX) : (int)size.width;
    int h = native ? (int)lround(size.height * scaleY) : (int)size.height;
    if (w <= 0 || h <= 0 || w > 256 || h > 256) {
        return NULL;
    }

    size_t bpr = w * 4;
    uint8_t *bgra = (uint8_t *)calloc(1, w * h * 4);
    if (!bgra) return NULL;

    CGColorSpaceRef cs = CGColorSpaceCreateDeviceRGB();
    CGContextRef ctx = CGBitmapContextCreate(bgra, w, h, 8, bpr,
        cs, kCGImageAlphaPremultipliedFirst | kCGBitmapByteOrder32Little);
    CGColorSpaceRelease(cs);
    if (!ctx) { free(bgra); return NULL; }
    if (native) CGContextScaleCTM(ctx, (double)w / size.width, (double)h / size.height);

    NSGraphicsContext *nsCtx = [NSGraphicsContext graphicsContextWithCGContext:ctx flipped:NO];
    [NSGraphicsContext saveGraphicsState];
    [NSGraphicsContext setCurrentContext:nsCtx];
    [img drawAtPoint:NSZeroPoint
            fromRect:NSMakeRect(0, 0, size.width, size.height)
           operation:NSCompositingOperationSourceOver
            fraction:1.0];
    [NSGraphicsContext restoreGraphicsState];
    CGContextRelease(ctx);

    cursor_result_t *cr = (cursor_result_t *)malloc(sizeof(cursor_result_t));
    if (!cr) { free(bgra); return NULL; }
    cr->versioned = 0;
    cr->recovering = 0;
    cr->has_pixels = 0;
    for (size_t i=3;i<(size_t)w*h*4;i+=4) if (bgra[i]) {cr->has_pixels=1;break;}
    cr->pixels = bgra;
    cr->width  = w;
    cr->height = h;
    cr->hot_x  = native ? (int)lround(hotspot.x * w / size.width) : (int)hotspot.x;
    cr->hot_y  = native ? (int)lround(hotspot.y * h / size.height) : (int)hotspot.y;
    cr->source_width = sourceWidth;
    cr->source_height = sourceHeight;
    return cr;
}

static cursor_result_t *capture_cursor_image(int native) {
    @autoreleasepool {
    NSCursor *cur = [NSCursor currentSystemCursor];
    if (!cur) {
        return NULL;
    }

    NSImage *img = [cur image];
    if (!img) {
        return NULL;
    }

    NSPoint hotspot = [cur hotSpot];
    double scaleX = 1, scaleY = 1;
    int sourceWidth = 0, sourceHeight = 0;
    if (native) {
        // Quartz locations and mode width/height are logical points. The mode's
        // pixel dimensions include Retina backing scale, even in scaled modes.
        CGDirectDisplayID display = CGMainDisplayID();
        CGEventRef event = CGEventCreate(NULL);
        if (event) {
            uint32_t count = 0;
            CGGetDisplaysWithPoint(CGEventGetLocation(event), 1, &display, &count);
            if (!count) display = CGMainDisplayID();
            CFRelease(event);
        }
        CGDisplayModeRef mode = CGDisplayCopyDisplayMode(display);
        if (mode) {
            sourceWidth = (int)CGDisplayModeGetPixelWidth(mode);
            sourceHeight = (int)CGDisplayModeGetPixelHeight(mode);
            size_t pointsW = CGDisplayModeGetWidth(mode), pointsH = CGDisplayModeGetHeight(mode);
            if (pointsW && pointsH) {
                scaleX = (double)sourceWidth / pointsW;
                scaleY = (double)sourceHeight / pointsH;
            }
            CGDisplayModeRelease(mode);
        }
    }
    return rasterize_cursor(img, hotspot, native, scaleX, scaleY, sourceWidth, sourceHeight);
    }
}

static cursor_result_t *capture_on_main(int native) {
    __block cursor_result_t *result = NULL;
    void (^read)(void) = ^{ result = capture_cursor_image(native); };
    if (bk_mainloop_active() && ![NSThread isMainThread]) dispatch_sync(dispatch_get_main_queue(), read);
    else read();
    return result;
}

cursor_result_t *cursor_capture(void) { return capture_on_main(0); }
cursor_result_t *cursor_capture_native(void) { return capture_on_main(1); }

void cursor_free(cursor_result_t *cr) {
    if (cr) {
        free(cr->pixels);
        free(cr);
    }
}

// Resolve optional private interfaces once; missing/failed metadata keeps the
// original image acquisition path. The framework handle lives for the process.
typedef int (*cursor_seed_fn)(void);
typedef int (*cursor_connection_fn)(void);
typedef int (*cursor_images_fn)(int,const char *,CGSize *,CGPoint *,NSUInteger *,CGFloat *,CFArrayRef *);
typedef bool (*cursor_visible_fn)(void);
static cursor_seed_fn cursor_seed;
static cursor_connection_fn cursor_connection;
static cursor_images_fn cursor_images;
static cursor_visible_fn cursor_visible;
static dispatch_once_t cursor_symbols_once;
static void cursor_symbols(void) {
 dispatch_once(&cursor_symbols_once, ^{
  void *lib=dlopen("/System/Library/PrivateFrameworks/SkyLight.framework/SkyLight",RTLD_LAZY|RTLD_LOCAL);
  if(!lib)return;
  cursor_seed=dlsym(lib,"SLSCurrentCursorSeed");
  cursor_connection=dlsym(lib,"SLSMainConnectionID");
  cursor_images=dlsym(lib,"SLSCopyRegisteredCursorImages");
  cursor_visible=dlsym(lib,"SLCursorIsVisible");
 });
}
typedef struct {
 uint64_t generation;
 NSUInteger frame;
 int valid,visible,sw,sh;
 double sx,sy;
 CGDirectDisplayID display;
} cursor_cache_slot;
typedef struct {
 int valid,seed,visible,system_visible,typing_hidden,recent_keyboard,blank_static;
 uint64_t keyboard,motion,typing_keyboard;
 uint64_t generation;
 CFArrayRef images;
 CGSize size;CGPoint hot;
 NSUInteger frames;
 CGFloat duration;
 double started;
 cursor_cache_slot slots[2];
} cursor_native_cache;
static double cursor_clock(void) {struct timespec t;clock_gettime(CLOCK_MONOTONIC,&t);return t.tv_sec+t.tv_nsec*1e-9;}
void *cursor_cache_create(void) {return calloc(1,sizeof(cursor_native_cache));}
void cursor_cache_destroy(void *value) {
 cursor_native_cache *c=value;if(!c)return;
 if(c->images)CFRelease(c->images);free(c);
}
static cursor_result_t *cursor_cache_fallback(int native,int recovering) {
 cursor_result_t *result=capture_cursor_image(native);
 if(!result&&recovering)result=calloc(1,sizeof(*result));
 if(result)result->recovering=recovering;
 return result;
}
static cursor_result_t *cursor_cached_on_main(cursor_native_cache *c,int native,int *unchanged) {
 *unchanged=0;cursor_symbols();
 if(!c||!cursor_seed||!cursor_connection||!cursor_images)return capture_cursor_image(native);
 int seed=cursor_seed(),system_visible=cursor_visible?cursor_visible():1;
 // Synthetic motion does not always clear the application's physical-cursor
 // hide. Keep the remote pointer's typing/movement cycle independent without
 // changing that application's hide count. Unrelated hides retain OS behavior.
 if(system_visible)c->typing_hidden=0;
 else if(c->keyboard&&c->recent_keyboard&&c->keyboard!=c->typing_keyboard)c->typing_hidden=1;
 if(c->typing_hidden)c->typing_keyboard=c->keyboard;
 int recovering=!system_visible&&c->typing_hidden&&c->motion>c->keyboard;
 int visible=system_visible||recovering;
 // Keep the real image, hotspot and animation clock while sending a hidden
 // pointer. Only an ambiguous blank snapshot needs refreshing on OS recovery.
 if(c->images&&system_visible&&!c->system_visible&&c->blank_static)c->valid=0;
 c->visible=visible;
 c->system_visible=system_visible;
 if(visible&&(!c->valid||c->seed!=seed)) {
  CFArrayRef images=NULL;CGSize size={0};CGPoint hot={0};NSUInteger frames=0;CGFloat duration=0;
  int status=cursor_images(cursor_connection(),"com.apple.coregraphics.GlobalCurrent",&size,&hot,&frames,&duration,&images);
  if(status||!images||!CFArrayGetCount(images)||frames<1||frames>4096||!isfinite(duration)||(frames>1&&duration<=0)||
     !isfinite(size.width)||!isfinite(size.height)||size.width<=0||size.height<=0||size.width>256||size.height>256) {
   if(images)CFRelease(images);c->valid=0;return cursor_cache_fallback(native,recovering);
  }
  if(c->images)CFRelease(c->images);
  c->images=images;c->size=size;c->hot=hot;c->frames=frames;c->duration=duration;
  c->seed=seed;c->generation++;c->started=cursor_clock();c->valid=cursor_seed()==seed;
 }
 // Geometry and visibility are independent of the image registration seed.
 double sx=1,sy=1;int sw=0,sh=0;CGDirectDisplayID display=0;
 if(native) {
  display=CGMainDisplayID();CGEventRef event=CGEventCreate(NULL);
  if(event){uint32_t count=0;CGGetDisplaysWithPoint(CGEventGetLocation(event),1,&display,&count);if(!count)display=CGMainDisplayID();CFRelease(event);}
  CGDisplayModeRef mode=CGDisplayCopyDisplayMode(display);
  if(!mode){c->valid=0;return cursor_cache_fallback(native,recovering);}
  sw=(int)CGDisplayModeGetPixelWidth(mode);sh=(int)CGDisplayModeGetPixelHeight(mode);
  size_t pw=CGDisplayModeGetWidth(mode),ph=CGDisplayModeGetHeight(mode);
  if(pw&&ph){sx=(double)sw/pw;sy=(double)sh/ph;}CGDisplayModeRelease(mode);
 }
 NSUInteger frame=visible&&c->frames>1?(NSUInteger)fmod(floor(MAX(0,cursor_clock()-c->started)/c->duration),(double)c->frames):0;
 cursor_cache_slot next={c->generation,frame,1,visible,sw,sh,sx,sy,display};
 cursor_cache_slot *old=&c->slots[native!=0];
 if((!visible||c->valid)&&old->valid&&old->generation==next.generation&&old->frame==frame&&old->visible==visible&&
    old->sw==sw&&old->sh==sh&&old->sx==sx&&old->sy==sy&&old->display==display){*unchanged=1;return NULL;}
 cursor_result_t *result=NULL;
 if(!visible) {
  result=calloc(1,sizeof(*result));
  if(result){result->source_width=sw;result->source_height=sh;}
 } else {
  NSImage *image=[[[NSImage alloc] initWithSize:c->size] autorelease];
  for(CFIndex i=0;i<CFArrayGetCount(c->images);i++) {
   CGImageRef source=(CGImageRef)CFArrayGetValueAtIndex(c->images,i);
   if(!source||CFGetTypeID(source)!=CGImageGetTypeID()||CGImageGetHeight(source)%c->frames){c->valid=0;return cursor_cache_fallback(native,recovering);}
   size_t height=CGImageGetHeight(source)/c->frames;
   CGImageRef selected=CGImageCreateWithImageInRect(source,CGRectMake(0,frame*height,CGImageGetWidth(source),height));
   if(!selected){c->valid=0;return cursor_cache_fallback(native,recovering);}
   NSBitmapImageRep *rep=[[[NSBitmapImageRep alloc] initWithCGImage:selected] autorelease];
   [image addRepresentation:rep];CGImageRelease(selected);
  }
  result=rasterize_cursor(image,c->hot,native,sx,sy,sw,sh);
 }
 if(!result&&recovering)result=calloc(1,sizeof(*result));
 if(result) {
  // Visibility and registered images can settle in different polls. A static
  // transparent image cannot prove that a reveal has completed, even when the
  // seed is stable. Retry that ambiguous snapshot; normal opaque cursors keep
  // the seed-only fast path, and transparent animation frames keep their clock.
  if(system_visible&&c->frames==1) {
   if(!result->has_pixels)c->valid=0;
  }
  if(visible)c->blank_static=c->frames==1&&!result->has_pixels;
  result->recovering=recovering&&c->frames==1;
  result->versioned=1;*old=next;
 }
 if(cursor_seed()!=seed||(cursor_visible&&cursor_visible()!=system_visible))c->valid=0;
 return result;
}
cursor_result_t *cursor_capture_cached(void *cache,int native,int *unchanged) {
 __block cursor_result_t *result=NULL;
 void (^read)(void)=^{@autoreleasepool{result=cursor_cached_on_main(cache,native,unchanged);}};
 if(bk_mainloop_active()&&![NSThread isMainThread])dispatch_sync(dispatch_get_main_queue(),read);else read();
 return result;
}
cursor_result_t *cursor_capture_cached_input(void *cache,int native,int *unchanged,
 uint64_t keyboard,uint64_t motion,int recent_keyboard) {
 cursor_native_cache *c=cache;
 if(c){c->keyboard=keyboard;c->motion=motion;c->recent_keyboard=recent_keyboard;}
 return cursor_capture_cached(cache,native,unchanged);
}
