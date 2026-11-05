//go:build darwin && cgo

package capture

/*
#cgo LDFLAGS: -framework ApplicationServices
#include <dlfcn.h>
#include <pthread.h>
#include <stdio.h>
#include <unistd.h>

typedef unsigned char (*bk_transparency_getter)(void);
typedef void (*bk_transparency_setter)(int);
static bk_transparency_getter bk_transparency_get;
static bk_transparency_setter bk_transparency_set;
static pthread_once_t bk_transparency_once = PTHREAD_ONCE_INIT;

static void bk_transparency_load(void) {
    // These system interfaces are not public API. Resolve them at runtime so
    // unsupported macOS versions can keep capturing without the optional effect.
    void *library = dlopen("/System/Library/Frameworks/ApplicationServices.framework/Frameworks/HIServices.framework/HIServices", RTLD_LAZY | RTLD_LOCAL);
    if (library) {
        bk_transparency_get = (bk_transparency_getter)dlsym(library, "_AXInterfaceGetReduceTransparencyEnabled");
        bk_transparency_set = (bk_transparency_setter)dlsym(library, "_AXInterfaceSetReduceTransparencyEnabled");
    }
}
static int bk_screen_transparency(int write, int *value, char *error, size_t size) {
    pthread_once(&bk_transparency_once, bk_transparency_load);
    if (!bk_transparency_get || !bk_transparency_set) {
        snprintf(error, size, "macOS Reduce transparency interface is unavailable");
        return -1;
    }
    if (write) {
        bk_transparency_set(*value != 0);
        for (unsigned i = 0; i < 20 && (bk_transparency_get() != 0) != (*value != 0); i++)
            usleep(10000);
        if ((bk_transparency_get() != 0) != (*value != 0)) {
            snprintf(error, size, "macOS did not apply Reduce transparency");
            return -1;
        }
    } else {
        *value = bk_transparency_get() != 0;
    }
    return 0;
}
*/
import "C"

import "fmt"

type systemTransparencySetting struct{}

func newSystemTransparencySetting() transparencySetting { return systemTransparencySetting{} }

func (systemTransparencySetting) Reduced() (bool, error) {
	var value C.int
	var message [256]C.char
	if C.bk_screen_transparency(0, &value, &message[0], C.size_t(len(message))) != 0 {
		return false, fmt.Errorf("%s", C.GoString(&message[0]))
	}
	return value != 0, nil
}

func (systemTransparencySetting) SetReduced(reduced bool) error {
	var value C.int
	if reduced {
		value = 1
	}
	var message [256]C.char
	if C.bk_screen_transparency(1, &value, &message[0], C.size_t(len(message))) != 0 {
		return fmt.Errorf("%s", C.GoString(&message[0]))
	}
	return nil
}
