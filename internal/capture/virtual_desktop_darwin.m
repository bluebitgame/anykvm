//go:build darwin && cgo

#import <CoreGraphics/CoreGraphics.h>
#import <ColorSync/ColorSync.h>
#include <IOKit/IOKitLib.h>
#include "virtual_desktop_darwin.h"
#include "mainloop_darwin.h"
#include <dlfcn.h>
#include <pthread.h>
#include <stdbool.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

typedef CGError (*bk_configure_enabled)(CGDisplayConfigRef, CGDirectDisplayID, bool);
static bk_configure_enabled configure_enabled;
static pthread_once_t resolve_once = PTHREAD_ONCE_INIT;
static pthread_mutex_t desktop_mutex = PTHREAD_MUTEX_INITIALIZER;

typedef struct {
    CGDirectDisplayID id;
    CFUUIDRef uuid, mirror;
    CGDisplayModeRef mode;
    CGRect bounds;
    int enabled;
    int builtin;
    int disabled_by_us;
    int enable_committed;
    int mirrored_by_us;
} bk_saved_display;

typedef struct {
    bk_saved_display displays[64];
    uint32_t count;
    CFUUIDRef main;
    CGDirectDisplayID virtual_id;
    int changed;
    int activated;
    int mirror_mode;
    int wake_pending;
    CGDisplayFadeReservationToken fade;
} bk_virtual_desktop;

// One controlling desktop owns the process-wide display layout. Capture
// restarts reuse this snapshot; they must never overwrite it with the remote
// layout (where all physical displays are disabled).
static bk_virtual_desktop *desktop_owner;

// Track virtual display IDs queued for async disposal so a quick reconnect
// waits briefly for WindowServer teardown and never snapshots a retiring
// virtual output as an original physical display.
static CGDirectDisplayID retiring_virtual_ids[16];
static uint32_t retiring_virtual_count;

static void (*watch_callback)(void);
static int watch_installed;

static int is_retiring_virtual_locked(CGDirectDisplayID id) {
    for (uint32_t i = 0; i < retiring_virtual_count; i++) {
        if (retiring_virtual_ids[i] == id) return 1;
    }
    return 0;
}

static void prune_retiring_virtual_locked(const CGDirectDisplayID *online, uint32_t count) {
    uint32_t kept = 0;
    for (uint32_t i = 0; i < retiring_virtual_count; i++) {
        int still_online = 0;
        for (uint32_t j = 0; j < count; j++) {
            if (online[j] == retiring_virtual_ids[i]) { still_online = 1; break; }
        }
        if (still_online) retiring_virtual_ids[kept++] = retiring_virtual_ids[i];
    }
    retiring_virtual_count = kept;
}

static int is_excluded_virtual_locked(CGDirectDisplayID id, CGDirectDisplayID excluded) {
    if (!id || id == excluded || is_retiring_virtual_locked(id)) return 1;
    return CGDisplayVendorNumber(id) == BK_VIRTUAL_DISPLAY_VENDOR_ID;
}

void bk_virtual_desktop_mark_retiring(uint32_t display) {
    if (!display) return;
    pthread_mutex_lock(&desktop_mutex);
    if (!is_retiring_virtual_locked(display)) {
        if (retiring_virtual_count == sizeof(retiring_virtual_ids) / sizeof(retiring_virtual_ids[0])) {
            memmove(&retiring_virtual_ids[0], &retiring_virtual_ids[1],
                (retiring_virtual_count - 1) * sizeof(retiring_virtual_ids[0]));
            retiring_virtual_count--;
        }
        retiring_virtual_ids[retiring_virtual_count++] = display;
    }
    pthread_mutex_unlock(&desktop_mutex);
}

void bk_virtual_desktop_wait_retiring(int timeout_ms) {
    if (timeout_ms <= 0) return;
    CFAbsoluteTime deadline = CFAbsoluteTimeGetCurrent() + (double)timeout_ms / 1000.0;
    for (;;) {
        pthread_mutex_lock(&desktop_mutex);
        if (retiring_virtual_count == 0) {
            pthread_mutex_unlock(&desktop_mutex);
            return;
        }
        CGDirectDisplayID ids[64]; uint32_t count = 0;
        if (CGGetOnlineDisplayList(64, ids, &count) == kCGErrorSuccess) {
            prune_retiring_virtual_locked(ids, count);
        }
        int done = retiring_virtual_count == 0;
        pthread_mutex_unlock(&desktop_mutex);
        if (done || CFAbsoluteTimeGetCurrent() >= deadline) return;
        usleep(20000);
    }
}

static void display_watch_reconfigured(CGDirectDisplayID display, CGDisplayChangeSummaryFlags flags, void *context) {
    (void)display; (void)context;
    if (flags & kCGDisplayBeginConfigurationFlag) return;
    pthread_mutex_lock(&desktop_mutex);
    void (*cb)(void) = watch_callback;
    pthread_mutex_unlock(&desktop_mutex);
    if (cb) cb();
}

