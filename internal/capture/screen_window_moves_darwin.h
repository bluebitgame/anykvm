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
        // Bound both storage and the identity matching work in unusual desktops.
        if (snapshot.length / sizeof(bk_screen_window) == 256) return nil;
        bk_screen_window window = {[number unsignedIntValue], [owner intValue], rect};
        [snapshot appendBytes:&window length:sizeof(window)];
    }
    return snapshot;
}

// CG bounds use global display points (top-left origin); content is already in
// capture pixels. Clip the two ends together so partially offscreen windows
// retain exactly the same integer translation. GPU equality remains mandatory:
// WindowServer geometry and SCK pixels are not an atomic snapshot.
static NSData *bk_window_move_candidates(NSData *previous, NSData *current,
                                         CGRect display, CGRect content, int width, int height) {
    NSMutableData *moves = [NSMutableData data];
    CGRect canvas = CGRectMake(0, 0, width, height);
    if (!previous || !current || width < 1 || height < 1 || width > 8192 || height > 8192 ||
        !bk_window_rect_valid(display) || !bk_window_rect_valid(content) ||
        !CGRectContainsRect(canvas, content)) return moves;
    double sx = content.size.width / display.size.width;
    double sy = content.size.height / display.size.height;
    const bk_screen_window *old = previous.bytes, *now = current.bytes;
    size_t oldCount = previous.length / sizeof(*old), count = current.length / sizeof(*now);
    for (size_t i = 0; i < count && moves.length / sizeof(bk_screen_move) < 64; i++) {
        for (size_t j = 0; j < oldCount; j++) {
            if (now[i].window != old[j].window || now[i].owner != old[j].owner) continue;
            CGRect a = old[j].bounds, b = now[i].bounds;
            if (!CGSizeEqualToSize(a.size, b.size)) break; // Resizes are not copies.
            double dx = (b.origin.x - a.origin.x) * sx, dy = (b.origin.y - a.origin.y) * sy;
            if (!isfinite(dx) || !isfinite(dy) || fabs(dx) >= width || fabs(dy) >= height ||
                fabs(dx - round(dx)) > 1e-6 || fabs(dy - round(dy)) > 1e-6) break;
            int x = (int)round(dx), y = (int)round(dy);
            if (!x && !y) break;
            CGRect source = CGRectMake(content.origin.x + (a.origin.x - display.origin.x) * sx,
                content.origin.y + (a.origin.y - display.origin.y) * sy,
                a.size.width * sx, a.size.height * sy);
            source = CGRectIntersection(source, content);
            source = CGRectIntersection(source, CGRectOffset(content, -x, -y));
            if (CGRectIsNull(source) || !bk_window_rect_valid(source)) break;
            bk_screen_dirty_rect r = {(int)ceil(CGRectGetMinX(source)), (int)ceil(CGRectGetMinY(source)),
                (int)floor(CGRectGetMaxX(source)), (int)floor(CGRectGetMaxY(source))};
            if (r.x1 <= r.x0 || r.y1 <= r.y0) break;
            bk_screen_move move = {r, {r.x0+x, r.y0+y, r.x1+x, r.y1+y}};
            [moves appendBytes:&move length:sizeof(move)];
            break;
        }
    }
    return moves;
}

// Rasterize outward, including window edges. A single offset is only a guess
// for mixed-content tiles; the GPU must compare every pixel before copying.
static NSData *bk_window_tile_offsets(NSData *moves, int width, int height) {
    if (width < 1 || height < 1 || width > 8192 || height > 8192) return nil;
    int cols = (width+63)/64, rows = (height+63)/64;
    NSMutableData *data = [NSMutableData dataWithLength:(size_t)cols*rows*sizeof(bk_screen_tile_offset)];
    bk_screen_tile_offset *tiles = data.mutableBytes;
    unsigned char *used = calloc((size_t)cols*rows, 1);
    if (!used) return nil;
    const bk_screen_move *items = moves.bytes;
    for (size_t i=0; i<moves.length/sizeof(*items); i++) {
        bk_screen_move m = items[i];
        int dx=m.destination.x0-m.source.x0, dy=m.destination.y0-m.source.y0;
        for (int y=m.destination.y0/64; y<(m.destination.y1+63)/64; y++) {
            for (int x=m.destination.x0/64; x<(m.destination.x1+63)/64; x++) {
                if (x<0 || y<0 || x>=cols || y>=rows || used[y*cols+x]) continue;
                used[y*cols+x] = 1; // Frontmost moving window wins this guess.
                tiles[y*cols+x] = (bk_screen_tile_offset){dx,dy};
            }
        }
    }
    free(used);
    return data;
}

// Compose exactly the same source-center lookup as Go's queue merge. Neither
// leased grid is modified. Missing motion breaks only hints, not dirty damage.
static NSData *bk_merge_tile_offsets(NSDictionary *previous, NSDictionary *next, int width, int height) {
    if (width<1 || height<1 || width>8192 || height>8192 || !previous ||
        ![previous[@"stream"] isEqual:next[@"stream"]] ||
        ![previous[@"sequence"] isEqual:next[@"tile_previous"]] ||
        ![previous[@"tile_previous"] unsignedLongLongValue]) return nil;
    int cols=(width+63)/64, rows=(height+63)/64;
    size_t count=(size_t)cols*rows;
    NSData *a=previous[@"tile_offsets"], *b=next[@"tile_offsets"];
    if (a.length!=count*sizeof(bk_screen_tile_offset) || b.length!=a.length) return nil;
    NSMutableData *data=[NSMutableData dataWithLength:a.length];
    const bk_screen_tile_offset *old=a.bytes, *now=b.bytes;
    bk_screen_tile_offset *out=data.mutableBytes;
    for (size_t i=0; i<count; i++) {
        out[i].dx=INT32_MIN;
        int64_t dx=now[i].dx, dy=now[i].dy;
        int64_t x=MIN((int)(i%cols)*64+32,width-1)-dx;
        int64_t y=MIN((int)(i/cols)*64+32,height-1)-dy;
        if (x<0 || y<0 || x>=width || y>=height) continue;
        bk_screen_tile_offset prior=old[y/64*cols+x/64];
        dx+=prior.dx; dy+=prior.dy;
        if (dx<=-width || dx>=width || dy<=-height || dy>=height) continue;
        out[i]=(bk_screen_tile_offset){(int32_t)dx,(int32_t)dy};
    }
    return data;
}
#endif
