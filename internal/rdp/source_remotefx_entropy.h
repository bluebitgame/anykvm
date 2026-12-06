#ifndef ANYKVM_SOURCE_REMOTEFX_ENTROPY_H
#define ANYKVM_SOURCE_REMOTEFX_ENTROPY_H
#include <stddef.h>
#include <stdint.h>
#ifdef FX_FREESTANDING
void *memset(void *,int,size_t);
void *memcpy(void *,const void *,size_t);
#else
#include <string.h>
#endif

typedef struct {
    const uint8_t *data;
    size_t bytes, pos;
    uint64_t pending;
    unsigned used;
    int short_input;
} fx_reader;

static uint32_t fx_read(fx_reader *r, unsigned count) {
    if (!count) return 0;
    while (r->used < count && r->pos < r->bytes) {
        r->pending = (r->pending << 8) | r->data[r->pos++];
        r->used += 8;
    }
    if (r->used < count) { r->short_input = 1; return 0; }
    r->used -= count;
    return (uint32_t)(r->pending >> r->used) & ((1u << count) - 1);
}

/* Count unary Rice prefixes in the reservoir without reading one bit at a
 * time. Refill only at byte boundaries; never load past the component. */
static unsigned fx_ones(fx_reader *r) {
    unsigned count = 0;
    for (;;) {
        if (!r->used) {
            if (r->pos == r->bytes) { r->short_input = 1; return count; }
            size_t left = r->bytes - r->pos;
            if (left >= 8) {
                uint64_t word;
                memcpy(&word, r->data + r->pos, 8);
#if !defined(__BYTE_ORDER__) || __BYTE_ORDER__ != __ORDER_BIG_ENDIAN__
                word = __builtin_bswap64(word);
#endif
                r->pending = word; r->pos += 8; r->used = 64;
            } else {
                r->pending = r->data[r->pos++]; r->used = 8;
            }
        }
        uint64_t inverse = ~(r->pending << (64 - r->used));
        unsigned n = inverse ? (unsigned)__builtin_clzll(inverse) : 64;
        if (n > r->used) n = r->used;
        r->used -= n; count += n;
        if (count > 65535) return count;
        if (r->used) { r->used--; return count; }
    }
}
static unsigned fx_min(unsigned a, unsigned b) { return a < b ? a : b; }
static unsigned fx_sub(unsigned a, unsigned b) { return a > b ? a - b : 0; }
static int16_t fx_signed(unsigned code) {
    return (int16_t)((code & 1) ? -(int)((code + 1) / 2) : (int)(code / 2));
}
static int fx_entropy(const uint8_t *data, size_t bytes, int mode, int16_t *out) {
    if (!bytes) return 0;
    fx_reader r = {.data = data, .bytes = bytes};
    unsigned kp = 8, rp = 8, i = 0;
    memset(out, 0, 4096 * sizeof(*out));
    while (i < 4096 && (r.pos < bytes || r.used)) {
        unsigned sign = 0, run_mode = kp >= 8;
        if (run_mode) {
            while (!fx_read(&r, 1)) {
                if (r.short_input) return 1;
                i += 1u << (kp / 8); kp = fx_min(80, kp + 4);
                if (i >= 4096) return 1;
            }
            i += fx_read(&r, kp / 8);
            if (i >= 4096) return 1;
            sign = fx_read(&r, 1);
        }
        unsigned quotient = fx_ones(&r);
        if (quotient > 65535) return 0;
        unsigned code = (quotient << (rp / 8)) | fx_read(&r, rp / 8);
        if (r.short_input) return 1;
        if (code > 65535) return 0;
        if (!quotient) rp = fx_sub(rp, 2);
        else if (quotient > 1) rp = fx_min(80, rp + quotient);
        if (run_mode) {
            kp = fx_sub(kp, 6);
            out[i++] = (int16_t)(sign ? -(int)(code + 1) : (int)(code + 1));
        } else if (mode == 1) {
            kp = code ? fx_sub(kp, 3) : fx_min(80, kp + 3);
            out[i++] = fx_signed(code);
        } else {
            unsigned count = code ? 32u - (unsigned)__builtin_clz(code) : 0;
            unsigned a = fx_read(&r, count);
            if (r.short_input) return 1;
            if (a > code) return 0;
            unsigned b = code - a;
            if (!a && !b) kp = fx_min(80, kp + 6);
            else if (a && b) kp = fx_sub(kp, 6);
            out[i++] = fx_signed(a);
            if (i < 4096) out[i++] = fx_signed(b);
        }
    }
    return 1;
}

#endif
