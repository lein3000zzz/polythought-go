-- +goose Up
-- The trade archive: markets' past trades, paged back from Polymarket, whose Data API lists
-- a market's trades only newest first. Each market and each outcome token is kept once, by
-- a number, which a trade row then holds in place of their long IDs.
CREATE TABLE archive_markets (
    id         integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    market     text        NOT NULL UNIQUE,
    title      text        NOT NULL DEFAULT '',
    slug       text        NOT NULL DEFAULT '',
    event_slug text        NOT NULL DEFAULT '',
    -- How many trades it holds, for the storage cap without counting them each time.
    trades     bigint      NOT NULL DEFAULT 0,
    -- When it was last asked for: past the cap, the market read longest ago goes first.
    read_at    timestamptz NOT NULL
);

CREATE INDEX archive_markets_by_read ON archive_markets (read_at);

CREATE TABLE archive_tokens (
    id       integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    market   integer NOT NULL REFERENCES archive_markets (id) ON DELETE CASCADE,
    token_id text    NOT NULL UNIQUE,
    outcome  text    NOT NULL DEFAULT ''
);

CREATE INDEX archive_tokens_by_market ON archive_tokens (market);

-- The spans of a market's trades held whole: every trade from since to until, both to the
-- second. cursor is Polymarket's, to page on back from: its pages reach every trade before
-- since. first says the market's first trade is in the span.
CREATE TABLE archive_spans (
    id     bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    market integer     NOT NULL REFERENCES archive_markets (id) ON DELETE CASCADE,
    since  timestamptz NOT NULL,
    until  timestamptz NOT NULL,
    cursor text        NOT NULL DEFAULT '',
    first  boolean     NOT NULL DEFAULT false,
    CHECK (since <= until)
);

CREATE INDEX archive_spans_by_market ON archive_spans (market, since);

-- A trade is its market's, at a second, in a transaction: n tells apart the trades one
-- transaction made in the market, 0 for the first. tx and wallet are their bytes, 32 and
-- 20. token is an archive_tokens number, with no foreign key: dropping a market's tokens
-- would otherwise look through every trade for theirs.
CREATE TABLE archive_trades (
    market integer     NOT NULL REFERENCES archive_markets (id) ON DELETE CASCADE,
    at     timestamptz NOT NULL,
    tx     bytea       NOT NULL,
    n      smallint    NOT NULL,
    token  integer     NOT NULL,
    buy    boolean     NOT NULL,
    price  numeric     NOT NULL,
    size   numeric     NOT NULL,
    wallet bytea       NOT NULL,
    PRIMARY KEY (market, at, tx, n)
);

-- +goose Down
DROP TABLE archive_trades;
DROP TABLE archive_spans;
DROP TABLE archive_tokens;
DROP TABLE archive_markets;
