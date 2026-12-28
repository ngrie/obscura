package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ngrie/obscura/internal/auth"
	"github.com/ngrie/obscura/internal/catalog"
	"github.com/ngrie/obscura/internal/cryptoio"
	"github.com/ngrie/obscura/internal/media"
)

const (
	testOrigin   = "http://localhost:8080"
	testPassword = "correct horse battery"
)

var testParams = auth.Params{Time: 1, Memory: 64, Threads: 1}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type envOpts struct {
	realFFmpeg bool
	ffmpeg     string // overrides the fake ffmpeg
	ffprobe    string // overrides the fake ffprobe
	maxUpload  int64
	limiter    *auth.RateLimiter
	kdf        *auth.KDFLimiter
	assets     fs.FS
	ttl        time.Duration
	keepalive  time.Duration
}

type env struct {
	t       *testing.T
	dataDir string
	workDir string
	clock   *fakeClock
	logs    *syncBuffer
	vault   *auth.Vault
	jobs    *media.Manager
	srv     *Server
	ts      *httptest.Server
	client  *http.Client
}

func newEnv(t *testing.T, o envOpts) *env {
	t.Helper()
	e := &env{
		t:       t,
		dataDir: filepath.Join(t.TempDir(), "data"),
		workDir: filepath.Join(t.TempDir(), "work"),
		clock:   &fakeClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)},
		logs:    &syncBuffer{},
	}
	for _, d := range []string{e.dataDir, e.workDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	log := slog.New(slog.NewJSONHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	mcfg := media.Config{DataDir: e.dataDir, WorkDir: e.workDir}
	if !o.realFFmpeg {
		// Uploads work without ffmpeg; processing then fails, which is
		// fine for everything but the end-to-end tests.
		mcfg.FFmpeg, mcfg.FFprobe = "false", "false"
	}
	if o.ffmpeg != "" {
		mcfg.FFmpeg = o.ffmpeg
	}
	if o.ffprobe != "" {
		mcfg.FFprobe = o.ffprobe
	}
	jobs, err := media.New(mcfg)
	if err != nil {
		t.Fatal(err)
	}
	e.jobs = jobs

	ttl := o.ttl
	if ttl == 0 {
		ttl = time.Hour
	}
	e.vault, err = auth.OpenVault(auth.VaultConfig{
		DataDir:    e.dataDir,
		Params:     testParams,
		SessionTTL: ttl,
		Jobs:       jobs,
		KDF:        o.kdf,
		Now:        e.clock.Now,
		Logger:     log,
	})
	if err != nil {
		t.Fatal(err)
	}
	maxUpload := o.maxUpload
	if maxUpload == 0 {
		maxUpload = 64 << 20
	}
	limiter := o.limiter
	if limiter == nil {
		limiter = auth.NewRateLimiter(1000, time.Millisecond, nil)
	}
	e.srv, err = New(Config{
		Vault:       e.vault,
		Jobs:        jobs,
		Origin:      testOrigin,
		MaxUpload:   maxUpload,
		RateLimiter: limiter,
		Logger:      log,
		Assets:      o.assets,
		keepalive:   o.keepalive,
	})
	if err != nil {
		t.Fatal(err)
	}
	e.ts = httptest.NewServer(e.srv)
	jar, _ := cookiejar.New(nil)
	e.client = &http.Client{Jar: jar}
	t.Cleanup(e.ts.Close)
	t.Cleanup(func() { _ = jobs.Close() })
	t.Cleanup(e.vault.Close)
	return e
}

// newClient returns a client with its own cookie jar (another device).
func (e *env) newClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar}
}

// response is a fully read and closed HTTP response.
type response struct {
	StatusCode int
	Header     http.Header
	Body       *bytes.Reader
	Request    *http.Request
}

func (e *env) newRequest(method, path string, body io.Reader, header http.Header) *http.Request {
	e.t.Helper()
	req, err := http.NewRequestWithContext(e.t.Context(), method, e.ts.URL+path, body)
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Origin", testOrigin)
	for k, v := range header {
		req.Header[k] = v
	}
	return req
}

func (e *env) request(c *http.Client, method, path string, body io.Reader, header http.Header) *response {
	e.t.Helper()
	resp, err := c.Do(e.newRequest(method, path, body, header))
	if err != nil {
		e.t.Fatal(err)
	}
	return toResponse(e.t, resp)
}

// stream returns the live response; the caller must close its body.
func (e *env) stream(method, path string) *http.Response {
	e.t.Helper()
	resp, err := e.client.Do(e.newRequest(method, path, nil, nil))
	if err != nil {
		e.t.Fatal(err)
	}
	return resp
}

func (e *env) do(method, path string, body io.Reader, header http.Header) *response {
	e.t.Helper()
	return e.request(e.client, method, path, body, header)
}

func (e *env) doJSON(c *http.Client, method, path string, v any) *response {
	e.t.Helper()
	var body io.Reader
	if v != nil {
		b, err := json.Marshal(v)
		if err != nil {
			e.t.Fatal(err)
		}
		body = bytes.NewReader(b)
	}
	return e.request(c, method, path, body, http.Header{"Content-Type": {"application/json"}})
}

func readJSON[T any](t *testing.T, resp *response) T {
	t.Helper()
	var v T
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		t.Fatalf("decoding %d response: %v", resp.StatusCode, err)
	}
	return v
}

