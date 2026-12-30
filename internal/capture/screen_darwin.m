#import <ScreenCaptureKit/ScreenCaptureKit.h>
#import <VideoToolbox/VideoToolbox.h>
#import <CoreGraphics/CoreGraphics.h>
#import <AppKit/AppKit.h>
#include <math.h>
#include <stdio.h>
#include <stdlib.h>
#define BK_PCM_FRAME_BYTES 8u
#include "wasapi_queue.h"
#include "pixels_darwin.h"
#include "screen_damage_darwin.h"
#include "screen_window_moves_darwin.h"
#include "screen_startup_darwin.h"
#include "../videoenc/reference_darwin.h"
#include "../videoenc/session_darwin.h"
#include "../videoenc/annexb_darwin.h"

void bk_screen_list_displays(char *out, int outlen) {
    if (!out || outlen <= 0)
        return;
    out[0] = 0;
    CGDirectDisplayID ids[32];
    uint32_t count = 0;
    if (CGGetActiveDisplayList(32, ids, &count) != kCGErrorSuccess)
        return;
    int used = 0;
    for (uint32_t i = 0; i < count && used < outlen - 1; i++) {
        CGDisplayModeRef mode = CGDisplayCopyDisplayMode(ids[i]);
        size_t width = mode ? CGDisplayModeGetPixelWidth(mode) : CGDisplayPixelsWide(ids[i]);
        size_t height = mode ? CGDisplayModeGetPixelHeight(mode) : CGDisplayPixelsHigh(ids[i]);
        if (mode) CFRelease(mode);
        int written = snprintf(out + used, (size_t)(outlen - used), "%u\t%zu\t%zu\n", i,
                               width, height);
        if (written < 0 || written >= outlen - used)
            break;
        used += written;
    }
}

@interface BKScreenPixel : NSObject {
  @public
    CVPixelBufferRef pixel;
}
- (id)initWithPixel:(CVPixelBufferRef)value;
@end
@implementation BKScreenPixel
- (id)initWithPixel:(CVPixelBufferRef)value {
    if ((self = [super init]))
        pixel = CVPixelBufferRetain(value);
    return self;
}
- (void)dealloc {
    if (pixel)
        CVPixelBufferRelease(pixel);
    [super dealloc];
}
@end

@class BKScreenResult;

@interface BKScreenCancel : NSObject {
  @public
    NSLock *lock;
    BOOL cancelled;
    BKScreenResult *activeWaiter;
}
- (void)cancel;
- (BOOL)isCancelled;
@end

// Uses manual reference counting. Async completion blocks retain their
// result holder even if the caller times out or is cancelled.
@interface BKScreenResult : NSObject {
  @public
    NSCondition *condition;
    BOOL done;
    BOOL aborted;
    id value;
    NSError *error;
}
- (BOOL)wait;
- (BOOL)waitWithCancel:(BKScreenCancel *)cancel;
- (void)abortWait;
- (void)finish:(id)v error:(NSError *)e;
@end

@implementation BKScreenCancel
- (id)init {
    if ((self = [super init]))
        lock = [NSLock new];
    return self;
}
- (BOOL)isCancelled {
    [lock lock];
    BOOL v = cancelled;
    [lock unlock];
    return v;
}
- (void)cancel {
    [lock lock];
    cancelled = YES;
    BKScreenResult *waiter = [activeWaiter retain];
    [lock unlock];
    if (waiter) {
        [waiter abortWait];
        [waiter release];
    }
}
- (void)dealloc {
    [activeWaiter release];
    [lock release];
    [super dealloc];
}
@end

@implementation BKScreenResult
- (id)init {
    if ((self = [super init]))
        condition = [NSCondition new];
    return self;
}
- (void)abortWait {
    [condition lock];
    aborted = YES;
    [condition broadcast];
    [condition unlock];
}
- (BOOL)waitWithCancel:(BKScreenCancel *)cancel {
    if (cancel) {
        [cancel->lock lock];
        if (cancel->cancelled) {
            [cancel->lock unlock];
            [self abortWait];
            return NO;
        }
        [cancel->activeWaiter release];
        cancel->activeWaiter = [self retain];
        [cancel->lock unlock];
    }
    [condition lock];
    NSDate *deadline = [NSDate dateWithTimeIntervalSinceNow:15];
    while (!done && !aborted && [condition waitUntilDate:deadline]) {
    }
    BOOL result = done && !aborted;
    [condition unlock];
    if (cancel) {
        [cancel->lock lock];
        if (cancel->activeWaiter == self) {
            [cancel->activeWaiter release];
            cancel->activeWaiter = nil;
        }
        [cancel->lock unlock];
    }
    return result;
}
- (BOOL)wait {
    return [self waitWithCancel:nil];
}
- (void)finish:(id)v error:(NSError *)e {
    [condition lock];
    value = [v retain];
    error = [e retain];
    done = YES;
    [condition broadcast];
    [condition unlock];
}
- (void)dealloc {
    [condition release];
    [value release];
    [error release];
    [super dealloc];
}
@end

void *bk_screen_cancel_new(void) {
    return [BKScreenCancel new];
}
void bk_screen_cancel_trigger(void *cancel) {
    if (cancel) [(BKScreenCancel *)cancel cancel];
}
void bk_screen_cancel_free(void *cancel) {
    if (cancel) [(BKScreenCancel *)cancel release];
}

// Each completion owns its result independently, including after a timeout.
// Keep retries bounded so an unresponsive system service cannot prevent exit.
static NSString *bk_screen_stop_stream(SCStream *stream, NSTimeInterval timeout) {
    NSString *message = nil;
    for (int attempt = 1; attempt <= 2; attempt++) {
        BKScreenResult *result = [[[BKScreenResult alloc] init] autorelease];
        [stream stopCaptureWithCompletionHandler:^(NSError *error) {
            [result finish:nil error:error];
        }];
        [result->condition lock];
        NSDate *deadline = [NSDate dateWithTimeIntervalSinceNow:timeout];
        while (!result->done && [result->condition waitUntilDate:deadline]) {}
        BOOL alreadyStopped = NO;
        if (!result->done)
            message = [NSString stringWithFormat:@"stopCapture timed out after %.1fs", timeout];
        else if (result->error) {
            // If macOS already terminated the stream (e.g. display sleep or
            // screen lock), attempting to stop it again returns
            // SCStreamErrorAttemptToStopStreamState (-3807). Treat it as stopped.
            if ([result->error.domain isEqualToString:SCStreamErrorDomain] &&
                result->error.code == SCStreamErrorAttemptToStopStreamState) {
                alreadyStopped = YES;
                message = nil;
            } else {
                message = [NSString stringWithFormat:@"stopCapture failed: %@ (%@:%ld)",
                    result->error.localizedDescription, result->error.domain, (long)result->error.code];
            }
        } else
            message = nil;
        [result->condition unlock];
        if (!message || alreadyStopped) {
            if (attempt > 1 && !alreadyStopped) NSLog(@"AnyKVM: ScreenCaptureKit stopCapture recovered on attempt %d", attempt);
            return nil;
        }
        NSLog(@"AnyKVM: ScreenCaptureKit stop attempt %d/2: %@", attempt, message);
    }
    return message;
}

typedef struct {
    CGRect rect;
    long long acquired, submitted, completed;
    int repeated;
    long long present;
    long long display;
    // Worker-side boundaries. Readiness is CoreMedia data readiness, not a
    // GPU fence. Import is the native handle handoff, not VT's opaque import.
    long long readyStart, readyEnd, imported;
} bk_screen_frame_context;

static long long bk_screen_host_ns(void) {
    return CMTimeConvertScale(CMClockGetTime(CMClockGetHostTimeClock()), NSEC_PER_SEC,
                              kCMTimeRoundingMethod_Default).value;
}

// Sample PTS belongs to SCStream.synchronizationClock, not implicitly to the
// host clock. Do not estimate an offset from callback arrival (that would
// subtract the very capture delay being measured).
static long long bk_screen_pts_host_ns(CMTime pts, CMClockOrTimebaseRef clock) {
    if (!clock || !CMTIME_IS_NUMERIC(pts))
        return 0;
    CMTime host = CMSyncConvertTime(pts, clock, CMClockGetHostTimeClock());
    if (!CMTIME_IS_NUMERIC(host))
        return 0;
    CMTime ns = CMTimeConvertScale(host, NSEC_PER_SEC, kCMTimeRoundingMethod_Default);
    return CMTIME_IS_NUMERIC(ns) && ns.value > 0 ? ns.value : 0;
}

static bk_screen_frame_context bk_screen_sample_timing(CMSampleBufferRef sample,
                                                       NSDictionary *info,
                                                       CMClockOrTimebaseRef clock,
                                                       long long acquired) {
    bk_screen_frame_context timing = {0};
    timing.acquired = acquired;
    timing.present = bk_screen_pts_host_ns(CMSampleBufferGetPresentationTimeStamp(sample), clock);
    // displayTime is documented in mach absolute units. It describes display,
    // not capture start, and may be scheduled after the callback. Keep it
    // separate so a future display timestamp never becomes capture latency.
    NSNumber *display = info[SCStreamFrameInfoDisplayTime];
    if ([display isKindOfClass:[NSNumber class]] && display.unsignedLongLongValue > 0) {
        CMTime host = CMClockMakeHostTimeFromSystemUnits(display.unsignedLongLongValue);
        timing.display = bk_screen_pts_host_ns(host, CMClockGetHostTimeClock());
    }
    return timing;
}

