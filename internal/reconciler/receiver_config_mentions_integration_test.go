//go:build integration_test

package reconciler_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nais/fasit/internal/message"
	"github.com/nais/fasit/internal/reconciler"
	"github.com/nais/fasit/internal/slack"
	"github.com/nais/fasit/internal/testinfra"
	"go.opentelemetry.io/otel/metric/noop"
)

func TestReceiverConfigChangeMentions(t *testing.T) {
	base := context.Background()
	db := testinfra.Start(base, t)
	users, err := slack.ParseUserMappings(`{"creator":"U123"}`, `{"editor@nais.io":"U456","later@nais.io":"U789"}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name           string
		scope          string
		action         string
		actor          string
		metadata       map[string]string
		shadowed       bool
		legacyOverride bool
		older          bool
		noCreator      bool
		wantID         string
	}{
		{name: "environment config created", scope: "environment", action: "created", wantID: "U456"},
		{name: "environment config updated", scope: "environment", action: "updated", wantID: "U456"},
		{name: "environment config deleted", scope: "environment", action: "deleted", wantID: "U456"},
		{name: "global config created", scope: "global", action: "created", wantID: "U456"},
		{name: "global config updated", scope: "global", action: "updated", wantID: "U456"},
		{name: "global config deleted", scope: "global", action: "deleted", wantID: "U456"},
		{name: "unmapped config editor does not use creator", scope: "environment", action: "updated", actor: "unmapped@nais.io"},
		{name: "description only", scope: "environment", action: "updated", metadata: map[string]string{"old": "1", "new": "1"}, wantID: "U123"},
		{name: "secret value change", scope: "environment", action: "updated", metadata: map[string]string{"secret": "true", "valueChanged": "true"}, wantID: "U456"},
		{name: "secret description only", scope: "environment", action: "updated", metadata: map[string]string{"secret": "true", "valueChanged": "false"}, wantID: "U123"},
		{name: "legacy secret update without value history", scope: "environment", action: "updated", metadata: map[string]string{"secret": "true"}, wantID: "U123"},
		{name: "shadowed global config", scope: "global", action: "updated", shadowed: true, wantID: "U123"},
		{name: "legacy environment override shadows global config", scope: "global", action: "updated", legacyOverride: true, wantID: "U123"},
		{name: "newer assignment wins", scope: "environment", action: "updated", older: true, wantID: "U123"},
		{name: "config history without creator", scope: "environment", action: "updated", noCreator: true, wantID: "U456"},
		{name: "no relevant config change uses creator", wantID: "U123"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := db.Pool(base, t)
			ctx := testinfra.Context(base, pool)
			tenantID, envID, otherEnvID, assignmentID, diid := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
			start := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
			testinfra.Exec(ctx, t, pool,
				fmt.Sprintf("INSERT INTO tenants (id, name) VALUES ('%s', 'tenant')", tenantID),
				fmt.Sprintf("INSERT INTO environments (id, tenant_id, name, kind) VALUES ('%s', '%s', 'dev', 'tenant'), ('%s', '%s', 'other', 'tenant')", envID, tenantID, otherEnvID, tenantID),
				`INSERT INTO feature_data (name, version, values, chart, source, description, kinds, default_values, dependencies)
				 VALUES ('app', '1.0.0', '{"memory":{"config":{"type":"string"}},"ignored":{"config":{"type":"string"},"ignoreKind":["tenant"]},"computed":{"computed":{"template":"static"}}}', 'oci://chart', 'source', 'description', '{tenant}', '{}', '{}')`,
				fmt.Sprintf("INSERT INTO feature_assignments (id, feature_name, version) VALUES ('%s', 'app', '1.0.0')", assignmentID),
			)
			for i, status := range []string{"sent", "installing"} {
				_, err := pool.Exec(ctx, `INSERT INTO deploy_log
					(diid, environment_id, feature_assignment_id, feature_name, feature_version, status, hash, created)
					VALUES ($1, $2, $3, 'app', '1.0.0', $4, 'abc', $5)`,
					diid, envID, assignmentID, status, start.Add(time.Duration(i)*2*time.Minute))
				if err != nil {
					t.Fatal(err)
				}
			}
			addAudit := func(actor, action, objectType, objectID, feature string, environmentID *uuid.UUID, metadata map[string]string, at time.Time) {
				t.Helper()
				meta, err := json.Marshal(metadata)
				if err != nil {
					t.Fatal(err)
				}
				_, err = pool.Exec(ctx, `INSERT INTO audits
					(actor, action, description, object_type, object_id, feature, environment_id, metadata, created_at)
					VALUES ($1, $2, '', $3, $4, $5, $6, $7, $8)`,
					actor, action, objectType, objectID, feature, environmentID, meta, at)
				if err != nil {
					t.Fatal(err)
				}
			}
			if !tc.noCreator {
				addAudit("creator@nais/fasit/123", "created", "assignment", "app", "app", nil,
					map[string]string{"assignmentId": assignmentID.String()}, start.Add(-10*time.Minute))
			}
			changedValues := map[string]string{"old": "1", "new": "2"}
			if tc.shadowed {
				addAudit("editor@nais.io", "created", "configuration", "app/memory", "app", &envID,
					map[string]string{"new": "1"}, start.Add(-20*time.Minute))
			}
			if tc.legacyOverride {
				if _, err := pool.Exec(ctx, `INSERT INTO configurations_environment (environment_id, feature, key, value, created)
					VALUES ($1, 'app', 'memory', '1', $2)`, envID, start.Add(-20*time.Minute)); err != nil {
					t.Fatal(err)
				}
			}
			if tc.action != "" {
				actor := tc.actor
				if actor == "" {
					actor = "editor@nais.io"
				}
				metadata := tc.metadata
				if metadata == nil {
					metadata = changedValues
				}
				at := start.Add(-time.Minute)
				if tc.older {
					at = start.Add(-15 * time.Minute)
				}
				var target *uuid.UUID
				if tc.scope == "environment" {
					target = &envID
				}
				addAudit(actor, tc.action, "configuration", "app/memory", "app", target, metadata, at)
			}

			ignoredAt := start.Add(-time.Second)
			laterAction := "updated"
			if tc.scope == "global" && !tc.shadowed && !tc.legacyOverride {
				laterAction = "created"
			}
			addAudit("later@nais.io", laterAction, "configuration", "app/memory", "app", &envID, changedValues, start.Add(time.Minute))
			addAudit("later@nais.io", "updated", "configuration", "app/memory", "app", &otherEnvID, changedValues, ignoredAt)
			addAudit("later@nais.io", "updated", "configuration", "other/memory", "other", &envID, changedValues, ignoredAt)
			addAudit("later@nais.io", "updated", "configuration", "app/not-declared", "app", &envID, changedValues, ignoredAt)
			addAudit("later@nais.io", "updated", "configuration", "app/computed", "app", &envID, changedValues, ignoredAt)
			addAudit("later@nais.io", "updated", "configuration", "app/ignored", "app", &envID, changedValues, ignoredAt)
			addAudit("later@nais.io", "updated", "assignment", "app", "app", nil,
				map[string]string{"assignmentId": assignmentID.String()}, ignoredAt)
			addAudit("later@nais.io", "created", "assignment", "app", "app", nil,
				map[string]string{"assignmentId": uuid.NewString()}, ignoredAt)
			addAudit("later@nais.io", "updated", "environment_value", "memory", "app", &envID, changedValues, ignoredAt)
			addAudit("later@nais.io", "redeploy", "assignment", "app", "app", &envID,
				map[string]string{"assignmentId": assignmentID.String()}, ignoredAt)

			data, err := json.Marshal(map[string]string{"DIID": diid.String(), "rolloutStatus": "failed"})
			if err != nil {
				t.Fatal(err)
			}
			client := &mentionSlackClient{}
			receiver := reconciler.NewReceiver(pool, &fakeClient{messages: []message.Status{
				{Type: message.StatusTypeHelm, Data: data},
			}}, slog.Default(), client, "alerts", noop.Meter{}, users)
			receiver.Run(ctx)
			if client.posts != 1 || client.userID != tc.wantID {
				t.Errorf("Slack posts=%d userID=%q, want 1 %q", client.posts, client.userID, tc.wantID)
			}
			var status string
			if err := pool.QueryRow(ctx, "SELECT status FROM deploy_log WHERE diid=$1 ORDER BY id DESC LIMIT 1", diid).Scan(&status); err != nil {
				t.Fatal(err)
			}
			if status != "failed" {
				t.Errorf("persisted status = %q, want failed", status)
			}
		})
	}
}
