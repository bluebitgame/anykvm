// Exercise the real capture lease and Metal import without recording a screen.
#include "../screen_darwin.m"
#include "../../gpuconv/progressive_darwin.m"
#include <assert.h>

int main(int argc, char **argv) { @autoreleasepool {
    assert(argc == 3);
    CVPixelBufferRef pixel = NULL;
    NSDictionary *attrs = @{(id)kCVPixelBufferIOSurfacePropertiesKey: @{},
        (id)kCVPixelBufferMetalCompatibilityKey: @YES};
    assert(!CVPixelBufferCreate(NULL, 64, 64, kCVPixelFormatType_32BGRA,
        (CFDictionaryRef)attrs, &pixel));
    CVPixelBufferLockBaseAddress(pixel, 0);
    memset(CVPixelBufferGetBaseAddress(pixel), 128, CVPixelBufferGetDataSize(pixel));
    CVPixelBufferUnlockBaseAddress(pixel, 0);
    CMVideoFormatDescriptionRef format = NULL;
    assert(!CMVideoFormatDescriptionCreateForImageBuffer(NULL, pixel, &format));
    CMSampleTimingInfo timing = {kCMTimeInvalid, CMClockGetTime(CMClockGetHostTimeClock()), kCMTimeInvalid};
    CMSampleBufferRef sample = NULL;
    assert(!CMSampleBufferCreateReadyWithImageBuffer(NULL, pixel, format, &timing, &sample));
    NSMutableDictionary *attachment = (id)CFArrayGetValueAtIndex(CMSampleBufferGetSampleAttachmentsArray(sample, true), 0);
    attachment[SCStreamFrameInfoStatus] = @(SCFrameStatusComplete);
    BKScreen *s = [[BKScreen alloc] init];
    s->width = s->sourceWidth = 64; s->height = s->sourceHeight = 64;
    [s stream:nil didOutputSampleBuffer:sample ofType:SCStreamOutputTypeScreen];
    assert(s->frames.count == 1);
    void *lease = NULL, *data = NULL, *borrowed = NULL;
    int size, w, h, sw, sh; long long age; char error[4096] = {0};
    assert(bk_screen_take_geometry(s, &lease, &data, &borrowed, &size, &w, &h,
        &sw, &sh, NULL, &age, error, sizeof(error)) == 1);
    assert(lease && borrowed == pixel && !data && size == 64*64*4);
    CFRelease(sample); CFRelease(format); CVPixelBufferRelease(pixel);
    [s shutdown]; [s release];
    // Only the detached frame lease now owns this IOSurface. A capture reopen
    // or shutdown must not invalidate a frame already handed to the encoder.
    NSData *shader = [NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[1]]];
    bk_metal_progressive *encoder = bk_metal_progressive_new(shader.bytes, shader.length, error, sizeof(error));
    assert(encoder);
    shader = [NSData dataWithContentsOfFile:[NSString stringWithUTF8String:argv[2]]];
    assert(!bk_metal_progressive_surface_init(encoder, shader.bytes, shader.length, error, sizeof(error)));
    uint32_t p[12] = {64, 64, 256, 0, 64, 64, 0, 0, 64, 64, 0, 0}, flags[1];
    int reset = 0;
    assert(!bk_metal_progressive_surface_prepare(encoder, (uintptr_t)borrowed, p, 12, flags, &reset, error, sizeof(error)));
    assert(reset && flags[0] == 1);
    uint32_t meta[16] = {1, 0, 6, 0x100, 1, 1, 256, 64}, lengths[48];
    uint8_t dummy[4] = {0}, *output = NULL; size_t bytes = 0;
    assert(!bk_metal_progressive_run(encoder, dummy, 4, meta, &output, &bytes, lengths, error, sizeof(error)));
    assert(output && bytes); free(output);
    assert(!bk_metal_progressive_surface_commit(encoder, error, sizeof(error)));
    assert(!bk_metal_progressive_surface_prepare(encoder, (uintptr_t)borrowed, p, 12, flags, &reset, error, sizeof(error)));
    assert(!reset && !flags[0]);
    bk_screen_release(lease);
    // Refinement uses cached coefficients after the original frame is released.
    meta[4] = 2; meta[6] = meta[7] = 0;
    for (meta[3] = 0x101; meta[3] <= 0x102; meta[3]++) {
        assert(!bk_metal_progressive_run(encoder, dummy, 4, meta, &output, &bytes, lengths, error, sizeof(error)));
        assert(output && bytes); free(output);
    }
    bk_metal_progressive_free(encoder);
    puts("capture lease survives shutdown; Metal imports IOSurface and refines after frame release");
} return 0; }
