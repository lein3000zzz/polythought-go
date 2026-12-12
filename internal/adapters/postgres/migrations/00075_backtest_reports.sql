-- +goose Up
-- A backtest's report, worked out as it ended: its profit and loss, drawdown, trades,
-- markets, runs and what it would have sent. orders are its orders as they ended, for
-- download. Both go with the backtest.
ALTER TABLE backtests ADD COLUMN report jsonb, ADD COLUMN orders jsonb;

-- A user's backtests, of every workflow of theirs, the newest first.
CREATE INDEX backtests_owner_idx ON backtests (owner_id, id DESC);

-- +goose Down
DROP INDEX backtests_owner_idx;
ALTER TABLE backtests DROP COLUMN orders, DROP COLUMN report;
