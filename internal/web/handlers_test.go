package web

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"fmt"
	"io"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ngrie/obscura/internal/auth"
	"github.com/ngrie/obscura/internal/catalog"
	"github.com/ngrie/obscura/internal/media"
)

func TestNewConfigErrors(t *testing.T) {
	e := newEnv(t, envOpts{})
	for name, cfg := range map[string]Config{
		"no vault":     {Jobs: e.jobs, Origin: testOrigin, MaxUpload: 1},
		"no jobs":      {Vault: e.vault, Origin: testOrigin, MaxUpload: 1},
		"no max":       {Vault: e.vault, Jobs: e.jobs, Origin: testOrigin},
		"plain http":   {Vault: e.vault, Jobs: e.jobs, Origin: "http://example.com", MaxUpload: 1},
		"empty origin": {Vault: e.vault, Jobs: e.jobs, MaxUpload: 1},
	} {
		if _, err := New(cfg); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// Defaults for optional fields.
	s, err := New(Config{Vault: e.vault, Jobs: e.jobs, Origin: "https://example.com", MaxUpload: 1})
	if err != nil || s.limiter == nil || s.ips == nil || s.log == nil || !s.secure {
		t.Fatalf("defaults: %+v, %v", s, err)
	}
}

func TestParseOrigin(t *testing.T) {
	tests := []struct {
		in, want string
		secure   bool
	}{
		{"https://obscura.example.com", "https://obscura.example.com", true},
		{"https://Obscura.Example.com/", "https://obscura.example.com", true},
		{"HTTPS://example.com:443", "https://example.com", true},
		{"https://example.com:8443", "https://example.com:8443", true},
		{"http://localhost:5173", "http://localhost:5173", false},
		{"http://localhost:80", "http://localhost", false},
		{"http://127.0.0.1:8080", "http://127.0.0.1:8080", false},
		{"http://[::1]:8080", "http://[::1]:8080", false},
		{"http://[::1]", "http://[::1]", false},
		{"https://[2001:db8::1]", "https://[2001:db8::1]", true},
	}
	for _, tt := range tests {
		got, secure, err := ParseOrigin(tt.in)
		if err != nil || got != tt.want || secure != tt.secure {
			t.Errorf("%s: got %q %v %v", tt.in, got, secure, err)
		}
	}
	for _, bad := range []string{
		"", "example.com", "ftp://example.com", "http://example.com", "http://192.168.1.2:8080",
		"https://example.com/path", "https://example.com?x=1", "https://example.com#f",
		"https://user@example.com", "https://", "://bad", "http://localhost.evil.com",
	} {
		if _, _, err := ParseOrigin(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestSecurityHeaders(t *testing.T) {
	assets := fstest.MapFS{
		"index.html":           {Data: []byte("<!doctype html><title>app</title>")},
		"assets/app-1a2b3c.js": {Data: []byte("console.log(1)")},
	}
	e := newEnv(t, envOpts{assets: assets})
	e.setup()
	it := e.addItem(catalog.KindImage, "image/png", []byte("png bytes"))

	check := func(resp *response, cache string) {
		t.Helper()
		h := resp.Header
		want := map[string]string{
			"Content-Security-Policy": "default-src 'self'; img-src 'self' blob: data:; media-src 'self'; connect-src 'self'; font-src 'self'; style-src 'self'; script-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'",
			"Referrer-Policy":         "no-referrer",
			"X-Content-Type-Options":  "nosniff",
			"X-Frame-Options":         "DENY",
			"Cache-Control":           cache,
		}
		if cache == noStore {
			want["Pragma"] = "no-cache"
		}
		for k, v := range want {
			if got := h.Get(k); got != v {
				t.Errorf("%s %s: %s = %q, want %q", resp.Request.Method, resp.Request.URL.Path, k, got, v)
			}
		}
		if cache != noStore && h.Get("Pragma") != "" {
			t.Errorf("%s: Pragma on cacheable asset", resp.Request.URL.Path)
		}
		if h.Get("Strict-Transport-Security") != "" {
			t.Error("HSTS on a plain-http origin")
		}
	}
	check(e.do(http.MethodGet, "/api/status", nil, nil), noStore)
	check(e.do(http.MethodGet, "/api/media", nil, nil), noStore)
	check(e.do(http.MethodGet, "/api/media/"+it.ID+"/content", nil, nil), noStore)
	check(e.do(http.MethodGet, "/api/media/"+it.ID+"/thumb", nil, nil), noStore)
	check(e.do(http.MethodGet, "/api/nope", nil, nil), noStore)
	check(e.do(http.MethodGet, "/", nil, nil), noStore)
	check(e.do(http.MethodGet, "/library", nil, nil), noStore)
	check(e.do(http.MethodGet, "/assets/app-1a2b3c.js", nil, nil), "public, max-age=31536000, immutable")
	check(e.request(e.newClient(), http.MethodGet, "/api/media", nil, nil), noStore) // 401
}

func TestSecureOriginCookie(t *testing.T) {
	e := newEnv(t, envOpts{})
	s, err := New(Config{Vault: e.vault, Jobs: e.jobs, Origin: "https://obscura.example", MaxUpload: 1})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/setup", strings.NewReader(`{"password":"`+testPassword+`"}`))
	req.Header.Set("Origin", "https://obscura.example")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("setup: %d %s", rec.Code, rec.Body)
	}
	cookie := rec.Header().Get("Set-Cookie")
	for _, want := range []string{auth.CookieName + "=", "Path=/", "HttpOnly", "Secure", "SameSite=Strict"} {
		if !strings.Contains(cookie, want) {
			t.Errorf("cookie %q lacks %q", cookie, want)
		}
	}
	if rec.Header().Get("Strict-Transport-Security") == "" {
		t.Error("HSTS missing on https origin")
	}

	// The cookie authenticates subsequent requests; the dev cookie name
	// does not.
	id := strings.TrimPrefix(strings.SplitN(cookie, ";", 2)[0], auth.CookieName+"=")
	for name, want := range map[string]int{auth.CookieName: http.StatusOK, auth.DevCookieName: http.StatusUnauthorized} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/media", nil)
		req.AddCookie(&http.Cookie{Name: name, Value: id})
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("cookie %s: %d, want %d", name, rec.Code, want)
		}
	}
}

func TestUnauthorized(t *testing.T) {
	e := newEnv(t, envOpts{})
	e.setup()
	it := e.addItem(catalog.KindImage, "image/png", []byte("x"))
	anon := e.newClient()
	for _, ep := range []struct{ method, path string }{
		{http.MethodPost, "/api/logout"},
		{http.MethodPost, "/api/lock"},
		{http.MethodPost, "/api/password"},
		{http.MethodGet, "/api/media"},
		{http.MethodPatch, "/api/media/" + it.ID},
		{http.MethodDelete, "/api/media/" + it.ID},
		{http.MethodGet, "/api/media/" + it.ID + "/thumb"},
		{http.MethodPut, "/api/media/" + it.ID + "/thumb"},
		{http.MethodGet, "/api/media/" + it.ID + "/content"},
		{http.MethodPost, "/api/upload"},
		{http.MethodGet, "/api/jobs"},
		{http.MethodGet, "/api/jobs/events"},
	} {
		resp := e.request(anon, ep.method, ep.path, strings.NewReader("{}"), nil)
		expectError(t, resp, http.StatusUnauthorized, "unauthorized")
	}
	// A bogus cookie is rejected and cleared.
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, e.ts.URL+"/api/media", nil)
	req.AddCookie(&http.Cookie{Name: auth.DevCookieName, Value: "bogus"})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r := toResponse(t, resp)
	expectError(t, r, http.StatusUnauthorized, "unauthorized")
	if c := r.Header.Get("Set-Cookie"); !strings.Contains(c, "Max-Age=0") {
		t.Errorf("stale cookie not cleared: %q", c)
	}
}

