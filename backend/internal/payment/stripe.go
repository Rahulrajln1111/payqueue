package payment

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const stripeWebhookTolerance = 5 * time.Minute

// StripeGateway implements payment.Gateway against Stripe's Checkout Sessions +
// Refunds REST APIs and verifies Stripe-Signature (t=...,v1=...) webhooks.
//
//	CreateOrder:   POST /v1/checkout/sessions (form-encoded, Idempotency-Key header)
//	Refund:        POST /v1/refunds (payment_intent = pi_...)
//	Status:        GET  /v1/checkout/sessions/{cs_id}
//	VerifyWebhook: Stripe-Signature: t=<unix>,v1=<hex HMAC-SHA256(t + "." + body)>
type StripeGateway struct {
	SecretKey      string
	PublishableKey string
	WebhookSecret  string
	PublicBaseURL  string
	APIBase        string
	HTTP           *http.Client

	mu   sync.RWMutex
	urls map[string]string // session_id -> hosted checkout url cache for retries
}

func NewStripeGateway(secretKey, publishableKey, webhookSecret, publicBaseURL, apiBase string) *StripeGateway {
	if apiBase == "" {
		apiBase = "https://api.stripe.com"
	}
	if publicBaseURL == "" {
		publicBaseURL = "http://localhost:8080"
	}
	return &StripeGateway{
		SecretKey:      secretKey,
		PublishableKey: publishableKey,
		WebhookSecret:  webhookSecret,
		PublicBaseURL:  strings.TrimRight(publicBaseURL, "/"),
		APIBase:        strings.TrimRight(apiBase, "/"),
		HTTP:           &http.Client{Timeout: 15 * time.Second},
		urls:           make(map[string]string),
	}
}

func (g *StripeGateway) Name() string { return "stripe" }

