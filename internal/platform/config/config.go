// Package config loads runtime settings from environment variables.
//
// Only deployment settings live here (LLD 4.7). Business rules that admins can
// change (fees, rates, thresholds) live in the database `config` table.
package config

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Mode is the deployment mode. Only "prototype" exists in the free build;
// "production" is reserved and refuses to start with simulators (LLD 4.7).
// An unset APP_MODE means prototype: built-in development keys are used only
// when a developer asks for them with APP_MODE=local or APP_MODE=ci.
type Mode string

const (
	ModeLocal      Mode = "local"
	ModeCI         Mode = "ci"
	ModePrototype  Mode = "prototype"
	ModeProduction Mode = "production"
)

// Config holds every deployment setting used by the API and worker.
type Config struct {
	Mode            Mode
	Version         string
	HTTPAddr        string
	DatabaseURL     string // owner role: migrations and the admin CLI
	AppDatabaseURL  string // APP_DATABASE_URL: non-owner role for the API and worker (T7.6)
	RedisURL        string
	AllowedOrigins  []string
	ShutdownTimeout time.Duration

	// Provider adapters (all free in this build; see docs/free-services.md).
	ProviderSMS      string
	ProviderWhatsApp string
	ProviderEmail    string
	BrevoAPIKey      string
	EmailFrom        string
	EmailFromName    string
	AlertEmail       string // ALERT_EMAIL: incidents also go here by real email (T10.3)
	SimNotifyURL     string
	ProviderKYC      string
	SimKYCURL        string

	ProviderPayment      string
	SimPayURL            string
	SimPayAPIKey         string
	SimPayWebhookSecret  string
	ProviderShipping     string
	SimShipURL           string
	SimShipAPIKey        string
	SimShipWebhookSecret string
	SimPayoutURL         string
	SimPayoutAPIKey      string
	SimPayoutSecret      string

	// S3-compatible object storage: SeaweedFS (local, VM) or Cloudflare R2.
	StorageDriver      string // "s3" (default) or "disk" for the lite server
	StorageDir         string // where "disk" keeps files
	StorageEndpoint    string
	StorageAccessKey   string
	StorageSecretKey   string
	StorageBucketMedia string
	StorageRegion      string
	StorageUseSSL      bool

	// Off-site backups (T8.1, T8.2, T8.4): an S3-compatible bucket away from
	// the server, e.g. Oracle Object Storage. Empty endpoint = not set up.
	OffsiteEndpoint, OffsiteRegion, OffsiteBucket, OffsiteAccessKey, OffsiteSecretKey string
	OffsiteUseSSL                                                                     bool

	FeatureTestInbox bool

	// Rate limits for unauthenticated traffic (per IP, per minute).
	GuestRateLimitPerMinute int

	// Auth (LLD 4.2). Keys are base64; local mode falls back to fixed dev keys.
	AuthSigningKey      string // ed25519 seed (32 bytes) for access tokens
	OTPPepper           string // HMAC key for OTP hashes
	EncryptionMasterKey string // AES-256 key for envelope encryption (TOTP secrets, KYC data)
	// ENCRYPTION_PREVIOUS_KEYS (comma-separated): old master keys, kept only
	// while `admin rotate-key` moves values to the current one (T8.3).
	EncryptionPreviousKeys []string
	CookieSecure           bool   // Secure cookies (true behind HTTPS)
	SyntheticAPIURL        string // base URL the synthetic checks probe
	InternalAPIKey         string // shared with the web server; its server-side calls skip per-IP limits
	PublicBaseURL          string // e.g. http://localhost:8080; used for OAuth redirects
	GoogleClientID         string
	GoogleClientSecret     string
	GoogleIssuer           string // overridable for tests
}