static void sync_display_watch_on_main(void) {
    pthread_mutex_lock(&desktop_mutex);
    int want = watch_callback != NULL;
    pthread_mutex_unlock(&desktop_mutex);
    if (want && !watch_installed) {
        if (CGDisplayRegisterReconfigurationCallback(display_watch_reconfigured, NULL) == kCGErrorSuccess)
            watch_installed = 1;
    } else if (!want && watch_installed) {
        CGDisplayRemoveReconfigurationCallback(display_watch_reconfigured, NULL);
        watch_installed = 0;
    }
}

void bk_virtual_desktop_watch_displays(void (*callback)(void)) {
    pthread_mutex_lock(&desktop_mutex);
    watch_callback = callback;
    pthread_mutex_unlock(&desktop_mutex);
    if (!bk_mainloop_active()) return;
    CFRunLoopRef loop = CFRunLoopGetMain();
    CFRunLoopPerformBlock(loop, kCFRunLoopDefaultMode, ^{
        sync_display_watch_on_main();
    });
    CFRunLoopWakeUp(loop);
}

void bk_virtual_desktop_unwatch_displays(void) {
    pthread_mutex_lock(&desktop_mutex);
    watch_callback = NULL;
    pthread_mutex_unlock(&desktop_mutex);
    if (!bk_mainloop_active()) return;
    CFRunLoopRef loop = CFRunLoopGetMain();
    CFRunLoopPerformBlock(loop, kCFRunLoopDefaultMode, ^{
        sync_display_watch_on_main();
    });
    CFRunLoopWakeUp(loop);
}

static int clamshell_closed(void) {
    io_service_t root = IOServiceGetMatchingService(MACH_PORT_NULL, IOServiceMatching("IOPMrootDomain"));
    if (!root) return 0;
    CFTypeRef value = IORegistryEntryCreateCFProperty(root, CFSTR("AppleClamshellState"), kCFAllocatorDefault, 0);
    IOObjectRelease(root);
    int closed = value && CFGetTypeID(value) == CFBooleanGetTypeID() && CFBooleanGetValue((CFBooleanRef)value);
    if (value) CFRelease(value);
    return closed;
}

static void end_transition(bk_virtual_desktop *d) {
    if (d && d->fade != kCGDisplayFadeReservationInvalidToken) {
        CGReleaseDisplayFadeReservation(d->fade);
        d->fade = kCGDisplayFadeReservationInvalidToken;
    }
}

// Creating the virtual display and disabling the physical outputs are separate
// WindowServer operations. Keep the intervening physical image dark so it does
// not flash back on between them. The OS also unfades automatically on expiry
// or process exit; this cosmetic reservation must never block remote capture.
void bk_virtual_desktop_begin_transition(void *snapshot) {
    bk_virtual_desktop *d = snapshot;
    if (!d || d->fade || d->changed) return;
    int visible = 0;
    for (uint32_t i = 0; i < d->count; i++) visible |= d->displays[i].enabled;
    if (!visible) return;
    if (CGAcquireDisplayFadeReservation(10, &d->fade) != kCGErrorSuccess) {
        d->fade = kCGDisplayFadeReservationInvalidToken;
        return;
    }
    if (CGDisplayFade(d->fade, 0.05, kCGDisplayBlendNormal, kCGDisplayBlendSolidColor,
        0, 0, 0, true) != kCGErrorSuccess) end_transition(d);
}

static void resolve_enabled(void) {
    configure_enabled = (bk_configure_enabled)dlsym(RTLD_DEFAULT, "CGSConfigureDisplayEnabled");
}

int bk_virtual_desktop_available(void) {
    pthread_once(&resolve_once, resolve_enabled);
    return configure_enabled != NULL;
}

int bk_virtual_desktop_enable_display(uint32_t display) {
    if (!display || !bk_virtual_desktop_available()) return kCGErrorIllegalArgument;
    pthread_mutex_lock(&desktop_mutex);
    CGDisplayConfigRef config = NULL;
    CGError status = CGBeginDisplayConfiguration(&config);
    if (!status) {
        status = configure_enabled(config, display, true);
        if (!status) status = CGCompleteDisplayConfiguration(config, kCGConfigureForAppOnly);
        else CGCancelDisplayConfiguration(config);
    }
    pthread_mutex_unlock(&desktop_mutex);
    return status;
}

static CGDirectDisplayID saved_id(CFUUIDRef uuid, CGDirectDisplayID fallback) {
    if (!uuid) return 0;
    // Validate the saved ID first, avoiding a full UUID-to-display lookup on
    // every state poll. Disabled displays can be absent from online lists.
    CFUUIDRef current = fallback ? CGDisplayCreateUUIDFromDisplayID(fallback) : NULL;
    int same = current && CFEqual(current, uuid);
    if (current) CFRelease(current);
    return same ? fallback : CGDisplayGetDisplayIDFromUUID(uuid);
}