func TestOriginCheck(t *testing.T) {
	e := newEnv(t, envOpts{})
	e.setup()
	it := e.addItem(catalog.KindImage, "image/png", []byte("x"))
	for _, origin := range []string{"", "https://evil.example", "http://localhost:8081", "null", "http://localhost:8080/"} {
		for _, ep := range []struct{ method, path string }{
			{http.MethodPost, "/api/login"},
			{http.MethodPost, "/api/lock"},
			{http.MethodPatch, "/api/media/" + it.ID},
			{http.MethodDelete, "/api/media/" + it.ID},
			{http.MethodPut, "/api/media/" + it.ID + "/thumb"},
			{http.MethodPost, "/api/upload"},
		} {
			h := http.Header{"Origin": {origin}}
			if origin == "" {
				h = http.Header{"Origin": nil}
			}
			req, _ := http.NewRequestWithContext(t.Context(), ep.method, e.ts.URL+ep.path, strings.NewReader("{}"))
			for k, v := range h {
				req.Header[k] = v
			}
			resp, err := e.client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			expectError(t, toResponse(t, resp), http.StatusForbidden, "forbidden_origin")
		}
	}
	// The item survived and the vault is still unlocked.
	expectStatus(t, e.do(http.MethodGet, "/api/media/"+it.ID+"/content", nil, http.Header{"Origin": nil}), http.StatusOK)
}

func TestStatusAndSetupOnce(t *testing.T) {
	e := newEnv(t, envOpts{})
	st := readJSON[statusResponse](t, e.do(http.MethodGet, "/api/status", nil, nil))
	if st.Initialized || st.Authenticated || st.MaxUploadBytes != 64<<20 || st.MaxTextBytes != media.MaxTextBytes || st.MinPasswordLength != auth.MinPasswordLen {
		t.Fatalf("fresh status: %+v", st)
	}
	expectError(t, e.doJSON(e.client, http.MethodPost, "/api/login", passwordRequest{Password: testPassword}), http.StatusConflict, "not_initialized")
	expectError(t, e.doJSON(e.client, http.MethodPost, "/api/setup", passwordRequest{Password: "short"}), http.StatusBadRequest, "weak_password")
	expectError(t, e.do(http.MethodPost, "/api/setup", strings.NewReader(`{"password":`), nil), http.StatusBadRequest, "bad_request")
	expectError(t, e.do(http.MethodPost, "/api/setup", strings.NewReader(`{"pw":"x"}`), nil), http.StatusBadRequest, "bad_request")
	expectError(t, e.do(http.MethodPost, "/api/setup", strings.NewReader(`{"password":"a"} {}`), nil), http.StatusBadRequest, "bad_request")
	expectError(t, e.do(http.MethodPost, "/api/setup", strings.NewReader(`{"password":"`+strings.Repeat("a", maxJSONBody)+`"}`), nil), http.StatusRequestEntityTooLarge, "too_large")

	const n = 6
	codes := make(chan int, n)
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() {
			resp := e.doJSON(e.newClient(), http.MethodPost, "/api/setup", passwordRequest{Password: testPassword})
			codes <- resp.StatusCode
		})
	}
	wg.Wait()
	close(codes)
	won := 0
	for c := range codes {
		switch c {
		case http.StatusOK:
			won++
		case http.StatusConflict, http.StatusTooManyRequests:
		default:
			t.Errorf("unexpected status %d", c)
		}
	}
	if won != 1 {
		t.Fatalf("%d setups succeeded", won)
	}
	expectError(t, e.doJSON(e.client, http.MethodPost, "/api/setup", passwordRequest{Password: testPassword}), http.StatusConflict, "already_initialized")
	st = readJSON[statusResponse](t, e.do(http.MethodGet, "/api/status", nil, nil))
	if !st.Initialized || st.Authenticated {
		t.Fatalf("status after foreign setup: %+v", st)
	}
}

