package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/payqueue/busqueue/internal/booking"
	"github.com/payqueue/busqueue/internal/domain"
	"github.com/payqueue/busqueue/internal/queue"
	"github.com/payqueue/busqueue/internal/store"
)

type joinRequest struct {
	SeatCount     int                `json:"seat_count"`
	SeatIDs       []string           `json:"seat_ids"`
	BoardingPoint string             `json:"boarding_point"`
	DroppingPoint string             `json:"dropping_point"`
	Passengers    []domain.Passenger `json:"passengers"`
}

func (s *Server) handleJoinQueue(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	var req joinRequest
	if r.ContentLength > 0 {
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, r, http.StatusBadRequest, "INVALID_BODY", err.Error())
			return
		}
	}
	lbNs, reqTS := requestTimestampFrom(r.Context())
	status, err := s.svc.JoinQueue(r.Context(), r.PathValue("id"), user.ID, booking.JoinRequest{
		SeatCount:        req.SeatCount,
		SeatIDs:          req.SeatIDs,
		BoardingPoint:    strings.TrimSpace(req.BoardingPoint),
		DroppingPoint:    strings.TrimSpace(req.DroppingPoint),
		Passengers:       req.Passengers,
		LBTimestampNs:    lbNs,
		RequestTimestamp: reqTS,
	})
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, r, http.StatusNotFound, "TRIP_NOT_FOUND", "That trip does not exist.")
		return
	case errors.Is(err, booking.ErrInvalidSeats):
		writeError(w, r, http.StatusUnprocessableEntity, "INVALID_SEATS", "One or more selected seats do not exist on this trip.")
		return
	case errors.Is(err, store.ErrSeatLimit):
		writeError(w, r, http.StatusConflict, "SEAT_LIMIT_REACHED", "You have reached the maximum seat allowance on this departure.")
		return
	case errors.Is(err, booking.ErrSoldOut):
		writeError(w, r, http.StatusConflict, "SOLD_OUT", "Every seat on this trip has been sold.")
		return
	case errors.Is(err, booking.ErrSaleClosed):
		writeError(w, r, http.StatusConflict, "SALE_CLOSED", "The sale for this trip has closed.")
		return
	case errors.Is(err, store.ErrActiveBooking):
		writeError(w, r, http.StatusConflict, "ALREADY_IN_QUEUE", "You already have a place in this sale.")
		return
	case err != nil:
		s.log.Error("join queue", "err", err, "trip_id", r.PathValue("id"))
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not join the queue.")
		return
	}
	s.metrics.Inc("pq_queue_joins_total", nil)
	writeJSON(w, http.StatusOK, map[string]any{"queue": status})
}

func (s *Server) handleQueueMe(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	status, err := s.svc.QueueStatus(r.Context(), r.PathValue("id"), user.ID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, r, http.StatusNotFound, "TRIP_NOT_FOUND", "That trip does not exist.")
		return
	}
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not read your queue position.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"queue": status})
}

func (s *Server) handleLeaveQueue(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	if err := s.svc.LeaveQueue(r.Context(), r.PathValue("id"), user.ID); err != nil {
		writeError(w, r, http.StatusConflict, "CANNOT_LEAVE", "This booking can no longer be cancelled from the queue.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleStream pushes queue position, hold state and seat-map freshness over SSE.
// SSE (not WebSocket) is deliberate: the channel is server→client only, which is all
// the HLD's "position/ETA push" needs, and it survives proxies without upgrade logic.
func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	user, err := s.authenticateStream(r)
	if err != nil {
		writeError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Sign in to follow this sale.")
		return
	}
	tripID := r.PathValue("id")
	if _, err := s.store.GetTrip(r.Context(), tripID); errors.Is(err, store.ErrNotFound) {
		writeError(w, r, http.StatusNotFound, "TRIP_NOT_FOUND", "That trip does not exist.")
		return
	} else if err != nil {
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not load the trip.")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, r, http.StatusInternalServerError, "STREAM_UNSUPPORTED", "Streaming is unavailable.")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	pubsub := s.q.Subscribe(r.Context(), queue.UserChannel(user.ID), queue.TripChannel(tripID))
	defer func() { _ = pubsub.Close() }()
	messages := pubsub.Channel()

	sendQueue := func() {
		status, err := s.svc.QueueStatus(r.Context(), tripID, user.ID)
		if err != nil {
			return
		}
		payload, err := json.Marshal(status)
		if err != nil {
			return
		}
		_, _ = fmt.Fprintf(w, "event: queue\ndata: %s\n\n", payload)
		flusher.Flush()
	}
	sendTrip := func() {
		trip, err := s.store.GetTrip(r.Context(), tripID)
		if err != nil {
			return
		}
		payload, err := json.Marshal(trip)
		if err != nil {
			return
		}
		_, _ = fmt.Fprintf(w, "event: trip\ndata: %s\n\n", payload)
		flusher.Flush()
	}

	sendQueue()
	sendTrip()

	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			sendQueue()
		case <-keepalive.C:
			if _, err := io.WriteString(w, ": keep-alive\n\n"); err == nil {
				flusher.Flush()
			}
		case msg, ok := <-messages:
			if !ok {
				return
			}
			if strings.Contains(msg.Payload, "trip.updated") || strings.Contains(msg.Payload, "trip.sold_out") ||
				strings.Contains(msg.Payload, "trip.opened") {
				sendTrip()
			}
			sendQueue()
		}
	}
}
