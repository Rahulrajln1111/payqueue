package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type ctxKey string

const (
	ctxRequestID     ctxKey = "request_id"
	ctxUser          ctxKey = "auth_user"
	ctxLBTimestampNs ctxKey = "lb_timestamp_ns"
	ctxRequestTime   ctxKey = "request_time"
)

type AuthUser struct {
	ID   string
	Role string
}

func requestIDFrom(ctx context.Context) string {
	if v, ok := ctx.Value(ctxRequestID).(string); ok {
		return v
	}
	return ""
}

func userFrom(ctx context.Context) *AuthUser {
	if v, ok := ctx.Value(ctxUser).(*AuthUser); ok {
		return v
	}
	return nil
}

func requestTimestampFrom(ctx context.Context) (int64, time.Time) {
	var ns int64
	if v, ok := ctx.Value(ctxLBTimestampNs).(int64); ok {
		ns = v
	}
	if t, ok := ctx.Value(ctxRequestTime).(time.Time); ok && !t.IsZero() {
		return ns, t
	}
	if ns > 0 {
		return ns, time.Unix(0, ns).UTC()
	}
	return 0, time.Now().UTC()
}

func (s *Server) authenticate(r *http.Request) (*AuthUser, error) {
	raw := ""
	if header := r.Header.Get("Authorization"); strings.HasPrefix(header, "Bearer ") {
		raw = strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
	}
	if raw == "" {
		return nil, errUnauthorized
	}
	claims, err := s.auth.Parse(raw)
	if err != nil {
		return nil, errUnauthorized
	}
	return &AuthUser{ID: claims.UserID, Role: claims.Role}, nil
}

// authenticateStream accepts access_token from the query string solely for EventSource
// connections, which cannot attach custom Authorization headers in browsers.
func (s *Server) authenticateStream(r *http.Request) (*AuthUser, error) {
	if user, err := s.authenticate(r); err == nil {
		return user, nil
	}
	raw := strings.TrimSpace(r.URL.Query().Get("access_token"))
	if raw == "" {
		return nil, errUnauthorized
	}
	claims, err := s.auth.Parse(raw)
	if err != nil {
		return nil, errUnauthorized
	}
	return &AuthUser{ID: claims.UserID, Role: claims.Role}, nil
}

func (s *Server) requireAuth(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, err := s.authenticate(r)
		if err != nil {
			writeError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Sign in to continue.")
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), ctxUser, user)))
	})
}

func (s *Server) requireAdmin(next http.HandlerFunc) http.Handler {
	return s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		if user := userFrom(r.Context()); user == nil || user.Role != "admin" {
			writeError(w, r, http.StatusForbidden, "FORBIDDEN", "Administrator access is required.")
			return
		}
		next(w, r)
	})
}

func newRequestID() string {
	var buf [12]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf[:])
}

