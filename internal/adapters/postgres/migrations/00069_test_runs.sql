-- +goose Up
-- Test runs: executions that changed nothing real, kept apart from the rest. test holds
-- what one did instead of acting, its paper account, what it would have sent and its
-- notes; it is null for a real run, which is all that run stats and lists count.
ALTER TABLE executions ADD COLUMN test jsonb;

CREATE INDEX executions_tests_idx ON executions (workflow_id, id DESC) WHERE test IS NOT NULL;
CREATE INDEX executions_tests_finished_idx ON executions (finished_at) WHERE test IS NOT NULL;

-- +goose Down
DROP INDEX executions_tests_finished_idx;
DROP INDEX executions_tests_idx;
ALTER TABLE executions DROP COLUMN test;
