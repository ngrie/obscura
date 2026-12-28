// Package auth handles the master password, the data encryption key (DEK),
// the vault's lock state, sessions and brute-force protection.
//
// The DEK is random and never derived from the password. auth.json only holds
// the DEK wrapped with a key-encryption key (KEK) derived via Argon2id, so a
// password change only re-wraps the DEK instead of re-encrypting all data.
// The unwrapped DEK exists only in memory while the vault is unlocked.
package auth

import (
	"context"
	"crypto/cipher"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"

	"github.com/ngrie/obscura/internal/catalog"
	"github.com/ngrie/obscura/internal/cryptoio"
	"github.com/ngrie/obscura/internal/fsutil"
)

const KeyFileName = "auth.json"

const (
	keyFileVersion = 1
	kdfArgon2id    = "argon2id"
	saltSize       = 16
	wrapAAD        = "obscura/auth/v1"
)

// Upper bounds for parameters read from auth.json, so that a tampered file
// cannot exhaust memory or CPU on login.
const (
	maxTime    = 64
	maxMemory  = 4 * 1024 * 1024 // KiB
	maxThreads = 64
)

var (
	// ErrWrongPassword is also returned for a tampered auth.json.
	ErrWrongPassword  = errors.New("auth: wrong password")
	ErrEmptyPassword  = errors.New("auth: empty password")
	ErrInvalidKeyFile = errors.New("auth: invalid key file")
)

type Params struct {
	Time    uint32 `json:"time"`
	Memory  uint32 `json:"memory"` // KiB
	Threads uint8  `json:"threads"`
}

var DefaultParams = Params{Time: 3, Memory: 64 * 1024, Threads: 4}

func (p Params) validate() error {
	switch {
	case p.Time < 1 || p.Time > maxTime:
		return fmt.Errorf("%w: time %d", ErrInvalidKeyFile, p.Time)
	case p.Threads < 1 || p.Threads > maxThreads:
		return fmt.Errorf("%w: threads %d", ErrInvalidKeyFile, p.Threads)
	case p.Memory < 8*uint32(p.Threads) || p.Memory > maxMemory:
		return fmt.Errorf("%w: memory %d", ErrInvalidKeyFile, p.Memory)
	}
	return nil
}

// KeyFile is the content of auth.json. Byte slices are base64-encoded by
// encoding/json.
type KeyFile struct {
	Version int    `json:"version"`
	KDF     string `json:"kdf"`
	Params
	Salt       []byte `json:"salt"`
	Nonce      []byte `json:"nonce"`
	WrappedDEK []byte `json:"wrapped_dek"`
}

// NewKeyFile generates a fresh DEK. The caller must wipe the returned DEK.
func NewKeyFile(password []byte, p Params) (*KeyFile, []byte, error) {
	dek := cryptoio.NewKey()
	kf, err := Wrap(dek, password, p)
	if err != nil {
		cryptoio.Wipe(dek)
		return nil, nil, err
	}
	return kf, dek, nil
}

// Wrap uses a fresh salt and nonce on every call.
func Wrap(dek, password []byte, p Params) (*KeyFile, error) {
	if len(password) == 0 {
		return nil, ErrEmptyPassword
	}
	if len(dek) != cryptoio.KeySize {
		return nil, fmt.Errorf("auth: invalid DEK length %d", len(dek))
	}
	if err := p.validate(); err != nil {
		return nil, err
	}
	kf := &KeyFile{
		Version: keyFileVersion,
		KDF:     kdfArgon2id,
		Params:  p,
		Salt:    cryptoio.NewKey()[:saltSize],
		Nonce:   cryptoio.NewKey()[:cryptoio.NonceSize],
	}
	gcm, err := kf.gcm(password)
	if err != nil {
		return nil, err
	}
	kf.WrappedDEK = gcm.Seal(nil, kf.Nonce, dek, []byte(wrapAAD))
	return kf, nil
}

