package auth

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ngrie/obscura/internal/catalog"
)

const (
	testPassword = "correct horse battery"
	testTTL      = time.Hour
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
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

type fakeJobs struct {
	mu       sync.Mutex
	active   int
	canceled int
	subs     map[chan struct{}]bool
}

func newFakeJobs() *fakeJobs { return &fakeJobs{subs: map[chan struct{}]bool{}} }

func (f *fakeJobs) ActiveJobs() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.active
}

func (f *fakeJobs) CancelAll() {
	f.mu.Lock()
	f.canceled++
	f.active = 0
	f.mu.Unlock()
	f.notify()
}

func (f *fakeJobs) Subscribe() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	f.mu.Lock()
	f.subs[ch] = true
	f.mu.Unlock()
	return ch, func() {
		f.mu.Lock()
		if f.subs[ch] {
			delete(f.subs, ch)
			close(ch)
		}
		f.mu.Unlock()
	}
}

func (f *fakeJobs) set(n int) {
	f.mu.Lock()
	f.active = n
	f.mu.Unlock()
	f.notify()
}

func (f *fakeJobs) notify() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for ch := range f.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (f *fakeJobs) closeAll() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for ch := range f.subs {
		close(ch)
		delete(f.subs, ch)
	}
}

func (f *fakeJobs) cancelCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.canceled
}

type testVault struct {
	*Vault
	dir   string
	clock *fakeClock
	jobs  *fakeJobs
}

