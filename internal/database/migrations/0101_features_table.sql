-- +goose Up
CREATE TABLE IF NOT EXISTS features(
	name TEXT PRIMARY KEY,
	latest_version TEXT,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

INSERT INTO features(
	name,
	latest_version)
SELECT
	all_names.name,
	latest.version
FROM (
	SELECT
		name
	FROM
		feature_data
	UNION
	SELECT
		feature_name
	FROM
		feature_assignments
	UNION
	SELECT
		feature
	FROM
		configurations_global
	UNION
	SELECT
		feature
	FROM
		configurations_environment
	UNION
	SELECT
		feature
	FROM
		disabled_features) all_names
	LEFT JOIN LATERAL (
		SELECT
			fd.version
		FROM
			feature_data fd
			LEFT JOIN feature_assignments d ON d.feature_name = fd.name
				AND d.version = fd.version
		WHERE
			fd.name = all_names.name
		ORDER BY
			COALESCE(d.active, FALSE) DESC,
			d.created DESC NULLS LAST,
			fd.version DESC
		LIMIT 1) latest ON TRUE
WHERE
	all_names.name <> ''
ON CONFLICT (name)
	DO UPDATE SET
		latest_version = COALESCE(EXCLUDED.latest_version, features.latest_version);

-- +goose Down
DROP TABLE IF EXISTS features;

