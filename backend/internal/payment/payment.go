// Package payment is the payment-orchestration tier. A Gateway is an external PSP
// (Razorpay, or the bundled sandbox for local demos). Everything a gateway reports
// is normalised into one event shape so the booking state machine has a single input.
package payment

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

var (
	ErrSignatureInvalid = errors.New("webhook signature verification failed")
	ErrUnknownEvent     = errors.New("unknown or unsupported webhook event")
)

type OrderRequest struct {
	AmountPaise    int64
	Currency       string
	Receipt        string // our booking id
	Notes          map[string]string
	IdempotencyKey string
}

type Order struct {
	ID          string
	AmountPaise int64
	Currency    string
	Status      string
	CheckoutURL string
}

type RefundResult struct {
	RefundID string
	Status   string
}

type CheckoutConfig struct {
	// Type is "hosted" (open CheckoutURL in an iframe) or "razorpay" (load checkout.js
	// and call RazorpayCheckout.open with these options).
	Type        string            `json:"type"`
	Gateway     string            `json:"gateway"`
	CheckoutURL string            `json:"checkout_url,omitempty"`
	KeyID       string            `json:"key_id,omitempty"`
	OrderID     string            `json:"order_id"`
	AmountPaise int64             `json:"amount_paise"`
	Currency    string            `json:"currency"`
	Name        string            `json:"name,omitempty"`
	Description string            `json:"description,omitempty"`
	Prefill     map[string]string `json:"prefill,omitempty"`
	Notes       map[string]string `json:"notes,omitempty"`
	ThemeColor  string            `json:"theme_color,omitempty"`
}

// NormalizedEvent is the gateway-independent webhook contract.
type NormalizedEvent struct {
	ID               string
	Type             string // "payment.succeeded" | "payment.failed"
	Gateway          string
	GatewayOrderID   string
	GatewayPaymentID string
	AmountPaise      int64
	Currency         string
	Reason           string
	Raw              []byte
}

func (e *NormalizedEvent) Succeeded() bool { return e.Type == "payment.succeeded" }

type Gateway interface {
	Name() string
	CreateOrder(ctx context.Context, req OrderRequest) (*Order, error)
	Refund(ctx context.Context, gatewayPaymentID string, amountPaise int64, reason string) (*RefundResult, error)
	// VerifyWebhook authenticates the raw request body and returns a normalised event.
	VerifyWebhook(ctx context.Context, raw []byte, headers http.Header) (*NormalizedEvent, error)
	// Status is used by the reconciler to catch webhooks that never arrived.
	Status(ctx context.Context, gatewayOrderID string) (status string, paymentID string, amount int64, err error)
	Checkout(order *Order, bookingID string, prefill map[string]string) CheckoutConfig
}

// VerifyHMAC checks a hex HMAC-SHA256 signature against the raw request body.
// Comparing with hmac.Equal avoids timing leaks. The body must never be re-marshalled.
func VerifyHMAC(raw []byte, signatureHex, secret string) bool {
	if signatureHex == "" || secret == "" {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(raw)
	expected := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expected), []byte(signatureHex))
}

// --- Sandbox gateway -----------------------------------------------------

// MockGateway talks to the bundled sandbox PSP process (cmd/mockgw). The wire format
// intentionally mirrors a real PSP: an order is created server-side, the browser is
// redirected to a hosted checkout page, and the terminal result arrives by signed
// webhook. The sandbox page adds a scenario picker so the queue's failure/promotion
// behaviour can be demonstrated deterministically.
type MockGateway struct {
	BaseURL       string
	PublicURL     string
	KeyID         string
	KeySecret     string
	WebhookSecret string
	HTTP          *http.Client
}

func NewMockGateway(baseURL, keyID, keySecret, webhookSecret string) *MockGateway {
	return &MockGateway{
		BaseURL:       baseURL,
		PublicURL:     baseURL,
		KeyID:         keyID,
		KeySecret:     keySecret,
		WebhookSecret: webhookSecret,
		HTTP:          &http.Client{Timeout: 12 * time.Second},
	}
}

func (g *MockGateway) Name() string { return "mock" }

type mockOrderRequest struct {
	Amount   int64             `json:"amount"`
	Currency string            `json:"currency"`
	Receipt  string            `json:"receipt"`
	Notes    map[string]string `json:"notes"`
}

type mockOrderResponse struct {
	ID       string `json:"id"`
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
	Status   string `json:"status"`
}

