package media

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ngrie/obscura/internal/catalog"
	"github.com/ngrie/obscura/internal/cryptoio"
)

type testEnv struct {
	m       *Manager
	store   *catalog.Store
	dek     []byte
	dataDir string
	workDir string
}

// newTestEnv uses the real ffmpeg when withTools is set and otherwise a
// stand-in binary that does nothing, for tests of the job mechanics.
func newTestEnv(t *testing.T, withTools bool, tweak ...func(*Config)) *testEnv {
	t.Helper()
	e := &testEnv{dek: cryptoio.NewKey(), dataDir: t.TempDir(), workDir: t.TempDir()}
	st, err := catalog.Create(e.dataDir, e.dek)
	if err != nil {
		t.Fatal(err)
	}
	e.store = st
	cfg := Config{DataDir: e.dataDir, WorkDir: e.workDir, Workers: 2}
	if !withTools {
		cfg.FFmpeg, cfg.FFprobe = "true", "true"
	}
	for _, f := range tweak {
		f(&cfg)
	}
	m, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.m = m
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
		st.Close()
	})
	return e
}

func (e *testEnv) dst() Destination { return Destination{Store: e.store, DEK: e.dek} }

func (e *testEnv) submit(t *testing.T, data []byte, opts Options) Job {
	t.Helper()
	u, err := e.m.BeginUpload(e.dst(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer u.Abort()
	for chunk := range slicesChunk(data, 50_000) {
		if _, err := u.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	j, err := u.Submit(opts)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func slicesChunk(b []byte, n int) func(func([]byte) bool) {
	return func(yield func([]byte) bool) {
		for len(b) > 0 {
			k := min(n, len(b))
			if !yield(b[:k]) {
				return
			}
			b = b[k:]
		}
	}
}

func (e *testEnv) wait(t *testing.T, id string) Job {
	t.Helper()
	return e.waitFor(t, id, func(j Job) bool { return !j.State.Active() })
}

func (e *testEnv) waitFor(t *testing.T, id string, cond func(Job) bool) Job {
	t.Helper()
	ch, unsub := e.m.Subscribe()
	defer unsub()
	timeout := time.After(3 * time.Minute)
	for {
		j, err := e.m.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if cond(j) {
			return j
		}
		select {
		case <-ch:
		case <-timeout:
			t.Fatalf("timeout waiting for job %s (state %s)", id, j.State)
		}
	}
}

func (e *testEnv) assertNoLeftovers(t *testing.T) {
	t.Helper()
	for _, dir := range []string{e.workDir, filepath.Join(e.dataDir, StagingDir)} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Errorf("%s not empty: %v", dir, entries)
		}
	}
	e.m.lb.mu.Lock()
	n := len(e.m.lb.inputs)
	e.m.lb.mu.Unlock()
	if n != 0 {
		t.Errorf("%d loopback inputs still registered", n)
	}
}

func TestCancelDuringUpload(t *testing.T) {
	e := newTestEnv(t, false)
	u, err := e.m.BeginUpload(e.dst(), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u.Write(bytes.Repeat([]byte("secret upload "), 10_000)); err != nil {
		t.Fatal(err)
	}
	j, err := e.m.Get(u.ID())
	if err != nil || j.State != StateUploading || j.BytesReceived != 140_000 {
		t.Fatalf("job %+v, %v", j, err)
	}
	if n := e.m.ActiveJobs(); n != 1 {
		t.Errorf("ActiveJobs = %d", n)
	}
	if entries, _ := os.ReadDir(filepath.Join(e.dataDir, StagingDir)); len(entries) != 1 {
		t.Errorf("staging entries: %v", entries)
	}

	e.m.CancelAll()

	j, _ = e.m.Get(u.ID())
	if j.State != StateCanceled || j.Error != "canceled" {
		t.Errorf("after cancel: %+v", j)
	}
	if _, err := u.Write([]byte("more")); !errors.Is(err, ErrCanceled) {
		t.Errorf("Write after cancel: %v", err)
	}
	if _, err := u.Submit(Options{}); !errors.Is(err, ErrCanceled) {
		t.Errorf("Submit after cancel: %v", err)
	}
	u.Abort()
	if n := e.m.ActiveJobs(); n != 0 {
		t.Errorf("ActiveJobs = %d", n)
	}
	e.assertNoLeftovers(t)
}

func TestAbortUpload(t *testing.T) {
	e := newTestEnv(t, false)
	u, err := e.m.BeginUpload(e.dst(), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u.Write([]byte("partial")); err != nil {
		t.Fatal(err)
	}
	u.Abort()
	u.Abort()
	if j, _ := e.m.Get(u.ID()); j.State != StateCanceled {
		t.Errorf("state %s", j.State)
	}
	if err := e.m.Cancel(u.ID()); err != nil {
		t.Errorf("Cancel of finished job: %v", err)
	}
	if err := e.m.Cancel(catalog.NewID()); !errors.Is(err, ErrNotFound) {
		t.Errorf("Cancel unknown: %v", err)
	}
	e.assertNoLeftovers(t)
}

func TestSubmitInvalidOptions(t *testing.T) {
	e := newTestEnv(t, false)
	for name, opts := range map[string]Options{
		"title":     {Title: strings.Repeat("x", catalog.MaxTitleLen+1)},
		"tags":      {Tags: map[string][]string{"": {"x"}}},
		"downscale": {Downscale: 480},
	} {
		u, err := e.m.BeginUpload(e.dst(), "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := u.Write([]byte("GIF89a")); err != nil {
			t.Fatal(err)
		}
		if _, err := u.Submit(opts); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
		if j, _ := e.m.Get(u.ID()); j.State != StateFailed || j.Error != "invalid input" {
			t.Errorf("%s: %+v", name, j)
		}
		u.Abort()
	}
	e.assertNoLeftovers(t)
}

func TestRejectedWithoutTools(t *testing.T) {
	e := newTestEnv(t, false)
	for _, data := range [][]byte{
		[]byte("<svg xmlns=\"http://www.w3.org/2000/svg\">\x00</svg>"),
		[]byte("%PDF-1.7\n"),
		bytes.Repeat([]byte("x"), MaxTextBytes+1),
		[]byte("II*\x00\x08\x00\x00\x00"),
		append(ftyp("heic", "mif1", "heic"), bytes.Repeat([]byte{0}, 100)...),
		nil,
		// Unknown data goes to the (stand-in) ffprobe, which finds nothing.
		bytes.Repeat([]byte("random data that is not a video\x00"), 100),
	} {
		j := e.wait(t, e.submit(t, data, Options{Title: "t"}).ID)
		if j.State != StateFailed || j.Error != "unsupported format" || j.ItemID != "" {
			t.Errorf("%.12q: %+v", data, j)
		}
	}
	if e.store.Len() != 0 {
		t.Error("catalog not empty")
	}
	e.assertNoLeftovers(t)
}

func TestTextUpload(t *testing.T) {
	e := newTestEnv(t, false)
	for name, data := range map[string][]byte{
		"plain":        []byte("Grüße\r\n\tan alle\n"),
		"with bom":     []byte("\xEF\xBB\xBFtext"),
		"html":         []byte("<!doctype html><script>alert(1)</script>"),
		"svg":          []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`),
		"bmp prefix":   []byte("BMW is a car maker"),
		"hls playlist": []byte("#EXTM3U\n"),
		"maximum size": bytes.Repeat([]byte("x"), MaxTextBytes),
	} {
		t.Run(name, func(t *testing.T) {
			j := e.wait(t, e.submit(t, data, Options{Title: "t"}).ID)
			if j.State != StateDone || j.Kind != catalog.KindText {
				t.Fatalf("job %+v", j)
			}
			it, err := e.store.Get(j.ItemID)
			if err != nil {
				t.Fatal(err)
			}
			if it.MimeType != "text/plain; charset=utf-8" || it.SizeBytes != int64(len(data)) {
				t.Errorf("item %+v", it)
			}
			if !bytes.Equal(e.decryptMedia(t, it.ID), data) {
				t.Error("text not stored bit-exact")
			}
			if _, err := os.Stat(e.store.ThumbPath(it.ID)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("thumbnail: %v", err)
			}
		})
	}
	e.assertNoLeftovers(t)
}

func TestSubscribeAndClose(t *testing.T) {
	e := newTestEnv(t, false)
	ch, unsub := e.m.Subscribe()
	ch2, _ := e.m.Subscribe()
	u, err := e.m.BeginUpload(e.dst(), "")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("no notification")
	}
	unsub()
	unsub()
	if _, ok := <-ch; ok {
		t.Error("channel not closed by unsubscribe")
	}

	if err := e.m.Close(); err != nil {
		t.Fatal(err)
	}
	if err := e.m.Close(); err != nil {
		t.Fatal(err)
	}
	for range ch2 { //nolint:revive // drain until closed
	}
	if j, _ := e.m.Get(u.ID()); j.State != StateCanceled {
		t.Errorf("open upload not canceled by Close: %+v", j)
	}
	if _, err := e.m.BeginUpload(e.dst(), ""); !errors.Is(err, ErrClosed) {
		t.Errorf("BeginUpload after Close: %v", err)
	}
	ch3, unsub3 := e.m.Subscribe()
	if _, ok := <-ch3; ok {
		t.Error("Subscribe after Close returned an open channel")
	}
	unsub3()
	e.assertNoLeftovers(t)
}

func TestBeginUploadValidation(t *testing.T) {
	e := newTestEnv(t, false)
	for _, d := range []Destination{{}, {Store: e.store}, {Store: e.store, DEK: []byte("short")}} {
		if _, err := e.m.BeginUpload(d, ""); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: %v", d, err)
		}
	}
}

func TestNewPreparesDirs(t *testing.T) {
	dataDir, workDir := t.TempDir(), t.TempDir()
	staging := filepath.Join(dataDir, StagingDir)
	stale := filepath.Join(workDir, catalog.NewID())
	foreign := filepath.Join(workDir, "not-a-job")
	for _, d := range []string{staging, stale, foreign} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(staging, catalog.NewID()+".venc"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := New(Config{DataDir: dataDir, WorkDir: workDir, FFmpeg: "true", FFprobe: "true"})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if entries, _ := os.ReadDir(staging); len(entries) != 0 {
		t.Errorf("staging not cleared: %v", entries)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Error("stale job dir survived")
	}
	if _, err := os.Stat(foreign); err != nil {
		t.Error("foreign dir removed")
	}
	if m.cfg.Workers != 1 || m.cfg.KeepFinished != 100 || m.cfg.ProbeTimeout != 2*time.Minute {
		t.Errorf("defaults: %+v", m.cfg)
	}

	if _, err := New(Config{DataDir: dataDir}); !errors.Is(err, ErrInvalid) {
		t.Errorf("missing work dir: %v", err)
	}
	if _, err := New(Config{DataDir: dataDir, WorkDir: workDir, FFmpeg: "obscura-no-such-ffmpeg"}); err == nil {
		t.Error("missing ffmpeg accepted")
	}
}

func TestPruneFinished(t *testing.T) {
	e := newTestEnv(t, false, func(c *Config) { c.KeepFinished = 2 })
	var ids []string
	for range 4 {
		u, err := e.m.BeginUpload(e.dst(), "")
		if err != nil {
			t.Fatal(err)
		}
		u.Abort()
		ids = append(ids, u.ID())
		time.Sleep(time.Millisecond) // distinct UpdatedAt
	}
	active, err := e.m.BeginUpload(e.dst(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer active.Abort()
	list := e.m.List()
	if len(list) != 3 {
		t.Fatalf("List has %d jobs", len(list))
	}
	if list[0].ID != ids[2] || list[1].ID != ids[3] || list[2].ID != active.ID() {
		t.Errorf("unexpected order or pruning: %+v", list)
	}
}

func TestConcurrentUploads(t *testing.T) {
	e := newTestEnv(t, false)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			u, err := e.m.BeginUpload(e.dst(), "")
			if err != nil {
				t.Error(err)
				return
			}
			defer u.Abort()
			if _, err := u.Write([]byte("<svg/>")); err != nil {
				t.Error(err)
				return
			}
			if i%2 == 0 {
				return
			}
			if _, err := u.Submit(Options{}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Go(func() { _ = e.m.List(); _ = e.m.ActiveJobs() })
	wg.Wait()
	for _, j := range e.m.List() {
		e.wait(t, j.ID)
	}
	if n := e.m.ActiveJobs(); n != 0 {
		t.Errorf("ActiveJobs = %d", n)
	}
	e.assertNoLeftovers(t)
}
