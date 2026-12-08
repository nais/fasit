-- +goose Up
CREATE TABLE fasitd_release_images(
	environment_id UUID NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
	feature TEXT NOT NULL,
	-- The release version the images were collected from, stored with them: a later report
	-- without images updates the release status but keeps these.
	feature_version TEXT NOT NULL,
	workload_kind TEXT NOT NULL,
	workload_namespace TEXT NOT NULL,
	workload_name TEXT NOT NULL,
	container TEXT NOT NULL,
	init BOOLEAN NOT NULL,
	reference TEXT NOT NULL,
	digest TEXT NOT NULL,
	CONSTRAINT fasitd_release_images_pkey PRIMARY KEY (environment_id, feature, workload_kind, workload_namespace, workload_name, container)
);

-- No row means never reported, which differs from reporting no images.
CREATE TABLE fasitd_image_reports(
	environment_id UUID PRIMARY KEY REFERENCES environments(id) ON DELETE CASCADE,
	reported_at TIMESTAMPTZ NOT NULL
);

-- +goose Down
DROP TABLE fasitd_image_reports;

DROP TABLE fasitd_release_images;

