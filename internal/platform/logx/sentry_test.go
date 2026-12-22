package logx

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/getsentry/sentry-go"
)

type capture struct{ events []*sentry.Event }

func (c *capture) Configure(sentry.ClientOptions)        {}
func (c *capture) SendEvent(e *sentry.Event)             { c.events = append(c.events, e) }
func (c *capture) Flush(time.Duration) bool              { return true }
func (c *capture) FlushWithContext(context.Context) bool { return true }
func (c *capture) Close()                                {}

func TestErrorsGoToSentryOnceAndWithoutPersonalData(t *testing.T) {
	var out bytes.Buffer
	sent := &capture{}
	h, err := withSentry(slog.NewJSONHandler(&out, nil), "https://key@o1.ingest.sentry.io/1", "api", "prototype", "abc", sent)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(h).With("service", "api")
	log.Info("fine")
	log.Warn("odd")
	for range 3 {
		log.Error("refund not sent", "err", errors.New("asha@example.com +919876543210 postgres://app:hunter2@db/x"), "ref", "SX-1")
	}
	log.Error("refund not sent", "err", "another reason")
	if len(sent.events) != 2 {
		t.Fatalf("%d events, want the two different errors", len(sent.events))
	}
	e := sent.events[0]
	for _, secret := range []string{"asha", "9876543210", "hunter2"} {
		if strings.Contains(e.Message, secret) {
			t.Errorf("%q left the server: %s", secret, e.Message)
		}
	}
	if e.Tags["service"] != "api" || e.Contexts["log"]["ref"] != "SX-1" || e.User.IPAddress != "" {
		t.Errorf("event: %+v", e)
	}
	if n := strings.Count(out.String(), "refund not sent"); n != 4 {
		t.Errorf("the log keeps every error: %d", n)
	}
	if _, err := withSentry(slog.NewJSONHandler(&out, nil), "nonsense", "api", "", "", nil); err == nil {
		t.Error("a bad DSN must be noticed")
	}
}
