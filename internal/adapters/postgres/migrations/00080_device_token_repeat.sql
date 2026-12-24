-- +goose Up
-- A phone that lost the answer to a refresh may ask once more with the same token, while
-- nobody used the tokens it gave. parent is the refresh token a token was given for. Those
-- given again replace the ones before: the access token is deleted, the refresh token
-- superseded, so that one shown later tells a copy.
ALTER TABLE device_tokens
    ADD COLUMN parent     bytea,
    ADD COLUMN superseded boolean NOT NULL DEFAULT false;

CREATE INDEX device_tokens_parent ON device_tokens (parent) WHERE parent IS NOT NULL;

-- +goose Down
ALTER TABLE device_tokens
    DROP COLUMN parent,
    DROP COLUMN superseded;
