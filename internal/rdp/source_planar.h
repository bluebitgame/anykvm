#ifndef ANYKVM_SOURCE_PLANAR_H
#define ANYKVM_SOURCE_PLANAR_H
#include <stddef.h>
#include <stdint.h>
/* Bounded rectangle decode; failure leaves the output untouched. */
int bk_planar_decode(const uint8_t *,size_t,unsigned,unsigned,uint8_t *,size_t);
#endif
