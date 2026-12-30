//go:build darwin && cgo

#import <Foundation/Foundation.h>
#import <CoreGraphics/CoreGraphics.h>
#include "virtual_display_darwin.h"
#include "virtual_desktop_darwin.h"
#include "mainloop_darwin.h"
#include <math.h>
#include <stdatomic.h>
#include <stdio.h>
#include <stdlib.h>
#include <unistd.h>

// Private CoreGraphics interfaces, resolved at runtime so ordinary screen
// capture continues to work when these classes are absent. Do not link private
// Objective-C class symbols. The ABI uses unsigned int sizes and double Hz.
@protocol BKVirtualDescriptor
@property(nonatomic) unsigned int vendorID, productID, serialNum;
@property(retain, nonatomic) NSString *name;
@property(nonatomic) CGSize sizeInMillimeters;
@property(nonatomic) unsigned int maxPixelsWide, maxPixelsHigh;
@property(nonatomic) CGPoint redPrimary, greenPrimary, bluePrimary, whitePoint;
@property(retain, nonatomic) dispatch_queue_t queue;
@end

@protocol BKVirtualMode
- (id)initWithWidth:(unsigned int)width height:(unsigned int)height refreshRate:(double)rate;
@end

@protocol BKVirtualSettings
@property(retain, nonatomic) NSArray *modes;
@property(nonatomic) unsigned int hiDPI;
@end

@protocol BKVirtualDisplay
@property(readonly, nonatomic) unsigned int displayID;
- (id)initWithDescriptor:(id)descriptor;
- (BOOL)applySettings:(id)settings;
@end

typedef struct {
    id<BKVirtualDisplay> display;
    id<BKVirtualSettings> settings;
    int width, height, fps, hidpi;
} bk_virtual_display;

// Use the run loop rather than a main-queue task: mode publication can itself
// need main-queue work while our synchronous C entry point pumps nested events.
static void on_display_thread(dispatch_block_t operation) {
    dispatch_semaphore_t done = dispatch_semaphore_create(0);
    CFRunLoopRef loop = CFRunLoopGetMain();
    CFRunLoopPerformBlock(loop, kCFRunLoopDefaultMode, ^{
        operation();
        dispatch_semaphore_signal(done);
    });
    CFRunLoopWakeUp(loop);
    dispatch_semaphore_wait(done, DISPATCH_TIME_FOREVER);
    dispatch_release(done);
}

static BOOL supports(Class cls, const SEL *selectors, size_t count) {
    if (!cls) return NO;
    for (size_t i = 0; i < count; i++) {
        if (![cls instancesRespondToSelector:selectors[i]]) return NO;
    }
    return YES;
}

int bk_virtual_display_available(void) {
    @autoreleasepool {
        SEL descriptor[] = {@selector(init), @selector(setVendorID:), @selector(setProductID:),
            @selector(setSerialNum:), @selector(setName:), @selector(setSizeInMillimeters:),
            @selector(setMaxPixelsWide:), @selector(setMaxPixelsHigh:), @selector(setQueue:),
            @selector(setRedPrimary:), @selector(setGreenPrimary:), @selector(setBluePrimary:), @selector(setWhitePoint:)};
        SEL display[] = {@selector(initWithDescriptor:), @selector(applySettings:), @selector(displayID)};
        SEL mode[] = {@selector(initWithWidth:height:refreshRate:)};
        SEL settings[] = {@selector(init), @selector(setModes:), @selector(setHiDPI:)};
        return bk_virtual_desktop_available()
            && supports(NSClassFromString(@"CGVirtualDisplayDescriptor"), descriptor, sizeof(descriptor)/sizeof(SEL))
            && supports(NSClassFromString(@"CGVirtualDisplay"), display, sizeof(display)/sizeof(SEL))
            && supports(NSClassFromString(@"CGVirtualDisplayMode"), mode, sizeof(mode)/sizeof(SEL))
            && supports(NSClassFromString(@"CGVirtualDisplaySettings"), settings, sizeof(settings)/sizeof(SEL));
    }
}

