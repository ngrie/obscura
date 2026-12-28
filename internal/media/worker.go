// Package media turns uploads into catalog items: encrypted staging of the
// upload, type detection, remuxing/transcoding of videos with ffmpeg,
// thumbnails, and final encryption into the data directory.
//
// Cleartext only ever exists in process memory and, for ffmpeg's video
// output, below the work dir (a tmpfs in production). Nothing here logs:
// titles, tags and ffmpeg's stderr (which can contain metadata embedded in
// the upload) must never reach logs.
package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ngrie/obscura/internal/catalog"
	"github.com/ngrie/obscura/internal/cryptoio"
)

var (
	ErrInvalid     = errors.New("media: invalid input")
	ErrUnsupported = errors.New("media: unsupported format")
	ErrCanceled    = errors.New("media: job canceled")
	ErrClosed      = errors.New("media: manager closed")
	ErrNotFound    = errors.New("media: job not found")
	// ErrProcessing is the generic failure for everything else. Details stay
	// internal on purpose (see the package doc).
	ErrProcessing = errors.New("media: processing failed")
)

type State string

const (
	StateUploading  State = "uploading"
	StateQueued     State = "queued"
	StateProcessing State = "processing"
	StateDone       State = "done"
	StateFailed     State = "failed"
	StateCanceled   State = "canceled"
)

func (s State) Active() bool {
	return s == StateUploading || s == StateQueued || s == StateProcessing
}

// Job is a snapshot of a job's status. It contains no titles, tags or file
// names. Error is a fixed generic message, safe to show and to log.
type Job struct {
	ID            string       `json:"id"`
	UploadID      string       `json:"upload_id,omitempty"` // chosen by the client
	State         State        `json:"state"`
	BytesReceived int64        `json:"bytes_received"`
	Kind          catalog.Kind `json:"kind,omitempty"`
	ItemID        string       `json:"item_id,omitempty"`
	Error         string       `json:"error,omitempty"`
	CreatedAt     time.Time    `json:"created_at"`
	UpdatedAt     time.Time    `json:"updated_at"`
}

type Config struct {
	DataDir string // the vault's data dir; staging goes to DataDir/tmp
	WorkDir string // tmpfs for ffmpeg output; one subdirectory per job
	// Workers is the number of jobs processed concurrently (default 1).
	Workers int
	// FFmpeg and FFprobe default to the binaries found in PATH.
	FFmpeg  string
	FFprobe string
	// ProbeTimeout bounds each ffprobe run (default 2 minutes).
	ProbeTimeout time.Duration
	// KeepFinished is how many finished jobs List keeps reporting
	// (default 100).
	KeepFinished int
}

// Destination is where a job stores its result: the unlocked catalog and
// its DEK. The job keeps its own copy of the DEK and wipes it when done.
type Destination struct {
	Store *catalog.Store
	DEK   []byte
}

// Options are the user-supplied upload parameters.
type Options struct {
	Title string
	Tags  map[string][]string
	// Downscale limits the shorter edge of a video to this many pixels, 0
	// keeps the size. See ValidDownscale for the supported values. Videos that
	// are already small enough are not touched (no upscaling).
	Downscale int
}

func ValidDownscale(edge int) bool {
	return edge == 0 || edge == 720 || edge == 1080
}

// Manager runs upload jobs. It owns the loopback listener that feeds staged
// uploads to ffmpeg and a bounded set of workers.
type Manager struct {
	cfg   Config
	tools *tools
	lb    *loopback
	sem   chan struct{}
	// renderSem admits one RenderThumbnail call at a time.
	renderSem chan struct{}
	wg        sync.WaitGroup

	mu     sync.Mutex
	closed bool
	jobs   map[string]*job
	subs   map[chan struct{}]struct{}
}

type job struct {
	id      string
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{}
	staging string
	key     []byte // ephemeral staging key
	dst     Destination
	upload  *Upload

	title     string
	tags      map[string][]string
	downscale int

	plan *videoPlan // for tests

	info Job // guarded by Manager.mu
}

// New empties the staging dir; the keys of leftovers died with the previous
// process. Close stops the manager.
func New(cfg Config) (*Manager, error) {
	if cfg.DataDir == "" || cfg.WorkDir == "" {
		return nil, fmt.Errorf("%w: data and work dir are required", ErrInvalid)
	}
	var err error
	if cfg.DataDir, err = filepath.Abs(cfg.DataDir); err != nil {
		return nil, err
	}
	if cfg.WorkDir, err = filepath.Abs(cfg.WorkDir); err != nil {
		return nil, err
	}
	if cfg.Workers <= 0 {
		cfg.Workers = 1
	}
	if cfg.ProbeTimeout <= 0 {
		cfg.ProbeTimeout = 2 * time.Minute
	}
	if cfg.KeepFinished <= 0 {
		cfg.KeepFinished = 100
	}
	t, err := lookTools(cfg.FFmpeg, cfg.FFprobe)
	if err != nil {
		return nil, err
	}
	if err := clearDir(filepath.Join(cfg.DataDir, StagingDir), false); err != nil {
		return nil, fmt.Errorf("media: clear staging dir: %w", err)
	}
	if err := clearDir(cfg.WorkDir, true); err != nil {
		return nil, fmt.Errorf("media: clear work dir: %w", err)
	}
	lb, err := startLoopback()
	if err != nil {
		return nil, fmt.Errorf("media: start loopback listener: %w", err)
	}
	return &Manager{
		cfg:       cfg,
		tools:     t,
		lb:        lb,
		sem:       make(chan struct{}, cfg.Workers),
		renderSem: make(chan struct{}, 1),
		jobs:      make(map[string]*job),
		subs:      make(map[chan struct{}]struct{}),
	}, nil
}

