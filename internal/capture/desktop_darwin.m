#import <CoreGraphics/CoreGraphics.h>
#include "desktop_darwin.h"

uint32_t bk_display_index_id(int index) {
    CGDirectDisplayID ids[32]; uint32_t count = 0;
    if (CGGetActiveDisplayList(32, ids, &count) || index < 0 || (uint32_t)index >= count) return 0;
    return ids[index];
}

int bk_display_current_id(uint32_t display, bk_display_mode *out) {
    if (!display) return 0;
    CGDisplayModeRef mode = CGDisplayCopyDisplayMode(display);
    if (!mode) return 0;
    *out = (bk_display_mode){
        .width = (int)CGDisplayModeGetWidth(mode), .height = (int)CGDisplayModeGetHeight(mode),
        .pixel_width = (int)CGDisplayModeGetPixelWidth(mode), .pixel_height = (int)CGDisplayModeGetPixelHeight(mode),
        .refresh_rate = CGDisplayModeGetRefreshRate(mode), .usable = CGDisplayModeIsUsableForDesktopGUI(mode)};
    CGDisplayModeRelease(mode);
    return out->width > 0 && out->height > 0;
}
