package api

import (
	"errors"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/payqueue/busqueue/internal/domain"
	"github.com/payqueue/busqueue/internal/store"
)

type authResponse struct {
	Token     string       `json:"token"`
	ExpiresAt time.Time    `json:"expires_at"`
	User      *domain.User `json:"user"`
}

type registerRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	FullName string `json:"full_name"`
	Phone    string `json:"phone"`
}

func validEmail(v string) bool {
	v = strings.TrimSpace(v)
	if len(v) < 5 || len(v) > 254 {
		return false
	}
	addr, err := mail.ParseAddress(v)
	return err == nil && strings.EqualFold(addr.Address, v)
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req registerRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, "INVALID_BODY", err.Error())
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	name := strings.TrimSpace(req.FullName)
	phone := strings.TrimSpace(req.Phone)
	switch {
	case !validEmail(email):
		writeError(w, r, http.StatusUnprocessableEntity, "INVALID_EMAIL", "Enter a valid email address.")
		return
	case len(req.Password) < 8 || len(req.Password) > 72:
		writeError(w, r, http.StatusUnprocessableEntity, "WEAK_PASSWORD", "Password must be between 8 and 72 characters.")
		return
	case len(name) < 2 || len(name) > 80:
		writeError(w, r, http.StatusUnprocessableEntity, "INVALID_NAME", "Enter your full name (2–80 characters).")
		return
	case len(phone) > 20:
		writeError(w, r, http.StatusUnprocessableEntity, "INVALID_PHONE", "Phone number is too long.")
		return
	}
	hash, err := s.auth.HashPassword(req.Password)
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not create the account.")
		return
	}
	user, err := s.store.CreateUser(r.Context(), store.CreateUserInput{
		Email: email, PasswordHash: hash, FullName: name, Phone: phone,
		Role: domain.RoleUser, MaxSeatsPerBooking: s.cfg.MaxSeatsPerUser,
	})
	if errors.Is(err, store.ErrEmailTaken) {
		writeError(w, r, http.StatusConflict, "EMAIL_TAKEN", "An account with this email already exists.")
		return
	}
	if err != nil {
		s.log.Error("register", "err", err)
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not create the account.")
		return
	}
	token, expires, err := s.auth.Issue(user.ID, string(user.Role))
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not issue a session.")
		return
	}
	s.metrics.Inc("pq_users_registered_total", nil)
	writeJSON(w, http.StatusCreated, authResponse{Token: token, ExpiresAt: expires, User: user})
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !s.loginLimiter.allow(s.clientIP(r), time.Now()) {
		writeError(w, r, http.StatusTooManyRequests, "RATE_LIMITED", "Too many sign-in attempts. Try again in a minute.")
		return
	}
	var req loginRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, http.StatusBadRequest, "INVALID_BODY", err.Error())
		return
	}
	user, err := s.store.GetUserByEmail(r.Context(), strings.ToLower(strings.TrimSpace(req.Email)))
	if errors.Is(err, store.ErrNotFound) {
		// Do the bcrypt work anyway: identical timing for unknown accounts avoids
		// turning the login endpoint into an account enumeration oracle.
		_ = s.auth.VerifyPassword(s.dummyHash, req.Password)
		writeError(w, r, http.StatusUnauthorized, "INVALID_CREDENTIALS", "Email or password is incorrect.")
		return
	}
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not sign in.")
		return
	}
	if !s.auth.VerifyPassword(user.PasswordHash, req.Password) {
		writeError(w, r, http.StatusUnauthorized, "INVALID_CREDENTIALS", "Email or password is incorrect.")
		return
	}
	token, expires, err := s.auth.Issue(user.ID, string(user.Role))
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "INTERNAL", "Could not issue a session.")
		return
	}
	s.metrics.Inc("pq_logins_total", nil)
	writeJSON(w, http.StatusOK, authResponse{Token: token, ExpiresAt: expires, User: user})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	u, err := s.store.GetUserByID(r.Context(), user.ID)
	if err != nil {
		writeError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "Session is no longer valid.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": u})
}