// A closed internal panel can disappear from public display lookup while its
// software-disable override still belongs to us. Address only the exact ID we
// disabled, and never use it if it is now bound to a different display UUID.
static CGDirectDisplayID restore_id(bk_saved_display *s, int closed) {
    CGDirectDisplayID id = saved_id(s->uuid, s->id);
    if (id || !closed || !s->builtin || !s->disabled_by_us) return id;
    CFUUIDRef current = CGDisplayCreateUUIDFromDisplayID(s->id);
    int different = current && !CFEqual(current, s->uuid);
    if (current) CFRelease(current);
    return different ? 0 : s->id;
}

static void enabled_committed(bk_virtual_desktop *d, uint64_t mask) {
    for (uint32_t i = 0; i < d->count; i++)
        if (mask & (UINT64_C(1) << i)) d->displays[i].enable_committed = 1;
}

static int display_waits_for_lid(bk_virtual_desktop *d, CFUUIDRef uuid, int closed) {
    if (!closed || !uuid) return 0;
    for (uint32_t i = 0; i < d->count; i++)
        if (d->displays[i].builtin && CFEqual(d->displays[i].uuid, uuid)) return 1;
    return 0;
}

void bk_virtual_desktop_abandon(void *snapshot) {
    bk_virtual_desktop *d = snapshot;
    if (!d) return;
    pthread_mutex_lock(&desktop_mutex);
    end_transition(d);
    d->changed = 0;
    d->activated = 0;
    d->mirror_mode = 0;
    if (desktop_owner == d) desktop_owner = NULL;
    pthread_mutex_unlock(&desktop_mutex);
}

void bk_virtual_desktop_free(void *snapshot) {
    bk_virtual_desktop *d = snapshot;
    end_transition(d);
    if (!d || d->changed) return; // A failed restore must remain retryable.
    for (uint32_t i = 0; i < d->count; i++) {
        if (d->displays[i].uuid) CFRelease(d->displays[i].uuid);
        if (d->displays[i].mirror) CFRelease(d->displays[i].mirror);
        if (d->displays[i].mode) CGDisplayModeRelease(d->displays[i].mode);
    }
    if (d->main) CFRelease(d->main);
    free(d);
}

void *bk_virtual_desktop_save_excluding(uint32_t excluded, char *error, int error_size) {
    if (!bk_virtual_desktop_available()) {
        snprintf(error, error_size, "private display enable/disable API unavailable");
        return NULL;
    }
    pthread_mutex_lock(&desktop_mutex);
    bk_virtual_desktop *d = NULL;
    if (desktop_owner) {
        snprintf(error, error_size, "another virtual desktop still owns the display configuration");
        goto done;
    }
    CGDirectDisplayID ids[64]; uint32_t count = 0;
    CGError status = CGGetOnlineDisplayList(0, NULL, &count);
    if (status || count > 64) {
        snprintf(error, error_size, "cannot snapshot online displays (CGError=%d, count=%u)", status, count);
        goto done;
    }
    status = CGGetOnlineDisplayList(64, ids, &count);
    if (status) {
        snprintf(error, error_size, "cannot snapshot online displays (CGError=%d)", status);
        goto done;
    }
    prune_retiring_virtual_locked(ids, count);
    d = calloc(1, sizeof(*d));
    if (!d) { snprintf(error, error_size, "out of memory"); goto done; }
    CGDirectDisplayID original_main = CGMainDisplayID();
    d->main = !is_excluded_virtual_locked(original_main, excluded)
        ? CGDisplayCreateUUIDFromDisplayID(original_main) : NULL;
    for (uint32_t i = 0; i < count; i++) {
        if (is_excluded_virtual_locked(ids[i], excluded)) continue;
        bk_saved_display *s = &d->displays[d->count++];
        s->id = ids[i];
        s->uuid = CGDisplayCreateUUIDFromDisplayID(ids[i]);
        CGDirectDisplayID mirror = CGDisplayMirrorsDisplay(ids[i]);
        int mirror_excluded = !mirror || is_excluded_virtual_locked(mirror, excluded);
        s->mirror = !mirror_excluded ? CGDisplayCreateUUIDFromDisplayID(mirror) : NULL;
        s->enabled = CGDisplayIsActive(ids[i]) || mirror != kCGNullDirectDisplay;
        s->builtin = CGDisplayIsBuiltin(ids[i]);
        s->bounds = CGDisplayBounds(ids[i]);
        s->mode = CGDisplayCopyDisplayMode(ids[i]);
        if (!s->uuid || (s->enabled && !s->mode) || (!mirror_excluded && !s->mirror)) {
            snprintf(error, error_size, "cannot retain original configuration of display %u", ids[i]);
            bk_virtual_desktop_free(d); d = NULL; goto done;
        }
    }
    if (d->count && !d->main && !is_excluded_virtual_locked(original_main, excluded)) {
        snprintf(error, error_size, "cannot retain original main display");
        bk_virtual_desktop_free(d); d = NULL;
    }
done:
    pthread_mutex_unlock(&desktop_mutex);
    return d;
}

