package capture

import (
	"sync"

	"anykvm/internal/logging"
)

type transparencySetting interface {
	Reduced() (bool, error)
	SetReduced(bool) error
}

// Track actual screen captures, including local viewers and virtual screens.
// The setting is owned only when this process changes it from false to true.
type screenTransparencyPolicy struct {
	mu        sync.Mutex
	system    transparencySetting
	enabled   bool
	users     int
	changed   bool
	lastError string
}

var screenTransparency = &screenTransparencyPolicy{system: newSystemTransparencySetting()}

// SetReduceTransparency applies immediately to any already-open screen captures.
// Other platforms leave their system settings untouched.
func SetReduceTransparency(enabled bool) {
	screenTransparency.configure(enabled)
}

func (p *screenTransparencyPolicy) configure(enabled bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.enabled = enabled
	p.reconcileLocked()
}

func (p *screenTransparencyPolicy) acquire() func() {
	p.mu.Lock()
	p.users++
	p.reconcileLocked()
	p.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.users--
			p.reconcileLocked()
		})
	}
}

func (p *screenTransparencyPolicy) reconcileLocked() {
	if p.system == nil {
		return
	}
	want := p.enabled && p.users > 0
	if !want && !p.changed {
		return
	}
	reduced, err := p.system.Reduced()
	if err == nil && reduced != want {
		if want {
			// A setter can fail after changing the preference. Keep ownership
			// until the original false value has been observed or restored.
			p.changed = true
		}
		err = p.system.SetReduced(want)
		if err == nil {
			p.changed = want
		}
	} else if err == nil && !want {
		// An external change already restored the original false value.
		p.changed = false
	}
	if err != nil {
		if message := err.Error(); message != p.lastError {
			logging.Infof("capture: cannot update Reduce transparency: %s", message)
			p.lastError = message
		}
		return
	}
	p.lastError = ""
}
