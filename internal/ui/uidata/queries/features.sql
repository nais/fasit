-- name: FeatureVersions :many
SELECT
	fd.name,
	fd.version,
	fd.description,
	fd.source,
	MAX(COALESCE(fa.created, '0001-01-01 00:00:00+00'))::TIMESTAMPTZ AS last_updated
FROM
	feature_data fd
	LEFT JOIN feature_assignments fa ON fa.feature_name = fd.name
		AND fa.version = fd.version
WHERE
	fd.name = @feature_name
GROUP BY
	fd.name,
	fd.version,
	fd.description,
	fd.source
ORDER BY
	last_updated DESC,
	fd.version DESC;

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
),
orphan_counts AS (
	SELECT
		rs.feature,
		COUNT(*)::INT AS n
	FROM
		release_statuses rs
		JOIN environments e ON e.id = rs.environment_id
	WHERE
		NOT EXISTS (
			SELECT
				1
			FROM
				feature_assignments fa
			WHERE
				fa.feature_name = rs.feature
				AND fa.active = TRUE
				AND e.labels @> fa.target)
		GROUP BY
			rs.feature
)
SELECT
	f.name,
	COALESCE(fd.description, '')::TEXT AS description,
	COALESCE(fd.source, '')::TEXT AS source,
	COALESCE(ac.n, 0)::INT AS active_assignments,
	COALESCE(oc.n, 0)::INT AS orphaned_releases
FROM
	features f
	LEFT JOIN feature_data fd ON fd.name = f.name
		AND fd.version = f.latest_version
	LEFT JOIN active_counts ac ON ac.feature_name = f.name
	LEFT JOIN orphan_counts oc ON oc.feature = f.name
ORDER BY
	f.name;

