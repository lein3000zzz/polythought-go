-- +goose Up
-- Each trading workflow's profit and loss now and then, so that today's can count from
-- midnight, whatever the time zone: the first sample of each quarter of an hour, as every
-- time zone's midnight falls on one. slot is the quarter's start and at when the sample was
-- taken; since is what its profit counts from, as in pnl_extremes. Old ones are deleted as
-- new ones come.
CREATE TABLE pnl_marks (
    workflow_id uuid        NOT NULL REFERENCES workflows (id) ON DELETE CASCADE,
    slot        timestamptz NOT NULL,
    mode        text        NOT NULL CHECK (mode IN ('paper', 'live')),
    since       timestamptz NOT NULL,
    profit      numeric     NOT NULL,
    at          timestamptz NOT NULL,
    PRIMARY KEY (workflow_id, slot, mode)
);

-- +goose Down
DROP TABLE pnl_marks;
