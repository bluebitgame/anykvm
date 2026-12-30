// All display API calls and private classes are replaced below. This fixture
// never creates a WindowServer display or changes the user's desktop.
#import <Foundation/Foundation.h>
#import <CoreGraphics/CoreGraphics.h>
#include "../virtual_display_darwin.h"
#include "../virtual_desktop_darwin.h"
#include <assert.h>
#include <stdatomic.h>
#include <string.h>
#include <unistd.h>

static Class fixture_class(NSString *name);
static CGDisplayModeRef fixture_current(CGDirectDisplayID display);
static void fixture_release(CGDisplayModeRef mode);
static size_t fixture_width(CGDisplayModeRef mode);
static size_t fixture_height(CGDisplayModeRef mode);
static size_t fixture_pixel_width(CGDisplayModeRef mode);
static size_t fixture_pixel_height(CGDisplayModeRef mode);
static double fixture_rate(CGDisplayModeRef mode);
static bool fixture_usable(CGDisplayModeRef mode);
static bool fixture_active(CGDirectDisplayID display);
static CGError fixture_active_list(uint32_t, CGDirectDisplayID *, uint32_t *);
static CFArrayRef fixture_modes(CGDirectDisplayID display, CFDictionaryRef options);
static CGError fixture_set(CGDirectDisplayID display, CGDisplayModeRef mode, CFDictionaryRef options);
static CGError fixture_register(CGDisplayReconfigurationCallBack callback, void *context);
static CGError fixture_unregister(CGDisplayReconfigurationCallBack callback, void *context);
static SInt32 fixture_runloop(CFRunLoopMode mode, CFTimeInterval duration, Boolean return_after_source);
static CFAbsoluteTime fixture_time(void);
static int fixture_sleep(useconds_t);

#define NSClassFromString fixture_class
#define CGDisplayCopyDisplayMode fixture_current
#define CGDisplayModeRelease fixture_release
#define CGDisplayModeGetWidth fixture_width
#define CGDisplayModeGetHeight fixture_height
#define CGDisplayModeGetPixelWidth fixture_pixel_width
#define CGDisplayModeGetPixelHeight fixture_pixel_height
#define CGDisplayModeGetRefreshRate fixture_rate
#define CGDisplayModeIsUsableForDesktopGUI fixture_usable
#define CGDisplayIsActive fixture_active
#define CGGetActiveDisplayList fixture_active_list
#define CGDisplayCopyAllDisplayModes fixture_modes
#define CGDisplaySetDisplayMode fixture_set
#define CGDisplayRegisterReconfigurationCallback fixture_register
#define CGDisplayRemoveReconfigurationCallback fixture_unregister
#define CFRunLoopRunInMode fixture_runloop
#define CFAbsoluteTimeGetCurrent fixture_time
#define usleep fixture_sleep
#include "../virtual_display_darwin.m"

typedef struct { size_t w, h, pw, ph; double hz; } FixtureMode;
static FixtureMode current_mode, available_modes[8];
static int available_count, missing_class, reject_settings, reject_create, selections;
static _Atomic int live_displays;
static dispatch_semaphore_t stalled_release;
static const CGDirectDisplayID fixture_id = 123456;
static double clock_now;
static int keep_old_mode, empty_mode_lists, missing_mode_reads, unset_rate, disabled_output, enables;
static int ignore_selections, overwrite_selection, overwrite_countdown, wrong_rate_on_next_apply;
static int stale_mode_cache, cache_refreshes, persistent_placeholder, settings_applications;
static int defer_publication, pending_publication;
static CGDisplayReconfigurationCallBack reconfiguration_callback;
static void *reconfiguration_context;
static FixtureMode published_mode;
static FixtureMode overwritten_mode;

