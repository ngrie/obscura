// Package catalog keeps the media catalog decrypted in memory and persists it
// as a single encrypted blob (catalog.enc) after every change.
//
// On disk, the data directory holds:
//
//	catalog.enc       current generation
//	catalog.enc.bak   previous generation
//	catalog.enc.tmp   a generation being written (only during a save)
//	media/<id>.venc   media file of item <id>
//	thumbs/<id>.tenc  thumbnail of item <id>
//	orphans/          media and thumbnails without a catalog entry
package catalog

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/ngrie/obscura/internal/cryptoio"
	"github.com/ngrie/obscura/internal/fsutil"
)

const (
	FileName     = "catalog.enc"
	BackupSuffix = ".bak"
	// CorruptSuffix names a catalog.enc that failed authentication while the
	// backup was readable. It is kept for inspection and never deleted.
	CorruptSuffix = ".corrupt"

	MediaDir   = "media"
	ThumbsDir  = "thumbs"
	OrphansDir = "orphans"
	MediaExt   = ".venc"
	ThumbExt   = ".tenc"
)

const (
	filePerm = 0o600
	dirPerm  = 0o700
)

var (
	ErrNotFound = errors.New("catalog: item not found")
	ErrExists   = errors.New("catalog: item already exists")
	ErrInvalid  = errors.New("catalog: invalid input")
	ErrClosed   = errors.New("catalog: closed")

	// ErrNoCatalog means no catalog generation exists at all. It wraps
	// fs.ErrNotExist.
	ErrNoCatalog     = fmt.Errorf("catalog: no catalog found: %w", fs.ErrNotExist)
	ErrCatalogExists = errors.New("catalog: catalog already exists")
	// ErrUnreadable means catalog files exist but none of them can be
	// decrypted with the given DEK: either the key is wrong or every
	// generation is damaged.
	ErrUnreadable = errors.New("catalog: no readable catalog generation (wrong key or corrupted)")
	// ErrInvalidData means a catalog decrypted fine but its content is not
	// understood, e.g. a newer schema version. There is no fallback to the
	// backup in that case: the file is authentic, so it is not corrupted.
	ErrInvalidData = errors.New("catalog: invalid catalog data")
)

// testHookStage, if set, is called after each step of a save. Tests panic in
// it to simulate a crash at that point.
var testHookStage func(stage string)

func stage(name string) {
	if testHookStage != nil {
		testHookStage(name)
	}
}

// Store is safe for concurrent use. Reads see an immutable snapshot of the
// item map; every write builds a modified copy, persists it and only then
// swaps it in. A failed write therefore leaves memory as it was.
type Store struct {
	dir       string
	recovered bool

	// writeMu serializes all writes and guards the fields below it.
	writeMu sync.Mutex
	dek     []byte
	// lastSealed is the ciphertext currently in catalog.enc as far as this
	// store knows. It becomes catalog.enc.bak on the next save; nil if there
	// is no authentic main file to rotate.
	lastSealed  []byte
	mainCorrupt bool

	// mu guards items and closed. items is never modified in place.
	mu     sync.RWMutex
	items  map[string]Item
	closed bool
}

// Create initializes an empty catalog for a fresh vault, including the media
// and thumbnail directories. It refuses to overwrite an existing catalog.
func Create(dir string, dek []byte) (*Store, error) {
	if len(dek) != cryptoio.KeySize {
		return nil, cryptoio.ErrKey
	}
	for _, name := range []string{FileName, FileName + BackupSuffix} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			return nil, ErrCatalogExists
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	for _, sub := range []string{MediaDir, ThumbsDir} {
		if err := os.MkdirAll(filepath.Join(dir, sub), dirPerm); err != nil {
			return nil, err
		}
	}
	s := &Store{dir: dir, dek: clone(dek), items: map[string]Item{}}
	if err := s.persist(s.items); err != nil {
		cryptoio.Wipe(s.dek)
		return nil, err
	}
	return s, nil
}