func (g *MockGateway) CreateOrder(ctx context.Context, req OrderRequest) (*Order, error) {
	body, err := json.Marshal(mockOrderRequest{
		Amount: req.AmountPaise, Currency: req.Currency, Receipt: req.Receipt, Notes: req.Notes,
	})
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, g.BaseURL+"/api/orders", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("X-Gateway-Key", g.KeyID)
	httpReq.Header.Set("X-Gateway-Secret", g.KeySecret)

	resp, err := g.HTTP.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("sandbox gateway order: %w", err)
	}
	defer resp.Body.Close()
	var out mockOrderResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode sandbox order (status %d): %w", resp.StatusCode, err)
	}
	if resp.StatusCode >= 300 || out.ID == "" {
		return nil, fmt.Errorf("sandbox gateway rejected order (status %d)", resp.StatusCode)
	}
	return &Order{ID: out.ID, AmountPaise: out.Amount, Currency: out.Currency, Status: out.Status}, nil
}

func (g *MockGateway) Refund(ctx context.Context, gatewayPaymentID string, amountPaise int64, reason string) (*RefundResult, error) {
	body, _ := json.Marshal(map[string]any{"payment_id": gatewayPaymentID, "amount": amountPaise, "reason": reason})
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, g.BaseURL+"/api/refunds", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("X-Gateway-Key", g.KeyID)
	httpReq.Header.Set("X-Gateway-Secret", g.KeySecret)
	resp, err := g.HTTP.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("sandbox refund: %w", err)
	}
	defer resp.Body.Close()
	var out struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("sandbox refund rejected (status %d)", resp.StatusCode)
	}
	return &RefundResult{RefundID: out.ID, Status: out.Status}, nil
}

func (g *MockGateway) VerifyWebhook(_ context.Context, raw []byte, headers http.Header) (*NormalizedEvent, error) {
	sig := headers.Get("X-Payqueue-Signature")
	if !VerifyHMAC(raw, sig, g.WebhookSecret) {
		return nil, ErrSignatureInvalid
	}
	var payload struct {
		ID   string `json:"id"`
		Type string `json:"type"`
		Data struct {
			OrderID          string `json:"order_id"`
			PaymentID        string `json:"payment_id"`
			Amount           int64  `json:"amount"`
			Currency         string `json:"currency"`
			Status           string `json:"status"`
			ErrorDescription string `json:"error_description"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("decode webhook: %w", err)
	}
	if payload.ID == "" || payload.Data.OrderID == "" {
		return nil, ErrUnknownEvent
	}
	event := &NormalizedEvent{
		ID:               payload.ID,
		Gateway:          g.Name(),
		GatewayOrderID:   payload.Data.OrderID,
		GatewayPaymentID: payload.Data.PaymentID,
		AmountPaise:      payload.Data.Amount,
		Currency:         payload.Data.Currency,
		Reason:           payload.Data.ErrorDescription,
		Raw:              raw,
	}
	switch payload.Type {
	case "payment.captured":
		event.Type = "payment.succeeded"
	case "payment.failed":
		event.Type = "payment.failed"
	default:
		return nil, ErrUnknownEvent
	}
	return event, nil
}

func (g *MockGateway) Status(ctx context.Context, gatewayOrderID string) (string, string, int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		g.BaseURL+"/api/orders/"+gatewayOrderID, nil)
	if err != nil {
		return "", "", 0, err
	}
	req.Header.Set("X-Gateway-Key", g.KeyID)
	req.Header.Set("X-Gateway-Secret", g.KeySecret)
	resp, err := g.HTTP.Do(req)
	if err != nil {
		return "", "", 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "unknown", "", 0, nil
	}
	var out struct {
		Status    string `json:"status"`
		PaymentID string `json:"payment_id"`
		Amount    int64  `json:"amount"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", "", 0, err
	}
	return out.Status, out.PaymentID, out.Amount, nil
}

func (g *MockGateway) Checkout(order *Order, bookingID string, prefill map[string]string) CheckoutConfig {
	publicBase := g.PublicURL
	if publicBase == "" {
		publicBase = g.BaseURL
	}
	return CheckoutConfig{
		Type:        "hosted",
		Gateway:     g.Name(),
		CheckoutURL: publicBase + "/checkout?order_id=" + order.ID,
		OrderID:     order.ID,
		AmountPaise: order.AmountPaise,
		Currency:    order.Currency,
		Name:        "PayQueue Sandbox Pay",
		Description: "Bus seats · booking " + shortID(bookingID),
		Prefill:     prefill,
		Notes:       map[string]string{"booking_id": bookingID},
	}
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}