// Close cancels all jobs, waits for their cleanup and stops the loopback
// listener.
func (m *Manager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	m.mu.Unlock()
	m.CancelAll()
	m.wg.Wait()
	m.mu.Lock()
	for ch := range m.subs {
		close(ch)
		delete(m.subs, ch)
	}
	m.mu.Unlock()
	return m.lb.close()
}

func (m *Manager) List() []Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Job, 0, len(m.jobs))
	for _, j := range m.jobs {
		out = append(out, j.info)
	}
	slices.SortFunc(out, func(a, b Job) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

func (m *Manager) Get(id string) (Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok {
		return Job{}, ErrNotFound
	}
	return j.info, nil
}

// ActiveJobs counts unfinished jobs. The vault must stay unlocked while this is
// non-zero.
func (m *Manager) ActiveJobs() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, j := range m.jobs {
		if j.info.State.Active() {
			n++
		}
	}
	return n
}

// Subscribe returns a channel that signals job changes. Signals are coalesced,
// so re-read List or Get after each one. The channel is closed by unsubscribe
// or Close.
func (m *Manager) Subscribe() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		close(ch)
		return ch, func() {}
	}
	m.subs[ch] = struct{}{}
	m.mu.Unlock()
	return ch, func() {
		m.mu.Lock()
		if _, ok := m.subs[ch]; ok {
			delete(m.subs, ch)
			close(ch)
		}
		m.mu.Unlock()
	}
}

