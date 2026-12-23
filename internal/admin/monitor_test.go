package admin

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// The shop's home page is probed only when its address is known, and a page
// that answers with an error fails the check.
func TestMonitorChecksTheWebApp(t *testing.T) {
	status, path := http.StatusOK, ""
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		w.WriteHeader(status)
	}))
	defer web.Close()

	find := func(m *Monitor) *Check {
		for _, c := range m.Checks() {
			if c.Name == "web" {
				return &c
			}
		}
		return nil
	}
	if find(&Monitor{Client: web.Client()}) != nil {
		t.Fatal("web check without an address")
	}
	c := find(&Monitor{Client: web.Client(), WebURL: web.URL})
	if c == nil {
		t.Fatal("no web check")
	}
	if err := c.Run(t.Context()); err != nil || path != "/" {
		t.Fatalf("home page: %q %v", path, err)
	}
	status = http.StatusBadGateway
	if c.Run(t.Context()) == nil {
		t.Fatal("an error page passed the check")
	}
}
