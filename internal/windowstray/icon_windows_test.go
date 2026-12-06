package windowstray

import (
	"encoding/binary"
	"testing"
	"unsafe"
)

func TestDisplayIconResources(t *testing.T) {
	if err := load(); err != nil {
		t.Fatal(err)
	}
	for _, size := range []int{16, 20, 24, 32, 48, 64} {
		for _, light := range []bool{false, true} {
			dib := displayIconDIB(size, light)
			if binary.LittleEndian.Uint32(dib[8:]) != uint32(size*2) {
				t.Fatal("icon height must include the transparency mask")
			}
			visible, transparent := false, false
			for p := 40; p < 40+size*size*4; p += 4 {
				alpha := dib[p+3]
				visible = visible || alpha != 0
				transparent = transparent || alpha == 0
				for _, channel := range dib[p : p+3] {
					if (light && channel != 0) || (!light && channel != alpha) {
						t.Fatal("invalid theme color or premultiplied alpha")
					}
				}
			}
			if !visible || !transparent {
				t.Fatal("expected a visible mark on a transparent background")
			}
			icon, _, err := proc("user32.dll", "CreateIconFromResourceEx").Call(uintptr(unsafe.Pointer(&dib[0])), uintptr(len(dib)), 1, 0x30000, uintptr(size), uintptr(size), 0)
			if icon == 0 {
				t.Fatalf("size=%d light=%v: %v", size, light, err)
			}
			proc("user32.dll", "DestroyIcon").Call(icon)
		}
	}
}
