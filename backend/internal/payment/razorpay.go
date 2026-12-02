package payment

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// RazorpayGateway is the production PSP adapter.
//
//	Orders:   POST /v1/orders                      (Basic auth key_id:key_secret, amount in paise)
//	Refunds:  POST /v1/payments/{payment_id}/refund
//	Status:   GET  /v1/orders/{order_id}/payments
//	Webhooks: X-Razorpay-Signature = hex HMAC-SHA256(raw body, webhook secret)
//	          X-Razorpay-Event-Id deduplicates retried deliveries.
//
// Checkout is the client-side Razorpay Checkout with the server-created order_id;
// the browser returns razorpay_order_id|razorpay_payment_id|razorpay_signature and
// the signature is verified server-side in VerifyCheckoutSignature.
type RazorpayGateway struct {
	KeyID         string
	KeySecret     string
	WebhookSecret string
	APIBase       string
	HTTP          *http.Client
}

func NewRazorpayGateway(keyID, keySecret, webhookSecret, apiBase string) *RazorpayGateway {
	if apiBase == "" {
		apiBase = "https://api.razorpay.com"
	}
	return &RazorpayGateway{
		KeyID:         keyID,
		KeySecret:     keySecret,
		WebhookSecret: webhookSecret,
		APIBase:       strings.TrimRight(apiBase, "/"),
		HTTP:          &http.Client{Timeout: 15 * time.Second},
	}
}

func (g *RazorpayGateway) Name() string { return "razorpay" }

func (g *RazorpayGateway) CreateOrder(ctx context.Context, req OrderRequest) (*Order, error) {
	payload := map[string]any{
		"amount":   req.AmountPaise,
		"currency": req.Currency,
		"receipt":  req.Receipt,
		"notes":    req.Notes,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, g.APIBase+"/v1/orders", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	httpReq.SetBasicAuth(g.KeyID, g.KeySecret)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := g.HTTP.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("razorpay create order: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("razorpay create order: status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out struct {
		ID       string `json:"id"`
		Amount   int64  `json:"amount"`
		Currency string `json:"currency"`
		Status   string `json:"status"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("razorpay create order decode: %w", err)
	}
	if out.ID == "" {
		return nil, fmt.Errorf("razorpay create order: empty order id")
	}
	return &Order{ID: out.ID, AmountPaise: out.Amount, Currency: out.Currency, Status: out.Status}, nil
}

func (g *RazorpayGateway) Refund(ctx context.Context, gatewayPaymentID string, amountPaise int64, reason string) (*RefundResult, error) {
	raw, _ := json.Marshal(map[string]any{
		"amount": amountPaise,
		"speed":  "optimum",
		"notes":  map[string]string{"reason": reason},
	})
	url := g.APIBase + "/v1/payments/" + gatewayPaymentID + "/refund"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	httpReq.SetBasicAuth(g.KeyID, g.KeySecret)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := g.HTTP.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("razorpay refund: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("razorpay refund: status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	return &RefundResult{RefundID: out.ID, Status: out.Status}, nil
}

func (g *RazorpayGateway) VerifyWebhook(_ context.Context, raw []byte, headers http.Header) (*NormalizedEvent, error) {
	if !VerifyHMAC(raw, headers.Get("X-Razorpay-Signature"), g.WebhookSecret) {
		return nil, ErrSignatureInvalid
	}
	var payload struct {
		Event   string `json:"event"`
		Payload struct {
			Payment struct {
				Entity struct {
					ID               string `json:"id"`
					OrderID          string `json:"order_id"`
					Amount           int64  `json:"amount"`
					Currency         string `json:"currency"`
					Status           string `json:"status"`
					ErrorDescription string `json:"error_description"`
				} `json:"entity"`
			} `json:"payment"`
			Order struct {
				Entity struct {
					ID     string `json:"id"`
					Amount int64  `json:"amount"`
					Status string `json:"status"`
				} `json:"entity"`
			} `json:"order"`
		} `json:"payload"`
		CreatedAt int64 `json:"created_at"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("decode razorpay webhook: %w", err)
	}
	payment := payload.Payload.Payment.Entity
	order := payload.Payload.Order.Entity

	eventID := headers.Get("X-Razorpay-Event-Id")
	if eventID == "" {
		eventID = fmt.Sprintf("rzp_%s_%s_%d", payload.Event, firstNonEmpty(payment.ID, order.ID), payload.CreatedAt)
	}
	event := &NormalizedEvent{
		ID:               eventID,
		Gateway:          g.Name(),
		GatewayOrderID:   firstNonEmpty(payment.OrderID, order.ID),
		GatewayPaymentID: payment.ID,
		AmountPaise:      payment.Amount,
		Currency:         payment.Currency,
		Reason:           payment.ErrorDescription,
		Raw:              raw,
	}
	if event.GatewayOrderID == "" {
		return nil, ErrUnknownEvent
	}
	switch payload.Event {
	case "payment.captured", "order.paid":
		event.Type = "payment.succeeded"
		if event.AmountPaise == 0 {
			event.AmountPaise = order.Amount
		}
	case "payment.failed":
		event.Type = "payment.failed"
	default:
		return nil, ErrUnknownEvent
	}
	return event, nil
}

// VerifyCheckoutSignature validates the signature the browser returns from Checkout:
//
//	HMAC-SHA256(order_id + "|" + razorpay_payment_id, key_secret) == razorpay_signature
//
// The order id used here must be the one stored server-side, never the value echoed
// back by the browser.
func VerifyCheckoutSignature(orderID, paymentID, signature, keySecret string) bool {
	if orderID == "" || paymentID == "" || signature == "" {
		return false
	}
	mac := hmacSHA256([]byte(keySecret), []byte(orderID+"|"+paymentID))
	return hmacEqualHex(mac, signature)
}

func (g *RazorpayGateway) Status(ctx context.Context, gatewayOrderID string) (string, string, int64, error) {
	url := g.APIBase + "/v1/orders/" + gatewayOrderID + "/payments"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", "", 0, err
	}
	httpReq.SetBasicAuth(g.KeyID, g.KeySecret)
	resp, err := g.HTTP.Do(httpReq)
	if err != nil {
		return "", "", 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "unknown", "", 0, nil
	}
	var out struct {
		Items []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Amount int64  `json:"amount"`
		} `json:"items"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return "", "", 0, err
	}
	for _, item := range out.Items {
		if item.Status == "captured" {
			return "captured", item.ID, item.Amount, nil
		}
	}
	for _, item := range out.Items {
		if item.Status == "authorized" {
			return "authorized", item.ID, item.Amount, nil
		}
	}
	if len(out.Items) > 0 {
		return "failed", out.Items[0].ID, out.Items[0].Amount, nil
	}
	return "created", "", 0, nil
}

func (g *RazorpayGateway) Checkout(order *Order, bookingID string, prefill map[string]string) CheckoutConfig {
	return CheckoutConfig{
		Type:        "razorpay",
		Gateway:     g.Name(),
		KeyID:       g.KeyID,
		OrderID:     order.ID,
		AmountPaise: order.AmountPaise,
		Currency:    order.Currency,
		Name:        "PayQueue Bus",
		Description: "Bus seats · booking " + shortID(bookingID),
		Prefill:     prefill,
		Notes:       map[string]string{"booking_id": bookingID},
		ThemeColor:  "#0f766e",
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
