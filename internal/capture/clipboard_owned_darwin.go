//go:build darwin

package capture

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// Persist identities in the lifetime lock itself. Old/unrecognized crash
// leftovers are preserved: a pathname or a lock alone is not proof of ownership.
type clipboardIdentity struct {
	Device       uint64
	Inode        uint64
	Mode         uint32
	BirthSeconds int64
	BirthNanos   int64
}
type clipboardManifest struct {
	Root    clipboardIdentity
	Entries map[string]clipboardIdentity
}
type clipboardOwned struct {
	base, root *os.Root
	name       string
	manifest   clipboardManifest
	pins       []*os.File
}

func clipboardFileIdentity(info os.FileInfo) clipboardIdentity {
	s := info.Sys().(*syscall.Stat_t)
	return clipboardIdentity{uint64(s.Dev), s.Ino, uint32(s.Mode) & unix.S_IFMT, s.Birthtimespec.Sec, s.Birthtimespec.Nsec}
}

func openClipboardOwned(directory string) (*clipboardOwned, error) {
	base, err := os.OpenRoot(filepath.Dir(directory))
	if err != nil {
		return nil, err
	}
	name := filepath.Base(directory)
	root, err := base.OpenRoot(name)
	if err != nil {
		base.Close()
		return nil, err
	}
	info, err := root.Stat(".")
	if err != nil {
		root.Close()
		base.Close()
		return nil, err
	}
	return &clipboardOwned{base: base, root: root, name: name,
		manifest: clipboardManifest{Root: clipboardFileIdentity(info), Entries: make(map[string]clipboardIdentity)}}, nil
}

func (o *clipboardOwned) record(name string) error {
	if _, ok := o.manifest.Entries[name]; ok {
		return nil
	}
	info, err := o.root.Lstat(name)
	if err != nil {
		return err
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return errors.New("invalid clipboard staging entry")
	}
	// Pin the inode until cleanup; unlink/recreate cannot recycle its identity.
	file, err := o.root.Open(name)
	if err != nil {
		return err
	}
	actual, err := file.Stat()
	if err != nil || !os.SameFile(info, actual) {
		file.Close()
		return errors.New("clipboard entry changed while pinning")
	}
	o.manifest.Entries[name] = clipboardFileIdentity(actual)
	o.pins = append(o.pins, file)
	return nil
}

func (o *clipboardOwned) mkdirs(name string) error {
	if name == "." {
		return nil
	}
	parent := "."
	for _, part := range strings.Split(name, string(filepath.Separator)) {
		parent = filepath.Join(parent, part)
		if _, ok := o.manifest.Entries[parent]; ok {
			continue
		}
		if err := o.root.Mkdir(parent, 0700); err != nil {
			return err
		}
		if err := o.record(parent); err != nil {
			return err
		}
	}
	return nil
}

func (o *clipboardOwned) save(lock *os.File) error {
	if err := o.record(".lock"); err != nil {
		return err
	}
	data, err := json.Marshal(o.manifest)
	if err != nil {
		return err
	}
	if len(data) > 1<<20 {
		return errors.New("clipboard ownership manifest too large")
	}
	n, err := lock.Write(data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}

func (o *clipboardOwned) rootMatches() bool {
	i, err := o.base.Lstat(o.name)
	return err == nil && clipboardFileIdentity(i) == o.manifest.Root
}

// Pin each parent and check every ancestor. Never follow a replaced directory
// or symlink, recurse into unknown children, or follow a Finder move.
func (o *clipboardOwned) parent(name string) (*os.Root, error) {
	if !o.rootMatches() {
		return nil, errors.New("clipboard directory moved or replaced")
	}
	p, err := o.root.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	path := "."
	dir := filepath.Dir(name)
	if dir == "." {
		return p, nil
	}
	for _, part := range strings.Split(dir, string(filepath.Separator)) {
		path = filepath.Join(path, part)
		want, ok := o.manifest.Entries[path]
		info, e := p.Lstat(part)
		if e != nil || !ok || want.Mode != unix.S_IFDIR || clipboardFileIdentity(info) != want {
			p.Close()
			return nil, errors.New("clipboard parent changed")
		}
		next, e := p.OpenRoot(part)
		if e != nil {
			p.Close()
			return nil, e
		}
		info, e = next.Stat(".")
		p.Close()
		if e != nil || clipboardFileIdentity(info) != want {
			next.Close()
			return nil, errors.New("clipboard parent replaced")
		}
		p = next
	}
	return p, nil
}

func (o *clipboardOwned) cleanup() {
	names := make([]string, 0, len(o.manifest.Entries))
	for name := range o.manifest.Entries {
		if name != ".lock" {
			names = append(names, name)
		}
	}
	sort.Slice(names, func(i, j int) bool { return strings.Count(names[i], "/") > strings.Count(names[j], "/") })
	// Keep the lock linked until all other owned entries have been considered.
	names = append(names, ".lock")
	for _, name := range names {
		want, ok := o.manifest.Entries[name]
		if !ok || !filepath.IsLocal(name) || filepath.Clean(name) != name || name == "." {
			continue
		}
		p, err := o.parent(name)
		if err != nil {
			continue
		}
		info, err := p.Lstat(filepath.Base(name))
		if err == nil && clipboardFileIdentity(info) == want && o.rootMatches() {
			// Remove is nonrecursive; an unrelated child prevents directory deletion.
			_ = p.Remove(filepath.Base(name))
		}
		p.Close()
	}
	if o.rootMatches() {
		_ = o.base.Remove(o.name)
	}
}

func (o *clipboardOwned) close() {
	for _, file := range o.pins {
		file.Close()
	}
	o.root.Close()
	o.base.Close()
}

func cleanClipboardTemporaryFiles(base string) {
	entries, _ := os.ReadDir(base)
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "offer-") {
			continue
		}
		o, err := openClipboardOwned(filepath.Join(base, entry.Name()))
		if err != nil {
			continue
		}
		func() {
			defer o.close()
			info, err := o.root.Lstat(".lock")
			if err != nil || !info.Mode().IsRegular() {
				return
			}
			lock, err := o.root.OpenFile(".lock", os.O_RDWR, 0)
			if err != nil {
				return
			}
			defer lock.Close()
			actual, err := lock.Stat()
			if err != nil || !os.SameFile(info, actual) || actual.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) || unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
				return
			}
			var manifest clipboardManifest
			if json.NewDecoder(io.LimitReader(lock, 1<<20)).Decode(&manifest) != nil || manifest.Root != o.manifest.Root || manifest.Entries[".lock"] != clipboardFileIdentity(actual) {
				return
			}
			o.manifest = manifest
			o.cleanup()
		}()
	}
}
