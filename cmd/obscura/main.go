// Command obscura runs the encrypted media library server. It is configured
// through the OBSCURA_* environment variables described in the README.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ngrie/obscura/internal/auth"
	"github.com/ngrie/obscura/internal/catalog"
	"github.com/ngrie/obscura/internal/media"
	"github.com/ngrie/obscura/internal/web"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Getenv, os.Stderr, nil)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "obscura:", err)
		os.Exit(1)
	}
}

type config struct {
	listenAddr     string
	origin         string
	dataDir        string
	workDir        string
	sessionTTL     time.Duration
	maxUpload      int64
	workers        int
	trustedProxies []netip.Prefix
	logLevel       slog.Level
}

func loadConfig(getenv func(string) string) (config, error) {
	env := func(key, def string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return def
	}
	c := config{
		listenAddr: env("OBSCURA_LISTEN_ADDR", ":8080"),
		origin:     env("OBSCURA_ORIGIN", "http://localhost:8080"),
		dataDir:    env("OBSCURA_DATA_DIR", "data"),
		workDir:    env("OBSCURA_WORK_DIR", "work"),
	}
	var err error
	if c.sessionTTL, err = time.ParseDuration(env("OBSCURA_SESSION_TTL", "12h")); err != nil || c.sessionTTL < time.Minute {
		return c, errors.New("OBSCURA_SESSION_TTL must be a duration of at least 1m, e.g. 12h")
	}
	if c.maxUpload, err = parseSize(env("OBSCURA_MAX_UPLOAD", "4G")); err != nil {
		return c, fmt.Errorf("OBSCURA_MAX_UPLOAD: %w", err)
	}
	if c.workers, err = strconv.Atoi(env("OBSCURA_WORKERS", "1")); err != nil || c.workers < 1 || c.workers > 64 {
		return c, errors.New("OBSCURA_WORKERS must be a number between 1 and 64")
	}
	if c.trustedProxies, err = auth.ParseTrustedProxies(getenv("OBSCURA_TRUSTED_PROXIES")); err != nil {
		return c, fmt.Errorf("OBSCURA_TRUSTED_PROXIES: %w", err)
	}
	if err := c.logLevel.UnmarshalText([]byte(env("OBSCURA_LOG_LEVEL", "info"))); err != nil {
		return c, errors.New("OBSCURA_LOG_LEVEL must be debug, info, warn or error")
	}
	if _, _, err := web.ParseOrigin(c.origin); err != nil {
		return c, fmt.Errorf("OBSCURA_ORIGIN: %w", err)
	}
	if c.dataDir, err = filepath.Abs(c.dataDir); err != nil {
		return c, err
	}
	if c.workDir, err = filepath.Abs(c.workDir); err != nil {
		return c, err
	}
	return c, nil
}

// parseSize parses a byte count with an optional binary suffix: "512M",
// "4G", "4GiB", "1T", "1048576".
func parseSize(s string) (int64, error) {
	s = strings.ToUpper(strings.TrimSpace(s))
	s = strings.TrimSuffix(strings.TrimSuffix(s, "IB"), "B")
	mult := int64(1)
	if s != "" {
		if i := strings.IndexByte("KMGT", s[len(s)-1]); i >= 0 {
			mult = 1 << (10 * (i + 1))
			s = s[:len(s)-1]
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return 0, errors.New("must be a positive size like 4G or 512M")
	}
	if n > math.MaxInt64/mult {
		return 0, errors.New("size too large")
	}
	return n * mult, nil
}

func prepareDirs(c config, log *slog.Logger) error {
	for _, dir := range []string{
		c.dataDir,
		filepath.Join(c.dataDir, catalog.MediaDir),
		filepath.Join(c.dataDir, catalog.ThumbsDir),
		filepath.Join(c.dataDir, media.StagingDir),
		c.workDir,
	} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		if st, err := os.Stat(dir); err == nil && st.Mode().Perm()&0o077 != 0 {
			log.Warn("directory is accessible by other users", "dir", dir, "mode", st.Mode().Perm().String())
		}
	}
	return nil
}

// run starts the server and blocks until ctx is canceled. ready, if not nil,
// receives the listener address once the server accepts connections.
func run(ctx context.Context, getenv func(string) string, logOut io.Writer, ready chan<- net.Addr) error {
	c, err := loadConfig(getenv)
	if err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(logOut, &slog.HandlerOptions{Level: c.logLevel}))

	if err := prepareDirs(c, log); err != nil {
		if errors.Is(err, fs.ErrPermission) {
			// Typical for a bind mount that the container user does not own.
			return fmt.Errorf("prepare directories: %w (running as uid %d, gid %d)", err, os.Getuid(), os.Getgid())
		}
		return fmt.Errorf("prepare directories: %w", err)
	}
	// Libraries and child processes must never fall back to a temp dir on
	// persistent disk.
	if err := os.Setenv("TMPDIR", c.workDir); err != nil {
		return err
	}

	// The manager lives as long as the process; Close ends it.
	jobs, err := media.New(media.Config{DataDir: c.dataDir, WorkDir: c.workDir, Workers: c.workers}) //nolint:contextcheck // see above
	if err != nil {
		return err
	}
	defer jobs.Close()

	vault, err := auth.OpenVault(auth.VaultConfig{
		DataDir:    c.dataDir,
		SessionTTL: c.sessionTTL,
		Jobs:       jobs,
		Logger:     log,
	})
	if err != nil {
		return err
	}
	defer vault.Close()

	handler, err := web.New(web.Config{
		Vault:       vault,
		Jobs:        jobs,
		Origin:      c.origin,
		MaxUpload:   c.maxUpload,
		RateLimiter: auth.NewRateLimiter(5, 12*time.Second, nil),
		IPResolver:  auth.NewIPResolver(c.trustedProxies),
		Logger:      log,
	})
	if err != nil {
		return err
	}

	srv := &http.Server{
		Addr:              c.listenAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		// No ReadTimeout/WriteTimeout: uploads and video streams can take
		// hours. Upload and JSON handlers set idle read deadlines instead.
		IdleTimeout:    2 * time.Minute,
		MaxHeaderBytes: 64 << 10,
		ErrorLog:       slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	ln, err := new(net.ListenConfig).Listen(ctx, "tcp", c.listenAddr)
	if err != nil {
		return err
	}
	_, secure, _ := web.ParseOrigin(c.origin)
	log.Info("listening", "addr", ln.Addr().String(), "secure_cookies", secure)
	if ready != nil {
		ready <- ln.Addr()
	}

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()
	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	}

	log.Info("shutting down")
	// Locking first ends media and event streams, which would otherwise
	// keep Shutdown waiting, and cancels jobs including their cleanup.
	vault.Close()
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		_ = srv.Close()
	}
	log.Info("stopped")
	return nil
}
