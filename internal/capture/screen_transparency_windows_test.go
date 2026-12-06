package capture

import (
	"fmt"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"
)

func TestWindowsTransparencyLeaseRestoresRegistry(t *testing.T) {
	for _, initial := range []uint32{0, 1, transparencyValueAbsent} {
		for _, external := range []string{"none", "enabled", "deleted"} {
			t.Run(fmt.Sprintf("initial%d/%s", initial, external), func(t *testing.T) {
				path := fmt.Sprintf(`Software\AnyKVM\Tests\Transparency-%d-%d`, os.Getpid(), time.Now().UnixNano())
				root, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.ALL_ACCESS)
				if err != nil {
					t.Fatal(err)
				}
				defer root.Close()
				t.Cleanup(func() {
					registry.DeleteKey(registry.CURRENT_USER, path+`\Personalize`)
					registry.DeleteKey(registry.CURRENT_USER, path)
				})
				key, _, err := registry.CreateKey(root, "Personalize", registry.ALL_ACCESS)
				if err != nil {
					t.Fatal(err)
				}
				defer key.Close()
				if initial != transparencyValueAbsent {
					if err := key.SetDWordValue("EnableTransparency", initial); err != nil {
						t.Fatal(err)
					}
				}
				if err := key.SetDWordValue("Untouched", 7); err != nil {
					t.Fatal(err)
				}
				notifications := 0
				e := newTransparencyEffect(func(access uint32) (registry.Key, error) {
					return registry.OpenKey(registry.CURRENT_USER, path, access)
				}, "Personalize", func() error { notifications++; return nil })
				p := desktopEffectsPolicy{effects: []desktopEffect{e}}
				off := p.acquire(DesktopEffectsOptions{DisableClearType: true})
				off()
				if notifications != 0 {
					t.Fatal("ClearType changed transparency")
				}
				a := p.acquire(DesktopEffectsOptions{ReduceVisualEffects: true})
				b := p.acquire(DesktopEffectsOptions{ReduceVisualEffects: true})
				if v, err := e.get(); err != nil || v != 0 {
					t.Fatalf("transparency not disabled: %d %v", v, err)
				}
				a()
				a()
				if v, _ := e.get(); v != 0 {
					t.Fatal("overlapping lease restored too early")
				}
				want := initial
				if external == "enabled" {
					if err := key.SetDWordValue("EnableTransparency", 1); err != nil {
						t.Fatal(err)
					}
					want = 1
				}
				if external == "deleted" {
					if err := key.DeleteValue("EnableTransparency"); err != nil {
						t.Fatal(err)
					}
					want = transparencyValueAbsent
				}
				b()
				b()
				if v, err := e.get(); err != nil || v != want {
					t.Fatalf("restoration=%d want=%d err=%v", v, want, err)
				}
				if v, _, err := key.GetIntegerValue("Untouched"); err != nil || v != 7 {
					t.Fatal("unrelated preference changed")
				}
				wantNotifications := 0
				if initial != 0 {
					wantNotifications = 1
					if external == "none" {
						wantNotifications = 2
					}
				}
				if notifications != wantNotifications {
					t.Fatalf("notifications=%d want=%d", notifications, wantNotifications)
				}
			})
		}
	}
}

func TestWindowsTransparencyRejectsUnknownRegistryType(t *testing.T) {
	path := fmt.Sprintf(`Software\AnyKVM\Tests\Transparency-%d-%d`, os.Getpid(), time.Now().UnixNano())
	key, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	defer key.Close()
	t.Cleanup(func() { registry.DeleteKey(registry.CURRENT_USER, path) })
	if err := key.SetStringValue("EnableTransparency", "custom"); err != nil {
		t.Fatal(err)
	}
	e := newTransparencyEffect(func(access uint32) (registry.Key, error) {
		return registry.OpenKey(registry.CURRENT_USER, path, access)
	}, "", func() error { t.Fatal("unsupported setting was changed"); return nil })
	if _, err := e.get(); err == nil {
		t.Fatal("unsupported registry type accepted")
	}
	p := desktopEffectsPolicy{effects: []desktopEffect{e}}
	release := p.acquire(DesktopEffectsOptions{ReduceVisualEffects: true})
	release()
	if v, _, err := key.GetStringValue("EnableTransparency"); err != nil || v != "custom" {
		t.Fatal("unsupported original setting overwritten")
	}
}