func TestLoginLogout(t *testing.T) {
	e := newEnv(t, envOpts{})
	e.setup()
	expectStatus(t, e.do(http.MethodPost, "/api/logout", nil, nil), http.StatusNoContent)
	if e.vault.Unlocked() {
		t.Fatal("vault unlocked after the only session logged out")
	}
	st := readJSON[statusResponse](t, e.do(http.MethodGet, "/api/status", nil, nil))
	if st.Authenticated || !st.Initialized {
		t.Fatalf("status: %+v", st)
	}
	expectError(t, e.doJSON(e.client, http.MethodPost, "/api/login", passwordRequest{Password: "wrong password"}), http.StatusUnauthorized, "wrong_password")
	expectError(t, e.do(http.MethodPost, "/api/login", strings.NewReader("nope"), nil), http.StatusBadRequest, "bad_request")

	resp := e.doJSON(e.client, http.MethodPost, "/api/login", passwordRequest{Password: testPassword})
	expectStatus(t, resp, http.StatusOK)
	if st := readJSON[statusResponse](t, resp); !st.Authenticated || st.Recovered {
		t.Fatalf("login response: %+v", st)
	}
	expectStatus(t, e.do(http.MethodGet, "/api/media", nil, nil), http.StatusOK)

	// Logging in again replaces the old session instead of piling up.
	other := e.newClient()
	e.login(other)
	e.login(e.client)
	expectStatus(t, e.request(other, http.MethodGet, "/api/media", nil, nil), http.StatusOK)
	expectStatus(t, e.do(http.MethodPost, "/api/logout", nil, nil), http.StatusNoContent)
	if !e.vault.Unlocked() {
		t.Fatal("other device's session must keep the vault unlocked")
	}
	expectStatus(t, e.do(http.MethodGet, "/api/media", nil, nil), http.StatusUnauthorized)
}

func TestLoginRateLimit(t *testing.T) {
	e := newEnv(t, envOpts{limiter: auth.NewRateLimiter(2, time.Hour, nil)})
	for range 2 {
		expectStatus(t, e.doJSON(e.client, http.MethodPost, "/api/login", passwordRequest{Password: "x"}), http.StatusConflict)
	}
	resp := e.doJSON(e.client, http.MethodPost, "/api/login", passwordRequest{Password: testPassword})
	expectError(t, resp, http.StatusTooManyRequests, "rate_limited")
	if resp.Header.Get("Retry-After") != "3600" {
		t.Errorf("Retry-After = %q", resp.Header.Get("Retry-After"))
	}
	expectError(t, e.doJSON(e.client, http.MethodPost, "/api/setup", passwordRequest{Password: testPassword}), http.StatusTooManyRequests, "rate_limited")
}

func TestPasswordRateLimit(t *testing.T) {
	e := newEnv(t, envOpts{limiter: auth.NewRateLimiter(1, time.Hour, nil)})
	e.setup() // spends the only attempt
	expectError(t, e.doJSON(e.client, http.MethodPost, "/api/password", changePasswordRequest{}), http.StatusTooManyRequests, "rate_limited")
}

func TestKDFSemaphore429(t *testing.T) {
	kdf := auth.NewKDFLimiter(1, 0)
	e := newEnv(t, envOpts{kdf: kdf})
	e.setup()
	release, err := kdf.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	resp := e.doJSON(e.newClient(), http.MethodPost, "/api/login", passwordRequest{Password: testPassword})
	expectError(t, resp, http.StatusTooManyRequests, "busy")
	if resp.Header.Get("Retry-After") == "" {
		t.Error("Retry-After missing")
	}
	expectError(t, e.doJSON(e.client, http.MethodPost, "/api/password", changePasswordRequest{CurrentPassword: testPassword, NewPassword: "new password!"}), http.StatusTooManyRequests, "busy")
	release()
	e.login(e.newClient())

	e2 := newEnv(t, envOpts{kdf: kdf})
	release, _ = kdf.Acquire(t.Context())
	expectError(t, e2.doJSON(e2.client, http.MethodPost, "/api/setup", passwordRequest{Password: testPassword}), http.StatusTooManyRequests, "busy")
	release()
}

func TestNotFoundAndMethods(t *testing.T) {
	e := newEnv(t, envOpts{})
	e.setup()
	expectError(t, e.do(http.MethodGet, "/api/nope", nil, nil), http.StatusNotFound, "not_found")
	expectError(t, e.do(http.MethodGet, "/api/", nil, nil), http.StatusNotFound, "not_found")
	expectError(t, e.do(http.MethodPut, "/api/media", nil, nil), http.StatusNotFound, "not_found")
	expectError(t, e.do(http.MethodPost, "/library", nil, nil), http.StatusMethodNotAllowed, "method_not_allowed")
	for _, p := range []string{"/thumb", "/content", ""} {
		expectError(t, e.do(http.MethodGet, "/api/media/not-a-uuid"+p, nil, nil), http.StatusNotFound, "not_found")
		expectError(t, e.do(http.MethodGet, "/api/media/"+catalog.NewID()+p, nil, nil), http.StatusNotFound, "not_found")
	}
	expectError(t, e.do(http.MethodDelete, "/api/media/"+catalog.NewID(), nil, nil), http.StatusNotFound, "not_found")
	expectError(t, e.do(http.MethodDelete, "/api/media/x", nil, nil), http.StatusNotFound, "not_found")
}

