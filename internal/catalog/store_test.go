package catalog

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ngrie/obscura/internal/cryptoio"
	"github.com/ngrie/obscura/internal/fsutil"
)

func TestPersistenceRoundtrip(t *testing.T) {
	s, dir := newStore(t)
	main := filepath.Join(dir, FileName)
	bak := main + BackupSuffix

	for _, sub := range []string{MediaDir, ThumbsDir} {
		if fi, err := os.Stat(filepath.Join(dir, sub)); err != nil || !fi.IsDir() {
			t.Fatalf("%s not created: %v", sub, err)
		}
	}
	if exists(bak) {
		t.Fatal("fresh catalog has a backup")
	}
	if got := openFile(t, main, testKey(1)); len(got) != 0 {
		t.Fatalf("fresh catalog has %d items", len(got))
	}

	mustAdd(t, s, testItem(1))
	if got := openFile(t, bak, testKey(1)); len(got) != 0 {
		t.Fatal("backup is not the previous generation")
	}
	mustAdd(t, s, testItem(2))
	if _, ok := openFile(t, bak, testKey(1))[idFor(1)]; !ok {
		t.Fatal("backup is not the previous generation")
	}
	title := "renamed"
	if _, err := s.Update(idFor(1), Patch{Title: &title, Tags: map[string][]string{}}); err != nil {
		t.Fatal(err)
	}
	mustAdd(t, s, testItem(3))
	if _, err := s.Delete(idFor(3)); err != nil {
		t.Fatal(err)
	}
	if exists(main + fsutil.TmpSuffix) {
		t.Fatal("tmp file left behind")
	}

	want, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	r := mustOpen(t, dir, testKey(1))
	if r.Recovered() {
		t.Fatal("unexpected recovery")
	}
	got, err := r.List()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("reopened catalog differs:\n got %+v\nwant %+v", got, want)
	}
	if got[0].Title != "item" || got[1].Title != "renamed" || len(got[1].Tags) != 0 {
		t.Fatalf("unexpected content: %+v", got)
	}
	if fi, _ := os.Stat(main); fi.Mode().Perm() != filePerm {
		t.Errorf("catalog mode %v", fi.Mode().Perm())
	}
}

func TestFreshNonceOnEverySave(t *testing.T) {
	s, dir := newStore(t)
	main := filepath.Join(dir, FileName)
	mustAdd(t, s, testItem(1))
	first := readFile(t, main)
	title := "item" // unchanged content
	if _, err := s.Update(idFor(1), Patch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	second := readFile(t, main)
	if bytes.Equal(first[5:17], second[5:17]) {
		t.Fatal("nonce reused")
	}
}

func TestCreateAndOpenErrors(t *testing.T) {
	if _, err := Create(t.TempDir(), make([]byte, 16)); !errors.Is(err, cryptoio.ErrKey) {
		t.Errorf("Create with short key: %v", err)
	}
	if _, err := Open(t.TempDir(), nil); !errors.Is(err, cryptoio.ErrKey) {
		t.Errorf("Open with nil key: %v", err)
	}

	_, dir := newStore(t)
	if _, err := Create(dir, testKey(1)); !errors.Is(err, ErrCatalogExists) {
		t.Errorf("Create over existing catalog: %v", err)
	}
	if err := os.Rename(filepath.Join(dir, FileName), filepath.Join(dir, FileName+BackupSuffix)); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(dir, testKey(1)); !errors.Is(err, ErrCatalogExists) {
		t.Errorf("Create over existing backup: %v", err)
	}

	empty := t.TempDir()
	_, err := Open(empty, testKey(1))
	if !errors.Is(err, ErrNoCatalog) || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Open without catalog: %v", err)
	}
	if entries, _ := os.ReadDir(empty); len(entries) != 0 {
		t.Error("Open created files")
	}

	notDir := filepath.Join(t.TempDir(), "f")
	writeFile(t, notDir, nil)
	if _, err := Create(notDir, testKey(1)); err == nil {
		t.Error("Create below a regular file succeeded")
	}
	if _, err := Open(notDir, testKey(1)); err == nil || errors.Is(err, ErrNoCatalog) {
		t.Errorf("Open below a regular file: %v", err)
	}
}

