package logx

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/getsentry/sentry-go"
)

// repeatEvery limits how often the same error is reported, so an outage does
// not use up the free plan (5,000 events a month). Every error is in the logs.
const repeatEvery = 10 * time.Minute

// sentryHandler also sends errors to Sentry (T10.3).
type sentryHandler struct {
	slog.Handler
	hub   *sentry.Hub
	attrs []slog.Attr
	seen  *seen
}

type seen struct {
	sync.Mutex
	at map[string]time.Time
}

func (s *seen) first(key string, now time.Time) bool {
	s.Lock()
	defer s.Unlock()
	if last, ok := s.at[key]; ok && now.Sub(last) < repeatEvery {
		return false
	}
	if len(s.at) > 500 {
		clear(s.at)
	}
	s.at[key] = now
	return true
}

// withSentry adds Sentry reporting. transport is nil except in tests.
func withSentry(h slog.Handler, dsn, service, mode, version string, transport sentry.Transport) (slog.Handler, error) {
	client, err := sentry.NewClient(sentry.ClientOptions{
		Dsn: dsn, Environment: mode, Release: version, ServerName: service, Transport: transport,
		// Only what we choose to send: no request bodies, cookies or addresses.
		SendDefaultPII: false,
	})
	if err != nil {
		return nil, fmt.Errorf("sentry: %w", err)
	}
	return &sentryHandler{Handler: h, hub: sentry.NewHub(client, sentry.NewScope()), seen: &seen{at: map[string]time.Time{}}}, nil
}

func (h *sentryHandler) Handle(ctx context.Context, r slog.Record) error {
	err := h.Handler.Handle(ctx, r)
	if r.Level < slog.LevelError {
		return err
	}
	tags, extra := map[string]string{}, sentry.Context{}
	detail := ""
	add := func(a slog.Attr) bool {
		v := redact(a.Value.String())
		switch a.Key {
		case "service", "request_id", "path", "check":
			tags[a.Key] = v
		case "err", "panic":
			detail = v
			extra[a.Key] = v
		default:
			extra[a.Key] = v
		}
		return true
	}
	for _, a := range h.attrs {
		add(a)
	}
	r.Attrs(add)
	if !h.seen.first(r.Message+"|"+extraStr(extra, "source")+"|"+detail, r.Time) {
		return err
	}
	e := sentry.NewEvent()
	e.Level, e.Timestamp, e.Tags = sentry.LevelError, r.Time, tags
	e.Message = r.Message
	if detail != "" {
		e.Message += ": " + detail
	}
	e.Fingerprint = []string{tags["service"], r.Message, detail}
	e.Contexts = map[string]sentry.Context{"log": extra}
	h.hub.CaptureEvent(e)
	return err
}

func extraStr(c sentry.Context, k string) string { s, _ := c[k].(string); return s }

func (h *sentryHandler) WithAttrs(as []slog.Attr) slog.Handler {
	c := *h
	c.Handler = h.Handler.WithAttrs(as)
	c.attrs = append(append([]slog.Attr{}, h.attrs...), as...)
	return &c
}

func (h *sentryHandler) WithGroup(name string) slog.Handler {
	c := *h
	c.Handler = h.Handler.WithGroup(name)
	return &c
}

var (
	emailRe  = regexp.MustCompile(`[\w.+-]+@[\w-]+(\.[\w-]+)+`)
	phoneRe  = regexp.MustCompile(`(\+91[ -]?|\b)[6-9]\d{9}\b`)
	urlPwdRe = regexp.MustCompile(`://[^/\s:@]*:[^/\s@]*@`)
)

// redact removes personal data and passwords an error text may quote.
func redact(s string) string {
	s = urlPwdRe.ReplaceAllString(s, "://[removed]@")
	s = emailRe.ReplaceAllString(s, "[email]")
	s = phoneRe.ReplaceAllString(s, "[phone]")
	if len(s) > 4000 {
		s = strings.ToValidUTF8(s[:4000], "")
	}
	return s
}
