package config

import (
	"crypto/rand"
	"encoding/base64"
	"strings"
	"testing"
)

func key(t *testing.T) string {
	t.Helper()
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(b)
}

func setKeys(t *testing.T) {
	t.Setenv("AUTH_SIGNING_KEY", key(t))
	t.Setenv("OTP_PEPPER", key(t))
	t.Setenv("ENCRYPTION_MASTER_KEY", key(t))
}

func TestLocalModeUsesDevKeys(t *testing.T) {
	t.Setenv("APP_MODE", "local")
	c, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Mode != ModeLocal || c.HTTPAddr != ":8080" || !c.FeatureTestInbox || c.AuthSigningKey != DevKey("auth-signing") {
		t.Fatalf("unexpected defaults: %+v", c)
	}
}

// L1 in the assessment: an unset APP_MODE used to mean "local" and silently
// signed tokens with keys anyone can derive from this repository.
func TestUnsetModeIsPrototypeAndNeedsRealKeys(t *testing.T) {
	t.Setenv("APP_MODE", "")
	for _, k := range []string{"AUTH_SIGNING_KEY", "OTP_PEPPER", "ENCRYPTION_MASTER_KEY"} {
		t.Setenv(k, "")
	}
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "required in prototype mode") {
		t.Fatalf("expected missing keys to be refused, got %v", err)
	}
	setKeys(t)
	c, err := Load()
	if err != nil {
		t.Fatalf("Load with real keys: %v", err)
	}
	if c.Mode != ModePrototype {
		t.Fatalf("mode = %s, want prototype", c.Mode)
	}
}

func TestPrototypeRefusesDevAndWeakKeys(t *testing.T) {
	t.Setenv("APP_MODE", "prototype")
	setKeys(t)
	t.Setenv("AUTH_SIGNING_KEY", DevKey("auth-signing"))
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "public development key") {
		t.Fatalf("expected dev key to be refused, got %v", err)
	}
	setKeys(t)
	t.Setenv("OTP_PEPPER", "short")
	if _, err := Load(); err == nil {
		t.Fatal("expected a short key to be refused")
	}
	setKeys(t)
	t.Setenv("INTERNAL_API_KEY", "too-short")
	if _, err := Load(); err == nil {
		t.Fatal("expected a short INTERNAL_API_KEY to be refused")
	}
}

func TestProductionRefusesSimulators(t *testing.T) {
	t.Setenv("APP_MODE", "production")
	setKeys(t)
	t.Setenv("PROVIDER_SMS", "sim")
	if _, err := Load(); err == nil {
		t.Fatal("expected production mode with sim SMS to be refused")
	}
}

func TestUnknownMode(t *testing.T) {
	t.Setenv("APP_MODE", "staging")
	if _, err := Load(); err == nil {
		t.Fatal("expected unknown mode to be refused")
	}
}
