// Package config loads and validates process configuration from the environment.
// It fails fast: a process that cannot prove its security posture should not start.
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Env                   string
	HTTPAddr              string
	DatabaseURL           string
	RedisAddr             string
	RedisPassword         string
	RedisDB               int
	JWTSecret             string
	JWTTTL                time.Duration
	HoldTTL               time.Duration
	MaxSeatsPerUser       int
	PaymentGateway        string // "mock", "razorpay", or "stripe"
	PublicBaseURL         string
	AllowedOrigins        []string
	MockGatewayURL        string
	MockGatewayPublicURL  string
	MockGatewayKeyID      string
	MockGatewayKeySecret  string
	MockWebhookSecret     string
	RazorpayKeyID         string
	RazorpayKeySecret     string
	RazorpayWebhookSecret string
	RazorpayAPIBase       string
	StripeSecretKey       string
	StripePublishableKey  string
	StripeWebhookSecret   string
	StripeAPIBase         string
	StaticDir             string
	DevMode               bool
	TrustProxyHeaders     bool
	RateLimitPerMin       int
	MetricsToken          string
}

func Load() (Config, error) {
	mockURL := strings.TrimRight(env("MOCK_GATEWAY_URL", "http://localhost:8081"), "/")
	c := Config{
		Env:                   env("APP_ENV", "development"),
		HTTPAddr:              env("HTTP_ADDR", ":8080"),
		DatabaseURL:           env("DATABASE_URL", "postgres://busqueue:busqueue@localhost:5432/busqueue?sslmode=disable"),
		RedisAddr:             env("REDIS_ADDR", "localhost:6379"),
		RedisPassword:         env("REDIS_PASSWORD", ""),
		RedisDB:               envInt("REDIS_DB", 0),
		JWTSecret:             env("JWT_SECRET", ""),
		JWTTTL:                time.Duration(envInt("JWT_TTL_HOURS", 24)) * time.Hour,
		HoldTTL:               time.Duration(envInt("DEFAULT_HOLD_TTL_SECONDS", 300)) * time.Second,
		MaxSeatsPerUser:       envInt("MAX_SEATS_PER_BOOKING", 6),
		PaymentGateway:        strings.ToLower(env("PAYMENT_GATEWAY", "mock")),
		PublicBaseURL:         strings.TrimRight(env("PUBLIC_BASE_URL", "http://localhost:8080"), "/"),
		AllowedOrigins:        splitCSV(env("ALLOWED_ORIGINS", "http://localhost:5173,http://localhost:8080")),
		MockGatewayURL:        mockURL,
		MockGatewayPublicURL:  strings.TrimRight(env("MOCK_GATEWAY_PUBLIC_URL", mockURL), "/"),
		MockGatewayKeyID:      env("MOCK_GATEWAY_KEY_ID", "rzp_test_mock_key"),
		MockGatewayKeySecret:  env("MOCK_GATEWAY_KEY_SECRET", "mock_secret_key_dev"),
		MockWebhookSecret:     env("MOCK_WEBHOOK_SECRET", "whsec_mock_dev_secret"),
		RazorpayKeyID:         env("RAZORPAY_KEY_ID", ""),
		RazorpayKeySecret:     env("RAZORPAY_KEY_SECRET", ""),
		RazorpayWebhookSecret: env("RAZORPAY_WEBHOOK_SECRET", ""),
		RazorpayAPIBase:       strings.TrimRight(env("RAZORPAY_API_BASE", "https://api.razorpay.com"), "/"),
		StripeSecretKey:       env("STRIPE_SECRET_KEY", ""),
		StripePublishableKey:  env("STRIPE_PUBLISHABLE_KEY", ""),
		StripeWebhookSecret:   env("STRIPE_WEBHOOK_SECRET", ""),
		StripeAPIBase:         strings.TrimRight(env("STRIPE_API_BASE", "https://api.stripe.com"), "/"),
		StaticDir:             env("STATIC_DIR", "../frontend/dist"),
		DevMode:               envBool("DEV_MODE", true),
		TrustProxyHeaders:     envBool("TRUST_PROXY_HEADERS", false),
		RateLimitPerMin:       envInt("RATE_LIMIT_PER_MIN", 300),
		MetricsToken:          env("METRICS_TOKEN", ""),
	}
	return c, c.Validate()
}

func (c Config) Validate() error {
	var errs []error
	if len(c.JWTSecret) < 32 {
		errs = append(errs, errors.New("JWT_SECRET must be at least 32 characters"))
	}
	if c.Env == "production" && isDevSecret(c.JWTSecret) {
		errs = append(errs, errors.New("JWT_SECRET uses a development placeholder; set a real secret in production"))
	}
	if c.MaxSeatsPerUser < 1 || c.MaxSeatsPerUser > 12 {
		errs = append(errs, errors.New("MAX_SEATS_PER_BOOKING must be between 1 and 12"))
	}
	switch c.PaymentGateway {
	case "mock":
		if c.Env == "production" {
			errs = append(errs, errors.New("PAYMENT_GATEWAY=mock is not allowed in production"))
		}
		if len(c.MockWebhookSecret) < 16 {
			errs = append(errs, errors.New("MOCK_WEBHOOK_SECRET must be at least 16 characters"))
		}
	case "razorpay":
		if c.RazorpayKeyID == "" || c.RazorpayKeySecret == "" {
			errs = append(errs, errors.New("PAYMENT_GATEWAY=razorpay requires RAZORPAY_KEY_ID and RAZORPAY_KEY_SECRET"))
		}
		if len(c.RazorpayWebhookSecret) < 16 {
			errs = append(errs, errors.New("PAYMENT_GATEWAY=razorpay requires RAZORPAY_WEBHOOK_SECRET"))
		}
	case "stripe":
		if c.StripeSecretKey == "" {
			errs = append(errs, errors.New("PAYMENT_GATEWAY=stripe requires STRIPE_SECRET_KEY"))
		}
		if len(c.StripeWebhookSecret) < 16 {
			errs = append(errs, errors.New("PAYMENT_GATEWAY=stripe requires STRIPE_WEBHOOK_SECRET"))
		}
	default:
		errs = append(errs, fmt.Errorf("unsupported PAYMENT_GATEWAY %q (want mock, razorpay, or stripe)", c.PaymentGateway))
	}
	if c.Env == "production" && c.DevMode {
		errs = append(errs, errors.New("DEV_MODE must be false in production"))
	}
	return errors.Join(errs...)
}

func isDevSecret(secret string) bool {
	lower := strings.ToLower(secret)
	return strings.Contains(lower, "dev-only-secret") || strings.Contains(lower, "change-me")
}

func (c Config) IsProduction() bool { return c.Env == "production" }

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		n, err := strconv.Atoi(v)
		if err == nil {
			return n
		}
	}
	return def
}

func envBool(key string, def bool) bool {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		b, err := strconv.ParseBool(v)
		if err == nil {
			return b
		}
	}
	return def
}

func splitCSV(v string) []string {
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
