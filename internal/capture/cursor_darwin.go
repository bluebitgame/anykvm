//go:build darwin

package capture

// #cgo LDFLAGS: -framework AppKit -framework CoreGraphics -framework ApplicationServices
// #include "cursor_darwin.h"
import "C"
import (
	"anykvm/internal/inputactivity"
	"bytes"
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"
)

var cursorRevision atomic.Uint64

type cursorCapture struct {
	mu         sync.Mutex
	cache      unsafe.Pointer
	states     [2]*CursorState
	lastImages [2]*CursorState
	inputBase  uint64
	avail      bool
}

func NewCursorCapture() CursorCapture { return &cursorCapture{} }

func (c *cursorCapture) Open() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cache != nil {
		C.cursor_cache_destroy(c.cache)
	}
	c.states = [2]*CursorState{}
	c.lastImages = [2]*CursorState{}
	activity := inputactivity.LocalCursor.Snapshot()
	c.inputBase = activity.Sequence
	if activity.RecentKeyboard {
		c.inputBase = activity.Keyboard - 1
	}
	c.cache = C.cursor_cache_create()
	runtime.LockOSThread()
	c.avail = C.cursor_available() != 0
	runtime.UnlockOSThread()
	return nil
}

func (c *cursorCapture) Capture() (*CursorState, error) {
	return c.capture(false)
}

func (c *cursorCapture) CaptureNative() (*CursorState, error) {
	return c.capture(true)
}

func (c *cursorCapture) capture(native bool) (*CursorState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	mode := 0
	if native {
		mode = 1
	}
	if !c.avail {
		return nil, nil
	}

	runtime.LockOSThread()
	var unchanged C.int
	activity := inputactivity.LocalCursor.Snapshot()
	keyboard, recent := activity.Keyboard, C.int(0)
	if keyboard <= c.inputBase {
		keyboard = 0
	} else if activity.RecentKeyboard {
		recent = 1
	}
	cr := C.cursor_capture_cached_input(c.cache, C.int(mode), &unchanged, C.uint64_t(keyboard), C.uint64_t(activity.Motion), recent)
	runtime.UnlockOSThread()
	if unchanged != 0 && c.states[mode] != nil {
		state := *c.states[mode]
		state.Changed = false
		return &state, nil
	}
	if cr == nil {
		return nil, nil
	}
	defer C.cursor_free(cr)

	w := int(cr.width)
	h := int(cr.height)
	hotX := int(cr.hot_x)
	hotY := int(cr.hot_y)
	sz := w * h * 4
	pixels := C.GoBytes(unsafe.Pointer(cr.pixels), C.int(sz))

	previous := c.states[mode]
	changed := true
	if cr.versioned == 0 && previous != nil {
		changed = w != previous.Width || h != previous.Height || hotX != previous.HotX || hotY != previous.HotY || !bytes.Equal(pixels, previous.Image)
	}
	revision := uint64(0)
	if cr.versioned != 0 {
		revision = cursorRevision.Add(1)
	}
	state := &CursorState{
		Revision:      revision,
		Image:         pixels,
		Width:         w,
		Height:        h,
		HotX:          hotX,
		HotY:          hotY,
		Changed:       changed,
		Premultiplied: true,
		SourceWidth:   int(cr.source_width),
		SourceHeight:  int(cr.source_height),
	}
	state = c.recoverCursorState(mode, state, cr.has_pixels != 0, cr.recovering != 0)
	c.states[mode] = state
	result := *state
	return &result, nil
}

func (c *cursorCapture) recoverCursorState(mode int, state *CursorState, hasPixels, recovering bool) *CursorState {
	if hasPixels {
		c.lastImages[mode] = state
	} else if recovering {
		if last := c.lastImages[mode]; last != nil {
			recovered := *last
			recovered.Revision, recovered.Changed = state.Revision, true
			if state.SourceWidth > 0 {
				recovered.SourceWidth = state.SourceWidth
			}
			if state.SourceHeight > 0 {
				recovered.SourceHeight = state.SourceHeight
			}
			state = &recovered
		} else {
			state.SystemDefault = true
			state.Image, state.Width, state.Height = nil, 0, 0
		}
	}
	return state
}

func (c *cursorCapture) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	C.cursor_cache_destroy(c.cache)
	c.cache = nil
	c.states = [2]*CursorState{}
	c.lastImages = [2]*CursorState{}
	c.avail = false
	return nil
}
