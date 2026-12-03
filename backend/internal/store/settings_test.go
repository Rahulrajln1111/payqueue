package store

import "testing"

func TestPaymentSettingsSecretEncryptionAndMasking(t *testing.T) {
	key := "jwt-secret-material-for-aes-gcm-test-32b"
	plain := "rzp_live_secret_987654abcd"

	enc, err := encryptSecret(plain, key)
	if err != nil || enc == "" || enc == plain {
		t.Fatalf("unexpected encrypt output: enc=%q err=%v", enc, err)
	}
	dec, err := decryptSecret(enc, key)
	if err != nil || dec != plain {
		t.Fatalf("decrypt mismatch: got %q, want %q (err=%v)", dec, plain, err)
	}
	if _, err := decryptSecret(enc, "wrong-key"); err == nil {
		t.Fatalf("expected error decrypting with wrong key")
	}

	ps := PaymentSettings{
		ActiveGateway:         "razorpay",
		RazorpayKeyID:         "rzp_live_123456",
		RazorpayKeySecret:     plain,
		RazorpayWebhookSecret: "whsec_live_99998888",
	}
	view := ps.ToView("http://10.1.75.51:3289")
	if !view.RazorpayConfigured || view.RazorpayMode != "live" {
		t.Fatalf("expected live configured view, got %+v", view)
	}
	if view.RazorpayKeySecretMask != "••••••••abcd" {
		t.Fatalf("expected masked secret ••••••••abcd, got %q", view.RazorpayKeySecretMask)
	}
}
