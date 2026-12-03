package api

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/payqueue/busqueue/internal/booking"
	"github.com/payqueue/busqueue/internal/domain"
	"github.com/payqueue/busqueue/internal/queue"
	"github.com/payqueue/busqueue/internal/store"
)

func (s *Server) handleAdminOpenSale(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	trip, err := s.svc.OpenSale(r.Context(), r.PathValue("id"), user.ID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, r, http.StatusNotFound, "TRIP_NOT_FOUND", "That trip does not exist.")
		return
	case errors.Is(err, booking.ErrSoldOut):
		writeError(w, r, http.StatusConflict, "SOLD_OUT", "This trip is already complete.")
		return
	case errors.Is(err, booking.ErrSaleClosed):
		writeError(w, r, http.StatusConflict, "SALE_CLOSED", "This sale is closed.")
		return
	case err != nil:
		s.log.Error("open sale", "err", err)
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not open the sale.")
		return
	}
	s.metrics.Inc("pq_sales_opened_total", nil)
	writeJSON(w, http.StatusOK, map[string]any{"trip": trip})
}

func (s *Server) handleAdminTripMetrics(w http.ResponseWriter, r *http.Request) {
	m, err := s.svc.AdminSnapshot(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, r, http.StatusNotFound, "TRIP_NOT_FOUND", "That trip does not exist.")
		return
	}
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not load metrics.")
		return
	}
	trip, err := s.store.GetTrip(r.Context(), m.TripID)
	if err == nil {
		m.TotalSeats = trip.TotalSeats
	}
	writeJSON(w, http.StatusOK, map[string]any{"metrics": m, "server_time": time.Now().UTC()})
}

func (s *Server) handleAdminMetrics(w http.ResponseWriter, r *http.Request) {
	m, err := s.store.PlatformMetrics(r.Context())
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not load metrics.")
		return
	}
	open, _ := s.store.OpenTripIDs(r.Context())
	var waiting, admitted int64
	for _, id := range open {
		if n, err := s.q.WaitingSize(r.Context(), id); err == nil {
			waiting += n
		}
		if n, err := s.q.AdmittedCount(r.Context(), id); err == nil {
			admitted += n
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"metrics":     m,
		"live":        map[string]any{"open_sales": len(open), "waiting": waiting, "admitted": admitted},
		"server_time": time.Now().UTC(),
	})
}

type demoFillRequest struct {
	Users int `json:"users"`
}

// handleDemoFill creates synthetic riders and joins them to the sale. It exists so the
// dual-queue behaviour can be evaluated quickly without running an external load
// generator; it is disabled unless DEV_MODE=true.
func (s *Server) handleDemoFill(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.DevMode {
		writeError(w, r, http.StatusNotFound, "NOT_FOUND", "No such endpoint.")
		return
	}
	var req demoFillRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, "INVALID_BODY", err.Error())
		return
	}
	if req.Users <= 0 {
		req.Users = 50
	}
	if req.Users > 500 {
		req.Users = 500
	}
	tripID := r.PathValue("id")
	if _, err := s.store.GetTrip(r.Context(), tripID); err != nil {
		writeError(w, r, http.StatusNotFound, "TRIP_NOT_FOUND", "That trip does not exist.")
		return
	}
	hash, err := s.auth.HashPassword("Demo@12345!")
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not prepare demo users.")
		return
	}
	createdUsers := make([]string, 0, req.Users)
	joined := 0
	for i := 0; i < req.Users; i++ {
		var buf [4]byte
		_, _ = rand.Read(buf[:])
		u, err := s.store.CreateUser(r.Context(), store.CreateUserInput{
			Email:              fmt.Sprintf("demo.%d.%s@payqueue.dev", time.Now().UnixNano(), hex.EncodeToString(buf[:])),
			PasswordHash:       hash,
			FullName:           fmt.Sprintf("Demo Rider %02d", i+1),
			Phone:              "+919000000000",
			Role:               domain.RoleUser,
			MaxSeatsPerBooking: s.cfg.MaxSeatsPerUser,
		})
		if err != nil {
			continue
		}
		_, err = s.svc.JoinQueue(r.Context(), tripID, u.ID, booking.JoinRequest{SeatCount: 1})
		if err != nil {
			if errors.Is(err, booking.ErrSoldOut) {
				break
			}
			continue
		}
		joined++
		createdUsers = append(createdUsers, u.ID)
	}
	_ = s.svc.PromoteTrip(r.Context(), tripID)
	admitted := 0
	for _, uid := range createdUsers {
		if b, err := s.store.ActiveBookingForUser(r.Context(), tripID, uid); err == nil &&
			(b.State == domain.BookingSeatHeld || b.State == domain.BookingPaymentPending) {
			admitted++
		}
	}
	s.log.Info("demo fill", "trip_id", tripID, "joined", joined, "admitted", admitted)
	writeJSON(w, http.StatusOK, map[string]any{"joined": joined, "admitted": admitted})
}