// Display topology is tested separately with all CoreGraphics calls mocked.
int bk_virtual_desktop_available(void) { return 1; }
int bk_mainloop_active(void) { return 1; }
void bk_virtual_desktop_mark_retiring(uint32_t display) { (void)display; }
int bk_virtual_desktop_enable_display(uint32_t display) {
    assert(display == fixture_id); enables++; disabled_output = 0; return kCGErrorSuccess;
}
@interface FixtureDescriptor : NSObject <BKVirtualDescriptor>
@property(nonatomic) unsigned int vendorID, productID, serialNum;
@property(retain, nonatomic) NSString *name;
@property(nonatomic) CGSize sizeInMillimeters;
@property(nonatomic) unsigned int maxPixelsWide, maxPixelsHigh;
@property(nonatomic) CGPoint redPrimary, greenPrimary, bluePrimary, whitePoint;
@property(retain, nonatomic) dispatch_queue_t queue;
@end
@implementation FixtureDescriptor
- (void)dealloc { [_name release]; if (_queue) dispatch_release(_queue); [super dealloc]; }
@end

@interface FixtureVirtualMode : NSObject <BKVirtualMode>
@property(nonatomic) unsigned int width, height;
@property(nonatomic) double rate;
@end
@implementation FixtureVirtualMode
- (id)initWithWidth:(unsigned int)width height:(unsigned int)height refreshRate:(double)rate {
    if ((self = [super init])) { _width = width; _height = height; _rate = rate; }
    return self;
}
@end

@interface FixtureSettings : NSObject <BKVirtualSettings>
@property(retain, nonatomic) NSArray *modes;
@property(nonatomic) unsigned int hiDPI;
@end
@implementation FixtureSettings
- (void)dealloc { [_modes release]; [super dealloc]; }
@end

@interface FixtureDisplay : NSObject <BKVirtualDisplay>
@end
@implementation FixtureDisplay
- (id)initWithDescriptor:(FixtureDescriptor *)descriptor {
    if ((self = [super init])) {
        if (reject_create) { [self release]; return nil; }
        assert(descriptor.vendorID && descriptor.productID && descriptor.serialNum);
        assert(descriptor.maxPixelsWide == 8192 && descriptor.maxPixelsHigh == 8192);
        live_displays++;
    }
    return self;
}
- (unsigned int)displayID { return fixture_id; }
- (BOOL)applySettings:(FixtureSettings *)settings {
    settings_applications++;
    if (reject_settings) { reject_settings--; return NO; }
    assert(settings.modes.count > 0);
    available_count = 0;
    for (FixtureVirtualMode *mode in settings.modes) {
        double rate = wrong_rate_on_next_apply ? 30 : mode.rate;
        FixtureMode physical = {mode.width, mode.height, mode.width, mode.height, rate};
        available_modes[available_count++] = physical;
        if (settings.hiDPI) {
            available_modes[available_count++] = (FixtureMode){mode.width / 2, mode.height / 2, mode.width, mode.height, rate};
        }
    }
    if (!keep_old_mode) current_mode = available_modes[0]; // hiDPI alone must not imply 2x selection.
    if (persistent_placeholder) {
        current_mode = (FixtureMode){1, 1, 1, 1, 60};
        available_modes[available_count++] = current_mode;
    }
    if (defer_publication) {
        defer_publication = 0;
        published_mode = current_mode;
        current_mode = (FixtureMode){1, 1, 1, 1, 60};
        pending_publication = 1;
    } else if (reconfiguration_callback) {
        reconfiguration_callback(fixture_id, kCGDisplaySetModeFlag, reconfiguration_context);
    }
    wrong_rate_on_next_apply = 0;
    return YES;
}
- (void)dealloc {
    if (stalled_release) dispatch_semaphore_wait(stalled_release, DISPATCH_TIME_FOREVER);
    if (!reject_create) live_displays--;
    [super dealloc];
}
@end

