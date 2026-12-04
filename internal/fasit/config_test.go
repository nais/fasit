package fasit

import (
	"context"
	"strings"
	"testing"

	"github.com/sethvargo/go-envconfig"
)

func TestSlackMappingConfig(t *testing.T) {
	for _, tc := range []struct {
		name    string
		env     map[string]string
		actor   string
		wantID  string
		wantErr string
	}{
		{name: "absent optional secret", actor: "user@nais.io"},
		{
			name:   "GitHub mapping",
			env:    map[string]string{"SLACK_GITHUB_USERS": `{"user":"U123"}`},
			actor:  "user@nais/fasit/123",
			wantID: "U123",
		},
		{
			name:   "email mapping",
			env:    map[string]string{"SLACK_EMAIL_USERS": `{"user@nais.io":"U123"}`},
			actor:  "user@nais.io",
			wantID: "U123",
		},
		{
			name:    "malformed mapping",
			env:     map[string]string{"SLACK_GITHUB_USERS": `{`},
			wantErr: "SLACK_GITHUB_USERS",
		},
		{
			name:    "invalid email mapping",
			env:     map[string]string{"SLACK_EMAIL_USERS": `{"user@nais.io":"<@U123>"}`},
			wantErr: "SLACK_EMAIL_USERS",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := newConfig(context.Background(), envconfig.MapLookuper(tc.env))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("newConfig() error = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := cfg.slackUsers.UserID(tc.actor); got != tc.wantID {
				t.Errorf("configured UserID = %q, want %q", got, tc.wantID)
			}
		})
	}
}
