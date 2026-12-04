-- name: Create :exec
INSERT INTO audits(
	actor,
	action,
	description,
	object_type,
	object_id,
	feature,
	environment_id,
	metadata)
VALUES (
	@actor,
	@action,
	@description,
	@object_type,
	@object_id,
	@feature,
	@environment_id,
	@metadata);

-- name: ListForFeature :many
SELECT
	a.*,
	e.name AS environment_name,
	t.name AS tenant_name
FROM
	audits a
	LEFT JOIN environments e ON e.id = a.environment_id
	LEFT JOIN tenants t ON t.id = e.tenant_id
WHERE
	a.feature = @feature
ORDER BY
	a.created_at DESC
LIMIT @page_size;

-- name: ListAssignmentsForFeature :many
SELECT
	a.*,
	e.name AS environment_name,
	t.name AS tenant_name
FROM
	audits a
	LEFT JOIN environments e ON e.id = a.environment_id
	LEFT JOIN tenants t ON t.id = e.tenant_id
WHERE
	a.feature = @feature
	AND a.object_type = 'assignment'
ORDER BY
	a.created_at DESC
LIMIT @page_size;

-- name: ListForFeatureInEnvironment :many
SELECT
	a.*,
	e.name AS environment_name,
	t.name AS tenant_name
FROM
	audits a
	LEFT JOIN environments e ON e.id = a.environment_id
	LEFT JOIN tenants t ON t.id = e.tenant_id
WHERE
	a.feature = @feature
	AND a.environment_id = @env_id
ORDER BY
	a.created_at DESC
LIMIT @page_size;

-- name: ListForEnvironment :many
SELECT
	a.*,
	e.name AS environment_name,
	t.name AS tenant_name
FROM
	audits a
	LEFT JOIN environments e ON e.id = a.environment_id
	LEFT JOIN tenants t ON t.id = e.tenant_id
WHERE
	a.environment_id = @env_id
ORDER BY
	a.created_at DESC
LIMIT @page_size;

-- name: ListRecent :many
SELECT
	a.*,
	e.name AS environment_name,
	t.name AS tenant_name
FROM
	audits a
	LEFT JOIN environments e ON e.id = a.environment_id
	LEFT JOIN tenants t ON t.id = e.tenant_id
ORDER BY
	a.created_at DESC
LIMIT @page_size;

-- name: SearchRecent :many
-- Each term must match (AND). The searchable text is built to mirror what the
-- audit table renders: stored enum values plus their display labels
-- (configuration->config, redeploy/triggered->redeployed, environment_value->
-- env value), the live tenant/env name from the join,
-- 'global' for env-less config, and the config value diff from metadata.
SELECT
	a.*,
	e.name AS environment_name,
	t.name AS tenant_name
FROM
	audits a
	LEFT JOIN environments e ON e.id = a.environment_id
	LEFT JOIN tenants t ON t.id = e.tenant_id
WHERE
	NOT EXISTS (
		SELECT
			1
		FROM
			unnest(@terms::TEXT[]) term
		WHERE
			concat_ws(' ', a.action, CASE WHEN a.object_type = 'assignment'
					AND a.action IN ('redeploy', 'triggered') THEN
					'redeployed'
				END, a.object_type, CASE a.object_type
				WHEN 'configuration' THEN
					'config'
				WHEN 'environment_value' THEN
					'env value'
				END, a.object_id, a.feature, t.name || '/' || e.name, e.name, t.name, CASE WHEN a.object_type = 'configuration'
					AND a.environment_id IS NULL THEN
					'global'
				END, a.actor, a.description, a.metadata ->> 'old', a.metadata ->> 'new')
			NOT ILIKE '%' || term || '%')
ORDER BY
	a.created_at DESC
LIMIT @page_size;

-- name: ListGlobalConfigForFeature :many
SELECT
	a.*,
	e.name AS environment_name,
	t.name AS tenant_name
FROM
	audits a
	LEFT JOIN environments e ON e.id = a.environment_id
	LEFT JOIN tenants t ON t.id = e.tenant_id
WHERE
	a.feature = @feature
	AND a.object_type = 'configuration'
	AND a.environment_id IS NULL
ORDER BY
	a.created_at DESC
LIMIT @page_size;

-- name: ListAssignmentCreators :many
SELECT DISTINCT ON (metadata ->> 'assignmentId')
	COALESCE(metadata ->> 'assignmentId', '')::TEXT AS assignment_id,
	actor
FROM
	audits
WHERE
	object_type = 'assignment'
	AND action = 'created'
	AND metadata ->> 'assignmentId' = ANY (@assignment_ids::TEXT[])
ORDER BY
	metadata ->> 'assignmentId',
	created_at ASC;

-- name: LatestDisableReason :one
SELECT
	description
FROM
	audits
WHERE
	feature = @feature
	AND environment_id = @env_id
	AND action = 'disabled'
ORDER BY
	created_at DESC
LIMIT 1;

-- name: LatestDeployActor :one
WITH candidates AS (
	SELECT
		a.actor,
		a.created_at,
		CASE WHEN a.action <> 'updated' THEN
			TRUE
		WHEN a.metadata ->> 'secret' IS DISTINCT FROM 'true'
			AND pg_input_is_valid(a.metadata ->> 'old', 'jsonb')
			AND pg_input_is_valid(a.metadata ->> 'new', 'jsonb') THEN
			(a.metadata ->> 'old')::JSONB <>(a.metadata ->> 'new')::JSONB
		END AS value_changed
	FROM
		audits a
	WHERE
		a.feature = sqlc.arg(feature)
		AND a.created_at >= sqlc.arg(window_start)
		AND a.created_at < sqlc.arg(started_at)
		AND ((a.object_type = 'assignment'
				AND a.action = 'created'
				AND a.metadata ->> 'assignmentId' = sqlc.arg(assignment_id)::UUID::TEXT)
			OR (a.object_type = 'configuration'
				AND a.environment_id = sqlc.arg(environment_id)::UUID
				AND a.action IN ('created', 'updated', 'deleted')))
),
latest AS (
	SELECT
		actor,
		value_changed
	FROM
		candidates
	WHERE
		value_changed IS DISTINCT FROM FALSE
	ORDER BY
		created_at DESC FETCH FIRST 1 ROW WITH TIES
)
SELECT
	(
		CASE WHEN bool_and(value_changed IS TRUE)
			AND count(DISTINCT actor) = 1 THEN
			min(actor)
		ELSE
			''
		END)::TEXT AS actor
FROM
	latest
HAVING
	count(*) > 0;

