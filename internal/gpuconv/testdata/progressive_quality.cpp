#include "quality.hpp"
#include "../../rdp/progressive_quality.h"
#include <cstdio>

int main() {
  using Helper = uint (*)(uint, uint, uint);
  const Helper helpers[2][2] = {{hlsl0::qualityBit, hlsl1::qualityBit},
                                {metal0::qualityBit, metal1::qualityBit}};
  for (uint backend = 0; backend < 2; backend++) {
    for (uint reduced = 0; reduced < 2; reduced++) {
      // Derive the independent subband boundaries from DWT plane dimensions.
      uint ends[10], offset = 0, size = 64;
      for (uint level = 0; level < 3; level++) {
        uint low = reduced ? (size + 1) / 2 : size / 2;
        uint high = size / 2;
        if (reduced && size == 64) { low = 33; high = 31; }
        ends[level * 3] = offset += low * high;
        ends[level * 3 + 1] = offset += low * high;
        ends[level * 3 + 2] = offset += high * high;
        size = low;
      }
      ends[9] = offset + size * size;
      if (ends[9] != 4096) return 2;
      for (uint stage = 0; stage < 3; stage++) {
        for (uint component = 0; component < 3; component++) {
          uint band = 0;
          for (uint i = 0; i < 4096; i++) {
            while (i >= ends[band]) band++;
            uint expected = stage == 2 ? 0 :
                bk_progressive_quality[stage][component][bk_progressive_band_order[band]];
            uint actual = helpers[backend][reduced](0x100 + stage, component, i);
            if (actual != expected) {
              std::fprintf(stderr, "backend=%u reduced=%u stage=%u component=%u i=%u got=%u expected=%u\n",
                           backend, reduced, stage, component, i, actual, expected);
              return 1;
            }
          }
        }
      }
    }
  }
  return 0;
}
