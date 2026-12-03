// Package domain holds the shared types and state vocabulary of the booking system.
package domain

import "time"

type Role string

const (
	RoleUser  Role = "user"
	RoleAdmin Role = "admin"
)

type TripStatus string

const (
	TripScheduled TripStatus = "SCHEDULED"
	TripOpen      TripStatus = "OPEN"
	TripComplete  TripStatus = "COMPLETE"
	TripClosed    TripStatus = "CLOSED"
)

type SeatStatus string

const (
	SeatAvailable SeatStatus = "AVAILABLE"
	SeatHeld      SeatStatus = "HELD"
	SeatSold      SeatStatus = "SOLD"
)

// BookingState is the user-facing finite-state machine from the HLD (figure 3).
type BookingState string

const (
	BookingQueued         BookingState = "QUEUED"          // joined before sale open
	BookingWaiting        BookingState = "WAITING"         // in the waiting queue
	BookingSeatHeld       BookingState = "SEAT_HELD"       // admitted, seat held, hold TTL ticking
	BookingPaymentPending BookingState = "PAYMENT_PENDING" // gateway order created
	BookingConfirmed      BookingState = "CONFIRMED"       // seat SOLD, ticket issued
	BookingFailed         BookingState = "FAILED"          // declined / abandoned
	BookingExpired        BookingState = "EXPIRED"         // hold TTL elapsed
	BookingSoldOut        BookingState = "SOLD_OUT"        // purged while waiting
	BookingCancelled      BookingState = "CANCELLED"
)

// IsTerminal reports whether the state is terminal for the user.
func (s BookingState) IsTerminal() bool {
	switch s {
	case BookingConfirmed, BookingFailed, BookingExpired, BookingSoldOut, BookingCancelled:
		return true
	}
	return false
}

// HoldsSeat reports whether the booking currently owns a held/sold seat allocation.
func (s BookingState) HoldsSeat() bool {
	return s == BookingSeatHeld || s == BookingPaymentPending || s == BookingConfirmed
}

type PaymentStatus string

const (
	PaymentCreated  PaymentStatus = "CREATED"
	PaymentPending  PaymentStatus = "PENDING"
	PaymentSuccess  PaymentStatus = "SUCCESS"
	PaymentFailed   PaymentStatus = "FAILED"
	PaymentRefunded PaymentStatus = "REFUNDED"
)

type QueueState string

const (
	QueueWaiting  QueueState = "WAITING"
	QueueAdmitted QueueState = "ADMITTED"
	QueuePaid     QueueState = "PAID"
	QueueFailed   QueueState = "FAILED"
	QueueExpired  QueueState = "EXPIRED"
	QueueLeft     QueueState = "LEFT"
	QueueSoldOut  QueueState = "SOLD_OUT"
)

type User struct {
	ID                 string    `json:"id"`
	Email              string    `json:"email"`
	PasswordHash       string    `json:"-"`
	FullName           string    `json:"full_name"`
	Phone              string    `json:"phone"`
	Role               Role      `json:"role"`
	MaxSeatsPerBooking int       `json:"max_seats_per_booking"`
	CreatedAt          time.Time `json:"created_at"`
}

type Route struct {
	ID              string `json:"id"`
	OriginCity      string `json:"origin_city"`
	DestinationCity string `json:"destination_city"`
	DistanceKM      int    `json:"distance_km"`
	DurationMin     int    `json:"duration_minutes"`
}

type Bus struct {
	ID           string   `json:"id"`
	OperatorName string   `json:"operator_name"`
	OperatorCode string   `json:"operator_code"`
	Name         string   `json:"name"`
	BusType      string   `json:"bus_type"`
	Registration string   `json:"registration"`
	TotalSeats   int      `json:"total_seats"`
	Amenities    []string `json:"amenities"`
}

type Trip struct {
	ID              string     `json:"id"`
	RouteID         string     `json:"route_id"`
	BusID           string     `json:"bus_id"`
	DepartureAt     time.Time  `json:"departure_at"`
	ArrivalAt       time.Time  `json:"arrival_at"`
	SaleOpenAt      time.Time  `json:"sale_open_at"`
	BaseFarePaise   int64      `json:"base_fare_paise"`
	Status          TripStatus `json:"status"`
	HoldTTLSeconds  int        `json:"hold_ttl_seconds"`
	MaxSeatsPerUser int        `json:"max_seats_per_user"`
	TotalSeats      int        `json:"total_seats"`
	OriginCity      string     `json:"origin_city"`
	DestinationCity string     `json:"destination_city"`
	DurationMinutes int        `json:"duration_minutes"`
	DistanceKM      int        `json:"distance_km"`
	BusName         string     `json:"bus_name"`
	BusType         string     `json:"bus_type"`
	BusRegistration string     `json:"bus_registration,omitempty"`
	OperatorName    string     `json:"operator_name"`
	Amenities       []string   `json:"amenities"`
	BoardingPoints  []string   `json:"boarding_points,omitempty"`
	DroppingPoints  []string   `json:"dropping_points,omitempty"`
	AvailableSeats  int        `json:"available_seats"`
	HeldSeats       int        `json:"held_seats"`
	SoldSeats       int        `json:"sold_seats"`
}

