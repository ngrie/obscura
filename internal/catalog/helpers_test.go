package catalog

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ngrie/obscura/internal/cryptoio"
)

func testKey(b byte) []byte {
	return bytes.Repeat([]byte{b}, cryptoio.KeySize)
}

var baseTime = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// testItem returns a valid image item; n makes ID and CreatedAt unique.
func testItem(n int) Item {
	return Item{
		ID:        idFor(n),
		Kind:      KindImage,
		MimeType:  "image/png",
		Title:     "item",
		Tags:      map[string][]string{"genre": {"a", "b"}},
		Width:     640,
		Height:    480,
		SizeBytes: 1234,
		CreatedAt: baseTime.Add(time.Duration(n) * time.Second),
	}
}

func idFor(n int) string {
	return "00000000-0000-4000-8000-" + padHex(n)
}

func padHex(n int) string {
	const digits = "0123456789abcdef"
	b := []byte("000000000000")
	for i := len(b) - 1; i >= 0 && n > 0; i-- {
		b[i] = digits[n%16]
		n /= 16
	}
	return string(b)
}

func newStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := Create(dir, testKey(1))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s, dir
}

func mustAdd(t *testing.T, s *Store, items ...Item) {
	t.Helper()
	for _, it := range items {
		if _, err := s.Add(it); err != nil {
			t.Fatal(err)
		}
	}
}

func mustOpen(t *testing.T, dir string, dek []byte) *Store {
	t.Helper()
	s, err := Open(dir, dek)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func ids(t *testing.T, s *Store) []string {
	t.Helper()
	list, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(list))
	for _, it := range list {
		out = append(out, it.ID)
	}
	slices.Sort(out)
	return out
}

func wantIDs(t *testing.T, s *Store, ns ...int) {
	t.Helper()
	want := make([]string, 0, len(ns))
	for _, n := range ns {
		want = append(want, idFor(n))
	}
	slices.Sort(want)
	if got := ids(t, s); !slices.Equal(got, want) {
		t.Fatalf("items = %v, want %v", got, want)
	}
}

// openFile decrypts a single catalog file, bypassing Open's fallback logic.
func openFile(t *testing.T, path string, dek []byte) map[string]Item {
	t.Helper()
	sealed, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := cryptoio.OpenCatalog(dek, sealed)
	if err != nil {
		t.Fatalf("%s: %v", filepath.Base(path), err)
	}
	items, err := decode(plain)
	if err != nil {
		t.Fatal(err)
	}
	return items
}

func sealItems(t *testing.T, dek []byte, items ...Item) []byte {
	t.Helper()
	m := map[string]Item{}
	for _, it := range items {
		m[it.ID] = it
	}
	plain, err := encode(m)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := cryptoio.SealCatalog(dek, plain)
	if err != nil {
		t.Fatal(err)
	}
	return sealed
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func flipByte(t *testing.T, path string, off int) {
	t.Helper()
	b := readFile(t, path)
	if off < 0 {
		off += len(b)
	}
	b[off] ^= 0x01
	writeFile(t, path, b)
}
