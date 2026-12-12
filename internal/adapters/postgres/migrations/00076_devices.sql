-- +goose Up
-- Phones signed in to an account as devices, for the companion app. A device has rotating
-- tokens of its own, kept as their hashes, and an ECDSA P-256 public key that its step-up
-- signatures verify against. refreshed_at is when its tokens were last issued: it stays
-- signed in while it refreshes within the instance's inactivity window.
CREATE TABLE devices (
    id           uuid PRIMARY KEY,
    user_id      uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name         text        NOT NULL,
    platform     text        NOT NULL,
    signing_key  text        NOT NULL,
    created_at   timestamptz NOT NULL,
    last_seen_at timestamptz NOT NULL,
    refreshed_at timestamptz NOT NULL,
    revoked_at   timestamptz
);

CREATE INDEX devices_user ON devices (user_id, created_at);

-- A device's access and refresh tokens. A refresh token works once: used_at is set as it
-- rotates, so one used again shows it was copied.
CREATE TABLE device_tokens (
    hash       bytea PRIMARY KEY,
    device_id  uuid        NOT NULL REFERENCES devices (id) ON DELETE CASCADE,
    kind       text        NOT NULL CHECK (kind IN ('access', 'refresh')),
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    used_at    timestamptz
);

CREATE INDEX device_tokens_device ON device_tokens (device_id);
CREATE INDEX device_tokens_expires ON device_tokens (expires_at);

-- A code that signs a phone in, shown at a browser: single use, for minutes. A user has one
-- at most; a new one replaces the last.
CREATE TABLE device_pairing_codes (
    code_hash  bytea PRIMARY KEY,
    user_id    uuid        NOT NULL UNIQUE REFERENCES users (id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL
);

-- The nonces a device signs its step-up requests with: single use, for a minute.
CREATE TABLE device_nonces (
    nonce_hash bytea PRIMARY KEY,
    device_id  uuid        NOT NULL REFERENCES devices (id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL
);

CREATE INDEX device_nonces_device ON device_nonces (device_id);

-- A held action may now be decided on a phone, with a step-up signature.
ALTER TABLE confirmations DROP CONSTRAINT confirmations_decided_via_check;
ALTER TABLE confirmations ADD CONSTRAINT confirmations_decided_via_check
    CHECK (decided_via IN ('', 'app', 'telegram', 'agent', 'phone'));

-- +goose Down
ALTER TABLE confirmations DROP CONSTRAINT confirmations_decided_via_check;
UPDATE confirmations SET decided_via = 'app' WHERE decided_via = 'phone';
ALTER TABLE confirmations ADD CONSTRAINT confirmations_decided_via_check
    CHECK (decided_via IN ('', 'app', 'telegram', 'agent'));
DROP TABLE device_nonces;
DROP TABLE device_pairing_codes;
DROP TABLE device_tokens;
DROP TABLE devices;
