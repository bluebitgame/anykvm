// Exercise both production initialization paths without screen permission or
// hardware encoders, including failures that return a partially created session.
#import <ScreenCaptureKit/ScreenCaptureKit.h>
#import <VideoToolbox/VideoToolbox.h>
#import <AppKit/AppKit.h>
#include <assert.h>
#include <string.h>

static OSStatus createStatus, retryStatus, propertyStatus;
static int creates, invalidations, lowLatencyProperties, realtimeProperties, reorderProperties;
static BOOL expectLowLatency, expectHEVC, expectFullRange, partialSession;

static OSStatus test_create(CFAllocatorRef allocator, int32_t width, int32_t height,
    CMVideoCodecType codec, CFDictionaryRef spec, CFDictionaryRef attrs,
    CFAllocatorRef compressedAllocator, VTCompressionOutputCallback callback, void *context,
    VTCompressionSessionRef *session) {
    assert(creates < 2);
    if (creates == 1) {
        assert(createStatus == kVTParameterErr && expectLowLatency && !expectHEVC);
        // A partially returned session must be disposed before retrying.
        assert(invalidations == (partialSession ? 1 : 0));
        assert(*session == NULL);
    }
    assert(width == 1206 && height == 2622);
    assert(codec == (expectHEVC ? kCMVideoCodecType_HEVC : kCMVideoCodecType_H264));
    assert(CFDictionaryGetValue(spec,
        kVTVideoEncoderSpecification_RequireHardwareAcceleratedVideoEncoder) == kCFBooleanTrue);
    CFTypeRef low = CFDictionaryGetValue(spec,
        kVTVideoEncoderSpecification_EnableLowLatencyRateControl);
    BOOL actualLowLatency = expectLowLatency && !expectHEVC && creates == 0;
    assert((low == kCFBooleanTrue) == actualLowLatency);
    if (!actualLowLatency)
        assert(low == NULL); // Omit LLRC rather than setting it to false.
    int32_t format = 0;
    assert(CFNumberGetValue(CFDictionaryGetValue(attrs, kCVPixelBufferPixelFormatTypeKey),
                           kCFNumberSInt32Type, &format));
    assert(format == (expectFullRange ? kCVPixelFormatType_420YpCbCr8BiPlanarFullRange
                                    : kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange));
    assert(CFDictionaryContainsKey(attrs, kCVPixelBufferIOSurfacePropertiesKey));
    OSStatus status = creates++ == 0 ? createStatus : retryStatus;
    *session = !status || partialSession
        ? (VTCompressionSessionRef)CFDictionaryCreateMutable(NULL, 0, NULL, NULL) : NULL;
    return status;
}

static OSStatus test_property(VTSessionRef session, CFStringRef key, CFTypeRef value) {
    if (CFEqual(key, kVTCompressionPropertyKey_BaseLayerFrameRateFraction) ||
        CFEqual(key, kVTCompressionPropertyKey_EnableLTR)) {
        // A successful retry is a regular RC session: no LLRC-only properties.
        assert(creates == 1 && expectLowLatency && !expectHEVC);
        lowLatencyProperties++;
    }
    if (CFEqual(key, kVTCompressionPropertyKey_RealTime)) {
        assert(value == kCFBooleanTrue);
        realtimeProperties++;
    }
    if (CFEqual(key, kVTCompressionPropertyKey_AllowFrameReordering)) {
        assert(value == kCFBooleanFalse);
        reorderProperties++;
    }
    return propertyStatus;
}

static OSStatus test_properties(VTSessionRef session, CFDictionaryRef properties) {
    assert(CFDictionaryGetValue(properties, kVTCompressionPropertyKey_RealTime) == kCFBooleanTrue);
    assert(CFDictionaryGetValue(properties, kVTCompressionPropertyKey_AllowFrameReordering) == kCFBooleanFalse);
    realtimeProperties++;
    reorderProperties++;
    return propertyStatus;
}
static OSStatus test_prepare(VTCompressionSessionRef session) { return noErr; }
static OSStatus test_complete(VTCompressionSessionRef session, CMTime until) { return noErr; }
static void test_invalidate(VTCompressionSessionRef session) { invalidations++; }

#define VTCompressionSessionCreate test_create
#define VTSessionSetProperty test_property
#define VTSessionSetProperties test_properties
#define VTCompressionSessionPrepareToEncodeFrames test_prepare
#define VTCompressionSessionCompleteFrames test_complete
#define VTCompressionSessionInvalidate test_invalidate
#import "../screen_darwin.m"
#import "../../videoenc/native_darwin.m"

