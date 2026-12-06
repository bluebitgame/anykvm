//go:build windows && cgo

package capture

/*
#cgo LDFLAGS: -luser32 -lgdi32
#include "cursor_windows_native.h"
*/
import "C"

import (
	"bytes"
	"fmt"
	"sync"
	"unsafe"
)

type cursorCapture struct {
	mu       sync.Mutex
	previous *CursorState
}

func NewCursorCapture() CursorCapture { return &cursorCapture{} }
func (c *cursorCapture) Open() error  { return c.Close() }
func (c *cursorCapture) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.previous = nil
	return nil
}

func (c *cursorCapture) Capture() (*CursorState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var result C.windows_cursor
	if C.capture_windows_cursor(&result) == 0 {
		return nil, fmt.Errorf("Windows cursor capture failed")
	}
	defer C.free(unsafe.Pointer(result.pixels))
	state := &CursorState{
		Width: int(result.width), Height: int(result.height),
		HotX: int(result.hot_x), HotY: int(result.hot_y),
		SourceWidth: int(result.source_width), SourceHeight: int(result.source_height),
		Premultiplied: true, Changed: true,
	}
	if result.pixels != nil {
		state.Image = C.GoBytes(unsafe.Pointer(result.pixels), C.int(state.Width*state.Height*4))
	}
	if windowsCursorInDesktop() {
		// The video already contains this pointer. An explicit empty state
		// hides the protocol pointer until DXGI reports it as separate again.
		state.Width, state.Height, state.HotX, state.HotY = 0, 0, 0, 0
		state.Image = nil
	}
	if old := c.previous; old != nil {
		state.Changed = old.Width != state.Width || old.Height != state.Height ||
			old.HotX != state.HotX || old.HotY != state.HotY ||
			old.SourceWidth != state.SourceWidth || old.SourceHeight != state.SourceHeight ||
			!bytes.Equal(old.Image, state.Image)
	}
	saved := *state
	saved.Image = bytes.Clone(state.Image)
	c.previous = &saved
	return state, nil
}