func (kf *KeyFile) Unwrap(password []byte) ([]byte, error) {
	if len(password) == 0 {
		return nil, ErrEmptyPassword
	}
	if err := kf.validate(); err != nil {
		return nil, err
	}
	gcm, err := kf.gcm(password)
	if err != nil {
		return nil, err
	}
	dek, err := gcm.Open(nil, kf.Nonce, kf.WrappedDEK, []byte(wrapAAD))
	if err != nil {
		return nil, ErrWrongPassword
	}
	return dek, nil
}

// ChangePassword keeps the DEK. Anyone holding an old auth.json together with
// the old password can therefore still unwrap it.
func (kf *KeyFile) ChangePassword(oldPassword, newPassword []byte, p Params) (*KeyFile, error) {
	dek, err := kf.Unwrap(oldPassword)
	if err != nil {
		return nil, err
	}
	defer cryptoio.Wipe(dek)
	return Wrap(dek, newPassword, p)
}

func (kf *KeyFile) gcm(password []byte) (cipher.AEAD, error) {
	kek := argon2.IDKey(password, kf.Salt, kf.Time, kf.Memory, kf.Threads, cryptoio.KeySize)
	return cryptoio.NewAEAD(kek) // wipes kek
}

func (kf *KeyFile) validate() error {
	switch {
	case kf.Version != keyFileVersion:
		return fmt.Errorf("%w: unsupported version %d", ErrInvalidKeyFile, kf.Version)
	case kf.KDF != kdfArgon2id:
		return fmt.Errorf("%w: unsupported kdf %q", ErrInvalidKeyFile, kf.KDF)
	case len(kf.Salt) != saltSize:
		return fmt.Errorf("%w: salt length %d", ErrInvalidKeyFile, len(kf.Salt))
	case len(kf.Nonce) != cryptoio.NonceSize:
		return fmt.Errorf("%w: nonce length %d", ErrInvalidKeyFile, len(kf.Nonce))
	case len(kf.WrappedDEK) != cryptoio.KeySize+cryptoio.TagSize:
		return fmt.Errorf("%w: wrapped key length %d", ErrInvalidKeyFile, len(kf.WrappedDEK))
	}
	return kf.Params.validate()
}

func ParseKeyFile(data []byte) (*KeyFile, error) {
	var kf KeyFile
	if err := json.Unmarshal(data, &kf); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidKeyFile, err)
	}
	if err := kf.validate(); err != nil {
		return nil, err
	}
	return &kf, nil
}

// LoadKeyFile returns an error matching fs.ErrNotExist if the vault has not
// been set up yet.
func LoadKeyFile(path string) (*KeyFile, error) {
	data, err := os.ReadFile(path) //nolint:gosec // path comes from server config, not from clients
	if err != nil {
		return nil, err
	}
	return ParseKeyFile(data)
}

