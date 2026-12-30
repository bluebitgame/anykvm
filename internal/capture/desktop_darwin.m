#import <CoreGraphics/CoreGraphics.h>
#import <IOKit/graphics/IOGraphicsTypes.h>
#include <dlfcn.h>
#include "desktop_darwin.h"
#include "virtual_desktop_darwin.h"

static bool display_flag(CFDictionaryRef info, CFStringRef key) {
    CFTypeRef value = CFDictionaryGetValue(info, key);
    if (!value) return false;
    if (CFGetTypeID(value) == CFBooleanGetTypeID()) return CFBooleanGetValue(value);
    int flag = 0;
    return CFGetTypeID(value) == CFNumberGetTypeID() &&
           CFNumberGetValue(value, kCFNumberIntType, &flag) && flag != 0;
}

static bool physical_display(CGDirectDisplayID id) {
    // WindowServer's headless placeholder has the FourCC model 'virt'.
    if (CGDisplayModelNumber(id) == 0x76697274) return false;
    if (CGDisplayIsBuiltin(id)) return true;
    // WindowServer can publish a generic output when the last monitor is
    // unplugged. An active display ID alone does not prove a panel exists.
    // Also exclude AnyKVM's own virtual displays (including retiring ones)
    // even if the optional CoreDisplay SPI is unavailable.
    uint32_t vendor = CGDisplayVendorNumber(id);
    if (!vendor || vendor == kDisplayVendorIDUnknown || vendor == BK_VIRTUAL_DISPLAY_VENDOR_ID) return false;

    // CoreDisplay can also distinguish third-party virtual screens and AirPlay.
    // Resolve this optional SPI at runtime, as with virtual desktop takeover.
    typedef CFDictionaryRef (*display_info_fn)(CGDirectDisplayID);
    display_info_fn copy_info = (display_info_fn)dlsym(RTLD_DEFAULT, "CoreDisplay_DisplayCreateInfoDictionary");
    CFDictionaryRef info = copy_info ? copy_info(id) : NULL;
    if (!info) return true;
    bool virtual_device = display_flag(info, CFSTR("kCGDisplayIsVirtualDevice")) ||
                          display_flag(info, CFSTR("kCGDisplayIsAirPlay"));
    CFRelease(info);
    return !virtual_device;
}

int bk_display_find_physical(uint32_t excluded, int *index, uint32_t *display) {
    *index = 0;
    *display = 0;
    CGDirectDisplayID ids[64];
    uint32_t count = 0;
    CGError status = CGGetActiveDisplayList(64, ids, &count);
    if (status != kCGErrorSuccess) return status;
    // Active display order is main first, just as for screen:N.
    for (uint32_t i = 0; i < count; i++) {
        if (!ids[i] || ids[i] == excluded || !physical_display(ids[i])) continue;
        *display = ids[i];
        *index = (int)i;
        break;
    }
    return kCGErrorSuccess;
}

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
