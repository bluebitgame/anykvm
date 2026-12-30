// No real display APIs are used: exercise takeover/restore as transactions.
#import <CoreGraphics/CoreGraphics.h>
#import <ColorSync/ColorSync.h>
#include <IOKit/IOKitLib.h>
#include <stdbool.h>
#include <dlfcn.h>
#include <assert.h>
#include <string.h>
#include <stdlib.h>

typedef struct { unsigned token; int width, height; } FixtureMode;
typedef struct {
    CGDirectDisplayID id, mirror;
    CFUUIDRef uuid;
    uint32_t vendor;
    int connected, enabled;
    CGRect bounds;
    FixtureMode mode;
} FixtureDisplay;
typedef struct { FixtureDisplay displays[5]; CGDirectDisplayID main; } FixtureConfig;
static FixtureConfig state;
static int missing_api, fail_enable, fail_mirror, fail_commit, cancellations, commits, mode_changes;
static FixtureConfig pending_state;
static int publish_delay, pending_reads;
static int reject_disabled_layout, reject_combined_commit;
static int fade_busy, fade_fail, fade_reservations, fade_releases, faded;
static int builtin_panel, lid_closed, hidden_builtin, displays_asleep;
static int enable_calls[4], disable_calls[4];

static void *fixture_symbol(void *, const char *);
static CGError fixture_online(uint32_t, CGDirectDisplayID *, uint32_t *);
static CGDirectDisplayID fixture_main(void);
static CGDirectDisplayID fixture_from_uuid(CFUUIDRef);
static CFUUIDRef fixture_uuid(CGDirectDisplayID);
static CGDirectDisplayID fixture_mirror(CGDirectDisplayID);
static bool fixture_active(CGDirectDisplayID);
static bool fixture_builtin(CGDirectDisplayID);
static bool fixture_asleep(CGDirectDisplayID);
static uint32_t fixture_vendor(CGDirectDisplayID);
static CFMutableDictionaryRef fixture_matching(const char *);
static io_service_t fixture_service(mach_port_t, CFDictionaryRef);
static CFTypeRef fixture_property(io_registry_entry_t, CFStringRef, CFAllocatorRef, IOOptionBits);
static kern_return_t fixture_object_release(io_object_t);
static CGRect fixture_bounds(CGDirectDisplayID);
static CGDisplayModeRef fixture_mode(CGDirectDisplayID);
static void fixture_release(CGDisplayModeRef);
static int32_t fixture_mode_id(CGDisplayModeRef);
static CGError fixture_acquire_fade(CGDisplayReservationInterval, CGDisplayFadeReservationToken *);
static CGError fixture_release_fade(CGDisplayFadeReservationToken);
static CGError fixture_fade(CGDisplayFadeReservationToken, CGDisplayFadeInterval, CGDisplayBlendFraction,
    CGDisplayBlendFraction, float, float, float, boolean_t);
static CGError fixture_begin(CGDisplayConfigRef *);
static CGError fixture_enabled(CGDisplayConfigRef, CGDirectDisplayID, bool);
static CGError fixture_origin(CGDisplayConfigRef, CGDirectDisplayID, int32_t, int32_t);
static CGError fixture_set_mode(CGDisplayConfigRef, CGDirectDisplayID, CGDisplayModeRef, CFDictionaryRef);
static CGError fixture_set_mirror(CGDisplayConfigRef, CGDirectDisplayID, CGDirectDisplayID);
static CGError fixture_complete(CGDisplayConfigRef, CGConfigureOption);
static CGError fixture_cancel(CGDisplayConfigRef);

#define dlsym fixture_symbol
#define CGGetOnlineDisplayList fixture_online
#define CGMainDisplayID fixture_main
#define CGDisplayGetDisplayIDFromUUID fixture_from_uuid
#define CGDisplayCreateUUIDFromDisplayID fixture_uuid
#define CGDisplayMirrorsDisplay fixture_mirror
#define CGDisplayIsActive fixture_active
#define CGDisplayIsBuiltin fixture_builtin
#define CGDisplayIsAsleep fixture_asleep
#define CGDisplayVendorNumber fixture_vendor
#define IOServiceMatching fixture_matching
#define IOServiceGetMatchingService fixture_service
#define IORegistryEntryCreateCFProperty fixture_property
#define IOObjectRelease fixture_object_release
#define CGDisplayBounds fixture_bounds
#define CGDisplayCopyDisplayMode fixture_mode
#define CGDisplayModeRelease fixture_release
#define CGDisplayModeGetIODisplayModeID fixture_mode_id
#define CGAcquireDisplayFadeReservation fixture_acquire_fade
#define CGReleaseDisplayFadeReservation fixture_release_fade
#define CGDisplayFade fixture_fade
#define CGBeginDisplayConfiguration fixture_begin
#define CGConfigureDisplayOrigin fixture_origin
#define CGConfigureDisplayWithDisplayMode fixture_set_mode
#define CGConfigureDisplayMirrorOfDisplay fixture_set_mirror
#define CGCompleteDisplayConfiguration fixture_complete
#define CGCancelDisplayConfiguration fixture_cancel
#include "../virtual_desktop_darwin.m"

