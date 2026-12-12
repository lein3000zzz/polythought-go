-- +goose Up
-- Backtests: a workflow replayed over a past period on a simulated clock. workflow is the
-- workflow as saved when the backtest was asked for, at workflow_version: what it replays,
-- whatever changes later. summary is what it came to, so far while it runs.
CREATE TABLE backtests (
    id               uuid PRIMARY KEY,
    workflow_id      uuid        NOT NULL REFERENCES workflows (id) ON DELETE CASCADE,
    owner_id         uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    workflow_version integer     NOT NULL,
    workflow         jsonb       NOT NULL,
    period_from      timestamptz NOT NULL,
    period_to        timestamptz NOT NULL CHECK (period_to > period_from),
    cash             numeric     NOT NULL CHECK (cash > 0),
    status           text        NOT NULL CHECK (status IN ('queued', 'running', 'succeeded', 'failed', 'cancelled')),
    error            text        NOT NULL DEFAULT '',
    created_at       timestamptz NOT NULL,
    started_at       timestamptz,
    finished_at      timestamptz,
    progress_at      timestamptz,
    runs             integer     NOT NULL DEFAULT 0,
    summary          jsonb
);

CREATE INDEX backtests_workflow_idx ON backtests (workflow_id, id DESC);
CREATE INDEX backtests_waiting_idx ON backtests (created_at) WHERE status IN ('queued', 'running');
CREATE INDEX backtests_finished_idx ON backtests (finished_at) WHERE finished_at IS NOT NULL;

-- What a backtest's account was worth as it went: a point an hour of its simulated time
-- at most, with the runs in it, and one at its end.
CREATE TABLE backtest_equity (
    backtest_id uuid        NOT NULL REFERENCES backtests (id) ON DELETE CASCADE,
    at          timestamptz NOT NULL,
    cash        numeric     NOT NULL,
    equity      numeric     NOT NULL,
    PRIMARY KEY (backtest_id, at)
);

-- A backtest's runs are executions of its own: test runs, as they change nothing real,
-- kept apart from the workflow's and from its test runs, and deleted with the backtest.
ALTER TABLE executions ADD COLUMN backtest_id uuid REFERENCES backtests (id) ON DELETE CASCADE;

CREATE INDEX executions_backtest_idx ON executions (backtest_id, id DESC) WHERE backtest_id IS NOT NULL;

-- When a dataset's rows were last replaced whole: a backtest reads one replaced after its
-- time as it is now, flagged, as the rows it had then are gone.
ALTER TABLE datasets ADD COLUMN replaced_at timestamptz;

-- +goose Down
ALTER TABLE datasets DROP COLUMN replaced_at;
DROP INDEX executions_backtest_idx;
ALTER TABLE executions DROP COLUMN backtest_id;
DROP TABLE backtest_equity;
DROP TABLE backtests;
