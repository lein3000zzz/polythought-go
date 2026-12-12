-- +goose Up
-- Where users' phones take alerts, one target for each signed-in device: an FCM token,
-- sent to through the push relay, or a UnifiedPush endpoint, sent to straight. Every alert
-- is sealed to the phone's P-256 key (p256dh) and auth secret; the auth secret is itself
-- sealed here by the application's SecretBox, bound to the device. device_id is the
-- device's own ID: its foreign key comes with the devices table.
CREATE TABLE push_targets (
    device_id   text        PRIMARY KEY,
    user_id     uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    kind        text        NOT NULL CHECK (kind IN ('fcm', 'unifiedpush')),
    address     text        NOT NULL,
    p256dh      bytea       NOT NULL,
    auth_sealed bytea       NOT NULL,
    created_at  timestamptz NOT NULL,
    updated_at  timestamptz NOT NULL
);

CREATE INDEX push_targets_user_idx ON push_targets (user_id);

-- +goose Down
DROP TABLE push_targets;
