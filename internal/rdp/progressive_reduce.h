#ifndef ANYKVM_REDUCE_SIMD
#define ANYKVM_REDUCE_SIMD simd
#endif
/* AnyKVM's own reduce-extrapolate DWT from MS-RDPEGFX 3.2.8.1.2.2.
 * Included with a four/eight-lane vector vocabulary by our C kernels.
 * Interior lifting is shared; all odd/first-level boundaries remain explicit. */
#ifndef ANYKVM_REDUCE_LINE_CUSTOM
static ANYKVM_REDUCE_TARGET void ANYKVM_REDUCE_LINE(const int32_t *input, int32_t *low,
                                               int32_t *high, unsigned size, int simd) {
    unsigned n = size == 64 ? 31 : size / 2, lo = size == 64 ? 33 : (size + 1) / 2, i = 0;
    int32_t previous = 0;
#if ANYKVM_REDUCE_LANES
    if (ANYKVM_REDUCE_SIMD)
        for (; i + ANYKVM_REDUCE_LANES <= n; i += ANYKVM_REDUCE_LANES) {
            ANYKVM_REDUCE_VEC even, odd;
            ANYKVM_REDUCE_EVEN_ODD(input + 2 * i, &even, &odd);
            unsigned right = 2 * (i + ANYKVM_REDUCE_LANES) < size ? 2 * (i + ANYKVM_REDUCE_LANES) : size - 2;
            ANYKVM_REDUCE_VEC current = ANYKVM_REDUCE_SHIFT(
                ANYKVM_REDUCE_ADD(ANYKVM_REDUCE_SUB(ANYKVM_REDUCE_SUB(ANYKVM_REDUCE_ADD(odd, odd), even),
                                                    ANYKVM_REDUCE_NEXT(even, input[right])),
                                  ANYKVM_REDUCE_CONST(2)),
                2);
            ANYKVM_REDUCE_STORE(high + i, current);
            int32_t left = i ? previous : high[0];
            previous = high[i + ANYKVM_REDUCE_LANES - 1];
            ANYKVM_REDUCE_VEC sum = ANYKVM_REDUCE_ADD(ANYKVM_REDUCE_PREVIOUS(current, left), current);
            ANYKVM_REDUCE_STORE(
                low + i, ANYKVM_REDUCE_ADD(
                             even, ANYKVM_REDUCE_SHIFT(ANYKVM_REDUCE_ADD(sum, ANYKVM_REDUCE_CONST(1)), 1)));
        }
#else
    (void)simd;
#endif
    for (; i < n; ++i) {
        unsigned right = 2 * i + 2 < size ? 2 * i + 2 : size - 2;
        high[i] = (2 * (int32_t)input[2 * i + 1] - input[2 * i] - input[right] + 2) >> 2;
        int32_t left = i ? previous : high[i];
        previous = high[i];
        low[i] = input[2 * i] + ((left + high[i] + 1) >> 1);
    }
    for (; i < lo; ++i) {
        int32_t value = 2 * i < size ? input[2 * i] : 2 * (int32_t)input[63] - input[62];
        int32_t left = high[i ? i - 1 : 0], right = high[n - 1];
        if (size == 64) {
            if (i > n)
                left = 0;
            right = 0;
        }
        low[i] = value + ((left + right + 1) >> 1);
    }
}

