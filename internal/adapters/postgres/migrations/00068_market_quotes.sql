-- +goose Up
-- The best bid and ask of the outcome tokens workflows use, recorded from the live market,
-- as Polymarket keeps no history of its books. Each token is kept once, by a number: its
-- ID is some 78 digits, which every row would otherwise repeat.
CREATE TABLE quote_tokens (
    id       bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    token_id text NOT NULL UNIQUE
);

-- A row a token a minute at most, the minute's last quote, and none for a minute it did not
-- change in: the quote before still held. at is when the market gave it. A side with no
-- orders is NULL, as is a size at best the market did not say.
CREATE TABLE market_quotes (
    token    bigint      NOT NULL REFERENCES quote_tokens (id),
    minute   timestamptz NOT NULL,
    at       timestamptz NOT NULL,
    bid      numeric,
    bid_size numeric,
    ask      numeric,
    ask_size numeric,
    PRIMARY KEY (token, minute)
);

-- For the sweep, which drops the minutes past what is kept.
CREATE INDEX market_quotes_by_minute ON market_quotes (minute);

-- +goose Down
DROP TABLE market_quotes;
DROP TABLE quote_tokens;
