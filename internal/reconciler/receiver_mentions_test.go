package reconciler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/nais/fasit/internal/audit"
	"github.com/nais/fasit/internal/audit/auditsql"
	"github.com/nais/fasit/internal/audit/auditsqlfake"
	envpkg "github.com/nais/fasit/internal/environment"
	"github.com/nais/fasit/internal/environment/environmentsql"
	"github.com/nais/fasit/internal/feature"
	"github.com/nais/fasit/internal/message"
	"github.com/nais/fasit/internal/reconciler/reconcilersql"
	"github.com/nais/fasit/internal/slack"
	slackapi "github.com/slack-go/slack"
)

type mentionDeployQuerier struct {
	reconcilersql.Querier
	deploy   reconcilersql.LatestDeployByDIIDRow
	appended []reconcilersql.AppendDeployStatusParams
}

func (q *mentionDeployQuerier) LatestDeployByDIID(context.Context, uuid.UUID) (reconcilersql.LatestDeployByDIIDRow, error) {
	return q.deploy, nil
}

func (q *mentionDeployQuerier) AppendDeployStatus(_ context.Context, arg reconcilersql.AppendDeployStatusParams) error {
	q.appended = append(q.appended, arg)
	return nil
}

type mentionEnvironmentQuerier struct {
	environmentsql.Querier
}

func (q *mentionEnvironmentQuerier) GetEnvironment(_ context.Context, id uuid.UUID) (environmentsql.Environment, error) {
	return environmentsql.Environment{ID: id, Name: "dev"}, nil
}

func (q *mentionEnvironmentQuerier) GetTenant(_ context.Context, id uuid.UUID) (environmentsql.Tenant, error) {
	return environmentsql.Tenant{ID: id, Name: "tenant"}, nil
}

type mentionClient struct {
	userID  string
	posts   int
	postErr error
}

func (c *mentionClient) GetFeatureDeployFailedMessageOptions(_, _, _ string, userID ...string) []slackapi.MsgOption {
	if len(userID) > 0 {
		c.userID = userID[0]
	}
	return nil
}

func (c *mentionClient) PostMessage(_ string, _ []slackapi.MsgOption) (string, string, error) {
	c.posts++
	return "", "", c.postErr
}

func TestHelmFailureMentionsPreserveStatus(t *testing.T) {
	users, err := slack.ParseUserMappings("", `{"user@nais.io":"U123"}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name        string
		status      feature.DeployStatus
		actor       string
		auditErr    error
		postErr     error
		wantID      string
		wantLookups int
		wantPosts   int
	}{
		{name: "mapped", status: feature.DeployStatusFailed, actor: "user@nais.io", wantID: "U123", wantLookups: 1, wantPosts: 1},
		{name: "missing mapping", status: feature.DeployStatusFailed, actor: "other@nais.io", wantLookups: 1, wantPosts: 1},
		{name: "missing history", status: feature.DeployStatusFailed, auditErr: pgx.ErrNoRows, wantLookups: 1, wantPosts: 1},
		{name: "audit error", status: feature.DeployStatusFailed, auditErr: errors.New("audit unavailable"), wantLookups: 1, wantPosts: 1},
		{name: "Slack error", status: feature.DeployStatusFailed, actor: "user@nais.io", postErr: errors.New("Slack unavailable"), wantID: "U123", wantLookups: 1, wantPosts: 1},
		{name: "deployed", status: feature.DeployStatusDeployed},
		{name: "installing", status: feature.DeployStatusInstalling},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			log := slog.New(slog.NewTextHandler(&logs, nil))
			lookups := 0
			ctx := audit.RegisterTestDeps(context.Background(), &auditsqlfake.Querier{
				AuditListAssignmentCreatorsFunc: func(_ context.Context, ids []string) ([]auditsql.ListAssignmentCreatorsRow, error) {
					lookups++
					if tc.actor == "" {
						return nil, tc.auditErr
					}
					return []auditsql.ListAssignmentCreatorsRow{{AssignmentID: ids[0], Actor: tc.actor}}, tc.auditErr
				},
			}, log)
			ctx = context.WithValue(ctx, envpkg.QuerierKey, &mentionEnvironmentQuerier{})
			q := &mentionDeployQuerier{deploy: reconcilersql.LatestDeployByDIIDRow{
				EnvironmentID: uuid.New(), FeatureAssignmentID: uuid.New(),
				FeatureName: "app", FeatureVersion: "1.0.0", Hash: "abc",
			}}
			client := &mentionClient{postErr: tc.postErr}
			receiver := &Receiver{log: log, slack: client, slackUsers: users, querier: q}
			diid := uuid.New()
			data, err := json.Marshal(message.Helm{DIID: diid, RolloutStatus: tc.status})
			if err != nil {
				t.Fatal(err)
			}
			if err := receiver.handlerHelm(ctx, message.Status{Data: data}); err != nil {
				t.Fatal(err)
			}
			if lookups != tc.wantLookups || client.posts != tc.wantPosts || client.userID != tc.wantID {
				t.Errorf("lookups=%d posts=%d userID=%q, want %d %d %q", lookups, client.posts, client.userID, tc.wantLookups, tc.wantPosts, tc.wantID)
			}
			if len(q.appended) != 1 {
				t.Fatalf("appended %d statuses, want 1", len(q.appended))
			}
			got := q.appended[0]
			if got.Diid != diid || got.Status != tc.status.String() || got.Hash != q.deploy.Hash || got.FeatureAssignmentID != q.deploy.FeatureAssignmentID {
				t.Errorf("incorrect persisted status: %+v", got)
			}
		})
	}
}

func TestFailedDeployUserID(t *testing.T) {
	users, err := slack.ParseUserMappings(`{"user":"U123"}`, `{"user@nais.io":"U456"}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		actor string
		err   error
		want  string
	}{
		{name: "GitHub actor", actor: "user@nais/fasit/123", want: "U123"},
		{name: "email actor", actor: "user@nais.io", want: "U456"},
		{name: "unmapped actor", actor: "unmapped@nais.io"},
		{name: "missing history", err: pgx.ErrNoRows},
		{name: "query failure", err: errors.New("database unavailable")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			log := slog.New(slog.NewTextHandler(&logs, nil))
			deploy := reconcilersql.LatestDeployByDIIDRow{
				FeatureAssignmentID: uuid.New(),
				EnvironmentID:       uuid.New(),
				FeatureName:         "app",
			}
			q := &auditsqlfake.Querier{
				AuditListAssignmentCreatorsFunc: func(_ context.Context, ids []string) ([]auditsql.ListAssignmentCreatorsRow, error) {
					if len(ids) != 1 || ids[0] != deploy.FeatureAssignmentID.String() {
						t.Errorf("unexpected audit lookup: %v", ids)
					}
					if tc.actor == "" {
						return nil, tc.err
					}
					return []auditsql.ListAssignmentCreatorsRow{{AssignmentID: deploy.FeatureAssignmentID.String(), Actor: tc.actor}}, tc.err
				},
			}
			ctx := audit.RegisterTestDeps(context.Background(), q, log)
			receiver := &Receiver{log: log, slackUsers: users}
			if got := receiver.failedDeployUserID(ctx, deploy); got != tc.want {
				t.Errorf("failedDeployUserID = %q, want %q", got, tc.want)
			}
			if tc.want == "" && !strings.Contains(logs.String(), "assignment_id=") {
				t.Errorf("fallback did not log assignment context: %q", logs.String())
			}
		})
	}
}