func (s *Server) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		reqID := r.Header.Get("X-Request-Id")
		if reqID == "" || len(reqID) > 64 {
			reqID = newRequestID()
		}
		ctx := context.WithValue(r.Context(), ctxRequestID, reqID)
		reqTime := start.UTC()
		var lbNs int64
		if s.cfg.TrustProxyHeaders {
			if rawNs := strings.TrimSpace(r.Header.Get("X-LB-Timestamp-Ns")); rawNs != "" {
				if parsed, err := strconv.ParseInt(rawNs, 10, 64); err == nil && parsed > 0 {
					lbNs = parsed
					reqTime = time.Unix(0, parsed).UTC()
				}
			} else if rawISO := strings.TrimSpace(r.Header.Get("X-LB-Timestamp")); rawISO != "" {
				if parsed, err := time.Parse(time.RFC3339Nano, rawISO); err == nil {
					lbNs = parsed.UnixNano()
					reqTime = parsed.UTC()
				}
			}
		}
		ctx = context.WithValue(ctx, ctxLBTimestampNs, lbNs)
		ctx = context.WithValue(ctx, ctxRequestTime, reqTime)
		r = r.WithContext(ctx)
		w.Header().Set("X-Request-Id", reqID)
		w.Header().Set("X-Request-Timestamp", reqTime.Format(time.RFC3339Nano))

		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		defer func() {
			if recovered := recover(); recovered != nil {
				s.log.Error("panic recovered", "panic", recovered, "path", r.URL.Path, "request_id", reqID)
				if !rec.wrote {
					writeError(rec, r, http.StatusInternalServerError, "INTERNAL", "Something went wrong. Try again.")
				}
			}
		}()

		// CORS. Credentials are not used (bearer tokens), so wildcard fallback is safe
		// only when explicitly enabled; otherwise echo a configured origin.
		origin := r.Header.Get("Origin")
		if origin != "" && s.originAllowed(origin) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Idempotency-Key, X-Request-Id, X-LB-Timestamp, X-LB-Timestamp-Ns")
			w.Header().Set("Access-Control-Expose-Headers", "X-Request-Id, X-Request-Timestamp, X-LB-Timestamp, X-LB-Timestamp-Ns, X-LB-Backend")
			w.Header().Set("Access-Control-Max-Age", "600")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		if s.cfg.IsProduction() {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}

		if !s.pathSkipsRateLimit(r.URL.Path) && !s.limiter.allow(s.clientIP(r), time.Now()) {
			writeError(w, r, http.StatusTooManyRequests, "RATE_LIMITED", "Too many requests. Slow down and retry.")
			return
		}

		next.ServeHTTP(rec, r)

		duration := time.Since(start)
		route := r.Pattern
		if route == "" {
			route = "unmatched"
		}
		s.metrics.Inc("pq_http_requests_total", map[string]string{
			"method": r.Method, "route": route, "status": fmt.Sprint(rec.status),
		})
		s.metrics.Add("pq_http_request_duration_ms_total", float64(duration.Milliseconds()),
			map[string]string{"route": route})
		if rec.status >= 500 {
			s.log.Error("request failed", "method", r.Method, "path", r.URL.Path,
				"status", rec.status, "duration_ms", duration.Milliseconds(), "request_id", reqID)
		} else {
			s.log.Info("request", "method", r.Method, "path", r.URL.Path, "status", rec.status,
				"duration_ms", duration.Milliseconds(), "request_id", reqID)
		}
	})
}

func (s *Server) originAllowed(origin string) bool {
	for _, allowed := range s.cfg.AllowedOrigins {
		if allowed == "*" || strings.EqualFold(allowed, origin) {
			return true
		}
	}
	return false
}

func (s *Server) pathSkipsRateLimit(path string) bool {
	return strings.HasPrefix(path, "/healthz") || strings.HasPrefix(path, "/readyz") ||
		strings.HasPrefix(path, "/metrics") || strings.HasPrefix(path, "/api/v1/webhooks/")
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (r *statusRecorder) WriteHeader(code int) {
	if !r.wrote {
		r.status = code
		r.wrote = true
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if !r.wrote {
		r.wrote = true
	}
	return r.ResponseWriter.Write(b)
}

func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *Server) clientIP(r *http.Request) string {
	if s.cfg.TrustProxyHeaders {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			first, _, _ := strings.Cut(xff, ",")
			if ip := strings.TrimSpace(first); ip != "" {
				return ip
			}
		}
		if xrip := strings.TrimSpace(r.Header.Get("X-Real-IP")); xrip != "" {
			return xrip
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// rateLimiter is a per-IP token bucket. It is intentionally in-process: the edge
// (CDN/WAF) is the first line of defence in production, and this protects a single
// instance from a runaway client without adding a Redis round trip to every request.
type rateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*bucket
	rate    float64 // tokens per second
	burst   float64
}

type bucket struct {
	tokens float64
	last   time.Time
}

func newRateLimiter(perMinute int) *rateLimiter {
	if perMinute <= 0 {
		perMinute = 300
	}
	return &rateLimiter{
		buckets: make(map[string]*bucket),
		rate:    float64(perMinute) / 60.0,
		burst:   float64(perMinute),
	}
}

func (l *rateLimiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	b.tokens += now.Sub(b.last).Seconds() * l.rate
	if b.tokens > l.burst {
		b.tokens = l.burst
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	if len(l.buckets) > 100_000 {
		// Bound memory under a spoofed-IP flood. Deleting everything is safe: the
		// buckets refill from the configured rate, so no client gains an advantage.
		l.buckets = map[string]*bucket{key: b}
	}
	return true
}
