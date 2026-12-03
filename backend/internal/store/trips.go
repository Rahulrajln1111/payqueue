package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/payqueue/busqueue/internal/domain"
)

// presentationTimeZone is the civil time used for "trips on this date" and for
// boarding times shown to travellers. IANA zone, so DST is handled by the database.
const presentationTimeZone = "Asia/Kolkata"

type TripFilter struct {
	Origin      string
	Destination string
	Date        string // YYYY-MM-DD in the presentation timezone, optional
	Status      domain.TripStatus
	Limit       int
}

const tripSelect = `
	SELECT t.id, t.route_id, t.bus_id, t.departure_at, t.arrival_at, t.sale_open_at,
	       t.base_fare_paise, t.status, t.hold_ttl_seconds, t.max_seats_per_user,
	       r.origin_city, r.destination_city, r.duration_minutes, r.distance_km,
	       b.name, b.bus_type, b.registration, o.name, b.amenities, COALESCE(NULLIF(sc.total, 0), b.total_seats),
	       COALESCE(sc.available, 0), COALESCE(sc.held, 0), COALESCE(sc.sold, 0)
	FROM trips t
	JOIN routes r ON r.id = t.route_id
	JOIN buses b ON b.id = t.bus_id
	JOIN operators o ON o.id = b.operator_id
	LEFT JOIN LATERAL (
		SELECT count(*)                                       AS total,
		       count(*) FILTER (WHERE s.status = 'AVAILABLE') AS available,
		       count(*) FILTER (WHERE s.status = 'HELD')      AS held,
		       count(*) FILTER (WHERE s.status = 'SOLD')      AS sold
		FROM seats s WHERE s.trip_id = t.id
	) sc ON true`

func (s *Store) ListTrips(ctx context.Context, f TripFilter) ([]domain.Trip, error) {
	conds := []string{"t.departure_at > now() - interval '30 minutes'"}
	args := []any{}
	add := func(cond string, val any) {
		args = append(args, val)
		conds = append(conds, fmt.Sprintf(cond, len(args)))
	}
	if f.Origin != "" {
		add("lower(r.origin_city) LIKE lower($%d) || '%%'", strings.TrimSpace(f.Origin))
	}
	if f.Destination != "" {
		add("lower(r.destination_city) LIKE lower($%d) || '%%'", strings.TrimSpace(f.Destination))
	}
	if f.Date != "" {
		if _, err := time.Parse("2006-01-02", f.Date); err == nil {
			add("(t.departure_at AT TIME ZONE '"+presentationTimeZone+"')::date = $%d::date", f.Date)
		}
	}
	if f.Status != "" {
		add("t.status = $%d", string(f.Status))
	}
	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	q := tripSelect + " WHERE " + strings.Join(conds, " AND ") +
		" ORDER BY t.departure_at ASC LIMIT " + fmt.Sprint(limit)

	rows, err := s.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list trips: %w", err)
	}
	defer rows.Close()

	trips := make([]domain.Trip, 0, limit)
	for rows.Next() {
		t, err := scanTrip(rows)
		if err != nil {
			return nil, err
		}
		trips = append(trips, *t)
	}
	return trips, rows.Err()
}

