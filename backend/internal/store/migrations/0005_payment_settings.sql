-- Runtime-switchable payment gateway & merchant bank settlement configuration.
-- Secret keys are stored encrypted with AES-256-GCM derived from JWT_SECRET.
-- Defaults to 'mock' (Sandbox PSP simulation mode ON).

CREATE TABLE IF NOT EXISTS payment_settings (
    id                        INT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    active_gateway            TEXT NOT NULL DEFAULT 'mock' CHECK (active_gateway IN ('mock', 'razorpay', 'stripe')),
    bank_account_holder       TEXT NOT NULL DEFAULT '',
    bank_name                 TEXT NOT NULL DEFAULT '',
    bank_account_masked       TEXT NOT NULL DEFAULT '',
    bank_ifsc                 TEXT NOT NULL DEFAULT '',
    settlement_upi_id         TEXT NOT NULL DEFAULT '',
    razorpay_key_id           TEXT NOT NULL DEFAULT '',
    razorpay_key_secret_enc   TEXT NOT NULL DEFAULT '',
    razorpay_webhook_enc      TEXT NOT NULL DEFAULT '',
    stripe_publishable_key    TEXT NOT NULL DEFAULT '',
    stripe_secret_key_enc     TEXT NOT NULL DEFAULT '',
    stripe_webhook_enc        TEXT NOT NULL DEFAULT '',
    updated_by                UUID REFERENCES users (id) ON DELETE SET NULL,
    updated_at                TIMESTAMPTZ NOT NULL DEFAULT now()
);

INSERT INTO payment_settings (id, active_gateway)
VALUES (1, 'mock')
ON CONFLICT (id) DO NOTHING;
