package store

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

type PaymentSettings struct {
	ActiveGateway         string
	BankAccountHolder     string
	BankName              string
	BankAccountMasked     string
	BankIFSC              string
	SettlementUPIID       string
	RazorpayKeyID         string
	RazorpayKeySecret     string
	RazorpayWebhookSecret string
	StripePublishableKey  string
	StripeSecretKey       string
	StripeWebhookSecret   string
	UpdatedAt             time.Time
}

type PaymentSettingsView struct {
	ActiveGateway             string    `json:"active_gateway"`
	SimulationEnabled         bool      `json:"simulation_enabled"`
	BankAccountHolder         string    `json:"bank_account_holder"`
	BankName                  string    `json:"bank_name"`
	BankAccountMasked         string    `json:"bank_account_masked"`
	BankIFSC                  string    `json:"bank_ifsc"`
	SettlementUPIID           string    `json:"settlement_upi_id"`
	RazorpayKeyID             string    `json:"razorpay_key_id"`
	RazorpayKeySecretMask     string    `json:"razorpay_key_secret_mask"`
	RazorpayWebhookSecretMask string    `json:"razorpay_webhook_secret_mask"`
	RazorpayConfigured        bool      `json:"razorpay_configured"`
	RazorpayMode              string    `json:"razorpay_mode"` // "live" | "test" | "unconfigured"
	StripePublishableKey      string    `json:"stripe_publishable_key"`
	StripeSecretKeyMask       string    `json:"stripe_secret_key_mask"`
	StripeWebhookSecretMask   string    `json:"stripe_webhook_secret_mask"`
	StripeConfigured          bool      `json:"stripe_configured"`
	StripeMode                string    `json:"stripe_mode"` // "live" | "test" | "unconfigured"
	WebhookURLMock            string    `json:"webhook_url_mock"`
	WebhookURLRazorpay        string    `json:"webhook_url_razorpay"`
	WebhookURLStripe          string    `json:"webhook_url_stripe"`
	UpdatedAt                 time.Time `json:"updated_at"`
}

func (p PaymentSettings) ToView(publicBaseURL string) PaymentSettingsView {
	base := strings.TrimRight(publicBaseURL, "/")
	rzpConfigured := p.RazorpayKeyID != "" && p.RazorpayKeySecret != "" && len(p.RazorpayWebhookSecret) >= 8
	rzpMode := "unconfigured"
	if rzpConfigured {
		if strings.HasPrefix(p.RazorpayKeyID, "rzp_live_") {
			rzpMode = "live"
		} else {
			rzpMode = "test"
		}
	}
	stripeConfigured := p.StripeSecretKey != "" && len(p.StripeWebhookSecret) >= 8
	stripeMode := "unconfigured"
	if stripeConfigured {
		if strings.HasPrefix(p.StripeSecretKey, "sk_live_") {
			stripeMode = "live"
		} else {
			stripeMode = "test"
		}
	}
	return PaymentSettingsView{
		ActiveGateway:             p.ActiveGateway,
		SimulationEnabled:         p.ActiveGateway == "mock",
		BankAccountHolder:         p.BankAccountHolder,
		BankName:                  p.BankName,
		BankAccountMasked:         p.BankAccountMasked,
		BankIFSC:                  p.BankIFSC,
		SettlementUPIID:           p.SettlementUPIID,
		RazorpayKeyID:             p.RazorpayKeyID,
		RazorpayKeySecretMask:     maskSecret(p.RazorpayKeySecret),
		RazorpayWebhookSecretMask: maskSecret(p.RazorpayWebhookSecret),
		RazorpayConfigured:        rzpConfigured,
		RazorpayMode:              rzpMode,
		StripePublishableKey:      p.StripePublishableKey,
		StripeSecretKeyMask:       maskSecret(p.StripeSecretKey),
		StripeWebhookSecretMask:   maskSecret(p.StripeWebhookSecret),
		StripeConfigured:          stripeConfigured,
		StripeMode:                stripeMode,
		WebhookURLMock:            base + "/api/v1/webhooks/payments/mock",
		WebhookURLRazorpay:        base + "/api/v1/webhooks/payments/razorpay",
		WebhookURLStripe:          base + "/api/v1/webhooks/payments/stripe",
		UpdatedAt:                 p.UpdatedAt,
	}
}

