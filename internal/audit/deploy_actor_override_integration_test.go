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

func TestDeployActorPreservesLegacyOverrideAtStart(t *testing.T) {
	base := context.Background()
	db := testinfra.Start(base, t)
	for _, tc := range []struct {
		name       string
		preDeleted bool
		actions    []string
		want       string
	}{
		{name: "legacy override deleted during deploy", actions: []string{"deleted"}, want: "creator@nais.io"},
		{name: "legacy override deleted then recreated", actions: []string{"deleted", "created"}, want: "creator@nais.io"},
		{name: "legacy override updated then deleted", actions: []string{"updated", "deleted"}, want: "creator@nais.io"},
		{name: "override created then deleted after start", actions: []string{"created", "deleted"}, want: "global-editor@nais.io"},
		{name: "pre-start deletion takes precedence", preDeleted: true, actions: []string{"created"}, want: "global-editor@nais.io"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := db.Pool(base, t)
			ctx := testinfra.Context(base, pool)
			tenantID, envID, assignmentID := uuid.New(), uuid.New(), uuid.New()
			start := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
			testinfra.Exec(ctx, t, pool,
				fmt.Sprintf("INSERT INTO tenants (id, name) VALUES ('%s', 'tenant')", tenantID),
				fmt.Sprintf("INSERT INTO environments (id, tenant_id, name, kind) VALUES ('%s', '%s', 'dev', 'tenant')", envID, tenantID),
				`INSERT INTO feature_data (name, version, values, chart, source, description, kinds, default_values, dependencies)
				 VALUES ('app', '1.0.0', '{"items":{"config":{"type":"string_array"}}}', 'oci://chart', 'source', 'description', '{tenant}', '{}', '{}')`,
				fmt.Sprintf("INSERT INTO feature_assignments (id, feature_name, version) VALUES ('%s', 'app', '1.0.0')", assignmentID),
			)
			creatorMetadata, err := json.Marshal(map[string]string{"assignmentId": assignmentID.String()})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `INSERT INTO audits (actor, action, description, object_type, object_id, feature, metadata, created_at)
				VALUES ('creator@nais.io', 'created', '', 'assignment', 'app', 'app', $1, $2)`,
				creatorMetadata, start.Add(-10*time.Minute)); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `INSERT INTO audits (actor, action, description, object_type, object_id, feature, metadata, created_at)
				VALUES ('global-editor@nais.io', 'updated', '', 'configuration', 'app/items', 'app',
				'{"old":"[\"a\"]","new":"[\"b\"]"}', $1)`, start.Add(-time.Minute)); err != nil {
				t.Fatal(err)
			}
			if tc.preDeleted {
				if _, err := pool.Exec(ctx, `INSERT INTO audits (actor, action, description, object_type, object_id, feature, environment_id, created_at)
					VALUES ('override-editor@nais.io', 'deleted', '', 'configuration', 'app/items', 'app', $1, $2)`,
					envID, start.Add(-2*time.Minute)); err != nil {
					t.Fatal(err)
				}
			}
			for i, action := range tc.actions {
				at := start.Add(time.Duration(i+1) * time.Minute)
				if _, err := pool.Exec(ctx, `INSERT INTO audits (actor, action, description, object_type, object_id, feature, environment_id, created_at)
					VALUES ('override-editor@nais.io', $1, '', 'configuration', 'app/items', 'app', $2, $3)`,
					action, envID, at); err != nil {
					t.Fatal(err)
				}
				if action == "created" && i == len(tc.actions)-1 {
					if _, err := pool.Exec(ctx, `INSERT INTO configurations_environment (feature, key, environment_id, value, created)
						VALUES ('app', 'items', $1, '["override"]', $2)`, envID, at); err != nil {
						t.Fatal(err)
					}
				}
			}
			actor, err := audit.LatestDeployActor(ctx, "app", assignmentID, envID, start)
			if err != nil {
				t.Fatal(err)
			}
			if actor != tc.want {
				t.Errorf("actor = %q, want %q", actor, tc.want)
			}
		})
	}
}