func (g *StripeGateway) CreateOrder(ctx context.Context, req OrderRequest) (*Order, error) {
	currency := strings.ToLower(req.Currency)
	if currency == "" {
		currency = "inr"
	}
	bookingID := req.Receipt
	successURL := fmt.Sprintf("%s/bookings/%s?stripe_session_id={CHECKOUT_SESSION_ID}", g.PublicBaseURL, bookingID)
	cancelURL := fmt.Sprintf("%s/bookings/%s", g.PublicBaseURL, bookingID)

	form := url.Values{}
	form.Set("mode", "payment")
	form.Set("success_url", successURL)
	form.Set("cancel_url", cancelURL)
	form.Set("client_reference_id", bookingID)
	form.Set("line_items[0][quantity]", "1")
	form.Set("line_items[0][price_data][currency]", currency)
	form.Set("line_items[0][price_data][unit_amount]", strconv.FormatInt(req.AmountPaise, 10))
	form.Set("line_items[0][price_data][product_data][name]", "PayQueue Bus Ticket ("+shortID(bookingID)+")")
	for k, v := range req.Notes {
		form.Set("metadata["+k+"]", v)
		form.Set("payment_intent_data[metadata]["+k+"]", v)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		g.APIBase+"/v1/checkout/sessions", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Authorization", "Bearer "+g.SecretKey)
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if req.IdempotencyKey != "" {
		httpReq.Header.Set("Idempotency-Key", req.IdempotencyKey)
	}

	resp, err := g.HTTP.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("stripe create checkout session: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("stripe create checkout session: status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var out struct {
		ID          string `json:"id"`
		URL         string `json:"url"`
		AmountTotal int64  `json:"amount_total"`
		Currency    string `json:"currency"`
		Status      string `json:"status"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("stripe decode session: %w", err)
	}
	if out.ID == "" {
		return nil, fmt.Errorf("stripe returned empty session id")
	}
	if out.AmountTotal == 0 {
		out.AmountTotal = req.AmountPaise
	}
	if out.URL != "" {
		g.rememberURL(out.ID, out.URL)
	}
	return &Order{
		ID:          out.ID,
		AmountPaise: out.AmountTotal,
		Currency:    strings.ToUpper(out.Currency),
		Status:      out.Status,
		CheckoutURL: out.URL,
	}, nil
}

func (g *StripeGateway) Refund(ctx context.Context, gatewayPaymentID string, amountPaise int64, reason string) (*RefundResult, error) {
	form := url.Values{}
	form.Set("payment_intent", gatewayPaymentID)
	if amountPaise > 0 {
		form.Set("amount", strconv.FormatInt(amountPaise, 10))
	}
	if reason != "" {
		form.Set("metadata[reason]", reason)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		g.APIBase+"/v1/refunds", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Authorization", "Bearer "+g.SecretKey)
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := g.HTTP.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("stripe refund: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("stripe refund: status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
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

func (g *StripeGateway) VerifyWebhook(_ context.Context, raw []byte, headers http.Header) (*NormalizedEvent, error) {
	if !VerifyStripeSignature(raw, headers.Get("Stripe-Signature"), g.WebhookSecret, time.Now()) {
		return nil, ErrSignatureInvalid
	}
	var payload struct {
		ID   string `json:"id"`
		Type string `json:"type"`
		Data struct {
			Object struct {
				ID            string            `json:"id"`
				Object        string            `json:"object"`
				PaymentIntent string            `json:"payment_intent"`
				AmountTotal   int64             `json:"amount_total"`
				Amount        int64             `json:"amount"`
				Currency      string            `json:"currency"`
				PaymentStatus string            `json:"payment_status"`
				Metadata      map[string]string `json:"metadata"`
				LastError     struct {
					Message string `json:"message"`
				} `json:"last_payment_error"`
			} `json:"object"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("decode stripe webhook: %w", err)
	}
	if payload.ID == "" {
		return nil, ErrUnknownEvent
	}
	obj := payload.Data.Object
	amount := obj.AmountTotal
	if amount == 0 {
		amount = obj.Amount
	}

	ev := &NormalizedEvent{
		ID:               payload.ID,
		Gateway:          g.Name(),
		GatewayOrderID:   obj.ID,
		GatewayPaymentID: firstNonEmpty(obj.PaymentIntent, obj.ID),
		AmountPaise:      amount,
		Currency:         strings.ToUpper(obj.Currency),
		Reason:           obj.LastError.Message,
		Raw:              raw,
	}

	switch payload.Type {
	case "checkout.session.completed", "checkout.session.async_payment_succeeded":
		if ev.GatewayOrderID == "" {
			return nil, ErrUnknownEvent
		}
		ev.Type = "payment.succeeded"
	case "checkout.session.expired", "checkout.session.async_payment_failed":
		if ev.GatewayOrderID == "" {
			return nil, ErrUnknownEvent
		}
		ev.Type = "payment.failed"
		if ev.Reason == "" {
			ev.Reason = "Stripe Checkout session expired or failed."
		}
	default:
		return nil, ErrUnknownEvent
	}
	return ev, nil
}

// VerifyStripeSignature validates Stripe's t=<unix_ts>,v1=<hmac_hex> header against raw body.
func VerifyStripeSignature(raw []byte, header, secret string, now time.Time) bool {
	if header == "" || secret == "" {
		return false
	}
	var tsStr string
	var sigs []string
	for _, part := range strings.Split(header, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch k {
		case "t":
			tsStr = v
		case "v1":
			sigs = append(sigs, v)
		}
	}
	if tsStr == "" || len(sigs) == 0 {
		return false
	}
	tsUnix, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return false
	}
	skew := now.Sub(time.Unix(tsUnix, 0))
	if skew < 0 {
		skew = -skew
	}
	if skew > stripeWebhookTolerance {
		return false
	}

	signedPayload := make([]byte, 0, len(tsStr)+1+len(raw))
	signedPayload = append(signedPayload, tsStr...)
	signedPayload = append(signedPayload, '.')
	signedPayload = append(signedPayload, raw...)
	expected := hmacSHA256([]byte(secret), signedPayload)

	for _, sig := range sigs {
		if hmacEqualHex(expected, sig) {
			return true
		}
	}
	return false
}

func (g *StripeGateway) Status(ctx context.Context, gatewayOrderID string) (string, string, int64, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet,
		g.APIBase+"/v1/checkout/sessions/"+url.PathEscape(gatewayOrderID), nil)
	if err != nil {
		return "", "", 0, err
	}
	httpReq.Header.Set("Authorization", "Bearer "+g.SecretKey)
	resp, err := g.HTTP.Do(httpReq)
	if err != nil {
		return "", "", 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "unknown", "", 0, nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return "", "", 0, fmt.Errorf("stripe session status %d", resp.StatusCode)
	}
	var out struct {
		ID            string `json:"id"`
		URL           string `json:"url"`
		Status        string `json:"status"`
		PaymentStatus string `json:"payment_status"`
		PaymentIntent string `json:"payment_intent"`
		AmountTotal   int64  `json:"amount_total"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", "", 0, err
	}
	if out.URL != "" {
		g.rememberURL(out.ID, out.URL)
	}
	if out.PaymentStatus == "paid" {
		return "paid", firstNonEmpty(out.PaymentIntent, out.ID), out.AmountTotal, nil
	}
	if out.Status == "expired" {
		return "failed", firstNonEmpty(out.PaymentIntent, out.ID), out.AmountTotal, nil
	}
	return "pending", out.PaymentIntent, out.AmountTotal, nil
}

func (g *StripeGateway) Checkout(order *Order, bookingID string, prefill map[string]string) CheckoutConfig {
	checkoutURL := order.CheckoutURL
	if checkoutURL == "" {
		checkoutURL = g.lookupURL(order.ID)
	}
	return CheckoutConfig{
		Type:        "stripe",
		Gateway:     g.Name(),
		CheckoutURL: checkoutURL,
		KeyID:       g.PublishableKey,
		OrderID:     order.ID,
		AmountPaise: order.AmountPaise,
		Currency:    order.Currency,
		Name:        "PayQueue Bus",
		Description: "Bus seats · booking " + shortID(bookingID),
		Prefill:     prefill,
		Notes:       map[string]string{"booking_id": bookingID},
		ThemeColor:  "#635bff",
	}
}

func (g *StripeGateway) rememberURL(id, u string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.urls) > 10_000 {
		g.urls = make(map[string]string)
	}
	g.urls[id] = u
}

func (g *StripeGateway) lookupURL(id string) string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.urls[id]
}