@interface BKScreen : NSObject <SCStreamOutput, SCStreamDelegate> {
  @public
    SCStream *stream;
    dispatch_queue_t queue;
    dispatch_queue_t encodeQueue;
    VTCompressionSessionRef encoder;
    CMSampleBufferRef pendingSample;
    bk_screen_frame_context pendingTiming;
    BOOL encodeWorkerScheduled, sourceAvailable;
    CVPixelBufferRef lastPixel;
    CGRect lastContentRect;
    CMTime lastPTS;
    dispatch_source_t idleTimer;
    void (*frameReady)(uintptr_t);
    uintptr_t frameReadyContext;
    void (*audioReady)(uintptr_t);
    uintptr_t audioReadyContext;
    NSLock *lock;
    NSMutableArray *frames;
    NSString *failure;
    bk_pcm_queue audio;
    uint64_t audioExpected;
    int64_t audioOrigin;
    BOOL audioClockStarted;
    NSString *audioFailure;
    BOOL audioEnabled;
    BOOL closed, streamStopped, forceIDR, awaitingIDR, disableLowLatency, nativeCadence;
    bk_vt_creation_info encoderCreation;
    BOOL rdpFullRange, rangeRejected, rangeVerified;
    BOOL timingEnabled;
    BOOL damageEnabled;
    uint64_t damageStream, damageSequence;
    NSArray *damageGeometry;
    BOOL windowMovesEnabled;
    CGDirectDisplayID damageDisplay;
    NSData *damageWindows;
    NSData *windowSnapshot;
    CGRect windowSnapshotBounds;
    BOOL windowQueryPending;
    dispatch_queue_t windowQueue;
    CGRect damageWindowDisplayBounds, damageWindowContentRect;
    uint64_t damageWindowSequence, damageWindowGeneration;
    unsigned long long windowQueries, windowQueryNS, windowQueryMaxNS, windowCandidates;
    unsigned long long damageValidFrames, damageInvalidFrames, dirtyDictRects, dirtyValueRects, dirtyBadRects;
    unsigned long long windowMoveChecks;
    bk_screen_frame_context lastCaptureTiming;
    CMFormatDescriptionRef verifiedRangeFormat;
    int h264Profile, encoderBufferFrames;
    int width, height, sourceWidth, sourceHeight, codec, fps, inFlight;
    int lastStatus;
    unsigned long long callbacks, completeFrames, submitted, encoded, busyDrops, queueResets,
        idleFrames, repeatedFrames, pendingReplaced, notReadyDrops;
    unsigned long long encodeCallCount, encodeCallTotalNS, encodeCallMaxNS;
}
- (NSString *)shutdown;
- (void)desktopResumed:(NSNotification *)notification;
- (void)startIdleTimer;
- (void)stopIdleTimer;
- (void)requestWindowSnapshot;
- (void)encodePixel:(CVPixelBufferRef)pixel atTime:(CMTime)pts repeat:(BOOL)repeat;
- (void)scheduleEncoderLocked;
- (void)drainPending;
@end

// SCK supplies CGRect dictionaries on shipping systems, although SDK headers
// describe NSValue entries. Accept both; rejecting dictionaries also suppresses
// all window move hints because they require valid acquisition metadata.
static BOOL bk_screen_dirty_rect_value(id value, CGRect *rect) {
    if ([value isKindOfClass:[NSDictionary class]]) {
        // CoreGraphics assumes numeric members and may throw on a wrong type.
        if (![value[@"X"] isKindOfClass:[NSNumber class]] || ![value[@"Y"] isKindOfClass:[NSNumber class]] ||
            ![value[@"Width"] isKindOfClass:[NSNumber class]] || ![value[@"Height"] isKindOfClass:[NSNumber class]])
            return NO;
        return CGRectMakeWithDictionaryRepresentation((CFDictionaryRef)value, rect);
    }
    if ([value isKindOfClass:[NSValue class]] && strcmp([value objCType], @encode(CGRect)) == 0) {
        *rect = [value rectValue];
        return YES;
    }
    return NO;
}

static BOOL bk_screen_dirty_rect_finite(CGRect r) {
    return isfinite(r.origin.x) && isfinite(r.origin.y) &&
        isfinite(r.size.width) && isfinite(r.size.height) &&
        isfinite(r.origin.x + r.size.width) && isfinite(r.origin.y + r.size.height) &&
        r.size.width >= 0 && r.size.height >= 0;
}

// An unchanged complete frame may carry [CGRectZero] instead of an empty array.
// Unknown/malformed metadata still requests a query and a full pixel comparison.
static BOOL bk_screen_has_dirty_rects(id raw) {
    if (![raw isKindOfClass:[NSArray class]]) return YES;
    for (id value in raw) {
        CGRect r;
        if (!bk_screen_dirty_rect_value(value, &r) || !bk_screen_dirty_rect_finite(r) ||
            (r.size.width > 0 && r.size.height > 0)) return YES;
    }
    return NO;
}

// DirtyRects are surface pixels, unlike ContentRect (points). Never apply
// ScaleFactor again. A changed/missing geometry signature invalidates filtering.
// Called under the capture lock; the returned dictionary owns all rect storage.
static NSDictionary *bk_frame_damage(BKScreen *s, NSDictionary *info, CVPixelBufferRef pixel,
    NSData *windows, CGRect displayBounds, CGRect pixelContent, uint64_t windowGeneration) {
    id raw = info[SCStreamFrameInfoDirtyRects];
    id scale = info[SCStreamFrameInfoScaleFactor];
    id contentScale = info[SCStreamFrameInfoContentScale];
    id content = info[SCStreamFrameInfoContentRect];
    CGRect contentRect = CGRectZero;
    BOOL geometryOK = [scale isKindOfClass:[NSNumber class]] &&
        [contentScale isKindOfClass:[NSNumber class]] &&
        isfinite([scale doubleValue]) && [scale doubleValue] >= 1 && [scale doubleValue] <= 4 &&
        isfinite([contentScale doubleValue]) && [contentScale doubleValue] > 0 &&
        [content isKindOfClass:[NSDictionary class]] &&
        CGRectMakeWithDictionaryRepresentation((CFDictionaryRef)content, &contentRect) &&
        isfinite(contentRect.origin.x) && isfinite(contentRect.origin.y) &&
        isfinite(contentRect.size.width) && isfinite(contentRect.size.height) &&
        contentRect.size.width > 0 && contentRect.size.height > 0;
    NSArray *geometry = geometryOK ? @[scale, contentScale, content,
        @(CVPixelBufferGetWidth(pixel)), @(CVPixelBufferGetHeight(pixel)),
        @(s->sourceWidth), @(s->sourceHeight)] : nil;
    BOOL sameGeometry = geometry && [geometry isEqual:s->damageGeometry];
    BOOL valid = sameGeometry && [raw isKindOfClass:[NSArray class]];
    [s->damageGeometry release];
    s->damageGeometry = [geometry copy];
    NSMutableData *rects = [NSMutableData data];
    if (valid) {
        for (id value in raw) {
            CGRect r;
            if (!bk_screen_dirty_rect_value(value, &r) || !bk_screen_dirty_rect_finite(r)) {
                s->dirtyBadRects++;
                valid = NO; break;
            }
            if ([value isKindOfClass:[NSDictionary class]]) s->dirtyDictRects++;
            else s->dirtyValueRects++;
            if (r.size.width == 0 || r.size.height == 0) continue;
            double x0 = floor(r.origin.x), y0 = floor(r.origin.y);
            double x1 = ceil(r.origin.x + r.size.width), y1 = ceil(r.origin.y + r.size.height);
            if (x0 < 0 || y0 < 0 ||
                x1 > CVPixelBufferGetWidth(pixel) || y1 > CVPixelBufferGetHeight(pixel)) {
                s->dirtyBadRects++;
                valid = NO; break;
            }
            bk_screen_dirty_rect rect = {(int)x0, (int)y0, (int)x1, (int)y1};
            [rects appendBytes:&rect length:sizeof(rect)];
        }
    }
    if (valid) s->damageValidFrames++;
    else s->damageInvalidFrames++;
    return @{@"stream": @(s->damageStream), @"previous": @(s->damageSequence-1), @"sequence": @(s->damageSequence),
        @"valid": @(valid), @"rects": rects, @"coalesced": @NO,
        @"foreground": s->windowMovesEnabled ? bk_window_foreground(windows,displayBounds,pixelContent) : [NSData data]};
}

// Merge the replaceable native queue slot before releasing its old pixels.
// Canonical tile-row runs keep metadata bounded even through long stalls.
static NSDictionary *bk_merge_frame_damage(NSDictionary *previous, NSDictionary *next, int width, int height) {
    NSMutableDictionary *result = [[next mutableCopy] autorelease];
    result[@"valid"] = @NO;
    result[@"rects"] = [NSData data];
    result[@"coalesced"] = @YES;
    if (!previous || ![previous[@"valid"] boolValue] || ![next[@"valid"] boolValue] ||
        ![previous[@"stream"] isEqual:next[@"stream"]] ||
        ![previous[@"sequence"] isEqual:next[@"previous"]] ||
        width < 1 || height < 1 || width > 8192 || height > 8192)
        return result;
    result[@"previous"] = previous[@"previous"];
    int cols = (width+63)/64, rows = (height+63)/64;
    unsigned char *tiles = calloc((size_t)cols*rows, 1);
    if (!tiles) return result;
    BOOL valid = YES;
    for (NSDictionary *d in @[previous, next]) {
        NSData *data = d[@"rects"];
        const bk_screen_dirty_rect *rects = data.bytes;
        size_t count = data.length / sizeof(*rects);
        for (size_t i=0; i<count; i++) {
            bk_screen_dirty_rect r = rects[i];
            if (r.x0 < 0 || r.y0 < 0 || r.x1 > width || r.y1 > height || r.x1 <= r.x0 || r.y1 <= r.y0) {
                valid = NO; break;
            }
            for (int y=r.y0/64; y<(r.y1+63)/64; y++)
                for (int x=r.x0/64; x<(r.x1+63)/64; x++) tiles[y*cols+x] = 1;
        }
        if (!valid) break;
    }
    NSMutableData *rects = [NSMutableData data];
    if (valid) {
        for (int y=0; y<rows; y++) {
            for (int x=0; x<cols;) {
                if (!tiles[y*cols+x]) { x++; continue; }
                int start=x;
                while (x<cols && tiles[y*cols+x]) x++;
                bk_screen_dirty_rect r = {start*64, y*64, MIN(width,x*64), MIN(height,(y+1)*64)};
                [rects appendBytes:&r length:sizeof(r)];
            }
        }
    }
    free(tiles);
    if (valid) {
        result[@"valid"] = @YES;
        result[@"rects"] = rects;
    }
    return result;
}

void bk_screen_set_damage(void *handle, int enabled) {
    BKScreen *s = handle;
    [s->lock lock];
    if (s->damageEnabled == (enabled != 0)) { [s->lock unlock]; return; }
    s->damageEnabled = enabled != 0;
    [s->damageGeometry release];
    s->damageGeometry = nil;
    [s->damageWindows release];
    s->damageWindows = nil;
    [s->windowSnapshot release];
    s->windowSnapshot = nil;
    s->damageWindowGeneration++;
    [s->lock unlock];
}

void bk_screen_set_window_moves(void *handle, int enabled) {
    BKScreen *s = handle;
    [s->lock lock];
    if (s->windowMovesEnabled != (enabled != 0)) {
        s->windowMovesEnabled = enabled != 0;
        [s->damageWindows release];
        s->damageWindows = nil;
        [s->windowSnapshot release];
        s->windowSnapshot = nil;
        s->damageWindowGeneration++;
    }
    [s->lock unlock];
}

