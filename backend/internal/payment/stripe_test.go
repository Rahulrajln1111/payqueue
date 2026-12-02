package payment

import (
	"context"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func TestVerifyStripeSignatureAndWebhook(t *testing.T) {
	secret := "whsec_stripe_unit_test_secret_123456"
	body := []byte(`{"id":"evt_stripe_1","type":"checkout.session.completed","data":{"object":{"id":"cs_test_abc123","object":"checkout.session","payment_intent":"pi_test_999","amount_total":154900,"currency":"inr","payment_status":"paid"}}}`)

	now := time.Now()
	ts := strconv.FormatInt(now.Unix(), 10)
	mac := hmacSHA256([]byte(secret), []byte(ts+"."+string(body)))
	sigHeader := fmt.Sprintf("t=%s,v1=%s", ts, hex.EncodeToString(mac))

	if !VerifyStripeSignature(body, sigHeader, secret, now) {
		t.Fatal("expected valid Stripe signature")
	}
	// Replay outside tolerance must be rejected.
	if VerifyStripeSignature(body, sigHeader, secret, now.Add(10*time.Minute)) {
		t.Fatal("expected expired Stripe timestamp to be rejected")
	}

	gw := NewStripeGateway("sk_test_123", "pk_test_123", secret, "http://localhost:8080", "")
	hdr := make(http.Header)
	hdr.Set("Stripe-Signature", sigHeader)
	ev, err := gw.VerifyWebhook(context.Background(), body, hdr)
	if err != nil {
		t.Fatalf("VerifyWebhook: %v", err)
	}
	if !ev.Succeeded() || ev.GatewayOrderID != "cs_test_abc123" || ev.GatewayPaymentID != "pi_test_999" || ev.AmountPaise != 154900 {
		t.Fatalf("unexpected normalized event: %+v", ev)
	}
}

func TestStripeCreateOrderStatusAndRefund(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk_test_unit" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/checkout/sessions":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"cs_test_session_1","url":"https://checkout.stripe.com/c/pay/cs_test_session_1","amount_total":79900,"currency":"inr","status":"open"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/checkout/sessions/cs_test_session_1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"cs_test_session_1","status":"complete","payment_status":"paid","payment_intent":"pi_test_777","amount_total":79900}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/refunds":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"re_test_1","status":"succeeded"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	gw := NewStripeGateway("sk_test_unit", "pk_test_unit", "whsec_stripe_unit_test_secret_123456", "http://10.1.75.51:3289", srv.URL)
	ctx := context.Background()

	ord, err := gw.CreateOrder(ctx, OrderRequest{
		AmountPaise:    79900,
		Currency:       "INR",
		Receipt:        "11111111-2222-3333-4444-555555555555",
		IdempotencyKey: "idem-stripe-1",
	})
	if err != nil {
		t.Fatalf("CreateOrder: %v", err)
	}
	if ord.ID != "cs_test_session_1" || ord.CheckoutURL == "" {
		t.Fatalf("unexpected order: %+v", ord)
	}
	chk := gw.Checkout(ord, "11111111-2222-3333-4444-555555555555", nil)
	if chk.Type != "stripe" || chk.CheckoutURL != ord.CheckoutURL {
		t.Fatalf("unexpected checkout config: %+v", chk)
	}

	st, pi, amt, err := gw.Status(ctx, ord.ID)
	if err != nil || st != "paid" || pi != "pi_test_777" || amt != 79900 {
		t.Fatalf("unexpected status: st=%s pi=%s amt=%d err=%v", st, pi, amt, err)
	}

	rf, err := gw.Refund(ctx, pi, 79900, "late_capture")
	if err != nil || rf.RefundID != "re_test_1" {
		t.Fatalf("unexpected refund: %+v err=%v", rf, err)
	}
}
