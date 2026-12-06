#ifndef ANYKVM_SOURCE_DECODE_BUDGET_H
#define ANYKVM_SOURCE_DECODE_BUDGET_H
#include <stddef.h>
/* Compile a small limit into native regression fixtures. Production has no
 * mutable global override and no mode branch inside pixel/transform loops. */
#ifndef BK_RDP_DECODE_WORK_LIMIT
#define BK_RDP_DECODE_WORK_LIMIT (128u << 20)
#endif
static int bk_decode_charge(size_t *remaining, size_t work) {
    if (work > *remaining) return 0;
    *remaining -= work;
    return 1;
}
#endif
