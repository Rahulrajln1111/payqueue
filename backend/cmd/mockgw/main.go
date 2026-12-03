// Command mockgw is a sandbox payment service provider. It mirrors the shape of a
// real PSP: authenticated server-side order creation, a hosted interactive checkout
// page, signed asynchronous webhooks, refunds, and an order status endpoint for
// reconciliation. It is for local development and demos only.
package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	_ "embed"
)

//go:embed checkout.html
var checkoutHTML []byte

type order struct {
	ID             string            `json:"id"`
	Amount         int64             `json:"amount"`
	RefundedAmount int64             `json:"refunded_amount,omitempty"`
	Currency       string            `json:"currency"`
	Receipt        string            `json:"receipt,omitempty"`
	Notes          map[string]string `json:"notes,omitempty"`
	Status         string            `json:"status"`
	PaymentID      string            `json:"payment_id,omitempty"`
	Method         string            `json:"method,omitempty"`
	FailureReason  string            `json:"failure_reason,omitempty"`
	CreatedAt      time.Time         `json:"created_at"`
	UpdatedAt      time.Time         `json:"updated_at"`
}

type app struct {
	mu        sync.Mutex
	orders    map[string]*order
	byPayment map[string]*order
	apiURL    string
	secret    string
	keyID     string
	keySecret string
	http      *http.Client
	log       *slog.Logger
}

