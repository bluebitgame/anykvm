package capture

import (
	"errors"
	"reflect"
	"sync"
	"testing"
)

type fakeTransparencySetting struct {
	reduced bool
	reads   int
	writes  []bool
	err     error
}

func (s *fakeTransparencySetting) Reduced() (bool, error) {
	s.reads++
	return s.reduced, nil
}
func (s *fakeTransparencySetting) SetReduced(value bool) error {
	s.writes = append(s.writes, value)
	s.reduced = value
	return s.err
}

func TestScreenTransparencyFollowsCaptureAndLiveSetting(t *testing.T) {
	system := &fakeTransparencySetting{}
	p := &screenTransparencyPolicy{system: system}
	first, second := p.acquire(), p.acquire()
	if system.reads != 0 || len(system.writes) != 0 {
		t.Fatal("disabled policy touched system preferences")
	}
	p.configure(true)
	first()
	first() // A repeated device Close must not release another capture's lease.
	if !system.reduced || p.users != 1 {
		t.Fatal("one capture restored a setting still used by another")
	}
	p.configure(false)
	if system.reduced || p.users != 1 {
		t.Fatal("disabling the live policy did not restore the original value")
	}
	p.configure(true)
	second()
	if system.reduced || p.users != 0 || !reflect.DeepEqual(system.writes, []bool{true, false, true, false}) {
		t.Fatal("screen lifecycle did not restore the original preference", system.writes)
	}
}

func TestScreenTransparencyPreservesExistingAccessibilityPreference(t *testing.T) {
	system := &fakeTransparencySetting{reduced: true}
	p := &screenTransparencyPolicy{system: system}
	p.configure(true)
	release := p.acquire()
	release()
	p.configure(false)
	if !system.reduced || len(system.writes) != 0 {
		t.Fatal("an existing user preference was overwritten")
	}
}

func TestScreenTransparencyRestoresAfterAmbiguousSetterFailure(t *testing.T) {
	system := &fakeTransparencySetting{err: errors.New("verification failed")}
	p := &screenTransparencyPolicy{system: system}
	p.configure(true)
	release := p.acquire()
	if !p.changed {
		t.Fatal("a possibly changed preference lost its restore obligation")
	}
	system.err = nil
	release() // Also covers failed capture startup releasing its temporary lease.
	if system.reduced || p.changed {
		t.Fatal("a partially successful change was not restored")
	}
}

func TestScreenTransparencyConcurrentCaptureLeases(t *testing.T) {
	system := &fakeTransparencySetting{}
	p := &screenTransparencyPolicy{system: system}
	p.configure(true)
	ready := make(chan struct{}, 12)
	stop := make(chan struct{})
	var done sync.WaitGroup
	for i := 0; i < cap(ready); i++ {
		done.Add(1)
		go func() {
			defer done.Done()
			release := p.acquire()
			ready <- struct{}{}
			<-stop
			release()
		}()
	}
	for i := 0; i < cap(ready); i++ {
		<-ready
	}
	close(stop)
	done.Wait()
	if system.reduced || p.users != 0 || !reflect.DeepEqual(system.writes, []bool{true, false}) {
		t.Fatal("concurrent screens changed preferences more than once", system.writes)
	}
}