type Seat struct {
	ID            string     `json:"id"`
	Label         string     `json:"label"`
	Deck          string     `json:"deck"`
	Row           int        `json:"row"`
	Col           int        `json:"col"`
	Type          string     `json:"seat_type"`
	FarePaise     int64      `json:"fare_paise"`
	Status        SeatStatus `json:"status"`
	HoldExpiresAt *time.Time `json:"hold_expires_at,omitempty"`
}

type Passenger struct {
	Name      string `json:"name"`
	Age       int    `json:"age,omitempty"`
	Gender    string `json:"gender,omitempty"`
	SeatLabel string `json:"seat_label,omitempty"`
}

type Booking struct {
	ID                 string       `json:"id"`
	TripID             string       `json:"trip_id"`
	UserID             string       `json:"user_id"`
	State              BookingState `json:"state"`
	SeatCount          int          `json:"seat_count"`
	RequestedSeats     []string     `json:"requested_seat_ids"`
	AmountPaise        int64        `json:"amount_paise"`
	RefundedPaise      int64        `json:"refunded_paise,omitempty"`
	BoardingPoint      string       `json:"boarding_point,omitempty"`
	DroppingPoint      string       `json:"dropping_point,omitempty"`
	Passengers         []Passenger  `json:"passengers,omitempty"`
	QueueToken         int64        `json:"queue_token"`
	LBTimestampNs      int64        `json:"lb_timestamp_ns,omitempty"`
	RequestTimestamp   time.Time    `json:"request_timestamp"`
	IdempotencyKey     string       `json:"idempotency_key,omitempty"`
	HoldExpiresAt      *time.Time   `json:"hold_expires_at,omitempty"`
	FailureCode        string       `json:"failure_code,omitempty"`
	CancellationReason string       `json:"cancellation_reason,omitempty"`
	CreatedAt          time.Time    `json:"created_at"`
	UpdatedAt          time.Time    `json:"updated_at"`
	ConfirmedAt        *time.Time   `json:"confirmed_at,omitempty"`
	CancelledAt        *time.Time   `json:"cancelled_at,omitempty"`
}

type BookedSeat struct {
	SeatID     string     `json:"seat_id"`
	Label      string     `json:"label"`
	FarePaise  int64      `json:"fare_paise"`
	Deck       string     `json:"deck,omitempty"`
	SeatType   string     `json:"seat_type,omitempty"`
	ReleasedAt *time.Time `json:"released_at,omitempty"`
}

type CancellationTier struct {
	Label         string `json:"label"`
	MinHours      int    `json:"min_hours"`
	RefundPercent int    `json:"refund_percent"`
}

type CancellationPreview struct {
	Allowed             bool               `json:"allowed"`
	Reason              string             `json:"reason,omitempty"`
	HoursUntilDeparture float64            `json:"hours_until_departure"`
	AppliedTier         string             `json:"applied_tier"`
	RefundPercent       int                `json:"refund_percent"`
	BaseAmountPaise     int64              `json:"base_amount_paise"`
	RefundAmountPaise   int64              `json:"refund_amount_paise"`
	CancellationFeePaise int64             `json:"cancellation_fee_paise"`
	Tiers               []CancellationTier `json:"tiers"`
}

type Payment struct {
	ID               string        `json:"id"`
	BookingID        string        `json:"booking_id"`
	Gateway          string        `json:"gateway"`
	GatewayOrderID   string        `json:"gateway_order_id"`
	GatewayPaymentID string        `json:"gateway_payment_id,omitempty"`
	AmountPaise      int64         `json:"amount_paise"`
	Currency         string        `json:"currency"`
	Status           PaymentStatus `json:"status"`
	Attempts         int           `json:"attempts"`
	FailureReason    string        `json:"failure_reason,omitempty"`
	CreatedAt        time.Time     `json:"created_at"`
}

type QueueEntry struct {
	QueueToken   int64
	State        QueueState
	SeatCount    int
	JoinedAt     time.Time
	AdmittedAt   *time.Time
	TerminalAt   *time.Time
	PromotedFrom *string
}

type Notification struct {
	ID        int64      `json:"id"`
	Type      string     `json:"type"`
	Title     string     `json:"title"`
	Body      string     `json:"body"`
	CreatedAt time.Time  `json:"created_at"`
	ReadAt    *time.Time `json:"read_at,omitempty"`
}