func TestContentRangeAndTypes(t *testing.T) {
	e := newEnv(t, envOpts{})
	e.setup()
	content := make([]byte, 200_000) // several chunks
	_, _ = rand.Read(content)
	for _, tt := range []struct {
		kind catalog.Kind
		mime string
	}{
		{catalog.KindVideo, "video/mp4"},
		{catalog.KindImage, "image/jpeg"},
		{catalog.KindImage, "image/png"},
		{catalog.KindImage, "image/webp"},
		{catalog.KindImage, "image/avif"},
		{catalog.KindGIF, "image/gif"},
		{catalog.KindText, "text/plain; charset=utf-8"},
	} {
		t.Run(tt.mime, func(t *testing.T) {
			it := e.addItem(tt.kind, tt.mime, content)
			path := "/api/media/" + it.ID + "/content"

			resp := e.do(http.MethodGet, path, nil, nil)
			expectStatus(t, resp, http.StatusOK)
			body, _ := io.ReadAll(resp.Body)
			if !bytes.Equal(body, content) {
				t.Fatal("content mismatch")
			}
			h := resp.Header
			if h.Get("Content-Type") != tt.mime || h.Get("Content-Disposition") != "inline" ||
				h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Accept-Ranges") != "bytes" ||
				h.Get("Content-Length") != fmt.Sprint(len(content)) {
				t.Errorf("headers: %v", h)
			}

			for _, r := range []struct {
				header     string
				start, end int
			}{
				{"bytes=0-0", 0, 0},
				{"bytes=65530-65545", 65530, 65545}, // crosses a chunk boundary
				{"bytes=150000-", 150000, len(content) - 1},
				{"bytes=-100", len(content) - 100, len(content) - 1},
			} {
				resp := e.do(http.MethodGet, path, nil, http.Header{"Range": {r.header}})
				expectStatus(t, resp, http.StatusPartialContent)
				want := fmt.Sprintf("bytes %d-%d/%d", r.start, r.end, len(content))
				if got := resp.Header.Get("Content-Range"); got != want {
					t.Errorf("%s: Content-Range %q, want %q", r.header, got, want)
				}
				if resp.Header.Get("Content-Type") != tt.mime {
					t.Errorf("%s: Content-Type %q", r.header, resp.Header.Get("Content-Type"))
				}
				body, _ := io.ReadAll(resp.Body)
				if !bytes.Equal(body, content[r.start:r.end+1]) {
					t.Errorf("%s: body mismatch", r.header)
				}
			}
			resp = e.do(http.MethodGet, path, nil, http.Header{"Range": {"bytes=999999-"}})
			expectStatus(t, resp, http.StatusRequestedRangeNotSatisfiable)

			resp = e.do(http.MethodHead, path, nil, nil)
			expectStatus(t, resp, http.StatusOK)
			if resp.Header.Get("Content-Length") != fmt.Sprint(len(content)) {
				t.Errorf("HEAD Content-Length %q", resp.Header.Get("Content-Length"))
			}

			resp = e.do(http.MethodGet, "/api/media/"+it.ID+"/thumb", nil, nil)
			expectStatus(t, resp, http.StatusOK)
			thumb, _ := io.ReadAll(resp.Body)
			if resp.Header.Get("Content-Type") != "image/jpeg" || string(thumb) != "thumb of "+it.ID {
				t.Errorf("thumb: %q %q", resp.Header.Get("Content-Type"), thumb)
			}
			expectStatus(t, e.do(http.MethodHead, "/api/media/"+it.ID+"/thumb", nil, nil), http.StatusOK)
		})
	}
}

func TestSetThumbErrors(t *testing.T) {
	e := newEnv(t, envOpts{})
	e.setup()
	video := e.addItem(catalog.KindVideo, "video/mp4", []byte("not really a video"))
	image := e.addItem(catalog.KindImage, "image/png", []byte("x"))
	put := func(id, body string) *response {
		return e.do(http.MethodPut, "/api/media/"+id+"/thumb", strings.NewReader(body), nil)
	}
	for _, body := range []string{`{}`, `{"position_sec": null}`, `{"position_sec": -1}`, `{"position_sec": 1e300}`} {
		expectError(t, put(video.ID, body), http.StatusBadRequest, "invalid_input")
	}
	expectError(t, put(video.ID, `{"position_sec": "1"}`), http.StatusBadRequest, "bad_request")
	expectError(t, put(image.ID, `{"position_sec": 0}`), http.StatusBadRequest, "invalid_input")
	expectError(t, put(catalog.NewID(), `{"position_sec": 0}`), http.StatusNotFound, "not_found")
	expectError(t, put("not-a-uuid", `{"position_sec": 0}`), http.StatusNotFound, "not_found")

	// A failed render keeps the old thumbnail.
	expectError(t, put(video.ID, `{"position_sec": 0}`), http.StatusInternalServerError, "internal")
	if got := e.get("/api/media/" + video.ID + "/thumb"); string(got) != "thumb of "+video.ID {
		t.Errorf("thumbnail after failure: %q", got)
	}
	e.assertNoLeftovers()
}

// newBlockingFFmpeg returns a stand-in for ffmpeg that creates a marker file
// and then hangs until it is killed.
func newBlockingFFmpeg(t *testing.T) (bin, marker string) {
	t.Helper()
	dir := t.TempDir()
	bin, marker = filepath.Join(dir, "ffmpeg"), filepath.Join(dir, "started")
	script := "#!/bin/sh\n: > '" + marker + "'\nexec /bin/sleep 60\n"
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil { //nolint:gosec // must be executable
		t.Fatal(err)
	}
	return bin, marker
}

func TestSetThumbStopsOnLock(t *testing.T) {
	bin, marker := newBlockingFFmpeg(t)
	e := newEnv(t, envOpts{ffmpeg: bin})
	e.setup()
	it := e.addItem(catalog.KindVideo, "video/mp4", []byte("x"))
	go func() {
		// Locks after the deadline as well, so that the request always ends.
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if _, err := os.Stat(marker); err == nil {
				break
			}
		}
		e.vault.Lock()
	}()
	expectError(t, e.doJSON(e.client, http.MethodPut, "/api/media/"+it.ID+"/thumb", map[string]any{"position_sec": 0}), http.StatusUnauthorized, "unauthorized")
	if _, err := os.Stat(marker); err != nil {
		t.Error("ffmpeg was not started")
	}
	e.assertNoLeftovers()
}

