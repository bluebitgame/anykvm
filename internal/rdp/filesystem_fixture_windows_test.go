package rdp

import (
	"os"
	"os/exec"
	"testing"

	"golang.org/x/sys/windows"
)

// Junctions exercise real reparse-point rejection without SeCreateSymbolicLinkPrivilege.
func createDirectoryLink(t *testing.T, target, link string) {
	t.Helper()
	if output, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("create directory junction: %v: %s", err, output)
	}
	info, err := os.Lstat(link)
	if err != nil || info.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 {
		t.Fatalf("fixture is not a directory link: %v, %v", info, err)
	}
}

// The peer models RDPEFS handles that allow a rename while the handle is open.
// os.OpenFile omits FILE_SHARE_DELETE on Windows, unlike that wire contract.
func openDrivePeerFile(name string, flag int, mode os.FileMode) (*os.File, error) {
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	access := uint32(windows.GENERIC_READ)
	if flag&os.O_RDWR != 0 {
		access |= windows.GENERIC_WRITE
	}
	creation := uint32(windows.OPEN_EXISTING)
	switch {
	case flag&os.O_CREATE != 0 && flag&os.O_EXCL != 0:
		creation = windows.CREATE_NEW
	case flag&os.O_CREATE != 0 && flag&os.O_TRUNC != 0:
		creation = windows.CREATE_ALWAYS
	case flag&os.O_CREATE != 0:
		creation = windows.OPEN_ALWAYS
	case flag&os.O_TRUNC != 0:
		creation = windows.TRUNCATE_EXISTING
	}
	handle, err := windows.CreateFile(path, access,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, creation, windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: name, Err: err}
	}
	return os.NewFile(uintptr(handle), name), nil
}
