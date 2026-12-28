package catalog

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ngrie/obscura/internal/fsutil"
)

// cleanupFixture creates known, orphaned, temporary and unrelated files.
// It returns the paths that must be removed, those that must move to
// OrphansDir and those that must stay in place.
func cleanupFixture(t *testing.T, s *Store) (removed, moved, kept []string) {
	t.Helper()
	dir := s.Dir()
	orphan := idFor(99)
	add := func(list *[]string, path string) {
		writeFile(t, path, []byte("x"))
		*list = append(*list, path)
	}

	add(&kept, s.MediaPath(idFor(1)))
	add(&kept, s.ThumbPath(idFor(1)))

	add(&moved, s.MediaPath(orphan))
	add(&moved, s.ThumbPath(orphan))
	add(&removed, s.MediaPath(idFor(1))+fsutil.TmpSuffix)
	add(&removed, s.ThumbPath(idFor(98))+fsutil.TmpSuffix)
	add(&removed, filepath.Join(dir, FileName+fsutil.TmpSuffix))
	add(&removed, filepath.Join(dir, FileName+BackupSuffix+fsutil.TmpSuffix))

	for _, name := range []string{
		"README",
		"notes.venc",
		strings.ToUpper(idFor(0xabc)) + MediaExt, // distinct file even on case-insensitive file systems
		orphan + ThumbExt,                        // wrong directory
		orphan + MediaExt + ".bak",
		orphan + MediaExt + fsutil.TmpSuffix + ".old",
		"x" + orphan + MediaExt,
		"foo.tmp",
	} {
		add(&kept, filepath.Join(dir, MediaDir, name))
	}
	add(&kept, filepath.Join(dir, "other.tmp"))
	add(&kept, filepath.Join(dir, "auth.json"))
	add(&kept, filepath.Join(dir, FileName+CorruptSuffix))
	add(&kept, filepath.Join(dir, "tmp", orphan+MediaExt+fsutil.TmpSuffix))
	add(&kept, filepath.Join(dir, MediaDir, "sub", orphan+MediaExt))

	// A directory and a symlink with orphan names are not regular files.
	if err := os.Mkdir(s.MediaPath(idFor(97)), 0o700); err != nil {
		t.Fatal(err)
	}
	kept = append(kept, s.MediaPath(idFor(97)))
	target := filepath.Join(dir, "target")
	add(&kept, target)
	link := s.ThumbPath(idFor(96))
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	kept = append(kept, link)
	return removed, moved, kept
}

func TestCleanup(t *testing.T) {
	s, dir := newStore(t)
	mustAdd(t, s, testItem(1))
	removed, moved, kept := cleanupFixture(t, s)

	st, err := s.Cleanup()
	if err != nil {
		t.Fatal(err)
	}
	if st != (CleanupStats{Orphans: 2, TempFiles: 4}) {
		t.Fatalf("stats = %+v", st)
	}
	for _, p := range removed {
		if exists(p) {
			t.Errorf("not removed: %s", p)
		}
	}
	for _, p := range moved {
		if exists(p) || !exists(filepath.Join(dir, OrphansDir, filepath.Base(p))) {
			t.Errorf("not moved: %s", p)
		}
	}
	for _, p := range kept {
		if !exists(p) {
			t.Errorf("removed: %s", p)
		}
	}
	wantIDs(t, s, 1)

	st, err = s.Cleanup()
	if err != nil || st != (CleanupStats{}) {
		t.Fatalf("second Cleanup = %+v, %v", st, err)
	}
}

