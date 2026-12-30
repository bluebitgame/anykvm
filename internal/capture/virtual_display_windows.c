//go:build windows && cgo

#define WINVER 0x0a00
#include <windows.h>
#include <setupapi.h>
#include <stdio.h>
#include <stdlib.h>
#include <wchar.h>
#include "virtual_display_windows.h"
#include "../../drivers/windows/AnyKVMDisplay/Protocol.h"

typedef struct {
    UINT32 path_count, mode_count;
    DISPLAYCONFIG_PATH_INFO *paths;
    DISPLAYCONFIG_MODE_INFO *modes;
} display_snapshot;

struct bk_win_virtual {
    display_snapshot original;
    DISPLAYCONFIG_PATH_INFO target;
    WCHAR name[CCHDEVICENAME];
    int changed, active;
    HANDLE control;
    ANYKVM_DISPLAY_MODE mode;
};

static void snapshot_free(display_snapshot *s) {
    free(s->paths);
    free(s->modes);
    *s = (display_snapshot){0};
}

static LONG snapshot_query(UINT32 flags, display_snapshot *s) {
    for (int retry = 0; retry < 4; retry++) {
        snapshot_free(s);
        LONG status = GetDisplayConfigBufferSizes(flags, &s->path_count, &s->mode_count);
        if (status != ERROR_SUCCESS) return status;
        s->paths = calloc(s->path_count ? s->path_count : 1, sizeof(*s->paths));
        s->modes = calloc(s->mode_count ? s->mode_count : 1, sizeof(*s->modes));
        if (!s->paths || !s->modes) return ERROR_OUTOFMEMORY;
        status = QueryDisplayConfig(flags, &s->path_count, s->paths, &s->mode_count, s->modes, NULL);
        if (status != ERROR_INSUFFICIENT_BUFFER) return status;
    }
    return ERROR_INSUFFICIENT_BUFFER;
}

static int same_target(const DISPLAYCONFIG_PATH_INFO *a, const DISPLAYCONFIG_PATH_INFO *b) {
    return a->targetInfo.id == b->targetInfo.id &&
        a->targetInfo.adapterId.LowPart == b->targetInfo.adapterId.LowPart &&
        a->targetInfo.adapterId.HighPart == b->targetInfo.adapterId.HighPart;
}

// The driver returns the OS-assigned adapter LUID and target ID after arrival.
// Connector indices and DXGI enumeration order are not monitor identities.
static LONG find_idd(DISPLAYCONFIG_PATH_INFO *selected) {
    display_snapshot all = {0};
    LONG status = snapshot_query(QDC_ALL_PATHS, &all);
    if (status == ERROR_SUCCESS) {
        status = ERROR_NOT_FOUND;
        for (UINT32 i = 0; i < all.path_count; i++) {
            DISPLAYCONFIG_PATH_INFO *path = &all.paths[i];
            if (!path->targetInfo.targetAvailable || !same_target(selected, path)) continue;
            *selected = *path;
            status = ERROR_SUCCESS;
            if (path->flags & DISPLAYCONFIG_PATH_ACTIVE) break;
        }
    }
    snapshot_free(&all);
    return status;
}