// Open decrypts the catalog in dir with dek.
//
// AES-GCM cannot tell a wrong key from damaged data. catalog.enc only counts
// as corrupted if catalog.enc.bak authenticates under the same DEK, which
// proves the key right; otherwise Open fails with ErrUnreadable and touches
// nothing.
//
// A complete catalog.enc.tmp without a catalog.enc is a save interrupted
// right before its final rename, which Open finishes.
func Open(dir string, dek []byte) (*Store, error) {
	if len(dek) != cryptoio.KeySize {
		return nil, cryptoio.ErrKey
	}
	s := &Store{dir: dir, dek: clone(dek)}
	if err := s.open(); err != nil {
		cryptoio.Wipe(s.dek)
		return nil, err
	}
	return s, nil
}

func (s *Store) open() error {
	mainErr := s.load(s.mainPath())
	switch {
	case mainErr == nil:
		return nil
	case errors.Is(mainErr, fs.ErrNotExist):
		if err := s.openPending(); err == nil {
			return nil
		} else if !errors.Is(err, fs.ErrNotExist) && !isUndecryptable(err) {
			return err
		}
	case !isUndecryptable(mainErr):
		return mainErr
	default:
		s.mainCorrupt = true
	}

	bakErr := s.load(s.backupPath())
	switch {
	case bakErr == nil:
		s.recovered = true
		return nil
	case errors.Is(bakErr, fs.ErrNotExist) && errors.Is(mainErr, fs.ErrNotExist):
		return ErrNoCatalog
	case errors.Is(bakErr, fs.ErrNotExist) || isUndecryptable(bakErr):
		// Not wrapped: callers must not mistake this for fs.ErrNotExist.
		return fmt.Errorf("%w: %s: %s; %s: %s", ErrUnreadable, FileName, mainErr.Error(), FileName+BackupSuffix, bakErr.Error())
	default:
		return bakErr
	}
}

func (s *Store) openPending() error {
	if err := s.load(s.tmpPath()); err != nil {
		return err
	}
	if err := os.Rename(s.tmpPath(), s.mainPath()); err != nil {
		return err
	}
	return fsutil.SyncDir(s.dir)
}

func (s *Store) load(path string) error {
	sealed, err := os.ReadFile(path) //nolint:gosec // path is built from the configured data dir
	if err != nil {
		return err
	}
	plain, err := cryptoio.OpenCatalog(s.dek, sealed)
	if err != nil {
		return err
	}
	defer cryptoio.Wipe(plain)
	items, err := decode(plain)
	if err != nil {
		return err
	}
	s.items = items
	s.lastSealed = sealed
	return nil
}

func isUndecryptable(err error) bool {
	return errors.Is(err, cryptoio.ErrAuth) || errors.Is(err, cryptoio.ErrFormat)
}

func (s *Store) Recovered() bool { return s.recovered }

func (s *Store) Dir() string { return s.dir }

func (s *Store) MediaPath(id string) string {
	return filepath.Join(s.dir, MediaDir, id+MediaExt)
}

func (s *Store) ThumbPath(id string) string {
	return filepath.Join(s.dir, ThumbsDir, id+ThumbExt)
}

func (s *Store) mainPath() string   { return filepath.Join(s.dir, FileName) }
func (s *Store) backupPath() string { return s.mainPath() + BackupSuffix }
func (s *Store) tmpPath() string    { return s.mainPath() + fsutil.TmpSuffix }

func (s *Store) List() ([]Item, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return nil, ErrClosed
	}
	out := make([]Item, 0, len(s.items))
	for _, it := range s.items {
		out = append(out, cloneItem(it))
	}
	slices.SortFunc(out, func(a, b Item) int {
		if c := b.CreatedAt.Compare(a.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out, nil
}

func (s *Store) Get(id string) (Item, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return Item{}, ErrClosed
	}
	it, ok := s.items[id]
	if !ok {
		return Item{}, ErrNotFound
	}
	return cloneItem(it), nil
}

func (s *Store) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.items)
}

// Add validates and normalizes it (trimmed title and tags, CreatedAt set to
// now if zero) and returns the stored copy. The media and thumbnail files
// should already be in place, so that a persisted entry never points to
// missing files.
func (s *Store) Add(it Item) (Item, error) {
	it, err := newItem(it, time.Now())
	if err != nil {
		return Item{}, err
	}
	err = s.mutate(func(items map[string]Item) error {
		if _, ok := items[it.ID]; ok {
			return ErrExists
		}
		items[it.ID] = it
		return nil
	})
	if err != nil {
		return Item{}, err
	}
	return cloneItem(it), nil
}