func TestOpenUnreadableMainIsNotCorruption(t *testing.T) {
	// A main file that cannot be read for reasons other than failed
	// authentication must not trigger the backup fallback.
	_, dir := newStore(t)
	main := filepath.Join(dir, FileName)
	if err := os.Remove(main); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(main, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, main+BackupSuffix, sealItems(t, testKey(1)))
	if _, err := Open(dir, testKey(1)); err == nil || errors.Is(err, ErrUnreadable) {
		t.Fatalf("Open = %v, want read error", err)
	}
}

func TestWrongDEK(t *testing.T) {
	s, dir := newStore(t)
	mustAdd(t, s, testItem(1), testItem(2))
	snapshot := dirSnapshot(t, dir)

	_, err := Open(dir, testKey(2))
	if !errors.Is(err, ErrUnreadable) {
		t.Fatalf("Open with wrong DEK: %v", err)
	}
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrNoCatalog) {
		t.Fatal("wrong DEK reported as missing catalog")
	}
	if !reflect.DeepEqual(dirSnapshot(t, dir), snapshot) {
		t.Fatal("Open with wrong DEK modified files")
	}

	// Only one generation, wrong key: still unreadable, never "no catalog".
	dir2 := t.TempDir()
	writeFile(t, filepath.Join(dir2, FileName), sealItems(t, testKey(1), testItem(1)))
	if _, err := Open(dir2, testKey(2)); !errors.Is(err, ErrUnreadable) || errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Open single generation with wrong DEK: %v", err)
	}
}

func dirSnapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		out[path] = string(readFile(t, path))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRecoverFromBackup(t *testing.T) {
	damage := map[string]func(t *testing.T, path string){
		"flipped tag":  func(t *testing.T, p string) { flipByte(t, p, -1) },
		"flipped body": func(t *testing.T, p string) { flipByte(t, p, 20) },
		"bad magic":    func(t *testing.T, p string) { flipByte(t, p, 0) },
		"truncated":    func(t *testing.T, p string) { writeFile(t, p, readFile(t, p)[:10]) },
		"empty":        func(t *testing.T, p string) { writeFile(t, p, nil) },
	}
	for name, fn := range damage {
		t.Run(name, func(t *testing.T) {
			s, dir := newStore(t)
			mustAdd(t, s, testItem(1), testItem(2))
			s.Close()
			main := filepath.Join(dir, FileName)
			fn(t, main)
			corrupt := readFile(t, main)
			goodBak := readFile(t, main+BackupSuffix)

			r := mustOpen(t, dir, testKey(1))
			if !r.Recovered() {
				t.Fatal("Recovered() = false")
			}
			wantIDs(t, r, 1)
			if !bytes.Equal(readFile(t, main), corrupt) {
				t.Fatal("Open modified the corrupted file")
			}

			// The first save must not rotate the corrupted file over the good
			// backup; it is moved aside instead.
			mustAdd(t, r, testItem(3))
			if !bytes.Equal(readFile(t, main+CorruptSuffix), corrupt) {
				t.Fatal("corrupted file not preserved")
			}
			if !bytes.Equal(readFile(t, main+BackupSuffix), goodBak) {
				t.Fatal("backup was replaced")
			}
			mustAdd(t, r, testItem(4))
			if _, ok := openFile(t, main+BackupSuffix, testKey(1))[idFor(3)]; !ok {
				t.Fatal("normal rotation did not resume")
			}
			if !bytes.Equal(readFile(t, main+CorruptSuffix), corrupt) {
				t.Fatal("corrupted file touched again")
			}

			again := mustOpen(t, dir, testKey(1))
			if again.Recovered() {
				t.Fatal("still recovering after a successful save")
			}
			wantIDs(t, again, 1, 3, 4)
		})
	}
}