void *bk_virtual_desktop_save(char *error, int error_size) {
    return bk_virtual_desktop_save_excluding(0, error, error_size);
}

static int takeover_ready(bk_virtual_desktop *d, CGDirectDisplayID display) {
    if (CGMainDisplayID() != display || !CGDisplayIsActive(display)) return 0;
    if (d->mirror_mode && CGDisplayMirrorsDisplay(display) != kCGNullDirectDisplay) return 0;
    int closed = d->mirror_mode ? clamshell_closed() : 0;
    for (uint32_t i = 0; i < d->count; i++) {
        CGDirectDisplayID id = saved_id(d->displays[i].uuid, d->displays[i].id);
        if (!id || id == display) continue;
        if (d->mirror_mode) {
            if (!d->displays[i].mirrored_by_us || (closed && d->displays[i].builtin)) continue;
            if (CGDisplayMirrorsDisplay(id) != display) return 0;
        } else {
            if (CGDisplayIsActive(id) || CGDisplayMirrorsDisplay(id)) return 0;
        }
    }
    return 1;
}

static int wait_for_takeover(bk_virtual_desktop *d, CGDirectDisplayID display) {
    CFAbsoluteTime deadline = CFAbsoluteTimeGetCurrent() + 3;
    do {
        if (takeover_ready(d, display)) return 1;
        usleep(20000);
    } while (CFAbsoluteTimeGetCurrent() < deadline);
    return 0;
}

static int same_saved_mode(CGDirectDisplayID id, CGDisplayModeRef mode) {
    CGDisplayModeRef current = CGDisplayCopyDisplayMode(id);
    int same = current && mode && CGDisplayModeGetIODisplayModeID(current) == CGDisplayModeGetIODisplayModeID(mode);
    if (current) CGDisplayModeRelease(current);
    return same;
}

static int display_asleep(CGDirectDisplayID id) {
    return id && CGDisplayIsAsleep(id);
}

static CGError restore_enabled(bk_virtual_desktop *d, CGDisplayConfigRef config, int *changes, uint64_t *mask) {
    int closed = clamshell_closed();
    for (uint32_t i = 0; i < d->count; i++) {
        bk_saved_display *s = &d->displays[i];
        if (!s->disabled_by_us) continue;
        CGDirectDisplayID id = restore_id(s, closed);
        if (!id) {
            if (s->builtin) return kCGErrorCannotComplete;
            continue; // An unplugged external display has no live override to undo.
        }
        // WindowServer can accept an enable transaction without publishing
        // an active output. Retry the enable when the panel is still dark,
        // unless it is hidden behind a closed lid or asleep.
        if (s->enable_committed && ((closed && s->builtin) || display_asleep(id) ||
            CGDisplayIsActive(id) || CGDisplayMirrorsDisplay(id))) continue;
        // Active is a scan-out property, not the inverse of our software
        // disable. Submit the inverse explicitly even when a lid hides it.
        CGError status = configure_enabled(config, id, true);
        if (status) return status;
        *mask |= UINT64_C(1) << i;
        (*changes)++;
    }
    return kCGErrorSuccess;
}

static CGError restore_unmirror(bk_virtual_desktop *d, CGDisplayConfigRef config, int *changes) {
    for (uint32_t i = 0; i < d->count; i++) {
        bk_saved_display *s = &d->displays[i];
        if (!s->mirrored_by_us) continue;
        CGDirectDisplayID id = saved_id(s->uuid, s->id);
        if (!id || CGDisplayMirrorsDisplay(id) != d->virtual_id) continue;
        CGError status = CGConfigureDisplayMirrorOfDisplay(config, id, kCGNullDirectDisplay);
        if (status) return status;
        (*changes)++;
    }
    return kCGErrorSuccess;
}

static CGDirectDisplayID find_newly_online_physical_locked(CGDirectDisplayID excluded, int closed) {
    CGDirectDisplayID ids[64]; uint32_t count = 0;
    if (CGGetOnlineDisplayList(64, ids, &count) != kCGErrorSuccess) return 0;
    prune_retiring_virtual_locked(ids, count);
    for (uint32_t i = 0; i < count; i++) {
        CGDirectDisplayID id = ids[i];
        if (is_excluded_virtual_locked(id, excluded)) continue;
        if ((closed && CGDisplayIsBuiltin(id)) || display_asleep(id)) continue;
        if (CGDisplayIsActive(id) || CGDisplayMirrorsDisplay(id)) return id;
    }
    return 0;
}