func TestContentIntegrityErrors(t *testing.T) {
	e := newEnv(t, envOpts{})
	e.setup()

	// Size in the catalog differs from the authenticated file size.
	it := e.addItem(catalog.KindImage, "image/png", []byte("12345"))
	other := e.addItem(catalog.KindImage, "image/png", []byte("1234"))
	if err := os.Rename(filepath.Join(e.dataDir, catalog.MediaDir, other.ID+catalog.MediaExt), filepath.Join(e.dataDir, catalog.MediaDir, it.ID+catalog.MediaExt)); err != nil {
		t.Fatal(err)
	}
	// The swapped file is bound to the other ID and fails authentication.
	expectError(t, e.do(http.MethodGet, "/api/media/"+it.ID+"/content", nil, nil), http.StatusInternalServerError, "internal")
	expectError(t, e.do(http.MethodGet, "/api/media/"+other.ID+"/content", nil, nil), http.StatusNotFound, "not_found")

	// Tampered thumbnail.
	if err := os.WriteFile(filepath.Join(e.dataDir, catalog.ThumbsDir, it.ID+catalog.ThumbExt), []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	expectError(t, e.do(http.MethodGet, "/api/media/"+it.ID+"/thumb", nil, nil), http.StatusInternalServerError, "internal")
	if err := os.Remove(filepath.Join(e.dataDir, catalog.ThumbsDir, it.ID+catalog.ThumbExt)); err != nil {
		t.Fatal(err)
	}
	expectError(t, e.do(http.MethodGet, "/api/media/"+it.ID+"/thumb", nil, nil), http.StatusNotFound, "not_found")

	// Authentic file, but the catalog claims another size.
	sized := e.addItem(catalog.KindImage, "image/png", []byte("abc"))
	if err := e.vault.Use(func(u auth.Unlocked) error {
		_, err := u.Store.Delete(sized.ID)
		if err != nil {
			return err
		}
		sized.SizeBytes = 99
		_, err = u.Store.Add(sized)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	expectError(t, e.do(http.MethodGet, "/api/media/"+sized.ID+"/content", nil, nil), http.StatusInternalServerError, "internal")
}

func TestContentStreamStopsOnLock(t *testing.T) {
	e := newEnv(t, envOpts{})
	e.setup()
	content := make([]byte, 32<<20)
	it := e.addItem(catalog.KindVideo, "video/mp4", content)
	resp := e.stream(http.MethodGet, "/api/media/"+it.ID+"/content")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if _, err := io.ReadFull(resp.Body, make([]byte, 1024)); err != nil {
		t.Fatal(err)
	}
	e.vault.Lock()
	n, err := io.Copy(io.Discard, resp.Body)
	if err == nil && n+1024 == int64(len(content)) {
		t.Fatal("stream completed after lock")
	}
}

func TestListPatchDelete(t *testing.T) {
	e := newEnv(t, envOpts{})
	e.setup()
	list := readJSON[mediaListResponse](t, e.do(http.MethodGet, "/api/media", nil, nil))
	if list.Items == nil || len(list.Items) != 0 {
		t.Fatalf("empty list: %+v", list)
	}
	it := e.addItem(catalog.KindImage, "image/png", []byte("x"))
	list = readJSON[mediaListResponse](t, e.do(http.MethodGet, "/api/media", nil, nil))
	if len(list.Items) != 1 || list.Items[0].ID != it.ID {
		t.Fatalf("list: %+v", list)
	}

	path := "/api/media/" + it.ID
	resp := e.doJSON(e.client, http.MethodPatch, path, map[string]any{"title": "  New Title ", "tags": map[string][]string{"genres": {"Drama", "Drama"}}})
	expectStatus(t, resp, http.StatusOK)
	got := readJSON[catalog.Item](t, resp)
	if got.Title != "New Title" || len(got.Tags["genres"]) != 1 {
		t.Fatalf("patched: %+v", got)
	}
	// Absent fields stay; an empty object clears the tags.
	got = readJSON[catalog.Item](t, e.doJSON(e.client, http.MethodPatch, path, map[string]any{"tags": map[string][]string{}}))
	if got.Title != "New Title" || len(got.Tags) != 0 {
		t.Fatalf("cleared tags: %+v", got)
	}
	expectError(t, e.doJSON(e.client, http.MethodPatch, path, map[string]any{"title": strings.Repeat("x", catalog.MaxTitleLen+1)}), http.StatusBadRequest, "invalid_input")
	expectError(t, e.doJSON(e.client, http.MethodPatch, path, map[string]any{"tags": map[string][]string{"": {"x"}}}), http.StatusBadRequest, "invalid_input")
	expectError(t, e.doJSON(e.client, http.MethodPatch, path, map[string]any{"kind": "video"}), http.StatusBadRequest, "bad_request")
	expectError(t, e.doJSON(e.client, http.MethodPatch, path, map[string]any{"tags": []string{"x"}}), http.StatusBadRequest, "bad_request")
	expectError(t, e.doJSON(e.client, http.MethodPatch, "/api/media/"+catalog.NewID(), map[string]any{"title": "x"}), http.StatusNotFound, "not_found")
	expectError(t, e.doJSON(e.client, http.MethodPatch, "/api/media/nope", map[string]any{"title": "x"}), http.StatusNotFound, "not_found")

	expectStatus(t, e.do(http.MethodDelete, path, nil, nil), http.StatusNoContent)
	for _, sub := range []string{catalog.MediaDir, catalog.ThumbsDir} {
		if entries, _ := os.ReadDir(filepath.Join(e.dataDir, sub)); len(entries) != 0 {
			t.Errorf("%s not empty after delete", sub)
		}
	}
	expectError(t, e.do(http.MethodDelete, path, nil, nil), http.StatusNotFound, "not_found")
	if list := readJSON[mediaListResponse](t, e.do(http.MethodGet, "/api/media", nil, nil)); len(list.Items) != 0 {
		t.Fatalf("list after delete: %+v", list)
	}
}

func TestPasswordChangeHTTP(t *testing.T) {
	e := newEnv(t, envOpts{})
	e.setup()
	other := e.newClient()
	e.login(other)
	const newPassword = "brand new password"

	expectError(t, e.doJSON(e.client, http.MethodPost, "/api/password", changePasswordRequest{CurrentPassword: "wrong password", NewPassword: newPassword}), http.StatusBadRequest, "wrong_password")
	expectError(t, e.doJSON(e.client, http.MethodPost, "/api/password", changePasswordRequest{CurrentPassword: testPassword, NewPassword: "short"}), http.StatusBadRequest, "weak_password")
	expectError(t, e.do(http.MethodPost, "/api/password", strings.NewReader(`{"old":"x"}`), nil), http.StatusBadRequest, "bad_request")
	expectStatus(t, e.doJSON(e.client, http.MethodPost, "/api/password", changePasswordRequest{CurrentPassword: testPassword, NewPassword: newPassword}), http.StatusNoContent)

	expectStatus(t, e.do(http.MethodGet, "/api/media", nil, nil), http.StatusOK)
	expectStatus(t, e.request(other, http.MethodGet, "/api/media", nil, nil), http.StatusUnauthorized)
	expectError(t, e.doJSON(other, http.MethodPost, "/api/login", passwordRequest{Password: testPassword}), http.StatusUnauthorized, "wrong_password")
	expectStatus(t, e.doJSON(other, http.MethodPost, "/api/login", passwordRequest{Password: newPassword}), http.StatusOK)
}

func TestAutoLockAfterSessionExpiry(t *testing.T) {
	e := newEnv(t, envOpts{ttl: time.Hour})
	e.setup()
	e.clock.Advance(59 * time.Minute)
	expectStatus(t, e.do(http.MethodGet, "/api/media", nil, nil), http.StatusOK) // activity
	e.clock.Advance(59 * time.Minute)
	e.vault.Sweep()
	if !e.vault.Unlocked() {
		t.Fatal("locked although the session was active recently")
	}
	// Status checks do not count as activity.
	expectStatus(t, e.do(http.MethodGet, "/api/status", nil, nil), http.StatusOK)
	e.clock.Advance(time.Minute)
	e.vault.Sweep()
	if e.vault.Unlocked() {
		t.Fatal("vault still unlocked after the last session expired")
	}
	expectError(t, e.do(http.MethodGet, "/api/media", nil, nil), http.StatusUnauthorized, "unauthorized")
	if st := readJSON[statusResponse](t, e.do(http.MethodGet, "/api/status", nil, nil)); st.Authenticated {
		t.Fatal("status still authenticated")
	}
}

func TestAutoLockAfterLastJob(t *testing.T) {
	ffprobe, release := sleepyFFprobe(t)
	e := newEnv(t, envOpts{ffprobe: ffprobe})
	e.setup()
	resp := e.upload(e.client, part{name: "file", filename: "x.bin", data: bytes.Repeat([]byte("dat\x00"), 1000)})
	expectStatus(t, resp, http.StatusAccepted)
	job := readJSON[uploadResponse](t, resp)
	e.waitJob(job.JobID, func(j media.Job) bool { return j.State == media.StateProcessing })
	done := e.doneChan()

	// The session ends, but the job keeps the vault unlocked.
	expectStatus(t, e.do(http.MethodPost, "/api/logout", nil, nil), http.StatusNoContent)
	e.clock.Advance(2 * time.Hour)
	e.vault.Sweep()
	if !e.vault.Unlocked() {
		t.Fatal("vault locked while a job is processing")
	}

	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e.waitJob(job.JobID, func(j media.Job) bool { return !j.State.Active() })
	e.waitLocked(done)
	if e.vault.Unlocked() {
		t.Fatal("vault unlocked after the last job finished")
	}
	e.assertNoLeftovers()
}

func TestManualLockCancelsProcessingJob(t *testing.T) {
	ffprobe, _ := sleepyFFprobe(t)
	e := newEnv(t, envOpts{ffprobe: ffprobe})
	e.setup()
	resp := e.upload(e.client, part{name: "title", data: []byte("t")}, part{name: "file", filename: "x.bin", data: bytes.Repeat([]byte("dat\x00"), 50_000)})
	expectStatus(t, resp, http.StatusAccepted)
	job := readJSON[uploadResponse](t, resp)
	e.waitJob(job.JobID, func(j media.Job) bool { return j.State == media.StateProcessing })

	resp = e.do(http.MethodPost, "/api/lock", nil, nil)
	expectStatus(t, resp, http.StatusNoContent)
	if c := resp.Header.Get("Set-Cookie"); !strings.Contains(c, "Max-Age=0") {
		t.Errorf("cookie not cleared: %q", c)
	}
	if j, _ := e.jobs.Get(job.JobID); j.State != media.StateCanceled {
		t.Errorf("job after lock: %+v", j)
	}
	if e.vault.Unlocked() {
		t.Fatal("vault unlocked after lock")
	}
	e.assertNoLeftovers()
	expectError(t, e.do(http.MethodGet, "/api/media", nil, nil), http.StatusUnauthorized, "unauthorized")
}

func TestManualLockCancelsUploadInProgress(t *testing.T) {
	e := newEnv(t, envOpts{})
	e.setup()
	other := e.newClient()
	e.login(other)

	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	statusc := make(chan int, 1) // 0 if the request failed
	go func() {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, e.ts.URL+"/api/upload", pr)
		req.Header.Set("Origin", testOrigin)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		resp, err := e.client.Do(req)
		if err != nil {
			statusc <- 0
			return
		}
		resp.Body.Close()
		statusc <- resp.StatusCode
	}()
	if err := mw.WriteField("upload_id", "upload-1"); err != nil {
		t.Fatal(err)
	}
	fw, err := mw.CreateFormFile("file", "Secret-Name.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(bytes.Repeat([]byte("x"), 300_000)); err != nil {
		t.Fatal(err)
	}
	var jobID string
	ch, unsubscribe := e.jobs.Subscribe()
	for jobID == "" {
		for _, j := range e.jobs.List() {
			if j.State == media.StateUploading && j.BytesReceived > 0 {
				jobID = j.ID
				if j.UploadID != "upload-1" {
					t.Errorf("upload ID of running upload: %q", j.UploadID)
				}
			}
		}
		if jobID == "" {
			<-ch
		}
	}
	unsubscribe()

	// Lock from the other device while the upload is still streaming.
	expectStatus(t, e.request(other, http.MethodPost, "/api/lock", nil, nil), http.StatusNoContent)
	if j, _ := e.jobs.Get(jobID); j.State != media.StateCanceled {
		t.Errorf("job after lock: %+v", j)
	}
	e.assertNoLeftovers()
	// The client notices once it sends more data.
	go func() {
		_, _ = fw.Write(bytes.Repeat([]byte("x"), 1<<20))
		_ = pw.CloseWithError(io.ErrUnexpectedEOF)
	}()
	if status := <-statusc; status != 0 && status != http.StatusConflict && status != http.StatusBadRequest {
		t.Errorf("upload response %d", status)
	}
	e.assertNoLeftovers()
}

func TestUploadSizeLimit(t *testing.T) {
	e := newEnv(t, envOpts{maxUpload: 4096})
	e.setup()
	big := bytes.Repeat([]byte("z"), 10_000)

	// Known length: rejected before reading the body.
	resp := e.upload(e.client, part{name: "file", filename: "a.bin", data: big})
	expectError(t, resp, http.StatusRequestEntityTooLarge, "too_large")

	// Unknown length (chunked): rejected while streaming.
	body, ctype := multipartBody(t, part{name: "file", filename: "a.bin", data: big})
	resp = e.do(http.MethodPost, "/api/upload", io.MultiReader(body), http.Header{"Content-Type": {ctype}})
	expectError(t, resp, http.StatusRequestEntityTooLarge, "too_large")

	// Oversized field before the file.
	body, ctype = multipartBody(t, part{name: "title", data: big})
	resp = e.do(http.MethodPost, "/api/upload", io.MultiReader(body), http.Header{"Content-Type": {ctype}})
	expectError(t, resp, http.StatusRequestEntityTooLarge, "too_large")

	for _, j := range e.jobs.List() {
		if j.State != media.StateCanceled {
			t.Errorf("job %+v", j)
		}
	}
	e.assertNoLeftovers()

	expectStatus(t, e.upload(e.client, part{name: "file", filename: "a.bin", data: big[:1000]}), http.StatusAccepted)
}

func TestUploadValidation(t *testing.T) {
	e := newEnv(t, envOpts{})
	e.setup()
	file := part{name: "file", filename: "clip.mp4", data: []byte("dat\x00")}

	expectError(t, e.doJSON(e.client, http.MethodPost, "/api/upload", map[string]string{"x": "y"}), http.StatusBadRequest, "bad_request")
	for name, parts := range map[string][]part{
		"missing file":        {{name: "title", data: []byte("x")}},
		"two files":           {file, file},
		"unknown field":       {{name: "filename", data: []byte("x")}, file},
		"duplicate field":     {{name: "title", data: []byte("a")}, {name: "title", data: []byte("b")}, file},
		"bad tags":            {{name: "tags", data: []byte(`["a"]`)}, file},
		"bad tags after file": {file, {name: "tags", data: []byte(`{"a": "b"}`)}},
		"bad bool":            {{name: "downscale_720p", data: []byte("maybe")}, file},
		"empty upload ID":     {{name: "upload_id"}, file},
		"bad upload ID":       {{name: "upload_id", data: []byte("a b")}, file},
		"long upload ID":      {{name: "upload_id", data: bytes.Repeat([]byte("x"), 65)}, file},
		"late upload ID":      {file, {name: "upload_id", data: []byte("x")}},
		"long title":          {{name: "title", data: bytes.Repeat([]byte("x"), catalog.MaxTitleLen+1)}, file},
		"huge title field":    {{name: "title", data: bytes.Repeat([]byte("x"), maxFieldBytes+1)}, file},
	} {
		t.Run(name, func(t *testing.T) {
			expectError(t, e.upload(e.client, parts...), http.StatusBadRequest, "invalid_input")
		})
	}
	// Malformed multipart body.
	expectError(t, e.do(http.MethodPost, "/api/upload", strings.NewReader("--b\r\nbroken"), http.Header{"Content-Type": {"multipart/form-data; boundary=b"}}), http.StatusBadRequest, "bad_request")
	e.assertNoLeftovers()

	// Fields after the file, all options set.
	resp := e.upload(e.client, file,
		part{name: "title", data: []byte("My clip")},
		part{name: "tags", data: []byte(`{"genres": ["Drama"]}`)},
		part{name: "downscale_720p", data: []byte("true")},
	)
	expectStatus(t, resp, http.StatusAccepted)
	up := readJSON[uploadResponse](t, resp)
	if up.JobID == "" || up.Job.ID != up.JobID || up.Job.State != media.StateQueued || up.Job.BytesReceived != 4 {
		t.Fatalf("upload response: %+v", up)
	}
	// With the fake ffprobe the job fails, generically.
	j := e.waitJob(up.JobID, func(j media.Job) bool { return !j.State.Active() })
	if j.State != media.StateFailed || j.Error == "" {
		t.Errorf("job: %+v", j)
	}
	jobs := readJSON[jobsResponse](t, e.do(http.MethodGet, "/api/jobs", nil, nil))
	found := false
	for _, jj := range jobs.Jobs {
		found = found || jj.ID == up.JobID
	}
	if !found {
		t.Errorf("job missing from list: %+v", jobs)
	}
	e.assertNoLeftovers()
}

func TestJobsEmptyList(t *testing.T) {
	e := newEnv(t, envOpts{})
	e.setup()
	resp := e.do(http.MethodGet, "/api/jobs", nil, nil)
	expectStatus(t, resp, http.StatusOK)
	if b, _ := io.ReadAll(resp.Body); strings.TrimSpace(string(b)) != `{"jobs":[]}` {
		t.Errorf("body %s", b)
	}
}

type sseEvent struct {
	name, data string
}

func readEvents(r io.Reader) <-chan sseEvent {
	ch := make(chan sseEvent, 64)
	go func() {
		defer close(ch)
		sc := bufio.NewScanner(r)
		var ev sseEvent
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if ev.name != "" {
					ch <- ev
				}
				ev = sseEvent{}
			case strings.HasPrefix(line, "event: "):
				ev.name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				ev.data = strings.TrimPrefix(line, "data: ")
			}
		}
	}()
	return ch
}