static FixtureDisplay *find_display(FixtureConfig *config, CGDirectDisplayID id) {
    for (int i = 0; i < 5; i++) if (config->displays[i].id == id && config->displays[i].connected) return &config->displays[i];
    return NULL;
}
int bk_mainloop_active(void) { return 0; }
static void *fixture_symbol(void *handle, const char *name) {
    (void)handle; assert(!strcmp(name, "CGSConfigureDisplayEnabled"));
    return missing_api ? NULL : (void *)fixture_enabled;
}
static CGError fixture_online(uint32_t capacity, CGDirectDisplayID *ids, uint32_t *count) {
    *count = 0;
    for (int i = 0; i < 5; i++) if (state.displays[i].connected && !(i == 0 && hidden_builtin)) {
        if (ids && *count < capacity) ids[*count] = state.displays[i].id;
        (*count)++;
    }
    return kCGErrorSuccess;
}
static void publish_pending(void) {
    if (pending_reads && --pending_reads == 0) state = pending_state;
}
static CGDirectDisplayID fixture_main(void) {
    publish_pending();
    return state.main;
}
static CGDirectDisplayID fixture_from_uuid(CFUUIDRef uuid) {
    for (int i = 0; i < 5; i++) if (state.displays[i].connected && !(i == 0 && hidden_builtin) && CFEqual(uuid, state.displays[i].uuid)) return state.displays[i].id;
    return 0;
}
static CFUUIDRef fixture_uuid(CGDirectDisplayID id) {
    if (hidden_builtin && id == state.displays[0].id) return NULL;
    FixtureDisplay *d = find_display(&state, id);
    return d ? (CFUUIDRef)CFRetain(d->uuid) : NULL;
}
static CGDirectDisplayID fixture_mirror(CGDirectDisplayID id) {
    FixtureDisplay *d = find_display(&state, id); return d && d->enabled ? d->mirror : 0;
}
static bool fixture_active(CGDirectDisplayID id) {
    publish_pending();
    FixtureDisplay *d = find_display(&state, id);
    return d && d->enabled && !d->mirror && !(builtin_panel && d == &state.displays[0] && lid_closed) &&
        !(displays_asleep && d != &state.displays[3]);
}
static bool fixture_builtin(CGDirectDisplayID id) { return builtin_panel && id == state.displays[0].id; }
static bool fixture_asleep(CGDirectDisplayID id) {
    FixtureDisplay *d = find_display(&state, id);
    return d && displays_asleep && d != &state.displays[3];
}
static uint32_t fixture_vendor(CGDirectDisplayID id) {
    FixtureDisplay *d = find_display(&state, id);
    return d ? d->vendor : 0;
}
static CFMutableDictionaryRef fixture_matching(const char *name) {
    assert(!strcmp(name, "IOPMrootDomain")); return NULL;
}
static io_service_t fixture_service(mach_port_t port, CFDictionaryRef matching) {
    (void)port; (void)matching; return 1;
}
static CFTypeRef fixture_property(io_registry_entry_t entry, CFStringRef key, CFAllocatorRef allocator, IOOptionBits options) {
    assert(entry == 1 && CFEqual(key, CFSTR("AppleClamshellState")));
    (void)allocator; (void)options;
    return CFRetain(lid_closed ? kCFBooleanTrue : kCFBooleanFalse);
}
static kern_return_t fixture_object_release(io_object_t object) { assert(object == 1); return KERN_SUCCESS; }
static CGRect fixture_bounds(CGDirectDisplayID id) {
    FixtureDisplay *d = find_display(&state, id); assert(d); return d->bounds;
}
static CGDisplayModeRef fixture_mode(CGDirectDisplayID id) {
    FixtureDisplay *d = find_display(&state, id); assert(d);
    FixtureMode *copy = malloc(sizeof(*copy)); *copy = d->mode; return (CGDisplayModeRef)copy;
}
static void fixture_release(CGDisplayModeRef mode) { free((void *)mode); }
static int32_t fixture_mode_id(CGDisplayModeRef mode) { return (int32_t)((FixtureMode *)mode)->token; }
static CGError fixture_acquire_fade(CGDisplayReservationInterval seconds, CGDisplayFadeReservationToken *token) {
    assert(seconds > 0 && seconds <= kCGMaxDisplayReservationInterval);
    if (fade_busy) return kCGErrorFailure;
    *token = 1; fade_reservations++; return kCGErrorSuccess;
}
static CGError fixture_release_fade(CGDisplayFadeReservationToken token) {
    assert(token == 1); fade_releases++; faded = 0; return kCGErrorSuccess;
}
static CGError fixture_fade(CGDisplayFadeReservationToken token, CGDisplayFadeInterval duration,
    CGDisplayBlendFraction from, CGDisplayBlendFraction to, float red, float green, float blue, boolean_t sync) {
    assert(token == 1 && duration <= 0.2 && from == kCGDisplayBlendNormal && to == kCGDisplayBlendSolidColor);
    assert(!red && !green && !blue && sync);
    if (fade_fail) return kCGErrorFailure;
    faded = 1; return kCGErrorSuccess;
}
static CGError fixture_begin(CGDisplayConfigRef *config) {
    FixtureConfig *transaction = malloc(sizeof(*transaction)); *transaction = state;
    *config = (CGDisplayConfigRef)transaction; return kCGErrorSuccess;
}
static CGError fixture_enabled(CGDisplayConfigRef config, CGDirectDisplayID id, bool enabled) {
    if ((int)id == fail_enable) return kCGErrorFailure;
    FixtureDisplay *d = find_display((FixtureConfig *)config, id); assert(d);
    int index = (int)(d - ((FixtureConfig *)config)->displays);
    if (enabled) enable_calls[index]++; else disable_calls[index]++;
    d->enabled = enabled; if (!enabled) d->mirror = 0;
    return kCGErrorSuccess;
}
static CGError fixture_origin(CGDisplayConfigRef config, CGDirectDisplayID id, int32_t x, int32_t y) {
    FixtureDisplay *original = find_display(&state, id);
    if (reject_disabled_layout && original && !original->enabled) return kCGErrorFailure;
    FixtureConfig *transaction = (FixtureConfig *)config;
    FixtureDisplay *d = find_display(transaction, id); assert(d);
    d->bounds.origin = CGPointMake(x, y);
    if (x == 0 && y == 0 && d->enabled) transaction->main = id;
    return kCGErrorSuccess;
}
static CGError fixture_set_mode(CGDisplayConfigRef config, CGDirectDisplayID id, CGDisplayModeRef mode, CFDictionaryRef options) {
    (void)options;
    FixtureDisplay *d = find_display((FixtureConfig *)config, id); assert(d && d->enabled);
    d->mode = *(FixtureMode *)mode; mode_changes++; return kCGErrorSuccess;
}
static CGError fixture_set_mirror(CGDisplayConfigRef config, CGDirectDisplayID id, CGDirectDisplayID mirror) {
    if ((int)id == fail_mirror) return kCGErrorFailure;
    FixtureDisplay *original = find_display(&state, id);
    if (reject_disabled_layout && original && !original->enabled) return kCGErrorFailure;
    FixtureConfig *transaction = (FixtureConfig *)config;
    FixtureDisplay *d = find_display(transaction, id); assert(d && id != 99);
    d->mirror = mirror; if (mirror && transaction->main == id) transaction->main = mirror;
    return kCGErrorSuccess;
}
static CGError fixture_complete(CGDisplayConfigRef config, CGConfigureOption option) {
    assert(option == kCGConfigureForAppOnly); // Never persist remote settings.
    FixtureConfig *next = (FixtureConfig *)config;
    if (reject_combined_commit &&
        ((!state.displays[0].enabled && next->displays[0].enabled) ||
         (state.displays[0].mirror == 99 && next->displays[0].mirror == 0)) &&
        next->displays[3].bounds.origin.x != state.displays[3].bounds.origin.x) {
        free(config); commits++; return kCGErrorFailure;
    }
    if (publish_delay && !fail_commit) {
        pending_state = *(FixtureConfig *)config; pending_reads = publish_delay;
    } else state = *(FixtureConfig *)config;
    free(config); commits++;
    if (fail_commit) { fail_commit--; return kCGErrorFailure; }
    return kCGErrorSuccess;
}
static CGError fixture_cancel(CGDisplayConfigRef config) { free(config); cancellations++; return kCGErrorSuccess; }