func (s *Store) GetTrip(ctx context.Context, id string) (*domain.Trip, error) {
	if !validUUID(id) {
		return nil, ErrNotFound
	}
	t, err := scanTrip(s.Pool.QueryRow(ctx, tripSelect+" WHERE t.id = $1", id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get trip: %w", err)
	}
	return t, nil
}

func (s *Store) ListSeats(ctx context.Context, tripID string) ([]domain.Seat, error) {
	if !validUUID(tripID) {
		return nil, ErrNotFound
	}
	const q = `
		SELECT id, label, deck, row_no, col_no, seat_type, fare_paise, status, hold_expires_at
		FROM seats WHERE trip_id = $1
		ORDER BY CASE deck WHEN 'LOWER' THEN 0 ELSE 1 END, row_no, col_no`
	rows, err := s.Pool.Query(ctx, q, tripID)
	if err != nil {
		return nil, fmt.Errorf("list seats: %w", err)
	}
	defer rows.Close()

	seats := make([]domain.Seat, 0, 40)
	for rows.Next() {
		var seat domain.Seat
		var status string
		if err := rows.Scan(&seat.ID, &seat.Label, &seat.Deck, &seat.Row, &seat.Col,
			&seat.Type, &seat.FarePaise, &status, &seat.HoldExpiresAt); err != nil {
			return nil, err
		}
		seat.Status = domain.SeatStatus(status)
		seats = append(seats, seat)
	}
	return seats, rows.Err()
}

// OpenDueTrips flips scheduled sales to OPEN at their sale time and returns the ids
// so the caller can start filling the payment queue.
func (s *Store) OpenDueTrips(ctx context.Context) ([]string, error) {
	const q = `
		UPDATE trips SET status = 'OPEN', updated_at = now()
		WHERE status = 'SCHEDULED' AND sale_open_at <= now()
		RETURNING id`
	rows, err := s.Pool.Query(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("open due trips: %w", err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) SetTripStatus(ctx context.Context, tripID string, from, to domain.TripStatus) (bool, error) {
	tag, err := s.Pool.Exec(ctx,
		`UPDATE trips SET status = $1, updated_at = now() WHERE id = $2 AND status = $3`,
		string(to), tripID, string(from))
	if err != nil {
		return false, fmt.Errorf("set trip status: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

func (s *Store) TripSeatCounts(ctx context.Context, tripID string) (total, available, held, sold int, err error) {
	err = s.Pool.QueryRow(ctx, `
		SELECT count(*),
		       count(*) FILTER (WHERE status = 'AVAILABLE'),
		       count(*) FILTER (WHERE status = 'HELD'),
		       count(*) FILTER (WHERE status = 'SOLD')
		FROM seats WHERE trip_id = $1`, tripID).Scan(&total, &available, &held, &sold)
	return
}

// --- Admin trip creation -------------------------------------------------

type SeatSpec struct {
	Label     string
	Deck      string
	Row       int
	Col       int
	SeatType  string
	FarePaise int64
}

type CreateTripInput struct {
	RouteID         string
	BusID           string
	DepartureAt     time.Time
	ArrivalAt       time.Time
	SaleOpenAt      time.Time
	BaseFarePaise   int64
	HoldTTLSeconds  int
	MaxSeatsPerUser int
	Seats           []SeatSpec
}

func (s *Store) CreateTrip(ctx context.Context, in CreateTripInput) (*domain.Trip, error) {
	if in.HoldTTLSeconds <= 0 {
		in.HoldTTLSeconds = 300
	}
	if in.MaxSeatsPerUser <= 0 {
		in.MaxSeatsPerUser = 6
	}
	var tripID string
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			INSERT INTO trips (route_id, bus_id, departure_at, arrival_at, sale_open_at,
			                   base_fare_paise, hold_ttl_seconds, max_seats_per_user)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			RETURNING id`,
			in.RouteID, in.BusID, in.DepartureAt, in.ArrivalAt, in.SaleOpenAt,
			in.BaseFarePaise, in.HoldTTLSeconds, in.MaxSeatsPerUser).Scan(&tripID)
		if err != nil {
			if isUniqueViolation(err) {
				return ErrConflict
			}
			return fmt.Errorf("insert trip: %w", err)
		}
		batch := &pgx.Batch{}
		for _, seat := range in.Seats {
			batch.Queue(`
				INSERT INTO seats (trip_id, label, deck, row_no, col_no, seat_type, fare_paise)
				VALUES ($1, $2, $3, $4, $5, $6, $7)`,
				tripID, seat.Label, seat.Deck, seat.Row, seat.Col, seat.SeatType, seat.FarePaise)
		}
		br := tx.SendBatch(ctx, batch)
		for range in.Seats {
			if _, err := br.Exec(); err != nil {
				_ = br.Close()
				return fmt.Errorf("insert seats: %w", err)
			}
		}
		if err := br.Close(); err != nil {
			return fmt.Errorf("close seat batch: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.GetTrip(ctx, tripID)
}

func scanTrip(row rowScanner) (*domain.Trip, error) {
	var t domain.Trip
	var status string
	if err := row.Scan(&t.ID, &t.RouteID, &t.BusID, &t.DepartureAt, &t.ArrivalAt, &t.SaleOpenAt,
		&t.BaseFarePaise, &status, &t.HoldTTLSeconds, &t.MaxSeatsPerUser,
		&t.OriginCity, &t.DestinationCity, &t.DurationMinutes, &t.DistanceKM,
		&t.BusName, &t.BusType, &t.BusRegistration, &t.OperatorName, &t.Amenities, &t.TotalSeats,
		&t.AvailableSeats, &t.HeldSeats, &t.SoldSeats); err != nil {
		return nil, err
	}
	t.Status = domain.TripStatus(status)
	t.BoardingPoints = CityStops(t.OriginCity)
	t.DroppingPoints = CityStops(t.DestinationCity)
	return &t, nil
}

// CityStops returns realistic intercity bus boarding/dropping terminals for a city.
func CityStops(city string) []string {
	key := strings.ToLower(strings.TrimSpace(city))
	switch {
	case strings.HasPrefix(key, "bengaluru"):
		return []string{"Kempegowda Bus Stand (Majestic)", "Madiwala Checkpost", "Silk Board Junction", "Electronic City Toll"}
	case strings.HasPrefix(key, "chennai"):
		return []string{"Koyambedu CMBT", "Guindy Kathipara", "Perungalathur", "Tambaram Sanatorium"}
	case strings.HasPrefix(key, "mumbai"):
		return []string{"Dadar East TT Circle", "Sion Circle", "Chembur Maitri Park", "Vashi Plaza"}
	case strings.HasPrefix(key, "pune"):
		return []string{"Wakad Flyover", "Hinjewadi Chowk", "Shivajinagar Station", "Swargate Bus Stand"}
	case strings.HasPrefix(key, "hyderabad"):
		return []string{"Miyapur Cross Road", "Kukatpally KPHB", "Ameerpet Metro", "Lakdikapul"}
	case strings.HasPrefix(key, "delhi"):
		return []string{"Kashmere Gate ISBT", "Karol Bagh Metro", "Dhaula Kuan", "IFFCO Chowk"}
	case strings.HasPrefix(key, "jaipur"):
		return []string{"Sindhi Camp Bus Stand", "Narayan Singh Circle", "200 Feet Bypass", "Ajmer Pulia"}
	default:
		if city == "" {
			return []string{"Central Bus Terminal"}
		}
		return []string{city + " Central Bus Stand", city + " Highway Bypass"}
	}
}
