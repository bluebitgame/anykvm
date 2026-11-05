// Startup scheduling and cleanup only. Enumeration, display geometry and VT
// creation are mocked; this never opens a capture stream or hardware encoder.
#import <ScreenCaptureKit/ScreenCaptureKit.h>
#import <VideoToolbox/VideoToolbox.h>
#import <AppKit/AppKit.h>
#include <assert.h>
#include <string.h>

@interface FixtureContent : NSObject
@property(readonly) NSArray *displays;
+ (void)getShareableContentExcludingDesktopWindows:(BOOL)exclude
    onScreenWindowsOnly:(BOOL)onScreen
    completionHandler:(void (^)(FixtureContent *, NSError *))completion;
@end

static void (^pendingEnumeration)(FixtureContent *, NSError *);
static int queries, creates, prepares, invalidations, modeReads;
static BOOL deferredEnumeration, enumerationError;
static OSStatus creationError;

static void finish_enumeration(void) {
    assert(pendingEnumeration);
    NSError *error = enumerationError ? [NSError errorWithDomain:@"fixture" code:1
        userInfo:@{NSLocalizedDescriptionKey: @"mock enumeration failure"}] : nil;
    pendingEnumeration([[[FixtureContent alloc] init] autorelease], error);
    [pendingEnumeration release]; pendingEnumeration = nil;
}

@implementation FixtureContent
- (NSArray *)displays { return @[]; }
+ (void)getShareableContentExcludingDesktopWindows:(BOOL)exclude
    onScreenWindowsOnly:(BOOL)onScreen
    completionHandler:(void (^)(FixtureContent *, NSError *))completion {
    assert(exclude && onScreen && !pendingEnumeration);
    queries++;
    pendingEnumeration = [completion copy];
    if (!deferredEnumeration) finish_enumeration();
}
@end

static CGDisplayModeRef fixture_mode(CGDirectDisplayID id) {
    assert(id == 99); modeReads++;
    return (CGDisplayModeRef)CFDictionaryCreateMutable(NULL, 0, NULL, NULL);
}
static size_t fixture_width(CGDisplayModeRef mode) { assert(mode); return 2560; }
static size_t fixture_height(CGDisplayModeRef mode) { assert(mode); return 1369; }
static OSStatus fixture_create(CFAllocatorRef allocator, int32_t width, int32_t height,
    CMVideoCodecType codec, CFDictionaryRef spec, CFDictionaryRef attrs,
    CFAllocatorRef compressedAllocator, VTCompressionOutputCallback callback, void *context,
    VTCompressionSessionRef *session) {
    (void)allocator; (void)spec; (void)attrs; (void)compressedAllocator; (void)callback; (void)context;
    assert(queries == 1 && modeReads == 1 && width == 2560 && height == 1370);
    assert(codec == kCMVideoCodecType_H264);
    creates++;
    // Enumeration is not allowed to finish until encoder initialization starts.
    // Waiting for enumeration first would timeout instead of passing this test.
    if (deferredEnumeration) {
        assert(pendingEnumeration);
        finish_enumeration();
    }
    *session = creationError ? NULL :
        (VTCompressionSessionRef)CFDictionaryCreateMutable(NULL, 0, NULL, NULL);
    return creationError;
}
static OSStatus fixture_property(VTSessionRef session, CFStringRef key, CFTypeRef value) {
    (void)key; (void)value; assert(session); return noErr;
}
static OSStatus fixture_prepare(VTCompressionSessionRef session) {
    assert(session); prepares++; return noErr;
}
static void fixture_invalidate(VTCompressionSessionRef session) { assert(session); invalidations++; }

#define SCShareableContent FixtureContent
#define CGDisplayCopyDisplayMode fixture_mode
#define CGDisplayModeGetPixelWidth fixture_width
#define CGDisplayModeGetPixelHeight fixture_height
#define VTCompressionSessionCreate fixture_create
#define VTSessionSetProperty fixture_property
#define VTCompressionSessionPrepareToEncodeFrames fixture_prepare
#define VTCompressionSessionInvalidate fixture_invalidate
#include "../screen_darwin.m"

static void exercise(BOOL virtual, int codec, BOOL deferred, BOOL failEnumeration, OSStatus failCreation) {
    queries = creates = prepares = invalidations = modeReads = 0;
    deferredEnumeration = deferred; enumerationError = failEnumeration; creationError = failCreation;
    char error[512] = {0};
    bk_vt_creation_info creation;
    bk_screen_startup_info startup;
    void *screen = bk_screen_open(0, 99, 640, 480, 60, codec, 10000, 0, 0, 1, 0, 2,
        0, 0, 0, virtual, 0, 0, 0, &creation, &startup, NULL, NULL, error, sizeof(error));
    assert(!screen && queries == 1 && !pendingEnumeration);
    assert(startup.enumeration_ms >= 0 && startup.prepare_ms >= 0 && startup.stream_ms == 0);
    if (failEnumeration) assert(strstr(error, "mock enumeration failure"));
    else if (failCreation) assert(strstr(error, "hardware VideoToolbox creation failed"));
    else assert(strstr(error, "display index is unavailable"));
    int expectedCreates = virtual && codec == 1;
    assert(creates == expectedCreates);
    assert(prepares == (expectedCreates && !failCreation));
    assert(invalidations == prepares); // Including enumeration/missing-display failures.
    assert(modeReads == virtual);
}

int main(void) { @autoreleasepool {
    exercise(YES, 1, YES, YES, noErr);
    exercise(YES, 1, YES, NO, kVTVideoEncoderNotAvailableNowErr);
    exercise(YES, 1, NO, NO, noErr);
    exercise(YES, 0, NO, NO, noErr);
    exercise(NO, 1, NO, YES, noErr);
    puts("virtual startup overlaps enumeration and encoder preparation; all failure paths release prepared encoders");
} return 0; }