func (kf *KeyFile) Save(path string) error {
	data, err := json.MarshalIndent(kf, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(path, append(data, '\n'), 0o600)
}

// Password policy for new passwords. Login accepts anything up to
// MaxPasswordBytes so that a policy change never locks anyone out.
const (
	MinPasswordLen   = 8 // runes
	MaxPasswordBytes = 1024
)

var (
	ErrNotInitialized     = errors.New("auth: vault not initialized")
	ErrAlreadyInitialized = errors.New("auth: vault already initialized")
	ErrLocked             = errors.New("auth: vault locked")
	ErrPasswordPolicy     = fmt.Errorf("auth: password must have at least %d characters and at most %d bytes", MinPasswordLen, MaxPasswordBytes)
	// ErrConflict means auth.json changed while a password was being checked,
	// e.g. two concurrent password changes.
	ErrConflict = errors.New("auth: password changed concurrently")
	// ErrInconsistent means the data dir holds a catalog but no auth.json.
	// Setup refuses to touch it: the catalog may be real data whose key
	// file was lost.
	ErrInconsistent = errors.New("auth: data dir contains a catalog but no " + KeyFileName)
	ErrClosed       = errors.New("auth: vault closed")
)

// Jobs is the part of the media job manager the vault lifecycle depends on.
type Jobs interface {
	ActiveJobs() int
	// CancelAll must return only after canceled jobs have cleaned up.
	CancelAll()
	Subscribe() (<-chan struct{}, func())
}

type VaultConfig struct {
	DataDir string
	// Params are used for new and re-wrapped key files (default
	// DefaultParams). Existing key files keep the parameters they store.
	Params     Params
	SessionTTL time.Duration // inactivity timeout, required
	Jobs       Jobs          // nil if there are no background jobs
	KDF        *KDFLimiter   // default: 2 concurrent, wait up to 3s
	Now        func() time.Time
	Logger     *slog.Logger
}

// Vault holds the unlock state. It locks itself as soon as no session is valid
// and no media job is active.
type Vault struct {
	cfg     VaultConfig
	keyPath string
	log     *slog.Logger

	mu       sync.Mutex
	closed   bool
	kf       *KeyFile // nil until set up
	kfGen    uint64   // incremented whenever auth.json changes
	dek      []byte
	store    *catalog.Store
	sessions *sessions
	done     chan struct{} // closed when the current unlock period ends

	stop chan struct{}
	wg   sync.WaitGroup
}

// Unlocked is what Vault.Use hands to its callback.
type Unlocked struct {
	Store *catalog.Store
	// DEK must not be retained or modified after the callback returns;
	// copy it if needed (media.Manager does).
	DEK []byte
	// Done is closed when the vault locks. Long-running responses (media
	// streams, event streams) end when it fires.
	Done <-chan struct{}
}

// OpenVault loads auth.json if present and starts the background loop that
// expires sessions and locks the vault. Close stops it.
func OpenVault(cfg VaultConfig) (*Vault, error) {
	if cfg.DataDir == "" || cfg.SessionTTL <= 0 {
		return nil, errors.New("auth: data dir and session TTL are required")
	}
	if cfg.Params == (Params{}) {
		cfg.Params = DefaultParams
	}
	if err := cfg.Params.validate(); err != nil {
		return nil, err
	}
	if cfg.KDF == nil {
		cfg.KDF = NewKDFLimiter(2, 3*time.Second)
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	v := &Vault{
		cfg:      cfg,
		keyPath:  filepath.Join(cfg.DataDir, KeyFileName),
		log:      cfg.Logger,
		sessions: newSessions(cfg.SessionTTL),
		done:     closedChan(),
		stop:     make(chan struct{}),
	}
	kf, err := LoadKeyFile(v.keyPath)
	switch {
	case err == nil:
		v.kf = kf
	case !errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("auth: load %s: %w", KeyFileName, err)
	}
	var jobsCh <-chan struct{}
	unsubscribe := func() {}
	if cfg.Jobs != nil {
		jobsCh, unsubscribe = cfg.Jobs.Subscribe()
	}
	v.wg.Add(1)
	go v.loop(jobsCh, unsubscribe)
	return v, nil
}

func closedChan() chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}

func (v *Vault) sweepInterval() time.Duration {
	return min(max(v.cfg.SessionTTL/10, time.Second), time.Minute)
}

func (v *Vault) loop(jobsCh <-chan struct{}, unsubscribe func()) {
	defer v.wg.Done()
	defer unsubscribe()
	t := time.NewTicker(v.sweepInterval())
	defer t.Stop()
	for {
		select {
		case <-v.stop:
			return
		case <-t.C:
			v.Sweep()
		case _, ok := <-jobsCh:
			if !ok {
				jobsCh = nil
				continue
			}
			v.mu.Lock()
			v.autoLockLocked()
			v.mu.Unlock()
		}
	}
}

func (v *Vault) Close() {
	v.mu.Lock()
	if v.closed {
		v.mu.Unlock()
		return
	}
	v.closed = true
	v.lockLocked("shutdown")
	v.mu.Unlock()
	close(v.stop)
	v.wg.Wait()
}

func (v *Vault) Initialized() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.kf != nil
}

