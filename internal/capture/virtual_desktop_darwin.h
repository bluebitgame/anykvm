#pragma once
#include <stdint.h>
#include "desktop_darwin.h"

#define BK_VIRTUAL_DISPLAY_VENDOR_ID 0x414bu

int bk_virtual_desktop_available(void);
// Returns CGError. Enables only the newly created virtual output, without
// changing physical enabled states, the main display or desktop positions.
int bk_virtual_desktop_enable_display(uint32_t display);
void bk_virtual_desktop_mark_retiring(uint32_t display);
void bk_virtual_desktop_wait_retiring(int timeout_ms);
void *bk_virtual_desktop_save(char *error, int error_size);
void *bk_virtual_desktop_save_excluding(uint32_t display, char *error, int error_size);
void bk_virtual_desktop_begin_transition(void *snapshot);
int bk_virtual_desktop_activate(void *snapshot, uint32_t display, char *error, int error_size);
int bk_virtual_desktop_activate_mode(void *snapshot, uint32_t display, int mirror, char *error, int error_size);
int bk_virtual_desktop_has_physical_display(void *snapshot, uint32_t virtual_display);
// 0: failure (snapshot retains pending changes); 1: restored; 2: our enable
// requests committed, but the closed built-in panel must wait for lid open;
// 3: deferred because no usable physical display is currently available.
int bk_virtual_desktop_restore(void *snapshot, char *error, int error_size);
void bk_virtual_desktop_abandon(void *snapshot);
void bk_virtual_desktop_free(void *snapshot);
void bk_virtual_desktop_watch_displays(void (*callback)(void));
void bk_virtual_desktop_unwatch_displays(void);
