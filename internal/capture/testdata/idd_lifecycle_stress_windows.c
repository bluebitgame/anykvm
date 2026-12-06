#define WINVER 0x0a00
#include <windows.h>
#include <setupapi.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <wchar.h>
#include "Protocol.h"

// Generate real composition updates on the secondary output. An idle desktop
// can leave an otherwise active swap chain waiting for a new presentation.
static HWND paint_target(const ANYKVM_DISPLAY_TARGET *target, HWND window, int tick) {
    UINT32 path_count = 0, mode_count = 0;
    if (GetDisplayConfigBufferSizes(QDC_ONLY_ACTIVE_PATHS, &path_count, &mode_count)) return window;
    DISPLAYCONFIG_PATH_INFO *paths = calloc(path_count ? path_count : 1, sizeof(*paths));
    DISPLAYCONFIG_MODE_INFO *modes = calloc(mode_count ? mode_count : 1, sizeof(*modes));
    if (!paths || !modes) {free(paths); free(modes); return window;}
    if (!QueryDisplayConfig(QDC_ONLY_ACTIVE_PATHS, &path_count, paths, &mode_count, modes, NULL)) {
        for (UINT32 i = 0; i < path_count; i++) {
            DISPLAYCONFIG_PATH_INFO *path = &paths[i];
            if (path->targetInfo.id != target->target_id ||
                path->targetInfo.adapterId.LowPart != target->adapter_low ||
                path->targetInfo.adapterId.HighPart != target->adapter_high) continue;
            DISPLAYCONFIG_SOURCE_DEVICE_NAME source = {0};
            source.header.type = DISPLAYCONFIG_DEVICE_INFO_GET_SOURCE_NAME;
            source.header.size = sizeof(source);
            source.header.adapterId = path->sourceInfo.adapterId;
            source.header.id = path->sourceInfo.id;
            DEVMODEW mode = {0};
            mode.dmSize = sizeof(mode);
            if (DisplayConfigGetDeviceInfo(&source.header) ||
                !EnumDisplaySettingsW(source.viewGdiDeviceName, ENUM_CURRENT_SETTINGS, &mode)) break;
            if (!window) window = CreateWindowExW(WS_EX_TOOLWINDOW | WS_EX_NOACTIVATE | WS_EX_TOPMOST,
                L"STATIC", L"AnyKVM lifecycle fixture", WS_POPUP, 0, 0, 64, 64, NULL, NULL, NULL, NULL);
            if (window) {
                SetWindowPos(window, HWND_TOPMOST, mode.dmPosition.x + 16, mode.dmPosition.y + 16,
                    64, 64, SWP_NOACTIVATE | SWP_SHOWWINDOW);
                HDC dc = GetDC(window);
                HBRUSH brush = CreateSolidBrush(tick % 2 ? RGB(30, 70, 180) : RGB(200, 80, 20));
                RECT rect = {0, 0, 64, 64};
                FillRect(dc, &rect, brush);
                DeleteObject(brush);
                ReleaseDC(window, dc);
                GdiFlush();
            }
            break;
        }
    }
    free(paths);
    free(modes);
    return window;
}

static HANDLE open_control(void) {
    HDEVINFO list = SetupDiGetClassDevsW(&ANYKVM_DISPLAY_INTERFACE, NULL, NULL,
        DIGCF_PRESENT | DIGCF_DEVICEINTERFACE);
    if (list == INVALID_HANDLE_VALUE) return INVALID_HANDLE_VALUE;
    SP_DEVICE_INTERFACE_DATA item = {sizeof(item)};
    HANDLE handle = INVALID_HANDLE_VALUE;
    if (SetupDiEnumDeviceInterfaces(list, NULL, &ANYKVM_DISPLAY_INTERFACE, 0, &item)) {
        DWORD size = 0;
        SetupDiGetDeviceInterfaceDetailW(list, &item, NULL, 0, &size, NULL);
        SP_DEVICE_INTERFACE_DETAIL_DATA_W *detail = calloc(1, size);
        if (detail) {
            detail->cbSize = sizeof(*detail);
            if (SetupDiGetDeviceInterfaceDetailW(list, &item, detail, size, NULL, NULL))
                handle = CreateFileW(detail->DevicePath, GENERIC_READ | GENERIC_WRITE,
                    FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, OPEN_EXISTING, 0, NULL);
            free(detail);
        }
    }
    SetupDiDestroyDeviceInfoList(list);
    return handle;
}

static int physical_topology(char *result, size_t capacity) {
    DISPLAY_DEVICEW display = {sizeof(display)};
    size_t used = 0;
    for (DWORD index = 0; EnumDisplayDevicesW(NULL, index, &display, 0); index++) {
        if (!(display.StateFlags & DISPLAY_DEVICE_ATTACHED_TO_DESKTOP)) continue;
        DEVMODEW mode = {0};
        mode.dmSize = sizeof(mode);
        if (!EnumDisplaySettingsW(display.DeviceName, ENUM_CURRENT_SETTINGS, &mode)) return 0;
        if (wcsstr(display.DeviceString, L"AnyKVM")) continue;
        int count = snprintf(result + used, capacity - used,
            "%ls:%ls:%ld,%ld/%lux%lu@%lu/%lu;", display.DeviceName, display.DeviceString,
            mode.dmPosition.x, mode.dmPosition.y, mode.dmPelsWidth, mode.dmPelsHeight,
            mode.dmDisplayFrequency, mode.dmDisplayOrientation);
        if (count < 0 || (size_t)count >= capacity - used) return 0;
        used += count;
    }
    return used > 0;
}