static int valid_size(int width, int height, int fps, int hidpi) {
    return width >= 2 && height >= 2 && width <= 8192 && height <= 8192 && fps >= 1 && fps <= 240
        && (hidpi == 0 || (hidpi == 1 && width >= 4 && height >= 4 && width % 2 == 0 && height % 2 == 0));
}

static int matches(CGDisplayModeRef mode, int width, int height, int fps, int hidpi) {
    int scale = hidpi ? 2 : 1;
    // All advertised modes belong to this handle and use the requested rate.
    // CoreGraphics can report an unspecified (zero) nominal refresh rate;
    // preserve that configured rate without accepting a different positive Hz.
    double rate = mode ? CGDisplayModeGetRefreshRate(mode) : -1;
    return mode && CGDisplayModeGetWidth(mode) == (size_t)(width / scale) && CGDisplayModeGetHeight(mode) == (size_t)(height / scale)
        && CGDisplayModeGetPixelWidth(mode) == (size_t)width && CGDisplayModeGetPixelHeight(mode) == (size_t)height
        && (rate == 0 || fabs(rate - fps) < 0.5);
}

typedef struct {
    int active, width, height, pixel_width, pixel_height, candidates, selections, enables, configuring;
    unsigned int notifications, flags;
    double refresh_rate;
    CGError select_error, enable_error, refresh_error;
} bk_mode_wait;

typedef struct {
    CGDirectDisplayID display;
    _Atomic unsigned int completions, flags;
    _Atomic int configuring;
} bk_mode_observer;

static void display_reconfigured(CGDirectDisplayID display, CGDisplayChangeSummaryFlags flags, void *context) {
    bk_mode_observer *observer = context;
    if (display != observer->display) return;
    atomic_store(&observer->flags, flags);
    if (flags & kCGDisplayBeginConfigurationFlag) {
        atomic_store(&observer->configuring, 1);
    } else {
        atomic_store(&observer->configuring, 0);
        atomic_fetch_add(&observer->completions, 1);
    }
}

// Display notifications must be processed while waiting for publication.
// Sleeping on the event thread prevents CoreGraphics from updating its state.
static void process_display_events(void) {
    if (CFRunLoopRunInMode(kCFRunLoopDefaultMode, 0.02, true) == kCFRunLoopRunFinished)
        usleep(20000); // A bare fixture/CLI run loop may have no sources.
}

// Mode reads alone can keep seeing the process's pre-hot-plug cache. Refresh
// the active list before reading the owned ID; never substitute another screen.
static CGError refresh_display_cache(CGDirectDisplayID display, int *listed) {
    CGDirectDisplayID ids[64]; uint32_t count = 0;
    CGError status = CGGetActiveDisplayList(64, ids, &count);
    if (listed) {
        *listed = 0;
        for (uint32_t i = 0; !status && i < count; i++) {
            if (ids[i] == display) *listed = 1;
        }
    }
    return status;
}

