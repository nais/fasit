//go:build integration_test

package reconciler_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nais/fasit/internal/audit"
	"github.com/nais/fasit/internal/audit/auditsql"
	"github.com/nais/fasit/internal/audit/auditsqlfake"
	"github.com/nais/fasit/internal/message"
	"github.com/nais/fasit/internal/reconciler"
	fasitslack "github.com/nais/fasit/internal/slack"
	"github.com/nais/fasit/internal/testinfra"
	"github.com/slack-go/slack"
	"go.opentelemetry.io/otel/metric/noop"
)

type mentionSlackClient struct {
	userID string
	posts  int
}

func (c *mentionSlackClient) GetFeatureDeployFailedMessageOptions(_, _, _ string, userID ...string) []slack.MsgOption {
	if len(userID) > 0 {
		c.userID = userID[0]
	}
	return nil
}

func (c *mentionSlackClient) PostMessage(_ string, _ []slack.MsgOption) (string, string, error) {
	c.posts++
	return "", "", nil
}

func TestReceiverAssignmentMentions(t *testing.T) {
	base := context.Background()
	db := testinfra.Start(base, t)
	users, err := fasitslack.ParseUserMappings(`{"creator":"U123"}`, `{"editor@nais.io":"U456"}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name         string
		actor        string
		updated      bool
		missingAudit bool
		auditError   bool
		status       string
		wantID       string
		wantPosts    int
	}{
		{name: "creator", actor: "creator@nais/fasit/123", status: "failed", wantID: "U123", wantPosts: 1},
		{name: "description editor does not replace creator", actor: "editor@nais.io", updated: true, status: "failed", wantID: "U123", wantPosts: 1},
		{name: "unmapped description editor does not replace creator", actor: "unmapped@nais.io", updated: true, status: "failed", wantID: "U123", wantPosts: 1},
		{name: "email creator", actor: "editor@nais.io", status: "failed", wantID: "U456", wantPosts: 1},
		{name: "unmapped creator", actor: "unmapped@nais.io", status: "failed", wantPosts: 1},
		{name: "missing history", missingAudit: true, status: "failed", wantPosts: 1},
		{name: "audit lookup failure", auditError: true, status: "failed", wantPosts: 1},
		{name: "success sends no alert", status: "deployed"},
		{name: "installing sends no alert", status: "installing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := db.Pool(base, t)
			ctx := testinfra.Context(base, pool)
			tenantID, envID, assignmentID, diid := uuid.New(), uuid.New(), uuid.New(), uuid.New()
			start := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
			testinfra.Exec(ctx, t, pool,
				fmt.Sprintf("INSERT INTO tenants (id, name) VALUES ('%s', 'tenant')", tenantID),
				fmt.Sprintf("INSERT INTO environments (id, tenant_id, name, kind) VALUES ('%s', '%s', 'dev', 'tenant')", envID, tenantID),
				"INSERT INTO feature_data (name, version, values, chart, source, description, kinds, default_values, dependencies) VALUES ('app', '1.0.0', '{}', 'oci://chart', 'source', 'description', '{tenant}', '{}', '{}')",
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
			addAudit := func(actor, action, objectType, feature string, id uuid.UUID, at time.Time) {
				t.Helper()
				meta, err := json.Marshal(map[string]string{"assignmentId": id.String()})
				if err != nil {
					t.Fatal(err)
				}
				_, err = pool.Exec(ctx, `INSERT INTO audits
					(actor, action, description, object_type, object_id, feature, metadata, created_at)
					VALUES ($1, $2, '', $3, 'app', $4, $5, $6)`,
					actor, action, objectType, feature, meta, at)
				if err != nil {
					t.Fatal(err)
				}
			}
			if !tc.missingAudit {
				creator := tc.actor
				if tc.updated {
					creator = "creator@nais/fasit/123"
				}
				addAudit(creator, "created", "assignment", "app", assignmentID, start.Add(-2*time.Minute))
				if tc.updated {
					addAudit(tc.actor, "updated", "assignment", "app", assignmentID, start)
				}
				addAudit("later@nais.io", "updated", "assignment", "app", assignmentID, start.Add(time.Minute))
				addAudit("wrong@nais.io", "updated", "assignment", "app", uuid.New(), start.Add(-time.Second))
				addAudit("wrong@nais.io", "updated", "assignment", "other", assignmentID, start.Add(-time.Second))
				addAudit("wrong@nais.io", "updated", "configuration", "app", assignmentID, start.Add(-time.Second))
				addAudit("wrong@nais.io", "redeploy", "assignment", "app", assignmentID, start.Add(-time.Second))
			}
			if tc.auditError {
				ctx = audit.RegisterTestDeps(ctx, &auditsqlfake.Querier{
					AuditListAssignmentCreatorsFunc: func(context.Context, []string) ([]auditsql.ListAssignmentCreatorsRow, error) {
						return nil, errors.New("audit lookup failed")
					},
				}, slog.Default())
			}
			data, err := json.Marshal(map[string]string{"DIID": diid.String(), "rolloutStatus": tc.status})
			if err != nil {
				t.Fatal(err)
			}
			client := &mentionSlackClient{}
			receiver := reconciler.NewReceiver(pool, &fakeClient{messages: []message.Status{
				{Type: message.StatusTypeHelm, Data: data},
			}}, slog.Default(), client, "alerts", noop.Meter{}, users)
			receiver.Run(ctx)
			if client.posts != tc.wantPosts || client.userID != tc.wantID {
				t.Errorf("Slack posts=%d userID=%q, want %d %q", client.posts, client.userID, tc.wantPosts, tc.wantID)
			}
			var status, hash string
			if err := pool.QueryRow(ctx, "SELECT status, hash FROM deploy_log WHERE diid=$1 ORDER BY id DESC LIMIT 1", diid).Scan(&status, &hash); err != nil {
				t.Fatal(err)
			}
			if status != tc.status || hash != "abc" {
				t.Errorf("persisted status=%q hash=%q, want %q and abc", status, hash, tc.status)
			}
		})
	}
}