static void reset(void) {
    assert(desktop_owner == NULL);
    retiring_virtual_count = 0;
    for (int i = 0; i < 5; i++) {
        if (state.displays[i].uuid) CFRelease(state.displays[i].uuid);
        state.displays[i] = (FixtureDisplay){
            .id = i == 3 ? 99 : (i == 4 ? 100 : (uint32_t)(10 + i)),
            .uuid = CFUUIDCreate(NULL),
            .vendor = i == 3 ? BK_VIRTUAL_DISPLAY_VENDOR_ID : 0x0610u,
            .connected = i < 3, .enabled = i != 2,
            .mirror = i == 1 ? 10 : 0,
            .bounds = CGRectMake(i == 2 ? -800 : 0, 0, 1600, 900),
            .mode = {(unsigned)i, 1600, 900}};
    }
    state.main = 10;
    fail_enable = fail_mirror = fail_commit = cancellations = commits = mode_changes = 0;
    publish_delay = pending_reads = fade_busy = fade_fail = fade_reservations = fade_releases = faded = 0;
    reject_disabled_layout = reject_combined_commit = 0;
    builtin_panel = lid_closed = hidden_builtin = displays_asleep = 0;
    memset(enable_calls, 0, sizeof(enable_calls)); memset(disable_calls, 0, sizeof(disable_calls));
}
static void add_virtual(void) { state.displays[3].connected = 1; state.displays[3].enabled = 1; }
static void check_restored(void) {
    assert(state.main == 10 && state.displays[0].enabled && state.displays[1].enabled);
    assert(state.displays[1].mirror == 10 && !state.displays[2].enabled);
    assert(state.displays[0].bounds.origin.x == 0 && state.displays[0].bounds.origin.y == 0);
}

