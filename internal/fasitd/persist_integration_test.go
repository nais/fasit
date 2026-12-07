//go:build integration_test

package fasitd

import (
	"context"
	"fmt"
	"testing"

	"github.com/nais/fasit/internal/fasitd/fasitdsql"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nais/fasit/internal/fasitd/protogen"
	"github.com/nais/fasit/internal/testinfra"
)

func TestSetReleasesStoresImages(t *testing.T) {
	ctx := context.Background()
	db := testinfra.Start(ctx, t)

	tenantID, envID := uuid.New(), uuid.New()
	fixtures := []string{
		fmt.Sprintf("INSERT INTO tenants (id, name) VALUES ('%s', 'acme')", tenantID),
		fmt.Sprintf("INSERT INTO environments (id, tenant_id, name, kind) VALUES ('%s', '%s', 'dev', 'tenant')", envID, tenantID),
	}

	web := func(reference string) *protogen.Release {
		return &protogen.Release{
			Name: "web", Version: "1.0.0", Status: "deployed", Revision: 1,
			Workloads: []*protogen.ReleaseWorkload{{
				Kind: "Deployment", Namespace: "nais-system", Name: "web",
				Containers: []*protogen.ContainerImage{{Container: "web", Reference: reference}},
			}},
		}
	}

	t.Run("a report with images replaces the stored images", func(t *testing.T) {
		pool := db.Pool(ctx, t)
		ctx := testinfra.Context(ctx, pool)
		testinfra.Exec(ctx, t, pool, fixtures...)
		s := &Server{pool: pool}

		if err := s.setReleases(ctx, envID, &protogen.ReleaseInventory{CreatedUnix: 100, ImagesReported: true, Releases: []*protogen.Release{web("registry.example/web:1")}}); err != nil {
			t.Fatal(err)
		}
		if err := s.setReleases(ctx, envID, &protogen.ReleaseInventory{CreatedUnix: 200, ImagesReported: true, Releases: []*protogen.Release{web("registry.example/web:2")}}); err != nil {
			t.Fatal(err)
		}
		if got := references(ctx, t, pool, envID); len(got) != 1 || got[0] != "registry.example/web:2" {
			t.Errorf("references = %v, want only the second report's", got)
		}
		if got := reportedAt(ctx, t, pool, envID); got != 200 {
			t.Errorf("reported_at = %d, want 200", got)
		}
	})

	t.Run("a report without images keeps the stored images", func(t *testing.T) {
		pool := db.Pool(ctx, t)
		ctx := testinfra.Context(ctx, pool)
		testinfra.Exec(ctx, t, pool, fixtures...)
		s := &Server{pool: pool}

		if err := s.setReleases(ctx, envID, &protogen.ReleaseInventory{CreatedUnix: 100, ImagesReported: true, Releases: []*protogen.Release{web("registry.example/web:1")}}); err != nil {
			t.Fatal(err)
		}
		if err := s.setReleases(ctx, envID, &protogen.ReleaseInventory{CreatedUnix: 200, Releases: []*protogen.Release{{Name: "web", Version: "1.0.1", Status: "deployed"}}}); err != nil {
			t.Fatal(err)
		}
		if got := references(ctx, t, pool, envID); len(got) != 1 || got[0] != "registry.example/web:1" {
			t.Errorf("references = %v, want the earlier report's", got)
		}
		images, err := fasitdsql.New(pool).ListFeatureImages(ctx, envID)
		if err != nil {
			t.Fatal(err)
		}
		if len(images) != 1 || images[0].FeatureVersion != "1.0.0" {
			t.Errorf("ListFeatureImages = %+v, want the images' own version 1.0.0, not the later 1.0.1", images)
		}
		if got := reportedAt(ctx, t, pool, envID); got != 100 {
			t.Errorf("reported_at = %d, want 100", got)
		}
	})

	t.Run("a report with images and no workloads empties the inventory", func(t *testing.T) {
		pool := db.Pool(ctx, t)
		ctx := testinfra.Context(ctx, pool)
		testinfra.Exec(ctx, t, pool, fixtures...)
		s := &Server{pool: pool}

		if err := s.setReleases(ctx, envID, &protogen.ReleaseInventory{CreatedUnix: 100, ImagesReported: true, Releases: []*protogen.Release{web("registry.example/web:1")}}); err != nil {
			t.Fatal(err)
		}
		if err := s.setReleases(ctx, envID, &protogen.ReleaseInventory{CreatedUnix: 200, ImagesReported: true}); err != nil {
			t.Fatal(err)
		}
		if got := references(ctx, t, pool, envID); len(got) != 0 {
			t.Errorf("references = %v, want none", got)
		}
		if got := reportedAt(ctx, t, pool, envID); got != 200 {
			t.Errorf("reported_at = %d, want 200", got)
		}
	})
}

func references(ctx context.Context, t *testing.T, pool *pgxpool.Pool, envID uuid.UUID) []string {
	t.Helper()
	rows, err := pool.Query(ctx, "SELECT reference FROM fasitd_release_images WHERE environment_id = $1 ORDER BY reference", envID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var r string
		if err := rows.Scan(&r); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func reportedAt(ctx context.Context, t *testing.T, pool *pgxpool.Pool, envID uuid.UUID) int64 {
	t.Helper()
	var at int64
	if err := pool.QueryRow(ctx, "SELECT extract(epoch FROM reported_at)::BIGINT FROM fasitd_image_reports WHERE environment_id = $1", envID).Scan(&at); err != nil {
		t.Fatal(err)
	}
	return at
}
