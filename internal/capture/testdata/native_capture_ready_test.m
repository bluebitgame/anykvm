// Native queue notification and non-consuming first-frame wait regression.
#import "../capture_darwin.m"
#include <assert.h>
#include <stdatomic.h>
static _Atomic int calls;
static void ready(uintptr_t context) { assert(context==42); atomic_fetch_add(&calls,1); }
static CMSampleBufferRef make_sample(void) {
 CVPixelBufferRef pixel=NULL; CMVideoFormatDescriptionRef format=NULL;
 CMSampleBufferRef sample=NULL;
 assert(!CVPixelBufferCreate(NULL,16,16,kCVPixelFormatType_32BGRA,NULL,&pixel));
 assert(!CMVideoFormatDescriptionCreateForImageBuffer(NULL,pixel,&format));
 CMSampleTimingInfo timing={CMTimeMake(1,60),kCMTimeZero,kCMTimeInvalid};
 assert(!CMSampleBufferCreateReadyWithImageBuffer(NULL,pixel,format,&timing,&sample));
 CFRelease(format); CFRelease(pixel); return sample;
}
struct waiter { int base, result; dispatch_semaphore_t entered; };
static void *wait_count(void *arg) {
 struct waiter *w=arg; dispatch_semaphore_signal(w->entered);
 w->result=frame_buf_wait_count(w->base,2500); return NULL;
}
int main(void) {
 frame_buf_reset();
 frame_buf_set_ready(ready,42); assert(!atomic_load(&calls));
 int base=frame_buf_count();
 assert(!frame_buf_wait_count(base,1));
 struct waiter w={base,-1,dispatch_semaphore_create(0)}; pthread_t thread;
 assert(!pthread_create(&thread,NULL,wait_count,&w));
 dispatch_semaphore_wait(w.entered,DISPATCH_TIME_FOREVER);
 CMSampleBufferRef sample=make_sample(); frame_buf_store_sample(sample);
 pthread_join(thread,NULL); assert(w.result && atomic_load(&calls)==1);
 // Waiting for startup must not consume or prefetch the sample.
 assert(frame_buf_wait_count(base,2500));
 void *lease=NULL; long long age,pts;
 assert(frame_buf_take_timed(&lease,&age,&pts,0) && lease==sample);
 capture_sample_release(lease);
 assert(!frame_buf_take_timed(&lease,&age,&pts,0));
 frame_buf_set_ready(NULL,0); frame_buf_store_sample(sample);
 frame_buf_set_ready(ready,42); assert(atomic_load(&calls)==2);
 // Latest-frame ownership and replacement are unchanged.
 frame_buf_store_sample(sample); assert(atomic_load(&calls)==3);
 frame_buf_set_ready(NULL,0);
 w.base=frame_buf_count(); w.result=-1;
 assert(!pthread_create(&thread,NULL,wait_count,&w));
 dispatch_semaphore_wait(w.entered,DISPATCH_TIME_FOREVER);
 frame_buf_destroy(); pthread_join(thread,NULL); assert(!w.result);
 frame_buf_store_sample(sample); assert(atomic_load(&calls)==3);
 CFRelease(sample); dispatch_release(w.entered); return 0;
}