int bk_screen_lease_damage(void *lease, bk_screen_damage *out) {
    NSDictionary *d = ((NSDictionary *)lease)[@"damage"];
    if (!d || !out) return 0;
    NSData *rects = d[@"rects"];
    out->stream = [d[@"stream"] unsignedLongLongValue];
    out->sequence = [d[@"sequence"] unsignedLongLongValue];
    out->previous = [d[@"previous"] unsignedLongLongValue];
    out->valid = [d[@"valid"] boolValue];
    out->count = (int)(rects.length / sizeof(bk_screen_dirty_rect));
    out->rects = rects.bytes;
    out->coalesced = [d[@"coalesced"] boolValue];
    NSData *foreground=d[@"foreground"];
    memset(&out->foreground,0,sizeof(out->foreground));
    if(foreground.length==sizeof(out->foreground))memcpy(&out->foreground,foreground.bytes,sizeof(out->foreground));
    return 1;
}

// Called with the native lock held. The Go callback is a nonblocking wakeup;
// it never reads native state or takes the Go device lock.
static void bk_screen_notify_ready(BKScreen *s) {
    if (s->frameReady)
        s->frameReady(s->frameReadyContext);
}

void bk_screen_set_frame_ready(void *handle, void (*notify)(uintptr_t), uintptr_t context) {
    BKScreen *s = handle;
    [s->lock lock];
    s->frameReady = notify;
    s->frameReadyContext = context;
    if (s->failure || s->frames.count)
        bk_screen_notify_ready(s);
    [s->lock unlock];
}

void bk_screen_set_audio_ready(void *handle, void (*notify)(uintptr_t), uintptr_t context) {
    BKScreen *s = handle;
    [s->lock lock];
    s->audioReady = notify; s->audioReadyContext = context;
    if (notify && s->audio.count) notify(context);
    [s->lock unlock];
}

// Only RDP requests full-range encoder input.
static OSType bk_screen_encoder_format(BKScreen *s) {
    return s->rdpFullRange ? kCVPixelFormatType_420YpCbCr8BiPlanarFullRange
                           : kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange;
}

static OSType bk_screen_capture_format(BKScreen *s) {
    return s->codec ? bk_screen_encoder_format(s) : kCVPixelFormatType_32BGRA;
}

static BOOL bk_screen_full_range_output(CMFormatDescriptionRef format) {
    if (!format)
        return NO;
    CFTypeRef full =
        CMFormatDescriptionGetExtension(format, kCMFormatDescriptionExtension_FullRangeVideo);
    CFTypeRef matrix =
        CMFormatDescriptionGetExtension(format, kCMFormatDescriptionExtension_YCbCrMatrix);
    CFTypeRef primaries =
        CMFormatDescriptionGetExtension(format, kCMFormatDescriptionExtension_ColorPrimaries);
    // RDP AVC420 defines BT.709. Older VT encoders omit optional colour_description
    // fields from SPS even when the source and encoder use the requested matrix.
    // Accept omission, but reject any explicitly conflicting colour description.
    return full && CFEqual(full, kCFBooleanTrue) &&
           (!matrix || CFEqual(matrix, kCVImageBufferYCbCrMatrix_ITU_R_709_2)) &&
           (!primaries || CFEqual(primaries, kCVImageBufferColorPrimaries_ITU_R_709_2));
}

static BOOL bk_screen_full_range_bitstream(CMFormatDescriptionRef format) {
    const uint8_t *parameters[2];
    size_t sizes[2];
    for (size_t i = 0; i < 2; i++) {
        if (CMVideoFormatDescriptionGetH264ParameterSetAtIndex(format, i, &parameters[i], &sizes[i],
                                                               NULL, NULL))
            return NO;
    }
    CMVideoFormatDescriptionRef coded = NULL;
    if (CMVideoFormatDescriptionCreateFromH264ParameterSets(NULL, 2, parameters, sizes, 4, &coded))
        return NO;
    BOOL valid = bk_screen_full_range_output(coded);
    CFRelease(coded);
    return valid;
}

// SCK describes the content rectangle in surface points. Convert it to output
// pixels using the frame's point-to-pixel scale, not contentScale (already
// reflected in the rectangle). An empty rectangle asks Go to use the fallback.
static CGRect bk_frame_content_rect(NSDictionary *info, CVPixelBufferRef pixel) {
    CGRect rect;
    id value = info[SCStreamFrameInfoContentRect];
    NSNumber *scale = info[SCStreamFrameInfoScaleFactor];
    if (![value isKindOfClass:[NSDictionary class]] || ![scale isKindOfClass:[NSNumber class]] ||
        !CGRectMakeWithDictionaryRepresentation((CFDictionaryRef)value, &rect))
        return CGRectZero;
    double factor = scale.doubleValue;
    if (!isfinite(factor) || factor <= 0)
        return CGRectZero;
    rect = CGRectApplyAffineTransform(rect, CGAffineTransformMakeScale(factor, factor));
    if (!isfinite(rect.origin.x) || !isfinite(rect.origin.y) || !isfinite(rect.size.width) ||
        !isfinite(rect.size.height))
        return CGRectZero;
    rect = CGRectMake(round(rect.origin.x), round(rect.origin.y), round(rect.size.width),
                      round(rect.size.height));
    CGRect canvas = CGRectMake(0, 0, CVPixelBufferGetWidth(pixel), CVPixelBufferGetHeight(pixel));
    if (rect.size.width < 2 || rect.size.height < 2 || !CGRectContainsRect(canvas, rect))
        return CGRectZero;
    return rect;
}

static void bk_encode_output(void *ref, void *frameRef, OSStatus status, VTEncodeInfoFlags flags,
                             CMSampleBufferRef sample) {
    @autoreleasepool {
        NSValue *frameContext = [(NSValue *)frameRef autorelease];
        BKScreen *s = (BKScreen *)ref;
        bk_screen_frame_context timing = {0};
        NSValue *contentRect = frameContext;
        if (s->timingEnabled) {
            timing.completed = bk_screen_host_ns();
            long long completed = timing.completed;
            [frameContext getValue:&timing size:sizeof(timing)];
            timing.completed = completed;
            contentRect = [NSValue valueWithRect:timing.rect];
        }
        [s->lock lock];
        s->inFlight--;
        [s scheduleEncoderLocked];
        if (s->closed) {
            [s->lock unlock];
            return;
        }
        if (status || !sample || (flags & kVTEncodeInfo_FrameDropped)) {
            s->forceIDR = YES;
            if (status && s->rdpFullRange && !s->rangeVerified)
                s->rangeRejected = YES;
            if (status && !s->failure)
                s->failure = [[NSString
                    stringWithFormat:@"VideoToolbox callback failed: %d", (int)status] copy];
            bk_screen_notify_ready(s);
            [s->lock unlock];
            return;
        }
        // Verify the compressed output, not just the requested input format. Do not
        // forward a frame with mismatched range/colorimetry to the RDP client.
        CMFormatDescriptionRef outputFormat = CMSampleBufferGetFormatDescription(sample);
        if (s->rdpFullRange && (!s->rangeVerified || outputFormat != s->verifiedRangeFormat)) {
            if (!bk_screen_full_range_output(outputFormat) ||
                !bk_screen_full_range_bitstream(outputFormat)) {
                s->rangeRejected = YES;
                if (!s->failure)
                    s->failure = [@"VideoToolbox did not produce full-range BT.709 H.264" copy];
                [s->frames removeAllObjects];
                bk_screen_notify_ready(s);
                [s->lock unlock];
                return;
            }
            if (s->verifiedRangeFormat)
                CFRelease(s->verifiedRangeFormat);
            s->verifiedRangeFormat = (CMFormatDescriptionRef)CFRetain(outputFormat);
            if (!s->rangeVerified) {
                s->rangeVerified = YES;
                fprintf(
                    stderr,
                    "capture: RDP VideoToolbox output verified: full_range=1 matrix=BT.709 primaries=BT.709\n");
            }
        }
        BOOL key = bk_sample_is_keyframe(sample);
        // Never discard a P frame and then deliver frames depending on it. On queue
        // overflow discard the chain and request a fresh IDR before resuming delivery.
        int outputLimit = s->encoderBufferFrames > 0 ? s->encoderBufferFrames : (s->codec == 2 ? 4 : 2);
        if ([s->frames count] >= MIN(4, outputLimit)) {
            s->queueResets++;
            [s->frames removeAllObjects];
            s->awaitingIDR = YES;
            s->forceIDR = YES;
        }
        if (s->awaitingIDR && !key) {
            [s->lock unlock];
            return;
        }
        if (key)
            s->awaitingIDR = NO;
        OSStatus err;
        NSData *metadata = nil;
        NSData *out = bk_annexb_sample(sample, s->codec == 2, key, &metadata, &err);
        if (err) {
            if (!s->failure)
                s->failure = [@"VideoToolbox produced an invalid access unit" copy];
        } else {
            s->encoded++;
            NSDictionary *entry = @{
                @"data" : out,
                @"nals" : metadata ?: [NSData data],
                @"rect" : contentRect ?: [NSValue valueWithRect:NSZeroRect],
                @"pts" : @(CMTimeConvertScale(CMSampleBufferGetPresentationTimeStamp(sample),
                                              NSEC_PER_SEC, kCMTimeRoundingMethod_Default)
                               .value)
            };
            if (s->timingEnabled) {
                NSMutableDictionary *measured = [[entry mutableCopy] autorelease];
                measured[@"timing"] = [NSValue valueWithBytes:&timing objCType:@encode(bk_screen_frame_context)];
                entry = measured;
            }
            [s->frames addObject:entry];
        }
        bk_screen_notify_ready(s);
        [s->lock unlock];
    }
}

