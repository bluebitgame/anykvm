//go:build darwin && cgo

package desktop

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"howett.net/plist"
)

func TestLoginDefinitionAndLifecycle(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	o := Options{Executable: "/Applications/AnyKVM.app/Contents/MacOS/anykvm", Config: filepath.Join(home, "config.yaml"), Tray: true, LogPath: filepath.Join(home, "desktop.log")}
	for i := 0; i < 2; i++ {
		if err := SetLogin(true, o); err != nil {
			t.Fatal(err)
		}
		if enabled, err := LoginStatus(); !enabled || err != nil {
			t.Fatalf("enabled=%t, err=%v", enabled, err)
		}
	}
	path, _ := loginPath()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var definition struct {
		Label            string
		ProgramArguments []string
		KeepAlive        bool
		RunAtLoad        bool
	}
	if _, err := plist.Unmarshal(data, &definition); err != nil {
		t.Fatal(err)
	}
	if definition.Label != loginLabel || !definition.RunAtLoad || definition.KeepAlive || !reflect.DeepEqual(definition.ProgramArguments, append([]string{o.Executable}, o.Arguments()...)) {
		t.Fatalf("definition: %+v", definition)
	}
	for i := 0; i < 2; i++ {
		if err := SetLogin(false, o); err != nil {
			t.Fatal(err)
		}
	}
	if enabled, err := LoginStatus(); enabled || err != nil {
		t.Fatalf("enabled=%t, err=%v", enabled, err)
	}
	if DefaultTray("/usr/local/bin/anykvm") || !DefaultTray(o.Executable) {
		t.Fatal("console and bundle defaults must differ")
	}
}
