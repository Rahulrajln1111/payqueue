package config

import "testing"

func validProdConfig() Config {
	return Config{
		Env:                   "production",
		HTTPAddr:              ":8080",
		JWTSecret:             "prod-random-secret-key-9f8e7d6c5b4a3210fedcba",
		MaxSeatsPerUser:       4,
		PaymentGateway:        "razorpay",
		RazorpayKeyID:         "rzp_live_123456",
		RazorpayKeySecret:     "live_secret_abcdef123456",
		RazorpayWebhookSecret: "whsec_live_secret_0123456789",
		DevMode:               false,
	}
}

func TestConfigValidateProductionPosture(t *testing.T) {
	ok := validProdConfig()
	if err := ok.Validate(); err != nil {
		t.Fatalf("expected valid prod config, got: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{"short_jwt", func(c *Config) { c.JWTSecret = "too-short" }},
		{"dev_jwt_makefile_default", func(c *Config) { c.JWTSecret = "dev-only-secret-change-me-32-characters-long" }},
		{"dev_jwt_env_example", func(c *Config) { c.JWTSecret = "dev-only-secret-change-me-32-characters" }},
		{"dev_mode_in_prod", func(c *Config) { c.DevMode = true }},
		{"mock_gateway_in_prod", func(c *Config) {
			c.PaymentGateway = "mock"
			c.MockWebhookSecret = "whsec_mock_dev_secret_change_me"
		}},
		{"missing_razorpay_keys", func(c *Config) { c.RazorpayKeySecret = "" }},
		{"short_razorpay_webhook", func(c *Config) { c.RazorpayWebhookSecret = "short" }},
		{"missing_stripe_keys", func(c *Config) { c.PaymentGateway = "stripe" }},
		{"excessive_max_seats", func(c *Config) { c.MaxSeatsPerUser = 15 }},
		{"unknown_gateway", func(c *Config) { c.PaymentGateway = "paypal" }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validProdConfig()
			tc.mutate(&cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatalf("expected validation error for %s, got nil", tc.name)
			}
		})
	}
}

func TestLoadMockGatewayPublicURLDefaultAndOverride(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	t.Setenv("JWT_SECRET", "dev-only-secret-change-me-32-characters-long")
	t.Setenv("PAYMENT_GATEWAY", "mock")
	t.Setenv("MOCK_WEBHOOK_SECRET", "whsec_mock_dev_secret_change_me")
	t.Setenv("MOCK_GATEWAY_URL", "http://gateway:8081/")
	t.Setenv("MOCK_GATEWAY_PUBLIC_URL", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("load default public url: %v", err)
	}
	if cfg.MockGatewayURL != "http://gateway:8081" || cfg.MockGatewayPublicURL != "http://gateway:8081" {
		t.Fatalf("unexpected urls: internal=%q public=%q", cfg.MockGatewayURL, cfg.MockGatewayPublicURL)
	}

	t.Setenv("MOCK_GATEWAY_PUBLIC_URL", "http://localhost:8081/")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("load overridden public url: %v", err)
	}
	if cfg.MockGatewayURL != "http://gateway:8081" || cfg.MockGatewayPublicURL != "http://localhost:8081" {
		t.Fatalf("expected split internal/public urls, got internal=%q public=%q", cfg.MockGatewayURL, cfg.MockGatewayPublicURL)
	}
}
