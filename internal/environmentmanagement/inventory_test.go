//go:build integration_test

package environmentmanagement

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nais/fasit/internal/audit"
	"github.com/nais/fasit/internal/environmentmanagement/protogen"
	"github.com/nais/fasit/internal/fasitd/fasitdsql"
	"github.com/nais/fasit/internal/ioconvenience"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/testing/protocmp"
)

func TestPlatformInventory(t *testing.T) {
	ctx := context.Background()
	container := startPostgresContainer(ctx, t)

	setup := func(t *testing.T) (protogen.FasitClient, protogen.PlatformInventoryClient, *pgxpool.Pool) {
		pool := newPool(ctx, t, container)
		fasit, inventory := startInventoryServer(t, pool)
		return fasit, inventory, pool
	}

	t.Run("environment without a report lists no images", func(t *testing.T) {
		fasit, inventory, _ := setup(t)
		tenant := createTenant(ctx, t, fasit, "acme")
		createEnvironment(ctx, t, fasit, tenant.GetId(), "dev")

		reports, err := inventory.ListImageReports(ctx, &protogen.ListImageReportsRequest{Tenant: "acme"})
		if err != nil {
			t.Fatalf("ListImageReports: %v", err)
		}
		want := []*protogen.ImageReport{{Tenant: "acme", Environment: "dev"}}
		if diff := cmp.Diff(want, reports.GetReports(), protocmp.Transform()); diff != "" {
			t.Errorf("reports mismatch (-want +got):\n%s", diff)
		}

		images, err := inventory.ListFeatureImages(ctx, &protogen.ListFeatureImagesRequest{Tenant: "acme", Environment: "dev"})
		if err != nil {
			t.Fatalf("ListFeatureImages: %v", err)
		}
		if images.ReportedAtUnix != nil || len(images.GetImages()) != 0 {
			t.Errorf("got %v, want no images and no report time", images)
		}
	})

	t.Run("lists reported images", func(t *testing.T) {
		fasit, inventory, pool := setup(t)
		tenant := createTenant(ctx, t, fasit, "acme")
		env := createEnvironment(ctx, t, fasit, tenant.GetId(), "dev")
		reportedAt := time.Unix(1_700_000_000, 0)
		seedImages(ctx, t, pool, uuid.MustParse(env.GetId()), reportedAt)

		resp, err := inventory.ListFeatureImages(ctx, &protogen.ListFeatureImagesRequest{Tenant: "acme", Environment: "dev"})
		if err != nil {
			t.Fatalf("ListFeatureImages: %v", err)
		}
		if resp.GetReportedAtUnix() != reportedAt.Unix() {
			t.Errorf("reported_at = %d, want %d", resp.GetReportedAtUnix(), reportedAt.Unix())
		}
		want := []*protogen.FeatureImage{
			{Feature: "ingress", FeatureVersion: "2.0.0", WorkloadKind: "Deployment", WorkloadNamespace: "nais-system", WorkloadName: "controller", Container: "controller", Reference: "registry.example/ingress:2"},
			{Feature: "web", FeatureVersion: "1.0.0", WorkloadKind: "Deployment", WorkloadNamespace: "nais-system", WorkloadName: "web", Container: "migrate", Init: true, Reference: "registry.example/migrate:1"},
			{Feature: "web", FeatureVersion: "1.0.0", WorkloadKind: "Deployment", WorkloadNamespace: "nais-system", WorkloadName: "web", Container: "web", Reference: "registry.example/web@sha256:abc", Digest: "sha256:abc"},
		}
		if diff := cmp.Diff(want, resp.GetImages(), protocmp.Transform()); diff != "" {
			t.Errorf("images mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("rejects bad requests", func(t *testing.T) {
		fasit, inventory, _ := setup(t)
		tenant := createTenant(ctx, t, fasit, "acme")
		createEnvironment(ctx, t, fasit, tenant.GetId(), "dev")

		_, err := inventory.ListFeatureImages(ctx, &protogen.ListFeatureImagesRequest{Tenant: "acme"})
		requireCode(t, err, codes.InvalidArgument)
		_, err = inventory.ListFeatureImages(ctx, &protogen.ListFeatureImagesRequest{Tenant: "acme", Environment: "prod"})
		requireCode(t, err, codes.NotFound)
	})
}

// seedImages stores a report as fasitd's persistence would: release statuses,
// their images and the report time.
func seedImages(ctx context.Context, t *testing.T, pool *pgxpool.Pool, envID uuid.UUID, reportedAt time.Time) {
	t.Helper()
	q := fasitdsql.New(pool)
	for feature, version := range map[string]string{"web": "1.0.0", "ingress": "2.0.0"} {
		if err := q.SetReleaseStatus(ctx, fasitdsql.SetReleaseStatusParams{
			EnvironmentID: envID, Feature: feature, Version: version, Status: "deployed", Revision: 1, LastDeployed: reportedAt,
		}); err != nil {
			t.Fatal(err)
		}
	}
	images := []fasitdsql.InsertReleaseImagesParams{
		{EnvironmentID: envID, Feature: "web", FeatureVersion: "1.0.0", WorkloadKind: "Deployment", WorkloadNamespace: "nais-system", WorkloadName: "web", Container: "web", Reference: "registry.example/web@sha256:abc", Digest: "sha256:abc"},
		{EnvironmentID: envID, Feature: "web", FeatureVersion: "1.0.0", WorkloadKind: "Deployment", WorkloadNamespace: "nais-system", WorkloadName: "web", Container: "migrate", Init: true, Reference: "registry.example/migrate:1"},
		{EnvironmentID: envID, Feature: "ingress", FeatureVersion: "2.0.0", WorkloadKind: "Deployment", WorkloadNamespace: "nais-system", WorkloadName: "controller", Container: "controller", Reference: "registry.example/ingress:2"},
	}
	var batchErr error
	q.InsertReleaseImages(ctx, images).Exec(func(_ int, err error) {
		if err != nil {
			batchErr = err
		}
	})
	if batchErr != nil {
		t.Fatal(batchErr)
	}
	if err := q.SetImageReport(ctx, fasitdsql.SetImageReportParams{EnvironmentID: envID, ReportedAt: reportedAt}); err != nil {
		t.Fatal(err)
	}
}

func startInventoryServer(t *testing.T, pool *pgxpool.Pool) (protogen.FasitClient, protogen.PlatformInventoryClient) {
	t.Helper()
	lis := bufconn.Listen(1024 * 1024)
	grpcServer := NewGrpcServer(pool, func(ctx context.Context) context.Context {
		return audit.Register(ctx, pool, discardLogger())
	}, discardLogger())
	go func() { _ = grpcServer.Serve(lis) }()

	conn, err := grpc.NewClient(
		"passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		grpcServer.Stop()
		ioconvenience.CloseWithLog(conn, discardLogger())
	})
	return protogen.NewFasitClient(conn), protogen.NewPlatformInventoryClient(conn)
}
