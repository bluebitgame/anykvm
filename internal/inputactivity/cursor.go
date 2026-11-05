package inputactivity

import (
	"sync"
	"time"
)

// LocalCursor orders local input without retaining key values or mouse positions.
var LocalCursor CursorTracker

type CursorSnapshot struct {
	Sequence, Keyboard, Motion uint64
	RecentKeyboard             bool
}

type CursorTracker struct {
	mu                         sync.Mutex
	sequence, keyboard, motion uint64
	keyboardAt                 time.Time
}

func (t *CursorTracker) Keyboard() {
	t.mu.Lock()
	t.sequence++
	t.keyboardAt = time.Now()
	t.keyboard = t.sequence
	t.mu.Unlock()
}

func (t *CursorTracker) Motion() {
	t.mu.Lock()
	t.sequence++
	t.motion = t.sequence
	t.mu.Unlock()
}

func (t *CursorTracker) Snapshot() CursorSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	return CursorSnapshot{Sequence: t.sequence, Keyboard: t.keyboard, Motion: t.motion,
		RecentKeyboard: t.keyboard != 0 && time.Since(t.keyboardAt) <= 500*time.Millisecond}
}
