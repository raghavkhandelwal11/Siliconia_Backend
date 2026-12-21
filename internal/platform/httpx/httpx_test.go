package httpx

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWriteErrorProblemJSON(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/x", nil)
	w := httptest.NewRecorder()
	WriteError(w, r, ErrNotFound.WithDetail("no such product"))

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("content type = %q", ct)
	}
	var p Problem
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if p.Code != "NOT_FOUND" || p.Type != "https://siliconics.in/errors/not-found" || p.Detail != "no such product" {
		t.Fatalf("unexpected problem: %+v", p)
	}
}

func TestWriteErrorHidesUnknownErrors(t *testing.T) {
	w := httptest.NewRecorder()
	WriteError(w, httptest.NewRequest(http.MethodGet, "/", nil), errors.New("db password is hunter2"))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d", w.Code)
	}
	if body := w.Body.String(); contains(body, "hunter2") {
		t.Fatalf("internal error leaked: %s", body)
	}
}

func TestRecoverAndRequestID(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := RequestID(Recover(log)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") })))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d", w.Code)
	}
	if w.Header().Get("X-Request-ID") == "" {
		t.Fatal("missing X-Request-ID")
	}
}

func TestCORSAllowsOnlyConfiguredOrigins(t *testing.T) {
	h := CORS([]string{"http://localhost:3000"})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }))
	for origin, want := range map[string]string{"http://localhost:3000": "http://localhost:3000", "https://evil.example": ""} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if got := w.Header().Get("Access-Control-Allow-Origin"); got != want {
			t.Fatalf("origin %s: got %q want %q", origin, got, want)
		}
	}
}

// L3 in the assessment: rotating X-Forwarded-For values used to give every
// request a fresh address, and all Netlify visitors shared Netlify's.
func TestRealIP(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef-proxy"
	seen := ""
	h := RealIP(key)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		seen = ClientIP(r)
		if r.Header.Get(HeaderProxyKey) != "" {
			t.Fatal("proxy key must not reach handlers")
		}
	}))
	cases := []struct {
		name, remote, xff, clientIP, proxyKey, want string
	}{
		{"from Caddy: right-most entry, the one Caddy wrote", "172.18.0.5:41000", "6.6.6.6, 203.0.113.9", "", "", "203.0.113.9"},
		{"public caller cannot spoof XFF", "198.51.100.7:5000", "203.0.113.9", "", "", "198.51.100.7"},
		{"web proxy with the right key: the visitor", "172.18.0.5:41000", "18.191.85.42", "49.36.1.2", key, "49.36.1.2"},
		{"wrong key: header ignored", "172.18.0.5:41000", "18.191.85.42", "49.36.1.2", "guess-guess-guess-guess-guess-guess", "18.191.85.42"},
		{"right key, junk address: ignored", "172.18.0.5:41000", "18.191.85.42", "not-an-ip", key, "18.191.85.42"},
		{"IPv6 visitor", "172.18.0.5:41000", "18.191.85.42", "2401:4900::1", key, "2401:4900::1"},
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = c.remote
		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}
		if c.clientIP != "" {
			r.Header.Set(HeaderClientIP, c.clientIP)
		}
		if c.proxyKey != "" {
			r.Header.Set(HeaderProxyKey, c.proxyKey)
		}
		h.ServeHTTP(httptest.NewRecorder(), r)
		if seen != c.want {
			t.Errorf("%s: got %s want %s", c.name, seen, c.want)
		}
	}
	// A short key is never trusted, so a missing INTERNAL_API_KEY cannot be matched.
	weak := RealIP("short")(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { seen = ClientIP(r) }))
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "172.18.0.5:41000"
	r.Header.Set(HeaderClientIP, "49.36.1.2")
	r.Header.Set(HeaderProxyKey, "short")
	weak.ServeHTTP(httptest.NewRecorder(), r)
	if seen != "172.18.0.5" {
		t.Fatalf("short key trusted: %s", seen)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
