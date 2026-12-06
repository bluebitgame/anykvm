#ifndef ANYKVM_SHARED_SURFACE_WINDOWS_H
#define ANYKVM_SHARED_SURFACE_WINDOWS_H
#include <stddef.h>
#include <stdint.h>
typedef struct bk_shared_surface_device bk_shared_surface_device;
bk_shared_surface_device *bk_shared_surface_open(uint64_t,char *,size_t);
void *bk_shared_surface_pin(bk_shared_surface_device *,uintptr_t,int,int,int,char *,size_t);
void bk_shared_surface_unpin(void *);
void bk_shared_surface_close(bk_shared_surface_device *);
#endif
