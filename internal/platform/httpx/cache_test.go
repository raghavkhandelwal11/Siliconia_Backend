package httpx

import (
	"net/http/httptest"
	"testing"
	"time"
)

func TestPublicCacheHeader(t *testing.T) {
	w := httptest.NewRecorder()
	Public(w, 30*time.Second, 2*time.Minute)
	if got := w.Header().Get("Cache-Control"); got != "public, max-age=30, s-maxage=30, stale-while-revalidate=120" {
		t.Fatal(got)
	}
}
