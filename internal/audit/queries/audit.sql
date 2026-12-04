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
WITH feature_history AS (
	SELECT
		COALESCE(MAX(a.created_at) FILTER (WHERE a.created_at <= sqlc.arg(started_at)), '-infinity'::TIMESTAMPTZ) AS deleted_before_start,
		COALESCE(MIN(a.created_at) FILTER (WHERE a.created_at > sqlc.arg(started_at)), 'infinity'::TIMESTAMPTZ) AS deleted_after_start
	FROM
		audits a
	WHERE
		a.feature = sqlc.arg(feature)
		AND a.object_type = 'feature'
		AND a.action = 'deleted'
		AND a.environment_id IS NULL
),
config_keys AS (
	SELECT
		v.key
	FROM
		feature_assignments fa
		JOIN feature_data fd ON fd.name = fa.feature_name
			AND fd.version = fa.version
		JOIN environments e ON e.id = sqlc.arg(environment_id)::UUID
		CROSS JOIN LATERAL jsonb_each(COALESCE(NULLIF(fd."values", 'null'::JSONB), '{}'::JSONB)) AS v(key,
			value)
	WHERE
		fa.id = sqlc.arg(assignment_id)::UUID
		AND fa.feature_name = sqlc.arg(feature)
		AND v.value -> 'config' IS NOT NULL
		AND v.value -> 'config' <> 'null'::JSONB
		AND NOT (COALESCE(v.value -> 'ignoreKind', '[]'::JSONB) ? e.kind::TEXT)
),
env_config_state AS (
	SELECT DISTINCT ON (a.object_id)
		a.object_id,
		a.action
	FROM
		audits a
	WHERE
		a.feature = sqlc.arg(feature)
		AND a.object_type = 'configuration'
		AND a.environment_id = sqlc.arg(environment_id)::UUID
		AND a.action IN ('created', 'updated', 'deleted')
		AND a.created_at <= sqlc.arg(started_at)
		AND a.created_at >(
			SELECT
				deleted_before_start
			FROM
				feature_history)
		ORDER BY
			a.object_id,
			a.created_at DESC,
			a.id DESC
),
env_config_next_state AS (
	SELECT DISTINCT ON (a.object_id)
		a.object_id,
		a.action
	FROM
		audits a
	WHERE
		a.feature = sqlc.arg(feature)
		AND a.object_type = 'configuration'
		AND a.environment_id = sqlc.arg(environment_id)::UUID
		AND a.action IN ('created', 'updated', 'deleted')
		AND a.created_at > sqlc.arg(started_at)
		AND a.created_at <(
			SELECT
				deleted_after_start
			FROM
				feature_history)
		ORDER BY
			a.object_id,
			a.created_at,
			a.id
),
env_overrides AS (
	SELECT
		object_id
	FROM
		env_config_state
	WHERE
		action <> 'deleted'
	UNION
	SELECT
		n.object_id
	FROM
		env_config_next_state n
	WHERE
		n.action IN ('updated', 'deleted')
		AND NOT EXISTS (
			SELECT
				1
			FROM
				env_config_state s
			WHERE
				s.object_id = n.object_id)
		UNION
		SELECT
			c.feature || '/' || c.key AS object_id
		FROM
			configurations_environment c
		WHERE
			c.feature = sqlc.arg(feature)
			AND c.environment_id = sqlc.arg(environment_id)::UUID
			AND c.created <= sqlc.arg(started_at)
			AND c.created >(
				SELECT
					deleted_before_start
				FROM
					feature_history)
				AND NOT EXISTS (
					SELECT
						1
					FROM
						env_config_state s
					WHERE
						s.object_id = c.feature || '/' || c.key)
					AND NOT EXISTS (
						SELECT
							1
						FROM
							env_config_next_state n
						WHERE
							n.object_id = c.feature || '/' || c.key))
				SELECT
					a.actor
				FROM
					audits a
				WHERE
					a.feature = sqlc.arg(feature)
					AND a.created_at <= sqlc.arg(started_at)
					AND ((a.object_type = 'assignment'
							AND a.action = 'created'
							AND a.metadata ->> 'assignmentId' = sqlc.arg(assignment_id)::UUID::TEXT)
						OR (a.object_type = 'configuration'
							AND a.created_at >(
								SELECT
									deleted_before_start
								FROM
									feature_history)
								AND a.object_id IN (
									SELECT
										sqlc.arg(feature)::TEXT || '/' || key
									FROM
										config_keys)
									AND (a.environment_id = sqlc.arg(environment_id)::UUID
										OR (a.environment_id IS NULL
											AND NOT EXISTS (
												SELECT
													1
												FROM
													env_overrides s
												WHERE
													s.object_id = a.object_id)))
										AND (a.action IN ('created', 'deleted')
											OR (a.action = 'updated'
												AND (a.metadata ->> 'valueChanged' = 'true'
													OR (a.metadata ->> 'valueChanged' IS NULL
														AND COALESCE(a.metadata ->> 'secret', 'false') <> 'true'
														AND (a.metadata ->> 'old')::JSONB IS DISTINCT FROM (a.metadata ->> 'new')::JSONB))))))
							ORDER BY
								a.created_at DESC,
								a.id DESC
							LIMIT 1;

