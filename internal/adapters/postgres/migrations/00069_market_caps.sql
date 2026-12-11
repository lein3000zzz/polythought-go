-- +goose Up
-- The most a user puts in any one market across all their workflows, in dollars, on paper
-- and live apart: NULL for no cap. Every buy is checked against it as it is placed.
ALTER TABLE users
    ADD COLUMN max_market_paper numeric CHECK (max_market_paper > 0),
    ADD COLUMN max_market_live  numeric CHECK (max_market_live > 0);

-- What the check reads: a user's holdings with shares in a mode and market, and their
-- orders resting on the book or pending in a mode.
CREATE INDEX holdings_open_by_owner ON holdings (owner_id, mode, market_id) WHERE shares > 0;
CREATE INDEX orders_unsettled_by_owner ON orders (owner_id, mode) WHERE status IN ('open', 'pending');

-- +goose Down
DROP INDEX orders_unsettled_by_owner;
DROP INDEX holdings_open_by_owner;
ALTER TABLE users DROP COLUMN max_market_live, DROP COLUMN max_market_paper;