// WindowServer may publish the display/mode after applySettings returns. Poll
// only this ID, with a deadline; never fall back to display index zero.
static int wait_for_mode(bk_virtual_display *d, int width, int height, int fps, int hidpi,
    bk_mode_observer *observer, unsigned int before, bk_mode_wait *out) {
    CFAbsoluteTime started = CFAbsoluteTimeGetCurrent(), deadline = started + 3;
    CFAbsoluteTime stable_since = -1;
    bk_mode_wait observed = {0};
    do {
        CFAbsoluteTime now = CFAbsoluteTimeGetCurrent();
        CGDirectDisplayID displayID = d->display.displayID;
        observed.notifications = atomic_load(&observer->completions) - before;
        observed.flags = atomic_load(&observer->flags);
        int listed = 0;
        observed.refresh_error = refresh_display_cache(displayID, &listed);
        CGDisplayModeRef current = CGDisplayCopyDisplayMode(displayID);
        observed.active = CGDisplayIsActive(displayID) && (observed.refresh_error || listed);
        observed.width = current ? (int)CGDisplayModeGetWidth(current) : 0;
        observed.height = current ? (int)CGDisplayModeGetHeight(current) : 0;
        observed.pixel_width = current ? (int)CGDisplayModeGetPixelWidth(current) : 0;
        observed.pixel_height = current ? (int)CGDisplayModeGetPixelHeight(current) : 0;
        observed.refresh_rate = current ? CGDisplayModeGetRefreshRate(current) : 0;
        int configuring = observed.configuring = atomic_load(&observer->configuring);
        int ready = !configuring && observed.active && matches(current, width, height, fps, hidpi);
        if (current) CGDisplayModeRelease(current);
        if (ready) {
            if (stable_since < 0) stable_since = now;
            if (now - stable_since >= 0.04) { if (out) *out = observed; return 1; }
        } else stable_since = -1;

        // A newly published virtual output can initially be disabled. Enable
        // only this owned ID, once, after its configuration has completed.
        if (!configuring && observed.notifications && !observed.active && observed.width && !observed.enables) {
            observed.enables++;
            observed.enable_error = bk_virtual_desktop_enable_display(displayID);
            process_display_events();
            continue;
        }
        // hiDPI advertises Retina variants; it does not guarantee that macOS
        // selects one. Choose only an exact mode on our own display ID.
        // Do not select against the registration stub while applySettings is
        // still publishing. Apple's completion callback guarantees CG state is
        // updated. Select at most once, then only observe the result.
        if (!ready && observed.active && !configuring && observed.notifications && !observed.selections) {
            const void *keys[] = {kCGDisplayShowDuplicateLowResolutionModes};
            const void *values[] = {kCFBooleanTrue};
            CFDictionaryRef options = CFDictionaryCreate(NULL, keys, values, 1,
                &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
            CFArrayRef modes = CGDisplayCopyAllDisplayModes(displayID, options);
            if (options) CFRelease(options);
            observed.candidates = modes ? (int)CFArrayGetCount(modes) : 0;
            for (CFIndex i = 0; modes && i < CFArrayGetCount(modes); i++) {
                CGDisplayModeRef mode = (CGDisplayModeRef)CFArrayGetValueAtIndex(modes, i);
                if (matches(mode, width, height, fps, hidpi)) {
                    observed.selections++;
                    observed.select_error = CGDisplaySetDisplayMode(displayID, mode, NULL);
                    break;
                }
            }
            if (modes) CFRelease(modes);
        }
        process_display_events();
    } while (CFAbsoluteTimeGetCurrent() < deadline);
    if (out) *out = observed;
    return 0;
}

int bk_virtual_display_set(void *handle, int width, int height, int fps, int hidpi, char *error, int error_size) {
    if (![NSThread isMainThread]) {
        if (!bk_mainloop_active()) {
            snprintf(error, error_size, "virtual display configuration requires the running macOS main event loop");
            return 0;
        }
        __block int result;
        on_display_thread(^{
            result = bk_virtual_display_set(handle, width, height, fps, hidpi, error, error_size);
        });
        return result;
    }
    bk_virtual_display *d = handle;
    if (!d || !valid_size(width, height, fps, hidpi)) {
        snprintf(error, error_size, "invalid virtual display dimensions, refresh rate or density");
        return 0;
    }
    @autoreleasepool {
        id<BKVirtualSettings> settings = nil;
        id<BKVirtualMode> mode = nil;
        id<BKVirtualMode> logicalMode = nil;
        bk_mode_observer observer = {.display = d->display.displayID};
        int observing = 0;
        int success = 0;
        @try {
            if (d->settings && width == d->width && height == d->height && fps == d->fps && hidpi == d->hidpi) {
                refresh_display_cache(d->display.displayID, NULL);
                CGDisplayModeRef current = CGDisplayCopyDisplayMode(d->display.displayID);
                int ready = CGDisplayIsActive(d->display.displayID) && matches(current, width, height, fps, hidpi);
                if (current) CGDisplayModeRelease(current);
                if (ready) return 1;
            }
            settings = [[NSClassFromString(@"CGVirtualDisplaySettings") alloc] init];
            int scale = hidpi ? 2 : 1;
            mode = [(id<BKVirtualMode>)[NSClassFromString(@"CGVirtualDisplayMode") alloc]
                initWithWidth:width height:height refreshRate:fps];
            if (!settings || !mode) {
                snprintf(error, error_size, "cannot allocate virtual display settings");
            } else {
                settings.hiDPI = hidpi;
                settings.modes = @[mode];
                // Advertise the physical anchor as well as the logical mode.
                // A logical-only list can expose just a low-resolution 1x
                // mode on newer macOS rather than the requested Retina mode.
                if (hidpi) {
                    logicalMode = [(id<BKVirtualMode>)[NSClassFromString(@"CGVirtualDisplayMode") alloc]
                        initWithWidth:width / 2 height:height / 2 refreshRate:fps];
                    if (logicalMode) settings.modes = @[mode, logicalMode];
                }
                bk_mode_wait observed = {0};
                CGError registration = CGDisplayRegisterReconfigurationCallback(display_reconfigured, &observer);
                observing = registration == kCGErrorSuccess;
                unsigned int before = atomic_load(&observer.completions);
                if (!observing) {
                    snprintf(error, error_size, "cannot observe virtual display configuration (CGError=%d)", registration);
                } else if (![d->display applySettings:settings]) {
                    snprintf(error, error_size, "CoreGraphics rejected virtual display settings");
                } else if (!wait_for_mode(d, width, height, fps, hidpi, &observer, before, &observed)) {
                    const char *phase = !observed.notifications || observed.configuring ? "publication" :
                        !observed.active ? "activation" : !observed.selections ? "mode-list" : "verification";
                    snprintf(error, error_size, "virtual display %u did not activate %dx%d@%d (%dx) within 3 seconds; phase=%s active=%d logical=%dx%d pixels=%dx%d reported_hz=%.3f modes=%d selections=%d select_error=%d enables=%d enable_error=%d refresh_error=%d notifications=%u flags=0x%x",
                        d->display.displayID, width, height, fps, scale, phase, observed.active, observed.width, observed.height,
                        observed.pixel_width, observed.pixel_height, observed.refresh_rate, observed.candidates,
                        observed.selections, observed.select_error, observed.enables, observed.enable_error,
                        observed.refresh_error, observed.notifications, observed.flags);
                } else {
                    success = 1;
                }
            }
            if (success) {
                [(id)d->settings release];
                d->settings = settings;
                settings = nil;
                d->width = width; d->height = height; d->fps = fps; d->hidpi = hidpi;
            } else if (d->settings && observing) {
                // Roll back to the previous settings; never re-submit the
                // failed request or repeat its mode selection.
                unsigned int before = atomic_load(&observer.completions);
                [d->display applySettings:d->settings];
                wait_for_mode(d, d->width, d->height, d->fps, d->hidpi, &observer, before, NULL);
            }
        } @catch (NSException *exception) {
            snprintf(error, error_size, "virtual display settings failed: %s", exception.reason.UTF8String);
        } @finally {
            if (observing) CGDisplayRemoveReconfigurationCallback(display_reconfigured, &observer);
            [(id)mode release];
            [(id)logicalMode release];
            [(id)settings release];
        }
        return success;
    }
}

void *bk_virtual_display_open(int width, int height, int fps, int hidpi, char *error, int error_size) {
    // The display's creator, subsequent mode operations and event delivery
    // share the process's continuously running main thread, including when
    // remote clients disconnect and the display is retained for reuse.
    if (![NSThread isMainThread]) {
        if (!bk_mainloop_active()) {
            snprintf(error, error_size, "virtual display creation requires the running macOS main event loop");
            return NULL;
        }
        __block void *result;
        on_display_thread(^{
            result = bk_virtual_display_open(width, height, fps, hidpi, error, error_size);
        });
        return result;
    }
    if (error_size > 0) error[0] = 0;
    if (!valid_size(width, height, fps, hidpi)) {
        snprintf(error, error_size, "invalid virtual display dimensions, refresh rate or density");
        return NULL;
    }
    if (!bk_virtual_display_available()) {
        snprintf(error, error_size, "private CoreGraphics virtual display API is unavailable on this macOS version");
        return NULL;
    }
    bk_virtual_display *d = calloc(1, sizeof(*d));
    if (!d) { snprintf(error, error_size, "out of memory"); return NULL; }
    @autoreleasepool {
        id<BKVirtualDescriptor> descriptor = nil;
        @try {
            descriptor = [[NSClassFromString(@"CGVirtualDisplayDescriptor") alloc] init];
            descriptor.name = @"AnyKVM Virtual Display";
            descriptor.queue = dispatch_get_global_queue(QOS_CLASS_USER_INITIATED, 0);
            // Nonzero vendor/product and a unique serial are required by newer
            // macOS releases and keep simultaneously configured targets distinct.
            descriptor.vendorID = BK_VIRTUAL_DISPLAY_VENDOR_ID;
            descriptor.productID = arc4random_uniform(65534) + 1;
            descriptor.serialNum = arc4random_uniform(UINT32_MAX - 1) + 1;
            descriptor.maxPixelsWide = 8192;
            descriptor.maxPixelsHigh = 8192;
            descriptor.sizeInMillimeters = CGSizeMake(width * 25.4 / (hidpi ? 192 : 96), height * 25.4 / (hidpi ? 192 : 96));
            descriptor.redPrimary = CGPointMake(0.64, 0.33);
            descriptor.greenPrimary = CGPointMake(0.30, 0.60);
            descriptor.bluePrimary = CGPointMake(0.15, 0.06);
            descriptor.whitePoint = CGPointMake(0.3127, 0.3290);
            d->display = [(id<BKVirtualDisplay>)[NSClassFromString(@"CGVirtualDisplay") alloc] initWithDescriptor:descriptor];
            if (!d->display || !d->display.displayID) {
                snprintf(error, error_size, "cannot create a virtual display in the current WindowServer session");
            } else if (bk_virtual_display_set(d, width, height, fps, hidpi, error, error_size)) {
                return d;
            }
        } @catch (NSException *exception) {
            snprintf(error, error_size, "virtual display creation failed: %s", exception.reason.UTF8String);
        } @finally {
            [(id)descriptor release];
        }
    }
    // Return even a partial object so the caller can restore its snapshot and
    // transfer disposal to the background without blocking on private dealloc.
    return d;
}

uint32_t bk_virtual_display_id(void *handle) {
    return handle ? ((bk_virtual_display *)handle)->display.displayID : 0;
}

int bk_virtual_display_current(void *handle, bk_display_mode *out) {
    if (![NSThread isMainThread]) {
        if (!bk_mainloop_active()) return 0;
        __block int result;
        on_display_thread(^{ result = bk_virtual_display_current(handle, out); });
        return result;
    }
    if (!handle || !out) return 0;
    refresh_display_cache(bk_virtual_display_id(handle), NULL);
    CGDisplayModeRef mode = CGDisplayCopyDisplayMode(bk_virtual_display_id(handle));
    if (!mode) return 0;
    *out = (bk_display_mode){
        .width = (int)CGDisplayModeGetWidth(mode), .height = (int)CGDisplayModeGetHeight(mode),
        .pixel_width = (int)CGDisplayModeGetPixelWidth(mode), .pixel_height = (int)CGDisplayModeGetPixelHeight(mode),
        .refresh_rate = CGDisplayModeGetRefreshRate(mode), .usable = CGDisplayModeIsUsableForDesktopGUI(mode)};
    bk_virtual_display *d = handle;
    if (out->refresh_rate == 0 && d->settings && matches(mode, d->width, d->height, d->fps, d->hidpi))
        out->refresh_rate = d->fps;
    CGDisplayModeRelease(mode);
    return out->width > 0 && out->height > 0;
}

void bk_virtual_display_release(void *handle) {
    bk_virtual_display *d = handle;
    if (!d) return;
    uint32_t display_id = d->display ? d->display.displayID : 0;
    if (display_id) bk_virtual_desktop_mark_retiring(display_id);
    // Transfer the existing +1 references, without keeping the Go/native
    // handle alive. Under MRC, __block avoids an additional block retain.
    __block id settings = (id)d->settings, display = (id)d->display;
    free(d);
    dispatch_async(dispatch_get_global_queue(QOS_CLASS_USER_INITIATED, 0), ^{
        @autoreleasepool {
            [settings release]; settings = nil;
            [display release]; display = nil;
        }
    });
}
