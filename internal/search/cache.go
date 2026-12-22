package search

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// Cache keeps recent results in memory for a short time, so a popular search
// runs once per period however many people ask, and people asking at the same
// moment share one run. Safe to share: results are read-only once stored.
type Cache struct {
	TTL time.Duration
	Max int // entries; the server has little memory

	mu     sync.Mutex
	m      map[string]entry
	flight singleflight.Group
}

type entry struct {
	res     Result
	expires time.Time
}

// NewCache returns a cache of up to max results kept for ttl.
func NewCache(ttl time.Duration, max int) *Cache {
	return &Cache{TTL: ttl, Max: max, m: map[string]entry{}}
}

// key is the same for requests that mean the same search.
func (p Params) key() string {
	p.Q = strings.ToLower(p.Q)
	b, _ := json.Marshal(p)
	return string(b)
}

func (c *Cache) get(key string) (Result, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[key]
	if !ok || time.Now().After(e.expires) {
		return Result{}, false
	}
	return e.res, true
}

func (c *Cache) put(key string, r Result) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if len(c.m) >= c.Max {
		for k, e := range c.m {
			if now.After(e.expires) {
				delete(c.m, k)
			}
		}
		for k := range c.m { // still full: drop any few
			if len(c.m) < c.Max {
				break
			}
			delete(c.m, k)
		}
	}
	c.m[key] = entry{r, now.Add(c.TTL)}
}

// do answers from the cache or runs f once for everyone waiting on this key.
// The run is not cancelled when the first caller leaves, as others may wait.
func (c *Cache) do(ctx context.Context, key string, f func(context.Context) (Result, error)) (Result, error) {
	if r, ok := c.get(key); ok {
		return r, nil
	}
	ch := c.flight.DoChan(key, func() (_ any, err error) {
		// This runs outside the request's own goroutine, where a panic would
		// stop the whole server instead of failing one request.
		defer func() {
			if v := recover(); v != nil {
				err = fmt.Errorf("search: panic: %v", v)
			}
		}()
		run, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		r, err := f(run)
		if err == nil {
			c.put(key, r)
		}
		return r, err
	})
	select {
	case <-ctx.Done():
		return Result{}, ctx.Err()
	case v := <-ch:
		r, _ := v.Val.(Result)
		return r, v.Err
	}
}