func TestRecoverMainMissing(t *testing.T) {
	s, dir := newStore(t)
	mustAdd(t, s, testItem(1), testItem(2))
	main := filepath.Join(dir, FileName)
	if err := os.Remove(main); err != nil {
		t.Fatal(err)
	}
	r := mustOpen(t, dir, testKey(1))
	if !r.Recovered() {
		t.Fatal("Recovered() = false")
	}
	wantIDs(t, r, 1)
	mustAdd(t, r, testItem(3))
	if exists(main + CorruptSuffix) {
		t.Fatal("missing file treated as corrupted")
	}
	wantIDs(t, mustOpen(t, dir, testKey(1)), 1, 3)
}

func TestRecoverCorruptedMainAfterItVanished(t *testing.T) {
	s, dir := newStore(t)
	mustAdd(t, s, testItem(1), testItem(2))
	main := filepath.Join(dir, FileName)
	flipByte(t, main, -1)
	r := mustOpen(t, dir, testKey(1))
	if err := os.Remove(main); err != nil {
		t.Fatal(err)
	}
	mustAdd(t, r, testItem(3))
	wantIDs(t, mustOpen(t, dir, testKey(1)), 1, 3)
}

func TestAllGenerationsUnreadable(t *testing.T) {
	cases := map[string]func(t *testing.T, main string){
		"both corrupted": func(t *testing.T, main string) {
			flipByte(t, main, -1)
			flipByte(t, main+BackupSuffix, -1)
		},
		"corrupted without backup": func(t *testing.T, main string) {
			flipByte(t, main, -1)
			if err := os.Remove(main + BackupSuffix); err != nil {
				t.Fatal(err)
			}
		},
		"missing with corrupted backup": func(t *testing.T, main string) {
			if err := os.Remove(main); err != nil {
				t.Fatal(err)
			}
			flipByte(t, main+BackupSuffix, -1)
		},
	}
	for name, fn := range cases {
		t.Run(name, func(t *testing.T) {
			s, dir := newStore(t)
			mustAdd(t, s, testItem(1), testItem(2))
			fn(t, filepath.Join(dir, FileName))
			_, err := Open(dir, testKey(1))
			if !errors.Is(err, ErrUnreadable) || errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("Open = %v", err)
			}
		})
	}
}

func TestOpenBackupReadError(t *testing.T) {
	_, dir := newStore(t)
	main := filepath.Join(dir, FileName)
	flipByte(t, main, -1)
	if err := os.Mkdir(main+BackupSuffix, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir, testKey(1)); err == nil || errors.Is(err, ErrUnreadable) {
		t.Fatalf("Open = %v, want read error", err)
	}
}

