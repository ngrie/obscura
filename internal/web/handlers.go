// Package web serves the REST API, media delivery and the embedded SPA.
//
// Nothing here logs titles, tags, file names or request bodies. Error
// details are only logged for internal failures, and those never carry user
// content (paths contain item UUIDs only).
package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ngrie/obscura/internal/auth"
	"github.com/ngrie/obscura/internal/catalog"
	"github.com/ngrie/obscura/internal/cryptoio"
	"github.com/ngrie/obscura/internal/fsutil"
	"github.com/ngrie/obscura/internal/media"
)

const (
	maxJSONBody     = 64 << 10
	maxFieldBytes   = 4 << 10
	maxTagsBytes    = 256 << 10
	bodyIdleTimeout = 30 * time.Second
	// uploadIdleTimeout is how long an upload may stall without sending
	// a single byte.
	uploadIdleTimeout = 5 * time.Minute
	sseKeepalive      = 20 * time.Second
	sseThrottle       = 250 * time.Millisecond
)

type Config struct {
	Vault *auth.Vault
	Jobs  *media.Manager
	// Origin is the public origin, e.g. https://obscura.example.com.
	Origin    string
	MaxUpload int64
	// RateLimiter limits setup, login and password change attempts per
	// client address (default: 5 at once, then one per 12 seconds).
	RateLimiter *auth.RateLimiter
	IPResolver  *auth.IPResolver // default trusts no proxy
	Logger      *slog.Logger
	// Assets overrides the embedded SPA build (for tests).
	Assets fs.FS

	keepalive time.Duration // event stream keepalive, for tests
}

type Server struct {
	vault     *auth.Vault
	jobs      *media.Manager
	origin    string
	secure    bool
	maxUpload int64
	limiter   *auth.RateLimiter
	ips       *auth.IPResolver
	log       *slog.Logger
	keepalive time.Duration
	handler   http.Handler
}

func New(cfg Config) (*Server, error) {
	if cfg.Vault == nil || cfg.Jobs == nil {
		return nil, errors.New("web: vault and jobs are required")
	}
	if cfg.MaxUpload <= 0 {
		return nil, errors.New("web: max upload size must be positive")
	}
	origin, secure, err := ParseOrigin(cfg.Origin)
	if err != nil {
		return nil, err
	}
	s := &Server{
		vault:     cfg.Vault,
		jobs:      cfg.Jobs,
		origin:    origin,
		secure:    secure,
		maxUpload: cfg.MaxUpload,
		limiter:   cfg.RateLimiter,
		ips:       cfg.IPResolver,
		log:       cfg.Logger,
		keepalive: cfg.keepalive,
	}
	if s.keepalive <= 0 {
		s.keepalive = sseKeepalive
	}
	if s.limiter == nil {
		s.limiter = auth.NewRateLimiter(5, 12*time.Second, nil)
	}
	if s.ips == nil {
		s.ips = auth.NewIPResolver(nil)
	}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	assets := cfg.Assets
	if assets == nil {
		assets = embeddedDist()
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/status", s.handleStatus)
	mux.HandleFunc("POST /api/setup", s.handleSetup)
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.Handle("POST /api/logout", s.requireSession(s.handleLogout))
	mux.Handle("POST /api/lock", s.requireSession(s.handleLock))
	mux.Handle("POST /api/password", s.requireSession(s.handlePassword))
	mux.Handle("GET /api/media", s.requireSession(s.handleListMedia))
	mux.Handle("PATCH /api/media/{id}", s.requireSession(s.handlePatchMedia))
	mux.Handle("DELETE /api/media/{id}", s.requireSession(s.handleDeleteMedia))
	mux.Handle("GET /api/media/{id}/thumb", s.requireSession(s.handleThumb))
	mux.Handle("PUT /api/media/{id}/thumb", s.requireSession(s.handleSetThumb))
	mux.Handle("GET /api/media/{id}/content", s.requireSession(s.handleContent))
	mux.Handle("POST /api/upload", s.requireSession(s.handleUpload))
	mux.Handle("GET /api/jobs", s.requireSession(s.handleJobs))
	mux.Handle("GET /api/jobs/events", s.requireSession(s.handleJobEvents))
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "no such endpoint")
	})
	app := newSPA(assets)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
			return
		}
		app.ServeHTTP(w, r)
	})

	s.handler = s.logRequests(s.securityHeaders(s.checkOrigin(mux)))
	return s, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