type UpdatePaymentSettingsInput struct {
	ActiveGateway         string
	BankAccountHolder     string
	BankName              string
	BankAccountMasked     string
	BankIFSC              string
	SettlementUPIID       string
	RazorpayKeyID         *string
	RazorpayKeySecret     *string // nil or "" preserves existing secret unless ClearSecrets is set
	RazorpayWebhookSecret *string
	StripePublishableKey  *string
	StripeSecretKey       *string
	StripeWebhookSecret   *string
	ClearRazorpay         bool
	ClearStripe           bool
	ActorUserID           string
}

func (s *Store) GetPaymentSettings(ctx context.Context, secretKeyMaterial string) (*PaymentSettings, error) {
	var out PaymentSettings
	var rzpSecEnc, rzpWhEnc, stSecEnc, stWhEnc string
	err := s.Pool.QueryRow(ctx, `
		SELECT active_gateway, bank_account_holder, bank_name, bank_account_masked,
		       bank_ifsc, settlement_upi_id,
		       razorpay_key_id, razorpay_key_secret_enc, razorpay_webhook_enc,
		       stripe_publishable_key, stripe_secret_key_enc, stripe_webhook_enc,
		       updated_at
		FROM payment_settings WHERE id = 1`).
		Scan(&out.ActiveGateway, &out.BankAccountHolder, &out.BankName, &out.BankAccountMasked,
			&out.BankIFSC, &out.SettlementUPIID,
			&out.RazorpayKeyID, &rzpSecEnc, &rzpWhEnc,
			&out.StripePublishableKey, &stSecEnc, &stWhEnc,
			&out.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("read payment_settings: %w", err)
	}
	out.RazorpayKeySecret, _ = decryptSecret(rzpSecEnc, secretKeyMaterial)
	out.RazorpayWebhookSecret, _ = decryptSecret(rzpWhEnc, secretKeyMaterial)
	out.StripeSecretKey, _ = decryptSecret(stSecEnc, secretKeyMaterial)
	out.StripeWebhookSecret, _ = decryptSecret(stWhEnc, secretKeyMaterial)
	return &out, nil
}

