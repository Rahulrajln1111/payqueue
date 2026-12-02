package auth

import (
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestPasswordHashAndVerify(t *testing.T) {
	mgr := NewManager("test-secret-0123456789abcdef0123456789", time.Hour)
	hash, err := mgr.HashPassword("Rider@12345")
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	if !mgr.VerifyPassword(hash, "Rider@12345") {
		t.Fatal("expected correct password to verify")
	}
	if mgr.VerifyPassword(hash, "Wrong@12345") {
		t.Fatal("expected wrong password to fail")
	}
}

func TestJWTIssueParseAndRejectTampering(t *testing.T) {
	secret := "test-secret-0123456789abcdef0123456789"
	mgr := NewManager(secret, time.Hour)

	tok, exp, err := mgr.Issue("user-123", "admin")
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	if exp.Before(time.Now()) {
		t.Fatal("expected future expiry")
	}
	claims, err := mgr.Parse(tok)
	if err != nil {
		t.Fatalf("parse valid token: %v", err)
	}
	if claims.UserID != "user-123" || claims.Role != "admin" {
		t.Fatalf("unexpected claims: %+v", claims)
	}

	// Wrong signing secret must fail.
	other := NewManager("different-secret-0123456789abcdef0123", time.Hour)
	if _, err := other.Parse(tok); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for wrong secret, got %v", err)
	}

	// Expired token beyond 30s leeway must fail.
	expiredClaims := Claims{
		UserID: "user-123",
		Role:   "user",
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   "user-123",
			Issuer:    "busqueue",
			Audience:  jwt.ClaimStrings{"busqueue-web"},
			IssuedAt:  jwt.NewNumericDate(time.Now().Add(-2 * time.Hour)),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(-2 * time.Minute)),
		},
	}
	expiredTok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, expiredClaims).SignedString([]byte(secret))
	if err != nil {
		t.Fatalf("sign expired token: %v", err)
	}
	if _, err := mgr.Parse(expiredTok); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected expired token rejection, got %v", err)
	}

	// alg=none must fail.
	noneTok, err := jwt.NewWithClaims(jwt.SigningMethodNone, expiredClaims).SignedString(jwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatalf("sign none token: %v", err)
	}
	if _, err := mgr.Parse(noneTok); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected alg=none rejection, got %v", err)
	}
}
