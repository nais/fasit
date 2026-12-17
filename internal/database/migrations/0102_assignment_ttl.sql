-- +goose Up
ALTER TABLE feature_assignments
	ADD COLUMN IF NOT EXISTS expires_at TIMESTAMPTZ;

CREATE INDEX IF NOT EXISTS feature_assignments_expires_at_idx ON feature_assignments(expires_at)
WHERE (active = TRUE AND expires_at IS NOT NULL);

-- +goose Down
DROP INDEX IF EXISTS feature_assignments_expires_at_idx;

ALTER TABLE feature_assignments
	DROP COLUMN IF EXISTS expires_at;