type errorResponse struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorResponse{Error: code, Message: message})
}

// internalError logs err, which must not contain user content.
func (s *Server) internalError(w http.ResponseWriter, r *http.Request, msg string, err error) {
	s.log.ErrorContext(r.Context(), msg, "route", r.Pattern, "error", err)
	writeError(w, http.StatusInternalServerError, "internal", "internal server error")
}

// decodeJSON reads a small JSON object. Unknown fields are rejected so that
// typos in field names do not silently become no-ops.
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	extendReadDeadline(w, bodyIdleTimeout)
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxJSONBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeError(w, http.StatusRequestEntityTooLarge, "too_large", "request body too large")
		} else {
			writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		}
		return false
	}
	if dec.More() {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return false
	}
	return true
}

func (s *Server) rateLimited(w http.ResponseWriter, r *http.Request) bool {
	ok, retry := s.limiter.Allow(auth.RateLimitKey(s.ips.ClientIP(r)))
	if ok {
		return false
	}
	w.Header().Set("Retry-After", strconv.Itoa(max(1, int(retry.Round(time.Second)/time.Second))))
	writeError(w, http.StatusTooManyRequests, "rate_limited", "too many attempts, try again later")
	return true
}

type statusResponse struct {
	Initialized   bool `json:"initialized"`
	Authenticated bool `json:"authenticated"`
	// Recovered means the catalog was loaded from its backup generation,
	// so the latest changes may be lost. Only reported when authenticated.
	Recovered         bool  `json:"recovered"`
	MaxUploadBytes    int64 `json:"max_upload_bytes"`
	MaxTextBytes      int64 `json:"max_text_bytes"`
	MinPasswordLength int   `json:"min_password_length"`
}

func (s *Server) status(authenticated bool) statusResponse {
	return statusResponse{
		Initialized:       s.vault.Initialized(),
		Authenticated:     authenticated,
		Recovered:         authenticated && s.vault.Recovered(),
		MaxUploadBytes:    s.maxUpload,
		MaxTextBytes:      media.MaxTextBytes,
		MinPasswordLength: auth.MinPasswordLen,
	}
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.status(s.vault.SessionValid(auth.SessionFromRequest(r, s.secure))))
}

type passwordRequest struct {
	Password string `json:"password"`
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	if s.rateLimited(w, r) {
		return
	}
	var req passwordRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	id, err := s.vault.Setup(r.Context(), []byte(req.Password))
	switch {
	case err == nil:
	case errors.Is(err, auth.ErrAlreadyInitialized):
		writeError(w, http.StatusConflict, "already_initialized", "vault is already set up")
		return
	case errors.Is(err, auth.ErrPasswordPolicy):
		writeError(w, http.StatusBadRequest, "weak_password", fmt.Sprintf("password must have at least %d characters", auth.MinPasswordLen))
		return
	case s.kdfError(w, err):
		return
	default:
		s.internalError(w, r, "setup failed", err)
		return
	}
	http.SetCookie(w, auth.SessionCookie(id, s.secure))
	writeJSON(w, http.StatusOK, s.status(true))
}

