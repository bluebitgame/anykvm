//go:build darwin && cgo

package capture

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
)

func TestVirtualDisplayCreationFailureRetainedUntilCleanup(t *testing.T) {
	d := NewDevice("screen:virtual").(*screenDevice)
	err := errors.New("simulated creation failure")
	d.virtualCreateError = err
	if _, got := d.SetDesktopSize(DesktopSize{Width: 1920, Height: 1080}); got != err {
		t.Fatalf("resize did not retain creation error: %v", got)
	}
	if d.DesktopDisplayID() != 0 {
		t.Fatal("failed display returned an input target")
	}
	if got := d.Open(); got != err {
		t.Fatalf("capture open retried a failed display creation: %v", got)
	}
	if got := d.RestoreDesktopSize(); got != nil || d.virtualCreateError != nil {
		t.Fatalf("session cleanup did not reset creation error: %v", got)
	}
}

func TestVirtualDisplayNativeBridge(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "virtual-display")
	cmd := exec.Command("clang", "-fblocks", "-Wall", "-Wextra", "-Werror", "testdata/native_virtual_display.m", "-framework", "Foundation", "-framework", "CoreGraphics", "-o", binary)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile virtual display fixture: %v\n%s", err, output)
	}
	if output, err := exec.Command(binary).CombinedOutput(); err != nil {
		t.Fatalf("native virtual display bridge: %v\n%s", err, output)
	}
}

func TestVirtualDesktopNativeTransactions(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "virtual-desktop")
	cmd := exec.Command("clang", "-fblocks", "-Wall", "-Wextra", "-Werror", "testdata/native_virtual_desktop.m", "-framework", "CoreGraphics", "-framework", "CoreFoundation", "-framework", "ColorSync", "-o", binary)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile desktop transaction fixture: %v\n%s", err, output)
	}
	for _, args := range [][]string{nil, {"missing"}} {
		if output, err := exec.Command(binary, args...).CombinedOutput(); err != nil {
			t.Fatalf("desktop transaction fixture: %v\n%s", err, output)
		}
	}
}

func TestVirtualDisplayConfiguration(t *testing.T) {
	d := NewDevice("screen:virtual").(*screenDevice)
	if !d.virtual || d.virtualDisplay != nil {
		t.Fatal("constructing a source must select virtual capture without allocating a display")
	}
	for _, value := range []string{"1x1080", "9000x1080", "@241", "1920x1080:bgra", "0.5@60"} {
		if err := ConfigureMode(d, value); err == nil {
			t.Fatalf("invalid virtual mode %q accepted", value)
		}
	}
	d.SetOutputDownscaleOnly(true)
	if d.outputDownscaleOnly || !IsVirtualDesktop(d) {
		t.Fatal("virtual desktop retained physical-source scaling policy")
	}
	if err := ConfigureMode(d, "2560x1440@30"); err != nil {
		t.Fatal(err)
	}
	d.SetOutputSize(640, 480)
	d.SetVideoStreamOptions(&VideoStreamOptions{Width: 800, Height: 600, FPS: 24})
	if got := d.virtualDefaultSize(); got.Width != 2560 || got.Height != 1440 || got.RefreshRate != 30 {
		t.Fatalf("output/encoder settings changed the virtual desktop configuration: %+v", got)
	}
	if d.virtualDisplay != nil {
		t.Fatal("configuration allocated a native display")
	}
	if err := ConfigureMode(d, "auto@60"); err != nil {
		t.Fatal(err)
	}
	if got := d.virtualDefaultSize(); got.Width != 1920 || got.Height != 1080 || got.RefreshRate != 60 {
		t.Fatalf("auto default: %+v", got)
	}
}

func TestVirtualDesktopDensity(t *testing.T) {
	for _, tc := range []struct {
		size DesktopSize
		want int
	}{
		{DesktopSize{Width: 2560, Height: 1440, ScalePercent: 100}, 1},
		{DesktopSize{Width: 2560, Height: 1440, ScalePercent: 125}, 1},
		{DesktopSize{Width: 2560, Height: 1440, ScalePercent: 150}, 2},
		{DesktopSize{Width: 2560, Height: 1440, ScalePercent: 200}, 2},
		{DesktopSize{Width: 2560, Height: 1440, ScalePercent: 500}, 2},
		{DesktopSize{Width: 1532, Height: 1007, ScalePercent: 200}, 1},
		{DesktopSize{Width: 2561, Height: 1440, ScalePercent: 200}, 1},
		{DesktopSize{Width: 1080, Height: 1920, ScalePercent: 200}, 2},
	} {
		if got := virtualDesktopDensity(tc.size); got != tc.want {
			t.Errorf("%+v: density=%d want=%d", tc.size, got, tc.want)
		}
	}
}

