#ifndef BK_PROGRESSIVE_SAMPLING_H
#define BK_PROGRESSIVE_SAMPLING_H
#include <stdint.h>
#include <string.h>
static int bk_progressive_sample_direct(const uint32_t *p) {
  return !p[3] && p[0] == p[4] && p[1] == p[5] && !p[6] && !p[7] &&
         p[8] == p[4] && p[9] == p[5];
}
static int bk_progressive_sample_black(const uint32_t *p) {
  return p[6] || p[7] || p[8] != p[4] || p[9] != p[5];
}
// Two rows map output texel centers to normalized source coordinates.
static void bk_progressive_sample_matrix(float *out, const uint32_t *p) {
  float rw = (p[3] == 90 || p[3] == 270) ? p[1] : p[0],
        rh = (p[3] == 90 || p[3] == 270) ? p[0] : p[1];
  float sx = rw / p[8], sy = rh / p[9], tx = -sx * p[6], ty = -sy * p[7];
  float rows[8] = {sx, 0, tx, 0, 0, sy, ty, 0};
  if (p[3] == 90) {
    float v[8] = {0, sy, ty, 0, -sx, 0, p[1] - tx, 0};
    memcpy(rows, v, sizeof(v));
  } else if (p[3] == 180) {
    float v[8] = {-sx, 0, p[0] - tx, 0, 0, -sy, p[1] - ty, 0};
    memcpy(rows, v, sizeof(v));
  } else if (p[3] == 270) {
    float v[8] = {0, -sy, p[0] - ty, 0, sx, 0, tx, 0};
    memcpy(rows, v, sizeof(v));
  }
  for (int i = 0; i < 4; i++)
    rows[i] /= p[0];
  for (int i = 4; i < 8; i++)
    rows[i] /= p[1];
  memcpy(out, rows, sizeof(rows));
}
#endif