static int any_usable_physical_locked(bk_virtual_desktop *d, CGDirectDisplayID virtual_display) {
    int closed = clamshell_closed();
    CGDirectDisplayID vid = virtual_display ? virtual_display : (d ? d->virtual_id : 0);
    if (d) {
        for (uint32_t i = 0; i < d->count; i++) {
            bk_saved_display *s = &d->displays[i];
            if (!s->enabled) continue;
            if (closed && s->builtin) continue;
            CGDirectDisplayID id = saved_id(s->uuid, s->id);
            if (id && !is_excluded_virtual_locked(id, vid)) return 1;
        }
    }
    return find_newly_online_physical_locked(vid, closed) != 0;
}

int bk_virtual_desktop_has_physical_display(void *snapshot, uint32_t virtual_display) {
    pthread_mutex_lock(&desktop_mutex);
    int available = any_usable_physical_locked(snapshot, virtual_display);
    pthread_mutex_unlock(&desktop_mutex);
    return available;
}

static int has_closed_builtin_disable(bk_virtual_desktop *d, int closed) {
    if (!closed || !d) return 0;
    for (uint32_t i = 0; i < d->count; i++) {
        if (d->displays[i].disabled_by_us && d->displays[i].builtin) return 1;
    }
    return 0;
}

// Determine which physical display should own origin (0,0) on restore and any
// origin translation needed when the original main display was unplugged or
// hidden behind a closed lid.
static void resolve_restore_main_locked(bk_virtual_desktop *d, int closed,
    CGDirectDisplayID *out_main, CGPoint *out_offset, int *out_is_new) {
    *out_main = 0;
    *out_offset = CGPointMake(0, 0);
    if (out_is_new) *out_is_new = 0;
    CGDirectDisplayID original = saved_id(d->main, 0);
    if (original && !display_waits_for_lid(d, d->main, closed) && !display_asleep(original)) {
        *out_main = original;
        return;
    }
    // Prefer an online saved display that does not mirror another online display.
    CGDirectDisplayID fallback = 0;
    CGPoint fallback_offset = CGPointMake(0, 0);
    for (uint32_t i = 0; i < d->count; i++) {
        bk_saved_display *s = &d->displays[i];
        if ((!s->disabled_by_us && !s->mirrored_by_us) || !s->enabled || (closed && s->builtin)) continue;
        CGDirectDisplayID id = saved_id(s->uuid, s->id);
        if (!id || display_asleep(id)) continue;
        CGDirectDisplayID mirror = saved_id(s->mirror, 0);
        if (!mirror || display_waits_for_lid(d, s->mirror, closed) || display_asleep(mirror)) {
            *out_main = id;
            *out_offset = s->bounds.origin;
            return;
        }
        if (!fallback) {
            fallback = id;
            fallback_offset = s->bounds.origin;
        }
    }
    if (fallback) {
        *out_main = fallback;
        *out_offset = fallback_offset;
        return;
    }
    CGDirectDisplayID replacement = find_newly_online_physical_locked(d->virtual_id, closed);
    if (replacement) {
        *out_main = replacement;
        if (out_is_new) *out_is_new = 1;
    }
}

static CGError restore_layout(bk_virtual_desktop *d, CGDisplayConfigRef config) {
    CGError status;
    int closed = clamshell_closed();
    CGDirectDisplayID main = 0;
    CGPoint offset = CGPointMake(0, 0);
    int main_is_new = 0;
    resolve_restore_main_locked(d, closed, &main, &offset, &main_is_new);
    int restored = 0; double right = 0;
    for (uint32_t i = 0; i < d->count; i++) {
        bk_saved_display *s = &d->displays[i];
        CGDirectDisplayID id = saved_id(s->uuid, s->id);
        if (!id || (!s->disabled_by_us && !s->mirrored_by_us) || !s->enabled || (closed && s->builtin) || display_asleep(id)) continue;
        restored++;
        if (!same_saved_mode(id, s->mode) &&
            (status = CGConfigureDisplayWithDisplayMode(config, id, s->mode, NULL))) return status;
        CGPoint target_origin = CGPointMake(s->bounds.origin.x - offset.x, s->bounds.origin.y - offset.y);
        CGRect bounds = CGDisplayBounds(id);
        if (!CGPointEqualToPoint(bounds.origin, target_origin) &&
            (status = CGConfigureDisplayOrigin(config, id, (int32_t)target_origin.x, (int32_t)target_origin.y))) return status;
        CGDirectDisplayID mirror = saved_id(s->mirror, 0);
        if (!display_waits_for_lid(d, s->mirror, closed) && !display_asleep(mirror) && CGDisplayMirrorsDisplay(id) != mirror &&
            (status = CGConfigureDisplayMirrorOfDisplay(config, id, mirror))) return status;
        double edge = target_origin.x + s->bounds.size.width;
        if (edge > right) right = edge;
    }
    if (!restored && main_is_new && main) {
        CGRect bounds = CGDisplayBounds(main);
        right = bounds.size.width > 0 ? bounds.size.width : 1920;
        restored = 1;
    }
    // Keep the virtual output enabled until its CGVirtualDisplay is released.
    // Disabling it through the private topology API can fail at commit time
    // and leaves object destruction dependent on a disabled WindowServer output.
    if (restored && CGDisplayIsActive(d->virtual_id) &&
        (status = CGConfigureDisplayOrigin(config, d->virtual_id, (int32_t)right, 0))) return status;
    if (main && CGMainDisplayID() != main &&
        (status = CGConfigureDisplayOrigin(config, main, 0, 0))) return status;
    return kCGErrorSuccess;
}

