//go:build darwin

package capture

/*
#include "clipboard_darwin.h"
#include <stdlib.h>
*/
import "C"

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"unsafe"

	"anykvm/internal/logging"
)

var deferredClipboardOffers sync.Map
var deferredClipboardID atomic.Uint64

// Run after protocol shutdown while the macOS event loop still processes
// clipboard operations. Also flush completed offers in their quiet period.
func shutdownDeferredClipboardFiles() {
	deferredClipboardOffers.Range(func(key, value any) bool {
		value.(*deferredClipboardOffer).cancel()
		return true
	})
	C.bk_clipboard_shutdown_files()
}

//export bk_clipboard_cleanup_files
func bk_clipboard_cleanup_files(id C.uint64_t) {
	if value, ok := deferredClipboardOffers.LoadAndDelete(uint64(id)); ok {
		value.(*deferredClipboardOffer).dispose()
	}
}

//export bk_clipboard_fail_files
func bk_clipboard_fail_files(id C.uint64_t) {
	if value, ok := deferredClipboardOffers.Load(uint64(id)); ok {
		o := value.(*deferredClipboardOffer)
		o.mu.Lock()
		o.owned.cleanup()
		o.mu.Unlock()
	}
}

//export bk_clipboard_materialize
func bk_clipboard_materialize(id C.uint64_t) C.int {
	value, ok := deferredClipboardOffers.Load(uint64(id))
	if !ok {
		return 0
	}
	if err := value.(*deferredClipboardOffer).materialize(); err != nil {
		logging.Infof("clipboard: deferred file transfer: %v", err)
		return 0
	}
	return 1
}

func (systemClipboard) WriteDeferredFiles(ctx context.Context, expectedRevision uint64, files []ClipboardFile,
	receive func(context.Context, int, *os.File) error) (uint64, func(), error) {
	offer, paths, lock, err := newDeferredClipboardOffer(ctx, files, receive)
	if err != nil {
		return 0, nil, err
	}
	directory := offer.root.Name()
	id := deferredClipboardID.Add(1)
	allPaths := append([]string(nil), paths...)
	seenPaths := make(map[string]bool)
	for _, path := range allPaths {
		seenPaths[path] = true
	}
	for _, entry := range offer.files {
		path := filepath.Join(directory, entry.Name)
		if !seenPaths[path] {
			allPaths = append(allPaths, path)
			seenPaths[path] = true
		}
	}
	ready := true
	for _, entry := range offer.files {
		if !entry.Directory && entry.Size != 0 {
			ready = false
			break
		}
	}
	if ready {
		offer.ready = true
		for i := len(offer.files) - 1; i >= 0; i-- {
			entry := offer.files[i]
			if !entry.Modified.IsZero() {
				_ = os.Chtimes(filepath.Join(directory, entry.Name), entry.Modified, entry.Modified)
			}
		}
	}
	data, _ := json.Marshal(struct {
		Roots []string `json:"roots"`
		Paths []string `json:"paths"`
		Ready bool     `json:"ready"`
	}{paths, allPaths, ready})
	deferredClipboardOffers.Store(id, offer)
	encoded := C.CString(string(data))
	defer C.free(unsafe.Pointer(encoded))
	var revision C.uint64_t
	systemClipboardMu.Lock()
	status := C.bk_clipboard_publish_files(encoded, C.size_t(len(data)), C.uint64_t(id), C.int(lock.Fd()),
		C.uint64_t(expectedRevision), &revision)
	systemClipboardMu.Unlock()
	// Go and the native lease retain the lifetime lock until final cleanup.
	if status != 1 {
		deferredClipboardOffers.Delete(id)
		offer.dispose()
		return uint64(revision), nil, errors.New("macOS deferred file publication failed or clipboard changed")
	}
	logging.Infof("clipboard: deferred file offer %s (%d entries, no content downloaded)", directory, len(files))
	var once sync.Once
	release := func() {
		once.Do(func() {
			offer.cancel()
			C.bk_clipboard_clear_file_offer(C.uint64_t(id))
			C.bk_clipboard_retire_files(C.uint64_t(id))
		})
	}
	return uint64(revision), release, nil
}
