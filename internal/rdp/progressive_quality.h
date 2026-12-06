#ifndef ANYKVM_PROGRESSIVE_QUALITY_H
#define ANYKVM_PROGRESSIVE_QUALITY_H
#include <stdint.h>

/* Microsoft WindowsProtocolTestSuites RdpegfxTileUtils progressive profiles.
 * Columns: LL3, HL3, LH3, HH3, HL2, LH2, HH2, HL1, LH1, HH1. */
static const unsigned bk_progressive_quality[2][3][10] = {
    {{1,1,1,1,2,2,2,1,1,1}, {1,1,1,1,2,2,2,1,1,1}, {1,1,1,1,2,2,2,1,1,0}},
    {{0,1,1,1,1,1,1,0,0,0}, {0,1,1,1,2,1,1,0,0,0}, {0,1,1,1,2,1,1,1,0,0}}
};
static const unsigned bk_progressive_quality25[3][10] = {
    {2,3,3,3,4,4,4,2,2,2},
    {2,3,2,3,4,4,4,2,3,2},
    {2,3,3,3,4,4,4,2,5,2}
};
static unsigned bk_progressive_pass_quality(unsigned stage) {
    return stage==0x104?25:stage==0x100||stage==0x105?50:stage==0x101?75:100;
}
static unsigned bk_progressive_pass_count(unsigned first) { return first==25?4:3; }
static unsigned bk_progressive_pass_target(unsigned first,unsigned pass) {
    return !pass?first:first==25?pass*25+25:pass==1?75:100;
}
static unsigned bk_progressive_pass_bits(unsigned first,unsigned pass) {
    return !pass?(first==25?0x104:first==50?0x100:0):first==25?(pass==1?0x105:pass==2?0x101:0x102):0x100+pass;
}
static unsigned bk_progressive_previous_quality(unsigned bits) {
    return bits==0x105?25:bits==0x101?50:75;
}
/* SRL symbol = (code << 2) | bit length; zero residuals remain zero.
 * Rows are one/two-bit residuals; columns are signed values -3 through +3. */
static const uint8_t bk_progressive_srl_symbols[2][16] = {
    {0,0,5,0,1,0,0,0,0,0,0,0,0,0,0,0},
    {19,23,14,0,6,7,3,0,0,0,0,0,0,0,0,0}
};
/* Contiguous reduce-extrapolate subbands, in coefficient storage order. */
static const unsigned bk_progressive_band_ends[10] = {1023,2046,3007,3279,3551,3807,3879,3951,4015,4096};
static const unsigned bk_progressive_band_order[10] = {7,8,9,4,5,6,1,2,3,0};
static unsigned bk_progressive_band(unsigned i) {
    if(i<1023)return 7;if(i<2046)return 8;if(i<3007)return 9;
    if(i<3279)return 4;if(i<3551)return 5;if(i<3807)return 6;
    if(i<3879)return 1;if(i<3951)return 2;if(i<4015)return 3;return 0;
}
static unsigned bk_progressive_qbit(unsigned stage, unsigned c, unsigned band) {
    if(stage==0x104)return bk_progressive_quality25[c][band];
    if(stage==0x105)stage=0x100;
    return stage>=0x102 ? 0 : bk_progressive_quality[stage-0x100][c][band];
}
/* Direct completion starts at FIRST precision, bypassing the 75% payload. */
static int bk_progressive_official(unsigned stage) { return stage>=0x100 && stage<=0x105; }
static int bk_progressive_valid(unsigned stage,int upgrade) {
    return bk_progressive_official(stage) && upgrade==(stage!=0x100 && stage!=0x104);
}
#endif