func (s *Server) kdfError(w http.ResponseWriter, err error) bool {
	if !errors.Is(err, auth.ErrBusy) {
		return false
	}
	w.Header().Set("Retry-After", "1")
	writeError(w, http.StatusTooManyRequests, "busy", "too many concurrent attempts, try again")
	return true
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if s.rateLimited(w, r) {
		return
	}
	var req passwordRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	id, err := s.vault.Login(r.Context(), []byte(req.Password))
	switch {
	case err == nil:
	case errors.Is(err, auth.ErrWrongPassword):
		writeError(w, http.StatusUnauthorized, "wrong_password", "wrong password")
		return
	case errors.Is(err, auth.ErrNotInitialized):
		writeError(w, http.StatusConflict, "not_initialized", "vault is not set up yet")
		return
	case s.kdfError(w, err):
		return
	default:
		s.internalError(w, r, "login failed", err)
		return
	}
	if old := auth.SessionFromRequest(r, s.secure); old != "" {
		s.vault.Logout(old)
	}
	http.SetCookie(w, auth.SessionCookie(id, s.secure))
	writeJSON(w, http.StatusOK, s.status(true))
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.vault.Logout(sessionID(r))
	http.SetCookie(w, auth.ClearSessionCookie(s.secure))
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleLock(w http.ResponseWriter, _ *http.Request) {
	s.vault.Lock()
	http.SetCookie(w, auth.ClearSessionCookie(s.secure))
	w.WriteHeader(http.StatusNoContent)
}

type changePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

func (s *Server) handlePassword(w http.ResponseWriter, r *http.Request) {
	if s.rateLimited(w, r) {
		return
	}
	var req changePasswordRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	err := s.vault.ChangePassword(r.Context(), sessionID(r), []byte(req.CurrentPassword), []byte(req.NewPassword))
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, auth.ErrWrongPassword):
		// Not 401: the session is fine, and clients treat 401 as "log in".
		writeError(w, http.StatusBadRequest, "wrong_password", "current password is wrong")
	case errors.Is(err, auth.ErrPasswordPolicy):
		writeError(w, http.StatusBadRequest, "weak_password", fmt.Sprintf("password must have at least %d characters", auth.MinPasswordLen))
	case errors.Is(err, auth.ErrConflict):
		writeError(w, http.StatusConflict, "conflict", "password was changed concurrently")
	case s.kdfError(w, err):
	default:
		s.internalError(w, r, "password change failed", err)
	}
}

// use runs fn on the unlocked vault. A locked vault means the session ended
// in the meantime, hence 401.
func (s *Server) use(w http.ResponseWriter, fn func(auth.Unlocked) error) bool {
	// Callbacks report their own errors through captured variables and
	// always return nil, so any error here is auth.ErrLocked.
	if err := s.vault.Use(fn); err != nil {
		writeError(w, http.StatusUnauthorized, "unauthorized", "not logged in")
		return false
	}
	return true
}

type mediaListResponse struct {
	Items []catalog.Item `json:"items"`
}

func (s *Server) handleListMedia(w http.ResponseWriter, r *http.Request) {
	var items []catalog.Item
	var err error
	if !s.use(w, func(u auth.Unlocked) error {
		items, err = u.Store.List()
		return nil
	}) {
		return
	}
	if err != nil {
		s.internalError(w, r, "list media failed", err)
		return
	}
	if items == nil {
		items = []catalog.Item{}
	}
	writeJSON(w, http.StatusOK, mediaListResponse{Items: items})
}

func itemID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("id")
	if !catalog.ValidID(id) {
		writeError(w, http.StatusNotFound, "not_found", "no such item")
		return "", false
	}
	return id, true
}

type patchRequest struct {
	Title *string             `json:"title"`
	Tags  map[string][]string `json:"tags"`
}

func (s *Server) handlePatchMedia(w http.ResponseWriter, r *http.Request) {
	id, ok := itemID(w, r)
	if !ok {
		return
	}
	var req patchRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	var it catalog.Item
	var err error
	if !s.use(w, func(u auth.Unlocked) error {
		it, err = u.Store.Update(id, catalog.Patch{Title: req.Title, Tags: req.Tags})
		return nil
	}) {
		return
	}
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, it)
	case errors.Is(err, catalog.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "no such item")
	case errors.Is(err, catalog.ErrInvalid):
		// catalog's validation messages name limits, never the input.
		writeError(w, http.StatusBadRequest, "invalid_input", err.Error())
	default:
		s.internalError(w, r, "update media failed", err)
	}
}