// Patch describes a metadata change. Nil fields stay unchanged; a non-nil
// empty Tags map removes all tags.
type Patch struct {
	Title *string
	Tags  map[string][]string
}

func (s *Store) Update(id string, p Patch) (Item, error) {
	var title string
	var tags map[string][]string
	var err error
	if p.Title != nil {
		if title, err = NormalizeTitle(*p.Title); err != nil {
			return Item{}, err
		}
	}
	if p.Tags != nil {
		if tags, err = NormalizeTags(p.Tags); err != nil {
			return Item{}, err
		}
	}
	var updated Item
	err = s.mutate(func(items map[string]Item) error {
		it, ok := items[id]
		if !ok {
			return ErrNotFound
		}
		// The old item shares its tag map with the current snapshot, so it
		// must be replaced, never modified.
		it = cloneItem(it)
		if p.Title != nil {
			it.Title = title
		}
		if p.Tags != nil {
			it.Tags = tags
		}
		items[id] = it
		updated = it
		return nil
	})
	if err != nil {
		return Item{}, err
	}
	return cloneItem(updated), nil
}

// Delete removes the entry and returns the files the caller should delete
// afterwards. Files left behind (e.g. after a crash) are moved to OrphansDir
// by Cleanup on the next unlock.
func (s *Store) Delete(id string) ([]string, error) {
	err := s.mutate(func(items map[string]Item) error {
		if _, ok := items[id]; !ok {
			return ErrNotFound
		}
		delete(items, id)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return []string{s.MediaPath(id), s.ThumbPath(id)}, nil
}

// Close drops the decrypted catalog and wipes the DEK copy (best effort: Go
// cannot erase strings or copies made by the runtime). It waits for a running
// save to finish. Further calls return ErrClosed.
func (s *Store) Close() {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items = nil
	s.closed = true
	cryptoio.Wipe(s.dek)
	s.dek = nil
	s.lastSealed = nil
}

func (s *Store) mutate(fn func(items map[string]Item) error) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.RLock()
	cur, closed := s.items, s.closed
	s.mu.RUnlock()
	if closed {
		return ErrClosed
	}
	next := maps.Clone(cur)
	if err := fn(next); err != nil {
		return err
	}
	if err := s.persist(next); err != nil {
		return err
	}
	s.mu.Lock()
	s.items = next
	s.mu.Unlock()
	return nil
}

func (s *Store) persist(items map[string]Item) error {
	plain, err := encode(items)
	if err != nil {
		return err
	}
	defer cryptoio.Wipe(plain)
	sealed, err := cryptoio.SealCatalog(s.dek, plain)
	if err != nil {
		return err
	}
	return s.writeGeneration(sealed)
}

// writeGeneration replaces catalog.enc with sealed. The backup is written as a
// copy instead of renaming catalog.enc, so a crash at any point leaves the old
// or the new generation in catalog.enc, plus a valid backup.
//
// If the final directory sync fails, the new file is already visible although
// the save is reported as failed; the next save rewrites it from memory.
func (s *Store) writeGeneration(sealed []byte) error {
	if err := writeSynced(s.tmpPath(), sealed); err != nil {
		return err
	}
	stage("tmp")
	if err := s.backup(); err != nil {
		_ = os.Remove(s.tmpPath())
		return err
	}
	stage("backup")
	if err := os.Rename(s.tmpPath(), s.mainPath()); err != nil {
		_ = os.Remove(s.tmpPath())
		return err
	}
	s.lastSealed = sealed
	stage("rename")
	return fsutil.SyncDir(s.dir)
}

func (s *Store) backup() error {
	if s.mainCorrupt {
		err := os.Rename(s.mainPath(), s.mainPath()+CorruptSuffix)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		s.mainCorrupt = false
		// catalog.enc.bak already holds the generation that was loaded.
		return nil
	}
	if s.lastSealed == nil {
		return nil
	}
	return fsutil.WriteFileAtomic(s.backupPath(), s.lastSealed, filePerm)
}

func writeSynced(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, filePerm) //nolint:gosec // path is built from the configured data dir
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}

func clone(b []byte) []byte { return append([]byte(nil), b...) }