static LONG control_path(WCHAR **path) {
    HDEVINFO devices = SetupDiGetClassDevsW(&ANYKVM_DISPLAY_INTERFACE, NULL, NULL,
        DIGCF_PRESENT | DIGCF_DEVICEINTERFACE);
    if (devices == INVALID_HANDLE_VALUE) return GetLastError();
    LONG status = ERROR_NOT_FOUND;
    for (DWORD index = 0;; index++) {
        SP_DEVICE_INTERFACE_DATA iface = {0};
        iface.cbSize = sizeof(iface);
        if (!SetupDiEnumDeviceInterfaces(devices, NULL, &ANYKVM_DISPLAY_INTERFACE, index, &iface)) break;
        if (*path) { status = ERROR_DUP_NAME; break; }
        DWORD needed = 0;
        SetupDiGetDeviceInterfaceDetailW(devices, &iface, NULL, 0, &needed, NULL);
        SP_DEVICE_INTERFACE_DETAIL_DATA_W *detail = calloc(1, needed);
        if (!detail) { status = ERROR_OUTOFMEMORY; break; }
        detail->cbSize = sizeof(*detail);
        if (SetupDiGetDeviceInterfaceDetailW(devices, &iface, detail, needed, NULL, NULL)) {
            *path = _wcsdup(detail->DevicePath);
            status = *path ? ERROR_SUCCESS : ERROR_OUTOFMEMORY;
        } else status = GetLastError();
        free(detail);
        if (status != ERROR_SUCCESS) break;
    }
    SetupDiDestroyDeviceInfoList(devices);
    return status;
}

int bk_win_virtual_available(void) {
    WCHAR *path = NULL;
    LONG status = control_path(&path);
    free(path);
    return status == ERROR_SUCCESS;
}

// Numeric values match DISPLAYCONFIG_VIDEO_OUTPUT_TECHNOLOGY on Windows 10+.
// Avoid relying on newer MinGW enum constants for cross-compilation.
static int is_physical_path(const DISPLAYCONFIG_PATH_INFO *path) {
    if (!path || !(path->flags & DISPLAYCONFIG_PATH_ACTIVE) || !path->targetInfo.targetAvailable) {
        return 0;
    }
    UINT32 tech = (UINT32)path->targetInfo.outputTechnology;
    if (tech == 15 || tech == 16 || tech == 17) { // Miracast, Indirect Wired, Indirect Virtual
        return 0;
    }
    return 1;
}

static int source_info_for_path(const display_snapshot *snap, const DISPLAYCONFIG_PATH_INFO *path,
        char *name, size_t capacity, int *width, int *height, int *primary) {
    if (name && capacity) name[0] = 0;
    if (width) *width = 0;
    if (height) *height = 0;
    if (primary) *primary = 0;
    UINT32 idx = path->sourceInfo.modeInfoIdx;
    if (idx != DISPLAYCONFIG_PATH_MODE_IDX_INVALID && idx < snap->mode_count &&
            snap->modes[idx].infoType == DISPLAYCONFIG_MODE_INFO_TYPE_SOURCE) {
        const DISPLAYCONFIG_SOURCE_MODE *mode = &snap->modes[idx].sourceMode;
        if (width) *width = (int)mode->width;
        if (height) *height = (int)mode->height;
        if (primary) *primary = (mode->position.x == 0 && mode->position.y == 0) ? 1 : 0;
    }
    if (name && capacity) {
        DISPLAYCONFIG_SOURCE_DEVICE_NAME dev = {0};
        dev.header.type = DISPLAYCONFIG_DEVICE_INFO_GET_SOURCE_NAME;
        dev.header.size = sizeof(dev);
        dev.header.adapterId = path->sourceInfo.adapterId;
        dev.header.id = path->sourceInfo.id;
        if (DisplayConfigGetDeviceInfo(&dev.header) != ERROR_SUCCESS) return 0;
        if (!WideCharToMultiByte(CP_UTF8, 0, dev.viewGdiDeviceName, -1, name, (int)capacity, NULL, NULL)) return 0;
    }
    return 1;
}

