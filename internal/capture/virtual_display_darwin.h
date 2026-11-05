#pragma once
#include "desktop_darwin.h"

int bk_virtual_display_available(void);
// A non-NULL result with an error can contain a partial object. Release it
// through bk_virtual_display_release after restoring the desktop snapshot.
void *bk_virtual_display_open(int width, int height, int fps, int hidpi, char *error, int error_size);
int bk_virtual_display_set(void *handle, int width, int height, int fps, int hidpi, char *error, int error_size);
uint32_t bk_virtual_display_id(void *handle);
int bk_virtual_display_current(void *handle, bk_display_mode *mode);
// Transfers ownership to background object disposal. It does not wait for
// private dealloc or WindowServer removal, and never gates later creation.
void bk_virtual_display_release(void *handle);
