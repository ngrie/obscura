package auth

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

var ErrBusy = errors.New("auth: too many concurrent password checks")

// RateLimiter is a token bucket per key (usually a client address). Each
// key may spend Burst attempts at once and regains one every Interval.
type RateLimiter struct {
	burst    float64
	interval time.Duration
	maxKeys  int
	now      func() time.Time

	mu      sync.Mutex
	buckets map[string]*bucket
}

type bucket struct {
	tokens float64
	last   time.Time
}

// defaultMaxKeys bounds the memory a flood of distinct addresses can use.
const defaultMaxKeys = 10000

// NewRateLimiter panics on non-positive burst or interval. now defaults to
// time.Now.
func NewRateLimiter(burst int, interval time.Duration, now func() time.Time) *RateLimiter {
	if burst <= 0 || interval <= 0 {
		panic("auth: invalid rate limit")
	}
	if now == nil {
		now = time.Now
	}
	return &RateLimiter{
		burst:    float64(burst),
		interval: interval,
		maxKeys:  defaultMaxKeys,
		now:      now,
		buckets:  make(map[string]*bucket),
	}
}

// Allow spends one attempt for key. If none is left it reports how long
// until the next one becomes available.
func (l *RateLimiter) Allow(key string) (ok bool, retryAfter time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	b, found := l.buckets[key]
	if !found {
		if len(l.buckets) >= l.maxKeys {
			l.pruneLocked(now)
		}
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	l.refill(b, now)
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	wait := time.Duration(math.Ceil((1 - b.tokens) * float64(l.interval)))
	return false, wait
}

func (l *RateLimiter) refill(b *bucket, now time.Time) {
	if elapsed := now.Sub(b.last); elapsed > 0 {
		b.tokens = min(l.burst, b.tokens+float64(elapsed)/float64(l.interval))
	}
	b.last = now
}

// pruneLocked drops full buckets, which carry no state. If there are none, it
// evicts arbitrary ones to bound memory.
func (l *RateLimiter) pruneLocked(now time.Time) {
	for k, b := range l.buckets {
		l.refill(b, now)
		if b.tokens >= l.burst {
			delete(l.buckets, k)
		}
	}
	if len(l.buckets) < l.maxKeys {
		return
	}
	for k := range l.buckets {
		delete(l.buckets, k)
		if len(l.buckets) < l.maxKeys {
			return
		}
	}
}

// KDFLimiter bounds concurrent Argon2id computations, each of which needs
// tens of megabytes of memory.
type KDFLimiter struct {
	slots chan struct{}
	wait  time.Duration
}

// NewKDFLimiter allows n concurrent computations; further callers wait up to
// wait for a free slot and then fail with ErrBusy.
func NewKDFLimiter(n int, wait time.Duration) *KDFLimiter {
	if n <= 0 {
		panic("auth: invalid KDF concurrency")
	}
	return &KDFLimiter{slots: make(chan struct{}, n), wait: wait}
}

// Acquire returns a release function that must be called exactly once.
func (l *KDFLimiter) Acquire(ctx context.Context) (func(), error) {
	release := func() { <-l.slots }
	select {
	case l.slots <- struct{}{}:
		return release, nil
	default:
	}
	if l.wait <= 0 {
		return nil, ErrBusy
	}
	t := time.NewTimer(l.wait)
	defer t.Stop()
	select {
	case l.slots <- struct{}{}:
		return release, nil
	case <-t.C:
		return nil, ErrBusy
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// IPResolver determines the client address of a request. X-Forwarded-For is
// only honoured when the direct peer is a trusted proxy, and then only as far
// as the chain of trusted proxies reaches: the rightmost address that is not
// a trusted proxy is the client. Everything left of it may be forged.
type IPResolver struct {
	trusted []netip.Prefix
}

func NewIPResolver(trusted []netip.Prefix) *IPResolver {
	return &IPResolver{trusted: trusted}
}

func ParseTrustedProxies(s string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for f := range strings.SplitSeq(s, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		if strings.Contains(f, "/") {
			p, err := netip.ParsePrefix(f)
			if err != nil {
				return nil, fmt.Errorf("auth: invalid trusted proxy %q: %w", f, err)
			}
			out = append(out, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(f)
		if err != nil {
			return nil, fmt.Errorf("auth: invalid trusted proxy %q: %w", f, err)
		}
		a = a.Unmap()
		out = append(out, netip.PrefixFrom(a, a.BitLen()))
	}
	return out, nil
}

func (r *IPResolver) isTrusted(a netip.Addr) bool {
	for _, p := range r.trusted {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// ClientIP returns the invalid Addr only if RemoteAddr itself is malformed,
// which net/http never produces.
func (r *IPResolver) ClientIP(req *http.Request) netip.Addr {
	peer := parseHostAddr(req.RemoteAddr)
	if !peer.IsValid() || !r.isTrusted(peer) {
		return peer
	}
	var hops []string
	for _, v := range req.Header.Values("X-Forwarded-For") {
		hops = append(hops, strings.Split(v, ",")...)
	}
	client := peer
	for i := len(hops) - 1; i >= 0; i-- {
		a := parseHostAddr(strings.TrimSpace(hops[i]))
		if !a.IsValid() {
			break
		}
		client = a
		if !r.isTrusted(a) {
			break
		}
	}
	return client
}

// parseHostAddr accepts "ip", "ip:port" and "[ipv6]:port".
func parseHostAddr(s string) netip.Addr {
	if host, _, err := net.SplitHostPort(s); err == nil {
		s = host
	}
	a, err := netip.ParseAddr(strings.Trim(s, "[]"))
	if err != nil {
		return netip.Addr{}
	}
	return a.Unmap().WithZone("")
}

// RateLimitKey groups IPv6 clients by /64, the smallest block a single
// subscriber usually gets, so that hopping through it does not reset the
// limit.
func RateLimitKey(a netip.Addr) string {
	if !a.IsValid() {
		return "invalid"
	}
	if a.Is6() {
		p, _ := a.Prefix(64)
		return p.String()
	}
	return a.String()
}
