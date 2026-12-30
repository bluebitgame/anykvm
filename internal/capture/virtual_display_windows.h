#ifndef BK_VIRTUAL_DISPLAY_WINDOWS_H
#define BK_VIRTUAL_DISPLAY_WINDOWS_H
#include <stddef.h>
typedef struct bk_win_virtual bk_win_virtual;
typedef struct {
    int index;
    int width;
    int height;
    int primary;
    int physical;
    char name[128];
} bk_win_screen;
int bk_win_virtual_available(void);
int bk_win_list_screens(bk_win_screen *, int, int *, int *);
int bk_win_find_physical_display(char *, size_t);
int bk_win_virtual_stats(bk_win_virtual *, char *, size_t);
bk_win_virtual *bk_win_virtual_prepare(char *, size_t);
int bk_win_virtual_set(bk_win_virtual *, int, int, int, char *, size_t, int *, int *, int *, char *, size_t);
int bk_win_virtual_restore(bk_win_virtual *, char *, size_t);
void bk_win_virtual_free(bk_win_virtual *);
#endif