func TestOpenAuthenticInvalidData(t *testing.T) {
	// Authentic but undecodable content (e.g. a newer schema) is not
	// corruption and must not fall back to the backup.
	_, dir := newStore(t)
	main := filepath.Join(dir, FileName)
	sealed, err := cryptoio.SealCatalog(testKey(1), []byte(`{"version":2,"items":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, main+BackupSuffix, sealItems(t, testKey(1)))
	writeFile(t, main, sealed)
	if _, err := Open(dir, testKey(1)); !errors.Is(err, ErrInvalidData) {
		t.Fatalf("Open = %v", err)
	}
}

func TestPendingGenerationIsCompleted(t *testing.T) {
	// Crash after writing catalog.enc.tmp while catalog.enc is missing (e.g.
	// the very first save of a vault): the complete tmp file is the newest
	// generation and is promoted.
	dir := t.TempDir()
	main := filepath.Join(dir, FileName)
	writeFile(t, main+BackupSuffix, sealItems(t, testKey(1), testItem(1)))
	writeFile(t, main+fsutil.TmpSuffix, sealItems(t, testKey(1), testItem(1), testItem(2)))

	r := mustOpen(t, dir, testKey(1))
	if r.Recovered() {
		t.Fatal("completed save reported as recovery")
	}
	wantIDs(t, r, 1, 2)
	if exists(main+fsutil.TmpSuffix) || !exists(main) {
		t.Fatal("tmp file not promoted")
	}
}

func TestIncompletePendingGenerationIgnored(t *testing.T) {
	dir := t.TempDir()
	main := filepath.Join(dir, FileName)
	writeFile(t, main+BackupSuffix, sealItems(t, testKey(1), testItem(1)))
	partial := sealItems(t, testKey(1), testItem(1), testItem(2))
	writeFile(t, main+fsutil.TmpSuffix, partial[:len(partial)/2])

	r := mustOpen(t, dir, testKey(1))
	if !r.Recovered() {
		t.Fatal("Recovered() = false")
	}
	wantIDs(t, r, 1)
	st, err := r.Cleanup()
	if err != nil || st.TempFiles != 1 || exists(main+fsutil.TmpSuffix) {
		t.Fatalf("Cleanup = %+v, %v", st, err)
	}

	// A vault whose very first save never completed has no catalog yet.
	dir2 := t.TempDir()
	writeFile(t, filepath.Join(dir2, FileName+fsutil.TmpSuffix), partial[:10])
	if _, err := Open(dir2, testKey(1)); !errors.Is(err, ErrNoCatalog) {
		t.Fatalf("Open = %v", err)
	}
}

func TestPendingGenerationRenameFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, FileName+fsutil.TmpSuffix), sealItems(t, testKey(1), testItem(1)))
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if _, err := Open(dir, testKey(1)); err == nil || errors.Is(err, ErrNoCatalog) {
		t.Fatalf("Open = %v, want rename error", err)
	}
}

func TestStaleTmpIgnoredWhenMainExists(t *testing.T) {
	s, dir := newStore(t)
	mustAdd(t, s, testItem(1))
	main := filepath.Join(dir, FileName)
	writeFile(t, main+fsutil.TmpSuffix, sealItems(t, testKey(1), testItem(1), testItem(2)))
	r := mustOpen(t, dir, testKey(1))
	wantIDs(t, r, 1)
	if r.Recovered() {
		t.Fatal("unexpected recovery")
	}
}

// TestCrashBetweenSteps aborts a save after each step, as a crash would (no
// cleanup code runs), and checks that the directory still opens cleanly with
// either the old or the new state.
func TestCrashBetweenSteps(t *testing.T) {
	cases := []struct {
		stage   string
		wantNew bool
	}{
		{"tmp", false},
		{"backup", false},
		{"rename", true},
	}
	for _, tc := range cases {
		t.Run(tc.stage, func(t *testing.T) {
			s, dir := newStore(t)
			mustAdd(t, s, testItem(1), testItem(2))

			crashed := func() (crashed bool) {
				testHookStage = func(st string) {
					if st == tc.stage {
						panic("crash")
					}
				}
				defer func() {
					testHookStage = nil
					crashed = recover() != nil
				}()
				_, _ = s.Add(testItem(3))
				return false
			}()
			if !crashed {
				t.Fatal("hook did not fire")
			}
			if _, err := s.Get(idFor(3)); !errors.Is(err, ErrNotFound) {
				t.Fatal("unpersisted item visible in memory")
			}

			r := mustOpen(t, dir, testKey(1))
			if r.Recovered() {
				t.Fatal("crash during save caused a recovery")
			}
			if tc.wantNew {
				wantIDs(t, r, 1, 2, 3)
			} else {
				wantIDs(t, r, 1, 2)
			}
			// The backup is always a valid generation.
			if bak := openFile(t, filepath.Join(dir, FileName+BackupSuffix), testKey(1)); len(bak) < 1 {
				t.Fatal("backup lost")
			}
			if _, err := r.Cleanup(); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{FileName + fsutil.TmpSuffix, FileName + BackupSuffix + fsutil.TmpSuffix} {
				if exists(filepath.Join(dir, name)) {
					t.Fatalf("%s left after cleanup", name)
				}
			}
			mustAdd(t, r, testItem(4))
		})
	}
}

func TestFailedSaveKeepsMemoryAndDisk(t *testing.T) {
	cases := map[string]func(t *testing.T, dir string){
		"tmp not writable": func(t *testing.T, dir string) {
			if err := os.Mkdir(filepath.Join(dir, FileName+fsutil.TmpSuffix), 0o700); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(dir, FileName+fsutil.TmpSuffix, "x"), nil)
		},
		"backup not writable": func(t *testing.T, dir string) {
			bak := filepath.Join(dir, FileName+BackupSuffix)
			if err := os.Remove(bak); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(bak, "x"), nil)
		},
		"rename fails": func(t *testing.T, dir string) {
			main := filepath.Join(dir, FileName)
			if err := os.Remove(main); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(main, "x"), nil)
		},
	}
	for name, fn := range cases {
		t.Run(name, func(t *testing.T) {
			s, dir := newStore(t)
			mustAdd(t, s, testItem(1), testItem(2))
			before, err := s.List()
			if err != nil {
				t.Fatal(err)
			}
			fn(t, dir)

			title := "changed"
			if _, err := s.Add(testItem(3)); err == nil {
				t.Fatal("Add succeeded")
			}
			if _, err := s.Update(idFor(1), Patch{Title: &title}); err == nil {
				t.Fatal("Update succeeded")
			}
			if _, err := s.Delete(idFor(1)); err == nil {
				t.Fatal("Delete succeeded")
			}
			after, err := s.List()
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(after, before) {
				t.Fatal("memory changed by failed saves")
			}
			if fi, err := os.Lstat(filepath.Join(dir, FileName+fsutil.TmpSuffix)); err == nil && fi.Mode().IsRegular() {
				t.Fatal("tmp file left behind")
			}
		})
	}
}

func TestFailedSaveReadOnlyDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	s, dir := newStore(t)
	mustAdd(t, s, testItem(1))
	disk := dirSnapshot(t, dir)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if _, err := s.Add(testItem(2)); err == nil {
		t.Fatal("Add succeeded")
	}
	wantIDs(t, s, 1)
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(dirSnapshot(t, dir), disk) {
		t.Fatal("disk changed")
	}
	mustAdd(t, s, testItem(2))
	wantIDs(t, mustOpen(t, dir, testKey(1)), 1, 2)
}

func TestCreateFailsWhenDirReadOnly(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	for _, sub := range []string{MediaDir, ThumbsDir} {
		if err := os.Mkdir(filepath.Join(dir, sub), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if _, err := Create(dir, testKey(1)); err == nil {
		t.Fatal("Create succeeded")
	}
}

func TestClose(t *testing.T) {
	s, _ := newStore(t)
	mustAdd(t, s, testItem(1))
	dek := s.dek
	s.Close()
	s.Close()
	if !bytes.Equal(dek, make([]byte, len(dek))) {
		t.Error("DEK not wiped")
	}
	if s.items != nil || s.lastSealed != nil {
		t.Error("catalog still referenced")
	}
	if s.Len() != 0 {
		t.Error("Len after Close")
	}
	title := "x"
	checks := map[string]error{}
	_, checks["List"] = s.List()
	_, checks["Get"] = s.Get(idFor(1))
	_, checks["Add"] = s.Add(testItem(2))
	_, checks["Update"] = s.Update(idFor(1), Patch{Title: &title})
	_, checks["Delete"] = s.Delete(idFor(1))
	_, checks["Cleanup"] = s.Cleanup()
	for name, err := range checks {
		if !errors.Is(err, ErrClosed) {
			t.Errorf("%s after Close: %v", name, err)
		}
	}
}

func TestStoreKeepsOwnDEKCopy(t *testing.T) {
	dir := t.TempDir()
	dek := testKey(1)
	s, err := Create(dir, dek)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	cryptoio.Wipe(dek)
	mustAdd(t, s, testItem(1))
	wantIDs(t, mustOpen(t, dir, testKey(1)), 1)
}
