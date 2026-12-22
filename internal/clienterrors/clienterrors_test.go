package clienterrors

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/ratelimit"
)

func TestReport(t *testing.T) {
	var out bytes.Buffer
	rdb := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	h := &Handler{Log: slog.New(slog.NewJSONHandler(&out, nil)), Limiter: ratelimit.New(rdb)}
	post := func(body string) string {
		out.Reset()
		w := httptest.NewRecorder()
		h.Report(w, httptest.NewRequest("POST", "/client-errors", strings.NewReader(body)))
		if w.Code != 204 {
			t.Fatalf("status %d", w.Code)
		}
		return out.String()
	}
	for _, bad := range []string{"", "nonsense", `{"message":" "}`, `{"message":"` + strings.Repeat("x", 20<<10) + `"}`} {
		if got := post(bad); got != "" {
			t.Errorf("logged a bad report: %.80s", got)
		}
	}
	var line map[string]any
	_ = json.Unmarshal([]byte(post(`{"message":"x is undefined","path":"/search?q=secret","source":"someone"}`)), &line)
	if line["err"] != "x is undefined" || line["path"] != "/search" || line["source"] != "browser" || line["level"] != "ERROR" {
		t.Errorf("line: %v", line)
	}
	logged := 0
	for range 60 {
		if post(`{"message":"flood"}`) != "" {
			logged++
		}
	}
	if logged > 30 {
		t.Errorf("a flood fills the log: %d", logged)
	}
}
