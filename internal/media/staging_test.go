package media

import (
	"bytes"
	"context"
	"crypto/rand"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/ngrie/obscura/internal/catalog"
	"github.com/ngrie/obscura/internal/cryptoio"
)

func stageBytes(t *testing.T, dir string, data []byte) (path, id string, key []byte) {
	t.Helper()
	id = catalog.NewID()
	key = cryptoio.NewKey()
	path = stagingPath(dir, id)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	fw, err := cryptoio.CreateFile(path, key, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := fw.Commit(); err != nil {
		t.Fatal(err)
	}
	return path, id, key
}

func get(t *testing.T, url string, header http.Header) (int, []byte, http.Header) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range header {
		req.Header[k] = v
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, body, resp.Header
}

func TestLoopback(t *testing.T) {
	data := make([]byte, 3*cryptoio.ChunkSize+123)
	_, _ = rand.Read(data)
	path, id, key := stageBytes(t, t.TempDir(), data)

	lb, err := startLoopback()
	if err != nil {
		t.Fatal(err)
	}
	defer lb.close()
	if !strings.HasPrefix(lb.base, "http://127.0.0.1:") {
		t.Fatalf("not bound to loopback: %s", lb.base)
	}
	url := lb.register(id, path, key)
	// The loopback keeps its own key copy; the caller may wipe its key.
	cryptoio.Wipe(key)

	code, body, hdr := get(t, url, nil)
	if code != http.StatusOK || !bytes.Equal(body, data) {
		t.Fatalf("full read: %d, %d bytes", code, len(body))
	}
	if hdr.Get("Content-Type") != "application/octet-stream" || hdr.Get("Cache-Control") != "no-store" {
		t.Errorf("headers: %v", hdr)
	}

	start, end := cryptoio.ChunkSize-10, 2*cryptoio.ChunkSize+5
	code, body, hdr = get(t, url, http.Header{"Range": {"bytes=" + strconv.Itoa(start) + "-" + strconv.Itoa(end)}})
	if code != http.StatusPartialContent || !bytes.Equal(body, data[start:end+1]) {
		t.Fatalf("range read: %d, %d bytes", code, len(body))
	}
	if want := "bytes " + strconv.Itoa(start) + "-" + strconv.Itoa(end) + "/" + strconv.Itoa(len(data)); hdr.Get("Content-Range") != want {
		t.Errorf("Content-Range %q, want %q", hdr.Get("Content-Range"), want)
	}
	code, body, _ = get(t, url, http.Header{"Range": {"bytes=-100"}})
	if code != http.StatusPartialContent || !bytes.Equal(body, data[len(data)-100:]) {
		t.Errorf("suffix range: %d", code)
	}

	base, _, _ := strings.Cut(url, "?")
	for name, u := range map[string]string{
		"no token":      base,
		"wrong token":   base + "?token=" + strings.Repeat("0", 64),
		"short token":   base + "?token=abc",
		"other job":     strings.Replace(url, id, catalog.NewID(), 1),
		"unknown route": lb.base + "/jobs/" + id + "?token=x",
	} {
		if code, body, _ := get(t, u, nil); code != http.StatusNotFound || bytes.Contains(body, data[:16]) {
			t.Errorf("%s: status %d", name, code)
		}
	}

	lb.revoke(id)
	if code, _, _ := get(t, url, nil); code != http.StatusNotFound {
		t.Errorf("after revoke: status %d", code)
	}
	lb.revoke(id) // idempotent
}

func TestLoopbackTamperedStaging(t *testing.T) {
	path, id, key := stageBytes(t, t.TempDir(), []byte("hello world"))
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-1] ^= 1
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	lb, err := startLoopback()
	if err != nil {
		t.Fatal(err)
	}
	defer lb.close()
	if code, body, _ := get(t, lb.register(id, path, key), nil); code != http.StatusNotFound || bytes.Contains(body, []byte("hello")) {
		t.Errorf("tampered file served: %d %q", code, body)
	}
}

func TestReadHead(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []int{0, 5, sniffLen, 1000} {
		data := bytes.Repeat([]byte{'x'}, n)
		path, id, key := stageBytes(t, dir, data)
		head, err := readHead(path, key, id)
		if err != nil || len(head) != min(n, sniffLen) {
			t.Errorf("n=%d: %d bytes, %v", n, len(head), err)
		}
	}
	path, id, _ := stageBytes(t, dir, []byte("x"))
	if _, err := readHead(path, cryptoio.NewKey(), id); err == nil {
		t.Error("wrong key accepted")
	}
}

func TestClearDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "work")
	if err := clearDir(dir, true); err != nil {
		t.Fatal(err)
	}
	jobDir := filepath.Join(dir, catalog.NewID())
	if err := os.MkdirAll(filepath.Join(jobDir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(dir, "keep.me")
	if err := os.WriteFile(foreign, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := clearDir(dir, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(jobDir); !os.IsNotExist(err) {
		t.Error("job dir survived")
	}
	if _, err := os.Stat(foreign); err != nil {
		t.Error("foreign file removed in job-only mode")
	}
	if err := clearDir(dir, false); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("not empty: %v", entries)
	}
}
