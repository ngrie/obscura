package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func envMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadConfigDefaults(t *testing.T) {
	c, err := loadConfig(envMap(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.listenAddr != ":8080" || c.origin != "http://localhost:8080" || c.sessionTTL != 12*time.Hour ||
		c.maxUpload != 4<<30 || c.workers != 1 || c.trustedProxies != nil || !filepath.IsAbs(c.dataDir) || !filepath.IsAbs(c.workDir) {
		t.Errorf("defaults: %+v", c)
	}
}

func TestLoadConfig(t *testing.T) {
	c, err := loadConfig(envMap(map[string]string{
		"OBSCURA_LISTEN_ADDR":     "127.0.0.1:9000",
		"OBSCURA_ORIGIN":          "https://obscura.example.com",
		"OBSCURA_DATA_DIR":        "/srv/data",
		"OBSCURA_WORK_DIR":        "/work",
		"OBSCURA_SESSION_TTL":     "30m",
		"OBSCURA_MAX_UPLOAD":      "512M",
		"OBSCURA_WORKERS":         "2",
		"OBSCURA_TRUSTED_PROXIES": "172.16.0.0/12",
		"OBSCURA_LOG_LEVEL":       "debug",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c.listenAddr != "127.0.0.1:9000" || c.dataDir != "/srv/data" || c.workDir != "/work" || c.sessionTTL != 30*time.Minute ||
		c.maxUpload != 512<<20 || c.workers != 2 || len(c.trustedProxies) != 1 || c.logLevel.String() != "DEBUG" {
		t.Errorf("config: %+v", c)
	}
	for key, bad := range map[string]string{
		"OBSCURA_ORIGIN":          "http://obscura.example.com",
		"OBSCURA_SESSION_TTL":     "10s",
		"OBSCURA_MAX_UPLOAD":      "lots",
		"OBSCURA_WORKERS":         "0",
		"OBSCURA_TRUSTED_PROXIES": "nonsense",
		"OBSCURA_LOG_LEVEL":       "chatty",
	} {
		if _, err := loadConfig(envMap(map[string]string{key: bad})); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%s=%s: %v", key, bad, err)
		}
	}
}

func TestParseSize(t *testing.T) {
	for _, tt := range []struct {
		in   string
		want int64
	}{
		{"1", 1},
		{"1024", 1024},
		{"1K", 1 << 10},
		{"1k", 1 << 10},
		{"512M", 512 << 20},
		{"4G", 4 << 30},
		{"4GB", 4 << 30},
		{"4GiB", 4 << 30},
		{"2T", 2 << 40},
		{" 3g ", 3 << 30},
		{"100B", 100},
	} {
		if got, err := parseSize(tt.in); err != nil || got != tt.want {
			t.Errorf("%q: %d %v", tt.in, got, err)
		}
	}
	for _, bad := range []string{"", "0", "-1", "G", "1.5G", "1P", "abc", "9999999999T"} {
		if _, err := parseSize(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestRun(t *testing.T) {
	for _, bin := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(bin); err != nil {
			if os.Getenv("OBSCURA_REQUIRE_FFMPEG") == "1" {
				t.Fatalf("%s not installed", bin)
			}
			t.Skipf("%s not installed", bin)
		}
	}
	t.Setenv("TMPDIR", os.Getenv("TMPDIR")) // run changes it; restore afterwards
	dir := t.TempDir()
	env := envMap(map[string]string{
		"OBSCURA_LISTEN_ADDR": "127.0.0.1:0",
		"OBSCURA_ORIGIN":      "http://localhost:8080",
		"OBSCURA_DATA_DIR":    filepath.Join(dir, "data"),
		"OBSCURA_WORK_DIR":    filepath.Join(dir, "work"),
		"OBSCURA_LOG_LEVEL":   "debug",
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ready := make(chan net.Addr, 1)
	var logs bytes.Buffer
	errc := make(chan error, 1)
	go func() { errc <- run(ctx, env, &logs, ready) }()

	var addr net.Addr
	select {
	case addr = <-ready:
	case err := <-errc:
		t.Fatal(err)
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr.String()+"/api/status", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var st map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&st)
	resp.Body.Close()
	if st["initialized"] != false {
		t.Errorf("status: %v", st)
	}
	for _, sub := range []string{"data/media", "data/thumbs", "data/tmp", "work"} {
		fi, err := os.Stat(filepath.Join(dir, sub))
		if err != nil || fi.Mode().Perm() != 0o700 {
			t.Errorf("%s: %v %v", sub, fi, err)
		}
	}
	if os.Getenv("TMPDIR") != filepath.Join(dir, "work") {
		t.Errorf("TMPDIR = %q", os.Getenv("TMPDIR"))
	}

	cancel()
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), `"msg":"stopped"`) || strings.Contains(logs.String(), dir) {
		t.Errorf("logs:\n%s", logs.String())
	}

	// Invalid configuration fails before anything starts.
	if err := run(t.Context(), envMap(map[string]string{"OBSCURA_WORKERS": "x"}), &logs, nil); err == nil {
		t.Error("invalid config accepted")
	}
}
