/* Shared run/sign/unary emission; only bit-reservoir storage differs. */
ANYKVM_SRL_DECL void ANYKVM_SRL_FUNCTION(rfx_encoder *e, size_t count) {
    unsigned kp = 8;
#if defined(ANYKVM_SRL_LOCAL)
    size_t limit = e->output_limit ? e->output_limit : MAX_OUTPUT;
    rfx_writer w = {e,e->output+e->length,e->output+(e->capacity < limit ? e->capacity : limit),0,0,e->failed};
#define ANYKVM_SRL_FAILED w.failed
#else
    e->pending = 0; e->used = 0;
#define ANYKVM_SRL_FAILED e->failed
#endif
    for (size_t i = 0; i < count && !ANYKVM_SRL_FAILED;) {
        unsigned run = (unsigned)zero_run16(e,e->vertical.narrow+i,count-i);
        i += run;
        unsigned k = kp >> 3, zeros = 0;
        while (run >= (1u << k)) {
            run -= 1u << k;
            kp = clamp80(kp + 4); k = kp >> 3;
            ++zeros;
        }
        uint32_t code = (1u << k) | run;
        unsigned length = zeros + 1 + k;
        kp = kp > 6 ? kp - 6 : 0;
        if (i != count) {
            unsigned symbol = (uint16_t)e->vertical.narrow[i++];
#if defined(ANYKVM_SRL_ONE_BIT)
            unsigned width = 1;
#else
            unsigned width = symbol & 3;
#endif
            code = (code << width) | (symbol >> 2);
            length += width;
        }
#if defined(ANYKVM_SRL_LOCAL)
        writer_bits(&w,code,length);
#else
        // At most 14 significant bits; a long run adds only leading zeros.
        while (length > 32) {
            unsigned take = length - 32 < 32 ? length - 32 : 32;
            bits(e,0,take); length -= take;
        }
        bits(e,code,length);
#endif
    }
#if defined(ANYKVM_SRL_LOCAL)
    e->length = (size_t)(w.cursor-e->output);
    e->pending = w.pending; e->used = w.used; e->failed |= w.failed;
#endif
    finish_bits(e);
    byte(e,0);
}
#undef ANYKVM_SRL_FAILED
#undef ANYKVM_SRL_DECL
#undef ANYKVM_SRL_FUNCTION
#undef ANYKVM_SRL_ONE_BIT
#undef ANYKVM_SRL_LOCAL