int bk_win_list_screens(bk_win_screen *out, int capacity, int *physical_count, int *known) {
    if (physical_count) *physical_count = 0;
    if (known) *known = 0;
    DWORD session = 0;
    if (!ProcessIdToSessionId(GetCurrentProcessId(), &session) || session == 0) {
        // Session 0 services cannot reliably see interactive desktop outputs directly.
        return 0;
    }
    display_snapshot active = {0};
    LONG status = snapshot_query(QDC_ONLY_ACTIVE_PATHS, &active);
    if (status != ERROR_SUCCESS) {
        snapshot_free(&active);
        return -1;
    }
    if (known) *known = 1;
    int count = 0;
    int phys = 0;
    for (UINT32 i = 0; i < active.path_count; i++) {
        const DISPLAYCONFIG_PATH_INFO *path = &active.paths[i];
        if (!(path->flags & DISPLAYCONFIG_PATH_ACTIVE)) continue;
        int physical = is_physical_path(path);
        if (physical) phys++;
        if (out && count < capacity) {
            bk_win_screen s = {0};
            s.index = count;
            s.physical = physical;
            source_info_for_path(&active, path, s.name, sizeof(s.name), &s.width, &s.height, &s.primary);
            if (s.width > 0 && s.height > 0) {
                out[count++] = s;
            }
        }
    }
    if (physical_count) *physical_count = phys;
    snapshot_free(&active);
    return count;
}

int bk_win_find_physical_display(char *name, size_t capacity) {
    if (name && capacity) name[0] = 0;
    display_snapshot active = {0};
    LONG status = snapshot_query(QDC_ONLY_ACTIVE_PATHS, &active);
    if (status != ERROR_SUCCESS) {
        snapshot_free(&active);
        return -1;
    }
    int found = 0;
    char fallback[128] = {0};
    for (UINT32 i = 0; i < active.path_count; i++) {
        const DISPLAYCONFIG_PATH_INFO *path = &active.paths[i];
        if (!is_physical_path(path)) continue;
        char candidate[128] = {0};
        int primary = 0;
        if (!source_info_for_path(&active, path, candidate, sizeof(candidate), NULL, NULL, &primary) || !candidate[0]) {
            continue;
        }
        if (primary) {
            snprintf(name, capacity, "%s", candidate);
            found = 1;
            break;
        }
        if (!fallback[0]) {
            snprintf(fallback, sizeof(fallback), "%s", candidate);
        }
    }
    if (!found && fallback[0]) {
        snprintf(name, capacity, "%s", fallback);
        found = 1;
    }
    snapshot_free(&active);
    return found;
}

int bk_win_virtual_stats(bk_win_virtual *d, char *message, size_t capacity) {
    ANYKVM_DISPLAY_STATS s = {0};
    DWORD bytes = 0;
    if (!DeviceIoControl(d->control, ANYKVM_DISPLAY_STATS_QUERY, NULL, 0, &s, sizeof(s), &bytes, NULL) || bytes != sizeof(s) || !s.frequency) return 0;
    double ms = 1000.0 / s.frequency;
    snprintf(message, capacity, "render=%016llx vendor=%04x device=%04x software=%u frames=%llu pending=%llu acquire_total_ms=%.3f finish_total_ms=%.3f interval_total_ms=%.3f interval_max_ms=%.3f late_total_ms=%.3f late_max_ms=%.3f",
        s.render_luid, s.vendor, s.device, s.software, s.frames, s.pending, s.acquire_ticks*ms,
        s.finish_ticks*ms, s.interval_ticks*ms, s.interval_max*ms, s.late_ticks*ms, s.late_max*ms);
    return 1;
}

bk_win_virtual *bk_win_virtual_prepare(char *error, size_t capacity) {
    bk_win_virtual *d = calloc(1, sizeof(*d));
    if (!d) {
        snprintf(error, capacity, "AnyKVM IDD: allocation failed");
        return NULL;
    }
    d->control = INVALID_HANDLE_VALUE;
    WCHAR *path = NULL;
    LONG status = control_path(&path);
    if (status == ERROR_SUCCESS) {
        d->control = CreateFileW(path, GENERIC_READ | GENERIC_WRITE,
            FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, OPEN_EXISTING, 0, NULL);
        if (d->control == INVALID_HANDLE_VALUE) status = GetLastError();
    }
    free(path);
    if (status == ERROR_SUCCESS) {
        DWORD version = 0, bytes = 0;
        if (!DeviceIoControl(d->control, ANYKVM_DISPLAY_QUERY, NULL, 0,
                &version, sizeof(version), &bytes, NULL)) status = GetLastError();
        else if (bytes != sizeof(version) || version != ANYKVM_DISPLAY_VERSION) status = ERROR_REVISION_MISMATCH;
    }
    if (status == ERROR_SUCCESS) status = snapshot_query(QDC_ONLY_ACTIVE_PATHS, &d->original);
    if (status != ERROR_SUCCESS) {
        snprintf(error, capacity,
            "AnyKVM display driver unavailable (Win32 %ld); install the matching AnyKVMDisplay driver and run in an interactive console session", status);
        bk_win_virtual_free(d);
        return NULL;
    }
    return d;
}

