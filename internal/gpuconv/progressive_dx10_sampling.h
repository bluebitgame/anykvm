#ifndef BK_PROGRESSIVE_DX10_SAMPLING_H
#define BK_PROGRESSIVE_DX10_SAMPLING_H
#include <stdint.h>

#define BK_DX10_SAMPLING_VARIANTS 2

// The validated frame geometry selects one shader before any pixel work.
// Identity sampling needs neither a normalized coordinate nor a matrix.
static unsigned dx10_sampling_variant(const uint32_t *settings) {
    if(settings[8]==settings[2]&&settings[9]==settings[3]&&!settings[10]&&
       !settings[12]&&!settings[13]&&settings[14]==settings[2]&&settings[15]==settings[3])return 0;
    return 1;
}
#endif
