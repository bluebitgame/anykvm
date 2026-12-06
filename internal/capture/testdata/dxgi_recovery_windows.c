#include <windows.h>
#include <dxgi1_2.h>
#include <stdint.h>
#include <string.h>
#include "../dxgi_recovery.h"

int main(void) {
    DXGI_OUTPUT_DESC old = {0};
    old.AttachedToDesktop = TRUE;
    old.Monitor = (HMONITOR)(uintptr_t)1;
    old.Rotation = DXGI_MODE_ROTATION_IDENTITY;
    old.DesktopCoordinates = (RECT){0, 0, 1440, 900};
    wcscpy(old.DeviceName, L"\\\\.\\DISPLAY3");
    DXGI_OUTPUT_DESC next = old;
    if (!bk_dxgi_same_output(&old, &next, 30, 1, 30000, 1000)) return 1;
    if (bk_dxgi_same_output(&old, &next, 30, 1, 60, 1)) return 2;
    if (bk_dxgi_same_output(&old, &next, 0, 1, 30, 1)) return 3;
    next.DesktopCoordinates.left++;
    if (bk_dxgi_same_output(&old, &next, 30, 1, 30, 1)) return 4;
    next = old; next.DesktopCoordinates.bottom++;
    if (bk_dxgi_same_output(&old, &next, 30, 1, 30, 1)) return 5;
    next = old; next.Rotation = DXGI_MODE_ROTATION_ROTATE90;
    if (bk_dxgi_same_output(&old, &next, 30, 1, 30, 1)) return 6;
    next = old; next.AttachedToDesktop = FALSE;
    if (bk_dxgi_same_output(&old, &next, 30, 1, 30, 1)) return 7;
    next = old; next.Monitor = (HMONITOR)(uintptr_t)2;
    if (bk_dxgi_same_output(&old, &next, 30, 1, 30, 1)) return 8;
    next = old; wcscpy(next.DeviceName, L"\\\\.\\DISPLAY4");
    if (bk_dxgi_same_output(&old, &next, 30, 1, 30, 1)) return 9;
    return 0;
}