static LONG resolve_source(bk_win_virtual *d) {
    display_snapshot active = {0};
    LONG status = snapshot_query(QDC_ONLY_ACTIVE_PATHS, &active);
    if (status == ERROR_SUCCESS) {
        status = ERROR_NOT_FOUND;
        for (UINT32 i = 0; i < active.path_count; i++) {
            if (!same_target(&d->target, &active.paths[i])) continue;
            DISPLAYCONFIG_SOURCE_DEVICE_NAME name = {0};
            name.header.type = DISPLAYCONFIG_DEVICE_INFO_GET_SOURCE_NAME;
            name.header.size = sizeof(name);
            name.header.adapterId = active.paths[i].sourceInfo.adapterId;
            name.header.id = active.paths[i].sourceInfo.id;
            status = DisplayConfigGetDeviceInfo(&name.header);
            if (status == ERROR_SUCCESS) wcscpy(d->name, name.viewGdiDeviceName);
            break;
        }
    }
    snapshot_free(&active);
    return status;
}

static int primary_virtual_mode(const display_snapshot *active, bk_win_virtual *d,
        int width, int height, int fps) {
    if (active->path_count != 1 || !same_target(&active->paths[0], &d->target)) return 0;
    const DISPLAYCONFIG_PATH_INFO *path = &active->paths[0];
    UINT32 index = path->sourceInfo.modeInfoIdx;
    if (index == DISPLAYCONFIG_PATH_MODE_IDX_INVALID || index >= active->mode_count ||
            active->modes[index].infoType != DISPLAYCONFIG_MODE_INFO_TYPE_SOURCE) return 0;
    const DISPLAYCONFIG_SOURCE_MODE *mode = &active->modes[index].sourceMode;
    return mode->width == (UINT32)width && mode->height == (UINT32)height &&
        !mode->position.x && !mode->position.y && path->targetInfo.refreshRate.Denominator &&
        path->targetInfo.refreshRate.Numerator == (UINT64)(UINT32)fps * path->targetInfo.refreshRate.Denominator;
}