func nextEvent(t *testing.T, ch <-chan sseEvent) sseEvent {
	t.Helper()
	select {
	case ev, ok := <-ch:
		if !ok {
			t.Fatal("event stream closed")
		}
		return ev
	case <-time.After(30 * time.Second):
		t.Fatal("no event")
	}
	return sseEvent{}
}

func TestJobEvents(t *testing.T) {
	e := newEnv(t, envOpts{})
	e.setup()
	resp := e.stream(http.MethodGet, "/api/jobs/events")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	if resp.Header.Get("Cache-Control") != noStore {
		t.Error("event stream cacheable")
	}
	events := readEvents(resp.Body)
	if ev := nextEvent(t, events); ev.name != "jobs" || ev.data != `{"jobs":[]}` {
		t.Fatalf("initial event %+v", ev)
	}

	up := readJSON[uploadResponse](t, e.upload(e.newClientLoggedIn(), part{name: "file", filename: "a", data: []byte("abc\x00")}))
	for {
		ev := nextEvent(t, events)
		if ev.name != "jobs" {
			t.Fatalf("event %+v", ev)
		}
		if strings.Contains(ev.data, up.JobID) && strings.Contains(ev.data, `"state":"failed"`) {
			break
		}
	}

	e.vault.Lock()
	for {
		ev := nextEvent(t, events)
		if ev.name == "end" {
			if ev.data != `{"reason":"locked"}` {
				t.Errorf("end event %+v", ev)
			}
			break
		}
	}
	if _, ok := <-events; ok {
		t.Error("stream still open after end event")
	}
}

