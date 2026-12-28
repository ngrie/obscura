package catalog

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/ngrie/obscura/internal/fsutil"
)

type CleanupStats struct {
	Orphans   int // media and thumbnail files without catalog entry
	TempFiles int
}

// Cleanup removes leftover temporary files and moves media and thumbnail files
// without a catalog entry to OrphansDir. Files with names this package does not
// produce are left alone.
//
// Orphans are never deleted: after a recovery from catalog.enc.bak or a restore
// of an older catalog, they may be the only copy of a media file.
//
// It must run before any upload job starts: files of a job in progress would
// look like orphans.
func (s *Store) Cleanup() (CleanupStats, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.RLock()
	items, closed := s.items, s.closed
	s.mu.RUnlock()
	if closed {
		return CleanupStats{}, ErrClosed
	}

	var st CleanupStats
	var errs []error
	remove := func(path string, counter *int) {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
			return
		}
		*counter++
	}
	orphansDir := filepath.Join(s.dir, OrphansDir)
	setAside := func(path string) {
		if err := os.MkdirAll(orphansDir, dirPerm); err != nil {
			errs = append(errs, err)
			return
		}
		if err := os.Rename(path, filepath.Join(orphansDir, filepath.Base(path))); err != nil {
			errs = append(errs, err)
			return
		}
		st.Orphans++
	}

	for _, name := range []string{FileName + fsutil.TmpSuffix, FileName + BackupSuffix + fsutil.TmpSuffix} {
		path := filepath.Join(s.dir, name)
		if fi, err := os.Lstat(path); err == nil && fi.Mode().IsRegular() {
			remove(path, &st.TempFiles)
		}
	}

	for _, d := range []struct{ sub, ext string }{{MediaDir, MediaExt}, {ThumbsDir, ThumbExt}} {
		dir := filepath.Join(s.dir, d.sub)
		entries, err := os.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, e := range entries {
			if !e.Type().IsRegular() {
				continue
			}
			name := e.Name()
			path := filepath.Join(dir, name)
			if id, ok := strings.CutSuffix(name, d.ext+fsutil.TmpSuffix); ok && ValidID(id) {
				remove(path, &st.TempFiles)
				continue
			}
			id, ok := strings.CutSuffix(name, d.ext)
			if !ok || !ValidID(id) {
				continue
			}
			if _, known := items[id]; known {
				continue
			}
			setAside(path)
		}
	}
	return st, errors.Join(errs...)
}