static LONG activate_virtual(bk_win_virtual *d, int width, int height, int fps) {
    ULONGLONG deadline = GetTickCount64() + 5000, stable_since = 0, next_apply = 0;
    int stable = 0;
    d->active = 0;
    do {
        display_snapshot active = {0};
        LONG status = snapshot_query(QDC_ONLY_ACTIVE_PATHS, &active);
        int correct = status == ERROR_SUCCESS && primary_virtual_mode(&active, d, width, height, fps);
        snapshot_free(&active);
        ULONGLONG now = GetTickCount64();
        if (correct) {
            if (!stable) {stable_since = now; stable = 1;}
            // Arrival and restoration can complete asynchronously after
            // SetDisplayConfig returns. A single matching sample is not a
            // stable primary-output assignment on rapid reconnect.
            if (now - stable_since >= 250) {d->active = 1; return ERROR_SUCCESS;}
        } else {
            stable = 0;
            if (now >= next_apply) {
                status = find_idd(&d->target);
                if (status != ERROR_SUCCESS) return status;
                DISPLAYCONFIG_PATH_INFO path = d->target;
                path.flags = DISPLAYCONFIG_PATH_ACTIVE;
                DISPLAYCONFIG_MODE_INFO source = {0};
                source.infoType = DISPLAYCONFIG_MODE_INFO_TYPE_SOURCE;
                source.id = path.sourceInfo.id;
                source.adapterId = path.sourceInfo.adapterId;
                source.sourceMode.width = width;
                source.sourceMode.height = height;
                source.sourceMode.pixelFormat = DISPLAYCONFIG_PIXELFORMAT_32BPP;
                path.sourceInfo.modeInfoIdx = 0;
                path.targetInfo.modeInfoIdx = DISPLAYCONFIG_PATH_MODE_IDX_INVALID;
                path.targetInfo.refreshRate = (DISPLAYCONFIG_RATIONAL){(UINT32)fps, 1};
                path.targetInfo.rotation = DISPLAYCONFIG_ROTATION_IDENTITY;
                path.targetInfo.scaling = DISPLAYCONFIG_SCALING_IDENTITY;
                path.targetInfo.scanLineOrdering = DISPLAYCONFIG_SCANLINE_ORDERING_PROGRESSIVE;
                d->changed = 1;
                status = SetDisplayConfig(1, &path, 1, &source,
                    SDC_APPLY | SDC_USE_SUPPLIED_DISPLAY_CONFIG | SDC_ALLOW_CHANGES);
                if (status != ERROR_SUCCESS) return status;
                next_apply = GetTickCount64() + 100;
            }
        }
        Sleep(25);
    } while (GetTickCount64() < deadline);
    return ERROR_RETRY;
}

int bk_win_virtual_set(bk_win_virtual *d, int width, int height, int fps,
        char *name, size_t name_capacity, int *actual_w, int *actual_h, int *actual_fps,
        char *error, size_t capacity) {
    ANYKVM_DISPLAY_MODE mode = {ANYKVM_DISPLAY_VERSION, (UINT32)width, (UINT32)height, (UINT32)fps};
    if (!AnyKVMDisplayValidMode(&mode)) {
        snprintf(error, capacity, "invalid AnyKVM virtual display mode %dx%d@%d", width, height, fps);
        return 0;
    }
    if (memcmp(&d->mode, &mode, sizeof(mode))) {
        DWORD bytes = 0;
        ANYKVM_DISPLAY_TARGET target = {0};
        DWORD failure = ERROR_SUCCESS;
        ULONGLONG ready_deadline = GetTickCount64() + 5000;
        do {
            if (DeviceIoControl(d->control, ANYKVM_DISPLAY_SET_MODE, &mode, sizeof(mode), &target, sizeof(target), &bytes, NULL)) {
                failure = ERROR_SUCCESS;
                break;
            }
            failure = GetLastError();
            if (failure != ERROR_NOT_READY) break;
            Sleep(50);
        } while (GetTickCount64() < ready_deadline);
        if (failure != ERROR_SUCCESS) {
            snprintf(error, capacity, "create/update AnyKVM display failed (Win32 %lu)", failure);
            return 0;
        }
        // A successful arrival can extend the desktop before takeover.
        d->changed = 1;
        if (bytes != sizeof(target) || target.version != ANYKVM_DISPLAY_VERSION) {
            snprintf(error, capacity, "AnyKVM display driver returned an incompatible target identity");
            return 0;
        }
        d->target.targetInfo.adapterId.LowPart = target.adapter_low;
        d->target.targetInfo.adapterId.HighPart = target.adapter_high;
        d->target.targetInfo.id = target.target_id;
        d->mode = mode;
        d->active = 0;
    }
    {
        LONG discovery = ERROR_NOT_FOUND;
        ULONGLONG deadline = GetTickCount64() + 5000;
        do {
            discovery = find_idd(&d->target);
            if (discovery == ERROR_SUCCESS || discovery == ERROR_DUP_NAME) break;
            Sleep(50);
        } while (GetTickCount64() < deadline);
        if (discovery != ERROR_SUCCESS) {
            snprintf(error, capacity, "AnyKVM monitor publication failed (Win32 %ld)", discovery);
            return 0;
        }
        LONG status = activate_virtual(d, width, height, fps);
        if (status != ERROR_SUCCESS) {
            snprintf(error, capacity, "stabilize primary virtual output failed (Win32 %ld)", status);
            return 0;
        }
    }
    // Resolve by target identity on every reopen. A stale GDI name must never
    // capture a physical output after Windows re-enumerates displays.
    LONG source_status = resolve_source(d);
    if (source_status != ERROR_SUCCESS) {
        snprintf(error, capacity, "resolve virtual output failed (Win32 %ld)", source_status);
        return 0;
    }
    DEVMODEW current = {0};
    current.dmSize = sizeof(current);
    if (!EnumDisplaySettingsExW(d->name, ENUM_CURRENT_SETTINGS, &current, 0) ||
            (int)current.dmPelsWidth != width || (int)current.dmPelsHeight != height ||
            (int)current.dmDisplayFrequency != fps || current.dmPosition.x || current.dmPosition.y) {
        snprintf(error, capacity, "Windows did not apply primary virtual mode %dx%d@%d at (0,0)", width, height, fps);
        return 0;
    }
    if (!WideCharToMultiByte(CP_UTF8, 0, d->name, -1, name, (int)name_capacity, NULL, NULL)) {
        snprintf(error, capacity, "virtual display name conversion failed");
        return 0;
    }
    *actual_w = current.dmPelsWidth;
    *actual_h = current.dmPelsHeight;
    *actual_fps = current.dmDisplayFrequency;
    return 1;
}

