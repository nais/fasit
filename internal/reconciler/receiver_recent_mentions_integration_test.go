//go:build integration_test

package reconciler_test

import (
	"context"
	"encoding/json"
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

func TestReceiverRecentChangeMentions(t *testing.T) {
	base := context.Background()
	db := testinfra.Start(base, t)
	users, err := slack.ParseUserMappings("", `{"creator@nais.io":"U123","editor@nais.io":"U456"}`)
	if err != nil {
		t.Fatal(err)
	}
	type event struct {
		offset                         time.Duration
		actor, action, scope, metadata string
	}
	created := event{-4 * time.Minute, "editor", "created", "environment", `{}`}
	changed := event{-2 * time.Minute, "editor", "updated", "environment", `{"old":"[1, 2]","new":"[1,3]"}`}
	removed := event{-time.Minute, "editor", "deleted", "environment", `{}`}
	assigned := event{-5 * time.Minute, "creator", "created", "assignment", ""}
	for _, tc := range []struct {
		name   string
		events []event
		want   string
	}{
		{"stale creator", nil, ""},
		{"window includes five minutes before start", []event{assigned}, "U123"},
		{"window excludes deploy start and later status interval", []event{
			{0, "editor", "created", "environment", `{}`},
			{time.Minute, "editor", "deleted", "environment", `{}`},
		}, ""},
		{"newer config creation wins", []event{assigned, created}, "U456"},
		{"newer config update wins", []event{changed, assigned}, "U456"},
		{"newer config deletion wins", []event{assigned, removed}, "U456"},
		{"known no-op edits are skipped", []event{
			assigned,
			{-time.Minute, "editor", "updated", "assignment", ""},
			{-time.Minute, "editor", "updated", "environment", `{"old":"[1, 2]","new":"[1,2]"}`},
		}, "U123"},
		{"unrelated events are skipped", []event{
			assigned,
			{-time.Minute, "editor", "created", "different assignment", ""},
			{-time.Minute, "editor", "created", "different feature", `{}`},
			{-time.Minute, "editor", "created", "different environment", `{}`},
			{-time.Minute, "editor", "created", "global", `{}`},
			{-time.Minute, "editor", "redeploy", "assignment", ""},
		}, "U123"},
		{"unverifiable update blocks older actor", []event{
			assigned,
			{-time.Minute, "editor", "updated", "environment", `{"secret":"true"}`},
		}, ""},
		{"malformed metadata blocks older actor", []event{
			assigned,
			{-time.Minute, "editor", "updated", "environment", `{"old":"bad JSON","new":"1"}`},
		}, ""},
		{"unmapped newer actor blocks older actor", []event{
			assigned,
			{-time.Minute, "unmapped", "created", "environment", `{}`},
		}, ""},
		{"tied distinct actors are ambiguous", []event{
			assigned, removed,
			{-time.Minute, "creator", "created", "environment", `{}`},
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := db.Pool(base, t)
			ctx := testinfra.Context(base, pool)
			start := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
			tenantID, envID, otherEnvID, assignmentID, diid := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
			exec := func(query string, args ...any) {
				t.Helper()
				if _, err := pool.Exec(ctx, query, args...); err != nil {
					t.Fatal(err)
				}
			}
			exec(`INSERT INTO tenants (id, name) VALUES ($1, 'tenant')`, tenantID)
			exec(`INSERT INTO environments (id, tenant_id, name, kind) VALUES ($1, $3, 'dev', 'tenant'), ($2, $3, 'other', 'tenant')`, envID, otherEnvID, tenantID)
			exec(`INSERT INTO feature_data (name, version, values, chart, source, description, kinds, default_values, dependencies)
				VALUES ('app', '1.0.0', 'null', 'oci://chart', 'source', '', '{tenant}', '{}', '{}')`)
			exec(`INSERT INTO feature_assignments (id, feature_name, version) VALUES ($1, 'app', '1.0.0')`, assignmentID)
			exec(`INSERT INTO deploy_log (diid, environment_id, feature_assignment_id, feature_name, feature_version, status, hash, created)
				VALUES ($1, $2, $3, 'app', '1.0.0', 'sent', 'abc', $4), ($1, $2, $3, 'app', '1.0.0', 'installing', 'abc', $5)`,
				diid, envID, assignmentID, start, start.Add(2*time.Minute))
			stale := assigned
			stale.offset -= time.Microsecond
			for _, e := range append([]event{stale}, tc.events...) {
				featureName, objectType, objectID, env, metadata := "app", "configuration", "app/items", &envID, e.metadata
				switch e.scope {
				case "assignment", "different assignment":
					id := assignmentID
					if e.scope == "different assignment" {
						id = uuid.New()
					}
					objectType, objectID, env = "assignment", "app", nil
					metadata = `{"assignmentId":"` + id.String() + `"}`
				case "different feature":
					featureName, objectID = "other", "other/items"
				case "different environment":
					env = &otherEnvID
				case "global":
					env = nil
				}
				exec(`INSERT INTO audits (actor, action, description, object_type, object_id, feature, environment_id, metadata, created_at)
					VALUES ($1, $2, '', $3, $4, $5, $6, $7, $8)`, e.actor+"@nais.io", e.action, objectType, objectID, featureName, env, metadata, start.Add(e.offset))
			}
			data, err := json.Marshal(message.Helm{DIID: diid, RolloutStatus: "failed"})
			if err != nil {
				t.Fatal(err)
			}
			client := &mentionSlackClient{}
			receiver := reconciler.NewReceiver(pool, &fakeClient{messages: []message.Status{
				{Type: message.StatusTypeHelm, Data: data},
			}}, slog.Default(), client, "alerts", noop.Meter{}, users)
			receiver.Run(ctx)
			if client.posts != 1 || client.userID != tc.want {
				t.Errorf("Slack posts=%d userID=%q, want 1 %q", client.posts, client.userID, tc.want)
			}
		})
	}
}