// notifyLocked must be called with m.mu held.
func (m *Manager) notifyLocked() {
	for ch := range m.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (m *Manager) update(j *job, f func(*Job)) {
	m.mu.Lock()
	f(&j.info)
	j.info.UpdatedAt = time.Now().UTC()
	m.notifyLocked()
	m.mu.Unlock()
}

// Cancel waits until the job's files are cleaned up. Finished jobs are left
// alone.
func (m *Manager) Cancel(id string) error {
	m.mu.Lock()
	j, ok := m.jobs[id]
	m.mu.Unlock()
	if !ok {
		return ErrNotFound
	}
	m.cancelJob(j)
	return nil
}

// CancelAll returns once all active jobs have removed their staging and work
// files.
func (m *Manager) CancelAll() {
	m.mu.Lock()
	jobs := make([]*job, 0, len(m.jobs))
	for _, j := range m.jobs {
		jobs = append(jobs, j)
	}
	m.mu.Unlock()
	for _, j := range jobs {
		m.cancelJob(j)
	}
}

func (m *Manager) cancelJob(j *job) {
	j.cancel()
	// An upload in progress has no worker yet; clean it up right here. This
	// is a no-op once the upload was submitted.
	j.upload.abort(StateCanceled, ErrCanceled)
	<-j.done
}

// Upload is a job whose input is still being received. Abort (safe to defer)
// discards it unless it was submitted.
type Upload struct {
	m *Manager
	j *job

	mu       sync.Mutex
	fw       *cryptoio.FileWriter
	finished bool
}

// BeginUpload creates a job in state "uploading". The upload's input is
// encrypted with a fresh random key that never leaves memory. uploadID is
// optional and only reported back in the job.
func (m *Manager) BeginUpload(dst Destination, uploadID string) (*Upload, error) {
	if dst.Store == nil || len(dst.DEK) != cryptoio.KeySize {
		return nil, fmt.Errorf("%w: destination", ErrInvalid)
	}
	id := catalog.NewID()
	key := cryptoio.NewKey()
	path := stagingPath(m.cfg.DataDir, id)

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		cryptoio.Wipe(key)
		return nil, ErrClosed
	}
	fw, err := cryptoio.CreateFile(path, key, id)
	if err != nil {
		cryptoio.Wipe(key)
		return nil, fmt.Errorf("media: create staging file: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	now := time.Now().UTC()
	j := &job{
		id:      id,
		ctx:     ctx,
		cancel:  cancel,
		done:    make(chan struct{}),
		staging: path,
		key:     key,
		dst:     Destination{Store: dst.Store, DEK: bytes.Clone(dst.DEK)},
		info:    Job{ID: id, UploadID: uploadID, State: StateUploading, CreatedAt: now, UpdatedAt: now},
	}
	u := &Upload{m: m, j: j, fw: fw}
	j.upload = u
	m.jobs[id] = j
	m.notifyLocked()
	return u, nil
}

func (u *Upload) ID() string { return u.j.id }

func (u *Upload) Write(p []byte) (int, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.finished {
		return 0, ErrCanceled
	}
	n, err := u.fw.Write(p)
	if err != nil {
		return n, err
	}
	u.m.update(u.j, func(info *Job) { info.BytesReceived += int64(n) })
	return n, nil
}

// Submit validates opts, completes the staged file and queues the job. On
// error the upload is discarded; errors wrap ErrInvalid for bad options and
// ErrCanceled if the job was canceled meanwhile.
func (u *Upload) Submit(opts Options) (Job, error) {
	u.mu.Lock()
	if u.finished {
		u.mu.Unlock()
		return Job{}, ErrCanceled
	}
	j := u.j
	var err error
	if j.title, err = catalog.NormalizeTitle(opts.Title); err == nil {
		j.tags, err = catalog.NormalizeTags(opts.Tags)
	}
	if err == nil && !ValidDownscale(opts.Downscale) {
		err = fmt.Errorf("unsupported downscale value %d", opts.Downscale)
	}
	if err != nil {
		u.mu.Unlock()
		u.abort(StateFailed, ErrInvalid)
		return Job{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	j.downscale = opts.Downscale
	if err := u.fw.Commit(); err != nil {
		u.mu.Unlock()
		u.abort(StateFailed, ErrProcessing)
		return Job{}, fmt.Errorf("media: commit staging file: %w", err)
	}
	u.finished = true
	u.mu.Unlock()

	m := u.m
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		m.finish(j, nil, ErrCanceled)
		return Job{}, ErrCanceled
	}
	j.info.State = StateQueued
	j.info.UpdatedAt = time.Now().UTC()
	m.notifyLocked()
	info := j.info
	m.wg.Add(1)
	m.mu.Unlock()
	go m.run(j)
	return info, nil
}

// Abort discards an upload that was not submitted. It is a no-op otherwise.
func (u *Upload) Abort() {
	u.abort(StateFailed, ErrCanceled)
}

func (u *Upload) abort(state State, cause error) {
	u.mu.Lock()
	if u.finished {
		u.mu.Unlock()
		return
	}
	u.finished = true
	_ = u.fw.Abort()
	u.mu.Unlock()
	if errors.Is(cause, ErrCanceled) {
		state = StateCanceled
	}
	u.m.finishWithState(u.j, state, cause)
}

func (m *Manager) run(j *job) {
	defer m.wg.Done()
	select {
	case m.sem <- struct{}{}:
		defer func() { <-m.sem }()
	case <-j.ctx.Done():
		m.finish(j, nil, ErrCanceled)
		return
	}
	if j.ctx.Err() != nil {
		m.finish(j, nil, ErrCanceled)
		return
	}
	m.update(j, func(info *Job) { info.State = StateProcessing })
	it, err := m.process(j)
	m.finish(j, it, err)
}

func (m *Manager) finish(j *job, it *catalog.Item, err error) {
	state := StateDone
	switch {
	case err == nil:
	case errors.Is(err, ErrCanceled), errors.Is(err, context.Canceled):
		state, err = StateCanceled, ErrCanceled
	default:
		state = StateFailed
	}
	m.finishWithState(j, state, err, func(info *Job) {
		if it != nil {
			info.ItemID = it.ID
			info.Kind = it.Kind
		}
	})
}

// finishWithState publishes the final state only after files, keys and the
// loopback token are gone.
func (m *Manager) finishWithState(j *job, state State, cause error, extra ...func(*Job)) {
	j.cancel()
	m.lb.revoke(j.id)
	_ = os.RemoveAll(filepath.Join(m.cfg.WorkDir, j.id))
	_ = removeStaging(j.staging)
	cryptoio.Wipe(j.key)
	cryptoio.Wipe(j.dst.DEK)

	m.mu.Lock()
	j.info.State = state
	j.info.Error = ""
	if cause != nil {
		j.info.Error = errorMessage(cause)
	}
	for _, f := range extra {
		f(&j.info)
	}
	j.info.UpdatedAt = time.Now().UTC()
	m.pruneLocked()
	m.notifyLocked()
	m.mu.Unlock()
	close(j.done)
}

func errorMessage(err error) string {
	switch {
	case errors.Is(err, ErrCanceled):
		return "canceled"
	case errors.Is(err, ErrUnsupported):
		return "unsupported format"
	case errors.Is(err, ErrInvalid):
		return "invalid input"
	default:
		return "processing failed"
	}
}

func (m *Manager) pruneLocked() {
	var finished []*job
	for _, j := range m.jobs {
		if !j.info.State.Active() {
			finished = append(finished, j)
		}
	}
	if len(finished) <= m.cfg.KeepFinished {
		return
	}
	slices.SortFunc(finished, func(a, b *job) int { return a.info.UpdatedAt.Compare(b.info.UpdatedAt) })
	for _, j := range finished[:len(finished)-m.cfg.KeepFinished] {
		delete(m.jobs, j.id)
	}
}