func TestCleanupKeepsOrphansAfterRecovery(t *testing.T) {
	s, dir := newStore(t)
	mustAdd(t, s, testItem(1), testItem(2))
	flipByte(t, filepath.Join(dir, FileName), -1)
	r := mustOpen(t, dir, testKey(1))
	if !r.Recovered() {
		t.Fatal("not recovered")
	}
	// Files of item 2, which only the damaged generation knew about.
	writeFile(t, r.MediaPath(idFor(2)), []byte("x"))
	writeFile(t, r.ThumbPath(idFor(2)), []byte("x"))
	tmp := r.MediaPath(idFor(3)) + fsutil.TmpSuffix
	writeFile(t, tmp, []byte("x"))

	st, err := r.Cleanup()
	if err != nil {
		t.Fatal(err)
	}
	if st != (CleanupStats{Orphans: 2, TempFiles: 1}) {
		t.Fatalf("stats = %+v", st)
	}
	if exists(tmp) {
		t.Error("temporary file not removed")
	}

	// A save makes the catalog intact again, so the next open is no recovery.
	mustAdd(t, r, testItem(4))
	r.Close()
	again := mustOpen(t, dir, testKey(1))
	if again.Recovered() {
		t.Fatal("still recovered")
	}
	if _, err := again.Cleanup(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{idFor(2) + MediaExt, idFor(2) + ThumbExt} {
		if got := readFile(t, filepath.Join(dir, OrphansDir, name)); string(got) != "x" {
			t.Errorf("%s = %q", name, got)
		}
	}
}

func TestCleanupKeepsNewerMediaAfterCatalogRestore(t *testing.T) {
	s, dir := newStore(t)
	mustAdd(t, s, testItem(1))
	old := readFile(t, filepath.Join(dir, FileName))
	mustAdd(t, s, testItem(2), testItem(3))
	for n := 1; n <= 3; n++ {
		writeFile(t, s.MediaPath(idFor(n)), []byte("x"))
	}
	s.Close()
	writeFile(t, filepath.Join(dir, FileName), old)

	r := mustOpen(t, dir, testKey(1))
	if r.Recovered() {
		t.Fatal("unexpected recovery")
	}
	if st, err := r.Cleanup(); err != nil || st != (CleanupStats{Orphans: 2}) {
		t.Fatalf("Cleanup = %+v, %v", st, err)
	}
	if !exists(r.MediaPath(idFor(1))) {
		t.Error("known file moved")
	}
	for n := 2; n <= 3; n++ {
		if !exists(filepath.Join(dir, OrphansDir, idFor(n)+MediaExt)) {
			t.Errorf("media file of item %d lost", n)
		}
	}
}

func TestCleanupMissingAndUnreadableDirs(t *testing.T) {
	s, dir := newStore(t)
	for _, sub := range []string{MediaDir, ThumbsDir} {
		if err := os.Remove(filepath.Join(dir, sub)); err != nil {
			t.Fatal(err)
		}
	}
	if st, err := s.Cleanup(); err != nil || st != (CleanupStats{}) {
		t.Fatalf("Cleanup without dirs = %+v, %v", st, err)
	}

	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	writeFile(t, s.MediaPath(idFor(5)), []byte("x"))
	writeFile(t, s.ThumbPath(idFor(5)), []byte("x"))
	thumbs := filepath.Join(dir, ThumbsDir)
	if err := os.Chmod(thumbs, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(thumbs, 0o700) })
	st, err := s.Cleanup()
	if err == nil {
		t.Fatal("Cleanup ignored a failed removal")
	}
	// Errors do not stop the cleanup of other files.
	if st.Orphans != 1 || exists(s.MediaPath(idFor(5))) {
		t.Fatalf("stats = %+v", st)
	}

	if err := os.Chmod(thumbs, 0o000); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Cleanup(); err == nil {
		t.Fatal("Cleanup ignored an unreadable directory")
	}
}

func TestCleanupNeverTouchesUnexpectedNames(t *testing.T) {
	s, dir := newStore(t)
	names := []string{
		".venc", "-.venc", idFor(1)[:35] + MediaExt, idFor(1) + "x" + MediaExt,
		idFor(1) + ".VENC", idFor(1) + ".venc.TMP",
	}
	var paths []string
	for _, n := range names {
		p := filepath.Join(dir, MediaDir, n)
		writeFile(t, p, nil)
		paths = append(paths, p)
	}
	if _, err := s.Cleanup(); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(filepath.Join(dir, MediaDir))
	var left []string
	for _, e := range entries {
		left = append(left, filepath.Join(dir, MediaDir, e.Name()))
	}
	slices.Sort(paths)
	if !slices.Equal(left, paths) {
		t.Fatalf("left %v, want %v", left, paths)
	}
}