// Load reads the environment and validates the result.
func Load() (Config, error) {
	c := Config{
		Mode:                    Mode(env("APP_MODE", string(ModePrototype))),
		Version:                 env("APP_VERSION", "dev"),
		HTTPAddr:                env("HTTP_ADDR", ":8080"),
		DatabaseURL:             env("DATABASE_URL", "postgres://siliconia:siliconia@localhost:5432/siliconia?sslmode=disable"),
		AppDatabaseURL:          os.Getenv("APP_DATABASE_URL"),
		RedisURL:                env("REDIS_URL", "redis://localhost:6379/0"),
		AllowedOrigins:          splitList(env("ALLOWED_ORIGINS", "http://localhost:3000,http://localhost:8080")),
		ShutdownTimeout:         envDuration("SHUTDOWN_TIMEOUT", 15*time.Second),
		ProviderSMS:             env("PROVIDER_SMS", "sim"),
		ProviderWhatsApp:        env("PROVIDER_WHATSAPP", "sim"),
		ProviderEmail:           env("PROVIDER_EMAIL", "log"),
		BrevoAPIKey:             os.Getenv("BREVO_API_KEY"),
		EmailFrom:               os.Getenv("EMAIL_FROM"),
		EmailFromName:           env("EMAIL_FROM_NAME", "Siliconics"),
		AlertEmail:              os.Getenv("ALERT_EMAIL"),
		SimNotifyURL:            env("SIM_NOTIFY_URL", "http://localhost:9005"),
		ProviderKYC:             env("PROVIDER_KYC", "sim"),
		SimKYCURL:               env("SIM_KYC_URL", "http://localhost:9004"),
		ProviderPayment:         env("PROVIDER_PAYMENT", "sim"),
		SimPayURL:               env("SIM_PAY_URL", "http://localhost:9001"),
		SimPayAPIKey:            os.Getenv("SIM_PAY_API_KEY"),
		SimPayWebhookSecret:     os.Getenv("SIM_PAY_WEBHOOK_SECRET"),
		ProviderShipping:        env("PROVIDER_SHIPPING", "sim"),
		SimShipURL:              env("SIM_SHIP_URL", "http://localhost:9002"),
		SimShipAPIKey:           os.Getenv("SIM_SHIP_API_KEY"),
		SimShipWebhookSecret:    os.Getenv("SIM_SHIP_WEBHOOK_SECRET"),
		SimPayoutURL:            env("SIM_PAYOUT_URL", "http://localhost:9003"),
		SimPayoutAPIKey:         os.Getenv("SIM_PAYOUT_API_KEY"),
		SimPayoutSecret:         os.Getenv("SIM_PAYOUT_WEBHOOK_SECRET"),
		StorageDriver:           env("STORAGE_DRIVER", "s3"),
		StorageDir:              env("STORAGE_DIR", "/data/media"),
		StorageEndpoint:         env("STORAGE_ENDPOINT", "localhost:8333"),
		StorageAccessKey:        os.Getenv("STORAGE_ACCESS_KEY"),
		StorageSecretKey:        os.Getenv("STORAGE_SECRET_KEY"),
		StorageBucketMedia:      env("STORAGE_BUCKET_MEDIA", "siliconics-media"),
		StorageRegion:           env("STORAGE_REGION", "us-east-1"),
		StorageUseSSL:           envBool("STORAGE_USE_SSL", false),
		OffsiteEndpoint:         os.Getenv("OFFSITE_S3_ENDPOINT"),
		OffsiteRegion:           os.Getenv("OFFSITE_S3_REGION"),
		OffsiteBucket:           os.Getenv("OFFSITE_S3_BUCKET"),
		OffsiteAccessKey:        os.Getenv("OFFSITE_S3_ACCESS_KEY"),
		OffsiteSecretKey:        os.Getenv("OFFSITE_S3_SECRET_KEY"),
		OffsiteUseSSL:           envBool("OFFSITE_S3_USE_SSL", true),
		FeatureTestInbox:        envBool("FEATURE_TEST_INBOX", true),
		GuestRateLimitPerMinute: envInt("RATELIMIT_GUEST_PER_MINUTE", 60),
		AuthSigningKey:          os.Getenv("AUTH_SIGNING_KEY"),
		OTPPepper:               os.Getenv("OTP_PEPPER"),
		EncryptionMasterKey:     os.Getenv("ENCRYPTION_MASTER_KEY"),
		EncryptionPreviousKeys:  splitList(os.Getenv("ENCRYPTION_PREVIOUS_KEYS")),
		CookieSecure:            envBool("COOKIE_SECURE", false),
		PublicBaseURL:           env("PUBLIC_BASE_URL", "http://localhost:8080"),
		SyntheticAPIURL:         env("SYNTHETIC_API_URL", "http://localhost:8080"),
		InternalAPIKey:          os.Getenv("INTERNAL_API_KEY"),
		GoogleClientID:          os.Getenv("GOOGLE_CLIENT_ID"),
		GoogleClientSecret:      os.Getenv("GOOGLE_CLIENT_SECRET"),
		GoogleIssuer:            env("GOOGLE_ISSUER", "https://accounts.google.com"),
	}
	if c.Mode == ModeLocal || c.Mode == ModeCI {
		// Development keys derived from fixed labels, so every API copy agrees
		// locally without a secret in the repository. Never used in the prototype.
		c.AuthSigningKey = orDefault(c.AuthSigningKey, DevKey("auth-signing"))
		c.OTPPepper = orDefault(c.OTPPepper, DevKey("otp-pepper"))
		c.EncryptionMasterKey = orDefault(c.EncryptionMasterKey, DevKey("encryption-master"))
		c.StorageAccessKey = orDefault(c.StorageAccessKey, "siliconics-local")
		c.StorageSecretKey = orDefault(c.StorageSecretKey, DevKey("storage")[:32])
		c.SimPayAPIKey = orDefault(c.SimPayAPIKey, DevKey("sim-pay-api")[:32])
		c.SimPayWebhookSecret = orDefault(c.SimPayWebhookSecret, DevKey("sim-pay-webhook")[:32])
		c.SimShipAPIKey = orDefault(c.SimShipAPIKey, DevKey("sim-ship-api")[:32])
		c.SimShipWebhookSecret = orDefault(c.SimShipWebhookSecret, DevKey("sim-ship-webhook")[:32])
		c.SimPayoutAPIKey = orDefault(c.SimPayoutAPIKey, DevKey("sim-payout-api")[:32])
		c.SimPayoutSecret = orDefault(c.SimPayoutSecret, DevKey("sim-payout-webhook")[:32])
	}
	return c, c.validate()
}

