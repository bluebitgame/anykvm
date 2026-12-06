#ifndef ANYKVM_SCREEN_WINDOW_MOVES_H
#define ANYKVM_SCREEN_WINDOW_MOVES_H
#include <limits.h>
#include "screen_damage_darwin.h"

typedef struct {
    uint32_t window;
    int owner;
    CGRect bounds;
} bk_screen_window;

static BOOL bk_window_rect_valid(CGRect r) {
    return isfinite(r.origin.x) && isfinite(r.origin.y) &&
        isfinite(CGRectGetMaxX(r)) && isfinite(CGRectGetMaxY(r)) &&
        r.size.width > 0 && r.size.height > 0;
}

// Keep only geometry, identity and front-to-back order, never window titles.
// A nil result means enumeration failed; an empty snapshot is valid.
static NSData *bk_window_snapshot(NSArray *list) {
    if (![list isKindOfClass:[NSArray class]]) return nil;
    NSMutableData *snapshot = [NSMutableData data];
    for (id entry in list) {
        if (![entry isKindOfClass:[NSDictionary class]]) continue;
        id number = entry[(id)kCGWindowNumber], owner = entry[(id)kCGWindowOwnerPID];
        id layer = entry[(id)kCGWindowLayer], alpha = entry[(id)kCGWindowAlpha];
        id bounds = entry[(id)kCGWindowBounds], visible = entry[(id)kCGWindowIsOnscreen];
        CGRect rect;
        if (![number isKindOfClass:[NSNumber class]] || ![owner isKindOfClass:[NSNumber class]] ||
            ![layer isKindOfClass:[NSNumber class]] || [layer intValue] != 0 ||
            ![alpha isKindOfClass:[NSNumber class]] || !([alpha doubleValue] > 0) ||
            ![visible isKindOfClass:[NSNumber class]] || ![visible boolValue] ||
            [number longLongValue] <= 0 || [number unsignedLongLongValue] > UINT32_MAX ||
            [owner longLongValue] <= 0 || [owner longLongValue] > INT_MAX ||
            ![bounds isKindOfClass:[NSDictionary class]] ||
            !CGRectMakeWithDictionaryRepresentation((CFDictionaryRef)bounds, &rect) ||
            !bk_window_rect_valid(rect)) continue;
        bk_screen_window window = {[number unsignedIntValue], [owner intValue], rect};
        [snapshot appendBytes:&window length:sizeof(window)];
        break;
    }
    return snapshot;
}

// One absolute frontmost eligible window; consumers own the retained baseline.
static NSData *bk_window_foreground(NSData *windows, CGRect display, CGRect content) {
    if(windows.length<sizeof(bk_screen_window)||!bk_window_rect_valid(display)||!bk_window_rect_valid(content))return [NSData data];
    const bk_screen_window *window=windows.bytes;
    double sx=content.size.width/display.size.width,sy=content.size.height/display.size.height;
    CGRect r=window->bounds;
    double x0=content.origin.x+(r.origin.x-display.origin.x)*sx;
    double y0=content.origin.y+(r.origin.y-display.origin.y)*sy;
    double x1=x0+r.size.width*sx,y1=y0+r.size.height*sy;
    if(!isfinite(x0)||!isfinite(y0)||!isfinite(x1)||!isfinite(y1)||
       fabs(x0)>16777216||fabs(y0)>16777216||fabs(x1)>16777216||fabs(y1)>16777216||
       fabs(x0-round(x0))>1e-6||fabs(y0-round(y0))>1e-6||fabs(x1-round(x1))>1e-6||fabs(y1-round(y1))>1e-6)return [NSData data];
    bk_screen_foreground out={((uint64_t)(uint32_t)window->owner<<32)|window->window,
        {(int)round(x0),(int)round(y0),(int)round(x1),(int)round(y1)}};
    return [NSData dataWithBytes:&out length:sizeof(out)];
}

#endif
