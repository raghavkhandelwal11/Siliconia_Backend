// Package ratelimit implements a Redis sliding-window rate limiter (LLD 9.5,
// TRS NFR-RATE-02) and HTTP middleware that answers 429 with Retry-After.
//
// If Redis cannot be reached, limits keep holding: each process counts in its
// own memory until Redis is back (assessment L2). With several API copies each
// copy counts separately, so a limit is at most multiplied by the copy count
// during an outage, never switched off.
package ratelimit

import (
	"context"
	"crypto/subtle"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/httpx"
)

// slidingWindow counts the current fixed window plus a weighted share of the
// previous one, then increments if under the limit. Returns {allowed, retryAfterMs}.
var slidingWindow = redis.NewScript(`
local cur = tonumber(redis.call("GET", KEYS[1]) or "0")
local prev = tonumber(redis.call("GET", KEYS[2]) or "0")
local limit = tonumber(ARGV[1])
local windowMs = tonumber(ARGV[2])
local elapsedMs = tonumber(ARGV[3])
local weighted = prev * ((windowMs - elapsedMs) / windowMs) + cur
if weighted + 1 > limit then
  return {0, windowMs - elapsedMs}
end
redis.call("INCR", KEYS[1])
redis.call("PEXPIRE", KEYS[1], windowMs * 2)
return {1, 0}`)

// Limiter checks limits for a named group, e.g. "otp-send" or "guest".
type Limiter struct {
	internal []byte
	client   *redis.Client
	now      func() time.Time
	local    memory
	degraded atomic.Bool  // true while counting in memory
	retryAt  atomic.Int64 // unix ms: while degraded, Redis is not tried before this
}

// redisRetry is how long the limiter counts in memory before trying Redis
// again, so an outage does not add a connection timeout to every request.
const redisRetry = 10 * time.Second

// New creates a limiter.
func New(c *redis.Client) *Limiter { return &Limiter{client: c, now: time.Now} }

// InternalHeader carries the web server's key on its server-side API calls.
const InternalHeader = "X-Siliconics-Internal"

// TrustInternal lets requests carrying key in InternalHeader skip the per-IP
// limits. The web server renders pages for every visitor through one address,
// so counting its calls per IP would throttle all visitors together. Keys
// shorter than 32 characters are ignored.
func (l *Limiter) TrustInternal(key string) *Limiter {
	if len(key) >= 32 {
		l.internal = []byte(key)
	}
	return l
}

func (l *Limiter) isInternal(r *http.Request) bool {
	got := r.Header.Get(InternalHeader)
	return len(l.internal) > 0 && got != "" && subtle.ConstantTimeCompare([]byte(got), l.internal) == 1
}

// Result is the outcome of one check.
type Result struct {
	Allowed    bool
	RetryAfter time.Duration
}

// Allow records one hit for subject in group if it is under limit per window.
// It counts in Redis, or in this process's memory while Redis is unreachable,
// so the returned error is always nil; it stays in the signature for callers.
func (l *Limiter) Allow(ctx context.Context, group, subject string, limit int, window time.Duration) (Result, error) {
	now := l.now()
	winMs := window.Milliseconds()
	idx := now.UnixMilli() / winMs
	elapsed := now.UnixMilli() % winMs
	if l.client != nil && (!l.degraded.Load() || now.UnixMilli() >= l.retryAt.Load()) {
		cur := fmt.Sprintf("rl:%s:%s:%d", group, subject, idx)
		prev := fmt.Sprintf("rl:%s:%s:%d", group, subject, idx-1)
		vals, err := slidingWindow.Run(ctx, l.client, []string{cur, prev}, limit, winMs, elapsed).Int64Slice()
		if err == nil {
			if l.degraded.CompareAndSwap(true, false) {
				slog.Info("ratelimit: Redis is back; counting in Redis again")
			}
			return Result{Allowed: vals[0] == 1, RetryAfter: time.Duration(vals[1]) * time.Millisecond}, nil
		}
		l.retryAt.Store(now.Add(redisRetry).UnixMilli())
		if l.degraded.CompareAndSwap(false, true) {
			slog.Warn("ratelimit: Redis unreachable; counting in memory until it is back", "err", err)
		}
	}
	return l.local.allow(group+"\x00"+subject, limit, winMs, idx, elapsed), nil
}

// memory is the per-process fallback: the same sliding window as the Redis
// script, kept in a map that drops windows older than the previous one.
type memory struct {
	mu        sync.Mutex
	counts    map[string]*memCount
	lastSweep int64
}

type memCount struct {
	idx, winMs int64
	cur, prev  int
}

func (m *memory) allow(key string, limit int, winMs, idx, elapsed int64) Result {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.counts == nil {
		m.counts = map[string]*memCount{}
	}
	nowMs := idx*winMs + elapsed
	if nowMs-m.lastSweep > 60_000 {
		for k, c := range m.counts {
			if nowMs/c.winMs-c.idx > 1 {
				delete(m.counts, k)
			}
		}
		m.lastSweep = nowMs
	}
	c := m.counts[key]
	switch {
	case c == nil:
		c = &memCount{idx: idx, winMs: winMs}
		m.counts[key] = c
	case c.idx == idx-1:
		c.prev, c.cur, c.idx = c.cur, 0, idx
	case c.idx < idx-1:
		c.prev, c.cur, c.idx = 0, 0, idx
	}
	weighted := float64(c.prev)*float64(winMs-elapsed)/float64(winMs) + float64(c.cur)
	if weighted+1 > float64(limit) {
		return Result{Allowed: false, RetryAfter: time.Duration(winMs-elapsed) * time.Millisecond}
	}
	c.cur++
	return Result{Allowed: true}
}

// PerIP limits every request by client IP. While Redis is down it counts in
// memory instead (see Allow), so the limit still holds.
func (l *Limiter) PerIP(group string, limit int, window time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if l.isInternal(r) {
				next.ServeHTTP(w, r)
				return
			}
			res, err := l.Allow(r.Context(), group, httpx.ClientIP(r), limit, window)
			if err == nil && !res.Allowed {
				secs := int(res.RetryAfter.Seconds())
				if secs < 1 {
					secs = 1
				}
				w.Header().Set("Retry-After", strconv.Itoa(secs))
				httpx.WriteError(w, r, httpx.ErrRateLimited)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