static int restored_ready(bk_virtual_desktop *d, int layout) {
    int closed = clamshell_closed();
    CGDirectDisplayID main = 0;
    CGPoint offset = CGPointMake(0, 0);
    resolve_restore_main_locked(d, closed, &main, &offset, NULL);
    if (layout && main && CGMainDisplayID() != main) return 0;
    for (uint32_t i = 0; i < d->count; i++) {
        bk_saved_display *s = &d->displays[i];
        if (!s->disabled_by_us && !s->mirrored_by_us) continue;
        CGDirectDisplayID id = saved_id(s->uuid, s->id);
        if (s->disabled_by_us) {
            if (s->builtin && !s->enable_committed) return 0;
            if (closed && s->builtin && s->enable_committed) continue;
            if (!id && s->builtin) return 0;
            if (!id) continue;
            if (!s->enable_committed) return 0;
            if (display_asleep(id)) continue;
        } else {
            if (!id || (closed && s->builtin)) continue;
            if (CGDisplayMirrorsDisplay(id) == d->virtual_id) return 0;
            if (display_asleep(id)) continue;
        }
        int enabled = CGDisplayIsActive(id) || CGDisplayMirrorsDisplay(id);
        if (!enabled) return 0;
        CGPoint target_origin = CGPointMake(s->bounds.origin.x - offset.x, s->bounds.origin.y - offset.y);
        CGDirectDisplayID saved_mirror = saved_id(s->mirror, 0);
        if (layout && s->enabled && (!same_saved_mode(id, s->mode) ||
            !CGPointEqualToPoint(CGDisplayBounds(id).origin, target_origin) ||
            (!display_waits_for_lid(d, s->mirror, closed) && !display_asleep(saved_mirror) && CGDisplayMirrorsDisplay(id) != saved_mirror))) return 0;
    }
    return 1;
}

static int wait_for_restored(bk_virtual_desktop *d, int layout) {
    CFAbsoluteTime deadline = CFAbsoluteTimeGetCurrent() + 3;
    do {
        if (restored_ready(d, layout)) return 1;
        usleep(20000);
    } while (CFAbsoluteTimeGetCurrent() < deadline);
    return 0;
}

