package web

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ngrie/obscura/internal/auth"
)

// CSP allows only same-origin resources. blob: and data: images cover
// client-side previews; nothing may frame the app.
const CSP = "default-src 'self'; img-src 'self' blob: data:; media-src 'self'; connect-src 'self'; " +
	"font-src 'self'; style-src 'self'; script-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

const noStore = "no-store, no-cache, must-revalidate"

// ParseOrigin normalizes the configured public origin (scheme://host[:port])
// the way browsers serialize the Origin header. Plain http is only accepted
// for localhost development; secure reports whether cookies get the Secure
// flag.
func ParseOrigin(raw string) (origin string, secure bool, err error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", false, fmt.Errorf("web: invalid origin: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Host == "" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return "", false, fmt.Errorf("web: origin must look like https://host[:port], got %q", raw)
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if scheme == "http" && host != "localhost" && host != "127.0.0.1" && host != "::1" {
		return "", false, fmt.Errorf("web: origin %q must use https (plain http is only allowed for localhost)", raw)
	}
	hostport := host
	if strings.Contains(host, ":") {
		hostport = "[" + host + "]"
	}
	if port != "" {
		hostport = net.JoinHostPort(host, port)
	}
	return scheme + "://" + hostport, scheme == "https", nil
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", CSP)
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		if s.secure {
			h.Set("Strict-Transport-Security", "max-age=63072000")
		}
		// Everything but the hashed build assets carries decrypted data or
		// session state; spa.go relaxes this for /assets/.
		h.Set("Cache-Control", noStore)
		h.Set("Pragma", "no-cache")
		next.ServeHTTP(w, r)
	})
}

// checkOrigin rejects state-changing requests from other origins, in
// addition to the SameSite=Strict session cookie.
func (s *Server) checkOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			if r.Header.Get("Origin") != s.origin {
				writeError(w, http.StatusForbidden, "forbidden_origin", "request origin not allowed")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

type ctxKey struct{}

func sessionID(r *http.Request) string {
	id, _ := r.Context().Value(ctxKey{}).(string)
	return id
}

// requireSession answers 401 unless the request carries a valid session,
// which also counts as activity for the inactivity timeout.
func (s *Server) requireSession(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := auth.SessionFromRequest(r, s.secure)
		if !s.vault.Authenticate(id) {
			if id != "" {
				http.SetCookie(w, auth.ClearSessionCookie(s.secure))
			}
			writeError(w, http.StatusUnauthorized, "unauthorized", "not logged in")
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, id)))
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (sr *statusRecorder) WriteHeader(code int) {
	if sr.status == 0 {
		sr.status = code
	}
	sr.ResponseWriter.WriteHeader(code)
}

func (sr *statusRecorder) Write(p []byte) (int, error) {
	if sr.status == 0 {
		sr.status = http.StatusOK
	}
	n, err := sr.ResponseWriter.Write(p)
	sr.bytes += int64(n)
	return n, err
}

// Unwrap lets http.ResponseController reach Flush and deadlines.
func (sr *statusRecorder) Unwrap() http.ResponseWriter { return sr.ResponseWriter }

// logRequests logs the matched route pattern instead of the path: paths of
// SPA routes are arbitrary client input. Query strings, headers and bodies
// are never logged.
func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sr := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(sr, r)
		route := r.Pattern
		if route == "" {
			route = r.Method + " (unmatched)"
		}
		s.log.LogAttrs(r.Context(), slog.LevelDebug, "request",
			slog.String("route", route),
			slog.Int("status", sr.status),
			slog.Int64("bytes", sr.bytes),
			slog.Duration("duration", time.Since(start)))
	})
}

// extendReadDeadline bounds how long a client may stall while sending a
// body. The server has no global read timeout because uploads can take
// hours; this keeps stalled connections from piling up.
func extendReadDeadline(w http.ResponseWriter, d time.Duration) {
	// Fails only for writers without deadline support (httptest recorders).
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(d))
}
