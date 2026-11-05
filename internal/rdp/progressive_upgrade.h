#ifndef ANYKVM_UPGRADE_PACK_LANES
#define ANYKVM_UPGRADE_PACK_LANES ANYKVM_UPGRADE_LANES
#endif
#ifndef ANYKVM_UPGRADE_MASK_STRIDE
#define ANYKVM_UPGRADE_MASK_STRIDE 2
#endif
/* Fixed-band UPGRADE preparation shared by scalar/SSE2/NEON/AVX2/AVX-512.
 * Retained magnitudes are <=18432. Official profiles emit one or two bits
 * per changed subband. Keep SRL order and raw order independently stable.
 * SRL values contain packed code/length symbols; counts retains raw widths.
 * The SRL-symbol and raw-word counts cannot exceed active coefficients. */
#define ANYKVM_UPGRADE_FUNCTION ANYKVM_UPGRADE_PREPARE
#define ANYKVM_UPGRADE_PREVIOUS(stage) ((stage)-1)
#include "progressive_upgrade_body.h"
#undef ANYKVM_UPGRADE_FUNCTION
#undef ANYKVM_UPGRADE_PREVIOUS
#if defined(ANYKVM_UPGRADE_PREPARE_DIRECT)
#define ANYKVM_UPGRADE_FUNCTION ANYKVM_UPGRADE_PREPARE_DIRECT
#define ANYKVM_UPGRADE_PREVIOUS(stage) 0x100u
#include "progressive_upgrade_body.h"
#undef ANYKVM_UPGRADE_FUNCTION
#undef ANYKVM_UPGRADE_PREVIOUS
#endif

#undef ANYKVM_UPGRADE_TARGET
#undef ANYKVM_UPGRADE_PREPARE
#undef ANYKVM_UPGRADE_LANES
#undef ANYKVM_UPGRADE_SIMD
#undef ANYKVM_UPGRADE_VEC
#undef ANYKVM_UPGRADE_LOAD
#undef ANYKVM_UPGRADE_STORE
#undef ANYKVM_UPGRADE_AND
#undef ANYKVM_UPGRADE_SHIFT
#undef ANYKVM_UPGRADE_CONST
#undef ANYKVM_UPGRADE_ABS
#undef ANYKVM_UPGRADE_GREATER
#undef ANYKVM_UPGRADE_MASK
#undef ANYKVM_UPGRADE_ALL
#undef ANYKVM_UPGRADE_SIGN
#undef ANYKVM_UPGRADE_PACK

#undef ANYKVM_UPGRADE_PACK_LANES
#undef ANYKVM_UPGRADE_MASK_STRIDE

#undef ANYKVM_UPGRADE_PREPARE_DIRECT

#undef ANYKVM_UPGRADE_SYMBOLS
