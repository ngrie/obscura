package cryptoio

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Crashing inputs found by the fuzzer end up in testdata/fuzz/ and are
// committed as regression tests.

func FuzzVencOpen(f *testing.F) {
	root := testKey(1)
	for _, n := range []int{0, 1, 100, ChunkSize, ChunkSize + 1} {
		f.Add(encrypt(f, plaintext(n, uint64(n)), root, testID))
	}
	f.Add([]byte("OBSC\x01"))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		r, err := openBytes(data, root, testID)
		if err != nil {
			if !errors.Is(err, ErrFormat) && !errors.Is(err, ErrAuth) {
				t.Fatalf("unexpected error type: %v", err)
			}
			return
		}
		got, err := io.ReadAll(r)
		if err != nil {
			if !errors.Is(err, ErrAuth) {
				t.Fatalf("unexpected read error: %v", err)
			}
			return
		}
		if int64(len(got)) != r.Size() {
			t.Fatalf("read %d bytes, Size() = %d", len(got), r.Size())
		}
	})
}

func FuzzVencSeekRead(f *testing.F) {
	root := testKey(1)
	pt := plaintext(3*ChunkSize+17, 5)
	enc := encrypt(f, pt, root, testID)
	f.Add(int64(0), 0, uint32(10))
	f.Add(int64(ChunkSize-1), 0, uint32(2))
	f.Add(int64(-1), 2, uint32(100_000))
	f.Add(int64(5), 1, uint32(0))
	f.Fuzz(func(t *testing.T, off int64, whence int, n uint32) {
		n %= 4 * ChunkSize
		r, err := openBytes(enc, root, testID)
		if err != nil {
			t.Fatal(err)
		}
		ref := bytes.NewReader(pt)
		wantPos, wantErr := ref.Seek(off, whence)
		gotPos, gotErr := r.Seek(off, whence)
		if (wantErr != nil) != (gotErr != nil) {
			t.Fatalf("Seek err = %v, want %v", gotErr, wantErr)
		}
		if wantErr != nil {
			return
		}
		if gotPos != wantPos {
			t.Fatalf("Seek = %d, want %d", gotPos, wantPos)
		}
		want := make([]byte, n)
		got := make([]byte, n)
		wn, werr := io.ReadFull(ref, want)
		gn, gerr := io.ReadFull(r, got)
		if wn != gn || !errors.Is(gerr, werr) || !bytes.Equal(want[:wn], got[:gn]) {
			t.Fatalf("Read = %d,%v; want %d,%v", gn, gerr, wn, werr)
		}
	})
}

// Fuzz workers are separate processes that re-run the setup with a new random
// salt/nonce, so seeds cannot be compared byte by byte. Instead, any accepted
// input must yield exactly the genuine plaintext.

func FuzzThumbOpen(f *testing.F) {
	dek := testKey(1)
	secret := []byte("jpeg")
	valid, _ := SealThumb(dek, testID, secret)
	f.Add(valid)
	f.Add([]byte("OBST\x01"))
	f.Fuzz(func(t *testing.T, data []byte) {
		pt, err := OpenThumb(dek, testID, data)
		if err == nil && !bytes.Equal(pt, secret) {
			t.Fatalf("accepted forged thumbnail: %x", pt)
		}
	})
}

func FuzzCatalogOpen(f *testing.F) {
	dek := testKey(1)
	secret := []byte(`{"version":1}`)
	valid, _ := SealCatalog(dek, secret)
	f.Add(valid)
	f.Add([]byte("OBSK\x01"))
	f.Fuzz(func(t *testing.T, data []byte) {
		pt, err := OpenCatalog(dek, data)
		if err == nil && !bytes.Equal(pt, secret) {
			t.Fatalf("accepted forged catalog: %q", pt)
		}
	})
}

// FuzzServeContentRange compares http.ServeContent over a Reader against a
// bytes.Reader holding the same plaintext.
func FuzzServeContentRange(f *testing.F) {
	root := testKey(1)
	pt := plaintext(2*ChunkSize+999, 11)
	enc := encrypt(f, pt, root, testID)
	for _, h := range []string{
		"", "bytes=0-", "bytes=0-0", "bytes=-1", "bytes=65535-65537",
		"bytes=100-200,300-400", "bytes=999999999-", "bytes=5-1", "bytes=-0", "garbage",
	} {
		f.Add(h)
	}
	f.Fuzz(func(t *testing.T, rangeHeader string) {
		r, err := openBytes(enc, root, testID)
		if err != nil {
			t.Fatal(err)
		}
		got := serve(r, rangeHeader)
		want := serve(bytes.NewReader(pt), rangeHeader)
		if got.Code != want.Code {
			t.Fatalf("status %d, want %d", got.Code, want.Code)
		}
		for _, h := range []string{"Content-Range", "Content-Length"} {
			if got.Header().Get(h) != want.Header().Get(h) {
				t.Fatalf("%s = %q, want %q", h, got.Header().Get(h), want.Header().Get(h))
			}
		}
		if !bytes.Equal(normalizeMultipart(got), normalizeMultipart(want)) {
			t.Fatal("body mismatch")
		}
	})
}

func serve(content io.ReadSeeker, rangeHeader string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/content", http.NoBody)
	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}
	rec := httptest.NewRecorder()
	rec.Header().Set("Content-Type", "video/mp4")
	http.ServeContent(rec, req, "", time.Time{}, content)
	return rec
}

// normalizeMultipart replaces the random multipart boundary.
func normalizeMultipart(rec *httptest.ResponseRecorder) []byte {
	body := rec.Body.Bytes()
	_, params, err := mime.ParseMediaType(rec.Header().Get("Content-Type"))
	if err != nil || params["boundary"] == "" {
		return body
	}
	return []byte(strings.ReplaceAll(string(body), params["boundary"], "BOUNDARY"))
}
