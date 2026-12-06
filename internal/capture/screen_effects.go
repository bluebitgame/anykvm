package capture

import (
	"anykvm/internal/logging"
	"fmt"
	"sync"
	"sync/atomic"
)

// DesktopEffectsOptions control Windows desktop preferences during capture.
type DesktopEffectsOptions struct{ DisableClearType, ReduceVisualEffects bool }

type DesktopEffectsConfigurer interface{ SetDesktopEffects(DesktopEffectsOptions) }

var desktopEffectsOptions atomic.Pointer[DesktopEffectsOptions]

// SetWindowsDesktopEffects affects newly opened screen captures, including service workers.
func SetWindowsDesktopEffects(clearType, visualEffects bool) {
	desktopEffectsOptions.Store(&DesktopEffectsOptions{clearType, visualEffects})
}
func WindowsDesktopEffects() DesktopEffectsOptions {
	if v := desktopEffectsOptions.Load(); v != nil {
		return *v
	}
	return DesktopEffectsOptions{}
}

type desktopEffect struct {
	name      string
	clearType bool
	target    uint32
	get       func() (uint32, error)
	set       func(uint32) error
	users     int
	original  uint32
	owned     bool
}
type desktopEffectsPolicy struct {
	mu      sync.Mutex
	effects []desktopEffect
}

var windowsDesktopEffects = desktopEffectsPolicy{effects: newDesktopEffects()}

func (p *desktopEffectsPolicy) acquire(o DesktopEffectsOptions) func() {
	p.mu.Lock()
	var held []int
	for i := range p.effects {
		e := &p.effects[i]
		if !(e.clearType && o.DisableClearType || !e.clearType && o.ReduceVisualEffects) {
			continue
		}
		if e.users == 0 {
			value, err := e.get()
			if err != nil {
				logging.Infof("capture: cannot read %s: %v", e.name, err)
				continue
			}
			if !e.owned || value != e.target {
				e.original = value
				e.owned = false
			}
			if value != e.target {
				// Retain restoration ownership even if the setter partially fails.
				e.owned = true
				err = e.set(e.target)
				if err == nil {
					var actual uint32
					actual, err = e.get()
					if err == nil && actual != e.target {
						err = fmt.Errorf("readback is %d, expected %d", actual, e.target)
					}
				}
				if err != nil {
					logging.Infof("capture: cannot disable %s: %v", e.name, err)
				} else {
					logging.Infof("capture: desktop effect %s %d -> %d", e.name, value, e.target)
				}
			}
		}
		e.users++
		held = append(held, i)
	}
	p.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			for j := len(held) - 1; j >= 0; j-- {
				e := &p.effects[held[j]]
				e.users--
				if e.users != 0 || !e.owned {
					continue
				}
				current, err := e.get()
				// Respect a preference changed independently during the connection.
				if err == nil && current == e.target {
					err = e.set(e.original)
					if err == nil {
						var actual uint32
						actual, err = e.get()
						if err == nil && actual != e.original {
							err = fmt.Errorf("restore readback is %d, expected %d", actual, e.original)
						}
					}
				}
				if err != nil {
					logging.Infof("capture: cannot restore %s: %v", e.name, err)
				} else {
					e.owned = false
					logging.Infof("capture: desktop effect %s released (original=%d, observed=%d)", e.name, e.original, current)
				}
			}
		})
	}
}