func (v *Vault) Unlocked() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.store != nil
}

func (v *Vault) Recovered() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.store != nil && v.store.Recovered()
}

func checkPolicy(pw []byte) error {
	if len(pw) > MaxPasswordBytes || !utf8.Valid(pw) || utf8.RuneCount(pw) < MinPasswordLen {
		return ErrPasswordPolicy
	}
	return nil
}

// Setup creates and unlocks the vault and returns a new session. It succeeds at
// most once, also under concurrent calls.
func (v *Vault) Setup(ctx context.Context, password []byte) (string, error) {
	if err := checkPolicy(password); err != nil {
		return "", err
	}
	if v.Initialized() {
		return "", ErrAlreadyInitialized
	}
	release, err := v.cfg.KDF.Acquire(ctx)
	if err != nil {
		return "", err
	}
	defer release()

	// Holding the lock through key derivation makes setup race-free; there
	// are no sessions yet that could be blocked by it.
	v.mu.Lock()
	defer v.mu.Unlock()
	switch {
	case v.closed:
		return "", ErrClosed
	case v.kf != nil:
		return "", ErrAlreadyInitialized
	}
	kf, dek, err := NewKeyFile(password, v.cfg.Params)
	if err != nil {
		return "", err
	}
	store, err := catalog.Create(v.cfg.DataDir, dek)
	if err != nil {
		cryptoio.Wipe(dek)
		if errors.Is(err, catalog.ErrCatalogExists) {
			return "", ErrInconsistent
		}
		return "", fmt.Errorf("auth: create catalog: %w", err)
	}
	if err := kf.Save(v.keyPath); err != nil {
		store.Close()
		cryptoio.Wipe(dek)
		// Without auth.json the new catalog could never be opened, and it
		// would make the next setup attempt fail with ErrInconsistent.
		_ = os.Remove(filepath.Join(v.cfg.DataDir, catalog.FileName))
		return "", fmt.Errorf("auth: save %s: %w", KeyFileName, err)
	}
	v.kf = kf
	v.kfGen++
	v.unlockLocked(dek, store)
	v.log.Info("vault set up")
	return v.sessions.create(v.cfg.Now()), nil
}