func (s *Server) handleDeleteMedia(w http.ResponseWriter, r *http.Request) {
	id, ok := itemID(w, r)
	if !ok {
		return
	}
	var files []string
	var err error
	if !s.use(w, func(u auth.Unlocked) error {
		files, err = u.Store.Delete(id)
		return nil
	}) {
		return
	}
	switch {
	case err == nil:
	case errors.Is(err, catalog.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "no such item")
		return
	default:
		s.internalError(w, r, "delete media failed", err)
		return
	}
	for _, f := range files {
		if err := os.Remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) {
			// The entry is gone; the next unlock moves the file to catalog.OrphansDir.
			s.log.WarnContext(r.Context(), "removing media file failed", "error", err)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleThumb(w http.ResponseWriter, r *http.Request) {
	id, ok := itemID(w, r)
	if !ok {
		return
	}
	var img []byte
	var err error
	if !s.use(w, func(u auth.Unlocked) error {
		if _, err = u.Store.Get(id); err != nil {
			return nil
		}
		var data []byte
		if data, err = os.ReadFile(u.Store.ThumbPath(id)); err != nil {
			return nil
		}
		img, err = cryptoio.OpenThumb(u.DEK, id, data)
		return nil
	}) {
		return
	}
	switch {
	case err == nil:
	case errors.Is(err, catalog.ErrNotFound), errors.Is(err, fs.ErrNotExist):
		writeError(w, http.StatusNotFound, "not_found", "no such item")
		return
	default:
		s.internalError(w, r, "thumbnail failed", err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "image/jpeg")
	h.Set("Content-Disposition", "inline")
	h.Set("Content-Length", strconv.Itoa(len(img)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(img)
	}
}

type setThumbRequest struct {
	PositionSec *float64 `json:"position_sec"`
}

// maxThumbPosition keeps the conversion to time.Duration from overflowing.
const maxThumbPosition = 1000 * time.Hour

func (s *Server) handleSetThumb(w http.ResponseWriter, r *http.Request) {
	id, ok := itemID(w, r)
	if !ok {
		return
	}
	var req setThumbRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.PositionSec == nil || *req.PositionSec < 0 || *req.PositionSec > maxThumbPosition.Seconds() {
		writeError(w, http.StatusBadRequest, "invalid_input", "position_sec is missing or out of range")
		return
	}
	at := time.Duration(*req.PositionSec * float64(time.Second))

	var it catalog.Item
	var path string
	var dek []byte
	var done <-chan struct{}
	var err error
	if !s.use(w, func(u auth.Unlocked) error {
		if it, err = u.Store.Get(id); err != nil {
			return nil
		}
		path, dek, done = u.Store.MediaPath(id), bytes.Clone(u.DEK), u.Done
		return nil
	}) {
		return
	}
	defer cryptoio.Wipe(dek)
	var img []byte
	if err == nil {
		// Rendering takes too long to hold the vault's lock; locking the
		// vault aborts it instead.
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		go func() {
			select {
			case <-done:
				cancel()
			case <-ctx.Done():
			}
		}()
		img, err = s.jobs.RenderThumbnail(ctx, path, dek, it, at)
		defer cryptoio.Wipe(img)
	}
	// Even after a failure: this answers 401 if the vault locked meanwhile.
	if !s.use(w, func(u auth.Unlocked) error {
		if err != nil {
			return nil
		}
		// The item may have been deleted while rendering.
		if _, err = u.Store.Get(id); err != nil {
			return nil
		}
		var sealed []byte
		if sealed, err = cryptoio.SealThumb(u.DEK, id, img); err != nil {
			return nil
		}
		err = fsutil.WriteFileAtomic(u.Store.ThumbPath(id), sealed, 0o600)
		return nil
	}) {
		return
	}
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case r.Context().Err() != nil:
		// The client is gone.
	case errors.Is(err, catalog.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "no such item")
	case errors.Is(err, media.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_input", "only videos have a selectable thumbnail")
	default:
		s.internalError(w, r, "setting thumbnail failed", err)
	}
}

var errStreamLocked = errors.New("web: vault locked during stream")

// lockAware stops a media stream as soon as the vault locks, so a manual
// lock also ends playback that is in progress.
type lockAware struct {
	*cryptoio.FileReader
	done <-chan struct{}
}

func (l lockAware) Read(p []byte) (int, error) {
	select {
	case <-l.done:
		return 0, errStreamLocked
	default:
		return l.FileReader.Read(p)
	}
}

func (s *Server) handleContent(w http.ResponseWriter, r *http.Request) {
	id, ok := itemID(w, r)
	if !ok {
		return
	}
	var it catalog.Item
	var fr *cryptoio.FileReader
	var done <-chan struct{}
	var err error
	if !s.use(w, func(u auth.Unlocked) error {
		if it, err = u.Store.Get(id); err != nil {
			return nil
		}
		fr, err = cryptoio.OpenFile(u.Store.MediaPath(id), u.DEK, id)
		done = u.Done
		return nil
	}) {
		return
	}
	switch {
	case err == nil:
	case errors.Is(err, catalog.ErrNotFound), errors.Is(err, fs.ErrNotExist):
		writeError(w, http.StatusNotFound, "not_found", "no such item")
		return
	default:
		s.internalError(w, r, "opening media failed", err)
		return
	}
	defer fr.Close()
	// OpenFile authenticated the final chunk, so the size is trustworthy;
	// it must also match the catalog, or Content-Range would lie.
	if fr.Size() != it.SizeBytes {
		s.internalError(w, r, "media size does not match catalog", fmt.Errorf("item %s: %d != %d", id, fr.Size(), it.SizeBytes))
		return
	}
	h := w.Header()
	h.Set("Content-Type", it.MimeType)
	h.Set("Content-Disposition", "inline")
	http.ServeContent(w, r, "", time.Time{}, lockAware{FileReader: fr, done: done})
}

type uploadResponse struct {
	JobID string    `json:"job_id"`
	Job   media.Job `json:"job"`
}

var uploadIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

type uploadFields struct {
	seen     map[string]bool
	uploadID string
	opts     media.Options
}

func (f *uploadFields) set(name, value string) error {
	if f.seen[name] {
		return fmt.Errorf("duplicate field %q", name)
	}
	f.seen[name] = true
	switch name {
	case "title":
		t, err := catalog.NormalizeTitle(value)
		if err != nil {
			return err
		}
		f.opts.Title = t
	case "tags":
		tags, err := ParseTags(value)
		if err != nil {
			return err
		}
		f.opts.Tags = tags
	case "downscale_720p":
		b, err := parseBool(value)
		if err != nil {
			return err
		}
		f.opts.Downscale720p = b
	case "upload_id":
		if !uploadIDPattern.MatchString(value) {
			return errors.New("upload_id must be 1 to 64 letters, digits, hyphens or underscores")
		}
		f.uploadID = value
	default:
		return fmt.Errorf("unknown field %q", name)
	}
	return nil
}

func parseBool(s string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "0", "false", "off", "no":
		return false, nil
	case "1", "true", "on", "yes":
		return true, nil
	}
	return false, errors.New("downscale_720p must be a boolean")
}

// ParseTags parses the tags field: a JSON object mapping category names to
// lists of values, e.g. {"actors": ["Alice", "Bob"]}. The result is
// normalized (see catalog.NormalizeTags); an empty string means no tags.
func ParseTags(s string) (map[string][]string, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	dec := json.NewDecoder(strings.NewReader(s))
	var raw map[string][]string
	if err := dec.Decode(&raw); err != nil {
		return nil, errors.New("tags must be a JSON object of string arrays")
	}
	if dec.More() {
		return nil, errors.New("tags must be a single JSON object")
	}
	if raw == nil {
		return nil, errors.New("tags must be a JSON object of string arrays")
	}
	return catalog.NormalizeTags(raw)
}

// readField reads a small form field. Its content never ends up in errors
// or logs.
func readField(part io.Reader, limit int64) (string, error) {
	b, err := io.ReadAll(io.LimitReader(part, limit+1))
	if err != nil {
		return "", err
	}
	if int64(len(b)) > limit {
		return "", errFieldTooLarge
	}
	return string(b), nil
}

var errFieldTooLarge = errors.New("form field too large")

// idleDeadlineReader pushes the connection's read deadline forward on every
// read, so only a stalled upload times out, never a long one.
type idleDeadlineReader struct {
	r io.Reader
	w http.ResponseWriter
}

func (d idleDeadlineReader) Read(p []byte) (int, error) {
	extendReadDeadline(d.w, uploadIdleTimeout)
	return d.r.Read(p)
}

// handleUpload streams the file part straight into encrypted staging, never
// buffering cleartext on disk. The client's file name is never read.
func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength > s.maxUpload {
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", "upload exceeds the maximum size")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, s.maxUpload)
	mr, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "expected multipart/form-data")
		return
	}
	fields := uploadFields{seen: map[string]bool{}}
	var up *media.Upload
	defer func() {
		if up != nil {
			up.Abort() // no-op after a successful Submit
		}
	}()
	bodyErr := func(err error) {
		var mbe *http.MaxBytesError
		switch {
		case errors.As(err, &mbe):
			writeError(w, http.StatusRequestEntityTooLarge, "too_large", "upload exceeds the maximum size")
		case errors.Is(err, media.ErrCanceled):
			writeError(w, http.StatusConflict, "canceled", "upload was canceled")
		default:
			writeError(w, http.StatusBadRequest, "bad_request", "malformed upload")
		}
	}
	for {
		extendReadDeadline(w, uploadIdleTimeout)
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			bodyErr(err)
			return
		}
		name := part.FormName()
		if name != "file" {
			// The job is already visible to clients without the ID by then.
			if name == "upload_id" && up != nil {
				writeError(w, http.StatusBadRequest, "invalid_input", "upload_id must precede the file")
				return
			}
			limit := int64(maxFieldBytes)
			if name == "tags" {
				limit = maxTagsBytes
			}
			value, err := readField(part, limit)
			if err != nil && !errors.Is(err, errFieldTooLarge) {
				bodyErr(err)
				return
			}
			if err == nil {
				err = fields.set(name, value)
			}
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid_input", err.Error())
				return
			}
			continue
		}
		if up != nil {
			writeError(w, http.StatusBadRequest, "invalid_input", "more than one file")
			return
		}
		var beginErr error
		if !s.use(w, func(u auth.Unlocked) error {
			up, beginErr = s.jobs.BeginUpload(media.Destination{Store: u.Store, DEK: u.DEK}, fields.uploadID)
			return nil
		}) {
			return
		}
		if beginErr != nil {
			if errors.Is(beginErr, media.ErrClosed) {
				writeError(w, http.StatusServiceUnavailable, "unavailable", "server is shutting down")
				return
			}
			s.internalError(w, r, "starting upload failed", beginErr)
			return
		}
		if _, err := io.Copy(up, idleDeadlineReader{r: part, w: w}); err != nil {
			bodyErr(err)
			return
		}
	}
	if up == nil {
		writeError(w, http.StatusBadRequest, "invalid_input", "missing file")
		return
	}
	job, err := up.Submit(fields.opts)
	switch {
	case err == nil:
		writeJSON(w, http.StatusAccepted, uploadResponse{JobID: job.ID, Job: job})
	case errors.Is(err, media.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_input", "invalid upload options")
	case errors.Is(err, media.ErrCanceled):
		writeError(w, http.StatusConflict, "canceled", "upload was canceled")
	default:
		s.internalError(w, r, "submitting upload failed", err)
	}
}

