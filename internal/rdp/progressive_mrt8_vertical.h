/* Column-major MRT8 bytes enter the first vertical lifting step directly.
 * Byte expansion is folded into the lifting equations. The output is in the
 * original row-major vertical scratch layout for all later SIMD kernels. */
static inline __attribute__((always_inline)) void mrt8_vertical_impl(
    const uint8_t *plane, unsigned pitch, unsigned rows, int16_t *vertical,
    int reduced, int simd) {
    unsigned row_bytes=4096/rows, n=reduced?31:32, lo=reduced?33:32;
#if defined(RFX_SSE2)
    if (RFX_VECTOR_ENABLED(simd)) {
        for(unsigned x=0;x<64;x+=8) {
            int16_t columns[8][72];
            for(unsigned lane=0;lane<8;lane++) {
                unsigned offset=(x+lane)*64;
                const uint8_t *src=plane+(size_t)(offset/row_bytes)*pitch+offset%row_bytes;
                int previous=0;
                for(unsigned y=0;y<32;y+=8) {
                    __m128i bytes=_mm_loadu_si128((const __m128i*)(src+2*y));
                    __m128i even=_mm_and_si128(bytes,_mm_set1_epi16(255));
                    __m128i odd=_mm_srli_epi16(bytes,8);
                    __m128i next;
                    if(y<24) next=_mm_and_si128(_mm_loadu_si128((const __m128i*)(src+2*y+2)),_mm_set1_epi16(255));
                    else next=_mm_insert_epi16(_mm_srli_si128(even,2),src[62],7);
                    __m128i diff=_mm_sub_epi16(_mm_sub_epi16(_mm_add_epi16(odd,odd),even),next);
                    if(reduced&&y==24)diff=_mm_insert_epi16(diff,0,7);
                    __m128i left=_mm_or_si128(_mm_slli_si128(diff,2),_mm_cvtsi32_si128((unsigned short)previous));
                    if(y==0)left=_mm_insert_epi16(left,_mm_extract_epi16(diff,0),0);
                    previous=(int16_t)_mm_extract_epi16(diff,7);
                    __m128i low=_mm_add_epi16(_mm_sub_epi16(_mm_slli_epi16(even,5),_mm_set1_epi16(4096)),
                                             _mm_slli_epi16(_mm_add_epi16(left,diff),2));
                    _mm_storeu_si128((__m128i*)(columns[lane]+y),low);
                    _mm_storeu_si128((__m128i*)(columns[lane]+lo+y),_mm_slli_epi16(diff,3));
                }
                if(reduced)columns[lane][32]=(int16_t)((2*(int)src[63]-src[62])*32-4096);
            }
            // Transpose eight 8-sample vectors at a time into contiguous rows.
            for(unsigned y=0;y<64;y+=8) {
                __m128i v[8],a[8],b[8];
                for(unsigned i=0;i<8;i++)v[i]=_mm_loadu_si128((const __m128i*)(columns[i]+y));
                for(unsigned i=0;i<4;i++) {
                    a[2*i]=_mm_unpacklo_epi16(v[2*i],v[2*i+1]);
                    a[2*i+1]=_mm_unpackhi_epi16(v[2*i],v[2*i+1]);
                }
                b[0]=_mm_unpacklo_epi32(a[0],a[2]);b[1]=_mm_unpackhi_epi32(a[0],a[2]);
                b[2]=_mm_unpacklo_epi32(a[1],a[3]);b[3]=_mm_unpackhi_epi32(a[1],a[3]);
                b[4]=_mm_unpacklo_epi32(a[4],a[6]);b[5]=_mm_unpackhi_epi32(a[4],a[6]);
                b[6]=_mm_unpacklo_epi32(a[5],a[7]);b[7]=_mm_unpackhi_epi32(a[5],a[7]);
                for(unsigned i=0;i<4;i++) {
                    _mm_storeu_si128((__m128i*)(vertical+(y+2*i)*64+x),_mm_unpacklo_epi64(b[i],b[i+4]));
                    _mm_storeu_si128((__m128i*)(vertical+(y+2*i+1)*64+x),_mm_unpackhi_epi64(b[i],b[i+4]));
                }
            }
        }
        return;
    }
#else
    (void)simd;
#endif
    for(unsigned x=0;x<64;x++) {
        unsigned offset=x*64;
        const uint8_t *src=plane+(size_t)(offset/row_bytes)*pitch+offset%row_bytes;
        int previous=0;
        for(unsigned y=0;y<n;y++) {
            unsigned right=2*y+2<64?2*y+2:62;
            int diff=2*(int)src[2*y+1]-src[2*y]-src[right];
            vertical[(lo+y)*64+x]=(int16_t)(diff*8);
            vertical[y*64+x]=(int16_t)((int)src[2*y]*32-4096+((y?previous:diff)+diff)*4);
            previous=diff;
        }
        for(unsigned y=n;y<lo;y++) {
            int even=2*y<64?src[2*y]:2*(int)src[63]-src[62];
            vertical[y*64+x]=(int16_t)(even*32-4096+(y==n?previous*4:0));
        }
    }
}
static void mrt8_vertical(const uint8_t *plane,unsigned pitch,unsigned rows,int16_t *vertical,int simd) {
    mrt8_vertical_impl(plane,pitch,rows,vertical,0,simd);
}
static void mrt8_vertical_reduced(const uint8_t *plane,unsigned pitch,unsigned rows,int16_t *vertical,int simd) {
    mrt8_vertical_impl(plane,pitch,rows,vertical,1,simd);
}