static Class fixture_class(NSString *name) {
    if (missing_class) return Nil;
    if ([name isEqualToString:@"CGVirtualDisplayDescriptor"]) return [FixtureDescriptor class];
    if ([name isEqualToString:@"CGVirtualDisplayMode"]) return [FixtureVirtualMode class];
    if ([name isEqualToString:@"CGVirtualDisplaySettings"]) return [FixtureSettings class];
    if ([name isEqualToString:@"CGVirtualDisplay"]) return [FixtureDisplay class];
    abort();
}
static CGDisplayModeRef fixture_current(CGDirectDisplayID display) {
    assert(display == fixture_id);
    if (missing_mode_reads > 0) { missing_mode_reads--; return NULL; }
    if (overwrite_countdown && --overwrite_countdown == 0) current_mode = overwritten_mode;
    FixtureMode *copy = malloc(sizeof(*copy));
    *copy = stale_mode_cache ? (FixtureMode){1, 1, 1, 1, 60} : current_mode;
    return (CGDisplayModeRef)copy;
}
static void fixture_release(CGDisplayModeRef mode) { free((void *)mode); }
static size_t fixture_width(CGDisplayModeRef mode) { return ((FixtureMode *)mode)->w; }
static size_t fixture_height(CGDisplayModeRef mode) { return ((FixtureMode *)mode)->h; }
static size_t fixture_pixel_width(CGDisplayModeRef mode) { return ((FixtureMode *)mode)->pw; }
static size_t fixture_pixel_height(CGDisplayModeRef mode) { return ((FixtureMode *)mode)->ph; }
static double fixture_rate(CGDisplayModeRef mode) { return unset_rate ? 0 : ((FixtureMode *)mode)->hz; }
static bool fixture_usable(CGDisplayModeRef mode) { return mode != NULL; }
static bool fixture_active(CGDirectDisplayID display) { return display == fixture_id && live_displays > 0 && !disabled_output; }
static CGError fixture_active_list(uint32_t capacity, CGDirectDisplayID *ids, uint32_t *count) {
    cache_refreshes++; stale_mode_cache = 0;
    *count = live_displays > 0 && !disabled_output ? 1 : 0;
    if (*count && capacity && ids) ids[0] = fixture_id;
    return kCGErrorSuccess;
}
static CFArrayRef fixture_modes(CGDirectDisplayID display, CFDictionaryRef options) {
    assert(display == fixture_id); (void)options;
    if (empty_mode_lists > 0) { empty_mode_lists--; return NULL; }
    const void *values[8];
    for (int i = 0; i < available_count; i++) values[i] = &available_modes[i];
    return CFArrayCreate(NULL, values, available_count, NULL);
}
static CGError fixture_set(CGDirectDisplayID display, CGDisplayModeRef mode, CFDictionaryRef options) {
    assert(display == fixture_id); (void)options;
    selections++;
    if (persistent_placeholder) return kCGErrorSuccess;
    if (ignore_selections > 0) { ignore_selections--; return kCGErrorSuccess; }
    if (overwrite_selection) {
        overwrite_selection = 0;
        overwritten_mode = current_mode;
        overwrite_countdown = 2;
    }
    current_mode = *(FixtureMode *)mode;
    return kCGErrorSuccess;
}

static CGError fixture_register(CGDisplayReconfigurationCallBack callback, void *context) {
    assert(!reconfiguration_callback && [NSThread isMainThread]);
    reconfiguration_callback = callback; reconfiguration_context = context;
    return kCGErrorSuccess;
}
static CGError fixture_unregister(CGDisplayReconfigurationCallBack callback, void *context) {
    assert(reconfiguration_callback == callback && reconfiguration_context == context);
    reconfiguration_callback = NULL; reconfiguration_context = NULL;
    return kCGErrorSuccess;
}
static SInt32 fixture_runloop(CFRunLoopMode mode, CFTimeInterval duration, Boolean return_after_source) {
    (void)mode; (void)return_after_source;
    clock_now += duration;
    if (pending_publication) {
        // The initial 1x1 registration mode must never be selected before
        // notification delivery. Pumping events publishes it without a retry.
        assert(reconfiguration_callback);
        current_mode = published_mode;
        pending_publication = 0;
        reconfiguration_callback(fixture_id, kCGDisplaySetModeFlag, reconfiguration_context);
    }
    return kCFRunLoopRunTimedOut;
}

static CFAbsoluteTime fixture_time(void) { return clock_now; }
static int fixture_sleep(useconds_t micros) { clock_now += micros / 1000000.0; return 0; }

static void fixture_wait_live(int expected) {
    NSDate *deadline = [NSDate dateWithTimeIntervalSinceNow:2];
    while (live_displays != expected && [deadline timeIntervalSinceNow] > 0)
        [NSThread sleepForTimeInterval:0.001];
    assert(live_displays == expected);
}