int main(int argc, char **argv) {
    char error[512] = {0};
    if (argc > 1 && !strcmp(argv[1], "missing")) {
        missing_api = 1;
        assert(!bk_virtual_desktop_available());
        assert(!bk_virtual_desktop_save(error, sizeof(error)));
        return 0;
    }
    reset();
    // A fresh reconnect snapshot excludes the retained output and captures new modes.
    void *original = bk_virtual_desktop_save(error, sizeof(error)); assert(original);
    bk_virtual_desktop_free(original);
    add_virtual();
    state.displays[0].mode.width = 1920; state.displays[0].mode.height = 1080;
    original = bk_virtual_desktop_save_excluding(99, error, sizeof(error)); assert(original);
    assert(((bk_virtual_desktop *)original)->count == 3);
    bk_virtual_desktop_free(original);
    state.main = 99; // Headless ARD can remain on the retained owned display.
    original = bk_virtual_desktop_save_excluding(99, error, sizeof(error)); assert(original);
    assert(((bk_virtual_desktop *)original)->main == NULL && ((bk_virtual_desktop *)original)->count == 3);
    bk_virtual_desktop_free(original);
    reset();
    // Recover only the owned virtual output during delayed activation. The
    // physical main/mirror/disabled states must not be taken over here.
    add_virtual(); state.displays[3].enabled = 0;
    assert(bk_virtual_desktop_enable_display(99) == kCGErrorSuccess);
    assert(fixture_active(99) && commits == 1);
    check_restored();
    fail_enable = 99;
    assert(bk_virtual_desktop_enable_display(99) != kCGErrorSuccess && cancellations == 1);
    assert(bk_virtual_desktop_enable_display(0) != kCGErrorSuccess && commits == 1);
    reset();
    void *d = bk_virtual_desktop_save(error, sizeof(error)); assert(d);
    assert(!bk_virtual_desktop_activate(d, 99, error, sizeof(error)) && commits == 0);
    add_virtual();
    fail_enable = 11;
    assert(!bk_virtual_desktop_activate(d, 99, error, sizeof(error)) && cancellations == 1);
    assert(!((bk_virtual_desktop *)d)->displays[0].disabled_by_us); // Cancelled setters do not own a disable.
    check_restored();
    fail_enable = 0;
    fail_commit = 1; // Model a partially applied failed transaction.
    assert(!bk_virtual_desktop_activate(d, 99, error, sizeof(error)));
    check_restored();
    assert(fixture_active(99)); // Rollback leaves virtual destruction to its owner.
    bk_virtual_desktop_begin_transition(d);
    assert(faded && fade_reservations == 1 && fade_releases == 0);
    publish_delay = 4; // WindowServer can publish topology after commit returns.
    int takeover_commits = commits;
    assert(bk_virtual_desktop_activate(d, 99, error, sizeof(error)));
    assert(commits == takeover_commits + 1 && !faded && fade_releases == 1);
    publish_delay = 0;
    assert(state.main == 99 && fixture_active(99));
    for (int i = 0; i < 3; i++) assert(!state.displays[i].enabled);
    int restored_modes = mode_changes;
    assert(!bk_virtual_desktop_save(error, sizeof(error))); // No competing owner.
    assert(bk_virtual_desktop_activate(d, 99, error, sizeof(error))); // Capture restart.
    assert(commits == takeover_commits + 1 && fade_reservations == 1);
    assert(mode_changes == restored_modes); // Never changes physical resolutions during takeover.
    fail_enable = 10;
    assert(!bk_virtual_desktop_restore(d, error, sizeof(error)));
    assert(strstr(error, "configure physical output state") && strstr(error, "CGError=1000"));
    bk_virtual_desktop_free(d); // Failed restoration must retain the snapshot.
    assert(desktop_owner == d && fixture_active(state.main));
    fail_enable = 0;
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)));
    check_restored();
    assert(mode_changes == 0); // Re-enabling unchanged physical modes must not reset them.
    int previous_commits = commits;
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)) && commits == previous_commits);
    bk_virtual_desktop_free(d);

    // Common restoration needs one commit, even if publication is delayed.
    reset(); d = bk_virtual_desktop_save(error, sizeof(error)); assert(d); add_virtual();
    assert(bk_virtual_desktop_activate(d, 99, error, sizeof(error)));
    previous_commits = commits;
    publish_delay = 4;
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)));
    check_restored();
    assert(commits == previous_commits + 1 && fixture_active(99));
    bk_virtual_desktop_free(d);

    // A WindowServer rejecting layout changes on disabled displays falls back
    // to enabling first. The cancelled fast attempt must not apply anything.
    reset(); d = bk_virtual_desktop_save(error, sizeof(error)); assert(d); add_virtual();
    assert(bk_virtual_desktop_activate(d, 99, error, sizeof(error)));
    previous_commits = commits;
    reject_disabled_layout = 1;
    publish_delay = 4;
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)));
    check_restored();
    assert(commits == previous_commits + 2 && cancellations == 1 && fixture_active(99));
    bk_virtual_desktop_free(d);

    // Never disable the owned virtual output through the topology API.
    // Keep it offscreen and let CGVirtualDisplay destruction remove it.
    reset(); d = bk_virtual_desktop_save(error, sizeof(error)); assert(d); add_virtual();
    assert(bk_virtual_desktop_activate(d, 99, error, sizeof(error)));
    fail_enable = 99;
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)));
    check_restored();
    assert(fixture_active(99) && state.displays[3].bounds.origin.x == 1600);
    bk_virtual_desktop_free(d);

    // Setters can all succeed while the combined commit is rejected. Retry
    // enabling outputs first, then layout; do not retain a broken takeover.
    reset(); d = bk_virtual_desktop_save(error, sizeof(error)); assert(d); add_virtual();
    assert(bk_virtual_desktop_activate(d, 99, error, sizeof(error)));
    previous_commits = commits;
    reject_combined_commit = 1;
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)));
    check_restored();
    assert(commits == previous_commits + 3 && fixture_active(99));
    bk_virtual_desktop_free(d);

    // A failed commit may have applied the complete original layout already.
    reset(); d = bk_virtual_desktop_save(error, sizeof(error)); assert(d); add_virtual();
    assert(bk_virtual_desktop_activate(d, 99, error, sizeof(error)));
    previous_commits = commits; fail_commit = 1;
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)));
    check_restored();
    assert(commits == previous_commits + 1);
    bk_virtual_desktop_free(d);

    // Cosmetic fades never prevent capture; all failure/early-close paths unfade.
    reset(); d = bk_virtual_desktop_save(error, sizeof(error)); assert(d);
    fade_busy = 1; bk_virtual_desktop_begin_transition(d);
    assert(!faded && !fade_reservations);
    fade_busy = 0; fade_fail = 1; bk_virtual_desktop_begin_transition(d);
    assert(!faded && fade_reservations == 1 && fade_releases == 1);
    fade_fail = 0; bk_virtual_desktop_begin_transition(d);
    assert(faded);
    assert(!bk_virtual_desktop_activate(d, 99, error, sizeof(error)));
    assert(!faded && fade_releases == 2);
    bk_virtual_desktop_begin_transition(d);
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)));
    assert(!faded && fade_releases == 3);
    bk_virtual_desktop_free(d);

    // UUID identity survives a contextual ID change; detached displays are skipped.
    reset(); d = bk_virtual_desktop_save(error, sizeof(error)); assert(d); add_virtual();
    assert(bk_virtual_desktop_activate(d, 99, error, sizeof(error)));
    state.displays[0].id = 20;
    state.displays[0].mode = (FixtureMode){50, 1024, 768};
    state.displays[1].connected = 0;
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)) && state.main == 20);
    assert(state.displays[0].enabled && !state.displays[2].enabled);
    assert(state.displays[0].mode.width == 1600 && mode_changes == 1);
    bk_virtual_desktop_free(d);

    // Restore only software-disables submitted by us. A screen that was idle
    // at snapshot time can have become active independently during the session.
    reset(); d = bk_virtual_desktop_save(error, sizeof(error)); assert(d); add_virtual();
    assert(bk_virtual_desktop_activate(d, 99, error, sizeof(error)));
    state.displays[2].enabled = 1;
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)) == 1);
    assert(state.displays[2].enabled && disable_calls[2] == 0 && enable_calls[2] == 0);
    bk_virtual_desktop_free(d);

    // Closing the lid after takeover hides the built-in display from UUID
    // lookup. Still undo our exact software-disable before disposing the
    // virtual display; scan-out and mirroring can wait for the lid to open.
    reset(); builtin_panel = 1;
    d = bk_virtual_desktop_save(error, sizeof(error)); assert(d); add_virtual();
    assert(bk_virtual_desktop_activate(d, 99, error, sizeof(error)));
    lid_closed = hidden_builtin = 1;
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)) == 2);
    assert(enable_calls[0] == 1 && state.displays[0].enabled && !fixture_active(10));
    assert(((bk_virtual_desktop *)d)->wake_pending && desktop_owner == NULL);
    previous_commits = commits;
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)) == 2 && commits == previous_commits);
    lid_closed = hidden_builtin = 0;
    assert(fixture_active(10)); // No software-disable remains when the OS reopens the panel.
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)) == 1 && commits == previous_commits);
    bk_virtual_desktop_free(d);

    // A closed lid when taking the snapshot is not a software-disable to
    // reproduce later. Opening it during shutdown must never turn it back off.
    reset(); builtin_panel = lid_closed = 1;
    state.displays[1].connected = state.displays[2].connected = 0; state.main = 0;
    d = bk_virtual_desktop_save(error, sizeof(error)); assert(d); add_virtual();
    assert(bk_virtual_desktop_activate(d, 99, error, sizeof(error)));
    assert(!((bk_virtual_desktop *)d)->displays[0].disabled_by_us);
    lid_closed = 0;
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)) == 1);
    assert(fixture_active(10) && disable_calls[0] == 0 && enable_calls[0] == 0);
    bk_virtual_desktop_free(d);

    // Missing while open, or a rejected inverse request while closed, is not
    // successful restoration. Retain the pending snapshot and report failure.
    reset(); builtin_panel = 1;
    d = bk_virtual_desktop_save(error, sizeof(error)); assert(d); add_virtual();
    assert(bk_virtual_desktop_activate(d, 99, error, sizeof(error)));
    hidden_builtin = 1;
    assert(!bk_virtual_desktop_restore(d, error, sizeof(error)) && desktop_owner == d);
    lid_closed = 1; fail_enable = 10;
    assert(!bk_virtual_desktop_restore(d, error, sizeof(error)));
    assert(!((bk_virtual_desktop *)d)->displays[0].enable_committed);
    fail_enable = hidden_builtin = lid_closed = 0;
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)) == 1);
    bk_virtual_desktop_free(d);

    // Never direct the closed-panel fallback to an ID now owned by another UUID.
    reset(); builtin_panel = 1;
    d = bk_virtual_desktop_save(error, sizeof(error)); assert(d); add_virtual();
    assert(bk_virtual_desktop_activate(d, 99, error, sizeof(error)));
    CFUUIDRef original_uuid = state.displays[0].uuid;
    state.displays[0].uuid = CFUUIDCreate(NULL); lid_closed = 1;
    assert(!bk_virtual_desktop_restore(d, error, sizeof(error)) && enable_calls[0] == 0);
    CFRelease(state.displays[0].uuid); state.displays[0].uuid = original_uuid; lid_closed = 0;
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)) == 1);
    bk_virtual_desktop_free(d);

    // A genuinely headless session defers restoration (status 3) so the virtual
    // display stays alive until a physical display is attached or shutdown abandons it.
    reset(); for (int i = 0; i < 3; i++) state.displays[i].connected = 0;
    state.main = 0; d = bk_virtual_desktop_save(error, sizeof(error)); assert(d); add_virtual();
    bk_virtual_desktop_begin_transition(d);
    assert(fade_reservations == 0); // No physical output to fade in a headless session.
    assert(bk_virtual_desktop_activate(d, 99, error, sizeof(error)));
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)) == 3);
    assert(desktop_owner == d && ((bk_virtual_desktop *)d)->changed);
    // Attaching a physical display hands over primary ownership and allows disposal.
    state.displays[4].connected = 1; state.displays[4].enabled = 1;
    state.displays[4].bounds = CGRectMake(1920, 0, 2560, 1440);
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)) == 1);
    assert(state.main == 100 && desktop_owner == NULL);
    bk_virtual_desktop_free(d);

    // Mirror mode makes the virtual display primary and mirrors active physical
    // outputs onto it without software-disabling any physical display.
    reset(); d = bk_virtual_desktop_save(error, sizeof(error)); assert(d); add_virtual();
    fail_mirror = 11;
    assert(!bk_virtual_desktop_activate_mode(d, 99, 1, error, sizeof(error)) && cancellations == 1);
    assert(!((bk_virtual_desktop *)d)->displays[0].mirrored_by_us);
    check_restored();
    fail_mirror = 0;
    fail_commit = 1;
    assert(!bk_virtual_desktop_activate_mode(d, 99, 1, error, sizeof(error)));
    check_restored();
    publish_delay = 4;
    takeover_commits = commits;
    assert(bk_virtual_desktop_activate_mode(d, 99, 1, error, sizeof(error)));
    assert(commits == takeover_commits + 1 && state.main == 99 && fixture_active(99));
    assert(state.displays[0].enabled && state.displays[0].mirror == 99);
    assert(state.displays[1].enabled && state.displays[1].mirror == 99);
    assert(!state.displays[2].enabled && state.displays[2].mirror == 0);
    for (int i = 0; i < 4; i++) assert(disable_calls[i] == 0 && enable_calls[i] == 0);
    publish_delay = 0;
    // Capture/resize restart reuses the active mirror topology without extra commits.
    assert(bk_virtual_desktop_activate_mode(d, 99, 1, error, sizeof(error)));
    assert(commits == takeover_commits + 1);
    // Single-commit combined restore when modes are unchanged.
    previous_commits = commits;
    publish_delay = 4;
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)) == 1);
    check_restored();
    assert(commits == previous_commits + 1 && fixture_active(99) && state.displays[3].bounds.origin.x == 1600);
    for (int i = 0; i < 4; i++) assert(disable_calls[i] == 0 && enable_calls[i] == 0);
    bk_virtual_desktop_free(d);

    // Two-phase mirror restore recovers original physical modes and rejected combined commits.
    reset(); d = bk_virtual_desktop_save(error, sizeof(error)); assert(d); add_virtual();
    assert(bk_virtual_desktop_activate_mode(d, 99, 1, error, sizeof(error)));
    state.displays[0].mode = (FixtureMode){77, 1920, 1080};
    previous_commits = commits;
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)) == 1);
    check_restored();
    assert(state.displays[0].mode.width == 1600 && mode_changes == 1 && commits == previous_commits + 2);
    bk_virtual_desktop_free(d);

    reset(); d = bk_virtual_desktop_save(error, sizeof(error)); assert(d); add_virtual();
    assert(bk_virtual_desktop_activate_mode(d, 99, 1, error, sizeof(error)));
    reject_combined_commit = 1;
    previous_commits = commits;
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)) == 1);
    check_restored();
    assert(commits == previous_commits + 3 && fixture_active(99));
    bk_virtual_desktop_free(d);

    // Closing the lid during mirror mode leaves no software-disable pending.
    reset(); builtin_panel = 1;
    d = bk_virtual_desktop_save(error, sizeof(error)); assert(d); add_virtual();
    assert(bk_virtual_desktop_activate_mode(d, 99, 1, error, sizeof(error)));
    lid_closed = hidden_builtin = 1;
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)) == 1);
    assert(desktop_owner == NULL && disable_calls[0] == 0 && enable_calls[0] == 0);
    bk_virtual_desktop_free(d);

    // Headless mirror mode defers restoration and can be abandoned at shutdown.
    reset(); for (int i = 0; i < 3; i++) state.displays[i].connected = 0;
    state.main = 0; d = bk_virtual_desktop_save(error, sizeof(error)); assert(d); add_virtual();
    assert(bk_virtual_desktop_activate_mode(d, 99, 1, error, sizeof(error)));
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)) == 3);
    bk_virtual_desktop_abandon(d);
    assert(desktop_owner == NULL);
    bk_virtual_desktop_free(d);

    // Unplugging all original physical displays defers restoration (status 3)
    // and retains the virtual display + snapshot until a physical display returns.
    reset();
    state.displays[1].connected = state.displays[2].connected = 0;
    d = bk_virtual_desktop_save(error, sizeof(error)); assert(d); add_virtual();
    assert(bk_virtual_desktop_activate(d, 99, error, sizeof(error)));
    state.displays[0].connected = 0;
    assert(!bk_virtual_desktop_has_physical_display(d, 99));
    previous_commits = commits;
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)) == 3);
    assert(commits == previous_commits && desktop_owner == d && ((bk_virtual_desktop *)d)->changed);
    // Reconnecting while still without physical outputs succeeds without losing snapshot.
    assert(bk_virtual_desktop_activate_mode(d, 99, 1, error, sizeof(error)));
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)) == 3);
    // Original physical display returns -> restores and releases ownership.
    state.displays[0].connected = 1;
    assert(bk_virtual_desktop_has_physical_display(d, 99));
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)) == 1);
    assert(state.main == 10 && state.displays[0].enabled && desktop_owner == NULL);
    bk_virtual_desktop_free(d);

    // A different physical display plugged in while the original stays unplugged
    // becomes primary and allows virtual display disposal.
    reset();
    state.displays[1].connected = state.displays[2].connected = 0;
    d = bk_virtual_desktop_save(error, sizeof(error)); assert(d); add_virtual();
    assert(bk_virtual_desktop_activate(d, 99, error, sizeof(error)));
    state.displays[0].connected = 0;
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)) == 3);
    state.displays[4].connected = 1; state.displays[4].enabled = 1;
    state.displays[4].bounds = CGRectMake(1920, 0, 2560, 1440);
    assert(bk_virtual_desktop_has_physical_display(d, 99));
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)) == 1);
    assert(state.main == 100 && state.displays[4].bounds.origin.x == 0 && state.displays[3].bounds.origin.x == 2560);
    bk_virtual_desktop_free(d);

    // Unplugging the original main display while an offset secondary physical
    // display remains translates the remaining display to (0,0) as fallback main.
    reset();
    state.displays[1].mirror = 0;
    state.displays[1].bounds = CGRectMake(1920, 0, 1600, 900);
    state.displays[2].connected = 0;
    d = bk_virtual_desktop_save(error, sizeof(error)); assert(d); add_virtual();
    assert(bk_virtual_desktop_activate(d, 99, error, sizeof(error)));
    state.displays[0].connected = 0;
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)) == 1);
    assert(state.main == 11 && state.displays[1].enabled &&
        state.displays[1].bounds.origin.x == 0 && state.displays[1].bounds.origin.y == 0 &&
        state.displays[3].bounds.origin.x == 1600);
    bk_virtual_desktop_free(d);

    // Retiring or leftover AnyKVM virtual displays are excluded from snapshots
    // and never targeted during takeover.
    reset();
    add_virtual();
    bk_virtual_desktop_mark_retiring(99);
    state.displays[4].connected = 1; state.displays[4].enabled = 1;
    state.displays[4].vendor = BK_VIRTUAL_DISPLAY_VENDOR_ID;
    d = bk_virtual_desktop_save(error, sizeof(error)); assert(d);
    assert(((bk_virtual_desktop *)d)->count == 3);
    bk_virtual_desktop_free(d);
    state.displays[3].connected = 0;
    bk_virtual_desktop_wait_retiring(50);
    assert(retiring_virtual_count == 0);

    // A stale d->changed snapshot self-heals on reconnect when restoration can now succeed.
    reset();
    d = bk_virtual_desktop_save(error, sizeof(error)); assert(d); add_virtual();
    assert(bk_virtual_desktop_activate(d, 99, error, sizeof(error)));
    state.displays[0].enabled = 1; // Break exclusive invariant while d->changed == 1.
    assert(bk_virtual_desktop_activate(d, 99, error, sizeof(error)));
    assert(state.main == 99 && !state.displays[0].enabled && !state.displays[1].enabled);
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)) == 1);
    bk_virtual_desktop_free(d);

    // Disconnecting while physical displays are asleep (display sleep, lid open)
    // must commit enable/unmirror and succeed without timing out on CGDisplayIsActive.
    reset();
    d = bk_virtual_desktop_save(error, sizeof(error)); assert(d); add_virtual();
    assert(bk_virtual_desktop_activate(d, 99, error, sizeof(error)));
    displays_asleep = 1;
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)) == 1);
    assert(desktop_owner == NULL && enable_calls[0] == 1 && state.displays[0].enabled);
    bk_virtual_desktop_free(d);

    reset();
    d = bk_virtual_desktop_save(error, sizeof(error)); assert(d); add_virtual();
    assert(bk_virtual_desktop_activate_mode(d, 99, 1, error, sizeof(error)));
    displays_asleep = 1;
    assert(bk_virtual_desktop_restore(d, error, sizeof(error)) == 1);
    assert(desktop_owner == NULL && state.displays[0].mirror == 0 && state.displays[1].mirror == 0);
    bk_virtual_desktop_free(d);

    for (int i = 0; i < 5; i++) CFRelease(state.displays[i].uuid);
    puts("exclusive desktop takeover, mirror mode, deferred unplug restore, retiring filter, self-healing and restoration passed");
    return 0;
}
