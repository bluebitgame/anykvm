/* Tests instantiate the existing core at a fixed scalar tier. No second Go
 * codec or runtime ISA dispatch is part of the reference. */
#define ANYKVM_RFX_CORE_VARIANT 1
#define ANYKVM_RFX_CORE_SIMD 0
#define dwt_reduce bk_reference_dwt_reduce
#define dwt_reduce_vertical bk_reference_dwt_reduce_vertical
#define bk_rfx_run_pass bk_reference_run_pass
#define bk_rfx_run_tiles bk_reference_run_tiles
#define bk_rfx_run_packets bk_reference_run_packets
#define bk_rfx_run_format bk_reference_run_format
#define bk_rfx_run bk_reference_encode
#define bk_rfx_ict_ssse3 bk_reference_ict_ssse3
#define bk_rfx_prepare_first_sse41 bk_reference_prepare_first_sse41
#include "../../progressive_native.c"
#include "../../source_remotefx_entropy.h"
#include "reference.h"

void bk_reference_bits(uint8_t *out, size_t position, uint32_t value, unsigned count) {
    for (unsigned i = 0; i < count; ++i) {
        size_t bit = position + i;
        out[bit / 8] |= ((value >> (count - 1 - i)) & 1u) << (7 - bit % 8);
    }
}

/* Variable-length fixture streams also exercise the protocol's short examples.
 * Full tiles continue to use the production scalar RLGR kernel. */
static void reference_rlgr(rfx_encoder *e, const int32_t *values, size_t count, int paired) {
    unsigned kp = 8, rp = 8;
    for (size_t i = 0; i < count;) {
        unsigned k = kp >> 3;
        if (k) {
            unsigned run = 0;
            while (i < count && !values[i]) { ++run; ++i; }
            while (run >= (1u << k)) {
                bits(e, 0, 1); run -= 1u << k; kp = clamp80(kp + 4); k = kp >> 3;
            }
            bits(e, 1, 1); bits(e, run, k);
            if (i == count) break;
            int32_t v = values[i++]; bits(e, v < 0, 1);
            rice(e, (unsigned)(v < 0 ? -v : v)-1, &rp);
            kp = kp > 6 ? kp-6 : 0;
        } else {
            int32_t v = values[i++]; unsigned a = v < 0 ? -2*v-1 : 2*v;
            if (!paired) {
                rice(e,a,&rp);kp = a ? (kp > 3 ? kp-3 : 0) : clamp80(kp+3);
            } else {
                v = i < count ? values[i++] : 0;
                unsigned b = v < 0 ? -2*v-1 : 2*v;
                rice(e,a+b,&rp);
                unsigned n=0; for (unsigned sum=a+b; sum; sum>>=1) ++n;
                bits(e,a,n);
                if (!a && !b) kp=clamp80(kp+6);
                else if (a && b) kp=kp>6?kp-6:0;
            }
        }
    }
    finish_bits(e);
}

int bk_reference_run(int kind, const int *args, int32_t *input, size_t count,
                     int32_t *output, uint8_t *data, size_t *length) {
    rfx_encoder *e = calloc(1, sizeof(*e));
    if (!e) return 0;
    e->quantization = 1;
    int ok = 1;
    if (kind >= 5 && kind <= 8 || kind == 10 || kind == 13) {
        e->capacity = MAX_OUTPUT;
        e->output = malloc(e->capacity);
        if (!e->output) { free(e); return 0; }
    }
    if (kind == 0) {
        unsigned n = args[0] - 1;
        for (size_t i = 0; i < count; ++i) output[i] = shift(input[i] + (n ? (1 << (n-1)) : 0), n);
    } else if (kind == 1) {
        if (count != 4096) { ok = 0; goto done; }
        for (unsigned i = 0; i < 4096; ++i) e->planes[0][i] = (int16_t)input[i];
        if (args[0]) dwt_reduce(e->planes[0], &e->vertical, e->bands, e->coeffs, 1, 0);
        else dwt(e, e->planes[0]);
        memcpy(output, e->coeffs, 4096 * sizeof(*output));
    } else if (kind == 2) {
        if (args[0]) dwt_reduce_line(input, output, output + args[1], (unsigned)count, 0);
        else dwt_line(input, output, output + args[1], (unsigned)count, 0);
    } else if (kind == 3) {
        if (args[4]) ict_nv12(e, data, args[0], args[1], args[2], args[3]);
        else ict(e, data, args[0], args[1], args[2], args[3]);
        for (unsigned i = 0; i < 12288; ++i) output[i] = ((int16_t *)e->planes)[i];
    } else if (kind == 4) {
        int16_t cache[4096];
        memcpy(e->coeffs, input, 4096 * sizeof(*input));
        prepare_first(e, cache, args[0], args[1]);
        memcpy(output, e->coeffs, 4096 * sizeof(*output));
        for (unsigned i = 0; i < 4096; ++i) output[4096+i] = cache[i];
    } else if (kind == 5 || kind == 6 || kind == 7) {
        if (count > 4096) { ok = 0; goto done; }
        memcpy(e->coeffs, input, count * sizeof(*input));
        if (kind == 5) {
            if (count == 4096) rlgr(e);
            else reference_rlgr(e, input, count, 0);
        }
        else if (kind == 6) srl(e, count, args[0], NULL);
        else {
            uint8_t widths[4096];
            for (unsigned i = 0; i < count; ++i) widths[i] = output[i];
            srl(e, count, 4, widths);
        }
    } else if (kind == 8) {
        int16_t base[4096];
        for (unsigned i = 0; i < 4096; ++i) base[i] = (int16_t)input[i];
        dword(e, 0);
        if (args[1]) upgrade_component(e, base, args[0], 0);
        else if (args[0] == 0x105) upgrade_component_50(e, base, args[2], 0);
        else if (args[0] == 0x103) upgrade_component_direct(e, base, args[0], args[2], 0);
        else upgrade_component_profile(e, base, args[0], args[2], 0);
    } else if (kind == 9) {
        unsigned n = bk_progressive_official(args[0]) ? bk_progressive_qbit(args[0], args[1], bk_progressive_band(args[2])) : args[2] < 4015 ? args[0] : 0;
        output[0] = args[2] >= 4015 ? shift(input[0], n) : input[0] < 0 ? -shift(-input[0], n) : shift(input[0], n);
    } else if (kind == 10) {
        for (size_t i = 0; i < count; ++i) e->vertical.narrow[i] = (int16_t)input[i];
        if (args[0]) srl_symbols_one_bit(e, count);
        else srl_symbols_local(e, count);
    } else if (kind == 11) {
        int16_t values[4096] = {0};
        ok = fx_entropy(data, *length, args[0], values);
        for (unsigned i = 0; i < count; ++i) output[i] = values[i];

    } else if (kind == 13) {
        reference_rlgr(e, input, count, 1);
    } else ok = 0;
    if (kind >= 5 && kind <= 8 || kind == 10 || kind == 13) {
        if (e->failed || e->length > *length) { ok = 0; goto done; }
        *length = e->length;
        if (e->length) memcpy(data, e->output, e->length);
    }
done:
    free(e->output);
    free(e);
    return ok;
}
