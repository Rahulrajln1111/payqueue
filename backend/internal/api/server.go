package api

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/payqueue/busqueue/internal/auth"
	"github.com/payqueue/busqueue/internal/booking"
	"github.com/payqueue/busqueue/internal/config"
	"github.com/payqueue/busqueue/internal/metrics"
	"github.com/payqueue/busqueue/internal/queue"
	"github.com/payqueue/busqueue/internal/store"
)

var errUnauthorized = errors.New("unauthorized")

type Server struct {
	cfg          config.Config
	store        *store.Store
	q            *queue.Manager
	svc          *booking.Service
	auth         *auth.Manager
	log          *slog.Logger
	metrics      *metrics.Registry
	limiter      *rateLimiter
	loginLimiter *rateLimiter
	started      time.Time
	dummyHash    string
}

func NewServer(cfg config.Config, st *store.Store, q *queue.Manager, svc *booking.Service,
	authMgr *auth.Manager, log *slog.Logger, reg *metrics.Registry) *Server {
	prefix := cfg.JWTSecret
	if len(prefix) > 8 {
		prefix = prefix[:8]
	}
	dummy, _ := authMgr.HashPassword("not-a-real-password-" + prefix)
	return &Server{
		cfg: cfg, store: st, q: q, svc: svc, auth: authMgr, log: log, metrics: reg,
		limiter: newRateLimiter(cfg.RateLimitPerMin), loginLimiter: newRateLimiter(10),
		started: time.Now(), dummyHash: dummy,
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /health", s.handleHealth)
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /readyz", s.handleReady)
	mux.HandleFunc("GET /metrics", s.handleMetrics)

	mux.HandleFunc("POST /api/v1/auth/register", s.handleRegister)
	mux.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	mux.Handle("GET /api/v1/auth/me", s.requireAuth(s.handleMe))

	mux.HandleFunc("GET /api/v1/meta", s.handleMeta)
	mux.HandleFunc("GET /api/v1/trips", s.handleListTrips)
	mux.HandleFunc("GET /api/v1/trips/{id}", s.handleGetTrip)
	mux.Handle("GET /api/v1/trips/{id}/seats", s.requireAuth(s.handleSeats))
	mux.Handle("POST /api/v1/trips/{id}/queue/join", s.requireAuth(s.handleJoinQueue))
	mux.Handle("GET /api/v1/trips/{id}/queue/me", s.requireAuth(s.handleQueueMe))
	mux.Handle("DELETE /api/v1/trips/{id}/queue", s.requireAuth(s.handleLeaveQueue))
	mux.HandleFunc("GET /api/v1/trips/{id}/stream", s.handleStream)

	mux.Handle("GET /api/v1/bookings", s.requireAuth(s.handleListBookings))
	mux.Handle("GET /api/v1/bookings/{id}", s.requireAuth(s.handleGetBooking))
	mux.Handle("POST /api/v1/bookings/{id}/pay", s.requireAuth(s.handlePay))
	mux.Handle("POST /api/v1/bookings/{id}/verify-payment", s.requireAuth(s.handleVerifyPayment))
	mux.Handle("GET /api/v1/bookings/{id}/ticket", s.requireAuth(s.handleTicket))
	mux.Handle("GET /api/v1/bookings/{id}/cancel-preview", s.requireAuth(s.handleCancelPreview))
	mux.Handle("POST /api/v1/bookings/{id}/cancel", s.requireAuth(s.handleCancelBooking))

	mux.Handle("GET /api/v1/notifications", s.requireAuth(s.handleNotifications))
	mux.Handle("POST /api/v1/notifications/read", s.requireAuth(s.handleNotificationsRead))

	mux.HandleFunc("POST /api/v1/webhooks/payments/{gateway}", s.handleWebhook)

	mux.Handle("POST /api/v1/admin/trips/{id}/open", s.requireAdmin(s.handleAdminOpenSale))
	mux.Handle("GET /api/v1/admin/trips/{id}/metrics", s.requireAdmin(s.handleAdminTripMetrics))
	mux.Handle("GET /api/v1/admin/metrics", s.requireAdmin(s.handleAdminMetrics))
	mux.Handle("POST /api/v1/admin/trips/{id}/demo-fill", s.requireAdmin(s.handleDemoFill))
	mux.Handle("POST /api/v1/admin/trips/{id}/reset-demo", s.requireAdmin(s.handleResetTripDemo))
	mux.Handle("POST /api/v1/admin/demo-reset", s.requireAdmin(s.handleResetAllDemo))
	mux.Handle("GET /api/v1/admin/payment-settings", s.requireAdmin(s.handleGetPaymentSettings))
	mux.Handle("PUT /api/v1/admin/payment-settings", s.requireAdmin(s.handleUpdatePaymentSettings))
	mux.Handle("POST /api/v1/admin/payment-settings/test", s.requireAdmin(s.handleTestPaymentSettings))

	mux.Handle("/", s.staticHandler())
	return s.middleware(mux)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "service": "payqueue-api"})
}

