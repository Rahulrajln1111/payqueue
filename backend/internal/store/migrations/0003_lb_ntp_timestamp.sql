-- Authoritative Load Balancer NTP arrival timestamps for fair multi-node queue ordering.

ALTER TABLE bookings
    ADD COLUMN IF NOT EXISTS lb_timestamp_ns BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS request_timestamp TIMESTAMPTZ NOT NULL DEFAULT now();

ALTER TABLE queue_entries
    ADD COLUMN IF NOT EXISTS lb_timestamp_ns BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS request_timestamp TIMESTAMPTZ NOT NULL DEFAULT now();

CREATE INDEX IF NOT EXISTS bookings_trip_fair_order_idx
    ON bookings (trip_id, lb_timestamp_ns ASC, queue_token ASC)
    WHERE state IN ('QUEUED', 'WAITING');