int bk_win_virtual_restore(bk_win_virtual *d, char *error, size_t capacity) {
    if (!d->changed) return 1;
    if (!d->original.path_count) {
        // A genuinely headless host started without any active output. Closing
        // the control lease removes the only display and restores that state.
        d->changed = d->active = 0;
        return 1;
    }
    display_snapshot all = {0};
    LONG status = snapshot_query(QDC_ALL_PATHS, &all);
    DISPLAYCONFIG_PATH_INFO *paths = calloc(d->original.path_count ? d->original.path_count : 1, sizeof(*paths));
    UINT32 count = 0;
    if (!paths) status = ERROR_OUTOFMEMORY;
    if (status == ERROR_SUCCESS) {
        // A monitor unplugged during the session cannot be restored. Preserve
        // the modes/positions of the remaining original targets.
        for (UINT32 i = 0; i < d->original.path_count; i++) {
            for (UINT32 j = 0; j < all.path_count; j++) {
                if (all.paths[j].targetInfo.targetAvailable && same_target(&d->original.paths[i], &all.paths[j])) {
                    paths[count++] = d->original.paths[i];
                    break;
                }
            }
        }
        status = count ? SetDisplayConfig(count, paths, d->original.mode_count, d->original.modes,
            SDC_APPLY | SDC_USE_SUPPLIED_DISPLAY_CONFIG) : ERROR_NOT_FOUND;
        if (count && status != ERROR_SUCCESS)
            status = SetDisplayConfig(count, paths, d->original.mode_count, d->original.modes,
                SDC_APPLY | SDC_USE_SUPPLIED_DISPLAY_CONFIG | SDC_ALLOW_CHANGES);
    }
    free(paths);
    snapshot_free(&all);
    if (status != ERROR_SUCCESS) {
        snprintf(error, capacity, "restore original display layout failed (Win32 %ld)", status);
        return 0;
    }
    d->changed = d->active = 0;
    return 1;
}

void bk_win_virtual_free(bk_win_virtual *d) {
    if (!d) return;
    if (d->control != INVALID_HANDLE_VALUE) CloseHandle(d->control);
    snapshot_free(&d->original);
    free(d);
}
