#ifndef ANYKVM_FIRST_SIMD
#define ANYKVM_FIRST_SIMD simd
#endif
/* Shared first-level DWT kernels. ICT input is bounded by +/-4096:
 * the high-pass numerator is at most +/-16384 before rounding, highs are
 * within +/-4096, and extrapolated lows within +/-12288. All vertical
 * arithmetic fits int16. Horizontal lifting widens before any arithmetic.
 * Instantiated with SSE2/NEON eight-lane, AVX2 sixteen-lane or AVX-512 32-lane primitives. */
static ANYKVM_REDUCE_TARGET void ANYKVM_FIRST_VERTICAL(const int16_t *input,
                                                     int16_t *vertical, int reduced, int simd) {
    unsigned n = reduced ? 31 : 32, lo = reduced ? 33 : 32;
    for (unsigned y = 0; y < n; ++y) {
        unsigned right = 2*y+2 < 64 ? 2*y+2 : 62, x = 0;
#if ANYKVM_FIRST_LANES
        if (ANYKVM_FIRST_SIMD) for (; x < 64; x += ANYKVM_FIRST_LANES) {
            ANYKVM_FIRST_VEC a = ANYKVM_FIRST_LOAD32(input+2*y*64+x);
            ANYKVM_FIRST_VEC b = ANYKVM_FIRST_LOAD32(input+(2*y+1)*64+x);
            ANYKVM_FIRST_VEC c = ANYKVM_FIRST_LOAD32(input+right*64+x);
            ANYKVM_FIRST_VEC value = ANYKVM_FIRST_SUB(ANYKVM_FIRST_SUB(ANYKVM_FIRST_ADD(b,b),a),c);
            ANYKVM_FIRST_STORE(vertical+(lo+y)*64+x,
                ANYKVM_FIRST_SHIFT(ANYKVM_FIRST_ADD(value,ANYKVM_FIRST_CONST(2)),2));
        }
#else
        (void)simd;
#endif
        for (; x < 64; ++x)
            vertical[(lo+y)*64+x] = (int16_t)((2*input[(2*y+1)*64+x]-
                input[2*y*64+x]-input[right*64+x]+2)>>2);
    }
    for (unsigned y = 0; y < lo; ++y) {
        unsigned previous = y ? y-1 : 0, x = 0;
#if ANYKVM_FIRST_LANES
        if (ANYKVM_FIRST_SIMD) for (; x < 64; x += ANYKVM_FIRST_LANES) {
            ANYKVM_FIRST_VEC a = previous < n ? ANYKVM_FIRST_LOAD(vertical+(lo+previous)*64+x) : ANYKVM_FIRST_CONST(0);
            ANYKVM_FIRST_VEC b = y < n ? ANYKVM_FIRST_LOAD(vertical+(lo+y)*64+x) : ANYKVM_FIRST_CONST(0);
            ANYKVM_FIRST_VEC value;
            if (2*y < 64) value = ANYKVM_FIRST_LOAD32(input+2*y*64+x);
            else {
                value = ANYKVM_FIRST_LOAD32(input+63*64+x);
                value = ANYKVM_FIRST_SUB(ANYKVM_FIRST_ADD(value,value),ANYKVM_FIRST_LOAD32(input+62*64+x));
            }
            ANYKVM_FIRST_STORE(vertical+y*64+x,ANYKVM_FIRST_ADD(value,ANYKVM_FIRST_SHIFT(
                ANYKVM_FIRST_ADD(ANYKVM_FIRST_ADD(a,b),ANYKVM_FIRST_CONST(1)),1)));
        }
#endif
        for (; x < 64; ++x) {
            int32_t a = previous < n ? vertical[(lo+previous)*64+x] : 0;
            int32_t b = y < n ? vertical[(lo+y)*64+x] : 0;
            int32_t value = 2*y < 64 ? input[2*y*64+x] : 2*input[63*64+x]-input[62*64+x];
            vertical[y*64+x] = (int16_t)(value+((a+b+1)>>1));
        }
    }
}

#ifndef ANYKVM_FIRST_LINE_CUSTOM
static ANYKVM_REDUCE_TARGET void ANYKVM_FIRST_LINE(const int16_t *input,
                         int32_t *low, int32_t *high, int reduced, int simd) {
    unsigned n = reduced ? 31 : 32, lo = reduced ? 33 : 32, i = 0;
    int32_t previous = 0;
#if ANYKVM_REDUCE_LANES
    if (ANYKVM_FIRST_SIMD) for (; i+ANYKVM_REDUCE_LANES <= n; i += ANYKVM_REDUCE_LANES) {
        ANYKVM_REDUCE_VEC even, odd;
        ANYKVM_FIRST_EVEN_ODD(input+2*i,&even,&odd);
        unsigned right = 2*(i+ANYKVM_REDUCE_LANES) < 64 ? 2*(i+ANYKVM_REDUCE_LANES) : 62;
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
            low + i,
            ANYKVM_REDUCE_ADD(even, ANYKVM_REDUCE_SHIFT(ANYKVM_REDUCE_ADD(sum, ANYKVM_REDUCE_CONST(1)), 1)));
    }
#else
    (void)simd;
#endif
    for (; i < n; ++i) {
        unsigned right = 2*i+2 < 64 ? 2*i+2 : 62;
        high[i] = (2*(int32_t)input[2*i+1]-input[2*i]-input[right]+2)>>2;
        int32_t left = i ? previous : high[i];
        previous = high[i];
        low[i] = input[2 * i] + ((left + high[i] + 1) >> 1);
    }
    for (; i < lo; ++i) {
        int32_t value = 2*i < 64 ? input[2*i] : 2*(int32_t)input[63]-input[62];
        int32_t left = i <= n ? high[i ? i-1 : 0] : 0;
        low[i] = value + ((left + 1) >> 1);
    }
}
#endif
#undef ANYKVM_FIRST_LINE_CUSTOM
#undef ANYKVM_FIRST_VERTICAL
#undef ANYKVM_FIRST_LINE
#undef ANYKVM_FIRST_LANES
#undef ANYKVM_FIRST_VEC
#undef ANYKVM_FIRST_LOAD32
#undef ANYKVM_FIRST_LOAD
#undef ANYKVM_FIRST_STORE
#undef ANYKVM_FIRST_CONST
#undef ANYKVM_FIRST_ADD
#undef ANYKVM_FIRST_SUB
#undef ANYKVM_FIRST_SHIFT
#undef ANYKVM_FIRST_EVEN_ODD

#undef ANYKVM_FIRST_SIMD
