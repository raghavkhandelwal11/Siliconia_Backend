package search

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestEditDistance(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{{"laptop", "laptop", 0}, {"lptop", "laptop", 1}, {"iphnoe", "iphone", 1}, {"samsng", "samsung", 1}, {"smartfone", "smartphone", 2}, {"tv", "watch", 4}} {
		if got := editDistance(c.a, c.b); got != c.want {
			t.Errorf("%s → %s: %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestCacheSharesOneRunAndExpires(t *testing.T) {
	c := NewCache(40*time.Millisecond, 2)
	var runs atomic.Int32
	run := func(context.Context) (Result, error) {
		runs.Add(1)
		time.Sleep(5 * time.Millisecond)
		return Result{Total: 7}, nil
	}
	ctx := context.Background()
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if r, err := c.do(ctx, "a", run); err != nil || r.Total != 7 {
				t.Errorf("%+v %v", r, err)
			}
		})
	}
	wg.Wait()
	if runs.Load() != 1 {
		t.Fatalf("%d runs for one popular search", runs.Load())
	}
	time.Sleep(50 * time.Millisecond)
	if _, _ = c.do(ctx, "a", run); runs.Load() != 2 {
		t.Fatalf("expired result was reused")
	}
	for _, k := range []string{"b", "c", "d"} {
		_, _ = c.do(ctx, k, run)
	}
	if len(c.m) > 2 {
		t.Fatalf("cache grew to %d", len(c.m))
	}
	fails := errors.New("down")
	if _, err := c.do(ctx, "e", func(context.Context) (Result, error) { return Result{}, fails }); !errors.Is(err, fails) {
		t.Fatal(err)
	}
	if _, ok := c.get("e"); ok {
		t.Fatal("an error was cached")
	}
	if _, err := c.do(ctx, "f", func(context.Context) (Result, error) { panic("boom") }); err == nil {
		t.Fatal("a panic must become an error")
	}
	a, b := Params{Q: "Laptop", Specs: map[string][]string{"x": {"1"}, "y": {"2"}}}, Params{Q: "laptop", Specs: map[string][]string{"y": {"2"}, "x": {"1"}}}
	if a.key() != b.key() || a.key() == (Params{Q: "laptop"}).key() {
		t.Fatal("cache keys")
	}
}
