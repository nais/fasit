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

func TestDeployActorComparesHistoricalJSONValues(t *testing.T) {
	base := context.Background()
	db := testinfra.Start(base, t)
	for _, tc := range []struct {
		name string
		old  string
		new  string
		want string
	}{
		{name: "array whitespace only", old: `["a", "b"]`, new: `["a","b"]`, want: "creator@nais.io"},
		{name: "object key order only", old: `{"a": 1, "b": 2}`, new: `{"b":2,"a":1}`, want: "creator@nais.io"},
		{name: "changed array", old: `["a", "b"]`, new: `["a","c"]`, want: "editor@nais.io"},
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
			configMetadata, err := json.Marshal(map[string]string{"old": tc.old, "new": tc.new})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `INSERT INTO audits (actor, action, description, object_type, object_id, feature, environment_id, metadata, created_at)
				VALUES ('editor@nais.io', 'updated', '', 'configuration', 'app/items', 'app', $1, $2, $3)`,
				envID, configMetadata, start.Add(-time.Minute)); err != nil {
				t.Fatal(err)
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
