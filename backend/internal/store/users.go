package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/payqueue/busqueue/internal/domain"
)

type CreateUserInput struct {
	Email              string
	PasswordHash       string
	FullName           string
	Phone              string
	Role               domain.Role
	MaxSeatsPerBooking int
}

func (s *Store) CreateUser(ctx context.Context, in CreateUserInput) (*domain.User, error) {
	if in.Role == "" {
		in.Role = domain.RoleUser
	}
	if in.MaxSeatsPerBooking <= 0 {
		in.MaxSeatsPerBooking = 4
	}
	const q = `
		INSERT INTO users (email, password_hash, full_name, phone, role, max_seats_per_booking)
		VALUES (lower($1), $2, $3, $4, $5, $6)
		RETURNING id, email, password_hash, full_name, phone, role, max_seats_per_booking, created_at`
	u, err := scanUser(s.Pool.QueryRow(ctx, q,
		in.Email, in.PasswordHash, in.FullName, in.Phone, string(in.Role), in.MaxSeatsPerBooking))
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrEmailTaken
		}
		return nil, fmt.Errorf("create user: %w", err)
	}
	return u, nil
}

func (s *Store) GetUserByEmail(ctx context.Context, email string) (*domain.User, error) {
	const q = `
		SELECT id, email, password_hash, full_name, phone, role, max_seats_per_booking, created_at
		FROM users WHERE email = lower($1)`
	u, err := scanUser(s.Pool.QueryRow(ctx, q, email))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return u, err
}

func (s *Store) GetUserByID(ctx context.Context, id string) (*domain.User, error) {
	if !validUUID(id) {
		return nil, ErrNotFound
	}
	const q = `
		SELECT id, email, password_hash, full_name, phone, role, max_seats_per_booking, created_at
		FROM users WHERE id = $1`
	u, err := scanUser(s.Pool.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return u, err
}

func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n)
	return n, err
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanUser(row rowScanner) (*domain.User, error) {
	var u domain.User
	var role string
	if err := row.Scan(&u.ID, &u.Email, &u.PasswordHash, &u.FullName, &u.Phone, &role,
		&u.MaxSeatsPerBooking, &u.CreatedAt); err != nil {
		return nil, err
	}
	u.Role = domain.Role(role)
	return &u, nil
}
