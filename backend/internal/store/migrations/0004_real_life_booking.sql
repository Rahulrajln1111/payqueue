-- Real-life bus booking upgrades:
-- 1. Raise per-booking seat limit default to 6 (operator-configurable up to 12).
-- 2. Allow repeat bookings on the same trip once prior bookings are CONFIRMED
--    (while still enforcing at most ONE active queue/checkout slot per user per trip).
-- 3. Store passenger manifest, boarding/dropping points, and cancellation/refund tracking.
-- 4. Support multiple refunds per booking (for partial seat cancellation + full cancellation)
--    while keeping late-capture auto-refunds strictly idempotent.

ALTER TABLE users DROP CONSTRAINT IF EXISTS users_max_seats_per_booking_check;
ALTER TABLE users ALTER COLUMN max_seats_per_booking SET DEFAULT 6;
ALTER TABLE users ADD CONSTRAINT users_max_seats_per_booking_check
    CHECK (max_seats_per_booking BETWEEN 1 AND 12);
UPDATE users SET max_seats_per_booking = 6 WHERE max_seats_per_booking < 6;

ALTER TABLE trips DROP CONSTRAINT IF EXISTS trips_max_seats_per_user_check;
ALTER TABLE trips ALTER COLUMN max_seats_per_user SET DEFAULT 6;
ALTER TABLE trips ADD CONSTRAINT trips_max_seats_per_user_check
    CHECK (max_seats_per_user BETWEEN 1 AND 12);
UPDATE trips SET max_seats_per_user = 6 WHERE max_seats_per_user < 6;

ALTER TABLE bookings DROP CONSTRAINT IF EXISTS bookings_seat_count_check;
ALTER TABLE bookings ADD CONSTRAINT bookings_seat_count_check
    CHECK (seat_count BETWEEN 1 AND 12);

-- Replace active-booking index: block duplicate concurrent queue/hold slots,
-- NOT already-paid CONFIRMED tickets (so riders can book additional seats later).
DROP INDEX IF EXISTS bookings_active_user_trip_idx;
CREATE UNIQUE INDEX IF NOT EXISTS bookings_active_user_trip_idx
    ON bookings (trip_id, user_id)
    WHERE state IN ('QUEUED', 'WAITING', 'SEAT_HELD', 'PAYMENT_PENDING');

ALTER TABLE bookings
    ADD COLUMN IF NOT EXISTS boarding_point      TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS dropping_point      TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS passengers          JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS cancelled_at        TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS cancellation_reason TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS refunded_paise      BIGINT NOT NULL DEFAULT 0;

-- Allow partial seat cancellation followed by cancelling remaining seats on the same booking,
-- while keeping late-capture auto-refunds idempotent.
DROP INDEX IF EXISTS refunds_booking_unique_idx;
CREATE UNIQUE INDEX IF NOT EXISTS refunds_late_capture_unique_idx
    ON refunds (booking_id)
    WHERE reason = 'payment captured after the seat hold expired';
CREATE INDEX IF NOT EXISTS refunds_booking_idx ON refunds (booking_id, created_at DESC);

-- Backfill estimated amount_paise on any historical ₹0 bookings from their trip base fare.
UPDATE bookings b
SET amount_paise = b.seat_count * t.base_fare_paise
FROM trips t
WHERE b.trip_id = t.id AND b.amount_paise = 0;
