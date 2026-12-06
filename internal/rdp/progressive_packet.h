#ifndef ANYKVM_RFX_PACKET_H
#define ANYKVM_RFX_PACKET_H
#include "progressive_native.h"
#include "progressive_quality.h"
#include <string.h>
static inline void bk_rfx_packet_u16(uint8_t *p, unsigned v) {
  p[0] = (uint8_t)v;
  p[1] = (uint8_t)(v >> 8);
}
static inline void bk_rfx_packet_u32(uint8_t *p, uint32_t v) {
  bk_rfx_packet_u16(p, v);
  bk_rfx_packet_u16(p + 2, v >> 16);
}
/* One RDPGFX SurfaceToSurface command, shared by CPU and GPU streams. */
static inline void bk_rfx_packet_copy(uint8_t *p, unsigned source, unsigned dest,
    unsigned x, unsigned y, unsigned w, unsigned h, unsigned dx, unsigned dy) {
  bk_rfx_packet_u16(p,5);bk_rfx_packet_u16(p+2,0);bk_rfx_packet_u32(p+4,26);
  bk_rfx_packet_u16(p+8,source);bk_rfx_packet_u16(p+10,dest);
  bk_rfx_packet_u16(p+12,x);bk_rfx_packet_u16(p+14,y);
  bk_rfx_packet_u16(p+16,x+w);bk_rfx_packet_u16(p+18,y+h);
  bk_rfx_packet_u16(p+20,1);bk_rfx_packet_u16(p+22,dx);bk_rfx_packet_u16(p+24,dy);
}
static inline size_t bk_rfx_packet_context(uint8_t *p, int layered) {
  bk_rfx_packet_u16(p, 0xccc0);
  bk_rfx_packet_u32(p + 2, 12);
  bk_rfx_packet_u32(p + 6, 0xcaccacca);
  bk_rfx_packet_u16(p + 10, 0x100);
  bk_rfx_packet_u16(p + 12, 0xccc3);
  bk_rfx_packet_u32(p + 14, 10);
  p[18] = 0;
  bk_rfx_packet_u16(p + 19, 64);
  p[21] = (uint8_t)layered;
  return 22;
}
/* Header only: callers append complete encoded tiles and FRAME_END. */
static inline size_t bk_rfx_packet_region(uint8_t *p, int w, int h, int quant,
                                          unsigned bits, int layered,
                                          int reduce, uint32_t frame,
                                          const uint32_t *ids, size_t count,
                                          size_t payload) {
  size_t header = 12 + 6 + 12 + count * 8 + 5 + (layered ? 16 : 0), o = 12;
  bk_rfx_packet_u16(p, 0xccc1);
  bk_rfx_packet_u32(p + 2, 12);
  bk_rfx_packet_u32(p + 6, frame);
  bk_rfx_packet_u16(p + 10, 1);
  bk_rfx_packet_u16(p + o, 0xccc4);
  bk_rfx_packet_u32(p + o + 2, (uint32_t)(header + payload - 12));
  o += 6;
  p[o++] = 64;
  bk_rfx_packet_u16(p + o, (unsigned)count);
  o += 2;
  p[o++] = 1;
  p[o++] = (uint8_t)layered;
  p[o++] = (uint8_t)(layered && reduce);
  bk_rfx_packet_u16(p + o, (unsigned)count);
  o += 2;
  bk_rfx_packet_u32(p + o, (uint32_t)payload);
  o += 4;
  unsigned cols = (w + 63) / 64;
  for (size_t i = 0; i < count; i++) {
    unsigned x = ids[i] % cols * 64, y = ids[i] / cols * 64;
    bk_rfx_packet_u16(p + o, x);
    bk_rfx_packet_u16(p + o + 2, y);
    bk_rfx_packet_u16(p + o + 4, w - (int)x < 64 ? w - x : 64);
    bk_rfx_packet_u16(p + o + 6, h - (int)y < 64 ? h - y : 64);
    o += 8;
  }
  memset(p + o, quant | (quant << 4), 5);
  o += 5;
  if (layered) {
    p[o++] = bk_progressive_pass_quality(bits);
    for (unsigned c = 0; c < 3; c++)
      for (unsigned b = 0; b < 10; b += 2)
        p[o++] = (uint8_t)(bk_progressive_qbit(bits, c, b) |
                           (bk_progressive_qbit(bits, c, b + 1) << 4));
  }
  return o;
}
static inline void bk_rfx_packet_end(uint8_t *p) {
  bk_rfx_packet_u16(p, 0xccc2);
  bk_rfx_packet_u32(p + 2, 6);
}
#endif
