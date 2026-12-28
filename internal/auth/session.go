package auth

import (
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"time"
)

const (
	// CookieName is used when the cookie can be marked Secure. The __Host-
	// prefix makes browsers reject it unless it is Secure, host-only and
	// scoped to "/".
	CookieName = "__Host-obscura_session"
	// DevCookieName is used for plain-http localhost development, where the
	// __Host- prefix is not allowed.
	DevCookieName = "obscura_session"

	// MaxSessions bounds memory use; the least recently used session is
	// dropped when a new one would exceed it.
	MaxSessions = 64

	sessionIDBytes = 32
)

type session struct {
	lastSeen time.Time
}

// sessions is not safe for concurrent use; Vault guards it with its mutex.
type sessions struct {
	ttl  time.Duration
	byID map[string]*session
}

func newSessions(ttl time.Duration) *sessions {
	return &sessions{ttl: ttl, byID: make(map[string]*session)}
}

func newSessionID() string {
	b := make([]byte, sessionIDBytes)
	_, _ = rand.Read(b) // never fails, see crypto/rand.Read
	return base64.RawURLEncoding.EncodeToString(b)
}

func (s *sessions) create(now time.Time) string {
	if len(s.byID) >= MaxSessions {
		s.evictOldest()
	}
	id := newSessionID()
	s.byID[id] = &session{lastSeen: now}
	return id
}

func (s *sessions) evictOldest() {
	var oldestID string
	var oldest time.Time
	for id, sess := range s.byID {
		if oldestID == "" || sess.lastSeen.Before(oldest) {
			oldestID, oldest = id, sess.lastSeen
		}
	}
	delete(s.byID, oldestID)
}

// valid reports whether id is a live session and, if touch is set, counts
// the call as activity. An expired session is removed.
func (s *sessions) valid(id string, now time.Time, touch bool) bool {
	sess, ok := s.byID[id]
	if !ok {
		return false
	}
	if s.expired(sess, now) {
		delete(s.byID, id)
		return false
	}
	if touch {
		sess.lastSeen = now
	}
	return true
}

func (s *sessions) expired(sess *session, now time.Time) bool {
	return !now.Before(sess.lastSeen.Add(s.ttl))
}

func (s *sessions) remove(id string) {
	delete(s.byID, id)
}

func (s *sessions) removeOthers(keep string) {
	for id := range s.byID {
		if id != keep {
			delete(s.byID, id)
		}
	}
}

func (s *sessions) clear() {
	clear(s.byID)
}

func (s *sessions) sweep(now time.Time) {
	for id, sess := range s.byID {
		if s.expired(sess, now) {
			delete(s.byID, id)
		}
	}
}

func (s *sessions) len() int { return len(s.byID) }

// SessionCookie has no expiry, so browsers drop it when they close. secure must
// only be false for plain-http localhost development.
func SessionCookie(id string, secure bool) *http.Cookie {
	return &http.Cookie{ //nolint:gosec // Secure is only off for plain-http localhost development
		Name:     cookieName(secure),
		Value:    id,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
	}
}

func ClearSessionCookie(secure bool) *http.Cookie {
	c := SessionCookie("", secure) //nolint:gosec // see SessionCookie
	c.MaxAge = -1
	return c
}

func SessionFromRequest(r *http.Request, secure bool) string {
	c, err := r.Cookie(cookieName(secure))
	if err != nil {
		return ""
	}
	return c.Value
}

func cookieName(secure bool) string {
	if secure {
		return CookieName
	}
	return DevCookieName
}
