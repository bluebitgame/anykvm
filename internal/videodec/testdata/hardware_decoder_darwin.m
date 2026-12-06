#import <Foundation/Foundation.h>
#import <VideoToolbox/VideoToolbox.h>
#include <assert.h>
#include <stdio.h>

static int mode, creates, properties, invalidates;
static OSStatus fixture_format(CFAllocatorRef allocator, size_t count, const uint8_t *const *sets,
                              const size_t *sizes, int length, CMFormatDescriptionRef *out) {
    (void)allocator; (void)count; (void)sets; (void)sizes; (void)length;
    *out = (CMFormatDescriptionRef)CFRetain(CFSTR("fixture format")); return noErr;
}
static OSStatus fixture_create(CFAllocatorRef allocator, CMVideoFormatDescriptionRef format,
                               CFDictionaryRef specification, CFDictionaryRef attributes,
                               const VTDecompressionOutputCallbackRecord *callback, VTDecompressionSessionRef *out) {
    (void)allocator; (void)format; (void)attributes; (void)callback;
    creates++;
    assert(specification && CFEqual(CFDictionaryGetValue(specification,
        kVTVideoDecoderSpecification_RequireHardwareAcceleratedVideoDecoder), kCFBooleanTrue));
    if (mode == 1) return kVTCouldNotFindVideoDecoderErr;
    *out = (VTDecompressionSessionRef)CFRetain(CFSTR("fixture session")); return noErr;
}
static OSStatus fixture_property(VTSessionRef session, CFStringRef key, CFAllocatorRef allocator, CFTypeRef *out) {
    (void)session; (void)allocator; properties++;
    assert(CFEqual(key, kVTDecompressionPropertyKey_UsingHardwareAcceleratedVideoDecoder));
    if (mode == 2) return kVTPropertyNotSupportedErr;
    if (mode != 4) *out = CFRetain(mode == 3 ? kCFBooleanFalse : kCFBooleanTrue);
    return noErr;
}
static OSStatus fixture_wait(VTDecompressionSessionRef session) { (void)session; return noErr; }
static void fixture_invalidate(VTDecompressionSessionRef session) { (void)session; invalidates++; }
#define CMVideoFormatDescriptionCreateFromH264ParameterSets fixture_format
#define VTDecompressionSessionCreate fixture_create
#define VTSessionCopyProperty fixture_property
#define VTDecompressionSessionWaitForAsynchronousFrames fixture_wait
#define VTDecompressionSessionInvalidate fixture_invalidate
#include "../video_darwin.m"

int main(void) { @autoreleasepool {
    const uint8_t nal = 1;
    for (mode = 0; mode <= 4; mode++) {
        creates = properties = invalidates = 0;
        anykvm_airplay_video *d = anykvm_airplay_video_new(); assert(d);
        int status = anykvm_airplay_video_configure(d, &nal, 1, &nal, 1);
        assert(creates == 1); // No retry that could drop the hardware requirement.
        if (!mode) {
            assert(!status && d->session && d->format && properties == 1);
            assert(!anykvm_airplay_video_configure(d, &nal, 1, &nal, 1));
            assert(creates == 2 && invalidates == 1);
        } else {
            assert(status && !d->session && !d->format);
            assert(properties == (mode != 1));
            assert(invalidates == (mode != 1));
        }
        anykvm_airplay_video_close(d);
    }
    puts("VideoToolbox required hardware, unavailable device, property failures and cleanup: PASS");
} return 0; }