static void fixture_close(void *handle) {
    bk_virtual_display_release(handle);
    fixture_wait_live(0);
}

int main(void) {
    @autoreleasepool {
        char error[512] = {0};
        missing_class = 1;
        assert(!bk_virtual_display_available());
        assert(!bk_virtual_display_open(1920, 1080, 60, 0, error, sizeof(error)));
        assert(strstr(error, "unavailable"));
        missing_class = 0;
        assert(bk_virtual_display_available());
        assert(!bk_virtual_display_open(9000, 1080, 60, 0, error, sizeof(error)));
        assert(!bk_virtual_display_open(1920, 1080, 241, 0, error, sizeof(error)));
        reject_create = 1;
        void *partial = bk_virtual_display_open(1920, 1080, 60, 0, error, sizeof(error));
        assert(partial && error[0] && bk_virtual_display_id(partial) == 0);
        fixture_close(partial);
        reject_create = 0;
        assert(live_displays == 0);
        void *d = bk_virtual_display_open(1920, 1080, 60, 0, error, sizeof(error));
        assert(d && live_displays == 1 && bk_virtual_display_id(d) == fixture_id);
        assert(selections == 0);
        // RDP window sizes need not be standard modes or have an even height.
        assert(bk_virtual_display_set(d, 2560, 1369, 60, 0, error, sizeof(error)));
        bk_display_mode actual;
        assert(bk_virtual_display_current(d, &actual));
        assert(actual.width == 2560 && actual.height == 1369 && actual.pixel_width == 2560 && actual.pixel_height == 1369);
        assert(bk_virtual_display_id(d) == fixture_id && live_displays == 1 && selections == 0);
        assert(bk_virtual_display_set(d, 1920, 969, 60, 0, error, sizeof(error)));
        assert(bk_virtual_display_current(d, &actual) && actual.width == 1920 && actual.height == 969);
        assert(bk_virtual_display_set(d, 2560, 1440, 120, 1, error, sizeof(error)));
        assert(bk_virtual_display_current(d, &actual));
        assert(actual.width == 1280 && actual.height == 720 && actual.pixel_width == 2560 && actual.pixel_height == 1440 && actual.refresh_rate == 120);
        int selected = selections;
        assert(bk_virtual_display_set(d, 2560, 1440, 120, 1, error, sizeof(error)));
        assert(selections == selected); // An identical request is a no-op.
        reject_settings = 1;
        assert(!bk_virtual_display_set(d, 1080, 1920, 60, 0, error, sizeof(error)));
        assert(strstr(error, "rejected"));
        assert(bk_virtual_display_current(d, &actual) && actual.pixel_width == 2560 && actual.width == 1280);
        assert(bk_virtual_display_set(d, 1080, 1920, 30, 0, error, sizeof(error)));
        assert(bk_virtual_display_current(d, &actual) && actual.pixel_width == 1080 && actual.pixel_height == 1920 && actual.refresh_rate == 30);
        // A mode changed again after the single selection is an error, not an
        // invitation to keep reconfiguring the desktop until something sticks.
        keep_old_mode = 1; overwrite_selection = 1;
        selected = selections;
        assert(!bk_virtual_display_set(d, 2560, 1369, 60, 0, error, sizeof(error)));
        assert(selections == selected + 1 && live_displays == 1);
        assert(strstr(error, "phase=verification") && strstr(error, "selections=1"));
        assert(bk_virtual_display_current(d, &actual) && actual.pixel_height == 1920);

        // A setter can report success before applying the mode at all.
        ignore_selections = 1; selected = selections;
        assert(!bk_virtual_display_set(d, 1920, 969, 60, 0, error, sizeof(error)));
        assert(selections == selected + 1);

        // Mode/current lists can arrive asynchronously; no selection is final
        // until the requested dimensions have remained stable across polls.
        empty_mode_lists = 2; missing_mode_reads = 3;
        assert(bk_virtual_display_set(d, 2560, 1440, 120, 1, error, sizeof(error)));
        assert(bk_virtual_display_current(d, &actual) && actual.width == 1280 && actual.pixel_width == 2560);
        keep_old_mode = 0;

        // Zero denotes an unspecified rate; the owned settings supply nominal Hz.
        unset_rate = 1; selected = selections;
        assert(bk_virtual_display_set(d, 2560, 1369, 60, 0, error, sizeof(error)));
        assert(bk_virtual_display_current(d, &actual) && actual.refresh_rate == 60);
        assert(selections == selected);
        unset_rate = 0;

        // A different positive refresh rate must still fail, retaining details
        // of the observed mode before rollback restores the previous settings.
        wrong_rate_on_next_apply = 1;
        assert(!bk_virtual_display_set(d, 1920, 1080, 60, 0, error, sizeof(error)));
        assert(strstr(error, "reported_hz=30.000") && strstr(error, "pixels=1920x1080"));
        assert(bk_virtual_display_current(d, &actual) && actual.pixel_height == 1369 && actual.refresh_rate == 60);

        keep_old_mode = 1; ignore_selections = 100; selected = selections;
        assert(!bk_virtual_display_set(d, 1920, 1080, 60, 0, error, sizeof(error)));
        assert(selections == selected + 1 && strstr(error, "selections=1"));
        keep_old_mode = ignore_selections = 0;
        fixture_close(d);
        assert(live_displays == 0 && bk_virtual_display_id(NULL) == 0);
        disabled_output = 1;
        d = bk_virtual_display_open(2560, 1369, 60, 0, error, sizeof(error));
        assert(d && !error[0] && enables == 1 && live_displays == 1);
        fixture_close(d);
        assert(live_displays == 0);
        // A process-local mode snapshot can remain at the registration stub
        // until the active list is refreshed. Re-reading it must not advertise
        // that 1x1 stub as the current desktop or resubmit unchanged settings.
        d = bk_virtual_display_open(1920, 1080, 60, 0, error, sizeof(error)); assert(d && !error[0]);
        int applied = settings_applications, refreshed = cache_refreshes;
        stale_mode_cache = 1;
        assert(bk_virtual_display_current(d, &actual) && actual.pixel_width == 1920);
        assert(cache_refreshes > refreshed && !stale_mode_cache);
        stale_mode_cache = 1;
        assert(bk_virtual_display_set(d, 1920, 1080, 60, 0, error, sizeof(error)));
        assert(settings_applications == applied);
        fixture_close(d);

        // Delayed publication is resolved by servicing notifications, with
        // exactly one apply and no premature selection of the 1x1 stub.
        defer_publication = 1; applied = settings_applications; selected = selections;
        d = bk_virtual_display_open(2560, 1369, 60, 0, error, sizeof(error));
        assert(d && !error[0] && live_displays == 1);
        assert(settings_applications == applied + 1 && selections == selected);
        assert(!pending_publication && bk_virtual_display_current(d, &actual) && actual.pixel_height == 1369);
        fixture_close(d);

        // If WindowServer still reports 1x1 after a completed configuration,
        // return evidence of that failure. Never reapply settings or reselect.
        persistent_placeholder = 1; applied = settings_applications; selected = selections;
        d = bk_virtual_display_open(2560, 1369, 60, 0, error, sizeof(error));
        assert(d && error[0] && live_displays == 1);
        assert(settings_applications == applied + 1 && selections == selected + 1);
        assert(strstr(error, "logical=1x1") && strstr(error, "notifications=1"));
        fixture_close(d);
        // Final disposal must return while a private destructor is blocked.
        // No release group is allowed to gate another display's creation.
        persistent_placeholder = 0;
        d = bk_virtual_display_open(1920, 1080, 60, 0, error, sizeof(error)); assert(d && !error[0]);
        stalled_release = dispatch_semaphore_create(0);
        bk_virtual_display_release(d);
        void *next = bk_virtual_display_open(1920, 1080, 60, 0, error, sizeof(error));
        assert(next && !error[0] && live_displays == 2);
        dispatch_semaphore_signal(stalled_release);
        fixture_wait_live(1);
        dispatch_release(stalled_release); stalled_release = NULL;
        fixture_close(next);
        puts("virtual display runtime checks, native geometry, Retina, rollback and nonblocking disposal passed");
    }
    return 0;
}
