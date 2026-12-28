package auth

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSessionIDs(t *testing.T) {
	seen := map[string]bool{}
	for range 100 {
		id := newSessionID()
		raw, err := base64.RawURLEncoding.DecodeString(id)
		if err != nil || len(raw) != sessionIDBytes {
			t.Fatalf("bad id %q: %v", id, err)
		}
		if seen[id] {
			t.Fatal("duplicate session ID")
		}
		seen[id] = true
	}
}

func TestSessionsEvictLeastRecentlyUsed(t *testing.T) {
	s := newSessions(time.Hour)
	now := time.Unix(0, 0)
	first := s.create(now)
	second := s.create(now.Add(time.Second))
	for i := range MaxSessions - 2 {
		s.create(now.Add(time.Duration(i+2) * time.Second))
	}
	// Using the first session makes the second the least recently used.
	if !s.valid(first, now.Add(time.Hour-time.Nanosecond), true) {
		t.Fatal("first session invalid")
	}
	s.create(now.Add(time.Hour - time.Nanosecond))
	if s.len() != MaxSessions {
		t.Fatalf("len = %d", s.len())
	}
	if _, ok := s.byID[second]; ok {
		t.Error("least recently used session not evicted")
	}
	if _, ok := s.byID[first]; !ok {
		t.Error("recently used session evicted")
	}
}

func TestSessionCookie(t *testing.T) {
	c := SessionCookie("abc", true)
	if c.Name != CookieName || !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.Domain != "" || c.MaxAge != 0 {
		t.Errorf("secure cookie: %+v", c)
	}
	if got := c.String(); got != "__Host-obscura_session=abc; Path=/; HttpOnly; Secure; SameSite=Strict" {
		t.Errorf("serialized: %s", got)
	}
	dev := SessionCookie("abc", false)
	if dev.Name != DevCookieName || dev.Secure || !dev.HttpOnly || dev.SameSite != http.SameSiteStrictMode {
		t.Errorf("dev cookie: %+v", dev)
	}
	if clr := ClearSessionCookie(true); clr.MaxAge >= 0 || clr.Value != "" || clr.Name != CookieName {
		t.Errorf("clear cookie: %+v", clr)
	}

	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	if SessionFromRequest(r, true) != "" {
		t.Error("session without cookie")
	}
	r.AddCookie(&http.Cookie{Name: DevCookieName, Value: "dev"})
	r.AddCookie(&http.Cookie{Name: CookieName, Value: "prod"})
	if SessionFromRequest(r, true) != "prod" || SessionFromRequest(r, false) != "dev" {
		t.Error("wrong cookie picked")
	}
}