func newTestVault(t *testing.T, mod ...func(*VaultConfig)) *testVault {
	t.Helper()
	tv := &testVault{dir: t.TempDir(), clock: newFakeClock(), jobs: newFakeJobs()}
	cfg := VaultConfig{
		DataDir:    tv.dir,
		Params:     testParams,
		SessionTTL: testTTL,
		Jobs:       tv.jobs,
		Now:        tv.clock.Now,
	}
	for _, m := range mod {
		m(&cfg)
	}
	v, err := OpenVault(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(v.Close)
	tv.Vault = v
	return tv
}

func (tv *testVault) setup(t *testing.T) string {
	t.Helper()
	id, err := tv.Setup(t.Context(), []byte(testPassword))
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (tv *testVault) login(t *testing.T, pw string) string {
	t.Helper()
	id, err := tv.Login(t.Context(), []byte(pw))
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (tv *testVault) store(t *testing.T) *catalog.Store {
	t.Helper()
	var s *catalog.Store
	if err := tv.Use(func(u Unlocked) error { s = u.Store; return nil }); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestOpenVaultConfig(t *testing.T) {
	if _, err := OpenVault(VaultConfig{SessionTTL: time.Hour}); err == nil {
		t.Error("missing data dir accepted")
	}
	if _, err := OpenVault(VaultConfig{DataDir: t.TempDir()}); err == nil {
		t.Error("missing TTL accepted")
	}
	if _, err := OpenVault(VaultConfig{DataDir: t.TempDir(), SessionTTL: time.Hour, Params: Params{Time: 1}}); err == nil {
		t.Error("invalid params accepted")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, KeyFileName), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenVault(VaultConfig{DataDir: dir, SessionTTL: time.Hour}); !errors.Is(err, ErrInvalidKeyFile) {
		t.Errorf("corrupt auth.json: %v", err)
	}
	// Defaults: no jobs, default params, real clock.
	v, err := OpenVault(VaultConfig{DataDir: t.TempDir(), SessionTTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if v.cfg.Params != DefaultParams || v.Initialized() || v.Unlocked() {
		t.Errorf("unexpected defaults: %+v", v.cfg.Params)
	}
	v.Close()
	v.Close() // idempotent
}

func TestSetupUnlocksAndCreatesSession(t *testing.T) {
	tv := newTestVault(t)
	if tv.Initialized() {
		t.Fatal("fresh vault initialized")
	}
	if _, err := tv.Login(t.Context(), []byte(testPassword)); !errors.Is(err, ErrNotInitialized) {
		t.Errorf("login before setup: %v", err)
	}
	id := tv.setup(t)
	if !tv.Initialized() || !tv.Unlocked() || !tv.Authenticate(id) {
		t.Fatal("setup did not unlock with a valid session")
	}
	for _, f := range []string{KeyFileName, catalog.FileName} {
		if _, err := os.Stat(filepath.Join(tv.dir, f)); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
	if _, err := tv.Setup(t.Context(), []byte(testPassword)); !errors.Is(err, ErrAlreadyInitialized) {
		t.Errorf("second setup: %v", err)
	}
	// A restarted process sees the existing key file.
	tv.Close()
	v2, err := OpenVault(VaultConfig{DataDir: tv.dir, SessionTTL: time.Hour, Params: testParams})
	if err != nil {
		t.Fatal(err)
	}
	defer v2.Close()
	if !v2.Initialized() || v2.Unlocked() {
		t.Error("restart: want initialized and locked")
	}
	if _, err := v2.Setup(t.Context(), []byte(testPassword)); !errors.Is(err, ErrAlreadyInitialized) {
		t.Errorf("setup after restart: %v", err)
	}
}

func TestSetupOnceUnderConcurrency(t *testing.T) {
	tv := newTestVault(t, func(c *VaultConfig) { c.KDF = NewKDFLimiter(8, time.Minute) })
	const n = 8
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() {
			_, err := tv.Setup(context.Background(), []byte(testPassword))
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	ok := 0
	for err := range errs {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, ErrAlreadyInitialized):
			t.Errorf("unexpected error: %v", err)
		}
	}
	if ok != 1 {
		t.Fatalf("%d setups succeeded, want 1", ok)
	}
}

func TestSetupPasswordPolicy(t *testing.T) {
	tv := newTestVault(t)
	for _, pw := range []string{"", "short", "\xff\xfe\xfd\xfc\xfb\xfa\xf9\xf8", string(bytes.Repeat([]byte("a"), MaxPasswordBytes+1))} {
		if _, err := tv.Setup(t.Context(), []byte(pw)); !errors.Is(err, ErrPasswordPolicy) {
			t.Errorf("password %.10q: %v", pw, err)
		}
	}
	// Eight multi-byte characters are enough.
	if _, err := tv.Setup(t.Context(), []byte("äöüßäöüß")); err != nil {
		t.Errorf("unicode password: %v", err)
	}
}

func TestSetupRefusesExistingCatalog(t *testing.T) {
	tv := newTestVault(t)
	if err := os.WriteFile(filepath.Join(tv.dir, catalog.FileName), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := tv.Setup(t.Context(), []byte(testPassword)); !errors.Is(err, ErrInconsistent) {
		t.Fatalf("got %v", err)
	}
	if tv.Initialized() {
		t.Error("initialized after failed setup")
	}
}

func TestSetupRollsBackWhenKeyFileCannotBeSaved(t *testing.T) {
	tv := newTestVault(t)
	// A directory in place of auth.json makes the atomic rename fail.
	if err := os.Mkdir(filepath.Join(tv.dir, KeyFileName), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tv.dir, KeyFileName, "x"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := tv.Setup(t.Context(), []byte(testPassword)); err == nil {
		t.Fatal("setup succeeded")
	}
	if _, err := os.Stat(filepath.Join(tv.dir, catalog.FileName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("catalog left behind: %v", err)
	}
	if tv.Initialized() || tv.Unlocked() {
		t.Error("vault state changed by failed setup")
	}
}

func TestSetupCatalogError(t *testing.T) {
	tv := newTestVault(t)
	// A file where the media directory belongs makes catalog.Create fail.
	if err := os.WriteFile(filepath.Join(tv.dir, catalog.MediaDir), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := tv.Setup(t.Context(), []byte(testPassword)); err == nil || errors.Is(err, ErrInconsistent) {
		t.Fatalf("got %v", err)
	}
}

func TestLoginLifecycle(t *testing.T) {
	tv := newTestVault(t)
	s1 := tv.setup(t)
	tv.Lock()
	if tv.Unlocked() || tv.Authenticate(s1) {
		t.Fatal("lock left the vault usable")
	}

	for _, pw := range []string{"wrong password", "", string(bytes.Repeat([]byte("a"), MaxPasswordBytes+1))} {
		if _, err := tv.Login(t.Context(), []byte(pw)); !errors.Is(err, ErrWrongPassword) {
			t.Errorf("login %.10q: %v", pw, err)
		}
	}
	if tv.Unlocked() {
		t.Fatal("wrong password unlocked")
	}

	a := tv.login(t, testPassword)
	store := tv.store(t)
	b := tv.login(t, testPassword) // second device
	if a == b || !tv.Authenticate(a) || !tv.Authenticate(b) {
		t.Fatal("sessions not independent")
	}
	if tv.store(t) != store {
		t.Error("second login reopened the catalog")
	}

	tv.Logout(a)
	if tv.Authenticate(a) || !tv.Unlocked() {
		t.Fatal("logout of one session must keep the vault unlocked")
	}
	tv.Logout(b)
	if tv.Unlocked() {
		t.Fatal("vault still unlocked after the last logout")
	}
	if err := tv.Use(func(Unlocked) error { return nil }); !errors.Is(err, ErrLocked) {
		t.Errorf("Use on locked vault: %v", err)
	}
}

func TestUnlockMovesOrphans(t *testing.T) {
	tv := newTestVault(t)
	tv.setup(t)
	tv.Lock()
	orphan := filepath.Join(tv.dir, catalog.MediaDir, catalog.NewID()+catalog.MediaExt)
	if err := os.WriteFile(orphan, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	tv.login(t, testPassword)
	if _, err := os.Stat(orphan); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("orphan still in place after unlock: %v", err)
	}
	if _, err := os.Stat(filepath.Join(tv.dir, catalog.OrphansDir, filepath.Base(orphan))); err != nil {
		t.Errorf("orphan not kept: %v", err)
	}
	if tv.Recovered() {
		t.Error("unexpected recovery")
	}
}

func TestUnlockRecoveredCatalog(t *testing.T) {
	tv := newTestVault(t)
	tv.setup(t)
	// A second save creates the backup generation.
	if _, err := tv.store(t).Add(catalog.Item{ID: catalog.NewID(), Kind: catalog.KindImage, MimeType: "image/png", Title: "x"}); err != nil {
		t.Fatal(err)
	}
	tv.Lock()
	if err := os.WriteFile(filepath.Join(tv.dir, catalog.FileName), []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	tv.login(t, testPassword)
	if !tv.Recovered() {
		t.Error("Recovered() = false")
	}
}

func TestLoginCatalogUnreadable(t *testing.T) {
	tv := newTestVault(t)
	tv.setup(t)
	tv.Lock()
	if err := os.WriteFile(filepath.Join(tv.dir, catalog.FileName), []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := tv.Login(t.Context(), []byte(testPassword)); !errors.Is(err, catalog.ErrUnreadable) {
		t.Fatalf("got %v", err)
	}
	if tv.Unlocked() {
		t.Error("unlocked without catalog")
	}
}

func TestSessionExpiryAutoLocks(t *testing.T) {
	tv := newTestVault(t)
	a := tv.setup(t)
	b := tv.login(t, testPassword)

	tv.clock.Advance(testTTL / 2)
	if !tv.Authenticate(a) { // activity extends a
		t.Fatal("a expired early")
	}
	tv.clock.Advance(testTTL/2 + time.Second) // b idle for > TTL
	if !tv.SessionValid(a) {
		t.Fatal("a should still be valid")
	}
	tv.Sweep()
	if tv.SessionValid(b) || !tv.Unlocked() {
		t.Fatal("b should be expired, vault unlocked")
	}

	// SessionValid does not count as activity: a was last active TTL/2+1s
	// ago and expires TTL after that.
	tv.clock.Advance(testTTL/2 - 2*time.Second)
	if !tv.SessionValid(a) {
		t.Fatal("a expired early")
	}
	tv.clock.Advance(time.Second)
	tv.Sweep()
	if tv.Unlocked() {
		t.Fatal("vault still unlocked after the last session expired")
	}
	if tv.jobs.cancelCount() != 1 {
		t.Errorf("CancelAll calls: %d", tv.jobs.cancelCount())
	}
}

func TestExpiredSessionOnAuthenticateLocks(t *testing.T) {
	tv := newTestVault(t)
	id := tv.setup(t)
	tv.clock.Advance(testTTL)
	if tv.Authenticate(id) {
		t.Fatal("expired session accepted")
	}
	if tv.Unlocked() {
		t.Fatal("vault should lock when its last session is found expired")
	}
	if tv.Authenticate("") || tv.SessionValid("nope") {
		t.Error("bogus session accepted")
	}
}

func TestActiveJobKeepsVaultUnlocked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tv := newTestVault(t, func(c *VaultConfig) { c.Now = nil })
		id := tv.setup(t)
		tv.jobs.set(1)
		synctest.Wait()

		tv.Logout(id)
		if !tv.Unlocked() {
			t.Fatal("vault locked while a job is active")
		}
		var done <-chan struct{}
		_ = tv.Use(func(u Unlocked) error { done = u.Done; return nil })

		tv.jobs.set(0) // the last job finishes
		synctest.Wait()
		if tv.Unlocked() {
			t.Fatal("vault still unlocked after the last job finished")
		}
		select {
		case <-done:
		default:
			t.Error("Done not closed on lock")
		}
		if tv.jobs.cancelCount() != 1 {
			t.Errorf("CancelAll calls: %d", tv.jobs.cancelCount())
		}
	})
}

func TestBackgroundSweepLocks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tv := newTestVault(t, func(c *VaultConfig) { c.Now = nil })
		tv.setup(t)
		time.Sleep(testTTL + tv.sweepInterval())
		synctest.Wait()
		if tv.Unlocked() {
			t.Fatal("background sweep did not lock the vault")
		}
	})
}

func TestJobsChannelClosed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tv := newTestVault(t, func(c *VaultConfig) { c.Now = nil })
		tv.jobs.closeAll() // e.g. the media manager shut down first
		synctest.Wait()
		tv.Close()
	})
}

func TestManualLockCancelsJobs(t *testing.T) {
	tv := newTestVault(t)
	a := tv.setup(t)
	b := tv.login(t, testPassword)
	tv.jobs.set(2)
	tv.Lock()
	if tv.Unlocked() || tv.Authenticate(a) || tv.Authenticate(b) {
		t.Fatal("lock left sessions or the DEK behind")
	}
	if tv.jobs.ActiveJobs() != 0 || tv.jobs.cancelCount() != 1 {
		t.Errorf("jobs not canceled: active %d, cancels %d", tv.jobs.ActiveJobs(), tv.jobs.cancelCount())
	}
	tv.Lock() // locking a locked vault is harmless
}

func TestUseHandsOutUnlockedState(t *testing.T) {
	tv := newTestVault(t)
	tv.setup(t)
	var dek []byte
	if err := tv.Use(func(u Unlocked) error {
		dek = u.DEK
		if u.Store == nil || u.Done == nil || len(u.DEK) != 32 {
			t.Errorf("incomplete: %+v", u)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sentinel := errors.New("x")
	if err := tv.Use(func(Unlocked) error { return sentinel }); !errors.Is(err, sentinel) {
		t.Errorf("callback error not returned: %v", err)
	}
	tv.Lock()
	if !bytes.Equal(dek, make([]byte, 32)) {
		t.Error("DEK not wiped on lock")
	}
}

func TestVaultChangePassword(t *testing.T) {
	tv := newTestVault(t)
	me := tv.setup(t)
	other := tv.login(t, testPassword)
	ctx := t.Context()
	const newPassword = "new correct horse"

	if err := tv.ChangePassword(ctx, me, []byte("wrong password"), []byte(newPassword)); !errors.Is(err, ErrWrongPassword) {
		t.Errorf("wrong old password: %v", err)
	}
	if err := tv.ChangePassword(ctx, me, nil, []byte(newPassword)); !errors.Is(err, ErrWrongPassword) {
		t.Errorf("empty old password: %v", err)
	}
	if err := tv.ChangePassword(ctx, me, []byte(testPassword), []byte("short")); !errors.Is(err, ErrPasswordPolicy) {
		t.Errorf("weak new password: %v", err)
	}
	if !tv.Authenticate(other) {
		t.Fatal("failed changes must not end sessions")
	}
	if err := tv.ChangePassword(ctx, me, []byte(testPassword), []byte(newPassword)); err != nil {
		t.Fatal(err)
	}
	if !tv.Authenticate(me) || tv.Authenticate(other) {
		t.Error("want only the changing session to survive")
	}
	if _, err := tv.Login(ctx, []byte(testPassword)); !errors.Is(err, ErrWrongPassword) {
		t.Errorf("old password still works: %v", err)
	}
	tv.login(t, newPassword)

	// The change is persisted and the DEK is unchanged: the catalog still
	// opens after a restart.
	tv.Close()
	v2, err := OpenVault(VaultConfig{DataDir: tv.dir, SessionTTL: time.Hour, Params: testParams})
	if err != nil {
		t.Fatal(err)
	}
	defer v2.Close()
	if _, err := v2.Login(ctx, []byte(newPassword)); err != nil {
		t.Fatalf("login after restart: %v", err)
	}
}

func TestChangePasswordNotInitialized(t *testing.T) {
	tv := newTestVault(t)
	if err := tv.ChangePassword(t.Context(), "x", []byte(testPassword), []byte("new password!")); !errors.Is(err, ErrNotInitialized) {
		t.Errorf("got %v", err)
	}
}

func TestChangePasswordSaveError(t *testing.T) {
	tv := newTestVault(t)
	me := tv.setup(t)
	path := filepath.Join(tv.dir, KeyFileName)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "x"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := tv.ChangePassword(t.Context(), me, []byte(testPassword), []byte("new password!")); err == nil {
		t.Fatal("change succeeded without saving")
	}
	// The old password still works in memory.
	tv.login(t, testPassword)
}

// blockingKDF occupies every slot of the limiter until release is called.
func blockingKDF(t *testing.T, l *KDFLimiter) (release func()) {
	t.Helper()
	var rels []func()
	for range cap(l.slots) {
		r, err := l.Acquire(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		rels = append(rels, r)
	}
	return func() {
		for _, r := range rels {
			r()
		}
	}
}

func TestKDFBusy(t *testing.T) {
	kdf := NewKDFLimiter(1, 0)
	tv := newTestVault(t, func(c *VaultConfig) { c.KDF = kdf })
	release := blockingKDF(t, kdf)
	if _, err := tv.Setup(t.Context(), []byte(testPassword)); !errors.Is(err, ErrBusy) {
		t.Errorf("setup: %v", err)
	}
	release()
	me := tv.setup(t)

	release = blockingKDF(t, kdf)
	if _, err := tv.Login(t.Context(), []byte(testPassword)); !errors.Is(err, ErrBusy) {
		t.Errorf("login: %v", err)
	}
	if err := tv.ChangePassword(t.Context(), me, []byte(testPassword), []byte("new password!")); !errors.Is(err, ErrBusy) {
		t.Errorf("change password: %v", err)
	}
	release()
}

// TestGenerationConflict changes auth.json while Login and ChangePassword
// wait for key derivation, i.e. after they took their snapshot of it.
func TestGenerationConflict(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		kdf := NewKDFLimiter(1, time.Hour)
		tv := newTestVault(t, func(c *VaultConfig) { c.Now = nil; c.KDF = kdf })
		me := tv.setup(t)
		bump := func() {
			tv.mu.Lock()
			tv.kfGen++
			tv.mu.Unlock()
		}
		run := func(op func() error) error {
			release := blockingKDF(t, kdf)
			errc := make(chan error, 1)
			go func() { errc <- op() }()
			synctest.Wait() // op holds its snapshot and waits for the KDF
			bump()
			release()
			return <-errc
		}
		err := run(func() error {
			_, err := tv.Login(context.Background(), []byte(testPassword))
			return err
		})
		if !errors.Is(err, ErrWrongPassword) {
			t.Errorf("login: %v", err)
		}
		kf := tv.kf
		err = run(func() error {
			return tv.ChangePassword(context.Background(), me, []byte(testPassword), []byte("new password!"))
		})
		if !errors.Is(err, ErrConflict) {
			t.Errorf("change password: %v", err)
		}
		if tv.kf != kf {
			t.Error("key file replaced despite conflict")
		}
		tv.Close()
	})
}

func TestClosedVault(t *testing.T) {
	tv := newTestVault(t)
	tv.setup(t)
	tv.Close()
	if _, err := tv.Login(t.Context(), []byte(testPassword)); !errors.Is(err, ErrClosed) {
		t.Errorf("login: %v", err)
	}
	tv2 := newTestVault(t)
	tv2.Close()
	if _, err := tv2.Setup(t.Context(), []byte(testPassword)); !errors.Is(err, ErrClosed) {
		t.Errorf("setup: %v", err)
	}
}

func TestVaultLogsNoSecrets(t *testing.T) {
	var buf bytes.Buffer
	tv := newTestVault(t, func(c *VaultConfig) { c.Logger = slog.New(slog.NewTextHandler(&buf, nil)) })
	id := tv.setup(t)
	tv.Logout(id)
	tv.login(t, testPassword)
	tv.Lock()
	if bytes.Contains(buf.Bytes(), []byte(testPassword)) || bytes.Contains(buf.Bytes(), []byte(id)) {
		t.Errorf("log leaks secrets:\n%s", buf.String())
	}
	if !bytes.Contains(buf.Bytes(), []byte("vault locked")) {
		t.Errorf("missing lock message:\n%s", buf.String())
	}
}