// Login returns a new session. The first login also unlocks the vault and
// cleans up files left behind by a crash.
func (v *Vault) Login(ctx context.Context, password []byte) (string, error) {
	v.mu.Lock()
	kf, gen, closed := v.kf, v.kfGen, v.closed
	v.mu.Unlock()
	switch {
	case closed:
		return "", ErrClosed
	case kf == nil:
		return "", ErrNotInitialized
	case len(password) == 0 || len(password) > MaxPasswordBytes:
		return "", ErrWrongPassword
	}
	release, err := v.cfg.KDF.Acquire(ctx)
	if err != nil {
		return "", err
	}
	dek, err := kf.Unwrap(password)
	release()
	if err != nil {
		return "", err
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	switch {
	case v.closed:
		cryptoio.Wipe(dek)
		return "", ErrClosed
	case v.kfGen != gen:
		// The password was changed while this one was being checked.
		cryptoio.Wipe(dek)
		return "", ErrWrongPassword
	}
	if v.store == nil {
		store, err := catalog.Open(v.cfg.DataDir, dek)
		if err != nil {
			cryptoio.Wipe(dek)
			return "", fmt.Errorf("auth: open catalog: %w", err)
		}
		// No job can be running yet (jobs need an unlocked vault), so
		// files of in-progress jobs cannot be mistaken for orphans.
		stats, err := store.Cleanup()
		if err != nil {
			v.log.Warn("cleanup after unlock failed", "error", err)
		}
		if stats.TempFiles > 0 {
			v.log.Info("removed temporary files after unlock", "count", stats.TempFiles)
		}
		if stats.Orphans > 0 {
			v.log.Warn("moved files without a catalog entry", "count", stats.Orphans, "dir", catalog.OrphansDir)
		}
		if store.Recovered() {
			v.log.Warn("catalog was recovered from its backup generation")
		}
		v.unlockLocked(dek, store)
		v.log.Info("vault unlocked")
	} else {
		cryptoio.Wipe(dek)
	}
	return v.sessions.create(v.cfg.Now()), nil
}

func (v *Vault) unlockLocked(dek []byte, store *catalog.Store) {
	v.dek = dek
	v.store = store
	v.done = make(chan struct{})
}

// Authenticate reports whether id is a valid session and counts the call as
// activity for the inactivity timeout.
func (v *Vault) Authenticate(id string) bool {
	return v.checkSession(id, true)
}

// SessionValid is Authenticate without counting as activity, for status
// checks and long-lived event streams that must not keep a session alive.
func (v *Vault) SessionValid(id string) bool {
	return v.checkSession(id, false)
}

func (v *Vault) checkSession(id string, touch bool) bool {
	if id == "" {
		return false
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.store == nil {
		return false
	}
	ok := v.sessions.valid(id, v.cfg.Now(), touch)
	if !ok {
		v.autoLockLocked()
	}
	return ok
}

func (v *Vault) Logout(id string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.sessions.remove(id)
	v.autoLockLocked()
}

func (v *Vault) Lock() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.lockLocked("manual")
}

func (v *Vault) Sweep() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.sessions.sweep(v.cfg.Now())
	v.autoLockLocked()
}

func (v *Vault) autoLockLocked() {
	if v.store == nil || v.sessions.len() > 0 {
		return
	}
	if v.cfg.Jobs != nil && v.cfg.Jobs.ActiveJobs() > 0 {
		return
	}
	v.lockLocked("auto")
}

func (v *Vault) lockLocked(reason string) {
	v.sessions.clear()
	// Jobs hold their own DEK copy and must be gone before the catalog
	// closes. New jobs cannot start: that needs Use, which waits for mu.
	if v.cfg.Jobs != nil {
		v.cfg.Jobs.CancelAll()
	}
	if v.store == nil {
		return
	}
	v.store.Close()
	cryptoio.Wipe(v.dek)
	v.dek, v.store = nil, nil
	close(v.done)
	v.log.Info("vault locked", "reason", reason)
}

// Use runs fn with the open catalog while holding the vault's lock, so the
// vault cannot lock in between. fn must not block for long.
func (v *Vault) Use(fn func(Unlocked) error) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.store == nil {
		return ErrLocked
	}
	return fn(Unlocked{Store: v.store, DEK: v.dek, Done: v.done})
}

// ChangePassword ends all sessions except sessionID, so devices logged in with
// the old password are logged out.
func (v *Vault) ChangePassword(ctx context.Context, sessionID string, oldPassword, newPassword []byte) error {
	if err := checkPolicy(newPassword); err != nil {
		return err
	}
	v.mu.Lock()
	kf, gen := v.kf, v.kfGen
	v.mu.Unlock()
	if kf == nil {
		return ErrNotInitialized
	}
	if len(oldPassword) == 0 || len(oldPassword) > MaxPasswordBytes {
		return ErrWrongPassword
	}
	release, err := v.cfg.KDF.Acquire(ctx)
	if err != nil {
		return err
	}
	newKF, err := kf.ChangePassword(oldPassword, newPassword, v.cfg.Params)
	release()
	if err != nil {
		return err
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	if v.kfGen != gen {
		return ErrConflict
	}
	if err := newKF.Save(v.keyPath); err != nil {
		return fmt.Errorf("auth: save %s: %w", KeyFileName, err)
	}
	v.kf = newKF
	v.kfGen++
	v.sessions.removeOthers(sessionID)
	v.autoLockLocked()
	v.log.Info("password changed")
	return nil
}