func expectStatus(t *testing.T, resp *response, want int) {
	t.Helper()
	if resp.StatusCode != want {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("%s %s: status %d, want %d: %s", resp.Request.Method, resp.Request.URL.Path, resp.StatusCode, want, b)
	}
}

func toResponse(t *testing.T, resp *http.Response) *response {
	t.Helper()
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return &response{StatusCode: resp.StatusCode, Header: resp.Header, Body: bytes.NewReader(data), Request: resp.Request}
}

func expectError(t *testing.T, resp *response, status int, code string) {
	t.Helper()
	expectStatus(t, resp, status)
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("error content type %q", ct)
	}
	er := readJSON[errorResponse](t, resp)
	if er.Error != code || er.Message == "" {
		t.Fatalf("error = %+v, want code %q", er, code)
	}
}

func (e *env) setup() {
	e.t.Helper()
	expectStatus(e.t, e.doJSON(e.client, http.MethodPost, "/api/setup", passwordRequest{Password: testPassword}), http.StatusOK)
}

func (e *env) login(c *http.Client) {
	e.t.Helper()
	expectStatus(e.t, e.doJSON(c, http.MethodPost, "/api/login", passwordRequest{Password: testPassword}), http.StatusOK)
}

// addItem stores an item with the given plaintext directly in the catalog,
// bypassing the media pipeline.
func (e *env) addItem(kind catalog.Kind, mimeType string, content []byte) catalog.Item {
	e.t.Helper()
	var it catalog.Item
	err := e.vault.Use(func(u auth.Unlocked) error {
		id := catalog.NewID()
		fw, err := cryptoio.CreateFile(u.Store.MediaPath(id), u.DEK, id)
		if err != nil {
			return err
		}
		if _, err := fw.Write(content); err != nil {
			return err
		}
		if err := fw.Commit(); err != nil {
			return err
		}
		thumb, err := cryptoio.SealThumb(u.DEK, id, []byte("thumb of "+id))
		if err != nil {
			return err
		}
		if err := os.WriteFile(u.Store.ThumbPath(id), thumb, 0o600); err != nil {
			return err
		}
		it, err = u.Store.Add(catalog.Item{
			ID: id, Kind: kind, MimeType: mimeType, Title: "item", Width: 10, Height: 10,
			SizeBytes: int64(len(content)), Animated: false,
		})
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return it
}

type part struct {
	name, filename string
	data           []byte
}

func multipartBody(t *testing.T, parts ...part) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, p := range parts {
		var w io.Writer
		var err error
		if p.filename != "" {
			w, err = mw.CreateFormFile(p.name, p.filename)
		} else {
			w, err = mw.CreateFormField(p.name)
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(p.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf, mw.FormDataContentType()
}

func (e *env) upload(c *http.Client, parts ...part) *response {
	e.t.Helper()
	body, ctype := multipartBody(e.t, parts...)
	return e.request(c, http.MethodPost, "/api/upload", body, http.Header{"Content-Type": {ctype}})
}

func (e *env) waitJob(id string, cond func(media.Job) bool) media.Job {
	e.t.Helper()
	ch, unsubscribe := e.jobs.Subscribe()
	defer unsubscribe()
	timeout := time.NewTimer(2 * time.Minute)
	defer timeout.Stop()
	for {
		if j, err := e.jobs.Get(id); err == nil && cond(j) {
			return j
		}
		select {
		case <-ch:
		case <-timeout.C:
			j, _ := e.jobs.Get(id)
			e.t.Fatalf("timeout waiting for job %s, last state %+v", id, j)
		}
	}
}

// waitLocked waits for the vault to lock (e.g. through the background loop).
func (e *env) waitLocked(done <-chan struct{}) {
	e.t.Helper()
	select {
	case <-done:
	case <-time.After(time.Minute):
		e.t.Fatal("vault did not lock")
	}
}

func (e *env) doneChan() <-chan struct{} {
	e.t.Helper()
	var done <-chan struct{}
	if err := e.vault.Use(func(u auth.Unlocked) error { done = u.Done; return nil }); err != nil {
		e.t.Fatal(err)
	}
	return done
}

// assertNoLeftovers checks that no upload left anything in the work dir or
// the staging dir.
func (e *env) assertNoLeftovers() {
	e.t.Helper()
	for _, dir := range []string{e.workDir, filepath.Join(e.dataDir, media.StagingDir)} {
		entries, err := os.ReadDir(dir)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			e.t.Fatal(err)
		}
		if len(entries) != 0 {
			names := make([]string, len(entries))
			for i, en := range entries {
				names[i] = en.Name()
			}
			e.t.Errorf("%s not empty: %v", dir, names)
		}
	}
}

// sleepyFFprobe is a fake ffprobe that blocks until flag exists, then fails.
// It lets tests hold a job in the processing state.
func sleepyFFprobe(t *testing.T) (path, flag string) {
	t.Helper()
	dir := t.TempDir()
	flag = filepath.Join(dir, "release")
	path = filepath.Join(dir, "ffprobe")
	script := fmt.Sprintf("#!/bin/sh\nwhile [ ! -e %q ]; do /bin/sleep 0.02; done\nexit 1\n", flag)
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil { //nolint:gosec // test helper must be executable
		t.Fatal(err)
	}
	return path, flag
}
