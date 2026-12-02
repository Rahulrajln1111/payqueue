-- PayQueue · Bus ticket booking with dual-queue admission control.
-- Money is stored in paise (INR minor units) everywhere.

CREATE TABLE IF NOT EXISTS users (
    id                    UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    email                 TEXT NOT NULL UNIQUE,
    password_hash         TEXT NOT NULL,
    full_name             TEXT NOT NULL,
    phone                 TEXT NOT NULL DEFAULT '',
    role                  TEXT NOT NULL DEFAULT 'user' CHECK (role IN ('user', 'admin')),
    max_seats_per_booking INT  NOT NULL DEFAULT 4 CHECK (max_seats_per_booking BETWEEN 1 AND 6),
    created_at            TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS users_email_lower_idx ON users (lower(email));

CREATE TABLE IF NOT EXISTS operators (
    id   UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name TEXT NOT NULL,
    code TEXT NOT NULL UNIQUE
);

CREATE TABLE IF NOT EXISTS buses (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    operator_id  UUID NOT NULL REFERENCES operators (id),
    name         TEXT NOT NULL,
    bus_type     TEXT NOT NULL CHECK (bus_type IN ('AC_SLEEPER', 'NON_AC_SLEEPER', 'AC_SEATER', 'NON_AC_SEATER')),
    registration TEXT NOT NULL DEFAULT '',
    total_seats  INT  NOT NULL CHECK (total_seats BETWEEN 1 AND 60),
    amenities    TEXT[] NOT NULL DEFAULT '{}'
);

CREATE TABLE IF NOT EXISTS routes (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    origin_city       TEXT NOT NULL,
    destination_city  TEXT NOT NULL,
    distance_km       INT  NOT NULL,
    duration_minutes  INT  NOT NULL,
    UNIQUE (origin_city, destination_city)
);
CREATE INDEX IF NOT EXISTS routes_cities_idx ON routes (lower(origin_city), lower(destination_city));

CREATE TABLE IF NOT EXISTS trips (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    route_id           UUID NOT NULL REFERENCES routes (id),
    bus_id             UUID NOT NULL REFERENCES buses (id),
    departure_at       TIMESTAMPTZ NOT NULL,
    arrival_at         TIMESTAMPTZ NOT NULL,
    sale_open_at       TIMESTAMPTZ NOT NULL,
    base_fare_paise    BIGINT NOT NULL CHECK (base_fare_paise >= 100),
    status             TEXT NOT NULL DEFAULT 'SCHEDULED' CHECK (status IN ('SCHEDULED', 'OPEN', 'COMPLETE', 'CLOSED')),
    hold_ttl_seconds   INT NOT NULL DEFAULT 300 CHECK (hold_ttl_seconds BETWEEN 30 AND 1800),
    max_seats_per_user INT NOT NULL DEFAULT 4 CHECK (max_seats_per_user BETWEEN 1 AND 6),
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (bus_id, departure_at)
);
CREATE INDEX IF NOT EXISTS trips_route_departure_idx ON trips (route_id, departure_at);
CREATE INDEX IF NOT EXISTS trips_sale_idx ON trips (status, sale_open_at);

-- One row per physical seat per trip. This table is the single source of truth for allocation.
CREATE TABLE IF NOT EXISTS seats (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    trip_id         UUID NOT NULL REFERENCES trips (id) ON DELETE CASCADE,
    label           TEXT NOT NULL,
    deck            TEXT NOT NULL CHECK (deck IN ('LOWER', 'UPPER')),
    row_no          INT  NOT NULL,
    col_no          INT  NOT NULL,
    seat_type       TEXT NOT NULL CHECK (seat_type IN ('SEATER', 'SLEEPER')),
    fare_paise      BIGINT NOT NULL,
    status          TEXT NOT NULL DEFAULT 'AVAILABLE' CHECK (status IN ('AVAILABLE', 'HELD', 'SOLD')),
    holder_user_id  UUID REFERENCES users (id),
    booking_id      UUID,
    hold_expires_at TIMESTAMPTZ,
    version         BIGINT NOT NULL DEFAULT 0,
    UNIQUE (trip_id, label)
);
CREATE INDEX IF NOT EXISTS seats_trip_status_idx ON seats (trip_id, status);
CREATE INDEX IF NOT EXISTS seats_layout_idx ON seats (trip_id, deck, row_no, col_no);
CREATE INDEX IF NOT EXISTS seats_hold_expiry_idx ON seats (hold_expires_at) WHERE status = 'HELD';
CREATE INDEX IF NOT EXISTS seats_holder_idx ON seats (holder_user_id) WHERE holder_user_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS bookings (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    trip_id            UUID NOT NULL REFERENCES trips (id) ON DELETE CASCADE,
    user_id            UUID NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    state              TEXT NOT NULL CHECK (state IN ('QUEUED', 'WAITING', 'SEAT_HELD', 'PAYMENT_PENDING',
                                                      'CONFIRMED', 'FAILED', 'EXPIRED', 'SOLD_OUT', 'CANCELLED')),
    seat_count         INT  NOT NULL CHECK (seat_count BETWEEN 1 AND 6),
    requested_seat_ids TEXT[] NOT NULL DEFAULT '{}',
    amount_paise       BIGINT NOT NULL DEFAULT 0,
    queue_token        BIGINT NOT NULL DEFAULT 0,
    idempotency_key    TEXT NOT NULL UNIQUE,
    hold_expires_at    TIMESTAMPTZ,
    failure_code       TEXT NOT NULL DEFAULT '',
    version            BIGINT NOT NULL DEFAULT 0,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    confirmed_at       TIMESTAMPTZ
);
-- Exactly one live booking per user per trip: a user cannot hold two queue slots.
CREATE UNIQUE INDEX IF NOT EXISTS bookings_active_user_trip_idx
    ON bookings (trip_id, user_id)
    WHERE state IN ('QUEUED', 'WAITING', 'SEAT_HELD', 'PAYMENT_PENDING', 'CONFIRMED');
CREATE INDEX IF NOT EXISTS bookings_expiry_idx ON bookings (hold_expires_at)
    WHERE state IN ('SEAT_HELD', 'PAYMENT_PENDING');
CREATE INDEX IF NOT EXISTS bookings_trip_state_idx ON bookings (trip_id, state);
CREATE INDEX IF NOT EXISTS bookings_user_idx ON bookings (user_id, created_at DESC);

CREATE TABLE IF NOT EXISTS booking_seats (
    booking_id  UUID NOT NULL REFERENCES bookings (id) ON DELETE CASCADE,
    seat_id     UUID NOT NULL REFERENCES seats (id),
    trip_id     UUID NOT NULL,
    label       TEXT NOT NULL,
    fare_paise  BIGINT NOT NULL,
    released_at TIMESTAMPTZ,
    PRIMARY KEY (booking_id, seat_id)
);
-- A seat can be attached to at most one live booking at a time.
CREATE UNIQUE INDEX IF NOT EXISTS booking_seats_live_seat_idx ON booking_seats (seat_id) WHERE released_at IS NULL;

CREATE TABLE IF NOT EXISTS payment_transactions (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    booking_id         UUID NOT NULL REFERENCES bookings (id) ON DELETE CASCADE,
    gateway            TEXT NOT NULL,
    gateway_order_id   TEXT NOT NULL UNIQUE,
    gateway_payment_id TEXT NOT NULL DEFAULT '',
    amount_paise       BIGINT NOT NULL,
    currency           TEXT NOT NULL DEFAULT 'INR',
    status             TEXT NOT NULL CHECK (status IN ('CREATED', 'PENDING', 'SUCCESS', 'FAILED', 'REFUNDED')),
    idempotency_key    TEXT NOT NULL,
    attempts           INT  NOT NULL DEFAULT 0,
    failure_reason     TEXT NOT NULL DEFAULT '',
    last_event         JSONB,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- One gateway order per booking hold; retries reuse the same order (Razorpay allows this).
CREATE UNIQUE INDEX IF NOT EXISTS payment_tx_booking_idx ON payment_transactions (booking_id);

CREATE TABLE IF NOT EXISTS refunds (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    booking_id        UUID NOT NULL REFERENCES bookings (id) ON DELETE CASCADE,
    payment_id        TEXT NOT NULL DEFAULT '',
    gateway           TEXT NOT NULL,
    gateway_refund_id TEXT NOT NULL DEFAULT '',
    amount_paise      BIGINT NOT NULL,
    reason            TEXT NOT NULL,
    status            TEXT NOT NULL CHECK (status IN ('PENDING', 'PROCESSED', 'FAILED')),
    attempts          INT NOT NULL DEFAULT 0,
    last_error        TEXT NOT NULL DEFAULT '',
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    processed_at      TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS refunds_pending_idx ON refunds (status) WHERE status = 'PENDING';

CREATE TABLE IF NOT EXISTS webhook_events (
    event_id    TEXT PRIMARY KEY,
    gateway     TEXT NOT NULL,
    event_type  TEXT NOT NULL,
    payload     JSONB NOT NULL,
    received_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS queue_entries (
    id                        BIGSERIAL PRIMARY KEY,
    trip_id                   UUID NOT NULL REFERENCES trips (id) ON DELETE CASCADE,
    user_id                   UUID NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    queue_token               BIGINT NOT NULL,
    state                     TEXT NOT NULL CHECK (state IN ('WAITING', 'ADMITTED', 'PAID', 'FAILED', 'EXPIRED', 'LEFT', 'SOLD_OUT')),
    seat_count                INT NOT NULL,
    requested_seat_ids        TEXT[] NOT NULL DEFAULT '{}',
    joined_at                 TIMESTAMPTZ NOT NULL DEFAULT now(),
    admitted_at               TIMESTAMPTZ,
    terminal_at               TIMESTAMPTZ,
    promoted_from_failure_of  UUID,
    UNIQUE (trip_id, queue_token)
);
CREATE UNIQUE INDEX IF NOT EXISTS queue_entries_live_user_idx
    ON queue_entries (trip_id, user_id) WHERE state IN ('WAITING', 'ADMITTED');
CREATE INDEX IF NOT EXISTS queue_entries_trip_idx ON queue_entries (trip_id, state);

CREATE TABLE IF NOT EXISTS notifications (
    id         BIGSERIAL PRIMARY KEY,
    user_id    UUID NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    trip_id    UUID,
    type       TEXT NOT NULL,
    title      TEXT NOT NULL,
    body       TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    read_at    TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS notifications_user_idx ON notifications (user_id, created_at DESC);

-- Transactional outbox: realtime fan-out and audit trail survive process crashes.
CREATE TABLE IF NOT EXISTS outbox (
    id           BIGSERIAL PRIMARY KEY,
    topic        TEXT NOT NULL,
    aggregate_id TEXT NOT NULL,
    payload      JSONB NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    published_at TIMESTAMPTZ,
    attempts     INT NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS outbox_unpublished_idx ON outbox (id) WHERE published_at IS NULL;

CREATE TABLE IF NOT EXISTS audit_events (
    id            BIGSERIAL PRIMARY KEY,
    actor_user_id UUID,
    trip_id       UUID,
    action        TEXT NOT NULL,
    detail        JSONB NOT NULL DEFAULT '{}',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS audit_trip_idx ON audit_events (trip_id, created_at DESC);