func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := s.store.Health(ctx); err != nil {
		writeError(w, r, http.StatusServiceUnavailable, "POSTGRES_DOWN", "PostgreSQL is unreachable.")
		return
	}
	if err := s.q.Health(ctx); err != nil {
		writeError(w, r, http.StatusServiceUnavailable, "REDIS_DOWN", "Redis is unreachable.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ready"})
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	if s.cfg.MetricsToken != "" {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if token != s.cfg.MetricsToken && r.URL.Query().Get("token") != s.cfg.MetricsToken {
			writeError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Metrics token required.")
			return
		}
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	s.metrics.WritePrometheus(w, func(out io.Writer) {
		// Queue depth per live sale and durable backlog gauges, grouped by metric family
		// as required by the Prometheus 0.0.4 text exposition format.
		ctx := r.Context()
		if backlog, err := s.store.OutboxBacklog(ctx); err == nil {
			fmt.Fprintf(out, "# TYPE pq_outbox_backlog gauge\npq_outbox_backlog %d\n", backlog)
		}
		if pm, err := s.store.PlatformMetrics(ctx); err == nil {
			fmt.Fprintf(out, "# TYPE pq_pending_refunds gauge\npq_pending_refunds %d\n", pm.PendingRefunds)
		}
		ids, err := s.store.OpenTripIDs(ctx)
		if err != nil || len(ids) == 0 {
			return
		}
		type depth struct {
			id       string
			waiting  int64
			admitted int64
		}
		depths := make([]depth, 0, len(ids))
		for _, id := range ids {
			wCount, wErr := s.q.WaitingSize(ctx, id)
			aCount, aErr := s.q.AdmittedCount(ctx, id)
			if wErr == nil && aErr == nil {
				depths = append(depths, depth{id: id, waiting: wCount, admitted: aCount})
			}
		}
		if len(depths) > 0 {
			fmt.Fprintln(out, "# TYPE pq_queue_waiting gauge")
			for _, d := range depths {
				fmt.Fprintf(out, "pq_queue_waiting{trip=%q} %d\n", d.id, d.waiting)
			}
			fmt.Fprintln(out, "# TYPE pq_queue_admitted gauge")
			for _, d := range depths {
				fmt.Fprintf(out, "pq_queue_admitted{trip=%q} %d\n", d.id, d.admitted)
			}
		}
	})
}

func (s *Server) staticHandler() http.Handler {
	dir := s.cfg.StaticDir
	fileServer := http.FileServer(http.Dir(dir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeError(w, r, http.StatusNotFound, "NOT_FOUND", "No such endpoint.")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeError(w, r, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "Method not allowed.")
			return
		}
		clean := filepath.Clean("/" + r.URL.Path)
		if clean != "/" {
			if info, err := os.Stat(filepath.Join(dir, strings.TrimPrefix(clean, "/"))); err == nil && !info.IsDir() {
				fileServer.ServeHTTP(w, r)
				return
			}
		}
		index := filepath.Join(dir, "index.html")
		if _, err := os.Stat(index); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"service": "payqueue-api",
				"hint":    "API is running. Build the frontend (cd frontend && npm install && npm run build) or use the Vite dev server on :5173.",
			})
			return
		}
		http.ServeFile(w, r, index)
	})
}
