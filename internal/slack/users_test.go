package slack

import "testing"

func TestUserMappings(t *testing.T) {
	users, err := ParseUserMappings(
		`{"GitHub-User":"U0123456789"}`,
		`{"user@nais.io":"U0123456789"}`,
	)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		actor string
		want  string
	}{
		{"user@nais.io", "U0123456789"},
		{"github-user@nais/fasit/123", "U0123456789"},
		{"GITHUB-USER@nais/fasit/456", "U0123456789"},
		{"missing@nais.io", ""},
		{"github-user@example.com", ""},
		{"github-user@nais/fasit/not-a-run", ""},
		{"github-user@nais//123", ""},
		{"github-user@/fasit/123", ""},
		{"github-user@nais/fasit/123/extra", ""},
		{"github-user", ""},
		{"unknown", ""},
		{"system:serviceaccount:nais-system:app", ""},
	} {
		t.Run(tc.actor, func(t *testing.T) {
			if got := users.UserID(tc.actor); got != tc.want {
				t.Errorf("UserID(%q) = %q, want %q", tc.actor, got, tc.want)
			}
		})
	}
	if got := (UserMappings{}).UserID("github-user@nais/fasit/123"); got != "" {
		t.Errorf("unconfigured UserID = %q, want empty", got)
	}
}

func TestParseUserMappings(t *testing.T) {
	for _, tc := range []struct {
		name    string
		github  string
		email   string
		wantErr bool
	}{
		{name: "absent"},
		{name: "empty objects", github: `{}`, email: `{}`},
		{name: "same normalized login", github: `{"User":"U123","user":"U123"}`},
		{name: "malformed JSON", github: `{`, wantErr: true},
		{name: "wrong shape", email: `[]`, wantErr: true},
		{name: "null", github: `null`, wantErr: true},
		{name: "non-string ID", github: `{"user":123}`, wantErr: true},
		{name: "empty ID", email: `{"user@nais.io":""}`, wantErr: true},
		{name: "mention instead of ID", github: `{"user":"<@U123>"}`, wantErr: true},
		{name: "invalid GitHub login", github: `{"user@host":"U123"}`, wantErr: true},
		{name: "empty GitHub login", github: `{"":"U123"}`, wantErr: true},
		{name: "conflicting normalized login", github: `{"User":"U123","user":"U456"}`, wantErr: true},
		{name: "invalid email", email: `{"user":"U123"}`, wantErr: true},
		{name: "display name", email: `{"User <user@nais.io>":"U123"}`, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseUserMappings(tc.github, tc.email)
			if (err != nil) != tc.wantErr {
				t.Errorf("ParseUserMappings() error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}