// SCK produces Float32 PCM. Normalize planar/interleaved stereo before passing
// it to Go, retaining no sample-buffer memory after this callback returns.
static void bk_screen_buffer_audio(BKScreen *s, CMSampleBufferRef sample) {
    if (!CMSampleBufferIsValid(sample) || !CMSampleBufferDataIsReady(sample))
        return;
    const AudioStreamBasicDescription *f = CMAudioFormatDescriptionGetStreamBasicDescription(
        CMSampleBufferGetFormatDescription(sample));
    CMItemCount count = CMSampleBufferGetNumSamples(sample);
    if (!f || f->mFormatID != kAudioFormatLinearPCM ||
        !(f->mFormatFlags & kAudioFormatFlagIsFloat) ||
        (f->mFormatFlags & kAudioFormatFlagIsBigEndian) || f->mBitsPerChannel != 32 ||
        f->mSampleRate != 48000 || f->mChannelsPerFrame != 2 || count <= 0 || count > 48000) {
        [s->lock lock];
        if (!s->audioFailure)
            s->audioFailure =
                [@"unsupported ScreenCaptureKit audio format (expected 48kHz stereo Float32)" copy];
        [s->lock unlock];
        return;
    }
    // Copy into owned planes so neither alignment nor the sample's lifetime
    // can affect the audio consumed asynchronously by Go.
    BOOL planar = f->mFormatFlags & kAudioFormatFlagIsNonInterleaved;
    AudioBufferList *buffers = calloc(1, sizeof(AudioBufferList) + sizeof(AudioBuffer));
    if (!buffers)
        return;
    NSMutableData *storage = [NSMutableData dataWithLength:(size_t)count * 8];
    buffers->mNumberBuffers = planar ? 2 : 1;
    for (UInt32 i = 0; i < buffers->mNumberBuffers; i++) {
        buffers->mBuffers[i].mNumberChannels = planar ? 1 : 2;
        buffers->mBuffers[i].mDataByteSize = (UInt32)count * (planar ? 4 : 8);
        buffers->mBuffers[i].mData = (uint8_t *)storage.mutableBytes + (planar ? i * count * 4 : 0);
    }
    OSStatus status =
        CMSampleBufferCopyPCMDataIntoAudioBufferList(sample, 0, (int32_t)count, buffers);
    NSMutableData *pcm = nil;
    if (!status) {
        BOOL valid = planar ? buffers->mNumberBuffers == 2 : buffers->mNumberBuffers == 1;
        for (UInt32 i = 0; valid && i < buffers->mNumberBuffers; i++)
            valid = buffers->mBuffers[i].mData &&
                    buffers->mBuffers[i].mNumberChannels == (planar ? 1 : 2) &&
                    buffers->mBuffers[i].mDataByteSize >=
                        (size_t)count * sizeof(float) * (planar ? 1 : 2);
        if (valid) {
            pcm = [NSMutableData dataWithLength:(size_t)count * 2 * sizeof(float)];
            float *out = pcm.mutableBytes;
            if (!planar)
                memcpy(out, buffers->mBuffers[0].mData, pcm.length);
            else
                for (CMItemCount i = 0; i < count; i++) {
                    out[2 * i] = ((float *)buffers->mBuffers[0].mData)[i];
                    out[2 * i + 1] = ((float *)buffers->mBuffers[1].mData)[i];
                }
        }
    }
    free(buffers);
    if (pcm) {
        [s->lock lock];
        if (!s->closed && s->audioEnabled) {
            // At most 100ms of 48kHz stereo Float32; retain the live edge.
            CMTime pts=CMSampleBufferGetPresentationTimeStamp(sample);
            if(CMTIME_IS_NUMERIC(pts) && pts.value>=0) {
                uint64_t captured=(uint64_t)CMTimeConvertScale(pts,10000000,kCMTimeRoundingMethod_Default).value;
                int64_t presentation=CMTimeConvertScale(pts,1000000,kCMTimeRoundingMethod_Default).value;
                if(!s->audioClockStarted){s->audioOrigin=presentation;s->audioClockStarted=YES;}
                uint64_t difference=captured>s->audioExpected?captured-s->audioExpected:s->audioExpected-captured;
                int gap=s->audioExpected && difference>100; // Tolerate timestamp rounding, not lost samples.
                bk_pcm_queue_push_timed(&s->audio,pcm.bytes,pcm.length,0,gap,captured,presentation-s->audioOrigin);
                s->audioExpected=captured+(uint64_t)count*10000000u/48000u;
                if (s->audioReady) s->audioReady(s->audioReadyContext);
            } else { bk_pcm_queue_reset(&s->audio);s->audioExpected=0; }
        }
        [s->lock unlock];
    }
}

// A zero-sized read checks availability without consuming buffered audio.
int bk_screen_audio_read(void *handle, void *out, int capacity, uint64_t *epoch, uint64_t *age, int64_t *pts, char *error, int error_size) {
    @autoreleasepool {
        BKScreen *s = handle;
        [s->lock lock];
        if (s->closed || s->failure || s->audioFailure || !s->audioEnabled) {
            snprintf(error, error_size, "%s", [(s->audioFailure ?: s->failure ?: @"ScreenCaptureKit audio requires macOS 13 or later") UTF8String]);
            [s->lock unlock];
            return -1;
        }
        uint64_t nativeEpoch,captured;int64_t presentation;
        int size=(int)bk_pcm_queue_read_timed(&s->audio,out,(size_t)MAX(0,capacity),&nativeEpoch,&captured,&presentation);
        uint64_t now=(uint64_t)CMTimeConvertScale(CMClockGetTime(CMClockGetHostTimeClock()),10000000,kCMTimeRoundingMethod_Default).value;
        if(epoch)*epoch=nativeEpoch;
        if(age)*age=bk_pcm_capture_age(now,captured);
        if(pts)*pts=presentation;
        [s->lock unlock];
        return size;
    }
}