// Caller holds desktop_mutex. Try one transaction for unchanged modes, then
// enable outputs before restoring layout if setters, commit or publication fail.
static int restore_desktop_once(bk_virtual_desktop *d, char *error, int error_size) {
    if (!d->changed) return d->wake_pending && clamshell_closed() ? 2 : 1;
    int closed = clamshell_closed();
    // If no physical display is currently available (headless host, unplugged
    // monitors, or hidden built-in display with no remaining physical output),
    // defer restoration and retain the virtual display until one appears.
    if (!any_usable_physical_locked(d, d->virtual_id) && !has_closed_builtin_disable(d, closed)) {
        return 3;
    }
    CGDisplayConfigRef config = NULL;
    CGError status = kCGErrorSuccess, fast_status = kCGErrorSuccess;
    const char *phase = "begin combined transaction";
    int enable_changes = 0, needs_modes = 0;
    uint64_t mask = 0;
    if (restored_ready(d, 1)) goto restored;
    for (uint32_t i = 0; i < d->count; i++) {
        bk_saved_display *s = &d->displays[i];
        CGDirectDisplayID id = saved_id(s->uuid, s->id);
        if (id && (s->disabled_by_us || s->mirrored_by_us) && s->enabled &&
            !(s->builtin && clamshell_closed()) && !display_asleep(id) &&
            !same_saved_mode(id, s->mode)) needs_modes = 1;
    }
    if (!needs_modes) {
        status = CGBeginDisplayConfiguration(&config);
        if (!status) {
            int committed = 0;
            status = restore_enabled(d, config, &enable_changes, &mask);
            if (!status) status = restore_unmirror(d, config, &enable_changes);
            if (!status) status = restore_layout(d, config);
            if (!status) {
                committed = 1;
                status = CGCompleteDisplayConfiguration(config, kCGConfigureForAppOnly);
            }
            else CGCancelDisplayConfiguration(config);
            config = NULL;
            if (!status) enabled_committed(d, mask);
            else if (committed) {
                // A failed commit can still have published its changes.
                for (uint32_t i = 0; i < d->count; i++) {
                    CGDirectDisplayID id = saved_id(d->displays[i].uuid, d->displays[i].id);
                    if ((mask & (UINT64_C(1) << i)) && id && (CGDisplayIsActive(id) || CGDisplayMirrorsDisplay(id)))
                        d->displays[i].enable_committed = 1;
                }
            }
            if (!status && wait_for_restored(d, 1)) goto restored;
        }
        fast_status = status;
        // Failed commits can still apply part or all of a configuration. Read
        // the published state again; never assume that failure rolled it back.
        if (restored_ready(d, 1)) goto restored;
    }

    phase = "begin enable transaction";
    enable_changes = 0;
    mask = 0;
    status = CGBeginDisplayConfiguration(&config);
    if (status) goto failed;
    phase = "configure physical output state";
    if ((status = restore_enabled(d, config, &enable_changes, &mask))) goto cancel;
    if ((status = restore_unmirror(d, config, &enable_changes))) goto cancel;
    phase = "commit physical output state";
    if (enable_changes) status = CGCompleteDisplayConfiguration(config, kCGConfigureForAppOnly);
    else CGCancelDisplayConfiguration(config);
    config = NULL;
    if (!status) enabled_committed(d, mask);
    if (status && !restored_ready(d, 0)) goto failed;
    if (!wait_for_restored(d, 0)) {
        phase = "wait for physical outputs"; status = kCGErrorFailure; goto failed;
    }
    phase = "begin layout transaction";
    status = CGBeginDisplayConfiguration(&config);
    if (status) goto failed;
    phase = "configure original layout";
    if ((status = restore_layout(d, config))) goto cancel;
    phase = "commit original layout";
    status = CGCompleteDisplayConfiguration(config, kCGConfigureForAppOnly);
    config = NULL;
    if (status && !restored_ready(d, 1)) goto failed;
    if (!wait_for_restored(d, 1)) {
        phase = "wait for original layout"; status = kCGErrorFailure; goto failed;
    }
restored:
    d->wake_pending = 0;
    closed = clamshell_closed();
    for (uint32_t i = 0; i < d->count; i++) {
        bk_saved_display *s = &d->displays[i];
        if (s->disabled_by_us && s->builtin && closed) d->wake_pending = 1;
        s->disabled_by_us = s->enable_committed = s->mirrored_by_us = 0;
    }
    d->changed = 0;
    d->activated = 0;
    d->mirror_mode = 0;
    if (desktop_owner == d) desktop_owner = NULL;
    return d->wake_pending ? 2 : 1;
cancel:
    CGCancelDisplayConfiguration(config);
failed:
    {
        CGDirectDisplayID pending_builtin = 0;
        for (uint32_t i = 0; i < d->count; i++) {
            bk_saved_display *s = &d->displays[i];
            if (s->builtin && s->disabled_by_us && !s->enable_committed) { pending_builtin = s->id; break; }
        }
        snprintf(error, error_size, "display configuration restore failed at %s (CGError=%d, combined_CGError=%d, pending_builtin=%u, lid_closed=%d)",
            phase, status, fast_status, pending_builtin, clamshell_closed());
    }
    return 0;
}

// Recover from an app-only override that survives both explicit transactions.
// Reapply and verify the session snapshot after WindowServer restores its
// permanent configuration, since the saved user layout may differ from it.
static int restore_desktop(bk_virtual_desktop *d, char *error, int error_size) {
    int result = restore_desktop_once(d, error, error_size);
    if (result || desktop_owner != d || clamshell_closed()) return result;
    for (uint32_t i = 0; i < d->count; i++) {
        bk_saved_display *s = &d->displays[i];
        if ((!s->disabled_by_us && !s->mirrored_by_us) || !s->enabled) continue;
        CGDirectDisplayID id = saved_id(s->uuid, s->id);
        if (!id) continue;
        int stuck_disabled = s->disabled_by_us && !CGDisplayIsActive(id) && !CGDisplayMirrorsDisplay(id);
        int stuck_mirrored = s->mirrored_by_us && CGDisplayMirrorsDisplay(id) == d->virtual_id;
        if (!stuck_disabled && !stuck_mirrored) continue;
        CGRestorePermanentDisplayConfiguration();
        for (uint32_t j = 0; j < d->count; j++) d->displays[j].enable_committed = 0;
        return restore_desktop_once(d, error, error_size);
    }
    return result;
}