var (
	upiRE = regexp.MustCompile(`^[A-Za-z0-9._-]{2,}@[A-Za-z]{2,}$`)
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	addr := env("MOCKGW_ADDR", ":8081")
	a := &app{
		orders:    map[string]*order{},
		byPayment: map[string]*order{},
		apiURL:    strings.TrimRight(env("MOCKGW_API_URL", "http://localhost:8080"), "/"),
		secret:    env("MOCKGW_WEBHOOK_SECRET", "whsec_mock_dev_secret_change_me"),
		keyID:     env("MOCKGW_KEY_ID", "rzp_test_mock_key"),
		keySecret: env("MOCKGW_KEY_SECRET", "mock_secret_key_dev"),
		http:      &http.Client{Timeout: 10 * time.Second},
		log:       log,
	}
	if len(a.secret) < 16 {
		log.Error("MOCKGW_WEBHOOK_SECRET must be at least 16 characters")
		os.Exit(1)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]string{"status": "ok", "service": "payqueue-sandbox-psp"})
	})
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<html><body style="font-family:system-ui;padding:40px">
<h1>PayQueue Sandbox PSP</h1><p>Hosted checkout endpoint: <code>/checkout?order_id=…</code></p>
<p>Health: <a href="/healthz">/healthz</a></p></body></html>`)
	})
	mux.HandleFunc("GET /checkout", a.handleCheckoutPage)
	mux.HandleFunc("GET /api/checkout/{id}", a.handlePublicOrder)
	mux.HandleFunc("POST /api/orders", a.handleCreateOrder)
	mux.HandleFunc("GET /api/orders/{id}", a.handleGetOrder)
	mux.HandleFunc("POST /api/orders/{id}/pay", a.handlePay)
	mux.HandleFunc("POST /api/orders/{id}/late-capture", a.handleLateCapture)
	mux.HandleFunc("POST /api/refunds", a.handleRefund)

	srv := &http.Server{
		Addr:              addr,
		Handler:           a.cors(mux),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		log.Info("sandbox psp listening", "addr", addr, "api", a.apiURL)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("sandbox psp failed", "err", err)
			os.Exit(1)
		}
	}()
	<-ctx.Done()
	shutdown, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdown)
}

func (a *app) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		// The hosted page is embedded in the merchant app; allow that framing.
		w.Header().Set("Content-Security-Policy", "frame-ancestors *")
		next.ServeHTTP(w, r)
	})
}

func (a *app) handleCheckoutPage(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("order_id") == "" {
		http.Error(w, "order_id is required", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(checkoutHTML)
}

func (a *app) handlePublicOrder(w http.ResponseWriter, r *http.Request) {
	o, ok := a.get(r.PathValue("id"))
	if !ok {
		writeError(w, 404, "ORDER_NOT_FOUND", "Unknown order.")
		return
	}
	writeJSON(w, 200, map[string]any{
		"id": o.ID, "amount": o.Amount, "currency": o.Currency, "status": o.Status,
		"payment_id": o.PaymentID, "method": o.Method, "failure_reason": o.FailureReason,
		"created_at": o.CreatedAt, "merchant": "PayQueue Bus",
	})
}

func (a *app) authenticated(r *http.Request) bool {
	kOK := subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Gateway-Key")), []byte(a.keyID)) == 1
	sOK := subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Gateway-Secret")), []byte(a.keySecret)) == 1
	return kOK && sOK
}

type createOrderRequest struct {
	Amount   int64             `json:"amount"`
	Currency string            `json:"currency"`
	Receipt  string            `json:"receipt"`
	Notes    map[string]string `json:"notes"`
}

func (a *app) handleCreateOrder(w http.ResponseWriter, r *http.Request) {
	if !a.authenticated(r) {
		writeError(w, 401, "BAD_KEY", "Invalid API credentials.")
		return
	}
	var req createOrderRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
		writeError(w, 400, "INVALID_BODY", "Invalid JSON.")
		return
	}
	if req.Amount < 100 {
		writeError(w, 422, "INVALID_AMOUNT", "Amount must be at least 100 paise.")
		return
	}
	if req.Currency == "" {
		req.Currency = "INR"
	}
	now := time.Now().UTC()
	o := &order{
		ID: "order_" + randHex(10), Amount: req.Amount, Currency: req.Currency,
		Receipt: req.Receipt, Notes: req.Notes, Status: "created", CreatedAt: now, UpdatedAt: now,
	}
	a.mu.Lock()
	a.orders[o.ID] = o
	a.mu.Unlock()
	a.log.Info("order created", "order_id", o.ID, "amount", o.Amount, "receipt", o.Receipt)
	writeJSON(w, 200, map[string]any{
		"id": o.ID, "entity": "order", "amount": o.Amount, "amount_due": o.Amount,
		"currency": o.Currency, "receipt": o.Receipt, "status": o.Status,
		"created_at": o.CreatedAt.Unix(),
	})
}

func (a *app) handleGetOrder(w http.ResponseWriter, r *http.Request) {
	if !a.authenticated(r) {
		writeError(w, 401, "BAD_KEY", "Invalid API credentials.")
		return
	}
	o, ok := a.get(r.PathValue("id"))
	if !ok {
		writeError(w, 404, "ORDER_NOT_FOUND", "Unknown order.")
		return
	}
	a.mu.Lock()
	out := *o
	a.mu.Unlock()
	writeJSON(w, 200, out)
}

type payRequest struct {
	Method     string `json:"method"`
	Scenario   string `json:"scenario"`
	VPA        string `json:"vpa"`
	CardNumber string `json:"card_number"`
	CardExpiry string `json:"card_expiry"`
	CardCVV    string `json:"card_cvv"`
	CardName   string `json:"card_name"`
	Bank       string `json:"bank"`
	Wallet     string `json:"wallet"`
}

func (a *app) handlePay(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	o, ok := a.get(id)
	if !ok {
		writeError(w, 404, "ORDER_NOT_FOUND", "Unknown order.")
		return
	}
	var req payRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
		writeError(w, 400, "INVALID_BODY", "Invalid JSON.")
		return
	}
	if o.Status == "captured" {
		writeError(w, 409, "ALREADY_PAID", "This order is already paid.")
		return
	}

	scenario := req.Scenario
	if scenario == "" {
		scenario = "success"
	}
	switch scenario {
	case "success", "declined", "insufficient", "timeout":
	default:
		writeError(w, 422, "INVALID_SCENARIO", "Unknown scenario.")
		return
	}

	if field, msg := validatePayment(req); field != "" {
		writeErrorField(w, 422, "INVALID_PAYMENT_DETAILS", msg, field)
		return
	}

	time.Sleep(700 * time.Millisecond)

	switch scenario {
	case "timeout":
		a.mu.Lock()
		o.Status = "pending"
		o.Method = req.Method
		o.UpdatedAt = time.Now().UTC()
		a.mu.Unlock()
		a.log.Warn("payment pending (no webhook sent)", "order_id", o.ID)
		writeJSON(w, 202, map[string]any{"status": "pending", "order_id": o.ID,
			"message": "The issuer has not confirmed yet."})
		return
	}

	status := "captured"
	reason := ""
	eventType := "payment.captured"
	switch scenario {
	case "declined":
		status, reason, eventType = "failed", "Payment declined by the issuing bank.", "payment.failed"
	case "insufficient":
		status, reason, eventType = "failed", "Insufficient funds in the selected account.", "payment.failed"
	}
	// Deterministic test triggers that mirror real sandbox cards.
	if req.Method == "card" && strings.HasSuffix(digitsOnly(req.CardNumber), "0002") {
		status, reason, eventType = "failed", "Card declined by the issuing bank (test card).", "payment.failed"
	}
	if req.Method == "upi" && strings.HasPrefix(strings.ToLower(req.VPA), "fail@") {
		status, reason, eventType = "failed", "UPI collect request was declined.", "payment.failed"
	}

	paymentID := "pay_" + randHex(10)
	a.mu.Lock()
	o.Status = status
	o.PaymentID = paymentID
	o.Method = req.Method
	o.FailureReason = reason
	o.UpdatedAt = time.Now().UTC()
	a.byPayment[paymentID] = o
	a.mu.Unlock()
	a.log.Info("payment attempt", "order_id", o.ID, "payment_id", paymentID,
		"status", status, "method", req.Method, "scenario", scenario)

	go a.deliverWebhook(o.ID, paymentID, eventType, reason)

	writeJSON(w, 200, map[string]any{
		"status": status, "order_id": o.ID, "payment_id": paymentID,
		"failure_reason": reason, "method": req.Method,
	})
}

// handleLateCapture marks a pending order as captured and sends the success webhook.
// It exists so the "payment arrives after the hold expired" path (auto-refund) can be
// demonstrated without waiting for a real bank.
func (a *app) handleLateCapture(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	o, ok := a.get(id)
	if !ok {
		writeError(w, 404, "ORDER_NOT_FOUND", "Unknown order.")
		return
	}
	a.mu.Lock()
	if o.Status == "captured" {
		a.mu.Unlock()
		writeJSON(w, 200, map[string]any{"status": "captured", "payment_id": o.PaymentID})
		return
	}
	if o.PaymentID == "" {
		o.PaymentID = "pay_" + randHex(10)
	}
	o.Status = "captured"
	o.FailureReason = ""
	o.UpdatedAt = time.Now().UTC()
	o.Method = "upi"
	a.byPayment[o.PaymentID] = o
	paymentID := o.PaymentID
	a.mu.Unlock()
	a.log.Warn("late capture simulated", "order_id", o.ID, "payment_id", paymentID)
	go a.deliverWebhook(o.ID, paymentID, "payment.captured", "")
	writeJSON(w, 200, map[string]any{"status": "captured", "payment_id": paymentID})
}

func (a *app) handleRefund(w http.ResponseWriter, r *http.Request) {
	if !a.authenticated(r) {
		writeError(w, 401, "BAD_KEY", "Invalid API credentials.")
		return
	}
	var req struct {
		PaymentID string `json:"payment_id"`
		Amount    int64  `json:"amount"`
		Reason    string `json:"reason"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
		writeError(w, 400, "INVALID_BODY", "Invalid JSON.")
		return
	}
	a.mu.Lock()
	o, ok := a.byPayment[req.PaymentID]
	if ok && o.Status == "failed" {
		a.mu.Unlock()
		writeError(w, 404, "PAYMENT_NOT_FOUND", "No captured payment with that id.")
		return
	}
	amount := req.Amount
	if ok {
		if amount == 0 {
			amount = o.Amount - o.RefundedAmount
		}
		if amount+o.RefundedAmount > o.Amount {
			a.mu.Unlock()
			writeError(w, 422, "INVALID_AMOUNT", "Refund exceeds the captured amount.")
			return
		}
		o.RefundedAmount += amount
		if o.RefundedAmount >= o.Amount {
			o.Status = "refunded"
		}
		o.UpdatedAt = time.Now().UTC()
	} else if !strings.HasPrefix(req.PaymentID, "pay_") {
		a.mu.Unlock()
		writeError(w, 404, "PAYMENT_NOT_FOUND", "No captured payment with that id.")
		return
	}
	a.mu.Unlock()
	refundID := "rfnd_" + randHex(10)
	a.log.Info("refund processed", "payment_id", req.PaymentID, "refund_id", refundID, "amount", amount)
	writeJSON(w, 200, map[string]any{
		"id": refundID, "entity": "refund", "payment_id": req.PaymentID,
		"amount": amount, "status": "processed", "speed_processed": "normal",
		"notes": map[string]string{"reason": req.Reason},
	})
}

