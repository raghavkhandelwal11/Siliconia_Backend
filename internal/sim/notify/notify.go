// Package notify is the sim-notify test inbox (FR-NOT-05, LLD 12): it receives
// simulated SMS, WhatsApp and local email from the API and shows them to
// testers by phone number. It is free and never sends anything for real.
//
// Narrowed after the assessment (L5): a tester sees only the messages for the
// one full number or email address they type, never a list of everyone's;
// sign-in codes disappear after 10 minutes; lookups and wrong passwords are
// rate-limited per visitor; FEATURE_TEST_INBOX=false turns the pages off.
package notify

import (
	"crypto/subtle"
	"embed"
	"encoding/json"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/httpx"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/ratelimit"
)

// OTPVisibleFor is how long a sign-in code stays visible in the inbox.
const OTPVisibleFor = 10 * time.Minute

// Message is one captured message.
type Message struct {
	ID        string            `json:"id"`
	Channel   string            `json:"channel"`
	To        string            `json:"to"`
	Template  string            `json:"template"`
	Vars      map[string]string `json:"vars,omitempty"`
	Body      string            `json:"body"`
	CreatedAt time.Time         `json:"createdAt"`
}

// Store keeps messages in memory for a limited time and count.
type Store struct {
	mu       sync.Mutex
	messages []Message
	ttl      time.Duration
	max      int
	now      func() time.Time
}

// NewStore creates a store keeping at most max messages for ttl.
func NewStore(ttl time.Duration, max int) *Store {
	return &Store{ttl: ttl, max: max, now: time.Now}
}

// Add stores a message and returns it with ID and time set.
func (s *Store) Add(m Message) Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	m.ID = uuid.NewString()
	m.CreatedAt = s.now()
	s.messages = append(s.messages, m)
	s.pruneLocked()
	return m
}

// List returns the messages for one recipient, newest first. The lookup must
// be a full email address or a phone number with at least 10 digits (the last
// 10 must match), so nobody can list every message. Sign-in codes are shown
// for OTPVisibleFor only.
func (s *Store) List(to string) []Message {
	key, ok := lookupKey(to)
	if !ok {
		return []Message{} // JSON [], not null
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	otpCutoff := s.now().Add(-OTPVisibleFor)
	out := []Message{}
	for i := len(s.messages) - 1; i >= 0; i-- {
		m := s.messages[i]
		if k, ok := lookupKey(m.To); !ok || k != key {
			continue
		}
		if strings.HasPrefix(m.Template, "otp") && m.CreatedAt.Before(otpCutoff) {
			continue
		}
		out = append(out, m)
	}
	return out
}

// lookupKey is an email address, or the last 10 digits of a phone number.
func lookupKey(v string) (string, bool) {
	n := normalise(v)
	if at := strings.IndexByte(n, '@'); at > 0 && at < len(n)-1 {
		return n, true
	}
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, n)
	if len(digits) < 10 {
		return "", false
	}
	return digits[len(digits)-10:], true
}

func (s *Store) pruneLocked() {
	cutoff := s.now().Add(-s.ttl)
	i := 0
	for i < len(s.messages) && s.messages[i].CreatedAt.Before(cutoff) {
		i++
	}
	s.messages = s.messages[i:]
	if over := len(s.messages) - s.max; over > 0 {
		s.messages = s.messages[over:]
	}
}

func normalise(phone string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' || r == '@' || r == '.' || (r >= 'a' && r <= 'z') {
			return r
		}
		return -1
	}, strings.ToLower(strings.TrimSpace(phone)))
}

//go:embed inbox.html
var pages embed.FS

var inboxTmpl = template.Must(template.ParseFS(pages, "inbox.html"))

// Server serves the internal ingest endpoint and the protected tester UI.
type Server struct {
	Store    *Store
	Password string
	Disabled bool   // FEATURE_TEST_INBOX=false: tester pages answer 404
	ProxyKey string // INTERNAL_API_KEY: trusts the web proxy's visitor address (see httpx.RealIP)

	once     sync.Once
	limiter  *ratelimit.Limiter // lookups, in memory: this process is the only inbox
	failMu   sync.Mutex
	failures map[string]failCount // wrong passwords per visitor
}

