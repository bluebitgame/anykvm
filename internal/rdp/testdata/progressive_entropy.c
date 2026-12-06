#include "binary_stdio.h"
// Exercise the native entropy functions independently of color conversion/DWT.
#include "../progressive_native.c"

int main(void) {
    if (!binary_stdio()) return 90;
    char message[256];
    rfx_encoder *e = bk_rfx_open(message, sizeof(message));
    if (!e) return 1;
    // Force both single-byte and full-word writes through buffer growth.
    e->output = realloc(e->output, 1);
    e->capacity = 1;
    uint32_t request[4];
    int local_growth = 0, symbol_growth[3] = {0,0,0};
    while (fread(request, sizeof(request), 1, stdin) == 1) {
        unsigned kind = request[0], mode = request[1], count = request[2], extra = request[3];
        if (count > 4096 || !bk_rfx_set_simd(e, (int)mode)) return 2;
        e->length = 0; e->failed = 0; e->pending = 0; e->used = 0;
        if ((kind >= 4 && kind <= 6) && !symbol_growth[kind-4]++) {
            e->output = realloc(e->output,1); e->capacity = 1;
        }
        if (kind == 3) {
            if (!local_growth++) { e->output = realloc(e->output, 1); e->capacity = 1; }
            size_t limit = e->output_limit ? e->output_limit : MAX_OUTPUT;
            rfx_writer w = {e, e->output, e->output + (e->capacity < limit ? e->capacity : limit), 0, 0, 0};
            for (unsigned i = 0; i < count; i++) {
                uint32_t pair[3];
                if (fread(pair, sizeof(pair), 1, stdin) != 1 || pair[2] > 64) return 3;
                writer_bits(&w, ((uint64_t)pair[1] << 32) | pair[0], pair[2]);
            }
            // Pad to a whole word; RLGR cases below separately check final bytes.
            writer_bits(&w, 0, (64 - w.used) % 64);
            e->length = (size_t)(w.cursor - e->output);
        } else if (kind == 0) {
            for (unsigned i = 0; i < count; i++) {
                uint32_t pair[2];
                if (fread(pair, sizeof(pair), 1, stdin) != 1 || pair[1] > 32) return 3;
                bits(e, pair[0], pair[1]);
            }
            finish_bits(e);
        } else {
            if (fread(e->coeffs, sizeof(int32_t), count, stdin) != count) return 3;
            if (kind == 1 && count == 4096) rlgr(e);
            else if (kind == 2 && extra >= 1 && extra <= 4) srl(e, count, extra, NULL);
            else if (((kind == 4 || kind == 5) && extra >= 1 && extra <= 2) || (kind == 6 && extra == 1)) {
                int32_t maximum = (1 << extra)-1;
                for (unsigned i = 0; i < count; ++i) {
                    if (e->coeffs[i] < -maximum || e->coeffs[i] > maximum) return 3;
                    e->vertical.narrow[i] = bk_progressive_srl_symbols[extra-1][e->coeffs[i]+3];
                }
                if (kind == 4) srl_symbols(e,count);
                else if (kind == 5) srl_symbols_local(e,count);
                else srl_symbols_one_bit(e,count);
            }
            else return 4;
        }
        if (e->failed) return 5;
        uint32_t size = (uint32_t)e->length;
        fwrite(&size, sizeof(size), 1, stdout);
        fwrite(e->output, 1, size, stdout);
    }
    if (!feof(stdin)) return 6;
    // Grouped packets retain individual frame boundaries and owned byte sizes,
    // even when subsequent calls reuse/grow the same native output buffer.
    uint8_t *pixels = calloc(1024 * 64, 4);
    anykvm_rfx_rect rects[16];
    for (unsigned i = 0; i < 16; ++i)
        rects[i] = (anykvm_rfx_rect){(uint16_t)(i * 64), 0, 64, 64};
    size_t ends[2] = {8, 16}, lengths[2], size;
    const uint8_t *output;
    if (!pixels || !bk_rfx_run_packets(e, pixels, 1024 * 64 * 4, ANYKVM_RFX_BGRA,
            1024, 64, rects, 16, ends, 2, 9, 1, ANYKVM_RFX_SIMPLE, 0, NULL, 0,
            &output, &size, lengths, message, sizeof(message))) return 8;
    if (size != lengths[0] + lengths[1]) return 9;
    uint8_t *saved = malloc(size);
    if (!saved) return 10;
    memcpy(saved, output, size);
    size_t offset = 0;
    for (unsigned i = 0; i < 2; ++i) {
        if (!bk_rfx_run_pass(e, pixels, 1024 * 64 * 4, ANYKVM_RFX_BGRA,
                1024, 64, rects + 8 * i, 8, 9, i == 0, ANYKVM_RFX_SIMPLE, 0,
                NULL, 0, &output, &size, message, sizeof(message)) ||
            size != lengths[i] || memcmp(saved + offset, output, size)) return 11;
        offset += size;
    }
    ends[1] = 7;
    if (bk_rfx_run_packets(e, pixels, 1024 * 64 * 4, ANYKVM_RFX_BGRA,
            1024, 64, rects, 16, ends, 2, 9, 0, ANYKVM_RFX_SIMPLE, 0, NULL, 0,
            &output, &size, lengths, message, sizeof(message))) return 12;
    free(saved); free(pixels);
    // An eight-byte flush must reject seven bytes of remaining capacity.
    free(e->output);
    e->output = malloc(MAX_OUTPUT);
    e->capacity = MAX_OUTPUT; e->length = MAX_OUTPUT - 7;
    e->pending = 0; e->used = 0;
    bits(e, UINT32_MAX, 32); bits(e, UINT32_MAX, 32);
    if (!e->failed || e->length != MAX_OUTPUT - 7) return 7;
    // The local writer must enforce both full-word and partial-tail bounds.
    e->failed = 0; e->length = MAX_OUTPUT - 7;
    for (unsigned i = 0; i < 4096; i++) e->coeffs[i] = 32767;
    rlgr(e);
    if (!e->failed || e->length != MAX_OUTPUT - 7) return 13;
    e->failed = 0; e->length = MAX_OUTPUT - 1;
    memset(e->coeffs, 0, sizeof(e->coeffs));
    rlgr(e);
    if (!e->failed || e->length != MAX_OUTPUT - 1) return 14;
    // Both reservoirs must reject overflow, including the SRL lookahead byte.
    for (unsigned local = 0; local < 3; ++local) {
        e->failed = 0; e->length = MAX_OUTPUT-7;
        for (unsigned i = 0; i < 4096; ++i) e->vertical.narrow[i] = local == 2 ? 5 : 23;
        if (local == 2) srl_symbols_one_bit(e,4096); else if (local) srl_symbols_local(e,4096); else srl_symbols(e,4096);
        if (!e->failed || e->length > MAX_OUTPUT) return 15;
        e->failed = 0; e->length = MAX_OUTPUT;
        if (local == 2) srl_symbols_one_bit(e,0); else if (local) srl_symbols_local(e,0); else srl_symbols(e,0);
        if (!e->failed || e->length != MAX_OUTPUT) return 16;
    }
    bk_rfx_close(e);
    return 0;
}