type jobsResponse struct {
	Jobs []media.Job `json:"jobs"`
}

func (s *Server) jobList() jobsResponse {
	jobs := s.jobs.List()
	if jobs == nil {
		jobs = []media.Job{}
	}
	return jobsResponse{Jobs: jobs}
}

func (s *Server) handleJobs(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.jobList())
}

type endEvent struct {
	Reason string `json:"reason"` // "locked" or "session_ended"
}

// handleJobEvents sends the full job list right away and after every change,
// and an "end" event before closing because the vault locked or the session
// ended. The stream does not count as session activity.
func (s *Server) handleJobEvents(w http.ResponseWriter, r *http.Request) {
	var done <-chan struct{}
	if !s.use(w, func(u auth.Unlocked) error {
		done = u.Done
		return nil
	}) {
		return
	}
	updates, unsubscribe := s.jobs.Subscribe()
	defer unsubscribe()

	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("X-Accel-Buffering", "no") // nginx: do not buffer the stream
	w.WriteHeader(http.StatusOK)
	send := func(event string, v any) bool {
		data, _ := json.Marshal(v)
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	if _, err := io.WriteString(w, "retry: 5000\n\n"); err != nil {
		return
	}
	if !send("jobs", s.jobList()) {
		return
	}
	keepalive := time.NewTicker(s.keepalive)
	defer keepalive.Stop()
	id := sessionID(r)
	for {
		select {
		case <-r.Context().Done():
			return
		case <-done:
			send("end", endEvent{Reason: "locked"})
			return
		case <-keepalive.C:
			if !s.vault.SessionValid(id) {
				send("end", endEvent{Reason: "session_ended"})
				return
			}
			if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil || rc.Flush() != nil {
				return
			}
		case _, ok := <-updates:
			if !ok {
				return
			}
			if !send("jobs", s.jobList()) {
				return
			}
			// Updates coalesce in the channel meanwhile.
			select {
			case <-time.After(sseThrottle):
			case <-r.Context().Done():
				return
			case <-done:
				send("end", endEvent{Reason: "locked"})
				return
			}
		}
	}
}