static void exercise(BOOL screen, BOOL hevc, BOOL lowLatency, BOOL fullRange,
                     OSStatus firstStatus, OSStatus secondStatus, OSStatus configuration) {
    creates = invalidations = lowLatencyProperties = realtimeProperties = reorderProperties = 0;
    expectLowLatency = lowLatency;
    expectHEVC = hevc;
    expectFullRange = fullRange;
    createStatus = firstStatus;
    retryStatus = secondStatus;
    propertyStatus = configuration;
    BOOL retry = firstStatus == kVTParameterErr && lowLatency && !hevc;
    OSStatus status = retry ? secondStatus : firstStatus;
    BOOL actualLowLatency = lowLatency && !hevc && !retry;
    BOOL success = !status && !configuration;
    bk_vt_creation_info creation = {0};
    if (screen) {
        BKScreen *s = [BKScreen new];
        s->width = 1206;
        s->height = 2622;
        s->fps = 60;
        s->codec = hevc ? 2 : 1;
        s->rdpFullRange = fullRange;
        s->disableLowLatency = !lowLatency;
        NSString *message = nil;
        bk_prepare_encoder(s, 2000, &message);
        creation = s->encoderCreation;
        assert((message == nil) == success);
        assert(s->disableLowLatency == !lowLatency);
        if (status)
            assert(([message containsString:[NSString stringWithFormat:@"%d", (int)status]]));
        [s shutdown];
        [s release];
    } else {
        char error[512] = {0};
        bk_encoder *e = bk_encoder_open("videotoolbox", "", 1206, 2622, 60, 1,
            2000, hevc, !lowLatency, 0, &creation, error, sizeof(error));
        assert((e != NULL) == success);
        if (status) {
            char statusText[32];
            snprintf(statusText, sizeof(statusText), "%d", (int)status);
            assert(strstr(error, statusText));
        }
        if (e)
            bk_encoder_close(e);
    }
    assert(creates == (retry ? 2 : 1));
    int expectedInvalidations = (partialSession || !status ? 1 : 0) + (retry && partialSession ? 1 : 0);
    assert(invalidations == expectedInvalidations);
    assert(creation.low_latency == actualLowLatency);
    assert(strstr(creation.diagnostics, "size=1206x2622"));
    assert(strstr(creation.diagnostics, fullRange ? "pixfmt=420f(0x34323066)"
                                                : "pixfmt=420v(0x34323076)"));
    assert(strstr(creation.diagnostics, hevc ? "codec=hevc" : "codec=h264"));
    assert(strstr(creation.diagnostics, actualLowLatency ? "lowdelay=true" : "lowdelay=false"));
    assert((strstr(creation.diagnostics, "retrying without low-latency rate control") != NULL) == retry);
    assert((strstr(creation.diagnostics, "Settings > General > Encoder") != NULL) == retry);
    assert((strstr(creation.diagnostics, "low_latency_encoding: false") != NULL) == retry);
    if (retry) {
        const char *first = strstr(creation.diagnostics, "lowdelay=true status=-12902");
        const char *second = strstr(creation.diagnostics, "lowdelay=false status=");
        assert(first && second && first < second);
    }
    char statusText[32];
    snprintf(statusText, sizeof(statusText), "status=%d", (int)status);
    assert(strstr(creation.diagnostics, statusText));
    assert(!strchr(creation.diagnostics, '\n'));
    assert((lowLatencyProperties > 0) == (success && actualLowLatency));
    if (success)
        assert(realtimeProperties == 1 && reorderProperties == 1);
}

int main(void) { @autoreleasepool {
    for (int partial = 0; partial < 2; partial++) {
        partialSession = partial;
        for (int screen = 0; screen < 2; screen++) {
            for (int full = 0; full <= screen; full++) {
                exercise(screen, NO, YES, full, noErr, noErr, noErr);
                exercise(screen, NO, YES, full, kVTParameterErr, noErr, noErr);
                exercise(screen, NO, YES, full, kVTParameterErr, kVTParameterErr, noErr);
                exercise(screen, NO, YES, full, kVTParameterErr, kVTCouldNotFindVideoEncoderErr, noErr);
                exercise(screen, NO, YES, full, kVTCouldNotFindVideoEncoderErr, noErr, noErr);
                exercise(screen, NO, YES, full, kVTInvalidSessionErr, noErr, noErr);
                exercise(screen, NO, YES, full, kVTVideoEncoderNotAvailableNowErr, noErr, noErr);
                exercise(screen, NO, NO, full, kVTParameterErr, noErr, noErr);
                exercise(screen, NO, NO, full, noErr, noErr, noErr);
                // Property errors after creation do not trigger a create retry.
                exercise(screen, NO, YES, full, noErr, noErr, kVTParameterErr);
                exercise(screen, NO, YES, full, kVTParameterErr, noErr, kVTParameterErr);
            }
            exercise(screen, YES, YES, NO, kVTParameterErr, noErr, noErr);
            exercise(screen, YES, YES, NO, noErr, noErr, noErr);
        }
    }
    puts("VideoToolbox creation: both paths retry only H.264 LLRC -12902 once; actual-mode properties, cleanup and diagnostics passed");
} return 0; }