@implementation BKScreen
- (id)init {
    if ((self = [super init])) {
        static uint64_t nextDamageStream;
        damageStream = __sync_add_and_fetch(&nextDamageStream, 1);
        lock = [NSLock new];
        frames = [NSMutableArray new];
        bk_pcm_queue_reset(&audio);
        queue = dispatch_queue_create("anykvm.screen", dispatch_queue_attr_make_with_qos_class(DISPATCH_QUEUE_SERIAL, QOS_CLASS_USER_INTERACTIVE, 0));
        encodeQueue = dispatch_queue_create("anykvm.screen.encode", dispatch_queue_attr_make_with_qos_class(DISPATCH_QUEUE_SERIAL, QOS_CLASS_USER_INTERACTIVE, 0));
        windowQueue = dispatch_queue_create("anykvm.screen.windows", dispatch_queue_attr_make_with_qos_class(DISPATCH_QUEUE_SERIAL, QOS_CLASS_USER_INITIATED, 0));
        forceIDR = YES;
        lastStatus = -1;
        lastPTS = kCMTimeInvalid;
        // macOS's distributed unlock notification also covers streams that silently
        // stop while retaining a complete/idle status. It is a best-effort system
        // notification; abnormal frame states are independently handled by Go.
        [[NSDistributedNotificationCenter defaultCenter]
                   addObserver:self
                      selector:@selector(desktopResumed:)
                          name:@"com.apple.screenIsUnlocked"
                        object:nil
            suspensionBehavior:NSNotificationSuspensionBehaviorDeliverImmediately];
        [[[NSWorkspace sharedWorkspace] notificationCenter]
            addObserver:self
               selector:@selector(desktopResumed:)
                   name:NSWorkspaceDidWakeNotification
                 object:nil];
        [[[NSWorkspace sharedWorkspace] notificationCenter]
            addObserver:self
               selector:@selector(desktopResumed:)
                   name:NSWorkspaceScreensDidWakeNotification
                 object:nil];
        [[[NSWorkspace sharedWorkspace] notificationCenter]
            addObserver:self
               selector:@selector(desktopResumed:)
                   name:NSWorkspaceSessionDidBecomeActiveNotification
                 object:nil];
    }
    return self;
}
- (void)desktopResumed:(NSNotification *)notification {
    [lock lock];
    if (!closed && !failure)
        failure = [[NSString
            stringWithFormat:@"desktop resumed (%@); restarting capture", notification.name] copy];
    bk_screen_notify_ready(self);
    [lock unlock];
}
- (void)stream:(SCStream *)unused didStopWithError:(NSError *)error {
    [lock lock];
    streamStopped = YES;
    if (!closed && !failure)
        failure =
            [[NSString stringWithFormat:@"%@ (domain=%@ code=%ld)", error.localizedDescription,
                                        error.domain, (long)error.code] copy];
    bk_screen_notify_ready(self);
    [lock unlock];
}
- (void)requestWindowSnapshot {
    [lock lock];
    if (closed || !damageEnabled || !windowMovesEnabled || !damageDisplay || windowQueryPending) {
        [lock unlock];
        return;
    }
    windowQueryPending = YES;
    uint64_t generation = damageWindowGeneration;
    CGDirectDisplayID display = damageDisplay;
    [lock unlock];
    // WindowServer may take hundreds of milliseconds. Hints are advisory;
    // capture and shutdown must never wait for this query. The block retains self.
    dispatch_async(windowQueue, ^{
        @autoreleasepool {
            long long begin = bk_screen_host_ns();
            CFArrayRef list = CGWindowListCopyWindowInfo(
                kCGWindowListOptionOnScreenOnly | kCGWindowListExcludeDesktopElements, kCGNullWindowID);
            NSData *snapshot = bk_window_snapshot((NSArray *)list);
            if (list) CFRelease(list);
            CGRect bounds = CGDisplayBounds(display);
            long long elapsed = bk_screen_host_ns() - begin;
            [lock lock];
            windowQueryPending = NO;
            if (!closed && damageEnabled && windowMovesEnabled &&
                generation == damageWindowGeneration && display == damageDisplay) {
                [snapshot retain];
                [windowSnapshot release];
                windowSnapshot = snapshot;
                windowSnapshotBounds = bounds;
                windowQueries++;
                windowQueryNS += elapsed;
                windowQueryMaxNS = MAX(windowQueryMaxNS, (unsigned long long)elapsed);
            }
            [lock unlock];
        }
    });
}
- (void)stream:(SCStream *)sourceStream
    didOutputSampleBuffer:(CMSampleBufferRef)sample
                   ofType:(SCStreamOutputType)type {
    @autoreleasepool {
        if (@available(macOS 13.0, *)) {
            if (type == SCStreamOutputTypeAudio) {
                bk_screen_buffer_audio(self, sample);
                return;
            }
        }
        if (type != SCStreamOutputTypeScreen)
            return;
        if (!sample || !CMSampleBufferIsValid(sample)) {
            [lock lock];
            damageSequence++; // Lost screen input breaks damage continuity.
            [lock unlock];
            return;
        }
        long long acquiredNS = timingEnabled ? bk_screen_host_ns() : 0;
        NSArray *a = (NSArray *)CMSampleBufferGetSampleAttachmentsArray(sample, false);
        NSNumber *status = a.count ? a[0][SCStreamFrameInfoStatus] : nil;
        [lock lock];
        callbacks++;
        if (!status || status.integerValue != SCFrameStatusIdle) damageSequence++;
        lastStatus = status ? status.intValue : -1;
        [lock unlock];
        if (!status)
            return;
        if (status.integerValue == SCFrameStatusIdle) {
            [lock lock];
            idleFrames++;
            [lock unlock];
            // A separate deadline repeats the image at the minimum FPS, independent
            // of whether ScreenCaptureKit sends idle callbacks at the target FPS.
            return;
        }
        if (status.integerValue != SCFrameStatusComplete) {
            [lock lock];
            sourceAvailable = NO;
            CMSampleBufferRef stale = pendingSample;
            pendingSample = NULL;
            [lock unlock];
            if (stale)
                CFRelease(stale);
            return;
        }
        CVPixelBufferRef pixel = CMSampleBufferGetImageBuffer(sample);
        if (!pixel)
            return;
        if (rdpFullRange && CVPixelBufferGetPixelFormatType(pixel) !=
                                kCVPixelFormatType_420YpCbCr8BiPlanarFullRange) {
            [lock lock];
            rangeRejected = YES;
            if (!failure)
                failure = [@"ScreenCaptureKit did not deliver full-range NV12" copy];
            [frames removeAllObjects];
            bk_screen_notify_ready(self);
            [lock unlock];
            return;
        }
        CGRect contentRect = bk_frame_content_rect(a[0], pixel);
        [lock lock];
        completeFrames++;
        BOOL stopped = closed || failure;
        [lock unlock];
        if (stopped)
            return;
        bk_screen_frame_context sourceTiming = {0};
        if (timingEnabled) {
            CMClockRef clock = NULL;
            if (@available(macOS 13.0, *))
                clock = sourceStream.synchronizationClock;
            sourceTiming = bk_screen_sample_timing(sample, a[0], clock, acquiredNS);
            sourceTiming.rect = contentRect;
        }
        if (encoder) {
            // Retain the original sample/IOSurface; never read or upload pixels.
            // A single replaceable slot bounds both memory and input age while
            // VT is synchronously blocking its independent worker queue.
            sourceTiming.rect = contentRect;
            CFRetain(sample);
            [lock lock];
            CMSampleBufferRef stale = pendingSample;
            if (!closed && !failure) {
                pendingSample = sample;
                pendingTiming = sourceTiming;
                sourceAvailable = YES;
                if (stale)
                    pendingReplaced++;
                [self scheduleEncoderLocked];
            } else {
                CFRelease(sample);
                stale = NULL;
            }
            [lock unlock];
            if (stale)
                CFRelease(stale);
        } else {
            if (CVPixelBufferGetWidth(pixel) != (size_t)width ||
                CVPixelBufferGetHeight(pixel) != (size_t)height)
                return;
            BKScreenPixel *lease = [[[BKScreenPixel alloc] initWithPixel:pixel] autorelease];
            // Capture consumes the latest completed advisory snapshot. Dirty
            // rectangles and codec pixel checks remain authoritative.
            [lock lock];
            BOOL collectWindows = damageEnabled && windowMovesEnabled && damageDisplay != 0;
            uint64_t generation = damageWindowGeneration;
            NSData *windows = collectWindows ? [[windowSnapshot retain] autorelease] : nil;
            CGRect displayBounds = collectWindows ? windowSnapshotBounds : CGRectZero;
            [lock unlock];
            id dirty = a[0][SCStreamFrameInfoDirtyRects];
            if (collectWindows && (!windows || bk_screen_has_dirty_rects(dirty)))
                [self requestWindowSnapshot];
            [lock lock];
            if (!closed) {
                NSDictionary *damage = nil;
                if (damageEnabled) {
                    damage = bk_frame_damage(self, a[0], pixel, windows, displayBounds, contentRect, generation);
                    if (frames.count) damage = bk_merge_frame_damage(frames[0][@"damage"], damage, width, height);
                }
                [frames removeAllObjects];
                NSDictionary *entry = @{
                    @"pixel" : lease,
                    @"rect" : [NSValue valueWithRect:contentRect],
                    @"pts" : @(CMTimeConvertScale(CMSampleBufferGetPresentationTimeStamp(sample),
                                                  NSEC_PER_SEC, kCMTimeRoundingMethod_Default)
                                   .value)
                };
                if (damageEnabled || timingEnabled) {
                    NSMutableDictionary *measured = [[entry mutableCopy] autorelease];
                    if (damageEnabled) measured[@"damage"] = damage;
                    if (timingEnabled) measured[@"timing"] = [NSValue valueWithBytes:&sourceTiming objCType:@encode(bk_screen_frame_context)];
                    entry = measured;
                }
                [frames addObject:entry];
                bk_screen_notify_ready(self);
            }
            [lock unlock];
        }
    }
}
// lock must be held. At most one drain task exists, regardless of callback rate.
- (void)scheduleEncoderLocked {
    int limit = encoderBufferFrames > 0 ? encoderBufferFrames : (codec == 2 ? 4 : 2);
    if (!closed && !failure && pendingSample && !encodeWorkerScheduled && inFlight < limit) {
        encodeWorkerScheduled = YES;
        dispatch_async(encodeQueue, ^{ [self drainPending]; });
    }
}
- (void)drainPending {
    for (;;) {
        @autoreleasepool {
            [lock lock];
            int limit = encoderBufferFrames > 0 ? encoderBufferFrames : (codec == 2 ? 4 : 2);
            if (closed || failure || !pendingSample || inFlight >= limit) {
                encodeWorkerScheduled = NO;
                [lock unlock];
                return;
            }
            CMSampleBufferRef sample = pendingSample;
            pendingSample = NULL; // transfer the slot's retain to this worker
            bk_screen_frame_context timing = pendingTiming;
            [lock unlock];
            if (timingEnabled)
                timing.readyStart = bk_screen_host_ns();
            OSStatus readyStatus = noErr;
            if (!CMSampleBufferDataIsReady(sample))
                readyStatus = CMSampleBufferMakeDataReady(sample);
            if (timingEnabled)
                timing.readyEnd = bk_screen_host_ns();
            if (readyStatus || !CMSampleBufferDataIsReady(sample)) {
                [lock lock];
                notReadyDrops++;
                [lock unlock];
                CFRelease(sample);
                continue; // independent input; no encoded prediction was lost
            }
            CVPixelBufferRef pixel = CMSampleBufferGetImageBuffer(sample);
            if (pixel) {
                CVPixelBufferRetain(pixel);
                if (lastPixel)
                    CVPixelBufferRelease(lastPixel);
                lastPixel = pixel;
                lastContentRect = timing.rect;
                if (timingEnabled)
                    timing.imported = bk_screen_host_ns();
                lastCaptureTiming = timing;
                [self encodePixel:pixel atTime:CMSampleBufferGetPresentationTimeStamp(sample) repeat:NO];
            }
            CFRelease(sample);
        }
    }
}
// Runs only on encodeQueue. VT retains submitted pixels through completion.
- (void)encodePixel:(CVPixelBufferRef)pixel atTime:(CMTime)pts repeat:(BOOL)repeat {
    [lock lock];
    if (closed || failure) {
        [lock unlock];
        return;
    }
    // HEVC hardware can withhold two frames before producing output. A two-frame
    // cap would deadlock that pipeline; H.264 low-latency mode keeps its tighter cap.
    if (inFlight >= (encoderBufferFrames > 0 ? encoderBufferFrames : (codec == 2 ? 4 : 2))) {
        busyDrops++;
        [lock unlock];
        return;
    }
    if (!CMTIME_IS_NUMERIC(pts))
        pts = CMClockGetTime(CMClockGetHostTimeClock());
    if (CMTIME_IS_NUMERIC(lastPTS) && CMTimeCompare(pts, lastPTS) <= 0)
        pts = CMTimeAdd(lastPTS, CMTimeMake(1, fps));
    lastPTS = pts;
    BOOL key = forceIDR;
    forceIDR = NO;
    inFlight++;
    submitted++;
    if (repeat)
        repeatedFrames++;
    [lock unlock];
    // Sunshine's default minimum_fps_target is target FPS / 2. New captures
    // postpone this deadline, so motion is never delayed by the idle scheduler.
    if (idleTimer)
        dispatch_source_set_timer(idleTimer,
                                  dispatch_time(DISPATCH_TIME_NOW, 2 * NSEC_PER_SEC / fps),
                                  DISPATCH_TIME_FOREVER, NSEC_PER_MSEC);
    NSDictionary *props = key ? @{(id)kVTEncodeFrameOptionKey_ForceKeyFrame : @YES} : nil;
    bk_screen_frame_context timing = {0};
    if (!repeat)
        timing = lastCaptureTiming;
    timing.rect = lastContentRect;
    timing.repeated = repeat;
    if (timingEnabled)
        timing.submitted = bk_screen_host_ns();
    NSValue *contentRect = [(timingEnabled
        ? [NSValue valueWithBytes:&timing objCType:@encode(bk_screen_frame_context)]
        : [NSValue valueWithRect:lastContentRect]) retain];
    OSStatus status = VTCompressionSessionEncodeFrame(encoder, pixel, pts,
                                                      nativeCadence ? kCMTimeInvalid : CMTimeMake(1, fps),
                                                      (CFDictionaryRef)props, contentRect, NULL);
    if (timingEnabled) {
        unsigned long long elapsed = bk_screen_host_ns() - timing.submitted;
        [lock lock];
        encodeCallCount++;
        encodeCallTotalNS += elapsed;
        encodeCallMaxNS = MAX(encodeCallMaxNS, elapsed);
        [lock unlock];
    }
    if (status) {
        [contentRect release];
        [lock lock];
        inFlight--;
        if (rdpFullRange && !rangeVerified)
            rangeRejected = YES;
        if (!failure)
            failure =
                [[NSString stringWithFormat:@"VideoToolbox encode failed: %d", (int)status] copy];
        bk_screen_notify_ready(self);
        [lock unlock];
    }
}
- (void)startIdleTimer {
    if (!encoder || idleTimer)
        return;
    idleTimer = dispatch_source_create(DISPATCH_SOURCE_TYPE_TIMER, 0, 0, encodeQueue);
    dispatch_source_set_event_handler(idleTimer, ^{
      @autoreleasepool {
          [lock lock];
          BOOL active = !closed && !failure && sourceAvailable && !pendingSample &&
                        (lastStatus == SCFrameStatusComplete || lastStatus == SCFrameStatusIdle);
          [lock unlock];
          if (active && lastPixel)
              [self encodePixel:lastPixel
                         atTime:CMClockGetTime(CMClockGetHostTimeClock())
                         repeat:YES];
          // If encoding was busy, retry after another interval instead of spinning.
          if (idleTimer)
              dispatch_source_set_timer(idleTimer,
                                        dispatch_time(DISPATCH_TIME_NOW, 2 * NSEC_PER_SEC / fps),
                                        DISPATCH_TIME_FOREVER, NSEC_PER_MSEC);
      }
    });
    dispatch_source_set_timer(idleTimer, dispatch_time(DISPATCH_TIME_NOW, 2 * NSEC_PER_SEC / fps),
                              DISPATCH_TIME_FOREVER, NSEC_PER_MSEC);
    dispatch_resume(idleTimer);
}
- (void)stopIdleTimer {
    if (idleTimer) {
        dispatch_source_cancel(idleTimer);
        dispatch_release(idleTimer);
        idleTimer = NULL;
    }
}
- (NSString *)shutdown {
    NSString *stopError = nil;
    [lock lock];
    closed = YES;
    BOOL alreadyStopped = streamStopped;
    frameReady = NULL;
    CMSampleBufferRef stale = pendingSample;
    pendingSample = NULL;
    [lock unlock];
    if (stale)
        CFRelease(stale);
    [[NSDistributedNotificationCenter defaultCenter] removeObserver:self];
    [[[NSWorkspace sharedWorkspace] notificationCenter] removeObserver:self];
    if (stream) {
        if (!alreadyStopped)
            stopError = bk_screen_stop_stream(stream, 5);
        [stream removeStreamOutput:self type:SCStreamOutputTypeScreen error:NULL];
        if (@available(macOS 13.0, *))
            if (audioEnabled)
                [stream removeStreamOutput:self type:SCStreamOutputTypeAudio error:NULL];
    }
    dispatch_sync(queue, ^{}); // no more capture callbacks may enqueue input
    dispatch_sync(encodeQueue, ^{
      [self stopIdleTimer];
      if (lastPixel) {
          CVPixelBufferRelease(lastPixel);
          lastPixel = NULL;
      }
    });
    if (encoder) {
        VTCompressionSessionInvalidate(encoder);
        CFRelease(encoder);
        encoder = NULL;
    }
    [stream release];
    stream = nil;
    return stopError;
}
- (void)dealloc {
    [damageGeometry release];
    [damageWindows release];
    [windowSnapshot release];
    if (verifiedRangeFormat)
        CFRelease(verifiedRangeFormat);
    [audioFailure release];
    [lock release];
    [frames release];
    [failure release];
    dispatch_release(queue);
    dispatch_release(encodeQueue);
    dispatch_release(windowQueue);
    [super dealloc];
}
@end

