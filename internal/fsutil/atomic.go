// Package fsutil provides crash-safe file writes: write "<path>.tmp", fsync,
// rename, then fsync the directory. After a crash either the old or the new
// version is fully present.
package fsutil

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// TmpSuffix marks files that are still being written. Leftovers indicate an
// interrupted write and can be deleted.
const TmpSuffix = ".tmp"

type AtomicFile struct {
	f    *os.File
	path string
	tmp  string
	done bool
}

// CreateAtomic truncates any leftover "<path>.tmp".
func CreateAtomic(path string, perm os.FileMode) (*AtomicFile, error) {
	tmp := path + TmpSuffix
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm) //nolint:gosec // path comes from server config, not from clients
	if err != nil {
		return nil, err
	}
	return &AtomicFile{f: f, path: path, tmp: tmp}, nil
}

func (a *AtomicFile) Write(p []byte) (int, error) {
	if a.done {
		return 0, os.ErrClosed
	}
	return a.f.Write(p)
}

// Commit removes the temporary file if any step fails.
func (a *AtomicFile) Commit() error {
	if a.done {
		return os.ErrClosed
	}
	a.done = true
	if err := a.f.Sync(); err != nil {
		_ = a.f.Close()
		_ = os.Remove(a.tmp)
		return fmt.Errorf("fsync: %w", err)
	}
	if err := a.f.Close(); err != nil {
		_ = os.Remove(a.tmp)
		return err
	}
	if err := os.Rename(a.tmp, a.path); err != nil {
		_ = os.Remove(a.tmp)
		return err
	}
	return SyncDir(filepath.Dir(a.path))
}

// Abort is a no-op after Commit, so it can always be deferred.
func (a *AtomicFile) Abort() error {
	if a.done {
		return nil
	}
	a.done = true
	return errors.Join(a.f.Close(), os.Remove(a.tmp))
}

func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	a, err := CreateAtomic(path, perm)
	if err != nil {
		return err
	}
	if _, err := a.Write(data); err != nil {
		return errors.Join(err, a.Abort())
	}
	return a.Commit()
}

// SyncDir persists directory entries, e.g. after a rename.
func SyncDir(dir string) error {
	d, err := os.Open(dir) //nolint:gosec // path comes from server config, not from clients
	if err != nil {
		return err
	}
	if err := d.Sync(); err != nil {
		_ = d.Close()
		return fmt.Errorf("fsync dir: %w", err)
	}
	return d.Close()
}
