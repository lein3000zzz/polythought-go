-- +goose Up
-- Throttle and Only new may count an item only once an order placed for it fills. Until
-- then its entry is pending: it counts as any other does, and no sweep or trim forgets
-- it. claim names the entry, for the orders of the item to commit or release it; run is
-- the execution that holds it while the run is under way.
ALTER TABLE node_memory ADD COLUMN claim text;
ALTER TABLE node_memory ADD COLUMN pending boolean NOT NULL DEFAULT false;
ALTER TABLE node_memory ADD COLUMN run uuid;

CREATE INDEX node_memory_claim_idx ON node_memory (claim) WHERE claim IS NOT NULL;
CREATE INDEX node_memory_run_idx ON node_memory (run) WHERE run IS NOT NULL;
CREATE INDEX node_memory_pending_idx ON node_memory (workflow_id) WHERE pending;

-- An order keeps the claims of the item it was placed for, each with its state; NULL for
-- none. claims_pending says one of them is still pending, for finding them quickly.
ALTER TABLE orders ADD COLUMN claims jsonb;
ALTER TABLE orders ADD COLUMN claims_pending boolean NOT NULL DEFAULT false;

CREATE INDEX orders_claims_pending_idx ON orders (workflow_id) WHERE claims_pending;

-- +goose Down
DROP INDEX orders_claims_pending_idx;
ALTER TABLE orders DROP COLUMN claims_pending;
ALTER TABLE orders DROP COLUMN claims;

DROP INDEX node_memory_pending_idx;
DROP INDEX node_memory_run_idx;
DROP INDEX node_memory_claim_idx;
DELETE FROM node_memory WHERE pending;
ALTER TABLE node_memory DROP COLUMN run;
ALTER TABLE node_memory DROP COLUMN pending;
ALTER TABLE node_memory DROP COLUMN claim;