type paymentSettingsRequest struct {
	Provider              string  `json:"provider"` // optional, used by /test
	ActiveGateway         string  `json:"active_gateway"`
	BankAccountHolder     string  `json:"bank_account_holder"`
	BankName              string  `json:"bank_name"`
	BankAccountMasked     string  `json:"bank_account_masked"`
	BankIFSC              string  `json:"bank_ifsc"`
	SettlementUPIID       string  `json:"settlement_upi_id"`
	RazorpayKeyID         *string `json:"razorpay_key_id"`
	RazorpayKeySecret     *string `json:"razorpay_key_secret"`
	RazorpayWebhookSecret *string `json:"razorpay_webhook_secret"`
	StripePublishableKey  *string `json:"stripe_publishable_key"`
	StripeSecretKey       *string `json:"stripe_secret_key"`
	StripeWebhookSecret   *string `json:"stripe_webhook_secret"`
	ClearRazorpay         bool    `json:"clear_razorpay"`
	ClearStripe           bool    `json:"clear_stripe"`
}

func (s *Server) handleGetPaymentSettings(w http.ResponseWriter, r *http.Request) {
	ps, err := s.store.GetPaymentSettings(r.Context(), s.cfg.JWTSecret)
	if err != nil {
		s.log.Error("get payment settings", "err", err)
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not load payment settings.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": ps.ToView(s.cfg.PublicBaseURL)})
}

func (s *Server) handleUpdatePaymentSettings(w http.ResponseWriter, r *http.Request) {
	actor := userFrom(r.Context())
	var req paymentSettingsRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, "INVALID_BODY", err.Error())
		return
	}
	saved, err := s.store.SavePaymentSettings(r.Context(), s.cfg.JWTSecret, store.UpdatePaymentSettingsInput{
		ActiveGateway:         req.ActiveGateway,
		BankAccountHolder:     req.BankAccountHolder,
		BankName:              req.BankName,
		BankAccountMasked:     req.BankAccountMasked,
		BankIFSC:              req.BankIFSC,
		SettlementUPIID:       req.SettlementUPIID,
		RazorpayKeyID:         req.RazorpayKeyID,
		RazorpayKeySecret:     req.RazorpayKeySecret,
		RazorpayWebhookSecret: req.RazorpayWebhookSecret,
		StripePublishableKey:  req.StripePublishableKey,
		StripeSecretKey:       req.StripeSecretKey,
		StripeWebhookSecret:   req.StripeWebhookSecret,
		ClearRazorpay:         req.ClearRazorpay,
		ClearStripe:           req.ClearStripe,
		ActorUserID:           actor.ID,
	})
	switch {
	case errors.Is(err, store.ErrConflict):
		writeError(w, r, http.StatusUnprocessableEntity, "INVALID_GATEWAY_SETTINGS", err.Error())
		return
	case err != nil:
		s.log.Error("save payment settings", "err", err)
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not save payment settings.")
		return
	}

	s.svc.InvalidateGatewayCache()
	_ = s.q.PublishRaw(r.Context(), queue.EventChannel("payment_settings"), []byte(`{"event":"updated"}`))
	_ = s.store.InsertAudit(r.Context(), actor.ID, "", "admin.payment_settings_updated", map[string]any{
		"active_gateway": saved.ActiveGateway,
		"bank_name":      saved.BankName,
	})
	writeJSON(w, http.StatusOK, map[string]any{"settings": saved.ToView(s.cfg.PublicBaseURL)})
}

func (s *Server) handleTestPaymentSettings(w http.ResponseWriter, r *http.Request) {
	var req paymentSettingsRequest
	if r.ContentLength > 0 {
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, r, http.StatusBadRequest, "INVALID_BODY", err.Error())
			return
		}
	}
	provider := req.Provider
	if provider == "" {
		provider = req.ActiveGateway
	}
	res, err := s.svc.TestGatewayConnection(r.Context(), provider, store.UpdatePaymentSettingsInput{
		RazorpayKeyID:     req.RazorpayKeyID,
		RazorpayKeySecret: req.RazorpayKeySecret,
		StripeSecretKey:   req.StripeSecretKey,
	})
	if err != nil {
		writeError(w, r, http.StatusBadGateway, "GATEWAY_TEST_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}


type demoResetRequest struct {
	FullTripReset bool `json:"full_trip_reset"`
}

func (s *Server) handleResetTripDemo(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.DevMode {
		writeError(w, r, http.StatusNotFound, "NOT_FOUND", "No such endpoint.")
		return
	}
	actor := userFrom(r.Context())
	var req demoResetRequest
	if r.ContentLength > 0 {
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, r, http.StatusBadRequest, "INVALID_BODY", err.Error())
			return
		}
	}
	res, err := s.svc.ResetDemo(r.Context(), r.PathValue("id"), req.FullTripReset, actor.ID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, r, http.StatusNotFound, "TRIP_NOT_FOUND", "That trip does not exist.")
		return
	case err != nil:
		s.log.Error("reset trip demo", "err", err)
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not reset demo bookings.")
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleResetAllDemo(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.DevMode {
		writeError(w, r, http.StatusNotFound, "NOT_FOUND", "No such endpoint.")
		return
	}
	actor := userFrom(r.Context())
	res, err := s.svc.ResetDemo(r.Context(), "", false, actor.ID)
	if err != nil {
		s.log.Error("reset all demo", "err", err)
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not reset demo bookings.")
		return
	}
	writeJSON(w, http.StatusOK, res)
}