static BOOL bk_property(BKScreen *s, CFStringRef key, CFTypeRef value, NSString **error) {
    OSStatus status = VTSessionSetProperty(s->encoder, key, value);
    if (status)
        *error = [NSString stringWithFormat:@"VideoToolbox %@ failed: %d", key, (int)status];
    return !status;
}

static void bk_prepare_encoder(BKScreen *s, int bitrate, NSString **message) {
    // Default to Constrained Baseline; allow alternate H.264 profiles for decoder compatibility.
    // Keep frame reordering disabled independently of the selected profile.
    CFStringRef h264Profile = kVTProfileLevel_H264_ConstrainedBaseline_AutoLevel;
    switch (s->h264Profile) {
    case 1:
        h264Profile = kVTProfileLevel_H264_Baseline_AutoLevel;
        break;
    case 2:
        h264Profile = kVTProfileLevel_H264_Main_AutoLevel;
        break;
    case 3:
        h264Profile = kVTProfileLevel_H264_High_AutoLevel;
        break;
    }
    OSStatus status = bk_vt_create_hardware_session(
        s->width, s->height, s->codec == 1 ? kCMVideoCodecType_H264 : kCMVideoCodecType_HEVC,
        bk_screen_encoder_format(s), !s->disableLowLatency, bk_encode_output, s, &s->encoder,
        &s->encoderCreation);
    if (status)
        *message =
            [NSString stringWithFormat:@"hardware VideoToolbox creation failed: %d", (int)status];
    else {
        BOOL configured =
            bk_property(s, kVTCompressionPropertyKey_RealTime, kCFBooleanTrue, message) &&
            bk_property(s, kVTCompressionPropertyKey_AllowFrameReordering, kCFBooleanFalse,
                        message) &&
            bk_property(s, kVTCompressionPropertyKey_ProfileLevel,
                        s->codec == 1 ? h264Profile : kVTProfileLevel_HEVC_Main_AutoLevel, message);
        if (configured && s->rdpFullRange)
            configured = bk_property(s, kVTCompressionPropertyKey_ColorPrimaries,
                                     kCVImageBufferColorPrimaries_ITU_R_709_2, message) &&
                         bk_property(s, kVTCompressionPropertyKey_YCbCrMatrix,
                                     kCVImageBufferYCbCrMatrix_ITU_R_709_2, message);
        // The range correction preserves desktop RGB values. Do not require
        // VT's optional sRGB transfer-function property: older hardware rejects
        // it even when full-range NV12 and BT.709 encoding are supported.
        if (configured && bitrate > 0)
            configured = bk_property(s, kVTCompressionPropertyKey_AverageBitRate,
                                     (CFNumberRef) @((int64_t)bitrate * 1000), message);
        if (configured &&
            bk_property(s, kVTCompressionPropertyKey_ExpectedFrameRate, (CFNumberRef) @(s->fps),
                        message) &&
            bk_property(s, kVTCompressionPropertyKey_MaxKeyFrameInterval, (CFNumberRef) @(s->fps),
                        message)) {
            if (s->encoderCreation.low_latency) {
                // GameStream has no VT LTR acknowledgement or temporal-layer negotiation.
                // Keep low-latency rate control, but generate a single temporal layer with
                // short-term references for Windows hardware decoder interoperability.
                if (!bk_property(s, kVTCompressionPropertyKey_BaseLayerFrameRateFraction,
                                 (CFNumberRef) @1.0, message))
                    return;
                if (@available(macOS 12.0, *)) {
                    if (!bk_property(s, kVTCompressionPropertyKey_EnableLTR, kCFBooleanFalse,
                                     message))
                        return;
                }
            }
            if (s->codec == 1) {
                status = bk_h264_reference_buffers(s->encoder);
                if (status) {
                    *message =
                        [NSString stringWithFormat:@"VideoToolbox ReferenceBufferCount failed: %d",
                                                   (int)status];
                    return;
                }
            }
            status = VTCompressionSessionPrepareToEncodeFrames(s->encoder);
            if (status)
                *message =
                    [NSString stringWithFormat:@"VideoToolbox preparation failed: %d", (int)status];
        }
    }
}

static CGSize bk_screen_output_size(int sw, int sh, int w, int h, int codec, BOOL downscaleOnly,
                                    BOOL nativePixels, int maxW, int maxH) {
    if (nativePixels) {
        // Virtual desktops change their mode before capture. Chroma alignment
        // adds padding; it must never shrink or resample the source pixels.
        return CGSizeMake(codec ? (sw + 1) & ~1 : sw, codec ? (sh + 1) & ~1 : sh);
    }
    if (downscaleOnly) {
        // AVC420 padding must fit even when the Target ceiling is odd.
        if (codec == 1) { maxW &= ~1; maxH &= ~1; }
        if (maxW > 0) sw = MIN(sw, maxW);
        if (maxH > 0) sh = MIN(sh, maxH);
    }
    w = w > 0 ? w : sw;
    h = h > 0 ? h : sh;
    if (downscaleOnly && (w > sw || h > sh)) {
        w = sw;
        h = sh;
    }
    // Match the even RDP AVC420 canvas, retaining other formats' alignment.
    if (codec == 1) {
        w = (w + 1) & ~1;
        h = (h + 1) & ~1;
    } else if (codec) {
        w &= ~1;
        h &= ~1;
    }
    return CGSizeMake(w, h);
}

// Virtual display geometry is already verified before open. Preparing its
// encoder needs no SCDisplay object, so it can overlap SCK's asynchronous
// enumeration. No stream or callbacks exist until both operations finish.
static BKScreen *bk_screen_prepare_geometry(int source_width, int source_height, int w, int h, int fps, int codec,
    int bitrate, int disable_low_latency, int h264_profile, int encoder_buffer_frames,
    int rdp_full_range, int downscale_only, int native_pixels, int max_w, int max_h,
    bk_vt_creation_info *creation, NSString **message) {
    BKScreen *s = [BKScreen new];
    s->codec = codec;
    const char *timingFlag = getenv("ANYKVM_VIDEO_TIMING");
    s->timingEnabled = timingFlag && timingFlag[0] == '1' && timingFlag[1] == '\0';
    s->nativeCadence = fps == 0;
    // A nominal rate is needed for encoder hints and idle repeats.
    // Motion is driven directly by SCK callbacks, without this cap.
    s->fps = fps > 0 ? fps : 60;
    s->rdpFullRange = rdp_full_range != 0 && codec == 1;
    s->encoderBufferFrames = encoder_buffer_frames;
    s->sourceWidth = source_width;
    s->sourceHeight = source_height;
    CGSize output = bk_screen_output_size(s->sourceWidth, s->sourceHeight,
                                         w, h, codec, downscale_only, native_pixels, max_w, max_h);
    s->width = (int)output.width;
    s->height = (int)output.height;
    if (s->width < 2 || s->height < 2 || s->width > 8192 || s->height > 8192)
        *message = @"unsupported output dimensions";
    if ((codec == 1 || codec == 2) && !*message) {
        s->disableLowLatency = disable_low_latency != 0;
        s->h264Profile = h264_profile;
        bk_prepare_encoder(s, bitrate, message);
        if (creation)
            *creation = s->encoderCreation;
    }
    return s;
}

static BKScreen *bk_screen_prepare_source(unsigned int display_id, int w, int h, int fps, int codec,
    int bitrate, int disable_low_latency, int h264_profile, int encoder_buffer_frames,
    int rdp_full_range, int downscale_only, int native_pixels, int max_w, int max_h,
    bk_vt_creation_info *creation, NSString **message) {
    int source_width, source_height;
    // CGDisplayPixelsWide/High report logical size on Retina. Preserve the
    // source's backing pixels when no output dimensions were configured.
    CGDisplayModeRef mode = CGDisplayCopyDisplayMode(display_id);
    source_width = mode ? (int)CGDisplayModeGetPixelWidth(mode)
                          : (int)CGDisplayPixelsWide(display_id);
    source_height = mode ? (int)CGDisplayModeGetPixelHeight(mode)
                           : (int)CGDisplayPixelsHigh(display_id);
    if (mode)
        CGDisplayModeRelease(mode);
    return bk_screen_prepare_geometry(source_width, source_height, w, h, fps, codec,
        bitrate, disable_low_latency, h264_profile, encoder_buffer_frames,
        rdp_full_range, downscale_only, native_pixels, max_w, max_h, creation, message);
}

// If a display fails to open, the unclaimed future shuts down its own encoder.
// A dispatched block retains this holder until preparation has finished, even
// when Go has already cancelled its reference. No Go pointers escape the call.
@interface BKScreenPreparation : BKScreenResult {
  @public
    double prepareMS;
    BOOL cancelled;
}
@end
@implementation BKScreenPreparation
- (void)dealloc {
    if (value) [(BKScreen *)value shutdown];
    [super dealloc];
}
@end

void *bk_screen_prepare_virtual(int source_width, int source_height, int fps, int codec,
    int bitrate, int disable_low_latency, int h264_profile, int encoder_buffer_frames,
    int rdp_full_range) {
    BKScreenPreparation *result = [BKScreenPreparation new];
    dispatch_async(dispatch_get_global_queue(QOS_CLASS_USER_INTERACTIVE, 0), ^{
        @autoreleasepool {
            [result->condition lock];
            BOOL cancelled = result->cancelled;
            [result->condition unlock];
            if (cancelled) return;
            long long begin = bk_screen_host_ns();
            NSString *message = nil;
            BKScreen *screen = bk_screen_prepare_geometry(source_width, source_height,
                0, 0, fps, codec, bitrate, disable_low_latency, h264_profile,
                encoder_buffer_frames, rdp_full_range, 0, 1, 0, 0, NULL, &message);
            result->prepareMS = (bk_screen_host_ns() - begin) / 1e6;
            NSError *error = message ? [NSError errorWithDomain:@"AnyKVM.ScreenPreparation" code:1
                userInfo:@{NSLocalizedDescriptionKey: message}] : nil;
            [result finish:screen error:error];
            [screen release];
        }
    });
    return result;
}