type failCount struct {
	n     int
	since time.Time
}

// Per-visitor limits: lookups, and wrong passwords (to stop guessing).
const (
	lookupsPerMinute  = 60
	badPasswords      = 10
	badPasswordWindow = 15 * time.Minute
)

// locked reports whether ip has used up its wrong-password allowance.
func (s *Server) locked(ip string, now time.Time) bool {
	s.failMu.Lock()
	defer s.failMu.Unlock()
	f, ok := s.failures[ip]
	if ok && now.Sub(f.since) > badPasswordWindow {
		delete(s.failures, ip)
		return false
	}
	return ok && f.n >= badPasswords
}

func (s *Server) fail(ip string, now time.Time) {
	s.failMu.Lock()
	defer s.failMu.Unlock()
	if s.failures == nil {
		s.failures = map[string]failCount{}
	}
	if len(s.failures) > 10_000 { // bound memory under a flood of addresses
		for k, f := range s.failures {
			if now.Sub(f.since) > badPasswordWindow {
				delete(s.failures, k)
			}
		}
	}
	f, ok := s.failures[ip]
	if !ok || now.Sub(f.since) > badPasswordWindow {
		f = failCount{since: now}
	}
	f.n++
	s.failures[ip] = f
}

// Handler returns the HTTP routes.
//
//	POST /internal/messages          from the API (internal network only; Caddy never routes /internal)
//	GET  /test-inbox                 tester page (password)
//	GET  /test-inbox/api/messages    JSON list (password)
//	GET  /healthz
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /internal/messages", s.ingest)
	mux.Handle("GET /test-inbox", s.tester(s.page))
	mux.Handle("GET /test-inbox/api/messages", s.tester(s.list))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	return mux
}

func (s *Server) ingest(w http.ResponseWriter, r *http.Request) {
	var m Message
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&m); err != nil || m.To == "" || m.Channel == "" {
		http.Error(w, `{"code":"VALIDATION_FAILED"}`, http.StatusBadRequest)
		return
	}
	saved := s.Store.Add(m)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]string{"id": saved.ID})
}

func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"messages": s.Store.List(r.URL.Query().Get("to"))})
}

func (s *Server) page(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("to")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'")
	_ = inboxTmpl.Execute(w, map[string]any{"Query": q, "Messages": s.Store.List(q)})
}

// tester wraps a tester page: off when disabled, then visitor address,
// password and lookup limits.
func (s *Server) tester(next http.HandlerFunc) http.Handler {
	s.once.Do(func() { s.limiter = ratelimit.New(nil) })
	return httpx.RealIP(s.ProxyKey)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.Disabled {
			http.NotFound(w, r)
			return
		}
		ip, now := httpx.ClientIP(r), time.Now()
		if s.locked(ip, now) {
			tooMany(w, badPasswordWindow)
			return
		}
		_, pass, ok := r.BasicAuth()
		if s.Password == "" || !ok || subtle.ConstantTimeCompare([]byte(pass), []byte(s.Password)) != 1 {
			if ok { // the browser's first try carries no password: only count real guesses
				s.fail(ip, now)
			}
			w.Header().Set("WWW-Authenticate", `Basic realm="Siliconics test inbox"`)
			http.Error(w, "Test inbox password required", http.StatusUnauthorized)
			return
		}
		if res, _ := s.limiter.Allow(r.Context(), "inbox-lookup", ip, lookupsPerMinute, time.Minute); !res.Allowed {
			tooMany(w, res.RetryAfter)
			return
		}
		next(w, r)
	}))
}

func tooMany(w http.ResponseWriter, after time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(max(1, int(after.Seconds()))))
	http.Error(w, "Too many requests to the test inbox. Wait a minute and try again.", http.StatusTooManyRequests)
}
