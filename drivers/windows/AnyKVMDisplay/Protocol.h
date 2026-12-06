// SPDX-License-Identifier: GPL-3.0-or-later OR MS-PL
// Applications may use GPL-3.0-or-later; the separate UMDF driver uses MS-PL.
#ifndef ANYKVM_DISPLAY_PROTOCOL_H
#define ANYKVM_DISPLAY_PROTOCOL_H

#include <windows.h>
#include <winioctl.h>

// Fixed-width, pointer-free ABI shared by UMDF and the AnyKVM client.
static const GUID ANYKVM_DISPLAY_INTERFACE =
    {0x6e2e5895, 0x0f48, 0x4788, {0x91, 0x45, 0x5b, 0x71, 0xb8, 0x77, 0x42, 0x66}};
#define ANYKVM_DISPLAY_VERSION 1u
#define ANYKVM_DISPLAY_SET_MODE CTL_CODE(FILE_DEVICE_UNKNOWN, 0x800, METHOD_BUFFERED, FILE_READ_DATA | FILE_WRITE_DATA)
#define ANYKVM_DISPLAY_REMOVE CTL_CODE(FILE_DEVICE_UNKNOWN, 0x801, METHOD_BUFFERED, FILE_READ_DATA | FILE_WRITE_DATA)
#define ANYKVM_DISPLAY_QUERY CTL_CODE(FILE_DEVICE_UNKNOWN, 0x802, METHOD_BUFFERED, FILE_READ_DATA)
#define ANYKVM_DISPLAY_STATS_QUERY CTL_CODE(FILE_DEVICE_UNKNOWN, 0x803, METHOD_BUFFERED, FILE_READ_DATA)

typedef struct {
    UINT32 version, vendor, device, software;
    UINT64 render_luid, frequency, frames, pending, acquire_ticks, finish_ticks;
    UINT64 interval_ticks, interval_max, late_ticks, late_max;
} ANYKVM_DISPLAY_STATS;

typedef struct {
    UINT32 version;
    UINT32 width;
    UINT32 height;
    UINT32 refresh_rate;
} ANYKVM_DISPLAY_MODE;

typedef struct {
    UINT32 version;
    UINT32 adapter_low;
    INT32 adapter_high;
    UINT32 target_id;
} ANYKVM_DISPLAY_TARGET;

static inline int AnyKVMDisplayValidMode(const ANYKVM_DISPLAY_MODE *mode) {
    return mode->version == ANYKVM_DISPLAY_VERSION &&
        mode->width >= 2 && mode->width <= 8192 &&
        mode->height >= 2 && mode->height <= 8192 &&
        mode->refresh_rate >= 1 && mode->refresh_rate <= 240;
}

#endif
