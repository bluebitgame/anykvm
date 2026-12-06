#define WINVER 0x0a00
#include <windows.h>
#include <setupapi.h>
#include <stdio.h>
#include <stdlib.h>
#include <wchar.h>
#include "../../../drivers/windows/AnyKVMDisplay/Protocol.h"

static ULONGLONG now;
static int extended, applies, bounce, never_stable, denied;
static LONG fake_sizes(UINT32 flags, UINT32 *paths, UINT32 *modes) {
    *paths = flags == QDC_ALL_PATHS || extended ? 2 : 1;
    *modes = 2;
    return ERROR_SUCCESS;
}
static LONG fake_query(UINT32 flags, UINT32 *count, DISPLAYCONFIG_PATH_INFO *paths,
        UINT32 *mode_count, DISPLAYCONFIG_MODE_INFO *modes, DISPLAYCONFIG_TOPOLOGY_ID *topology) {
    (void)topology;
    UINT32 needed = flags == QDC_ALL_PATHS || extended ? 2 : 1;
    if (*count < needed || *mode_count < 2) return ERROR_INSUFFICIENT_BUFFER;
    memset(paths, 0, needed * sizeof(*paths));
    memset(modes, 0, 2 * sizeof(*modes));
    *count = needed;
    *mode_count = 2;
    DISPLAYCONFIG_PATH_INFO *virtual_path = &paths[needed - 1];
    virtual_path->sourceInfo.adapterId.LowPart = 77;
    virtual_path->sourceInfo.id = 1;
    virtual_path->sourceInfo.modeInfoIdx = 1;
    virtual_path->targetInfo.adapterId.LowPart = 77;
    virtual_path->targetInfo.id = 256;
    virtual_path->targetInfo.targetAvailable = TRUE;
    virtual_path->targetInfo.refreshRate = (DISPLAYCONFIG_RATIONAL){30, 1};
    virtual_path->flags = DISPLAYCONFIG_PATH_ACTIVE;
    modes[1].infoType = DISPLAYCONFIG_MODE_INFO_TYPE_SOURCE;
    modes[1].sourceMode.width = 1440;
    modes[1].sourceMode.height = 900;
    modes[1].sourceMode.position.x = extended ? 1440 : 0;
    return ERROR_SUCCESS;
}
static LONG fake_set(UINT32 count, DISPLAYCONFIG_PATH_INFO *paths, UINT32 mode_count,
        DISPLAYCONFIG_MODE_INFO *modes, UINT32 flags) {
    (void)flags;
    applies++;
    if (denied) return ERROR_ACCESS_DENIED;
    if (count != 1 || mode_count != 1 || paths[0].targetInfo.id != 256 ||
        modes[0].sourceMode.position.x || modes[0].sourceMode.position.y) return ERROR_INVALID_PARAMETER;
    extended = never_stable;
    return ERROR_SUCCESS;
}
static LONG fake_info(DISPLAYCONFIG_DEVICE_INFO_HEADER *header) {
    DISPLAYCONFIG_SOURCE_DEVICE_NAME *name = (DISPLAYCONFIG_SOURCE_DEVICE_NAME *)header;
    wcscpy(name->viewGdiDeviceName, L"\\\\.\\DISPLAY7");
    return ERROR_SUCCESS;
}
static BOOL fake_settings(LPCWSTR name, DWORD index, DEVMODEW *mode, DWORD flags) {
    (void)name; (void)index; (void)flags;
    mode->dmPelsWidth = 1440;
    mode->dmPelsHeight = 900;
    mode->dmDisplayFrequency = 30;
    mode->dmPosition.x = extended ? 1440 : 0;
    return TRUE;
}
static ULONGLONG fake_tick(void) {return now;}
static void fake_sleep(DWORD ms) {
    now += ms;
    if (bounce && applies == 1 && now >= 50) extended = 1;
}
#define GetDisplayConfigBufferSizes fake_sizes
#define QueryDisplayConfig fake_query
#define SetDisplayConfig fake_set
#define DisplayConfigGetDeviceInfo fake_info
#define EnumDisplaySettingsExW fake_settings
#define GetTickCount64 fake_tick
#define Sleep fake_sleep
#include "../virtual_display_windows.c"

#define CHECK(test) do {if (!(test)) {fprintf(stderr,"topology check failed at %d: %s\n",__LINE__,#test); return 1;}} while (0)
static bk_win_virtual desktop(int cached_active) {
    bk_win_virtual d = {0};
    d.active = cached_active;
    d.mode = (ANYKVM_DISPLAY_MODE){ANYKVM_DISPLAY_VERSION, 1440, 900, 30};
    d.target.targetInfo.adapterId.LowPart = 77;
    d.target.targetInfo.id = 256;
    return d;
}
static int set(bk_win_virtual *d, char *error) {
    char name[128]; int w, h, fps;
    return bk_win_virtual_set(d,1440,900,30,name,sizeof(name),&w,&h,&fps,error,512);
}
int main(void) {
    char error[512] = {0};
    bk_win_virtual d = desktop(1);
    extended = 1;
    CHECK(set(&d,error));
    CHECK(applies == 1 && !extended && d.active);

    d = desktop(0);
    now = applies = 0; extended = bounce = 1;
    CHECK(set(&d,error));
    CHECK(applies == 2 && !extended && d.active && now >= 350);

    d = desktop(1);
    now = applies = bounce = 0; extended = never_stable = 1;
    CHECK(!set(&d,error));
    CHECK(!d.active && now >= 5000 && applies > 1);

    d = desktop(0);
    now = applies = never_stable = 0; extended = denied = 1;
    CHECK(!set(&d,error));
    CHECK(applies == 1 && !d.active);
    return 0;
}
