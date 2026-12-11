-- +goose Up
-- A paper order resting on the book keeps its place in the queue at its price: the shares
-- ahead of it there, which trades at that price use up before it fills. NULL for orders
-- that never rested on paper, and for those placed before this was kept.
ALTER TABLE orders ADD COLUMN queue_ahead numeric CHECK (queue_ahead >= 0);

-- +goose Down
ALTER TABLE orders DROP COLUMN queue_ahead;
