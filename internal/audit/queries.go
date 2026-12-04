package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/nais/fasit/internal/audit/auditsql"
	"github.com/nais/fasit/internal/auth"
)

const unknownActor = "unknown"

func Create(ctx context.Context, p CreateParams) error {
	actor := actorOrUnknown(ctx, p.Description, string(p.ObjectType))
	var meta []byte
	if p.Metadata != nil {
		b, err := json.Marshal(p.Metadata)
		if err != nil {
			return fmt.Errorf("marshal audit metadata: %w", err)
		}
		meta = b
	}

	return querier(ctx).Create(ctx, auditsql.CreateParams{
		Actor:         actor,
		Action:        string(p.Action),
		Description:   p.Description,
		ObjectType:    string(p.ObjectType),
		ObjectID:      p.ObjectID,
		Feature:       p.Feature,
		EnvironmentID: p.EnvironmentID,
		Metadata:      meta,
	})
}

func ListForFeature(ctx context.Context, feature string, limit int32) ([]*Entry, error) {
	rows, err := querier(ctx).ListForFeature(ctx, auditsql.ListForFeatureParams{
		Feature:  feature,
		PageSize: limit,
	})
	if err != nil {
		return nil, err
	}
	ret := make([]*Entry, 0, len(rows))
	for _, r := range rows {
		ret = append(ret, &Entry{
			Actor: r.Actor, Action: Action(r.Action), Description: r.Description,
			ObjectType: ObjectType(r.ObjectType), ObjectID: r.ObjectID,
			EnvironmentID: r.EnvironmentID, EnvironmentName: ptrOr(r.EnvironmentName),
			TenantName: ptrOr(r.TenantName), CreatedAt: r.CreatedAt, Metadata: r.Metadata,
		})
	}
	return ret, nil
}

// AssignmentCreators returns the actor that created each requested assignment.
func AssignmentCreators(ctx context.Context, assignmentIDs []uuid.UUID) (map[uuid.UUID]string, error) {
	ids := make([]string, 0, len(assignmentIDs))
	for _, id := range assignmentIDs {
		ids = append(ids, id.String())
	}

	rows, err := querier(ctx).ListAssignmentCreators(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("list assignment creators: %w", err)
	}

	creators := make(map[uuid.UUID]string, len(rows))
	for _, row := range rows {
		id, err := uuid.Parse(row.AssignmentID)
		if err != nil {
			return nil, fmt.Errorf("parse assignment ID %q: %w", row.AssignmentID, err)
		}
		creators[id] = row.Actor
	}
	return creators, nil
}

func LatestDeployActor(ctx context.Context, feature string, assignmentID, environmentID uuid.UUID, windowStart, startedAt time.Time) (string, error) {
	actor, err := querier(ctx).LatestDeployActor(ctx, auditsql.LatestDeployActorParams{
		Feature:       feature,
		AssignmentID:  assignmentID,
		EnvironmentID: environmentID,
		WindowStart:   windowStart,
		StartedAt:     startedAt,
	})
	if err != nil {
		return "", fmt.Errorf("latest deploy actor: %w", err)
	}
	return actor, nil
}

func ListAssignmentsForFeature(ctx context.Context, feature string, limit int32) ([]*Entry, error) {
	rows, err := querier(ctx).ListAssignmentsForFeature(ctx, auditsql.ListAssignmentsForFeatureParams{
		Feature:  feature,
		PageSize: limit,
	})
	if err != nil {
		return nil, err
	}
	ret := make([]*Entry, 0, len(rows))
	for _, r := range rows {
		ret = append(ret, &Entry{
			Actor: r.Actor, Action: Action(r.Action), Description: r.Description,
			ObjectType: ObjectType(r.ObjectType), ObjectID: r.ObjectID,
			EnvironmentID: r.EnvironmentID, EnvironmentName: ptrOr(r.EnvironmentName),
			TenantName: ptrOr(r.TenantName), CreatedAt: r.CreatedAt, Metadata: r.Metadata,
		})
	}
	return ret, nil
}

