package ratelimit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func newLimiter(t *testing.T) (*Limiter, *time.Time) {
	t.Helper()
	mr := miniredis.RunT(t)
	l := New(redis.NewClient(&redis.Options{Addr: mr.Addr()}))
	now := time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return now }
	return l, &now
}

func TestAllowUpToLimitThenBlock(t *testing.T) {
	l, _ := newLimiter(t)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		res, err := l.Allow(ctx, "otp-send", "+919999999999", 3, 15*time.Minute)
		if err != nil || !res.Allowed {
			t.Fatalf("hit %d: allowed=%v err=%v", i+1, res.Allowed, err)
		}
	}
	res, err := l.Allow(ctx, "otp-send", "+919999999999", 3, 15*time.Minute)
	if err != nil || res.Allowed || res.RetryAfter <= 0 {
		t.Fatalf("4th hit should be blocked with retry-after: %+v err=%v", res, err)
	}
}

func TestSubjectsAreIndependent(t *testing.T) {
	l, _ := newLimiter(t)
	ctx := context.Background()
	if res, _ := l.Allow(ctx, "g", "a", 1, time.Minute); !res.Allowed {
		t.Fatal("a first hit blocked")
	}
	if res, _ := l.Allow(ctx, "g", "b", 1, time.Minute); !res.Allowed {
		t.Fatal("b blocked by a's hit")
	}
}

func TestPreviousWindowIsWeighted(t *testing.T) {
	l, now := newLimiter(t)
	ctx := context.Background()
	for i := 0; i < 10; i++ {
		_, _ = l.Allow(ctx, "g", "ip", 10, time.Minute)
	}
	// Just after the window rolls over, almost the whole previous window still counts.
	*now = now.Add(61 * time.Second)
	if res, _ := l.Allow(ctx, "g", "ip", 10, time.Minute); res.Allowed {
		t.Fatal("should still be limited right after the window boundary")
	}
	// Two windows later the old hits no longer count.
	*now = now.Add(2 * time.Minute)
	if res, _ := l.Allow(ctx, "g", "ip", 10, time.Minute); !res.Allowed {
		t.Fatal("should be allowed after the previous window expires")
	}
}

func TestPerIPMiddlewareReturns429(t *testing.T) {
	l, _ := newLimiter(t)
	h := l.PerIP("guest", 1, time.Minute)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	for i, want := range []int{204, 429} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "198.51.100.1:1234"
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("request %d: status %d want %d", i+1, w.Code, want)
		}
		if want == 429 && w.Header().Get("Retry-After") == "" {
			t.Fatal("missing Retry-After")
		}
	}
}

func TestInternalKeySkipsPerIPLimit(t *testing.T) {
	l, _ := newLimiter(t)
	key := strings.Repeat("k", 40)
	h := l.TrustInternal(key).PerIP("guest", 1, time.Minute)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	call := func(header string) int {
		r := httptest.NewRequest(http.MethodGet, "/x", nil)
		r.RemoteAddr = "203.0.113.5:1000"
		if header != "" {
			r.Header.Set(InternalHeader, header)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	first, second := call(""), call("")
	if first != 200 || second != 429 {
		t.Fatalf("visitor limit not applied: %d then %d", first, second)
	}
	for i := 0; i < 3; i++ {
		if got := call(key); got != 200 {
			t.Fatalf("web server key was limited on call %d: %d", i+1, got)
		}
	}
	if call("wrong-key-wrong-key-wrong-key-wrong-key") != 429 {
		t.Fatal("a wrong key skipped the limit")
	}
	if New(nil).TrustInternal("short").isInternal(httptest.NewRequest(http.MethodGet, "/", nil)) {
		t.Fatal("short keys must be ignored")
	}
}

// L2 in the assessment: with Redis stopped, every request used to pass.
func TestLimitsHoldWhenRedisIsDown(t *testing.T) {
	mr := miniredis.RunT(t)
	l := New(redis.NewClient(&redis.Options{Addr: mr.Addr(), MaxRetries: -1, DialTimeout: 100 * time.Millisecond}))
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return now }
	mr.Close()

	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if res, err := l.Allow(ctx, "otp-send-phone", "+919999999999", 3, 15*time.Minute); err != nil || !res.Allowed {
			t.Fatalf("hit %d: %+v %v", i+1, res, err)
		}
	}
	res, err := l.Allow(ctx, "otp-send-phone", "+919999999999", 3, 15*time.Minute)
	if err != nil || res.Allowed || res.RetryAfter <= 0 {
		t.Fatalf("4th hit with Redis down should be blocked: %+v %v", res, err)
	}
	if res, _ := l.Allow(ctx, "otp-send-phone", "+918888888888", 3, 15*time.Minute); !res.Allowed {
		t.Fatal("other subjects keep their own count")
	}
	// After two windows the count starts again.
	now = now.Add(31 * time.Minute)
	if res, _ := l.Allow(ctx, "otp-send-phone", "+919999999999", 3, 15*time.Minute); !res.Allowed {
		t.Fatal("count should reset after the window")
	}

	h := l.PerIP("guest", 2, time.Minute)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	codes := []int{}
	for i := 0; i < 3; i++ {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = "203.0.113.9:1234"
		h.ServeHTTP(rec, req)
		codes = append(codes, rec.Code)
	}
	if codes[0] != 200 || codes[1] != 200 || codes[2] != 429 {
		t.Fatalf("PerIP with Redis down: %v, want [200 200 429]", codes)
	}
}

// During an outage Redis is retried every 10 s, not on every request, and the
// limiter returns to Redis once it is back.
func TestRedisIsRetriedAfterAnOutage(t *testing.T) {
	mr := miniredis.RunT(t)
	addr := mr.Addr()
	l := New(redis.NewClient(&redis.Options{Addr: addr, MaxRetries: -1, DialTimeout: 100 * time.Millisecond}))
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return now }
	ctx := context.Background()
	mr.Close()
	l.Allow(ctx, "g", "a", 5, time.Minute)
	if !l.degraded.Load() {
		t.Fatal("should be counting in memory")
	}
	start := time.Now()
	for i := 0; i < 20; i++ {
		l.Allow(ctx, "g", "b", 100, time.Minute)
	}
	if time.Since(start) > 50*time.Millisecond {
		t.Fatalf("requests during back-off should not wait for Redis: %s", time.Since(start))
	}
	if err := mr.StartAddr(addr); err != nil {
		t.Fatal(err)
	}
	now = now.Add(11 * time.Second)
	l.Allow(ctx, "g", "a", 5, time.Minute)
	if l.degraded.Load() {
		t.Fatal("should count in Redis again once it is back")
	}
}