void bk_screen_cancel_preparation(void *preparation) {
    if (!preparation) return;
    BKScreenPreparation *result = preparation;
    [result->condition lock];
    result->cancelled = YES;
    [result->condition unlock];
    dispatch_async(dispatch_get_global_queue(QOS_CLASS_USER_INTERACTIVE, 0), ^{
        @autoreleasepool { [(BKScreenPreparation *)preparation release]; }
    });
}

static BKScreen *bk_screen_take_preparation(void *preparation, BKScreenCancel *cancel,
    bk_vt_creation_info *creation, bk_screen_startup_info *startup, NSString **message) {
    BKScreenPreparation *result = preparation;
    BKScreen *screen = nil;
    if (![result waitWithCancel:cancel]) {
        *message = [cancel isCancelled] ? @"screen capture startup cancelled" : @"virtual encoder preparation timed out";
        bk_screen_cancel_preparation(result);
        return nil;
    } else {
        // Transfer the holder's +1 reference, preventing its destructor from
        // shutting down the encoder now owned by the capture session.
        screen = result->value;
        result->value = nil;
        if (result->error) *message = [[result->error.localizedDescription copy] autorelease];
        if (startup) startup->prepare_ms = result->prepareMS;
        if (creation && screen) *creation = screen->encoderCreation;
    }
    [result release];
    return screen;
}

@interface BKScreenEnumeration : BKScreenResult {
  @public
    long long startedNS, elapsedNS;
}
@end
@implementation BKScreenEnumeration
@end

void *bk_screen_begin_enumeration(void) {
    @autoreleasepool {
        if (@available(macOS 12.3, *)) {
            BKScreenEnumeration *result = [BKScreenEnumeration new];
            result->startedNS = bk_screen_host_ns();
            [SCShareableContent
                getShareableContentExcludingDesktopWindows:YES
                                       onScreenWindowsOnly:YES
                                         completionHandler:^(SCShareableContent *content, NSError *error) {
                    result->elapsedNS = bk_screen_host_ns() - result->startedNS;
                    [result finish:content error:error];
                }];
            return result;
        }
        return NULL;
    }
}

void bk_screen_cancel_enumeration(void *enumeration) {
    @autoreleasepool { [(BKScreenEnumeration *)enumeration release]; }
}

void *bk_screen_open_cancellable(int index, unsigned int display_id, int w, int h, int fps, int codec,
                     int bitrate, int hide, int preserve_aspect, int disable_low_latency,
                     int h264_profile, int encoder_buffer_frames, int rdp_full_range,
                     int capture_audio, int downscale_only, int native_pixels, int gpu_surface, int max_w, int max_h,
                     bk_vt_creation_info *creation, bk_screen_startup_info *startup, void *preparation, void *enumeration, void *cancel_ptr, char *error, int error_size) {
    @autoreleasepool {
        if (creation)
            *creation = (bk_vt_creation_info){0};
        if (startup) *startup = (bk_screen_startup_info){0};
        BKScreenCancel *cancel = (BKScreenCancel *)cancel_ptr;
        NSString *message = nil;
        BKScreen *s = nil;
        if (@available(macOS 12.3, *)) {
            if ([cancel isCancelled]) {
                message = @"screen capture startup cancelled";
            } else {
            BKScreenEnumeration *result = [(BKScreenEnumeration *)(enumeration
                ?: bk_screen_begin_enumeration()) autorelease];
            enumeration = NULL; // Transfer the caller's reference to this pool.
            if (preparation) {
                s = bk_screen_take_preparation(preparation, cancel, creation, startup, &message);
                preparation = NULL;
            } else if (native_pixels && display_id) {
                long long prepareBegin = bk_screen_host_ns();
                s = bk_screen_prepare_source(display_id, w, h, fps, codec, bitrate,
                    disable_low_latency, h264_profile, encoder_buffer_frames, rdp_full_range,
                    downscale_only, native_pixels, max_w, max_h, creation, &message);
                if (startup) startup->prepare_ms = (bk_screen_host_ns() - prepareBegin) / 1e6;
            }
            BOOL enumerated = [result waitWithCancel:cancel];
            if (startup && result) startup->enumeration_ms =
                (enumerated ? result->elapsedNS : bk_screen_host_ns() - result->startedNS) / 1e6;
            if (!enumerated)
                message = [cancel isCancelled] ? @"screen capture startup cancelled" : @"display enumeration timed out; check Screen Recording permission";
            else if (result->error)
                message = [result->error localizedDescription];
            else if (!message) {
                SCShareableContent *content = result->value;
                // Use CoreGraphics active display order, consistent with screen:N and cursor mapping.
                CGDirectDisplayID ids[32];
                uint32_t count = 0;
                if (!display_id) {
                    CGGetActiveDisplayList(32, ids, &count);
                    if (index >= 0 && (uint32_t)index < count) display_id = ids[index];
                }
                SCDisplay *display = nil;
                for (SCDisplay *d in content.displays)
                    if (d.displayID == display_id) {
                        display = d;
                        break;
                    }
                if (!display)
                    message = @"display index is unavailable";
                else {
                    if (!s) {
                        long long prepareBegin = bk_screen_host_ns();
                        s = bk_screen_prepare_source(display_id, w, h, fps, codec, bitrate,
                            disable_low_latency, h264_profile, encoder_buffer_frames, rdp_full_range,
                            downscale_only, native_pixels, max_w, max_h, creation, &message);
                        if (startup) startup->prepare_ms = (bk_screen_host_ns() - prepareBegin) / 1e6;
                    }
                    if (!message) {
                        s->damageDisplay = display_id;
                        SCContentFilter *filter =
                            [[[SCContentFilter alloc] initWithDisplay:display
                                                     excludingWindows:@[]] autorelease];
                        SCStreamConfiguration *config =
                            [[[SCStreamConfiguration alloc] init] autorelease];
                        config.width = s->width;
                        config.height = s->height;
                        config.minimumFrameInterval = fps > 0 ? CMTimeMake(1, fps) : kCMTimeZero;
                        config.queueDepth = codec == 2 ? 6 : 3;
                        // Direct GPU consumers can retain an active frame, the
                        // latest handoff, one pending native sample, and the previous
                        // comparison snapshot. Reserve one replacement surface.
                        if (gpu_surface && codec==0) config.queueDepth=5;
                        if (codec == 1 || codec == 2) {
                            int limit = encoder_buffer_frames > 0 ? encoder_buffer_frames : (codec == 2 ? 4 : 2);
                            // Reserve IOSurfaces for in-flight encoding, the latest
                            // pending sample and its replacement. Pending work is
                            // still one slot; pool starvation must not block capture.
                            config.queueDepth = MIN(8, MAX(3, limit + 2));
                        }
                        config.pixelFormat = bk_screen_capture_format(s);
                        if (codec == 3 || s->rdpFullRange)
                            config.colorMatrix = kCGDisplayStreamYCbCrMatrix_ITU_R_709_2;
                        if (s->rdpFullRange)
                            config.colorSpaceName = kCGColorSpaceSRGB;
                        config.showsCursor = !hide;
                        config.scalesToFit = !native_pixels;
                        // GameStream maps input using the padded source aspect. VNC/raw consumers
                        // retain their previous full-canvas scaling and coordinate mapping.
                        if (@available(macOS 14.0, *)) {
                            config.preservesAspectRatio = !native_pixels && preserve_aspect;
                            if (native_pixels) config.captureResolution = SCCaptureResolutionBest;
                        }
                        if (native_pixels) {
                            config.destinationRect = CGRectMake(0, 0, s->sourceWidth, s->sourceHeight);
                        } else if (preserve_aspect) {
                            double scale = fmin((double)s->width / s->sourceWidth,
                                                (double)s->height / s->sourceHeight);
                            int dw = (int)(s->sourceWidth * scale) & ~1,
                                dh = (int)(s->sourceHeight * scale) & ~1;
                            config.destinationRect =
                                CGRectMake((s->width - dw) / 2, (s->height - dh) / 2, dw, dh);
                        }
                        config.backgroundColor = CGColorGetConstantColor(kCGColorBlack);
                        if (@available(macOS 13.0, *)) {
                            config.capturesAudio = capture_audio != 0;
                            config.excludesCurrentProcessAudio = YES;
                            config.sampleRate = 48000;
                            config.channelCount = 2;
                        }
                        s->stream = [[SCStream alloc] initWithFilter:filter
                                                       configuration:config
                                                            delegate:s];
                        NSError *err = nil;
                        if (![s->stream addStreamOutput:s
                                                   type:SCStreamOutputTypeScreen
                                     sampleHandlerQueue:s->queue
                                                  error:&err])
                            message = [err localizedDescription] ?: @"cannot attach screen output";
                        else {
                            if (@available(macOS 13.0, *))
                                if (capture_audio) {
                                    s->audioEnabled =
                                        [s->stream addStreamOutput:s
                                                              type:SCStreamOutputTypeAudio
                                                sampleHandlerQueue:s->queue
                                                             error:&err];
                                    if (!s->audioEnabled)
                                        s->audioFailure = [[err localizedDescription] copy];
                                }
                            BKScreenResult *started = [[[BKScreenResult alloc] init] autorelease];
                            long long streamBegin = bk_screen_host_ns();
                            [s->stream startCaptureWithCompletionHandler:^(NSError *err) {
                              [started finish:nil error:err];
                            }];
                            if (![started waitWithCancel:cancel])
                                message = [cancel isCancelled] ? @"screen capture startup cancelled" : @"starting screen capture timed out";
                            else if (started->error)
                                message = [started->error localizedDescription];
                            if (startup) startup->stream_ms = (bk_screen_host_ns() - streamBegin) / 1e6;
                        }
                    }
                    if (!message) {
                        dispatch_sync(s->encodeQueue, ^{
                          [s startIdleTimer];
                        });
                        return s;
                    }
                }
            }
            }
        } else
            message = @"macOS 12.3 or later is required";
        bk_screen_cancel_enumeration(enumeration);
        bk_screen_cancel_preparation(preparation);
        // Prepared encoders also need cleanup if enumeration fails or the
        // requested display has not appeared in SCK's list.
        message = [[message copy] autorelease];
        [s shutdown];
        [s release];
        snprintf(error, error_size, "%s", [message UTF8String] ?: "cannot start screen capture");
        return NULL;
    }
}

