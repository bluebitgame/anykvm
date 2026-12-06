package windowstray

import (
	"strings"
	"testing"
)

func TestLoginCommandQuotes(t *testing.T) {
	got, err := LoginCommand(`C:\Program Files\AnyKVM\anykvm.exe`, []string{"-config", `C:\Users\A B\config.yaml`, "-tray=false", `quote"end\`})
	want := `"C:\Program Files\AnyKVM\anykvm.exe" "-config" "C:\Users\A B\config.yaml" "-tray=false" "quote\"end\\"`
	if err != nil || got != want {
		t.Fatalf("command=%s, err=%v", got, err)
	}
	for _, bad := range []string{strings.Repeat("x", 261), "nul\x00path"} {
		if _, err := LoginCommand(bad, nil); err == nil {
			t.Fatal("invalid Run command accepted")
		}
	}
}
