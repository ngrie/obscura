package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/netip"
	"testing"
	"testing/synctest"
	"time"
)

func TestRateLimiter(t *testing.T) {
	clock := newFakeClock()
	l := NewRateLimiter(3, 10*time.Second, clock.Now)
	for i := range 3 {
		if ok, _ := l.Allow("a"); !ok {
			t.Fatalf("attempt %d denied", i)
		}
	}
	ok, retry := l.Allow("a")
	if ok || retry != 10*time.Second {
		t.Fatalf("4th attempt: ok=%v retry=%v", ok, retry)
	}
	if ok, _ := l.Allow("b"); !ok {
		t.Fatal("other key affected")
	}
	clock.Advance(4 * time.Second)
	if ok, retry := l.Allow("a"); ok || retry != 6*time.Second {
		t.Fatalf("partial refill: ok=%v retry=%v", ok, retry)
	}
	clock.Advance(6 * time.Second)
	if ok, _ := l.Allow("a"); !ok {
		t.Fatal("token not refilled")
	}
	// Refill is capped at the burst.
	clock.Advance(time.Hour)
	for range 3 {
		if ok, _ := l.Allow("a"); !ok {
			t.Fatal("denied after long pause")
		}
	}
	if ok, _ := l.Allow("a"); ok {
		t.Fatal("burst exceeded")
	}
}

func TestRateLimiterBoundsKeys(t *testing.T) {
	clock := newFakeClock()
	l := NewRateLimiter(2, time.Minute, clock.Now)
	l.maxKeys = 10
	for i := range 10 {
		l.Allow(fmt.Sprint(i))
	}
	// Buckets that refilled completely are dropped first.
	clock.Advance(time.Hour)
	l.Allow("new")
	if len(l.buckets) != 1 {
		t.Fatalf("buckets after prune: %d", len(l.buckets))
	}
	// Without refilled buckets, arbitrary ones make room.
	for i := range 20 {
		l.Allow(fmt.Sprint("x", i))
		if len(l.buckets) > l.maxKeys {
			t.Fatalf("%d buckets", len(l.buckets))
		}
	}
}

func TestRateLimiterPanics(t *testing.T) {
	for _, f := range []func(){
		func() { NewRateLimiter(0, time.Second, nil) },
		func() { NewRateLimiter(1, 0, nil) },
		func() { NewKDFLimiter(0, 0) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Error("no panic")
				}
			}()
			f()
		}()
	}
	if l := NewRateLimiter(1, time.Second, nil); l.now == nil {
		t.Error("default clock missing")
	}
}

func TestKDFLimiter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewKDFLimiter(2, 3*time.Second)
		ctx := context.Background()
		r1, err := l.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		r2, err := l.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}

		// A third caller waits and gives up after the wait time.
		start := time.Now()
		if _, err := l.Acquire(ctx); !errors.Is(err, ErrBusy) {
			t.Fatalf("got %v", err)
		}
		if waited := time.Since(start); waited != 3*time.Second {
			t.Errorf("waited %v", waited)
		}

		// A slot freed while waiting is taken.
		go func() {
			time.Sleep(time.Second)
			r1()
		}()
		r3, err := l.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}

		// Cancellation ends the wait early.
		cctx, cancel := context.WithCancel(ctx)
		go func() {
			time.Sleep(time.Second)
			cancel()
		}()
		if _, err := l.Acquire(cctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v", err)
		}
		r2()
		r3()

		// Without a wait time, a full limiter fails right away.
		l0 := NewKDFLimiter(1, 0)
		r, _ := l0.Acquire(ctx)
		if _, err := l0.Acquire(ctx); !errors.Is(err, ErrBusy) {
			t.Fatalf("got %v", err)
		}
		r()
	})
}

func TestParseTrustedProxies(t *testing.T) {
	got, err := ParseTrustedProxies(" 10.0.0.1, 172.16.0.0/12 ,, ::1, 2001:db8::/32, ::ffff:192.168.1.1, 10.1.2.3/8")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"10.0.0.1/32", "172.16.0.0/12", "::1/128", "2001:db8::/32", "192.168.1.1/32", "10.0.0.0/8"}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i].String() != want[i] {
			t.Errorf("%d: got %s, want %s", i, got[i], want[i])
		}
	}
	if p, err := ParseTrustedProxies(""); err != nil || p != nil {
		t.Errorf("empty: %v %v", p, err)
	}
	for _, bad := range []string{"10.0.0.1/33", "example.com", "10.0.0"} {
		if _, err := ParseTrustedProxies(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestClientIP(t *testing.T) {
	trusted, err := ParseTrustedProxies("127.0.0.1, 10.0.0.0/8, ::1")
	if err != nil {
		t.Fatal(err)
	}
	r := NewIPResolver(trusted)
	tests := []struct {
		name   string
		remote string
		xff    []string
		want   string
	}{
		{"direct client", "203.0.113.5:1234", nil, "203.0.113.5"},
		{"untrusted peer ignores XFF", "203.0.113.5:1234", []string{"198.51.100.1"}, "203.0.113.5"},
		{"trusted proxy without XFF", "127.0.0.1:1234", nil, "127.0.0.1"},
		{"trusted proxy", "127.0.0.1:1234", []string{"198.51.100.1"}, "198.51.100.1"},
		{"forged entries left of the client", "127.0.0.1:1234", []string{"1.1.1.1, 198.51.100.1"}, "198.51.100.1"},
		{"chain of trusted proxies", "127.0.0.1:1234", []string{"198.51.100.1, 10.0.0.2", "10.0.0.3"}, "198.51.100.1"},
		{"garbage stops the walk", "127.0.0.1:1234", []string{"nonsense, 10.0.0.2"}, "10.0.0.2"},
		{"only trusted hops", "127.0.0.1:1234", []string{"10.0.0.2"}, "10.0.0.2"},
		{"ipv6 peer", "[::1]:443", []string{"2001:db8::1"}, "2001:db8::1"},
		{"mapped ipv4 peer", "[::ffff:127.0.0.1]:1", []string{"198.51.100.1"}, "198.51.100.1"},
		{"hop with port", "127.0.0.1:1", []string{"198.51.100.1:5555"}, "198.51.100.1"},
		{"bracketed ipv6 hop", "127.0.0.1:1", []string{"[2001:db8::2]:80"}, "2001:db8::2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
			req.RemoteAddr = tt.remote
			for _, v := range tt.xff {
				req.Header.Add("X-Forwarded-For", v)
			}
			if got := r.ClientIP(req).String(); got != tt.want {
				t.Errorf("got %s, want %s", got, tt.want)
			}
		})
	}
	req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	req.RemoteAddr = "garbage"
	if r.ClientIP(req).IsValid() {
		t.Error("garbage RemoteAddr produced an address")
	}
}

func TestRateLimitKey(t *testing.T) {
	for in, want := range map[string]string{
		"203.0.113.5":          "203.0.113.5",
		"2001:db8:1:2:3:4:5:6": "2001:db8:1:2::/64",
		"2001:db8:1:2:ff::":    "2001:db8:1:2::/64",
		"::ffff:203.0.113.5":   "203.0.113.5",
	} {
		a := netip.MustParseAddr(in).Unmap()
		if got := RateLimitKey(a); got != want {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
	}
	if RateLimitKey(netip.Addr{}) != "invalid" {
		t.Error("invalid address")
	}
}
