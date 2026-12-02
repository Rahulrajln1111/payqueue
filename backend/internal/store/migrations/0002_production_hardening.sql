-- Production hardening indexes and uniqueness guards.

-- Fast reconciliation lookup on pending/created orders without scanning terminal history.
CREATE INDEX IF NOT EXISTS payment_tx_reconcile_idx
    ON payment_transactions (updated_at ASC)
    WHERE status IN ('CREATED', 'PENDING');

-- At most one refund record per booking hold; makes late-capture auto-refunds idempotent.
CREATE UNIQUE INDEX IF NOT EXISTS refunds_booking_unique_idx
    ON refunds (booking_id);

-- Fast live-seat lookup by booking_id during ticket rendering and queue snapshots.
CREATE INDEX IF NOT EXISTS booking_seats_booking_live_idx
    ON booking_seats (booking_id)
    WHERE released_at IS NULL;
