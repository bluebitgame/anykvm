#import <CoreGraphics/CoreGraphics.h>
#import <IOKit/graphics/IOGraphicsTypes.h>
#include <assert.h>
#include <dlfcn.h>
#include <string.h>

static uint32_t ids[8], count;
static CGError status;
static CGError active(uint32_t max, CGDirectDisplayID *out, uint32_t *n) {
    assert(max >= count);
    memcpy(out, ids, count * sizeof(*ids));
    *n = count;
    return status;
}

static CFDictionaryRef display_info(CGDirectDisplayID id) {
    if (id != 3 && id != 4) return NULL;
    const void *key = id == 3 ? CFSTR("kCGDisplayIsVirtualDevice") : CFSTR("kCGDisplayIsAirPlay");
    const void *value = kCFBooleanTrue;
    return CFDictionaryCreate(NULL, &key, &value, 1, &kCFTypeDictionaryKeyCallBacks,
                              &kCFTypeDictionaryValueCallBacks);
}

#define CGGetActiveDisplayList active
#define CGDisplayModelNumber(id) ((id) == 8 ? 0x76697274 : 1)
#define CGDisplayIsBuiltin(id) ((id) == 7)
#define CGDisplayVendorNumber(id) ((id) == 1 ? kDisplayVendorIDUnknown : (id) == 7 ? 0 : (id) == 9 ? BK_VIRTUAL_DISPLAY_VENDOR_ID : 0x1234)
#define dlsym(handle, name) display_info
#include "../desktop_darwin.m"

static void check(int expected_index, uint32_t expected_id) {
    uint32_t id = 0;
    int index = 0;
    assert(bk_display_find_physical(2, &index, &id) == status);
    assert(id == expected_id && index == expected_index);
}

int main(void) {
    check(0, 0);
    // Generic WindowServer output, retained AnyKVM display, virtual and AirPlay.
    ids[0] = 1; ids[1] = 2; ids[2] = 3; ids[3] = 4; count = 4;
    check(0, 0);
    ids[0] = 8; // Headless placeholder with a nonzero vendor.
    check(0, 0);
    ids[0] = 9; // Retiring/leftover AnyKVM virtual display (0x414b).
    check(0, 0);
    ids[4] = 5; ids[5] = 6; count = 6;
    check(4, 5);
    ids[0] = 6;
    check(0, 6);
    ids[0] = 7;
    check(0, 7);
    status = kCGErrorFailure;
    check(0, 0);
    return 0;
}
