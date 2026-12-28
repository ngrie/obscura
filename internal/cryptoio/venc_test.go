package cryptoio

import (
	"bytes"
	"errors"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
	"testing/iotest"
)

const testID = "550e8400-e29b-41d4-a716-446655440000"

var testSizes = []int{
	0, 1, 100,
	ChunkSize - 1, ChunkSize, ChunkSize + 1,
	2*ChunkSize - 1, 2 * ChunkSize, 2*ChunkSize + 1,
	3*ChunkSize + 12345,
}

func testKey(b byte) []byte {
	return bytes.Repeat([]byte{b}, KeySize)
}

func plaintext(n int, seed uint64) []byte {
	r := rand.New(rand.NewPCG(seed, 42))
	p := make([]byte, n)
	for i := range p {
		p[i] = byte(r.Uint32())
	}
	return p
}

func encrypt(t testing.TB, pt, root []byte, id string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := NewWriter(&buf, root, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(pt); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if w.Size() != int64(len(pt)) {
		t.Fatalf("Size() = %d, want %d", w.Size(), len(pt))
	}
	return buf.Bytes()
}

func openBytes(data, root []byte, id string) (*Reader, error) {
	return NewReader(bytes.NewReader(data), int64(len(data)), root, id)
}

func expectedEncSize(n int) int {
	chunks := (n + ChunkSize - 1) / ChunkSize
	if chunks == 0 {
		chunks = 1
	}
	return VencHeaderSize + n + chunks*TagSize
}

func TestVencRoundtrip(t *testing.T) {
	root := testKey(1)
	for _, n := range testSizes {
		pt := plaintext(n, uint64(n))
		enc := encrypt(t, pt, root, testID)
		if len(enc) != expectedEncSize(n) {
			t.Errorf("n=%d: encrypted size %d, want %d", n, len(enc), expectedEncSize(n))
		}
		if string(enc[:4]) != "OBSC" || enc[4] != 0x01 {
			t.Errorf("n=%d: bad header %x", n, enc[:5])
		}
		r, err := openBytes(enc, root, testID)
		if err != nil {
			t.Fatalf("n=%d: open: %v", n, err)
		}
		if r.Size() != int64(n) {
			t.Errorf("n=%d: Size() = %d", n, r.Size())
		}
		got, err := io.ReadAll(r)
		if err != nil {
			t.Fatalf("n=%d: read: %v", n, err)
		}
		if !bytes.Equal(got, pt) {
			t.Errorf("n=%d: plaintext mismatch", n)
		}
	}
}

func TestVencWriterSmallWrites(t *testing.T) {
	root := testKey(1)
	pt := plaintext(3*ChunkSize+7, 7)
	var buf bytes.Buffer
	w, err := NewWriter(&buf, root, testID)
	if err != nil {
		t.Fatal(err)
	}
	for rest, step := pt, 1; len(rest) > 0; step = step*3 + 1 {
		n := min(step%40000+1, len(rest))
		if _, err := w.Write(rest[:n]); err != nil {
			t.Fatal(err)
		}
		rest = rest[n:]
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	r, err := openBytes(buf.Bytes(), root, testID)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(r)
	if !bytes.Equal(got, pt) {
		t.Fatal("plaintext mismatch")
	}
}

func TestVencFreshSaltPerFile(t *testing.T) {
	root := testKey(1)
	pt := plaintext(100, 1)
	a := encrypt(t, pt, root, testID)
	b := encrypt(t, pt, root, testID)
	if bytes.Equal(a[5:VencHeaderSize], b[5:VencHeaderSize]) {
		t.Fatal("fileSalt reused")
	}
	if bytes.Equal(a[VencHeaderSize:], b[VencHeaderSize:]) {
		t.Fatal("identical ciphertext for identical plaintext")
	}
}

func TestVencIOTest(t *testing.T) {
	root := testKey(1)
	for _, n := range testSizes {
		pt := plaintext(n, uint64(n))
		r, err := openBytes(encrypt(t, pt, root, testID), root, testID)
		if err != nil {
			t.Fatal(err)
		}
		if err := iotest.TestReader(r, pt); err != nil {
			t.Errorf("n=%d: %v", n, err)
		}
	}
}

// Compares random Seek/Read sequences against a bytes.Reader.
func TestVencRandomSeekRead(t *testing.T) {
	root := testKey(1)
	pt := plaintext(5*ChunkSize+333, 3)
	r, err := openBytes(encrypt(t, pt, root, testID), root, testID)
	if err != nil {
		t.Fatal(err)
	}
	ref := bytes.NewReader(pt)
	rng := rand.New(rand.NewPCG(1, 2))
	size := int64(len(pt))
	for i := range 2000 {
		whence := rng.IntN(3)
		var off int64
		switch whence {
		case io.SeekStart:
			off = rng.Int64N(size + 10)
		case io.SeekCurrent:
			off = rng.Int64N(2*ChunkSize) - ChunkSize
		case io.SeekEnd:
			off = -rng.Int64N(size + 1)
		}
		wantPos, wantErr := ref.Seek(off, whence)
		gotPos, gotErr := r.Seek(off, whence)
		if (wantErr != nil) != (gotErr != nil) || (wantErr == nil && wantPos != gotPos) {
			t.Fatalf("op %d: Seek(%d,%d) = %d,%v; want %d,%v", i, off, whence, gotPos, gotErr, wantPos, wantErr)
		}
		if wantErr != nil {
			// bytes.Reader keeps its position on error; resync.
			pos, _ := ref.Seek(0, io.SeekCurrent)
			_, _ = r.Seek(pos, io.SeekStart)
		}
		n := rng.IntN(3 * ChunkSize)
		want := make([]byte, n)
		got := make([]byte, n)
		wn, werr := io.ReadFull(ref, want)
		gn, gerr := io.ReadFull(r, got)
		if wn != gn || !errors.Is(gerr, werr) || !bytes.Equal(want[:wn], got[:gn]) {
			t.Fatalf("op %d: Read(%d) = %d,%v; want %d,%v", i, n, gn, gerr, wn, werr)
		}
	}
}

func TestVencSeekErrors(t *testing.T) {
	root := testKey(1)
	r, err := openBytes(encrypt(t, plaintext(10, 1), root, testID), root, testID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Seek(-1, io.SeekStart); err == nil {
		t.Error("negative seek accepted")
	}
	if _, err := r.Seek(0, 42); err == nil {
		t.Error("invalid whence accepted")
	}
	if _, err := r.Seek(100, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if n, err := r.Read(make([]byte, 1)); n != 0 || !errors.Is(err, io.EOF) {
		t.Errorf("read past end = %d, %v", n, err)
	}
}

func TestVencWrongKeyOrID(t *testing.T) {
	enc := encrypt(t, plaintext(1000, 1), testKey(1), testID)
	if _, err := openBytes(enc, testKey(2), testID); !errors.Is(err, ErrAuth) {
		t.Errorf("wrong root: %v", err)
	}
	// Swapped files: opening A.venc under B's ID.
	if _, err := openBytes(enc, testKey(1), "7c9e6679-7425-40de-944b-e07fc1f90ae7"); !errors.Is(err, ErrAuth) {
		t.Errorf("wrong id: %v", err)
	}
}

func TestVencInvalidKeyParams(t *testing.T) {
	if _, err := NewWriter(io.Discard, make([]byte, 16), testID); !errors.Is(err, ErrKey) {
		t.Errorf("short key: %v", err)
	}
	if _, err := NewWriter(io.Discard, testKey(1), ""); !errors.Is(err, ErrKey) {
		t.Errorf("empty id: %v", err)
	}
	enc := encrypt(t, nil, testKey(1), testID)
	if _, err := openBytes(enc, testKey(1), ""); !errors.Is(err, ErrKey) {
		t.Errorf("open with empty id: %v", err)
	}
}

func readAllFrom(data, root []byte, id string) error {
	r, err := openBytes(data, root, id)
	if err != nil {
		return err
	}
	_, err = io.ReadAll(r)
	return err
}

func TestVencTampering(t *testing.T) {
	root := testKey(1)
	const n = 3*ChunkSize + 100
	orig := encrypt(t, plaintext(n, 9), root, testID)
	chunkOff := func(i int) int { return VencHeaderSize + i*encChunkSize }

	flip := func(pos int) []byte {
		c := bytes.Clone(orig)
		c[pos] ^= 0x01
		return c
	}
	cases := []struct {
		name string
		data []byte
		want error
	}{
		{"magic", flip(0), ErrFormat},
		{"version", flip(4), ErrFormat},
		{"salt", flip(5 + 7), ErrAuth},
		{"chunk0 data", flip(chunkOff(0) + 10), ErrAuth},
		{"chunk0 tag", flip(chunkOff(1) - 1), ErrAuth},
		{"chunk2 data", flip(chunkOff(2)), ErrAuth},
		{"last chunk data", flip(chunkOff(3) + 1), ErrAuth},
		{"last chunk tag", flip(len(orig) - 1), ErrAuth},
	}
	swapped := bytes.Clone(orig)
	copy(swapped[chunkOff(0):chunkOff(1)], orig[chunkOff(1):chunkOff(2)])
	copy(swapped[chunkOff(1):chunkOff(2)], orig[chunkOff(0):chunkOff(1)])
	cases = append(cases,
		struct {
			name string
			data []byte
			want error
		}{"swapped chunks", swapped, ErrAuth},
		// The last remaining chunk is not flagged as final.
		struct {
			name string
			data []byte
			want error
		}{"truncated at chunk boundary", orig[:chunkOff(3)], ErrAuth},
		struct {
			name string
			data []byte
			want error
		}{"truncated by one byte", orig[:len(orig)-1], ErrAuth},
		struct {
			name string
			data []byte
			want error
		}{"truncated into tag", orig[:chunkOff(3)+TagSize-1], ErrFormat},
		struct {
			name string
			data []byte
			want error
		}{"only header", orig[:VencHeaderSize], ErrFormat},
		struct {
			name string
			data []byte
			want error
		}{"appended empty chunk", append(bytes.Clone(orig), make([]byte, TagSize)...), ErrAuth},
	)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := readAllFrom(tc.data, root, testID); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

// A full final chunk must not be confused with a truncated file.
func TestVencExactChunkMultiple(t *testing.T) {
	root := testKey(1)
	enc := encrypt(t, plaintext(2*ChunkSize, 1), root, testID)
	if len(enc) != VencHeaderSize+2*encChunkSize {
		t.Fatalf("unexpected size %d", len(enc))
	}
	if err := readAllFrom(enc[:VencHeaderSize+encChunkSize], root, testID); !errors.Is(err, ErrAuth) {
		t.Errorf("truncated: %v", err)
	}
}

type failWriter struct{ after int }

func (f *failWriter) Write(p []byte) (int, error) {
	if f.after <= 0 {
		return 0, errors.New("disk full")
	}
	f.after--
	return len(p), nil
}

func TestVencWriterErrors(t *testing.T) {
	if _, err := NewWriter(&failWriter{}, testKey(1), testID); err == nil {
		t.Error("header write error not reported")
	}
	w, err := NewWriter(&failWriter{after: 1}, testKey(1), testID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(plaintext(2*ChunkSize, 1)); err == nil {
		t.Error("chunk write error not reported")
	}
	if _, err := w.Write([]byte{1}); err == nil {
		t.Error("sticky error not reported")
	}
	if err := w.Close(); err == nil {
		t.Error("close after error succeeded")
	}

	w, _ = NewWriter(io.Discard, testKey(1), testID)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Errorf("second close: %v", err)
	}
	if _, err := w.Write([]byte{1}); !errors.Is(err, os.ErrClosed) {
		t.Errorf("write after close: %v", err)
	}
}

func TestVencFileCommitAndAbort(t *testing.T) {
	dir := t.TempDir()
	root := testKey(1)
	pt := plaintext(ChunkSize+5, 1)

	path := filepath.Join(dir, testID+".venc")
	fw, err := CreateFile(path, root, testID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(pt); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("target visible before commit")
	}
	if err := fw.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := fw.Abort(); err != nil {
		t.Errorf("abort after commit: %v", err)
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Error("tmp file left behind")
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Errorf("perm = %v", st.Mode().Perm())
	}

	fr, err := OpenFile(path, root, testID)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(fr)
	if err != nil || !bytes.Equal(got, pt) {
		t.Fatalf("read back: %v", err)
	}
	if err := fr.Close(); err != nil {
		t.Fatal(err)
	}

	aborted := filepath.Join(dir, "aborted.venc")
	fw, err = CreateFile(aborted, root, testID)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write(pt)
	if err := fw.Abort(); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("unexpected files after abort: %v", entries)
	}

	if _, err := OpenFile(filepath.Join(dir, "missing.venc"), root, testID); !os.IsNotExist(err) {
		t.Errorf("open missing: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "junk.venc"), []byte("junk"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenFile(filepath.Join(dir, "junk.venc"), root, testID); !errors.Is(err, ErrFormat) {
		t.Errorf("open junk: %v", err)
	}
	if _, err := CreateFile(filepath.Join(dir, "nodir", "x.venc"), root, testID); err == nil {
		t.Error("create in missing dir succeeded")
	}
}

func TestReaderWipe(t *testing.T) {
	root := testKey(1)
	pt := bytes.Repeat([]byte{0xAB}, 100)
	r, err := openBytes(encrypt(t, pt, root, testID), root, testID)
	if err != nil {
		t.Fatal(err)
	}
	r.Wipe()
	if bytes.Contains(r.cache[:cap(r.cache)], pt[:16]) {
		t.Error("plaintext still cached")
	}
	got, err := io.ReadAll(r)
	if err != nil || !bytes.Equal(got, pt) {
		t.Errorf("read after wipe: %v", err)
	}
}
