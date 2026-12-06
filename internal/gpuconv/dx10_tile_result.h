#ifndef BK_DX10_TILE_RESULT_H
#define BK_DX10_TILE_RESULT_H
#include <stdint.h>
// RGBA8 bytes carry logical ARGB: result, red, green, blue.
static inline uint32_t bk_dx10_result_flags(uint32_t value){return value&255u;}
static inline uint32_t bk_dx10_result_fill_bgr(uint32_t value){
 return ((value&0x0000ff00u)<<8)|((value&0x00ff0000u)>>8)|(value>>24);
}
#endif
