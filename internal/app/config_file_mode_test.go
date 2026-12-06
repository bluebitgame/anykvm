package app

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// Compare against the host's representation of a file created with 0600.
// Windows exposes DOS read-only bits through FileMode, not the file's ACL.
func privateConfigFileMode(t *testing.T) fs.FileMode {
	t.Helper()
	path := filepath.Join(t.TempDir(), "private-mode-reference")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}
