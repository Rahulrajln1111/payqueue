package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/payqueue/busqueue/internal/domain"
	"github.com/payqueue/busqueue/internal/store"
)

func (s *Server) handleListTrips(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	filter := store.TripFilter{
		Origin:      q.Get("from"),
		Destination: q.Get("to"),
		Date:        q.Get("date"),
	}
	if status := q.Get("status"); status != "" {
		filter.Status = domain.TripStatus(status)
	}
	trips, err := s.store.ListTrips(r.Context(), filter)
	if err != nil {
		s.log.Error("list trips", "err", err)
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not load trips.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"trips":       trips,
		"server_time": time.Now().UTC(),
	})
}

func (s *Server) handleGetTrip(w http.ResponseWriter, r *http.Request) {
	trip, err := s.store.GetTrip(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, r, http.StatusNotFound, "TRIP_NOT_FOUND", "That trip does not exist.")
		return
	}
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not load the trip.")
		return
	}
	seats, err := s.store.ListSeats(r.Context(), trip.ID)
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not load the seat map.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"trip":        trip,
		"seats":       seats,
		"server_time": time.Now().UTC(),
		"gateway":     s.svc.ActiveGateway(r.Context()).Name(),
	})
}

func (s *Server) handleSeats(w http.ResponseWriter, r *http.Request) {
	tripID := r.PathValue("id")
	if _, err := s.store.GetTrip(r.Context(), tripID); errors.Is(err, store.ErrNotFound) {
		writeError(w, r, http.StatusNotFound, "TRIP_NOT_FOUND", "That trip does not exist.")
		return
	} else if err != nil {
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not load the trip.")
		return
	}
	seats, err := s.store.ListSeats(r.Context(), tripID)
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not load the seat map.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"seats": seats, "server_time": time.Now().UTC()})
}

func (s *Server) handleMeta(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"service":     "payqueue",
		"gateway":     s.svc.ActiveGateway(r.Context()).Name(),
		"dev_mode":    s.cfg.DevMode,
		"hold_ttl":    s.cfg.HoldTTL.Seconds(),
		"max_seats":   s.cfg.MaxSeatsPerUser,
		"server_time": time.Now().UTC(),
	})
}
