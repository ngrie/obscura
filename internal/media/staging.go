package media

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/ngrie/obscura/internal/catalog"
	"github.com/ngrie/obscura/internal/cryptoio"
	"github.com/ngrie/obscura/internal/fsutil"
)

// StagingDir is the subdirectory of the data dir that holds uploads while
// they wait for processing. Each staged file is encrypted with an ephemeral
// per-job key that only exists in memory, so leftovers after a crash are
// unreadable and are removed on the next start.
const StagingDir = "tmp"

func stagingPath(dataDir, jobID string) string {
	return filepath.Join(dataDir, StagingDir, jobID+catalog.MediaExt)
}

// clearDir removes the entries of dir (creating it if missing). With
// onlyJobs, only names that a job could have produced are touched.
func clearDir(dir string, onlyJobs bool) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		if onlyJobs && !catalog.ValidID(e.Name()) {
			continue
		}
		errs = append(errs, os.RemoveAll(filepath.Join(dir, e.Name())))
	}
	return errors.Join(errs...)
}

func removeStaging(path string) error {
	var errs []error
	for _, p := range []string{path, path + fsutil.TmpSuffix} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func readHead(path string, key []byte, jobID string) ([]byte, error) {
	fr, err := cryptoio.OpenFile(path, key, jobID)
	if err != nil {
		return nil, err
	}
	defer fr.Close()
	head := make([]byte, sniffLen)
	n, err := io.ReadFull(fr, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return head[:n], nil
}

// loopback serves staged uploads, decrypted on the fly, to ffmpeg and ffprobe.
// It only listens on 127.0.0.1, and every input needs a random per-job token
// that is revoked when the job ends.
type loopback struct {
	srv  *http.Server
	ln   net.Listener
	base string

	mu     sync.Mutex
	inputs map[string]servedInput // by job ID
}

type servedInput struct {
	token []byte
	path  string
	key   []byte
}

func startLoopback() (*loopback, error) {
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	l := &loopback{
		ln:     ln,
		base:   "http://" + ln.Addr().String(),
		inputs: make(map[string]servedInput),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /jobs/{id}/input", l.serveInput)
	l.srv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		// The default logger could print request details; nothing here is
		// worth logging.
		ErrorLog: log.New(io.Discard, "", 0),
	}
	go func() { _ = l.srv.Serve(ln) }()
	return l, nil
}

func (l *loopback) close() error {
	l.mu.Lock()
	for id, in := range l.inputs {
		cryptoio.Wipe(in.key)
		delete(l.inputs, id)
	}
	l.mu.Unlock()
	return l.srv.Close()
}

// register makes a staged file available and returns its URL. The loopback
// keeps its own copy of the key, wiped on revoke.
func (l *loopback) register(jobID, path string, key []byte) string {
	tok := make([]byte, 32)
	_, _ = rand.Read(tok)
	l.mu.Lock()
	l.inputs[jobID] = servedInput{token: []byte(hex.EncodeToString(tok)), path: path, key: bytes.Clone(key)}
	l.mu.Unlock()
	return l.base + "/jobs/" + jobID + "/input?token=" + hex.EncodeToString(tok)
}

func (l *loopback) revoke(jobID string) {
	l.mu.Lock()
	if in, ok := l.inputs[jobID]; ok {
		cryptoio.Wipe(in.key)
		delete(l.inputs, jobID)
	}
	l.mu.Unlock()
}

func (l *loopback) serveInput(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	token := []byte(r.URL.Query().Get("token"))
	l.mu.Lock()
	in, ok := l.inputs[id]
	var key []byte
	if ok && subtle.ConstantTimeCompare(in.token, token) == 1 {
		// A private copy: revoke may wipe the registered key while this
		// request is still opening the file.
		key = bytes.Clone(in.key)
	}
	l.mu.Unlock()
	if key == nil {
		http.NotFound(w, r)
		return
	}
	fr, err := cryptoio.OpenFile(in.path, key, id)
	cryptoio.Wipe(key)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer fr.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, "", time.Time{}, fr)
}
