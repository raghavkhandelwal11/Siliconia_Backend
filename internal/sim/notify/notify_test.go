package notify

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestStoreFiltersAndOrders(t *testing.T) {
	s := NewStore(24*time.Hour, 100)
	s.Add(Message{Channel: "sms", To: "+91 98123 45678", Body: "first"})
	s.Add(Message{Channel: "sms", To: "+919000000000", Body: "other"})
	s.Add(Message{Channel: "whatsapp", To: "+919812345678", Body: "second"})
	s.Add(Message{Channel: "email", To: "Ravi@Example.com", Body: "mail"})

	got := s.List("9812345678")
	if len(got) != 2 || got[0].Body != "second" || got[1].Body != "first" {
		t.Fatalf("unexpected list: %+v", got)
	}
	if got := s.List("+91 98123-45678"); len(got) != 2 {
		t.Fatalf("formatted number: %d", len(got))
	}
	if got := s.List("ravi@example.com"); len(got) != 1 || got[0].Body != "mail" {
		t.Fatalf("email lookup: %+v", got)
	}
}

// L5 in the assessment: the inbox used to list every message to anyone with
// the shared password.
func TestStoreNeverListsEveryone(t *testing.T) {
	s := NewStore(24*time.Hour, 100)
	s.Add(Message{Channel: "sms", To: "+919812345678", Template: "otp", Body: "code 111111"})
	for _, q := range []string{"", "9", "45678", "981234567", "@example.com", "ravi@"} {
		if got := s.List(q); got == nil || len(got) != 0 {
			t.Fatalf("lookup %q listed %v", q, got)
		}
	}
}

func TestSignInCodesExpireAfterTenMinutes(t *testing.T) {
	s := NewStore(24*time.Hour, 100)
	now := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	s.Add(Message{Channel: "sms", To: "+919812345678", Template: "otp", Body: "code 111111"})
	s.Add(Message{Channel: "sms", To: "+919812345678", Template: "order_placed", Body: "order"})
	now = now.Add(11 * time.Minute)
	got := s.List("9812345678")
	if len(got) != 1 || got[0].Body != "order" {
		t.Fatalf("after 11 minutes: %+v", got)
	}
}

func TestStoreExpiresAndCaps(t *testing.T) {
	s := NewStore(time.Hour, 2)
	now := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	s.Add(Message{Channel: "sms", To: "9000000001", Body: "old"})
	now = now.Add(2 * time.Hour)
	if n := len(s.List("9000000001")); n != 0 {
		t.Fatalf("expired message kept: %d", n)
	}
	for i := 0; i < 3; i++ {
		s.Add(Message{Channel: "sms", To: "9000000001"})
	}
	if n := len(s.List("9000000001")); n != 2 {
		t.Fatalf("cap not applied: %d", n)
	}
}

func TestServerRequiresPasswordAndEscapes(t *testing.T) {
	srv := &Server{Store: NewStore(time.Hour, 10), Password: "letmein"}
	h := srv.Handler()

	body, _ := json.Marshal(map[string]string{"channel": "sms", "to": "+919812345678", "template": "otp", "body": "<script>alert(1)</script> code 123456"})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/internal/messages", bytes.NewReader(body)))
	if w.Code != http.StatusCreated {
		t.Fatalf("ingest status %d", w.Code)
	}

	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/test-inbox", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("page without password: %d", w.Code)
	}

	r := httptest.NewRequest(http.MethodGet, "/test-inbox?to=9812345678", nil)
	r.SetBasicAuth("tester", "letmein")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("page status %d", w.Code)
	}
	page := w.Body.String()
	if !strings.Contains(page, "code 123456") || strings.Contains(page, "<script>alert(1)") || !strings.Contains(page, "TEST MODE") {
		t.Fatalf("page content not as expected")
	}
}

func TestIngestRejectsInvalid(t *testing.T) {
	h := (&Server{Store: NewStore(time.Hour, 10), Password: "x"}).Handler()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/internal/messages", strings.NewReader(`{"channel":"sms"}`)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d", w.Code)
	}
}

func TestInboxLimitsAndSwitch(t *testing.T) {
	srv := &Server{Store: NewStore(time.Hour, 10), Password: "letmein"}
	h := srv.Handler()
	get := func(pass string) int {
		r := httptest.NewRequest(http.MethodGet, "/test-inbox/api/messages?to=9812345678", nil)
		r.RemoteAddr = "203.0.113.5:1000"
		if pass != "" {
			r.SetBasicAuth("tester", pass)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	// A browser's first request carries no password and is not counted.
	for i := 0; i < 20; i++ {
		if c := get(""); c != 401 {
			t.Fatalf("no password: %d", c)
		}
	}
	for i := 0; i < badPasswords; i++ {
		if c := get("guess"); c != 401 {
			t.Fatalf("guess %d: %d", i+1, c)
		}
	}
	if c := get("letmein"); c != 429 {
		t.Fatalf("after %d wrong passwords even the right one waits: %d", badPasswords, c)
	}

	lookups := &Server{Store: NewStore(time.Hour, 10), Password: "letmein"}
	lh := lookups.Handler()
	codes := map[int]int{}
	for i := 0; i < lookupsPerMinute+1; i++ {
		r := httptest.NewRequest(http.MethodGet, "/test-inbox/api/messages?to=9812345678", nil)
		r.RemoteAddr = "203.0.113.6:1000"
		r.SetBasicAuth("tester", "letmein")
		w := httptest.NewRecorder()
		lh.ServeHTTP(w, r)
		codes[w.Code]++
	}
	if codes[200] != lookupsPerMinute || codes[429] != 1 {
		t.Fatalf("lookup limit: %v", codes)
	}

	off := (&Server{Store: NewStore(time.Hour, 10), Password: "letmein", Disabled: true}).Handler()
	r := httptest.NewRequest(http.MethodGet, "/test-inbox", nil)
	r.SetBasicAuth("tester", "letmein")
	w := httptest.NewRecorder()
	off.ServeHTTP(w, r)
	if w.Code != 404 {
		t.Fatalf("disabled inbox: %d", w.Code)
	}
}
