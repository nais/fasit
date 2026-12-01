package uidata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/nais/fasit/internal/featureassignment"
	"github.com/nais/fasit/internal/ui/uidata/sqlgen"
)

func ListTenants(ctx context.Context) ([]*Tenant, error) {
	rows, err := querier(ctx).ListTenants(ctx)
	if err != nil {
		return nil, err
	}
	ret := make([]*Tenant, len(rows))
	for i, tenant := range rows {
		ret[i] = tenantFromSQL(tenant)
	}
	return ret, nil
}

func ListEnvironmentFeatures(ctx context.Context, environmentID uuid.UUID) ([]EnvironmentFeature, error) {
	assignments, err := featureassignment.ListForEnvironment(ctx, environmentID)
	if err != nil {
		return nil, err
	}

	features := make([]EnvironmentFeature, 0)
	for _, a := range assignments {
		features = append(features, EnvironmentFeature{
			Name:            a.Feature.Name,
			FeatureDisabled: a.FeatureDisabled,
		})
	}
	sort.Slice(features, func(i, j int) bool { return features[i].Name < features[j].Name })
	return features, nil
}

func ListDeployInstructions(ctx context.Context, featureAssignmentID uuid.UUID) ([]*DeployInstruction, error) {
	rows, err := querier(ctx).ListDeployInstructions(ctx, featureAssignmentID)
	if err != nil {
		return nil, err
	}
	ret := make([]*DeployInstruction, len(rows))
	for i, row := range rows {
		ret[i] = &DeployInstruction{
			ID:                  row.ID,
			EnvironmentID:       row.EnvironmentID,
			FeatureAssignmentID: row.FeatureAssignmentID,
			FeatureName:         row.FeatureName,
			FeatureVersion:      row.FeatureVersion,
			Status:              row.Status,
			Hash:                row.Hash,
			Created:             row.Created,
			LastModified:        row.Created,
			TenantName:          row.TenantName,
			EnvironmentName:     row.EnvironmentName,
		}
	}

	return ret, nil
}

func GetLogLines(ctx context.Context, deployInstructionID uuid.UUID) ([]*LogLine, error) {
	logs, err := querier(ctx).LogsByDeployInstruction(ctx, deployInstructionID)
	if err != nil {
		return nil, err
	}

	logLines := make([]*LogLine, len(logs))
	for i, log := range logs {
		logLines[i] = logLineFromSQL(log)
	}

	return logLines, nil
}

// GetLogLinesForDeployInstructions fetches log lines for several deploy
// instructions in a single query, keyed by deploy instruction id. Instructions
// with no logs are absent from the map.
func GetLogLinesForDeployInstructions(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID][]*LogLine, error) {
	if len(ids) == 0 {
		return map[uuid.UUID][]*LogLine{}, nil
	}
	logs, err := querier(ctx).LogsByDeployInstructions(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID][]*LogLine)
	for _, log := range logs {
		line := logLineFromSQL(log)
		out[log.DeployInstruction] = append(out[log.DeployInstruction], line)
	}
	return out, nil
}

func GetFeatureLog(ctx context.Context, featureAssignmentID, environmentID uuid.UUID) (*RolloutLog, error) {
	di, err := querier(ctx).GetDeployInstructionByFeatureAssignmentAndEnvironmentID(ctx, sqlgen.GetDeployInstructionByFeatureAssignmentAndEnvironmentIDParams{
		FeatureAssignmentID: featureAssignmentID,
		EnvironmentID:       environmentID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get deploy instruction: %w", err)
	}

	lines, err := GetLogLines(ctx, di.ID)
	if err != nil {
		return nil, fmt.Errorf("get logs: %w", err)
	}

	return &RolloutLog{
		ID:          di.ID,
		TenantName:  di.TenantName,
		Environment: di.EnvironmentName,
		Lines:       lines,
	}, nil
}

func GetEnvironmentValueReferences(ctx context.Context, envID uuid.UUID) (EnvironmentValueReferences, error) {
	assignments, err := featureassignment.ListForEnvironment(ctx, envID)
	if err != nil {
		return nil, fmt.Errorf("list feature assignments for environment: %w", err)
	}

	// key → set of feature names
	refSets := make(map[string]map[string]bool)
	for _, dep := range assignments {
		if len(dep.Feature.TplDetails) == 0 {
			continue
		}
		var details struct {
			Env        []string `json:"Env"`
			Envs       []string `json:"Envs"`
			Management []string `json:"Management"`
		}
		if err := json.Unmarshal(dep.Feature.TplDetails, &details); err != nil {
			slog.With("err", err, "feature", dep.Feature.Name).Warn("failed to unmarshal tpl_details")
			continue
		}
		seen := make(map[string]bool)
		for _, key := range details.Env {
			seen[key] = true
		}
		for _, key := range details.Envs {
			seen[key] = true
		}
		for _, key := range details.Management {
			seen[key] = true
		}
		for key := range seen {
			if refSets[key] == nil {
				refSets[key] = make(map[string]bool)
			}
			refSets[key][dep.Feature.Name] = true
		}
	}
	refs := make(EnvironmentValueReferences, len(refSets))
	for key, names := range refSets {
		for name := range names {
			refs[key] = append(refs[key], name)
		}
	}
	return refs, nil
}

func FeatureVersions(ctx context.Context, name string) ([]FeatureVersion, error) {
	rows, err := querier(ctx).FeatureVersions(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("list versions for %q: %w", name, err)
	}
	ret := make([]FeatureVersion, len(rows))
	for i, row := range rows {
		ret[i] = FeatureVersion{
			Version:     row.Version,
			Description: row.Description,
			Source:      row.Source,
			LastUpdated: row.LastUpdated,
		}
	}
	return ret, nil
}

func ListFeatures(ctx context.Context) ([]FeatureSummary, error) {
	rows, err := querier(ctx).ListFeatures(ctx)
	if err != nil {
		return nil, err
	}

	ret := make([]FeatureSummary, len(rows))
	for i, row := range rows {
		ret[i] = FeatureSummary{
			Name:              row.Name,
			Description:       row.Description,
			Source:            row.Source,
			ActiveAssignments: int(row.ActiveAssignments),
			OrphanedReleases:  int(row.OrphanedReleases),
		}
	}
	return ret, nil
}
