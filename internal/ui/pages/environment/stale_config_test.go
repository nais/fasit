package environment

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/nais/fasit/internal/database/types"
	environmentpkg "github.com/nais/fasit/internal/environment"
	"github.com/nais/fasit/internal/environment/environmentsql"
	featurepkg "github.com/nais/fasit/internal/feature"
	"github.com/nais/fasit/internal/feature/featuresql"
)

func TestStaleRowDeletesValueFromItsSource(t *testing.T) {
	t.Parallel()

	page := &FeaturePage{
		TenantSlug:  "tenant",
		Environment: &Environment{Environment: &environmentpkg.Environment{Name: "prod"}},
		Feature:     &FeatureDetail{Feature: &featurepkg.Feature{Name: "feature"}},
	}

	tests := []struct {
		name        string
		source      featurepkg.ConfigSource
		wantAction  string
		wantMessage string
	}{
		{
			name:        "environment value",
			source:      featurepkg.ConfigSourceEnv,
			wantAction:  "/features/feature/envs/tenant/prod/config/delete/00000000-0000-0000-0000-000000000001",
			wantMessage: "from this environment",
		},
		{
			name:        "global value",
			source:      featurepkg.ConfigSourceGlobal,
			wantAction:  "/features/feature/envs/tenant/prod/config/delete-global/00000000-0000-0000-0000-000000000001",
			wantMessage: "from all environments",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			item := FeatureConfigItem{
				ID:     "00000000-0000-0000-0000-000000000001",
				Key:    "old-key",
				Source: string(tt.source),
			}

			var buf bytes.Buffer
			if err := staleRow(page, item).Render(&buf); err != nil {
				t.Fatalf("render stale row: %v", err)
			}
			html := buf.String()
			if !strings.Contains(html, `action="`+tt.wantAction+`"`) {
				t.Errorf("stale row action = %q, want %q", html, tt.wantAction)
			}
			if !strings.Contains(html, tt.wantMessage) {
				t.Errorf("stale row confirmation should say deletion is %s", tt.wantMessage)
			}
		})
	}
}

func TestLoadFeatureConfigItems_StoredOverrideForComputedKeyIsOrphaned(t *testing.T) {
	t.Parallel()

	tenantID, envID, overrideID := uuid.New(), uuid.New(), uuid.New()
	kind := types.EnvironmentKind(environmentpkg.EnvironmentKindManagement)

	feat := &featurepkg.Feature{
		Name: "goons",
		FeatureYAML: featurepkg.FeatureYAML{
			Values: featurepkg.Values{
				"dataResidencyLocation": {Computed: &featurepkg.Computed{Template: `"europe-north1"`}},
			},
		},
	}

	fq := &staleFeatureQuerier{
		envConfigs: []featuresql.ConfigurationsEnvironment{{
			ID: overrideID, Feature: feat.Name, Key: "dataResidencyLocation",
			Value: json.RawMessage(`"us-central1"`), EnvironmentID: envID,
		}},
		mappingValues: []featuresql.ListMappingValuesForTenantRow{{ID: envID, Name: "management", Kind: kind, Values: json.RawMessage(`{}`)}},
	}
	eq := &staleEnvQuerier{
		env:    environmentsql.Environment{ID: envID, Name: "management", Kind: kind, TenantID: tenantID},
		tenant: environmentsql.Tenant{ID: tenantID, Name: "novari"},
	}

	ctx := context.WithValue(context.Background(), featurepkg.QuerierKey, featuresql.Querier(fq))
	ctx = context.WithValue(ctx, environmentpkg.QuerierKey, environmentsql.Querier(eq))

	items, err := loadFeatureConfigItems(ctx, feat, envID)
	if err != nil {
		t.Fatalf("loadFeatureConfigItems: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("len(items) = %d, want 2: %+v", len(items), items)
	}

	var orphaned, computed *FeatureConfigItem
	for i := range items {
		if items[i].IsOrphaned {
			orphaned = &items[i]
		} else if items[i].IsComputed {
			computed = &items[i]
		}
	}
	if orphaned == nil || orphaned.ID != overrideID.String() || orphaned.Value != "us-central1" || orphaned.Source != string(featurepkg.ConfigSourceEnv) {
		t.Errorf("orphaned = %+v, want ID=%s Value=us-central1 Source=env", orphaned, overrideID)
	}
	if computed == nil || computed.Value != "europe-north1" || computed.Source != string(featurepkg.ConfigSourceHelm) {
		t.Errorf("computed = %+v, want Value=europe-north1 Source=helm", computed)
	}
}

type staleFeatureQuerier struct {
	featuresql.Querier
	envConfigs    []featuresql.ConfigurationsEnvironment
	mappingValues []featuresql.ListMappingValuesForTenantRow
}

func (q *staleFeatureQuerier) ListGlobalConfigByFeature(context.Context, string) ([]featuresql.ConfigurationsGlobal, error) {
	return nil, nil
}

func (q *staleFeatureQuerier) ListEnvConfigByFeature(context.Context, featuresql.ListEnvConfigByFeatureParams) ([]featuresql.ConfigurationsEnvironment, error) {
	return q.envConfigs, nil
}

func (q *staleFeatureQuerier) ListMappingValuesForTenant(context.Context, featuresql.ListMappingValuesForTenantParams) ([]featuresql.ListMappingValuesForTenantRow, error) {
	return q.mappingValues, nil
}

func (q *staleFeatureQuerier) ListSecretKeysForTenant(context.Context, uuid.UUID) ([]featuresql.ListSecretKeysForTenantRow, error) {
	return nil, nil
}

type staleEnvQuerier struct {
	environmentsql.Querier
	env    environmentsql.Environment
	tenant environmentsql.Tenant
}

func (q *staleEnvQuerier) GetEnvironment(context.Context, uuid.UUID) (environmentsql.Environment, error) {
	return q.env, nil
}

func (q *staleEnvQuerier) GetTenant(context.Context, uuid.UUID) (environmentsql.Tenant, error) {
	return q.tenant, nil
}
