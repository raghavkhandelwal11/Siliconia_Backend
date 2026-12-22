// Package logx creates the JSON logger used by every binary (LLD 16).
package logx

import (
	"log/slog"
	"os"
)

// New returns a JSON logger tagged with the service name. With SENTRY_DSN set
// errors also go to Sentry (T10.3).
func New(service string) *slog.Logger {
	level := slog.LevelInfo
	if os.Getenv("LOG_LEVEL") == "debug" {
		level = slog.LevelDebug
	}
	var h slog.Handler = slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level})
	if dsn := os.Getenv("SENTRY_DSN"); dsn != "" {
		s, err := withSentry(h, dsn, service, os.Getenv("APP_MODE"), os.Getenv("APP_VERSION"), nil)
		if err != nil {
			slog.New(h).Error("errors are not sent to Sentry; check SENTRY_DSN", "service", service)
		} else {
			h = s
		}
	}
	return slog.New(h).With("service", service)
}
