package payment

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"testing"
)

func sign(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

func TestVerifyHMACRejectsTampering(t *testing.T) {
	secret := "whsec_test_secret_value"
	body := []byte(`{"id":"evt_1","type":"payment.captured"}`)
	signature := sign(secret, body)

	if !VerifyHMAC(body, signature, secret) {
		t.Fatal("a correctly signed body must verify")
	}
	if VerifyHMAC([]byte(`{"id":"evt_1","type":"payment.failed"}`), signature, secret) {
		t.Fatal("a modified body must not verify")
	}
	if VerifyHMAC(body, signature, "another-secret") {
		t.Fatal("a different secret must not verify")
	}
	if VerifyHMAC(body, "", secret) {
		t.Fatal("an empty signature must not verify")
	}
	if VerifyHMAC(body, "zzzz", secret) {
		t.Fatal("a non-hex signature must not verify")
	}
}

func TestRazorpayWebhookParsesCapturedPayment(t *testing.T) {
	gateway := NewRazorpayGateway("rzp_test_key", "key_secret", "whsec_webhook", "https://api.razorpay.com")
	body := []byte(`{"event":"payment.captured","payload":{"payment":{"entity":{"id":"pay_ABC","order_id":"order_XYZ","amount":129900,"currency":"INR","status":"captured"}}},"created_at":1700000000}`)
	headers := http.Header{}
	headers.Set("X-Razorpay-Signature", sign("whsec_webhook", body))
	headers.Set("X-Razorpay-Event-Id", "evt_123")

	event, err := gateway.VerifyWebhook(context.Background(), body, headers)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if event.Type != "payment.succeeded" || !event.Succeeded() {
		t.Fatalf("expected a success event, got %q", event.Type)
	}
	if event.ID != "evt_123" {
		t.Fatalf("event id should come from the header, got %q", event.ID)
	}
	if event.GatewayOrderID != "order_XYZ" || event.GatewayPaymentID != "pay_ABC" {
		t.Fatalf("unexpected ids: %+v", event)
	}
	if event.AmountPaise != 129900 {
		t.Fatalf("unexpected amount %d", event.AmountPaise)
	}
}

func TestRazorpayWebhookRejectsBadSignature(t *testing.T) {
	gateway := NewRazorpayGateway("rzp_test_key", "key_secret", "whsec_webhook", "https://api.razorpay.com")
	body := []byte(`{"event":"payment.captured","payload":{"payment":{"entity":{"id":"pay_1","order_id":"order_1","amount":100}}}}`)
	headers := http.Header{}
	headers.Set("X-Razorpay-Signature", "deadbeef")

	if _, err := gateway.VerifyWebhook(context.Background(), body, headers); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("expected ErrSignatureInvalid, got %v", err)
	}
}

func TestRazorpayWebhookIgnoresUnsupportedEvents(t *testing.T) {
	gateway := NewRazorpayGateway("rzp_test_key", "key_secret", "whsec_webhook", "")
	body := []byte(`{"event":"payment.authorized","payload":{"payment":{"entity":{"id":"pay_1","order_id":"order_1","amount":100}}}}`)
	headers := http.Header{}
	headers.Set("X-Razorpay-Signature", sign("whsec_webhook", body))

	if _, err := gateway.VerifyWebhook(context.Background(), body, headers); !errors.Is(err, ErrUnknownEvent) {
		t.Fatalf("expected ErrUnknownEvent, got %v", err)
	}
}

func TestVerifyCheckoutSignature(t *testing.T) {
	secret := "rzp_key_secret"
	orderID, paymentID := "order_ABC", "pay_XYZ"
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(orderID + "|" + paymentID))
	signature := hex.EncodeToString(mac.Sum(nil))

	if !VerifyCheckoutSignature(orderID, paymentID, signature, secret) {
		t.Fatal("valid checkout signature rejected")
	}
	// The order id must be the server-stored one; swapping it must fail.
	if VerifyCheckoutSignature("order_OTHER", paymentID, signature, secret) {
		t.Fatal("signature accepted for a different order")
	}
	if VerifyCheckoutSignature(orderID, paymentID, signature, "wrong-secret") {
		t.Fatal("signature accepted with the wrong secret")
	}
}

func TestMockWebhookNormalisation(t *testing.T) {
	gateway := NewMockGateway("http://localhost:8081", "key", "secret", "whsec_mock_secret_value")
	body := []byte(`{"id":"evt_mock_1","type":"payment.failed","data":{"order_id":"order_1","payment_id":"pay_1","amount":50000,"currency":"INR","error_description":"Insufficient funds"}}`)
	headers := http.Header{}
	headers.Set("X-Payqueue-Signature", sign("whsec_mock_secret_value", body))

	event, err := gateway.VerifyWebhook(context.Background(), body, headers)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if event.Succeeded() {
		t.Fatal("failed payment must not be reported as success")
	}
	if event.Reason != "Insufficient funds" {
		t.Fatalf("unexpected reason %q", event.Reason)
	}
}
