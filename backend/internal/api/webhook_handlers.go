package api

import (
	"errors"
	"io"
	"net/http"

	"github.com/payqueue/busqueue/internal/payment"
	"github.com/payqueue/busqueue/internal/store"
)

// handleWebhook is the authoritative payment convergence point. Security order:
//  1. only the configured gateway's endpoint exists,
//  2. the raw body is authenticated with HMAC before any parsing,
//  3. deliveries are deduplicated by gateway event id,
//  4. the state transition itself is idempotent in Postgres.
func (s *Server) handleWebhook(w http.ResponseWriter, r *http.Request) {
	gatewayName := r.PathValue("gateway")
	gw, ok := s.svc.GatewayFor(r.Context(), gatewayName)
	if !ok {
		writeError(w, r, http.StatusNotFound, "NOT_FOUND", "No such configured gateway endpoint.")
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeError(w, r, http.StatusBadRequest, "INVALID_BODY", "Could not read the webhook body.")
		return
	}
	event, err := gw.VerifyWebhook(r.Context(), raw, r.Header)
	if errors.Is(err, payment.ErrSignatureInvalid) {
		s.log.Warn("webhook signature rejected", "gateway", gatewayName, "remote", s.clientIP(r))
		writeError(w, r, http.StatusUnauthorized, "SIGNATURE_INVALID", "Webhook signature verification failed.")
		return
	}
	if errors.Is(err, payment.ErrUnknownEvent) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ignored"})
		return
	}
	if err != nil {
		writeError(w, r, http.StatusBadRequest, "INVALID_WEBHOOK", "Could not decode the webhook.")
		return
	}

	recorded, err := s.store.RecordWebhookEvent(r.Context(), event.ID, event.Gateway, event.Type, raw)
	if err != nil {
		s.log.Error("record webhook", "err", err, "event_id", event.ID)
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not record the webhook.")
		return
	}
	if !recorded {
		writeJSON(w, http.StatusOK, map[string]any{"status": "duplicate"})
		return
	}

	var applyErr error
	if event.Succeeded() {
		res, err := s.svc.ApplyPaymentSuccess(r.Context(), store.PaymentSuccessInput{
			GatewayOrderID:   event.GatewayOrderID,
			GatewayPaymentID: event.GatewayPaymentID,
			AmountPaise:      event.AmountPaise,
			RawEvent:         raw,
		})
		applyErr = err
		if err == nil {
			s.metrics.Inc("pq_payment_events_total", map[string]string{"result": "success"})
			s.log.Info("payment captured", "order_id", event.GatewayOrderID,
				"booking_id", res.Booking.ID, "completed", res.Completed, "refund", res.NeedsRefund)
		}
	} else {
		res, err := s.svc.ApplyPaymentFailure(r.Context(), store.PaymentFailureInput{
			GatewayOrderID: event.GatewayOrderID,
			Reason:         event.Reason,
			RawEvent:       raw,
		})
		applyErr = err
		if err == nil {
			s.metrics.Inc("pq_payment_events_total", map[string]string{"result": "failed"})
			s.log.Info("payment failed", "order_id", event.GatewayOrderID,
				"booking_id", res.Booking.ID, "released", res.Released)
		}
	}

	if errors.Is(applyErr, store.ErrNotFound) {
		// A valid event for an order this environment does not know about (for
		// example a different tenant's test mode). Acknowledge so the gateway stops
		// retrying; the audit row preserves the payload for support.
		s.log.Warn("webhook for unknown order", "order_id", event.GatewayOrderID)
		writeJSON(w, http.StatusAccepted, map[string]any{"status": "unknown_order"})
		return
	}
	if applyErr != nil {
		s.log.Error("apply webhook", "err", applyErr, "event_id", event.ID, "order_id", event.GatewayOrderID)
		// Remove the dedupe marker so the gateway's retry can be processed. The
		// transition itself is idempotent, so a duplicate apply is harmless.
		_ = s.store.DeleteWebhookEvent(r.Context(), event.ID)
		writeError(w, r, http.StatusInternalServerError, "PROCESSING_FAILED", "Could not apply the payment event.")
		return
	}

	_ = s.store.InsertAudit(r.Context(), "", "", "webhook."+event.Type, map[string]any{
		"event_id": event.ID, "order_id": event.GatewayOrderID, "payment_id": event.GatewayPaymentID,
	})
	writeJSON(w, http.StatusOK, map[string]any{"status": "processed"})
}
