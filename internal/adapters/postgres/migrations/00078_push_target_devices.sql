-- +goose Up
-- A push target belongs to its device, and goes when the device does. Phones register their
-- own targets from now on. First the targets that belong to no device are dropped: those of
-- no device, of a revoked one, or of a device of another user. Then device_id takes the type
-- of devices.id, uuid, and the foreign key.
DELETE FROM push_targets pt
WHERE NOT EXISTS (
    SELECT 1 FROM devices d
    WHERE d.id::text = pt.device_id AND d.user_id = pt.user_id AND d.revoked_at IS NULL
);

ALTER TABLE push_targets ALTER COLUMN device_id TYPE uuid USING device_id::uuid;

ALTER TABLE push_targets ADD CONSTRAINT push_targets_device_id_fkey
    FOREIGN KEY (device_id) REFERENCES devices (id) ON DELETE CASCADE;

-- +goose Down
ALTER TABLE push_targets DROP CONSTRAINT push_targets_device_id_fkey;
ALTER TABLE push_targets ALTER COLUMN device_id TYPE text USING device_id::text;