// Opt-in: creates a virtual desktop. ANYKVM_TEST_SCREEN also exercises exclusive
// takeover (physical displays go dark) and checks captured pixels in memory.
func TestNativeVirtualDisplayLifecycle(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_VIRTUAL_DISPLAY") != "1" {
		t.Skip("set ANYKVM_TEST_VIRTUAL_DISPLAY=1 to create and release a virtual desktop")
	}
	if !VirtualDisplayAvailable() {
		t.Fatal("CGVirtualDisplay API unavailable")
	}
	previousReuse := virtualDisplayLifecycle.reuse
	SetVirtualDisplayReuse(true)
	t.Cleanup(func() { SetVirtualDisplayReuse(previousReuse) })
	d := NewDevice("screen:virtual").(*screenDevice)
	defer func() {
		if err := ReleaseSharedVirtualDisplay(); err != nil {
			t.Error(err)
		}
	}()
	defer func() {
		if err := d.ReleaseDesktop(); err != nil {
			t.Error(err)
		}
	}()
	if err := ConfigureMode(d, "1920x1080@60"); err != nil {
		t.Fatal(err)
	}
	physical := physicalScreenSnapshot()
	id := d.DesktopDisplayID()
	if id == 0 {
		// Open also reports the detailed native failure to a real caller.
		d.mu.Lock()
		err := d.ensureVirtualDisplayLocked()
		d.mu.Unlock()
		t.Fatalf("virtual display not allocated: %v", err)
	}
	d.mu.Lock()
	initial, err := d.virtualCurrentLocked()
	d.mu.Unlock()
	if err != nil || initial.refreshRate != 60 {
		t.Fatalf("initial virtual desktop must default to 60 Hz: %+v %v", initial, err)
	}
	for _, request := range []DesktopSize{
		{Width: 1532, Height: 1007, RefreshRate: 60, ScalePercent: 200},
		{Width: 2560, Height: 1440, RefreshRate: 120, ScalePercent: 200},
		{Width: 2560, Height: 1440, RefreshRate: 120, ScalePercent: 100},
		{Width: 1080, Height: 1920, RefreshRate: 30, ScalePercent: 100},
	} {
		actual, err := d.SetDesktopSize(request)
		if err != nil || actual.Width != request.Width || actual.Height != request.Height {
			t.Fatalf("resize to %+v: actual=%+v error=%v", request, actual, err)
		}
		wantScale := request.WithScaleProtection().ScalePercent
		if actual.ScalePercent != wantScale {
			t.Fatalf("scale=%d want=%d", actual.ScalePercent, wantScale)
		}
		if actual.RefreshRate != request.RefreshRate {
			t.Fatalf("refresh rate=%d want=%d", actual.RefreshRate, request.RefreshRate)
		}
		t.Logf("id=%d requested=%+v actual=%+v", id, request, actual)
		if d.DesktopDisplayID() != id {
			t.Fatal("resize changed the display ID used for capture/input")
		}
		if os.Getenv("ANYKVM_TEST_SCREEN") == "1" {
			d.SetVideoCodec("rawvideo")
			if err := d.OpenWithFormat(320, 240, 30); err != nil {
				t.Fatal(err)
			}
			f := desktopTestFrame(t, d)
			if f.SourceWidth != actual.Width || f.SourceHeight != actual.Height || f.Width != actual.Width || f.Height != actual.Height {
				t.Errorf("capture geometry=%dx%d source=%dx%d", f.Width, f.Height, f.SourceWidth, f.SourceHeight)
			}
			f.Release()
		}
		d.Close()
		if d.DesktopDisplayID() != id {
			t.Fatal("capture close released the session's virtual desktop")
		}
	}
	// A second target reuses the same process-wide display after detach.
	if os.Getenv("ANYKVM_TEST_SCREEN") == "1" {
		if err := d.RestoreDesktopSize(); err != nil {
			t.Fatal(err)
		}
		after := physicalScreenSnapshot()
		for id, before := range physical {
			if before != after[id] {
				t.Errorf("physical display %d was not restored: before=%+v after=%+v", id, before, after[id])
			}
		}
		return // Target switching below tests the non-activated lifecycle.
	}
	other := NewDevice("screen:virtual").(*screenDevice)
	defer func() {
		if err := other.ReleaseDesktop(); err != nil {
			t.Error(err)
		}
	}()
	if err := d.RestoreDesktopSize(); err != nil {
		t.Fatal(err)
	}
	otherID := other.DesktopDisplayID()
	if otherID != id {
		t.Fatalf("target switch changed shared display ID: %d -> %d", id, otherID)
	}
	if d.virtualDisplay != nil || d.displayIDLocked() != 0 || d.desktopRequest != nil {
		t.Fatal("session cleanup retained virtual display state")
	}
	if err := d.RestoreDesktopSize(); err != nil {
		t.Fatal(err)
	}
	if other.DesktopDisplayID() != otherID {
		t.Fatal("cleaning one target released another target's desktop")
	}
	if err := other.RestoreDesktopSize(); err != nil {
		t.Fatal(err)
	}
	// Reconnect on the same retained owner without waiting for display removal.
	for attempt := 0; attempt < 3; attempt++ {
		reconnectedID := d.DesktopDisplayID()
		if reconnectedID != id {
			t.Fatalf("reconnect %d failed: %v", attempt, d.virtualCreateError)
		}
		t.Logf("reconnect=%d display=%d in_process=true", attempt, reconnectedID)
		if err := d.RestoreDesktopSize(); err != nil {
			t.Fatal(err)
		}
	}
	afterModes := physicalScreenSnapshot()
	for index, before := range physical {
		after := afterModes[index]
		if before != after {
			t.Errorf("physical display %d mode changed: before=%+v after=%+v", index, before, after)
		}
	}
}