// DevKey returns a deterministic 32-byte base64 key for local and CI use only.
func DevKey(label string) string {
	sum := sha256.Sum256([]byte("siliconics-local-dev:" + label))
	return base64.StdEncoding.EncodeToString(sum[:])
}

func (c Config) validate() error {
	switch c.Mode {
	case ModeLocal, ModeCI, ModePrototype:
	case ModeProduction:
		// Production is planned in paid-later/ and is not part of this build.
		for name, v := range map[string]string{"PROVIDER_SMS": c.ProviderSMS, "PROVIDER_WHATSAPP": c.ProviderWhatsApp, "PROVIDER_KYC": c.ProviderKYC, "PROVIDER_PAYMENT": c.ProviderPayment, "PROVIDER_SHIPPING": c.ProviderShipping} {
			if v == "sim" {
				return fmt.Errorf("config: %s=sim is not allowed in production mode", name)
			}
		}
		if c.FeatureTestInbox {
			return fmt.Errorf("config: FEATURE_TEST_INBOX must be false in production mode")
		}
	default:
		return fmt.Errorf("config: unknown APP_MODE %q", c.Mode)
	}
	if c.DatabaseURL == "" || c.RedisURL == "" {
		return fmt.Errorf("config: DATABASE_URL and REDIS_URL are required")
	}
	if c.AuthSigningKey == "" || c.OTPPepper == "" || c.EncryptionMasterKey == "" {
		return fmt.Errorf("config: AUTH_SIGNING_KEY, OTP_PEPPER and ENCRYPTION_MASTER_KEY are required in %s mode (set APP_MODE=local for development keys)", c.Mode)
	}
	if c.Mode == ModeLocal || c.Mode == ModeCI {
		return nil
	}
	// Outside development the keys must be real secrets: 32 random bytes, and
	// never the development keys, which anyone can derive from this repository.
	for name, v := range map[string]string{"AUTH_SIGNING_KEY": c.AuthSigningKey, "OTP_PEPPER": c.OTPPepper, "ENCRYPTION_MASTER_KEY": c.EncryptionMasterKey} {
		if raw, err := base64.StdEncoding.DecodeString(v); err != nil || len(raw) != 32 {
			return fmt.Errorf("config: %s must be 32 random bytes in base64 (openssl rand -base64 32)", name)
		}
		if isDevKey(v) {
			return fmt.Errorf("config: %s is a public development key; generate a new one with openssl rand -base64 32", name)
		}
	}
	for _, v := range c.EncryptionPreviousKeys {
		if raw, err := base64.StdEncoding.DecodeString(v); err != nil || len(raw) != 32 {
			return fmt.Errorf("config: each ENCRYPTION_PREVIOUS_KEYS entry must be 32 bytes in base64")
		}
	}
	if c.InternalAPIKey != "" && len(c.InternalAPIKey) < 32 {
		return fmt.Errorf("config: INTERNAL_API_KEY must be at least 32 characters")
	}
	return nil
}

var devKeyLabels = []string{"auth-signing", "otp-pepper", "encryption-master"}

func isDevKey(v string) bool {
	for _, l := range devKeyLabels {
		if v == DevKey(l) {
			return true
		}
	}
	return false
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// ServiceDatabaseURL is the connection the API and worker use: the non-owner
// app role when APP_DATABASE_URL is set, else the owner (older servers).
func (c Config) ServiceDatabaseURL() string {
	if c.AppDatabaseURL != "" {
		return c.AppDatabaseURL
	}
	return c.DatabaseURL
}

// GoogleEnabled reports whether Google sign-in is configured (free OAuth client).
func (c Config) GoogleEnabled() bool { return c.GoogleClientID != "" && c.GoogleClientSecret != "" }

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(key)); err == nil {
		return v
	}
	return def
}

func envBool(key string, def bool) bool {
	if v, err := strconv.ParseBool(os.Getenv(key)); err == nil {
		return v
	}
	return def
}

func envDuration(key string, def time.Duration) time.Duration {
	if v, err := time.ParseDuration(os.Getenv(key)); err == nil {
		return v
	}
	return def
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