int main(void) {
    setvbuf(stdout, NULL, _IONBF, 0);
    char original[4096] = {0}, current[4096] = {0};
    if (!physical_topology(original, sizeof(original))) {
        fprintf(stderr, "Cannot inspect active physical topology: %lu\n", GetLastError());
        return 1;
    }
    printf("Physical topology before: %s\n", original);
    HANDLE control = open_control();
    if (control == INVALID_HANDLE_VALUE) {
        fprintf(stderr, "Cannot open control interface: %lu\n", GetLastError());
        return 1;
    }
    int success = 0, rendered = 0, explicit_removals = 0, cleanup_removals = 0;
    HWND pattern = NULL;
    DWORD bytes = 0;
    for (int cycle = 0; cycle < 24; cycle++) {
        for (int change = 0; change < 2; change++) {
            if (pattern) {DestroyWindow(pattern); pattern = NULL;}
            int mode_index = (cycle + change) % 3;
            UINT32 widths[] = {1280, 1440, 1680}, heights[] = {720, 900, 1050};
            ANYKVM_DISPLAY_MODE mode = {ANYKVM_DISPLAY_VERSION, widths[mode_index], heights[mode_index], 30};
            ANYKVM_DISPLAY_TARGET target = {0};
            ANYKVM_DISPLAY_STATS before = {0};
            if (!DeviceIoControl(control, ANYKVM_DISPLAY_STATS_QUERY, NULL, 0,
                    &before, sizeof(before), &bytes, NULL) || bytes != sizeof(before)) {
                fprintf(stderr, "Initial stats query failed at %d/%d: error=%lu bytes=%lu expected=%zu\n",
                    cycle, change, GetLastError(), bytes, sizeof(before));
                goto done;
            }
            ULONGLONG ready_deadline = GetTickCount64() + 5000;
            BOOL configured;
            do {
                configured = DeviceIoControl(control, ANYKVM_DISPLAY_SET_MODE, &mode, sizeof(mode),
                    &target, sizeof(target), &bytes, NULL);
                if (configured || GetLastError() != ERROR_NOT_READY) break;
                Sleep(100);
            } while (GetTickCount64() < ready_deadline);
            if (!configured || bytes != sizeof(target)) {
                fprintf(stderr, "Set mode failed at %d/%d: %lu\n", cycle, change, GetLastError());
                goto done;
            }
            ANYKVM_DISPLAY_STATS stats = {0};
            ULONGLONG deadline = GetTickCount64() + 5000;
            int tick = 0;
            do {
                pattern = paint_target(&target, pattern, tick++);
                Sleep(100);
                if (!DeviceIoControl(control, ANYKVM_DISPLAY_STATS_QUERY, NULL, 0,
                        &stats, sizeof(stats), &bytes, NULL) || bytes != sizeof(stats)) {
                    fprintf(stderr, "Stats query failed: %lu\n", GetLastError());
                    goto done;
                }
            } while (stats.frames == before.frames && GetTickCount64() < deadline);
            if (stats.frames > before.frames) rendered++;
            printf("Cycle %02d mode %ux%u@30 target=%08x:%08x/%u frames=%llu pending=%llu\n",
                cycle + 1, mode.width, mode.height, (UINT32)target.adapter_high,
                target.adapter_low, target.target_id, stats.frames, stats.pending);
            if (stats.frames <= before.frames) {
                fprintf(stderr, "Timed out waiting for a new presented frame; lifecycle coverage incomplete.\n");
                goto done;
            }
        }
        if (pattern) {DestroyWindow(pattern); pattern = NULL;}
        if (cycle % 2 == 0) {
            if (!DeviceIoControl(control, ANYKVM_DISPLAY_REMOVE, NULL, 0, NULL, 0, &bytes, NULL)) {
                fprintf(stderr, "Explicit remove failed: %lu\n", GetLastError());
                goto done;
            }
            explicit_removals++;
        }
        // Odd cycles exercise file cleanup rather than an explicit remove.
        CloseHandle(control);
        if (cycle % 2) cleanup_removals++;
        control = INVALID_HANDLE_VALUE;
        Sleep(150);
        current[0] = 0;
        if (!physical_topology(current, sizeof(current)) || strcmp(original, current)) {
            fprintf(stderr, "Physical topology changed: %s\n", current);
            goto done;
        }
        control = open_control();
        if (control == INVALID_HANDLE_VALUE) {
            fprintf(stderr, "Reopen failed: %lu\n", GetLastError());
            goto done;
        }
    }
    success = 1;
done:
    if (pattern) DestroyWindow(pattern);
    if (control != INVALID_HANDLE_VALUE) {
        DeviceIoControl(control, ANYKVM_DISPLAY_REMOVE, NULL, 0, NULL, 0, &bytes, NULL);
        CloseHandle(control);
    }
    printf("Result: %s; rendered modes=%d; explicit removal cycles=%d; file cleanup cycles=%d\n",
        success ? "PASS" : "FAIL", rendered, explicit_removals, cleanup_removals);
    return success ? 0 : 1;
}
