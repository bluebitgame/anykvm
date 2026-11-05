#import <Foundation/Foundation.h>
#import <VideoToolbox/VideoToolbox.h>
#include <assert.h>

static OSStatus fake_encode(VTCompressionSessionRef, CVImageBufferRef, CMTime, CMTime, CFDictionaryRef, void *, VTEncodeInfoFlags *);
static OSStatus fake_complete(VTCompressionSessionRef, CMTime);
#define VTCompressionSessionEncodeFrame fake_encode
#define VTCompressionSessionCompleteFrames fake_complete
#import "../native_darwin.m"
#undef VTCompressionSessionEncodeFrame
#undef VTCompressionSessionCompleteFrames

static bk_encoder *active;
static void *sourceID;
static int mode, completions;
static OSStatus fake_encode(VTCompressionSessionRef session, CVImageBufferRef pixel, CMTime pts, CMTime duration, CFDictionaryRef props, void *source, VTEncodeInfoFlags *flags) {
    sourceID = source;
    if (mode == 2) return -42;
    if (mode == 0 || mode == 3)
        encoded(active, source, mode == 3 ? -43 : noErr, kVTEncodeInfo_FrameDropped, NULL);
    return noErr;
}
static OSStatus fake_complete(VTCompressionSessionRef session, CMTime pts) {
    completions++;
    encoded(active, sourceID, noErr, kVTEncodeInfo_FrameDropped, NULL);
    return noErr;
}
int main(void) { @autoreleasepool {
    CVPixelBufferRef pixel = NULL;
    assert(CVPixelBufferCreate(NULL, 16, 16, kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange, NULL, &pixel) == noErr);
    for (mode = 0; mode < 4; mode++) {
        active = calloc(1, sizeof(*active));
        active->hevc = active->limit = 1;
        active->w = active->h = 16;
        active->pixelFormat = kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange;
        active->fps_num = 60; active->fps_den = 1;
        active->lock = [NSLock new];
        active->output = [NSMutableArray new];
        active->pixels = [NSMutableDictionary new];
        active->worker = dispatch_queue_create("test.hevc", DISPATCH_QUEUE_SERIAL);
        completions = 0;
        char error[512] = {0};
        assert(bk_encoder_submit_pixel(active, pixel, 1, 1, error, sizeof(error)) == 1);
        int result = bk_encoder_flush(active, error, sizeof(error)); // joins actual production worker
        assert(result == (mode >= 2 ? -1 : 0));
        assert(completions == (mode == 1 ? 1 : 0));
        assert(active->inFlight == 0 && active->pixels.count == 0 && !active->busy);
        if (mode < 2) {
            void *lease = NULL; const uint8_t *data = NULL; size_t size = 0; uint64_t id = 0; int dropped = 0;
            assert(bk_encoder_receive(active, &lease, &data, &size, &id, &dropped, error, sizeof(error)) == 1);
            assert(id == 1 && dropped);
            bk_encoder_packet_release(lease);
            assert(bk_encoder_ready(active, error, sizeof(error)) == 1);
        }
        bk_encoder_close(active);
    }
    CVPixelBufferRelease(pixel);
    puts("HEVC completed callback, retained-frame fallback, submit error and callback error verified");
} }
