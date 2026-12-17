-- name: UpsertFeature :exec
INSERT INTO features(
	name,
	latest_version)
VALUES (
	@name,
	@latest_version)
ON CONFLICT (
	name)
	DO UPDATE SET
		latest_version = EXCLUDED.latest_version;

-- name: FeatureExists :one
SELECT
	EXISTS (
		SELECT
			1
		FROM
			features
		WHERE
			name = @name);

-- name: ListChartVersionsFromFeatureData :many
SELECT
	fd.version
FROM
	feature_data fd
	LEFT JOIN feature_assignments fa ON fa.feature_name = fd.name
		AND fa.version = fd.version
WHERE
	fd.chart = @chart
GROUP BY
	fd.version
ORDER BY
	MAX(fa.created) DESC NULLS LAST,
	fd.version DESC;

-- name: CreateFeatureData :exec
INSERT INTO feature_data(
	name,
	version,
	chart,
	description,
	source,
	kinds,
	dependencies,
	"values",
	default_values,
	timeout,
	tpl_details)
VALUES (
	@feature_name,
	@version,
	@chart,
	@description,
	@source,
(
		@kinds::TEXT[]) ::environment_kind[],
	@dependencies,
	@values,
	@default_values,
	@timeout,
	@tpl_details)
ON CONFLICT (
	name,
	version)
	DO NOTHING;

-- name: LatestFeatureData :one
SELECT
	sqlc.embed(fd)
FROM
	features f
	JOIN feature_data fd ON fd.name = f.name
		AND fd.version = f.latest_version
WHERE
	f.name = @feature_name;

-- name: FeatureDataByVersion :one
SELECT
	sqlc.embed(fd)
FROM
	feature_data fd
WHERE
	fd.name = @feature_name
	AND fd.version = @version;

-- name: FeatureNames :many
SELECT
	name
FROM
	features
ORDER BY
	name;

-- name: LockFeatureForUpdate :one
SELECT
	name
FROM
	features
WHERE
	name = @name
FOR UPDATE;

-- name: CountActiveAssignmentsForFeature :one
SELECT
	COUNT(*)::INT
FROM
	feature_assignments
WHERE
	feature_name = @feature_name
	AND active = TRUE;

-- name: CountInstalledReleasesForFeature :one
SELECT
	COUNT(*)::INT
FROM
	release_statuses
WHERE
	feature = @feature_name;

-- name: DeleteGlobalConfigsByFeature :exec
DELETE FROM configurations_global
WHERE feature = @feature_name;

-- name: DeleteEnvConfigsByFeature :exec
DELETE FROM configurations_environment
WHERE feature = @feature_name;

-- name: DeleteDisabledFeaturesByFeature :exec
DELETE FROM disabled_features
WHERE feature = @feature_name;

-- name: DeleteFeature :exec
DELETE FROM features
WHERE name = @name;

