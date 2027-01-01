-- 0017_billing_dark: groundwork for paid plans, inactive until configured (spec 005 section C).
-- One subscription per parent: keep the newest row, then the unique index (0002 already made it; this is the guard).
-- The row kept per parent: an active one first, then the most recently updated. Removed rows are copied aside first.
CREATE TABLE IF NOT EXISTS subscriptions_dedupe_backup AS SELECT * FROM subscriptions WHERE 0;
INSERT INTO subscriptions_dedupe_backup SELECT s.* FROM subscriptions s WHERE s.rowid NOT IN (
    SELECT rowid FROM (SELECT rowid, ROW_NUMBER() OVER (PARTITION BY parent_id ORDER BY (status = 'active') DESC, updated_at DESC, rowid DESC) AS n FROM subscriptions) WHERE n = 1);
DELETE FROM subscriptions WHERE rowid NOT IN (
    SELECT rowid FROM (SELECT rowid, ROW_NUMBER() OVER (PARTITION BY parent_id ORDER BY (status = 'active') DESC, updated_at DESC, rowid DESC) AS n FROM subscriptions) WHERE n = 1);
CREATE UNIQUE INDEX IF NOT EXISTS idx_subscriptions_parent_unique ON subscriptions(parent_id);

ALTER TABLE subscriptions ADD COLUMN stripe_customer_id TEXT;
CREATE INDEX IF NOT EXISTS idx_subscriptions_stripe_customer ON subscriptions(stripe_customer_id);

-- Every webhook event is inserted first: a second delivery hits the primary key and does no work.
CREATE TABLE IF NOT EXISTS payment_events (
    event_id     TEXT PRIMARY KEY,
    type         TEXT NOT NULL,
    received_at  TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    processed_at TEXT
);

-- Old values of a bulk change, so an admin can reverse it (grandfather_trial).
CREATE TABLE IF NOT EXISTS migration_backup (
    parent_id     TEXT NOT NULL,
    old_status    TEXT NOT NULL,
    old_trial_end TEXT,
    old_json      TEXT NOT NULL DEFAULT '{}',
    bulk_id       TEXT NOT NULL,
    new_trial_end TEXT,
    created_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
    reversed_at   TEXT,
    PRIMARY KEY (bulk_id, parent_id)
);

-- Small key/value state owned by billing (grandfather T0 lives here: stored once, never overwritten by a config save).
CREATE TABLE IF NOT EXISTS billing_state (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
