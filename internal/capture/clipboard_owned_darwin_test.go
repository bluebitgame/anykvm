//go:build darwin

package capture

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestClipboardCleanupPreservesMovedAndReplacedEntries(t *testing.T) {
	for _, mode := range []string{"moved-file", "replaced-file", "replaced-folder", "moved-root", "replaced-root", "unrelated-child", "failed-download"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("TMPDIR", t.TempDir())
			o, _, _, err := newDeferredClipboardOffer(context.Background(), []ClipboardFile{{Name: "folder/file", Size: 4}}, func(_ context.Context, _ int, f *os.File) error {
				f.WriteString("part")
				return errors.New("download failed")
			})
			if err != nil {
				t.Fatal(err)
			}
			defer o.dispose()
			dir := o.root.Name()
			target := filepath.Join(t.TempDir(), "moved")
			write := func(path string) {
				t.Helper()
				if err := os.WriteFile(path, []byte("user data"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			move := func(from, to string) {
				t.Helper()
				if err := os.Rename(from, to); err != nil {
					t.Fatal(err)
				}
			}
			mkdir := func(path string) {
				t.Helper()
				if err := os.MkdirAll(path, 0700); err != nil {
					t.Fatal(err)
				}
			}
			var preserved []string
			switch mode {
			case "moved-file", "replaced-file":
				move(filepath.Join(dir, "folder/file"), target)
				preserved = append(preserved, target)
				if mode == "replaced-file" {
					write(filepath.Join(dir, "folder/file"))
					preserved = append(preserved, filepath.Join(dir, "folder/file"))
				}
			case "replaced-folder":
				move(filepath.Join(dir, "folder"), target)
				mkdir(filepath.Join(dir, "folder"))
				write(filepath.Join(dir, "folder/file"))
				preserved = []string{filepath.Join(target, "file"), filepath.Join(dir, "folder/file")}
			case "moved-root", "replaced-root":
				move(dir, target)
				preserved = append(preserved, filepath.Join(target, "folder/file"))
				if mode == "replaced-root" {
					mkdir(dir)
					write(filepath.Join(dir, "user"))
					preserved = append(preserved, filepath.Join(dir, "user"))
				}
			case "unrelated-child":
				write(filepath.Join(dir, "folder/user"))
				preserved = []string{filepath.Join(dir, "folder/user")}
			case "failed-download":
				if err := o.materialize(); err == nil {
					t.Fatal("fixture download succeeded")
				}
			}
			o.dispose()
			for _, path := range preserved {
				if _, err := os.Stat(path); err != nil {
					t.Fatalf("user/moved entry lost: %s: %v", path, err)
				}
			}
			if mode == "failed-download" || mode == "moved-file" {
				if _, err := os.Stat(dir); !os.IsNotExist(err) {
					t.Fatal("owned unchanged directory not reclaimed", err)
				}
			}
			if mode == "unrelated-child" {
				if _, err := os.Stat(filepath.Join(dir, "folder/file")); !os.IsNotExist(err) {
					t.Fatal("owned file not reclaimed", err)
				}
			}
		})
	}
}

func TestClipboardCrashSweepRequiresManifestAndPreservesUnknownChildren(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	o, _, lock, err := newDeferredClipboardOffer(context.Background(), []ClipboardFile{{Name: "owned", Size: 0}}, func(context.Context, int, *os.File) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	dir := o.root.Name()
	if err = os.WriteFile(filepath.Join(dir, "user"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	// Simulate process exit: close capabilities without running cleanup.
	for _, f := range o.handles {
		if f != nil {
			f.Close()
		}
	}
	o.owned.close()
	lock.Close()
	o.cancel()
	cleanClipboardTemporaryFiles(clipboardTemporaryBase())
	if _, err = os.Stat(filepath.Join(dir, "owned")); !os.IsNotExist(err) {
		t.Fatal("owned crash file not reclaimed", err)
	}
	if p, err := os.ReadFile(filepath.Join(dir, "user")); err != nil || string(p) != "keep" {
		t.Fatal("unknown crash child removed", err)
	}
	legacy, err := os.MkdirTemp(clipboardTemporaryBase(), "offer-")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(legacy, ".lock"), nil, 0600)
	os.WriteFile(filepath.Join(legacy, "user"), []byte("keep"), 0600)
	cleanClipboardTemporaryFiles(clipboardTemporaryBase())
	if _, err = os.Stat(filepath.Join(legacy, "user")); err != nil {
		t.Fatal("unrecognized legacy tree removed", err)
	}
}
