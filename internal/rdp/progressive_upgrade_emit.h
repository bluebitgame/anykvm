#ifndef ANYKVM_UPGRADE_SRL
#define ANYKVM_UPGRADE_SRL srl_symbols
#endif
/* Shared SRL/raw output for all CPU ISAs and both upgrade transitions. */
ANYKVM_UPGRADE_EMIT_TARGET void ANYKVM_UPGRADE_EMIT(rfx_encoder *e,const int16_t *base,unsigned stage,unsigned c,size_t length_offset) {
    int16_t raw[1024];
    uint8_t counts[4096];
    size_t count, word_count, start = e->length;
    uint32_t *words = (uint32_t *)e->bands;
#if defined(ANYKVM_RFX_AVX2)
    if (RFX_SIMD(e) == ANYKVM_RFX_SIMD_AVX512)
        count = ANYKVM_UPGRADE_PREPARE_AVX512(base,e->vertical.narrow,counts,raw,words,&word_count,stage,c,1);
    else
    if (RFX_SIMD(e) == ANYKVM_RFX_SIMD_AVX2)
        count = ANYKVM_UPGRADE_PREPARE_AVX2(base,e->vertical.narrow,counts,raw,words,&word_count,stage,c,1);
    else
#endif
        count = ANYKVM_UPGRADE_PREPARE_BASE(base,e->vertical.narrow,counts,raw,words,&word_count,stage,c,RFX_SIMD(e));
#if defined(ANYKVM_UPGRADE_SRL_FIXED)
    if (stage == 0x101 || c == 0) srl_symbols_one_bit(e,count);
    else ANYKVM_UPGRADE_SRL(e,count);
#else
    ANYKVM_UPGRADE_SRL(e,count);
#endif
    patch_word(e,length_offset,(uint16_t)(e->length-start));
    start = e->length;
    for (size_t i = 0; i < word_count; ++i) bits(e,words[i],counts[4095-i]);
    finish_bits(e);
    patch_word(e,length_offset+2,(uint16_t)(e->length-start));
}
#undef ANYKVM_UPGRADE_EMIT_TARGET
#undef ANYKVM_UPGRADE_EMIT
#undef ANYKVM_UPGRADE_PREPARE_BASE
#undef ANYKVM_UPGRADE_PREPARE_AVX2
#undef ANYKVM_UPGRADE_PREPARE_AVX512

#undef ANYKVM_UPGRADE_SRL

#undef ANYKVM_UPGRADE_SRL_FIXED
