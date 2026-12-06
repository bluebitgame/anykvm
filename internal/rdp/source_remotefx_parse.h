/* Included for CPU RGB output and GPU tile output separately. */
#if FX_TILE_OUTPUT
int bk_fx_decode_tiles(int tier, const uint8_t *wire, size_t bytes,
                      int width, int height, uintptr_t context, uintptr_t sink) {
    if (!wire || !context || !sink || bytes < 17 || width <= 0 || height <= 0 ||
        width > 8192 || height > 8192 || (size_t)width*height > (16u<<20) ||
        tier < 0 || tier >= 8 || !fx_kernels[tier].transform) return 0;
#else
int bk_fx_decode(int tier, const uint8_t *wire, size_t bytes, uint8_t *pixels,
                 size_t capacity, int width, int height) {
    if (!wire || !pixels || bytes < 17 || width <= 0 || height <= 0 || width > 8192 || height > 8192 ||
        (size_t)width*height > (16u<<20) || capacity < (size_t)width*height*4 ||
        tier < 0 || tier >= 8 || !fx_kernels[tier].transform) return 0;
#endif
    const fx_kernel *kernel = &fx_kernels[tier];
    if (!fx_work_budget(wire, bytes)) return 0;
    fx_rect dest = fx_rectangle(wire+5);
    if (dest.right <= dest.left || dest.bottom <= dest.top || dest.right > (unsigned)width ||
        dest.bottom > (unsigned)height || fx_u32(wire+13) != bytes-17) return 0;
    const uint8_t *regions = NULL;
    unsigned region_count = 0;
    for (size_t pos = 17; pos < bytes;) {
        if (bytes-pos < 6) return 0;
        const uint8_t *block = wire+pos;
        size_t size = fx_u32(block+2);
        if (size < 6 || size > bytes-pos) return 0;
        pos += size;
        unsigned kind = fx_u16(block);
        if (kind == 0xccc6) {
            if (size < 15) return 0;
            region_count = fx_u16(block+9);
            if (15u + (size_t)region_count*8 != size) return 0;
            regions = block+11;
        } else if (kind == 0xccc7) {
            if (size < 22 || fx_u16(block+8) != 0xcac2 || block[15] != 64) return 0;
            unsigned mode = (fx_u16(block+12) >> 10) & 15;
            if (mode != 1 && mode != 4) return 0;
            size_t end = 22 + (size_t)block[14]*5;
            if (end > size || fx_u32(block+18) != size-end) return 0;
            const uint8_t *tables = block+22;
            for (unsigned i = 0, count = fx_u16(block+16); i < count; i++) {
                if (size-end < 19) return 0;
                const uint8_t *tile = block+end;
                size_t n = fx_u32(tile+2);
                if (fx_u16(tile) != 0xcac3 || n < 19 || n > size-end) return 0;
                int16_t planes[3][4096];
                size_t consumed = 19;
                for (unsigned c = 0; c < 3; c++) {
                    size_t length = fx_u16(tile+13+2*c), index = (size_t)tile[6+c]*5;
                    if (length > n-consumed || index+5 > end-22) return 0;
                    const uint8_t *q = tables+index;
                    for (unsigned k = 0; k < 5; k++) if (!(q[k]&15) || !(q[k]>>4)) return 0;
                    if (!fx_entropy(tile+consumed, length, mode, planes[c])) return 0;
                    kernel->transform(planes[c], q);
                    consumed += length;
                }
                if (consumed != n) return 0;
#if FX_TILE_OUTPUT
                if (!fx_emit((void *)context, (bk_fx_tile_sink)sink, planes,
                             dest.left+64*fx_u16(tile+9), dest.top+64*fx_u16(tile+11),
                             dest, regions, region_count)) return 0;
#else
                fx_blit(kernel, pixels, (unsigned)width, planes,
                        dest.left+64*fx_u16(tile+9), dest.top+64*fx_u16(tile+11),
                        dest, regions, region_count);
#endif
                end += n;
            }
            if (end != size) return 0;
        }
    }
    return 1;
}