func (e *env) newClientLoggedIn() *http.Client {
	c := e.newClient()
	e.login(c)
	return c
}

func TestJobEventsSessionEnd(t *testing.T) {
	e := newEnv(t, envOpts{keepalive: 20 * time.Millisecond})
	e.setup()
	other := e.newClientLoggedIn() // keeps the vault unlocked
	resp := e.stream(http.MethodGet, "/api/jobs/events")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	events := readEvents(resp.Body)
	nextEvent(t, events)
	expectStatus(t, e.do(http.MethodPost, "/api/logout", nil, nil), http.StatusNoContent)
	for {
		ev := nextEvent(t, events)
		if ev.name == "end" {
			if ev.data != `{"reason":"session_ended"}` {
				t.Errorf("end event %+v", ev)
			}
			break
		}
	}
	expectStatus(t, e.request(other, http.MethodGet, "/api/media", nil, nil), http.StatusOK)
}

func TestSPA(t *testing.T) {
	assets := fstest.MapFS{
		"index.html":             {Data: []byte("<!doctype html><title>app</title>")},
		"assets/index-AbC123.js": {Data: []byte("export {}")},
		"assets/font-x.woff2":    {Data: []byte("wOF2")},
		"assets/style-x.css":     {Data: []byte("body{}")},
		"assets/sub":             {Mode: fs.ModeDir | 0o755},
		"favicon.svg":            {Data: []byte("<svg/>")},
		"weird.unknownext":       {Data: []byte("?")},
		".gitkeep":               {Data: nil},
	}
	e := newEnv(t, envOpts{assets: assets})
	for _, tt := range []struct {
		path, ctype, body string
		status            int
		cache             string
	}{
		{"/", "text/html; charset=utf-8", "<!doctype html><title>app</title>", 200, noStore},
		{"/index.html", "text/html; charset=utf-8", "<!doctype html><title>app</title>", 200, noStore},
		{"/library/item/123?x=1", "text/html; charset=utf-8", "<!doctype html><title>app</title>", 200, noStore},
		{"/.gitkeep", "text/html; charset=utf-8", "<!doctype html><title>app</title>", 200, noStore},
		{"/assets/index-AbC123.js", "text/javascript; charset=utf-8", "export {}", 200, "public, max-age=31536000, immutable"},
		{"/assets/style-x.css", "text/css; charset=utf-8", "body{}", 200, "public, max-age=31536000, immutable"},
		{"/assets/font-x.woff2", "font/woff2", "wOF2", 200, "public, max-age=31536000, immutable"},
		{"/assets/missing.js", "text/plain; charset=utf-8", "404 page not found\n", 404, noStore},
		{"/assets/sub", "text/plain; charset=utf-8", "404 page not found\n", 404, noStore},
		{"/favicon.svg", "image/svg+xml", "<svg/>", 200, noStore},
		{"/weird.unknownext", "application/octet-stream", "?", 200, noStore},
		{"/../../etc/passwd", "text/html; charset=utf-8", "<!doctype html><title>app</title>", 200, noStore},
	} {
		resp := e.do(http.MethodGet, tt.path, nil, nil)
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != tt.status || resp.Header.Get("Content-Type") != tt.ctype || string(body) != tt.body || resp.Header.Get("Cache-Control") != tt.cache {
			t.Errorf("%s: %d %q %q %q", tt.path, resp.StatusCode, resp.Header.Get("Content-Type"), body, resp.Header.Get("Cache-Control"))
		}
	}
}

