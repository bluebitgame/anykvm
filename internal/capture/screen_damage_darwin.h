#ifndef ANYKVM_SCREEN_DAMAGE_H
#define ANYKVM_SCREEN_DAMAGE_H
#include <stdint.h>
typedef struct { int x0, y0, x1, y1; } bk_screen_dirty_rect;
typedef struct { bk_screen_dirty_rect source, destination; } bk_screen_move;
typedef struct { int32_t dx, dy; } bk_screen_tile_offset;
typedef struct {
    uint64_t stream, previous, sequence;
    int valid, count, coalesced, move_count;
    const bk_screen_dirty_rect *rects;
    const bk_screen_move *moves;
    uint64_t tile_previous;
    int tile_count;
    const bk_screen_tile_offset *tiles;
} bk_screen_damage;
void bk_screen_set_damage(void *screen, int enabled);
void bk_screen_set_window_moves(void *screen, int enabled);
int bk_screen_lease_damage(void *lease, bk_screen_damage *out);
#endif
