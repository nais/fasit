//go:build integration_test

package audit_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nais/fasit/internal/audit"
	"github.com/nais/fasit/internal/testinfra"
)

func TestDeployActorHandlesFeatureLifecycle(t *testing.T) {
	base := context.Background()
	db := testinfra.Start(base, t)
	for _, tc := range []struct {
		name             string
		values           string
		oldOverride      string
		deletedFeature   string
		deletionOffset   time.Duration
		newOverride      bool
		legacyOverride   bool
		postStartUpdated bool
		want             string
	}{
		{name: "omitted values with config history", values: "null", want: "creator@nais.io"},
		{name: "empty values with config history", values: "{}", want: "creator@nais.io"},
		{name: "created override from deleted feature", oldOverride: "created", deletedFeature: "app", deletionOffset: -20 * time.Minute, want: "global-editor@nais.io"},
		{name: "updated override from deleted feature", oldOverride: "updated", deletedFeature: "app", deletionOffset: -20 * time.Minute, want: "global-editor@nais.io"},
		{name: "new override after recreation", oldOverride: "created", deletedFeature: "app", deletionOffset: -20 * time.Minute, newOverride: true, want: "override-editor@nais.io"},
		{name: "legacy override after recreation", oldOverride: "created", deletedFeature: "app", deletionOffset: -20 * time.Minute, legacyOverride: true, want: "creator@nais.io"},
		{name: "other feature deletion does not reset overrides", oldOverride: "created", deletedFeature: "other", deletionOffset: -20 * time.Minute, want: "creator@nais.io"},
		{name: "post-start feature deletion does not reset pre-start override", oldOverride: "created", deletedFeature: "app", deletionOffset: time.Minute, want: "creator@nais.io"},
		{name: "later incarnation update does not imply pre-start override", deletedFeature: "app", deletionOffset: time.Minute, postStartUpdated: true, want: "global-editor@nais.io"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := db.Pool(base, t)
			ctx := testinfra.Context(base, pool)
			tenantID, envID, assignmentID := uuid.New(), uuid.New(), uuid.New()
			start := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
			values := tc.values
			if values == "" {
				values = `{"items":{"config":{"type":"string_array"}}}`
			}
			testinfra.Exec(ctx, t, pool,
				fmt.Sprintf("INSERT INTO tenants (id, name) VALUES ('%s', 'tenant')", tenantID),
				fmt.Sprintf("INSERT INTO environments (id, tenant_id, name, kind) VALUES ('%s', '%s', 'dev', 'tenant')", envID, tenantID),
				fmt.Sprintf(`INSERT INTO feature_data (name, version, values, chart, source, description, kinds, default_values, dependencies)
				 VALUES ('app', '1.0.0', '%s', 'oci://chart', 'source', 'description', '{tenant}', '{}', '{}')`, values),
				fmt.Sprintf("INSERT INTO feature_assignments (id, feature_name, version) VALUES ('%s', 'app', '1.0.0')", assignmentID),
			)
			addAudit := func(actor, action, objectType, objectID, feature string, environmentID *uuid.UUID, metadata map[string]string, at time.Time) {
				t.Helper()
				meta, err := json.Marshal(metadata)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := pool.Exec(ctx, `INSERT INTO audits
					(actor, action, description, object_type, object_id, feature, environment_id, metadata, created_at)
					VALUES ($1, $2, '', $3, $4, $5, $6, $7, $8)`,
					actor, action, objectType, objectID, feature, environmentID, meta, at); err != nil {
					t.Fatal(err)
				}
			}
			changed := map[string]string{"old": `["a"]`, "new": `["b"]`}
			addAudit("creator@nais.io", "created", "assignment", "app", "app", nil,
				map[string]string{"assignmentId": assignmentID.String()}, start.Add(-10*time.Minute))
			addAudit("global-editor@nais.io", "updated", "configuration", "app/items", "app", nil, changed, start.Add(-time.Minute))
			if tc.oldOverride != "" {
				addAudit("old-editor@nais.io", tc.oldOverride, "configuration", "app/items", "app", &envID, changed, start.Add(-30*time.Minute))
			}
			if tc.deletedFeature != "" {
				addAudit("deleter@nais.io", "deleted", "feature", tc.deletedFeature, tc.deletedFeature, nil, nil, start.Add(tc.deletionOffset))
			}
			if tc.newOverride {
				addAudit("override-editor@nais.io", "created", "configuration", "app/items", "app", &envID, changed, start.Add(-5*time.Minute))
			}
			if tc.legacyOverride {
				if _, err := pool.Exec(ctx, `INSERT INTO configurations_environment (feature, key, environment_id, value, created)
					VALUES ('app', 'items', $1, '["override"]', $2)`, envID, start.Add(-5*time.Minute)); err != nil {
					t.Fatal(err)
				}
			}
			if tc.postStartUpdated {
				addAudit("later-editor@nais.io", "updated", "configuration", "app/items", "app", &envID, changed, start.Add(2*time.Minute))
			}
			actor, err := audit.LatestDeployActor(ctx, "app", assignmentID, envID, start)
			if err != nil {
				t.Fatalf("resolve deploy actor: %v", err)
			}
			if actor != tc.want {
				t.Errorf("actor = %q, want %q", actor, tc.want)
			}
		})
	}
}