func validatePayment(req payRequest) (field, message string) {
	switch req.Method {
	case "upi":
		vpa := strings.TrimSpace(req.VPA)
		if vpa == "" {
			return "vpa", "Enter your UPI ID."
		}
		if !upiRE.MatchString(vpa) {
			return "vpa", "That does not look like a UPI ID (example: rider@okhdfc)."
		}
	case "card":
		number := digitsOnly(req.CardNumber)
		if len(number) < 13 || len(number) > 19 || !luhn(number) {
			return "card_number", "Enter a valid card number."
		}
		exp := strings.TrimSpace(req.CardExpiry)
		if len(exp) != 5 || exp[2] != '/' {
			return "card_expiry", "Use MM/YY."
		}
		month, err1 := strconv.Atoi(exp[:2])
		year, err2 := strconv.Atoi(exp[3:])
		if err1 != nil || err2 != nil || month < 1 || month > 12 {
			return "card_expiry", "Use a valid expiry date."
		}
		now := time.Now()
		expiry := time.Date(2000+year, time.Month(month)+1, 1, 0, 0, 0, 0, time.UTC)
		if expiry.Before(now) {
			return "card_expiry", "This card has expired."
		}
		cvv := strings.TrimSpace(req.CardCVV)
		if len(cvv) < 3 || len(cvv) > 4 || digitsOnly(cvv) != cvv {
			return "card_cvv", "CVV must be 3 or 4 digits."
		}
		if strings.TrimSpace(req.CardName) == "" {
			return "card_name", "Enter the name printed on the card."
		}
	case "netbanking":
		if strings.TrimSpace(req.Bank) == "" {
			return "bank", "Choose your bank."
		}
	case "wallet":
		if strings.TrimSpace(req.Wallet) == "" {
			return "wallet", "Choose a wallet."
		}
	default:
		return "method", "Choose a payment method."
	}
	return "", ""
}