func TestSPANotBuilt(t *testing.T) {
	e := newEnv(t, envOpts{assets: fstest.MapFS{".gitkeep": {}}})
	resp := e.do(http.MethodGet, "/", nil, nil)
	expectStatus(t, resp, http.StatusOK)
	if b, _ := io.ReadAll(resp.Body); !bytes.Contains(b, []byte("not built")) {
		t.Errorf("body %s", b)
	}
	// The embedded build works either way.
	if _, err := embeddedDist().Open("."); err != nil {
		t.Fatal(err)
	}
	e2 := newEnv(t, envOpts{})
	expectStatus(t, e2.do(http.MethodGet, "/", nil, nil), http.StatusOK)
}

func TestParseTags(t *testing.T) {
	got, err := ParseTags(` {"actors": [" Alice ", "Bob", "Alice"], " genres ": ["Drama"]} `)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || len(got["actors"]) != 2 || got["genres"][0] != "Drama" {
		t.Errorf("got %v", got)
	}
	if got, err := ParseTags("  "); got != nil || err != nil {
		t.Errorf("empty: %v %v", got, err)
	}
	for _, bad := range []string{`null`, `[]`, `"x"`, `{"a": "b"}`, `{"a": [1]}`, `{} {}`, `{`, `{"": ["x"]}`, `{"a": [""]}`} {
		if _, err := ParseTags(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

func TestParseBool(t *testing.T) {
	for _, tt := range []struct {
		in   string
		want bool
	}{{"", false}, {"0", false}, {"false", false}, {"off", false}, {"no", false}, {"1", true}, {"TRUE", true}, {" on ", true}, {"yes", true}} {
		if got, err := parseBool(tt.in); err != nil || got != tt.want {
			t.Errorf("%q: %v %v", tt.in, got, err)
		}
	}
	if _, err := parseBool("2"); err == nil {
		t.Error("2 accepted")
	}
}
