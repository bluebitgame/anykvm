//go:build darwin && cgo

package threadqos

/*
#include <pthread.h>
#include <pthread/qos.h>

static unsigned int bk_thread_qos(int *relative) {
 qos_class_t qos = QOS_CLASS_UNSPECIFIED;
 if (pthread_get_qos_class_np(pthread_self(), &qos, relative)) return QOS_CLASS_UNSPECIFIED;
 return qos;
}
static int bk_set_thread_qos(unsigned int qos, int relative) {
 return pthread_set_qos_class_self_np((qos_class_t)qos, relative);
}
*/
import "C"

import (
	"runtime"

	"anykvm/internal/logging"
)

const (
	userInteractive = uint32(C.QOS_CLASS_USER_INTERACTIVE)
	defaultQoS      = uint32(C.QOS_CLASS_DEFAULT)
)

func currentQoS() (uint32, int) {
	var relative C.int
	class := C.bk_thread_qos(&relative)
	return uint32(class), int(relative)
}

// UserInteractive pins the calling goroutine and raises its OS thread QoS.
// Call the returned function on the same goroutine before it exits. Nested
// calls restore the previous QoS and balance their own OS-thread lock.
func UserInteractive() func() {
	runtime.LockOSThread()
	previous, relative := currentQoS()
	if previous == C.QOS_CLASS_UNSPECIFIED {
		previous, relative = C.QOS_CLASS_DEFAULT, 0
	}
	if code := C.bk_set_thread_qos(C.QOS_CLASS_USER_INTERACTIVE, 0); code != 0 {
		logging.Infof("threadqos: could not prioritize thread: %d", int(code))
	}
	return func() {
		if code := C.bk_set_thread_qos(C.uint(previous), C.int(relative)); code != 0 {
			// Keep this thread locked; Go discards it when the worker exits.
			logging.Infof("threadqos: could not restore thread priority: %d", int(code))
			return
		}
		runtime.UnlockOSThread()
	}
}