func (a *app) deliverWebhook(orderID, paymentID, eventType, reason string) {
	o, ok := a.get(orderID)
	if !ok {
		return
	}
	payload := map[string]any{
		"id":         "evt_" + randHex(12),
		"type":       eventType,
		"created_at": time.Now().Unix(),
		"data": map[string]any{
			"order_id": o.ID, "payment_id": paymentID, "amount": o.Amount,
			"currency": o.Currency, "status": strings.TrimPrefix(eventType, "payment."),
			"method": o.Method, "error_description": reason, "receipt": o.Receipt,
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	mac := hmac.New(sha256.New, []byte(a.secret))
	mac.Write(raw)
	signature := hex.EncodeToString(mac.Sum(nil))

	backoff := 300 * time.Millisecond
	for attempt := 1; attempt <= 5; attempt++ {
		req, err := http.NewRequest(http.MethodPost,
			a.apiURL+"/api/v1/webhooks/payments/mock", strings.NewReader(string(raw)))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Payqueue-Signature", signature)
		req.Header.Set("X-Payqueue-Event-Id", payload["id"].(string))
		resp, err := a.http.Do(req)
		if err == nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				a.log.Info("webhook delivered", "order_id", orderID, "event", eventType,
					"attempt", attempt, "response", strings.TrimSpace(string(body)))
				return
			}
			a.log.Warn("webhook rejected", "order_id", orderID, "status", resp.StatusCode,
				"attempt", attempt)
		} else {
			a.log.Warn("webhook delivery failed", "err", err, "attempt", attempt)
		}
		time.Sleep(backoff)
		backoff *= 2
	}
	a.log.Error("webhook abandoned after retries", "order_id", orderID)
}

func (a *app) get(id string) (*order, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	o, ok := a.orders[id]
	return o, ok
}

func digitsOnly(v string) string {
	var b strings.Builder
	for _, r := range v {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func luhn(number string) bool {
	sum := 0
	double := false
	for i := len(number) - 1; i >= 0; i-- {
		d := int(number[i] - '0')
		if double {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		double = !double
	}
	return sum%10 == 0
}

type apiErrorBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Field   string `json:"field,omitempty"`
	} `json:"error"`
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeErrorField(w, status, code, message, "")
}

func writeErrorField(w http.ResponseWriter, status int, code, message, field string) {
	var body apiErrorBody
	body.Error.Code = code
	body.Error.Message = message
	body.Error.Field = field
	writeJSON(w, status, body)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func randHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}
