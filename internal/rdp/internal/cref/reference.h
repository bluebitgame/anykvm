#ifndef ANYKVM_TEST_C_REFERENCE_H
#define ANYKVM_TEST_C_REFERENCE_H
#include <stdint.h>
#include <stddef.h>
int bk_reference_run(int, const int *, int32_t *, size_t, int32_t *, uint8_t *, size_t *);
void bk_reference_bits(uint8_t *, size_t, uint32_t, unsigned);
#endif