int bk_virtual_desktop_activate_mode(void *snapshot, uint32_t display, int mirror, char *error, int error_size) {
    bk_virtual_desktop *d = snapshot;
    int mirror_mode = mirror != 0;
    if (!d || !display || !CGDisplayIsActive(display)) {
        end_transition(d);
        snprintf(error, error_size, "virtual display is not active; physical displays were not %s",
            mirror_mode ? "mirrored" : "disabled");
        return 0;
    }
    pthread_mutex_lock(&desktop_mutex);
    int success = 0;
    if (desktop_owner && desktop_owner != d) {
        snprintf(error, error_size, "another virtual desktop owns the display configuration");
        goto done;
    }
    // Codec, resize and recovery opens retain the same virtual desktop. Never
    // resubmit an already successful topology change just to restart capture.
    if (d->activated && d->virtual_id == display && d->mirror_mode == mirror_mode && takeover_ready(d, display)) {
        success = 1;
        goto done;
    }
    // Reconnecting while all original physical displays remain absent keeps the
    // saved snapshot intact so restoration can still run once a display returns.
    if (d->changed && d->virtual_id == display && !any_usable_physical_locked(d, display) &&
        CGMainDisplayID() == display && CGDisplayIsActive(display)) {
        d->mirror_mode = mirror_mode;
        d->activated = 1;
        success = 1;
        goto done;
    }
    if (d->changed) {
        char detail[256] = {0};
        int recovered = restore_desktop(d, detail, sizeof(detail));
        if (recovered == 0) {
            snprintf(error, error_size, "virtual desktop configuration changed; restore failed: %s", detail);
            goto done;
        }
        if (recovered == 3) {
            // Still no physical displays available; ensure virtual output is main.
            if (CGMainDisplayID() != display) {
                CGDisplayConfigRef main_cfg = NULL;
                CGError main_status = CGBeginDisplayConfiguration(&main_cfg);
                if (!main_status) {
                    main_status = CGConfigureDisplayOrigin(main_cfg, display, 0, 0);
                    if (!main_status) main_status = CGCompleteDisplayConfiguration(main_cfg, kCGConfigureForAppOnly);
                    else CGCancelDisplayConfiguration(main_cfg);
                }
                if (main_status) {
                    snprintf(error, error_size, "virtual desktop takeover failed (CGError=%d)", main_status);
                    goto done;
                }
            }
            d->virtual_id = display;
            d->mirror_mode = mirror_mode;
            d->activated = 1;
            success = 1;
            goto done;
        }
    }
    CGDisplayConfigRef config = NULL;
    uint64_t touched = 0;
    CGError status = CGBeginDisplayConfiguration(&config);
    if (status) goto failed;
    if (mirror_mode && CGDisplayMirrorsDisplay(display) != kCGNullDirectDisplay) {
        if ((status = CGConfigureDisplayMirrorOfDisplay(config, display, kCGNullDirectDisplay))) goto cancel;
    }
    if ((status = CGConfigureDisplayOrigin(config, display, 0, 0))) goto cancel;
    for (uint32_t i = 0; i < d->count; i++) {
        CGDirectDisplayID id = saved_id(d->displays[i].uuid, d->displays[i].id);
        if (id && id != display && (CGDisplayIsActive(id) || CGDisplayMirrorsDisplay(id))) {
            // The lid can have opened since the snapshot was taken.
            if (CGDisplayIsBuiltin(id)) d->displays[i].builtin = 1;
            if (mirror_mode) {
                if ((status = CGConfigureDisplayMirrorOfDisplay(config, id, display))) goto cancel;
            } else {
                if ((status = configure_enabled(config, id, false))) goto cancel;
            }
            touched |= UINT64_C(1) << i;
        }
    }
    d->virtual_id = display;
    d->mirror_mode = mirror_mode;
    d->changed = 1; // A failed commit may still require rollback.
    desktop_owner = d;
    d->wake_pending = 0;
    for (uint32_t i = 0; i < d->count; i++) {
        int bit = (touched & (UINT64_C(1) << i)) != 0;
        d->displays[i].disabled_by_us = !mirror_mode && bit;
        d->displays[i].mirrored_by_us = mirror_mode && bit;
        d->displays[i].enable_committed = 0;
    }
    status = CGCompleteDisplayConfiguration(config, kCGConfigureForAppOnly);
    config = NULL;
    if (status) goto rollback;
    if (!wait_for_takeover(d, display)) {
        status = kCGErrorFailure; goto rollback;
    }
    d->activated = 1;
    success = 1;
    goto done;
rollback: {
    char detail[256] = {0};
    int restored = restore_desktop(d, detail, sizeof(detail));
    snprintf(error, error_size, "virtual desktop takeover failed (CGError=%d); %s", status,
        restored ? "original displays restored" : detail);
    goto done;
}
cancel:
    CGCancelDisplayConfiguration(config);
failed:
    snprintf(error, error_size, "virtual desktop takeover failed (CGError=%d)", status);
done:
    end_transition(d);
    pthread_mutex_unlock(&desktop_mutex);
    return success;
}

int bk_virtual_desktop_activate(void *snapshot, uint32_t display, char *error, int error_size) {
    return bk_virtual_desktop_activate_mode(snapshot, display, 0, error, error_size);
}

int bk_virtual_desktop_restore(void *snapshot, char *error, int error_size) {
    if (!snapshot) return 1;
    pthread_mutex_lock(&desktop_mutex);
    int success = restore_desktop(snapshot, error, error_size);
    end_transition(snapshot);
    pthread_mutex_unlock(&desktop_mutex);
    return success;
}
