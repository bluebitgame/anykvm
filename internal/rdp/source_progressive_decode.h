#ifndef ANYKVM_SOURCE_PROGRESSIVE_DECODE_H
#define ANYKVM_SOURCE_PROGRESSIVE_DECODE_H
#include <stddef.h>
#include <stdint.h>
int bk_pg_decode(void *,void *,const uint8_t *,size_t,const uint8_t *,size_t,const uint8_t *,size_t,int,int);
void bk_pg_paint(const void *,uint8_t *,int,int,int,int,int,int,int);
int bk_pg_upload(const void *,int,int,int,int,int,int,uintptr_t,uintptr_t);
#endif
