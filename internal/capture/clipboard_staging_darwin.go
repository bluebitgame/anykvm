//go:build darwin

package capture

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/sys/unix"
	"golang.org/x/text/unicode/norm"
)

type deferredClipboardOffer struct {
	mu      sync.Mutex
	ctx     context.Context
	cancel  context.CancelFunc
	files   []ClipboardFile
	handles []*os.File
	root    *os.Root
	receive func(context.Context, int, *os.File) error
	ready   bool
	err     error
	owned   *clipboardOwned
	lock    *os.File
	closed  sync.Once
}

func clipboardTemporaryBase() string {
	return filepath.Join(os.TempDir(), fmt.Sprintf("anykvm-clipboard-%d", os.Getuid()))
}

func newDeferredClipboardOffer(ctx context.Context, files []ClipboardFile,
	receive func(context.Context, int, *os.File) error) (_ *deferredClipboardOffer, roots []string, lock *os.File, err error) {
	if len(files) == 0 || len(files) > 1024 || receive == nil {
		return nil, nil, nil, errors.New("invalid deferred clipboard collection")
	}
	base := clipboardTemporaryBase()
	if err := os.MkdirAll(base, 0700); err != nil {
		return nil, nil, nil, err
	}
	var st unix.Stat_t
	if err := unix.Lstat(base, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR ||
		st.Uid != uint32(os.Getuid()) || st.Mode&0777 != 0700 {
		return nil, nil, nil, errors.New("clipboard temporary base must be a private owned directory")
	}
	guardFD, err := unix.Open(filepath.Join(base, ".guard"), unix.O_CREAT|unix.O_RDWR|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return nil, nil, nil, err
	}
	defer unix.Close(guardFD)
	if err := unix.Flock(guardFD, unix.LOCK_EX); err != nil {
		return nil, nil, nil, err
	}
	defer unix.Flock(guardFD, unix.LOCK_UN)
	cleanClipboardTemporaryFiles(base)
	directory, err := os.MkdirTemp(base, "offer-")
	if err != nil {
		return nil, nil, nil, err
	}
	offer := &deferredClipboardOffer{files: append([]ClipboardFile(nil), files...), receive: receive}
	offer.ctx, offer.cancel = context.WithCancel(ctx)
	defer func() {
		if err != nil {
			offer.dispose()
		}
	}()
	offer.owned, err = openClipboardOwned(directory)
	if err != nil {
		return nil, nil, nil, err
	}
	offer.root = offer.owned.root
	lock, err = offer.root.OpenFile(".lock", os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return nil, nil, nil, err
	}
	offer.lock = lock
	if err = offer.owned.record(".lock"); err != nil {
		return nil, nil, lock, err
	}
	if err = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return nil, nil, lock, err
	}
	seen, tops := make(map[string]bool), make(map[string]bool)
	for _, entry := range files {
		name := entry.Name
		key := strings.ToLower(norm.NFC.String(name))
		if !utf8.ValidString(name) || !filepath.IsLocal(name) || filepath.Clean(name) != name || strings.ContainsAny(name, "\\\x00") ||
			name == "." || strings.Split(name, "/")[0] == ".lock" || seen[key] || entry.Size < -1 {
			return nil, nil, lock, errors.New("invalid deferred clipboard path")
		}
		seen[key] = true
		parent := filepath.Dir(name)
		if entry.Directory {
			parent = name
		}
		// The staging directory is private. File handles are pinned below, and
		// rooted identity checks prevent a replacement from redirecting writes.
		if err = offer.owned.mkdirs(parent); err != nil {
			return nil, nil, lock, err
		}
		var file *os.File
		if !entry.Directory {
			file, err = offer.root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
			if err != nil {
				return nil, nil, lock, err
			}
			if err = offer.owned.record(name); err != nil {
				file.Close()
				return nil, nil, lock, err
			}
		}
		offer.handles = append(offer.handles, file)
		top := strings.Split(name, "/")[0]
		if !tops[top] {
			roots = append(roots, filepath.Join(directory, top))
			tops[top] = true
		}
	}
	if err = offer.owned.save(lock); err != nil {
		return nil, nil, lock, err
	}
	if err = lock.Sync(); err != nil {
		return nil, nil, lock, err
	}
	return offer, roots, lock, nil
}

func (o *deferredClipboardOffer) dispose() {
	o.cancel()
	o.closed.Do(func() {
		o.mu.Lock()
		defer o.mu.Unlock()
		if o.owned != nil {
			o.owned.cleanup()
		}
		for _, file := range o.handles {
			if file != nil {
				file.Close()
			}
		}
		if o.owned != nil {
			o.owned.close()
		}
		if o.lock != nil {
			o.lock.Close()
		}
	})
}

func (o *deferredClipboardOffer) materialize() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.ready || o.err != nil {
		return o.err
	}
	for i, entry := range o.files {
		if err := o.ctx.Err(); err != nil {
			o.err = err
			break
		}
		if entry.Directory {
			continue
		}
		file := o.handles[i]
		info, err := file.Stat()
		pathInfo, pathErr := o.root.Lstat(entry.Name)
		if err != nil || pathErr != nil || !os.SameFile(info, pathInfo) || !info.Mode().IsRegular() {
			o.err = errors.New("clipboard placeholder changed before transfer")
			break
		}
		if err := o.receive(o.ctx, i, file); err != nil {
			o.err = err
			break
		}
		info, err = file.Stat()
		if err != nil || entry.Size >= 0 && info.Size() != entry.Size {
			o.err = errors.New("clipboard transfer returned an incomplete file")
			break
		}
		if err := file.Sync(); err != nil {
			o.err = err
			break
		}
	}
	if o.err == nil {
		o.err = o.ctx.Err()
	}
	if o.err != nil {
		return o.err
	}
	for i := len(o.files) - 1; i >= 0; i-- {
		entry := o.files[i]
		if !entry.Modified.IsZero() {
			_ = os.Chtimes(filepath.Join(o.root.Name(), entry.Name), entry.Modified, entry.Modified)
		}
	}
	o.ready = true
	return nil
}
