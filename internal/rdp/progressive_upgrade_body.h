/* Included with fixed normal/direct precision selection. */
ANYKVM_UPGRADE_TARGET size_t ANYKVM_UPGRADE_FUNCTION(const int16_t *base,
        int16_t *srl, uint8_t *counts, int16_t *raw, uint32_t *words,
        size_t *word_count, unsigned stage, unsigned component, int simd) {
    size_t count = 0, output_words = 0;
    unsigned start = 0;
    (void)simd;
    for (unsigned band = 0; band < 10; ++band) {
        unsigned end = bk_progressive_band_ends[band];
        unsigned from = bk_progressive_qbit(ANYKVM_UPGRADE_PREVIOUS(stage),component,bk_progressive_band_order[band]);
        unsigned to = bk_progressive_qbit(stage,component,bk_progressive_band_order[band]);
        unsigned n = from-to, raw_count = 0, i = start;
        if (!n) { start = end; continue; }
        unsigned mask = (1u<<n)-1, threshold = (1u<<from)-1;
#if ANYKVM_UPGRADE_LANES
        if (ANYKVM_UPGRADE_SIMD) for (; i+ANYKVM_UPGRADE_LANES <= end; i += ANYKVM_UPGRADE_LANES) {
            ANYKVM_UPGRADE_VEC values = ANYKVM_UPGRADE_LOAD(base+i);
            if (band == 9) {
                ANYKVM_UPGRADE_STORE(raw+raw_count,ANYKVM_UPGRADE_AND(
                    ANYKVM_UPGRADE_SHIFT(values,to),ANYKVM_UPGRADE_CONST(mask)));
                raw_count += ANYKVM_UPGRADE_LANES;
                continue;
            }
            ANYKVM_UPGRADE_VEC magnitude = ANYKVM_UPGRADE_ABS(values);
            ANYKVM_UPGRADE_VEC delta = ANYKVM_UPGRADE_AND(
                ANYKVM_UPGRADE_SHIFT(magnitude,to),ANYKVM_UPGRADE_CONST(mask));
            uint64_t significant = ANYKVM_UPGRADE_MASK(ANYKVM_UPGRADE_GREATER(
                magnitude,ANYKVM_UPGRADE_CONST(threshold)));
            if (significant == ANYKVM_UPGRADE_ALL) {
                ANYKVM_UPGRADE_STORE(raw+raw_count,delta);
                raw_count += ANYKVM_UPGRADE_LANES;
            } else if (!significant) {
                ANYKVM_UPGRADE_STORE(srl+count,ANYKVM_UPGRADE_SYMBOLS(ANYKVM_UPGRADE_SIGN(delta,values),n));
                count += ANYKVM_UPGRADE_LANES;
            } else {
                int16_t residual[ANYKVM_UPGRADE_LANES], symbols[ANYKVM_UPGRADE_LANES];
                ANYKVM_UPGRADE_STORE(residual,delta);
                ANYKVM_UPGRADE_STORE(symbols,ANYKVM_UPGRADE_SYMBOLS(ANYKVM_UPGRADE_SIGN(delta,values),n));
                for (unsigned lane = 0; lane < ANYKVM_UPGRADE_LANES; ++lane) {
                    if (significant & (UINT64_C(1)<<(ANYKVM_UPGRADE_MASK_STRIDE*lane))) raw[raw_count++] = residual[lane];
                    else srl[count++] = symbols[lane];
                }
            }
        }
#endif
        for (; i < end; ++i) {
            int32_t value = base[i];
            unsigned magnitude = (unsigned)(value < 0 ? -value : value);
            if (band == 9) raw[raw_count++] = (int16_t)((value>>to)&mask);
            else {
                int32_t delta = (int32_t)((magnitude>>to)&mask);
                if (magnitude > threshold) raw[raw_count++] = (int16_t)delta;
                else srl[count++] = bk_progressive_srl_symbols[n-1][(value < 0 ? -delta : delta)+3];
            }
        }
        i = 0;
#if ANYKVM_UPGRADE_LANES
        if (ANYKVM_UPGRADE_SIMD) for (; i+ANYKVM_UPGRADE_PACK_LANES <= raw_count; i += ANYKVM_UPGRADE_PACK_LANES) {
            words[output_words] = ANYKVM_UPGRADE_PACK(raw+i,n);
            counts[4095-output_words++] = (uint8_t)(ANYKVM_UPGRADE_PACK_LANES*n);
        }
#endif
        while (i < raw_count) {
            unsigned take = raw_count-i < 32/n ? raw_count-i : 32/n;
            uint32_t word = 0;
            for (unsigned j = 0; j < take; ++j) word = (word<<n)|(uint16_t)raw[i++];
            words[output_words] = word;
            counts[4095-output_words++] = (uint8_t)(take*n);
        }
        start = end;
    }
    *word_count = output_words;
    return count;
}
