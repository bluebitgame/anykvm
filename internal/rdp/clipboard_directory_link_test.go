package rdp

import (
	"os"
	"path/filepath"
	"testing"
)

func TestClipboardRejectsNestedDirectoryLinks(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "private.txt"), []byte("outside selection"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "linked")
	createDirectoryLink(t, outside, link)
	for _, selection := range []string{link, root} {
		files, err := snapshotClipboardFiles([]string{selection})
		if err == nil {
			files.close()
			t.Fatalf("clipboard accepted directory link in %q", selection)
		}
	}
}
