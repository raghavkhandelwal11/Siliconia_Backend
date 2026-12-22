// Package clienterrors receives errors from the web app and logs them, so
// they reach the same place as server errors (T10.3) without a third-party
// script in the shopper's browser.
package clienterrors

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/httpx"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/ratelimit"
)

// Handler serves POST /client-errors.
type Handler struct {
	Log     *slog.Logger
	Limiter *ratelimit.Limiter
}

type report struct {
	Message string `json:"message"`
	Stack   string `json:"stack"`
	Path    string `json:"path"`
	Digest  string `json:"digest"`
	Source  string `json:"source"` // browser or server
}

func cut(s string, n int) string {
	s = strings.TrimSpace(strings.ToValidUTF8(s, ""))
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// Report logs one error. It always answers 204: the page must not care.
func (h *Handler) Report(w http.ResponseWriter, r *http.Request) {
	defer w.WriteHeader(http.StatusNoContent)
	var in report
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in) != nil || strings.TrimSpace(in.Message) == "" {
		return
	}
	if h.Limiter != nil { // for the whole site: anyone can post here
		if res, err := h.Limiter.Allow(r.Context(), "client-errors", "all", 30, time.Minute); err != nil || !res.Allowed {
			return
		}
	}
	if in.Source != "server" {
		in.Source = "browser"
	}
	path := in.Path
	if u, err := url.Parse(path); err == nil {
		path = u.Path // never the query: it can hold search words or codes
	}
	h.Log.Error("web app error", "source", in.Source, "err", cut(in.Message, 500), "path", cut(path, 200),
		"digest", cut(in.Digest, 60), "stack", cut(in.Stack, 3000), "request_id", httpx.RequestIDFrom(r.Context()))
}