void *bk_screen_open(int index, unsigned int display_id, int w, int h, int fps, int codec,
                     int bitrate, int hide, int preserve_aspect, int disable_low_latency,
                     int h264_profile, int encoder_buffer_frames, int rdp_full_range,
                     int capture_audio, int downscale_only, int native_pixels, int gpu_surface, int max_w, int max_h,
                     bk_vt_creation_info *creation, bk_screen_startup_info *startup, void *preparation, void *enumeration, char *error, int error_size) {
    return bk_screen_open_cancellable(index, display_id, w, h, fps, codec, bitrate, hide, preserve_aspect,
        disable_low_latency, h264_profile, encoder_buffer_frames, rdp_full_range, capture_audio,
        downscale_only, native_pixels, gpu_surface, max_w, max_h, creation, startup, preparation,
        enumeration, NULL, error, error_size);
}

int bk_screen_take_geometry_info(void *handle, void **lease, void **data, void **pixel, int *size,
                            int *w, int *h, int *sw, int *sh, int *content_rect, long long *age_ns,
                            long long *pts_us, const bk_h26x_nal **nals, size_t *nal_count,
                            char *error, int error_size) {
    @autoreleasepool {
        // Empty/error reads never return a previous frame's borrowed storage.
        *lease = NULL;
        *data = NULL;
        *pixel = NULL;
        *size = 0;
        if (pts_us) *pts_us = 0;
        if (nals) *nals = NULL;
        if (nal_count) *nal_count = 0;
        BKScreen *s = handle;
        [s->lock lock];
        if (s->failure) {
            snprintf(error, error_size, "%s", [s->failure UTF8String]);
            int result = s->rangeRejected ? -2 : -1;
            [s->lock unlock];
            return result;
        }
        if (![s->frames count]) {
            [s->lock unlock];
            return 0;
        }
        NSDictionary *entry = [s->frames[0] retain];
        [s->frames removeObjectAtIndex:0];
        *lease = entry;
        if (pts_us) *pts_us = [entry[@"pts"] longLongValue] / 1000;
        NSData *metadata = entry[@"nals"];
        if (nals) *nals = metadata.bytes;
        if (nal_count) *nal_count = metadata.length / sizeof(bk_h26x_nal);
        if (content_rect) {
            CGRect rect = [entry[@"rect"] rectValue];
            content_rect[0] = (int)rect.origin.x;
            content_rect[1] = (int)rect.origin.y;
            content_rect[2] = (int)rect.size.width;
            content_rect[3] = (int)rect.size.height;
        }
        *age_ns = CMTimeConvertScale(CMClockGetTime(CMClockGetHostTimeClock()), NSEC_PER_SEC,
                                     kCMTimeRoundingMethod_Default)
                      .value -
                  [entry[@"pts"] longLongValue];
        BKScreenPixel *buffer = entry[@"pixel"];
        *pixel = buffer ? (void *)buffer->pixel : NULL;
        NSData *frame = entry[@"data"];
        *data = frame ? (void *)[frame bytes] : NULL;
        int tag;
        *size =
            buffer ? (int)bk_pixel_layout(buffer->pixel, s->codec == 3, &tag) : (int)[frame length];
        *w = s->width;
        *h = s->height;
        *sw = s->sourceWidth;
        *sh = s->sourceHeight;
        [s->lock unlock];
        return 1;
    }
}
int bk_screen_take_geometry(void *handle, void **lease, void **data, void **pixel, int *size,
                            int *w, int *h, int *sw, int *sh, int *content_rect, long long *age_ns,
                            char *error, int error_size) {
    return bk_screen_take_geometry_info(handle, lease, data, pixel, size, w, h, sw, sh,
        content_rect, age_ns, NULL, NULL, NULL, error, error_size);
}
void bk_screen_release(void *lease) {
    [(id)lease release];
}

long long bk_screen_lease_pts(void *lease) {
    // Native CoreMedia host-clock playback time; independent of Go diagnostics.
    return [((NSDictionary *)lease)[@"pts"] longLongValue] / 1000;
}

void bk_screen_lease_timing(void *lease, long long *present, long long *display, long long *acquired,
                           long long *submitted, long long *completed, long long *now, int *repeated) {
    NSDictionary *entry = lease;
    bk_screen_frame_context timing = {0};
    NSValue *value = entry[@"timing"];
    if (value)
        [value getValue:&timing size:sizeof(timing)];
    // Never fall back to the encoder/playback PTS, which may have been advanced
    // for decoder ordering or synthesized for an idle repeat.
    *present = timing.present;
    *display = timing.display;
    *acquired = timing.acquired;
    *submitted = timing.submitted;
    *completed = timing.completed;
    *repeated = timing.repeated;
    *now = bk_screen_host_ns();
}

void bk_screen_lease_texture_timing(void *lease, long long *ready_start,
                                  long long *ready_end, long long *imported) {
    NSDictionary *entry = lease;
    bk_screen_frame_context timing = {0};
    NSValue *value = entry[@"timing"];
    if (value)
        [value getValue:&timing size:sizeof(timing)];
    *ready_start = timing.readyStart;
    *ready_end = timing.readyEnd;
    *imported = timing.imported;
}
int bk_screen_copy_pixel(void *pixel, int nv12, uint8_t *dest, size_t size) {
    @autoreleasepool {
        int tag;
        bk_pixel_layout(pixel, nv12, &tag);
        return bk_pixel_copy(pixel, tag, dest, size);
    }
}
// Compatibility API for native diagnostics. Production borrows the lease and
// copies directly into its final Go destination, or encodes its pixel buffer.
int bk_screen_read_geometry(void *handle, void **data, int *size, int *w, int *h, int *sw, int *sh,
                            int *content_rect, long long *age_ns, char *error, int error_size) {
    void *lease = NULL, *bytes = NULL, *pixel = NULL;
    int result = bk_screen_take_geometry(handle, &lease, &bytes, &pixel, size, w, h, sw, sh,
                                         content_rect, age_ns, error, error_size);
    if (result <= 0)
        return result;
    *data = malloc(*size);
    int ok = *data != NULL;
    if (ok && pixel)
        ok = bk_screen_copy_pixel(pixel, ((BKScreen *)handle)->codec == 3, *data, *size);
    else if (ok)
        memcpy(*data, bytes, *size);
    bk_screen_release(lease);
    if (!ok) {
        free(*data);
        *data = NULL;
        snprintf(error, error_size, "frame copy failed");
        return -1;
    }
    return 1;
}
int bk_screen_read(void *handle, void **data, int *size, int *w, int *h, int *sw, int *sh,
                   long long *age_ns, char *error, int error_size) {
    return bk_screen_read_geometry(handle, data, size, w, h, sw, sh, NULL, age_ns, error,
                                   error_size);
}
int bk_screen_close_checked(void *handle, char *error, int error_size) {
    @autoreleasepool {
        BKScreen *s = handle;
        NSString *message = [[s shutdown] retain];
        [s release];
        if (error && error_size > 0)
            snprintf(error, error_size, "%s", message.UTF8String ?: "");
        int ok = message == nil;
        [message release];
        return ok;
    }
}
void bk_screen_close(void *handle) {
    bk_screen_close_checked(handle, NULL, 0);
}

// Queried only when Go has received no frame for several seconds. A static
// screen with no outstanding encode is normal; pending encodes remain visible.
int bk_screen_idle_status(void *handle, char *detail, int size) {
    @autoreleasepool {
        BKScreen *s = handle;
        [s->lock lock];
        int expected =
            s->completeFrames > 0 && s->inFlight == 0 && !s->pendingSample &&
            !s->encodeWorkerScheduled && !s->failure &&
            (s->lastStatus == SCFrameStatusComplete || s->lastStatus == SCFrameStatusIdle);
        snprintf(
            detail, size,
            "ScreenCaptureKit callbacks=%llu complete=%llu submitted=%llu encoded=%llu pending=%d queued=%lu busy_drops=%llu queue_resets=%llu idle=%llu repeated=%llu status=%d rdp_full_range=%d range_verified=%d pending_input=%d replaced_input=%llu not_ready_drops=%llu",
            s->callbacks, s->completeFrames, s->submitted, s->encoded, s->inFlight,
            (unsigned long)s->frames.count, s->busyDrops, s->queueResets, s->idleFrames,
            s->repeatedFrames, s->lastStatus, s->rdpFullRange, s->rangeVerified,
            s->pendingSample != NULL, s->pendingReplaced, s->notReadyDrops);
        if (s->timingEnabled && s->encodeCallCount) {
            size_t used = strlen(detail);
            if (used < (size_t)size)
                snprintf(detail + used, size - used, " encode_api_ms=%.3f/%.3f(mean/max)",
                         (double)s->encodeCallTotalNS / s->encodeCallCount / NSEC_PER_MSEC,
                         (double)s->encodeCallMaxNS / NSEC_PER_MSEC);
        }
        if (s->windowMovesEnabled && s->windowQueries) {
            size_t used = strlen(detail);
            if (used < (size_t)size)
                snprintf(detail + used, size - used, " window_queries=%llu window_ms=%.3f/%.3f(mean/max) move_candidates=%llu window_count=%ld move_checks=%llu damage_valid=%llu damage_invalid=%llu dirty_rects=%llu/%llu/%llu(dict/value/bad)",
                    s->windowQueries, (double)s->windowQueryNS / s->windowQueries / NSEC_PER_MSEC,
                    (double)s->windowQueryMaxNS / NSEC_PER_MSEC, s->windowCandidates,
                    s->damageWindows ? (long)(s->damageWindows.length / sizeof(bk_screen_window)) : -1L,
                    s->windowMoveChecks, s->damageValidFrames, s->damageInvalidFrames,
                    s->dirtyDictRects, s->dirtyValueRects, s->dirtyBadRects);
        }
        [s->lock unlock];
        return expected;
    }
}

int bk_screen_request_keyframe(void *handle) {
    BKScreen *s = handle;
    [s->lock lock];
    if (s->closed || !s->encoder || s->failure) {
        [s->lock unlock];
        return 0;
    }
    BOOL alreadyRequested = s->forceIDR;
    s->forceIDR = YES;
    [s->lock unlock];
    if (!alreadyRequested)
        dispatch_async(s->encodeQueue, ^{
          @autoreleasepool {
              // A refresh must work even if the desktop remains completely unchanged.
              [s->lock lock];
              BOOL active = s->sourceAvailable && !s->pendingSample && !s->closed && !s->failure;
              [s->lock unlock];
              if (s->lastPixel && active)
                  [s encodePixel:s->lastPixel
                          atTime:CMClockGetTime(CMClockGetHostTimeClock())
                          repeat:YES];
          }
        });
    return 1;
}
