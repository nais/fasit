-- name: ListTenantsWithEnvironments :many
SELECT
	t.id AS tenant_id,
	t.name AS tenant_name,
	e.id,
	e.name,
	e.kind,
	e.labels,
	e.reconcile,
	ev.value AS gcp_project_id
FROM
	tenants t
	JOIN environments e ON e.tenant_id = t.id
	LEFT JOIN environment_values ev ON ev.environment_id = e.id
		AND ev.key = 'project_id'
		AND ev.secret = FALSE
	ORDER BY
		t.name,
		e.name;

-- name: ListEnvironments :many
SELECT
	e.id,
	t.name AS tenant_name,
	e.name,
	e.kind,
	e.labels,
	e.reconcile,
	ev.value AS gcp_project_id
FROM
	environments e
	JOIN tenants t ON t.id = e.tenant_id
	LEFT JOIN environment_values ev ON ev.environment_id = e.id
		AND ev.key = 'project_id'
		AND ev.secret = FALSE
	ORDER BY
		t.name,
		e.name;

-- name: ListFeatures :many
WITH active_counts AS (
	SELECT
		feature_name,
		COUNT(*)::INT AS n
	FROM
		feature_assignments
	WHERE
		active = TRUE
	GROUP BY
		feature_name
)
SELECT
	f.name,
	f.latest_version,
	COALESCE(fd.description, '')::TEXT AS description,
	COALESCE(fd.source, '')::TEXT AS source,
	COALESCE(ac.n, 0)::INT AS active_assignments
FROM
	features f
	LEFT JOIN feature_data fd ON fd.name = f.name
		AND fd.version = f.latest_version
	LEFT JOIN active_counts ac ON ac.feature_name = f.name
ORDER BY
	f.name;

-- name: GetFeature :one
SELECT
	f.name,
	f.latest_version,
	COALESCE(fd.description, '')::TEXT AS description,
	COALESCE(fd.source, '')::TEXT AS source,
(
		SELECT
			COUNT(*)::INT
		FROM
			feature_assignments fa
		WHERE
			fa.feature_name = f.name
			AND fa.active = TRUE) AS active_assignments
FROM
	features f
	LEFT JOIN feature_data fd ON fd.name = f.name
		AND fd.version = f.latest_version
WHERE
	f.name = @name;

-- name: ListFeatureVersions :many
SELECT
	fd.version,
	fd.chart,
	COALESCE(fd.description, '')::TEXT AS description,
	COALESCE(fd.source, '')::TEXT AS source,
	MAX(COALESCE(fa.created, '0001-01-01 00:00:00+00'))::TIMESTAMPTZ AS last_assigned
FROM
	feature_data fd
	LEFT JOIN feature_assignments fa ON fa.feature_name = fd.name
		AND fa.version = fd.version
WHERE
	fd.name = @feature_name
GROUP BY
	fd.version,
	fd.chart,
	fd.description,
	fd.source
ORDER BY
	MAX(COALESCE(fa.created, '0001-01-01 00:00:00+00')) DESC,
	fd.version DESC;

-- name: ListActiveAssignments :many
SELECT
	id,
	feature_name,
	version,
	target,
	description,
	created,
	expires_at
FROM
	feature_assignments
WHERE
	active = TRUE
	AND (sqlc.narg(feature_name)::TEXT IS NULL
		OR feature_name = sqlc.narg(feature_name)::TEXT)
ORDER BY
	feature_name,
	created DESC;

-- name: GetAssignment :one
SELECT
	id,
	feature_name,
	version,
	target,
	description,
	created,
	expires_at,
	active
FROM
	feature_assignments
WHERE
	id = @id::UUID;

-- name: ListDecisionStatusesForAssignments :many
SELECT
	feature_assignment_id,
	environment_id,
	action,
	message,
	created
FROM
	decision_status
WHERE
	feature_assignment_id = ANY (@assignment_ids::UUID[])
ORDER BY
	feature_assignment_id,
	environment_id;

-- name: ListDeployStatusesForAssignments :many
SELECT
	feature_assignment_id,
	environment_id,
	status,
	created
FROM
	deploy_status
WHERE
	feature_assignment_id = ANY (@assignment_ids::UUID[])
ORDER BY
	feature_assignment_id,
	environment_id;