func (s *Store) SavePaymentSettings(ctx context.Context, secretKeyMaterial string, in UpdatePaymentSettingsInput) (*PaymentSettings, error) {
	current, err := s.GetPaymentSettings(ctx, secretKeyMaterial)
	if err != nil {
		return nil, err
	}

	next := *current
	if in.ActiveGateway != "" {
		next.ActiveGateway = strings.ToLower(strings.TrimSpace(in.ActiveGateway))
	}
	next.BankAccountHolder = strings.TrimSpace(in.BankAccountHolder)
	next.BankName = strings.TrimSpace(in.BankName)
	next.BankAccountMasked = strings.TrimSpace(in.BankAccountMasked)
	next.BankIFSC = strings.ToUpper(strings.TrimSpace(in.BankIFSC))
	next.SettlementUPIID = strings.TrimSpace(in.SettlementUPIID)

	if in.ClearRazorpay {
		next.RazorpayKeyID = ""
		next.RazorpayKeySecret = ""
		next.RazorpayWebhookSecret = ""
	} else {
		if in.RazorpayKeyID != nil {
			next.RazorpayKeyID = strings.TrimSpace(*in.RazorpayKeyID)
		}
		if in.RazorpayKeySecret != nil && strings.TrimSpace(*in.RazorpayKeySecret) != "" {
			next.RazorpayKeySecret = strings.TrimSpace(*in.RazorpayKeySecret)
		}
		if in.RazorpayWebhookSecret != nil && strings.TrimSpace(*in.RazorpayWebhookSecret) != "" {
			next.RazorpayWebhookSecret = strings.TrimSpace(*in.RazorpayWebhookSecret)
		}
	}

	if in.ClearStripe {
		next.StripePublishableKey = ""
		next.StripeSecretKey = ""
		next.StripeWebhookSecret = ""
	} else {
		if in.StripePublishableKey != nil {
			next.StripePublishableKey = strings.TrimSpace(*in.StripePublishableKey)
		}
		if in.StripeSecretKey != nil && strings.TrimSpace(*in.StripeSecretKey) != "" {
			next.StripeSecretKey = strings.TrimSpace(*in.StripeSecretKey)
		}
		if in.StripeWebhookSecret != nil && strings.TrimSpace(*in.StripeWebhookSecret) != "" {
			next.StripeWebhookSecret = strings.TrimSpace(*in.StripeWebhookSecret)
		}
	}

	switch next.ActiveGateway {
	case "mock":
	case "razorpay":
		if next.RazorpayKeyID == "" || next.RazorpayKeySecret == "" {
			return nil, fmt.Errorf("%w: Razorpay Key ID and Key Secret are required before activating Razorpay mode", ErrConflict)
		}
		if len(next.RazorpayWebhookSecret) < 8 {
			return nil, fmt.Errorf("%w: Razorpay Webhook Secret (min 8 chars) is required before activating Razorpay mode", ErrConflict)
		}
	case "stripe":
		if next.StripeSecretKey == "" {
			return nil, fmt.Errorf("%w: Stripe Secret Key is required before activating Stripe mode", ErrConflict)
		}
		if len(next.StripeWebhookSecret) < 8 {
			return nil, fmt.Errorf("%w: Stripe Webhook Secret (whsec_...) is required before activating Stripe mode", ErrConflict)
		}
	default:
		return nil, fmt.Errorf("%w: unsupported gateway %q", ErrConflict, next.ActiveGateway)
	}

	rzpSecEnc, err := encryptSecret(next.RazorpayKeySecret, secretKeyMaterial)
	if err != nil {
		return nil, err
	}
	rzpWhEnc, err := encryptSecret(next.RazorpayWebhookSecret, secretKeyMaterial)
	if err != nil {
		return nil, err
	}
	stSecEnc, err := encryptSecret(next.StripeSecretKey, secretKeyMaterial)
	if err != nil {
		return nil, err
	}
	stWhEnc, err := encryptSecret(next.StripeWebhookSecret, secretKeyMaterial)
	if err != nil {
		return nil, err
	}

	var actorPtr *string
	if validUUID(in.ActorUserID) {
		actorPtr = &in.ActorUserID
	}

	if _, err := s.Pool.Exec(ctx, `
		UPDATE payment_settings
		SET active_gateway = $1,
		    bank_account_holder = $2,
		    bank_name = $3,
		    bank_account_masked = $4,
		    bank_ifsc = $5,
		    settlement_upi_id = $6,
		    razorpay_key_id = $7,
		    razorpay_key_secret_enc = $8,
		    razorpay_webhook_enc = $9,
		    stripe_publishable_key = $10,
		    stripe_secret_key_enc = $11,
		    stripe_webhook_enc = $12,
		    updated_by = $13::uuid,
		    updated_at = now()
		WHERE id = 1`,
		next.ActiveGateway,
		next.BankAccountHolder, next.BankName, next.BankAccountMasked, next.BankIFSC, next.SettlementUPIID,
		next.RazorpayKeyID, rzpSecEnc, rzpWhEnc,
		next.StripePublishableKey, stSecEnc, stWhEnc,
		actorPtr,
	); err != nil {
		return nil, fmt.Errorf("update payment_settings: %w", err)
	}
	return s.GetPaymentSettings(ctx, secretKeyMaterial)
}

func encryptSecret(plaintext, keyMaterial string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	sum := sha256.Sum256([]byte("payqueue-settings-v1:" + keyMaterial))
	block, err := aes.NewCipher(sum[:])
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return hex.EncodeToString(sealed), nil
}

func decryptSecret(ciphertextHex, keyMaterial string) (string, error) {
	if ciphertextHex == "" {
		return "", nil
	}
	raw, err := hex.DecodeString(ciphertextHex)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte("payqueue-settings-v1:" + keyMaterial))
	block, err := aes.NewCipher(sum[:])
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize() {
		return "", errors.New("ciphertext too short")
	}
	nonce, data := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	opened, err := gcm.Open(nil, nonce, data, nil)
	if err != nil {
		return "", err
	}
	return string(opened), nil
}

func maskSecret(v string) string {
	if v == "" {
		return ""
	}
	if len(v) <= 4 {
		return "••••"
	}
	return "••••••••" + v[len(v)-4:]
}
