#pragma once
#include <stdint.h>
#include "desktop_darwin.h"

int bk_virtual_desktop_available(void);
// Returns CGError. Enables only the newly created virtual output, without
// changing physical enabled states, the main display or desktop positions.
int bk_virtual_desktop_enable_display(uint32_t display);
void *bk_virtual_desktop_save(char *error, int error_size);
void *bk_virtual_desktop_save_excluding(uint32_t display, char *error, int error_size);
int bk_virtual_desktop_original_mode(void *snapshot, bk_display_mode *mode);
void bk_virtual_desktop_begin_transition(void *snapshot);
int bk_virtual_desktop_activate(void *snapshot, uint32_t display, char *error, int error_size);
// 0: failure (snapshot retains pending changes); 1: restored; 2: our enable
// requests committed, but the closed built-in panel must wait for lid open.
int bk_virtual_desktop_restore(void *snapshot, char *error, int error_size);
void bk_virtual_desktop_free(void *snapshot);
