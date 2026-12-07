package environmentmanagement

import (
	"context"
	"errors"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/nais/fasit/internal/environmentmanagement/protogen"
	"github.com/nais/fasit/internal/fasitd/fasitdsql"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type inventoryServer struct {
	protogen.UnimplementedPlatformInventoryServer
	querier fasitdsql.Querier
	log     *slog.Logger
}

func (s *inventoryServer) ListImageReports(ctx context.Context, in *protogen.ListImageReportsRequest) (*protogen.ListImageReportsResponse, error) {
	var tenant *string
	if in.GetTenant() != "" {
		t := in.GetTenant()
		tenant = &t
	}
	rows, err := s.querier.ListImageReports(ctx, tenant)
	if err != nil {
		s.log.With("err", err).Error("list image reports")
		return nil, status.Error(codes.Internal, "list image reports")
	}
	out := &protogen.ListImageReportsResponse{Reports: make([]*protogen.ImageReport, 0, len(rows))}
	for _, r := range rows {
		report := &protogen.ImageReport{Tenant: r.Tenant, Environment: r.Environment}
		if r.Reported {
			at := r.ReportedAt.Unix()
			report.ReportedAtUnix = &at
		}
		out.Reports = append(out.Reports, report)
	}
	return out, nil
}

// ListFeatureImages reads the report time before the images. fasitd replaces
// both in one transaction, so a report in between gives newer images with the
// older time, never the reverse.
func (s *inventoryServer) ListFeatureImages(ctx context.Context, in *protogen.ListFeatureImagesRequest) (*protogen.ListFeatureImagesResponse, error) {
	if in.GetTenant() == "" || in.GetEnvironment() == "" {
		return nil, status.Error(codes.InvalidArgument, "tenant and environment are required")
	}
	report, err := s.querier.GetImageReport(ctx, fasitdsql.GetImageReportParams{Tenant: in.GetTenant(), Environment: in.GetEnvironment()})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, status.Error(codes.NotFound, "environment not found")
	}
	if err != nil {
		s.log.With("err", err).Error("get image report")
		return nil, status.Error(codes.Internal, "get image report")
	}
	out := &protogen.ListFeatureImagesResponse{Images: []*protogen.FeatureImage{}}
	if !report.Reported {
		return out, nil
	}
	reportedAt := report.ReportedAt.Unix()
	out.ReportedAtUnix = &reportedAt

	rows, err := s.querier.ListFeatureImages(ctx, report.EnvironmentID)
	if err != nil {
		s.log.With("err", err).Error("list feature images")
		return nil, status.Error(codes.Internal, "list feature images")
	}
	for _, r := range rows {
		out.Images = append(out.Images, &protogen.FeatureImage{
			Feature:           r.Feature,
			FeatureVersion:    r.FeatureVersion,
			WorkloadKind:      r.WorkloadKind,
			WorkloadNamespace: r.WorkloadNamespace,
			WorkloadName:      r.WorkloadName,
			Container:         r.Container,
			Init:              r.Init,
			Reference:         r.Reference,
			Digest:            r.Digest,
		})
	}
	return out, nil
}
