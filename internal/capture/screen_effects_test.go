package capture

import (
	"errors"
	"testing"
)

func TestDesktopEffectsLeasesAndRestoration(t *testing.T) {
	for _, initial := range []uint32{0, 1, 2} {
		t.Run(string(rune('0'+initial)), func(t *testing.T) {
			value, writes := initial, 0
			p := desktopEffectsPolicy{effects: []desktopEffect{{name: "test", clearType: true, target: 1,
				get: func() (uint32, error) { return value, nil }, set: func(v uint32) error { value = v; writes++; return nil }}}}
			off := p.acquire(DesktopEffectsOptions{})
			off()
			if writes != 0 {
				t.Fatal("disabled options wrote preferences")
			}
			a := p.acquire(DesktopEffectsOptions{DisableClearType: true})
			b := p.acquire(DesktopEffectsOptions{DisableClearType: true})
			if value != 1 {
				t.Fatal("target not applied")
			}
			a()
			a()
			if value != 1 {
				t.Fatal("premature or duplicate release")
			}
			b()
			if value != initial {
				t.Fatalf("restored %d, want %d", value, initial)
			}
			if initial == 1 && writes != 0 {
				t.Fatal("already matching preference changed")
			}
		})
	}
}
func TestDesktopEffectsIndependentOptionsAndExternalChange(t *testing.T) {
	values := [2]uint32{2, 1}
	p := desktopEffectsPolicy{}
	for i := range values {
		p.effects = append(p.effects, desktopEffect{name: "test", clearType: i == 0, target: 0,
			get: func() (uint32, error) { return values[i], nil }, set: func(v uint32) error { values[i] = v; return nil }})
	}
	a := p.acquire(DesktopEffectsOptions{ReduceVisualEffects: true})
	if values != [2]uint32{2, 0} {
		t.Fatal("animation option changed ClearType")
	}
	b := p.acquire(DesktopEffectsOptions{DisableClearType: true})
	values[0] = 3 // Independent user preference must survive disconnect.
	a()
	b()
	if values != [2]uint32{3, 1} {
		t.Fatal("external setting or original animation preference lost")
	}
}
func TestDesktopEffectsPartialFailureRestoresAndRetries(t *testing.T) {
	value := uint32(2)
	fail := true
	p := desktopEffectsPolicy{effects: []desktopEffect{{name: "test", clearType: true, target: 1,
		get: func() (uint32, error) { return value, nil }, set: func(v uint32) error {
			value = v
			if fail {
				return errors.New("partial failure")
			}
			return nil
		}}}}
	a := p.acquire(DesktopEffectsOptions{DisableClearType: true})
	fail = false
	a()
	if value != 2 || p.effects[0].owned {
		t.Fatal("partial setter failure not restored")
	}
	a = p.acquire(DesktopEffectsOptions{DisableClearType: true})
	// A failed restore must retain the old snapshot for the next lease.
	p.effects[0].set = func(v uint32) error { return errors.New("restore failed") }
	a()
	p.effects[0].set = func(v uint32) error { value = v; return nil }
	b := p.acquire(DesktopEffectsOptions{DisableClearType: true})
	b()
	if value != 2 {
		t.Fatal("failed restoration overwrote original snapshot")
	}
}