func physicalScreenSnapshot() map[uint32]displayMode {
	modes := make(map[uint32]displayMode)
	for _, screen := range ListScreens() {
		d := newScreenDevice("screen:" + strconv.Itoa(screen.Index)).(*screenDevice)
		d.mu.Lock()
		mode, err := d.currentDisplayModeLocked()
		d.mu.Unlock()
		if err == nil {
			modes[d.DesktopDisplayID()] = mode
		}
		d.RestoreDesktopSize()
	}
	return modes
}

func TestNativeVirtualDisplayReconnect(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_VIRTUAL_DISPLAY") != "1" {
		t.Skip("set ANYKVM_TEST_VIRTUAL_DISPLAY=1")
	}
	previousReuse := virtualDisplayLifecycle.reuse
	SetVirtualDisplayReuse(true)
	t.Cleanup(func() { SetVirtualDisplayReuse(previousReuse) })
	d := NewDevice("screen:virtual").(*screenDevice)
	defer func() {
		if err := ReleaseSharedVirtualDisplay(); err != nil {
			t.Error(err)
		}
	}()
	defer func() {
		if err := d.ReleaseDesktop(); err != nil {
			t.Error(err)
		}
	}()
	for attempt := 0; attempt < 3; attempt++ {
		actual, err := d.SetDesktopSize(DesktopSize{Width: 1920, Height: 1080, RefreshRate: 60, ScalePercent: 100})
		if err != nil {
			t.Fatalf("reconnect %d: %v", attempt, err)
		}
		id, session := d.DesktopDisplayID(), d.virtualDisplay
		t.Logf("reconnect=%d display=%d in_process=true actual=%+v", attempt, id, actual)
		if err := d.RestoreDesktopSize(); err != nil {
			t.Fatal(err)
		}
		if d.virtualDisplay != nil {
			t.Fatal("session retained after cleanup")
		}
		virtualDisplayLifecycle.Lock()
		retained := virtualDisplayLifecycle.session == session && session.id == id && virtualDisplayLifecycle.owner == nil
		virtualDisplayLifecycle.Unlock()
		if !retained {
			t.Fatal("disconnect did not retain the shared in-process display")
		}
	}
}
