package slack

import (
	"encoding/json"
	"fmt"
	"net/mail"
	"regexp"
	"strconv"
	"strings"
)

var (
	githubLoginPattern = regexp.MustCompile(`^[a-zA-Z0-9]+(-[a-zA-Z0-9]+)*$`)
	slackUserIDPattern = regexp.MustCompile(`^[UW][A-Z0-9]+$`)
)

type UserMappings struct {
	github map[string]string
	email  map[string]string
}

func ParseUserMappings(githubJSON, emailJSON string) (UserMappings, error) {
	github, err := parseUsers(githubJSON, "SLACK_GITHUB_USERS")
	if err != nil {
		return UserMappings{}, err
	}
	normalized := make(map[string]string, len(github))
	for login, id := range github {
		if !githubLoginPattern.MatchString(login) {
			return UserMappings{}, fmt.Errorf("SLACK_GITHUB_USERS: invalid GitHub login %q", login)
		}
		key := strings.ToLower(login)
		if previous, ok := normalized[key]; ok && previous != id {
			return UserMappings{}, fmt.Errorf("SLACK_GITHUB_USERS: conflicting mappings for %q", key)
		}
		normalized[key] = id
	}

	email, err := parseUsers(emailJSON, "SLACK_EMAIL_USERS")
	if err != nil {
		return UserMappings{}, err
	}
	for address := range email {
		parsed, err := mail.ParseAddress(address)
		if err != nil || parsed.Address != address {
			return UserMappings{}, fmt.Errorf("SLACK_EMAIL_USERS: invalid email address %q", address)
		}
	}
	return UserMappings{github: normalized, email: email}, nil
}

func parseUsers(raw, variable string) (map[string]string, error) {
	if raw == "" {
		return nil, nil
	}
	var users map[string]string
	if err := json.Unmarshal([]byte(raw), &users); err != nil {
		return nil, fmt.Errorf("%s: expected a JSON object of identities to Slack user IDs: %w", variable, err)
	}
	if users == nil {
		return nil, fmt.Errorf("%s: expected a JSON object, not null", variable)
	}
	for identity, id := range users {
		if !slackUserIDPattern.MatchString(id) {
			return nil, fmt.Errorf("%s: invalid Slack user ID for %q", variable, identity)
		}
	}
	return users, nil
}

func (m UserMappings) UserID(actor string) string {
	if id := m.email[actor]; id != "" {
		return id
	}
	login, source, ok := strings.Cut(actor, "@")
	if !ok || !githubLoginPattern.MatchString(login) {
		return ""
	}
	parts := strings.Split(source, "/")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" {
		return ""
	}
	if _, err := strconv.ParseUint(parts[2], 10, 64); err != nil {
		return ""
	}
	return m.github[strings.ToLower(login)]
}