#endif
#define BK_DWT_JOIN_(a,b) a##b
#define BK_DWT_JOIN(a,b) BK_DWT_JOIN_(a,b)
#if defined(ANYKVM_REDUCE_PREPARED)
#define BK_DWT_NAME ANYKVM_REDUCE_PREPARED
#define BK_DWT_STORAGE ANYKVM_REDUCE_PREPARED_STORAGE
#else
#define BK_DWT_NAME ANYKVM_REDUCE_DWT
#define BK_DWT_STORAGE
#endif
static inline __attribute__((always_inline)) ANYKVM_REDUCE_TARGET void BK_DWT_JOIN(BK_DWT_NAME,_impl)(
    const int16_t *first_input, bk_rfx_dwt_scratch *scratch, int32_t *bands, int32_t *coeffs,
    unsigned quantization, int simd,
#if defined(ANYKVM_REDUCE_PREPARED)
    int16_t *cache, unsigned quality, unsigned component,
#endif
    int prepared) {
    const int32_t *input = NULL;
    int32_t low[33], high[32];
    int32_t *vertical = scratch->wide;
    const unsigned sizes[] = {64,33,17};
    size_t offset = 0;
    for (unsigned level = 0; level < 3; ++level) {
        unsigned size = sizes[level], n = size == 64 ? 31 : size/2, lo = size == 64 ? 33 : (size+1)/2;
        if (level == 0) { if (!prepared) ANYKVM_REDUCE_FIRST_VERTICAL(first_input, scratch->narrow, 1, ANYKVM_REDUCE_SIMD); }
        else {
            for (unsigned y = 0; y < n; ++y) {
                unsigned x = 0;
#if ANYKVM_REDUCE_LANES
                if (ANYKVM_REDUCE_SIMD) for (; x + ANYKVM_REDUCE_LANES <= size; x += ANYKVM_REDUCE_LANES) {
                    ANYKVM_REDUCE_VEC a = ANYKVM_REDUCE_LOAD(input + 2*y*size+x);
                    ANYKVM_REDUCE_VEC b = ANYKVM_REDUCE_LOAD(input + (2*y+1)*size+x);
                    ANYKVM_REDUCE_VEC c = ANYKVM_REDUCE_LOAD(input + (2*y+2)*size+x);
                    ANYKVM_REDUCE_VEC value = ANYKVM_REDUCE_SUB(ANYKVM_REDUCE_SUB(ANYKVM_REDUCE_ADD(b,b),a),c);
                    ANYKVM_REDUCE_STORE(vertical + (lo+y)*size+x, ANYKVM_REDUCE_SHIFT(ANYKVM_REDUCE_ADD(value,ANYKVM_REDUCE_CONST(2)),2));
                }
#endif
                for (; x < size; ++x) vertical[(lo+y)*size+x] =
                    (2*input[(2*y+1)*size+x]-input[2*y*size+x]-input[(2*y+2)*size+x]+2)>>2;
            }
            for (unsigned y = 0; y < lo; ++y) {
                unsigned left = y ? y-1 : 0, right = y < n ? y : n-1, x = 0;
#if ANYKVM_REDUCE_LANES
                if (ANYKVM_REDUCE_SIMD) for (; x + ANYKVM_REDUCE_LANES <= size; x += ANYKVM_REDUCE_LANES) {
                    ANYKVM_REDUCE_VEC a = size == 64 && left >= n ? ANYKVM_REDUCE_CONST(0) : ANYKVM_REDUCE_LOAD(vertical + (lo+left)*size+x);
                    ANYKVM_REDUCE_VEC b = size == 64 && y >= n ? ANYKVM_REDUCE_CONST(0) : ANYKVM_REDUCE_LOAD(vertical + (lo+right)*size+x);
                    ANYKVM_REDUCE_VEC value;
                    if (2*y < size) value = ANYKVM_REDUCE_LOAD(input + 2*y*size+x);
                    else {
                        value = ANYKVM_REDUCE_LOAD(input + 63*size+x);
                        value = ANYKVM_REDUCE_SUB(ANYKVM_REDUCE_ADD(value,value),ANYKVM_REDUCE_LOAD(input + 62*size+x));
                    }
                    ANYKVM_REDUCE_STORE(vertical+y*size+x, ANYKVM_REDUCE_ADD(value, ANYKVM_REDUCE_SHIFT(
                        ANYKVM_REDUCE_ADD(ANYKVM_REDUCE_ADD(a,b),ANYKVM_REDUCE_CONST(1)),1)));
                }
#endif
                for (; x < size; ++x) {
                    int32_t a = size == 64 && left >= n ? 0 : vertical[(lo+left)*size+x];
                    int32_t b = size == 64 && y >= n ? 0 : vertical[(lo+right)*size+x];
                    int32_t value = 2*y < size ? input[2*y*size+x] : 2*input[63*size+x]-input[62*size+x];
                    vertical[y*size+x] = value + ((a+b+1)>>1);
                }
            }
        }
        size_t hl = n*lo, lh = lo*n, hh = n*n, count = hl+lh+hh;
        for (unsigned y = 0; y < size; ++y) {
            if (level == 0) ANYKVM_REDUCE_FIRST_LINE(scratch->narrow+y*64,low,high,1,simd);
            else ANYKVM_REDUCE_LINE(vertical+y*size,low,high,size,ANYKVM_REDUCE_SIMD);
            if (y < lo) {
                memcpy(bands + count+y*lo,low,lo*sizeof(int32_t));
                memcpy(bands + y*n,high,n*sizeof(int32_t));
            } else {
                memcpy(bands + hl+(y-lo)*lo,low,lo*sizeof(int32_t));
                memcpy(bands + hl+lh+(y-lo)*n,high,n*sizeof(int32_t));
            }
        }
#if defined(ANYKVM_REDUCE_PREPARED)
        const size_t counts[3] = {hl, lh, hh};
        size_t band_offset = 0;
        for (unsigned b = 0; b < 3; b++) {
            unsigned band = 3 * level + b,
                     precision =
                         cache
                             ? (bk_progressive_official(quality)
                                    ? bk_progressive_qbit(quality, component, bk_progressive_band_order[band])
                                    : quality)
                             : 0;
            ANYKVM_REDUCE_FINISH(bands + band_offset, coeffs + offset + band_offset,
                                 cache ? cache + offset + band_offset : NULL, counts[b], quantization,
                                 precision, 0, ANYKVM_REDUCE_SIMD);
            band_offset += counts[b];
        }
#else
        memcpy(coeffs + offset, bands, count * sizeof(int32_t));
#endif
        offset += count;
        input = bands+count;
    }
#if defined(ANYKVM_REDUCE_PREPARED)
    unsigned precision =
        cache && bk_progressive_official(quality) ? bk_progressive_qbit(quality, component, 0) : 0;
    ANYKVM_REDUCE_FINISH(input, coeffs + offset, cache ? cache + offset : NULL, 81, quantization, precision,
                         1, ANYKVM_REDUCE_SIMD);
    if (cache)
        for (unsigned i = 4095; i > 4015; --i)
            coeffs[i] -= coeffs[i - 1];
#else
    memcpy(coeffs+offset,input,81*sizeof(int32_t));
    if (quantization == 1) return; /* Raw scalar transform for C reference tests. */
    unsigned bits = quantization-1, i = 0;
    int32_t round = (int32_t)(1u << (bits-1));
#if ANYKVM_REDUCE_LANES
    if (ANYKVM_REDUCE_SIMD) for (; i < 4096; i += ANYKVM_REDUCE_LANES)
        ANYKVM_REDUCE_STORE(coeffs+i, ANYKVM_REDUCE_QUANT_SHIFT(ANYKVM_REDUCE_ADD(ANYKVM_REDUCE_LOAD(coeffs+i),ANYKVM_REDUCE_CONST(round)),bits));
#endif
    for (; i < 4096; ++i) coeffs[i] = (coeffs[i]+round)>>bits;
#endif
}
BK_DWT_STORAGE ANYKVM_REDUCE_TARGET void BK_DWT_JOIN(BK_DWT_NAME,)(
    const int16_t *first_input, bk_rfx_dwt_scratch *scratch, int32_t *bands, int32_t *coeffs,
    unsigned quantization, int simd
#if defined(ANYKVM_REDUCE_PREPARED)
    , int16_t *cache, unsigned quality, unsigned component
#endif
) {
    BK_DWT_JOIN(BK_DWT_NAME,_impl)(first_input,scratch,bands,coeffs,quantization,simd,
#if defined(ANYKVM_REDUCE_PREPARED)
    cache,quality,component,
#endif
    0);
}
BK_DWT_STORAGE ANYKVM_REDUCE_TARGET void BK_DWT_JOIN(BK_DWT_NAME,_vertical)(
    const int16_t *first_input, bk_rfx_dwt_scratch *scratch, int32_t *bands, int32_t *coeffs,
    unsigned quantization, int simd
#if defined(ANYKVM_REDUCE_PREPARED)
    , int16_t *cache, unsigned quality, unsigned component
#endif
) {
    BK_DWT_JOIN(BK_DWT_NAME,_impl)(first_input,scratch,bands,coeffs,quantization,simd,
#if defined(ANYKVM_REDUCE_PREPARED)
    cache,quality,component,
#endif
    1);
}
#if defined(ANYKVM_REDUCE_PREPARED)
ANYKVM_REDUCE_TARGET void ANYKVM_REDUCE_DWT(const int16_t *input, bk_rfx_dwt_scratch *scratch, int32_t *bands,
                                            int32_t *coeffs, unsigned quantization, int simd) {
    ANYKVM_REDUCE_PREPARED(input, scratch, bands, coeffs, quantization, simd, NULL, 0, 0);
}
#endif
#if defined(ANYKVM_REDUCE_PREPARED)
ANYKVM_REDUCE_TARGET void BK_DWT_JOIN(ANYKVM_REDUCE_DWT,_vertical)(const int16_t *input,
    bk_rfx_dwt_scratch *scratch,int32_t *bands,int32_t *coeffs,unsigned quantization,int simd) {
    BK_DWT_JOIN(ANYKVM_REDUCE_PREPARED,_vertical)(input,scratch,bands,coeffs,quantization,simd,NULL,0,0);
}
#endif
#undef BK_DWT_NAME
#undef BK_DWT_STORAGE
#undef BK_DWT_JOIN
#undef BK_DWT_JOIN_
#undef ANYKVM_REDUCE_PREPARED
#undef ANYKVM_REDUCE_PREPARED_STORAGE
#undef ANYKVM_REDUCE_FINISH

#undef ANYKVM_REDUCE_LINE_CUSTOM
#undef ANYKVM_REDUCE_TARGET
#undef ANYKVM_REDUCE_LINE
#undef ANYKVM_REDUCE_DWT
#undef ANYKVM_REDUCE_LANES
#undef ANYKVM_REDUCE_VEC
#undef ANYKVM_REDUCE_LOAD
#undef ANYKVM_REDUCE_STORE
#undef ANYKVM_REDUCE_CONST
#undef ANYKVM_REDUCE_ADD
#undef ANYKVM_REDUCE_SUB
#undef ANYKVM_REDUCE_SHIFT
#undef ANYKVM_REDUCE_QUANT_SHIFT
#undef ANYKVM_REDUCE_EVEN_ODD
#undef ANYKVM_REDUCE_NEXT
#undef ANYKVM_REDUCE_PREVIOUS

#undef ANYKVM_REDUCE_FIRST_VERTICAL
#undef ANYKVM_REDUCE_FIRST_LINE

#undef ANYKVM_REDUCE_SIMD