func ListForFeatureInEnvironment(ctx context.Context, feature string, envID uuid.UUID, limit int32) ([]*Entry, error) {
	rows, err := querier(ctx).ListForFeatureInEnvironment(ctx, auditsql.ListForFeatureInEnvironmentParams{
		Feature:  feature,
		EnvID:    &envID,
		PageSize: limit,
	})
	if err != nil {
		return nil, err
	}
	ret := make([]*Entry, 0, len(rows))
	for _, r := range rows {
		ret = append(ret, &Entry{
			Actor: r.Actor, Action: Action(r.Action), Description: r.Description,
			ObjectType: ObjectType(r.ObjectType), ObjectID: r.ObjectID,
			EnvironmentID: r.EnvironmentID, EnvironmentName: ptrOr(r.EnvironmentName),
			TenantName: ptrOr(r.TenantName), CreatedAt: r.CreatedAt, Metadata: r.Metadata,
		})
	}
	return ret, nil
}

func ListGlobalConfigForFeature(ctx context.Context, feature string, limit int32) ([]*Entry, error) {
	rows, err := querier(ctx).ListGlobalConfigForFeature(ctx, auditsql.ListGlobalConfigForFeatureParams{
		Feature:  feature,
		PageSize: limit,
	})
	if err != nil {
		return nil, err
	}
	ret := make([]*Entry, 0, len(rows))
	for _, r := range rows {
		ret = append(ret, &Entry{
			Actor: r.Actor, Action: Action(r.Action), Description: r.Description,
			ObjectType: ObjectType(r.ObjectType), ObjectID: r.ObjectID,
			EnvironmentID: r.EnvironmentID, EnvironmentName: ptrOr(r.EnvironmentName),
			TenantName: ptrOr(r.TenantName), CreatedAt: r.CreatedAt, Metadata: r.Metadata,
		})
	}
	return ret, nil
}

func ListRecent(ctx context.Context, limit int32) ([]*Entry, error) {
	rows, err := querier(ctx).ListRecent(ctx, limit)
	if err != nil {
		return nil, err
	}
	ret := make([]*Entry, 0, len(rows))
	for _, r := range rows {
		ret = append(ret, &Entry{
			Actor: r.Actor, Action: Action(r.Action), Description: r.Description,
			ObjectType: ObjectType(r.ObjectType), ObjectID: r.ObjectID,
			EnvironmentID: r.EnvironmentID, EnvironmentName: ptrOr(r.EnvironmentName),
			TenantName: ptrOr(r.TenantName), CreatedAt: r.CreatedAt, Metadata: r.Metadata,
		})
	}
	return ret, nil
}

// SearchRecent returns the most recent audit entries matching every term
// (AND). Matching happens in SQL across the full history; the searchable text
// mirrors what the audit table displays (see the SearchRecent query).
func SearchRecent(ctx context.Context, terms []string, limit int32) ([]*Entry, error) {
	rows, err := querier(ctx).SearchRecent(ctx, auditsql.SearchRecentParams{
		Terms:    terms,
		PageSize: limit,
	})
	if err != nil {
		return nil, err
	}
	ret := make([]*Entry, 0, len(rows))
	for _, r := range rows {
		ret = append(ret, &Entry{
			Actor: r.Actor, Action: Action(r.Action), Description: r.Description,
			ObjectType: ObjectType(r.ObjectType), ObjectID: r.ObjectID,
			EnvironmentID: r.EnvironmentID, EnvironmentName: ptrOr(r.EnvironmentName),
			TenantName: ptrOr(r.TenantName), CreatedAt: r.CreatedAt, Metadata: r.Metadata,
		})
	}
	return ret, nil
}

func ptrOr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func sanitizeForLog(s string) string {
	s = strings.ReplaceAll(s, "\n", "")
	s = strings.ReplaceAll(s, "\r", "")
	return s
}

func actorOrUnknown(ctx context.Context, description, objectType string) string {
	actor := auth.GetEmail(ctx)
	if actor == auth.UnauthorizedName {
		logger(ctx).Warn(
			"unknown actor",
			"description", sanitizeForLog(description),
			"objectType", sanitizeForLog(objectType),
		)
		return unknownActor
	}
	return actor
}

func LatestDisableReason(ctx context.Context, feature string, envID uuid.UUID) string {
	desc, err := querier(ctx).LatestDisableReason(ctx, auditsql.LatestDisableReasonParams{
		Feature: feature,
		EnvID:   &envID,
	})
	if err != nil {
		return ""
	}
	return desc
}
