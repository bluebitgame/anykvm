//go:build darwin

package rdp

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestDriveNativeAutoMount(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_WEBDAV_NATIVE") != "1" {
		t.Skip("set ANYKVM_TEST_WEBDAV_NATIVE=1")
	}
	for _, ro := range []bool{false, true} {
		t.Run(map[bool]string{false: "read_write", true: "read_only"}[ro], func(t *testing.T) {
			p := newDrivePeer(t, 3)
			p.c.drives.mu.Lock()
			endpoint := p.c.drives.url
			name := p.c.drives.clientName
			p.c.drives.mu.Unlock()
			if name != "test" {
				t.Fatalf("reported client name not decoded: %q", name)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			defer cancel()
			v, err := mountDriveVolume(ctx, endpoint, "AnyKVM-test-client", ro)
			if err != nil {
				t.Fatal(err)
			}
			defer v.Close()
			var mounted unix.Statfs_t
			if err := unix.Statfs(v.Path(), &mounted); err != nil {
				t.Fatal(err)
			}
			source := unix.ByteSliceToString(mounted.Mntfromname[:])
			if !strings.HasPrefix(source, "http://localhost:") {
				t.Fatalf("native mount did not retain localhost: %s", source)
			}
			if filepath.Base(v.Path()) != "AnyKVM-test-client" {
				t.Fatal("wrong mount label")
			}
			// Check macOS resource metadata, not just our mountpoint basename.
			// Finder may derive its visible name separately from the local path.
			const volumeNames = `function run(argv) {
  ObjC.import('Foundation');
  var url = $.NSURL.fileURLWithPath(argv[0]);
  return JSON.stringify(ObjC.deepUnwrap(url.resourceValuesForKeysError(
    ['NSURLVolumeNameKey', 'NSURLLocalizedNameKey'], null)));
}`
			output, err := exec.CommandContext(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", volumeNames, v.Path()).CombinedOutput()
			if err != nil {
				t.Fatalf("read macOS volume names: %v: %s", err, output)
			}
			var names map[string]string
			if err := json.Unmarshal(output, &names); err != nil {
				t.Fatalf("decode macOS volume names: %v: %s", err, output)
			}
			if names["NSURLVolumeNameKey"] != "AnyKVM-test-client" || names["NSURLLocalizedNameKey"] != "AnyKVM-test-client" {
				t.Fatalf("wrong macOS volume display name: %v", names)
			}
			data, err := os.ReadFile(filepath.Join(v.Path(), "c", "你好.txt"))
			if err != nil || string(data) != "hello client" {
				t.Fatalf("mounted file read: %q %v", data, err)
			}
			err = os.WriteFile(filepath.Join(v.Path(), "c", "mount-write.txt"), []byte("native mount write"), 0600)
			if ro && err == nil {
				t.Fatal("read-only mount accepted write")
			}
			if !ro {
				if err != nil {
					t.Fatal(err)
				}
				data, err = os.ReadFile(filepath.Join(p.root, "mount-write.txt"))
				if err != nil || string(data) != "native mount write" {
					t.Fatalf("mounted write did not reach client: %q %v", data, err)
				}
			}
			p.c.closeDrives()
			if err := v.Close(); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(v.Path()); !os.IsNotExist(err) {
				t.Fatalf("mountpoint survived disconnect: %v", err)
			}
		})
	}
}

func TestDriveNativeAutoMountSession(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_WEBDAV_NATIVE") != "1" {
		t.Skip("set ANYKVM_TEST_WEBDAV_NATIVE=1")
	}
	mounted := make(chan driveVolume, 1)
	p := newDrivePeerWithMount(t, 3, true, func(ctx context.Context, endpoint, name string, ro bool) (driveVolume, error) {
		v, err := mountDriveVolume(ctx, endpoint, name, ro)
		if err == nil {
			mounted <- v
		}
		return v, err
	})
	var volume driveVolume
	select {
	case volume = <-mounted:
	case <-time.After(35 * time.Second):
		t.Fatal("session did not automatically mount")
	}
	if filepath.Base(volume.Path()) != "test" {
		t.Fatal("client machine name not used")
	}
	data, err := os.ReadFile(filepath.Join(volume.Path(), "c", "你好.txt"))
	if err != nil || string(data) != "hello client" {
		t.Fatal("automatic mount cannot read client", err)
	}
	parent := filepath.Dir(volume.Path())
	p.c.closeDrives()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(parent); os.IsNotExist(err) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("session-owned mount directory survived disconnect")
}
