package inputactivity

import (
	"sync"
	"testing"
	"time"
)

func TestCursorInputOrdering(t *testing.T) {
	var activity CursorTracker
	if s := activity.Snapshot(); s.Keyboard != 0 || s.Motion != 0 || s.RecentKeyboard {
		t.Fatal("empty tracker reports input")
	}
	activity.Keyboard()
	first := activity.Snapshot()
	if first.Keyboard == 0 || !first.RecentKeyboard || first.Motion >= first.Keyboard {
		t.Fatal("keyboard input did not start a typing interval")
	}
	activity.Motion()
	if s := activity.Snapshot(); s.Motion <= s.Keyboard || s.Keyboard != first.Keyboard {
		t.Fatal("movement was not ordered after typing")
	}
	activity.Keyboard()
	if s := activity.Snapshot(); s.Keyboard <= s.Motion {
		t.Fatal("next typing interval did not follow movement")
	}
	activity.keyboardAt = time.Now().Add(-time.Second)
	if activity.Snapshot().RecentKeyboard {
		t.Fatal("expired keyboard activity can classify a new hide")
	}
}

func TestCursorConcurrentInput(t *testing.T) {
	var activity CursorTracker
	var workers sync.WaitGroup
	for i := 0; i < 8; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for j := 0; j < 20; j++ {
				activity.Keyboard()
				activity.Motion()
			}
		}()
	}
	workers.Wait()
	if state := activity.Snapshot(); state.Sequence != 320 || state.Motion != state.Sequence || state.Keyboard >= state.Motion {
		t.Fatal("concurrent inputs lost their order", state)
	}
}
