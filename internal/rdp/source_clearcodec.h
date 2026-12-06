#ifndef ANYKVM_SOURCE_CLEARCODEC_H
#define ANYKVM_SOURCE_CLEARCODEC_H
#include <stddef.h>
#include <stdint.h>
typedef struct bk_clear_decoder bk_clear_decoder;
bk_clear_decoder *bk_clear_new(void);
void bk_clear_free(bk_clear_decoder *);
/* Output is borrowed native BGRA storage, valid until the next decode/free. */
int bk_clear_decode(bk_clear_decoder *,const uint8_t *,size_t,unsigned,unsigned,const uint8_t **);
const char *bk_clear_error(bk_clear_decoder *);
#endif
