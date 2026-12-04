package slack

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	slackapi "github.com/slack-go/slack"
)

func TestFailedDeployMessageMention(t *testing.T) {
	for _, tc := range []struct {
		name   string
		userID string
		suffix string
	}{
		{name: "without mapping"},
		{name: "with mapping", userID: "U0123456789", suffix: "\n*Assignment creator:* <@U0123456789>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var text string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := r.ParseForm(); err != nil {
					t.Errorf("parse Slack request: %v", err)
					http.Error(w, "bad request", http.StatusBadRequest)
					return
				}
				var blocks []struct {
					Text struct {
						Text string `json:"text"`
					} `json:"text"`
				}
				if err := json.Unmarshal([]byte(r.Form.Get("blocks")), &blocks); err != nil {
					t.Errorf("decode Slack blocks: %v", err)
				} else if len(blocks) != 1 {
					t.Errorf("got %d blocks, want 1", len(blocks))
				} else {
					text = blocks[0].Text.Text
				}
				w.Header().Set("Content-Type", "application/json")
				if _, err := fmt.Fprint(w, `{"ok":true,"channel":"C123","ts":"123.456"}`); err != nil {
					t.Errorf("write Slack response: %v", err)
				}
			}))
			defer server.Close()
			client := &Slack{client: slackapi.New("test", slackapi.OptionAPIURL(server.URL+"/"))}
			options := client.GetFeatureDeployFailedMessageOptions("app", "tenant", "dev", tc.userID)
			if _, _, err := client.PostMessage("alerts", options); err != nil {
				t.Fatal(err)
			}
			want := "*:x: Feature deploy failed*\n\n*Feature:* app\n*Tenant:* tenant\n*Environment:* dev" + tc.suffix
			if text != want {
				t.Errorf("message = %q, want %q", text, want)
			}
		})
	}
}
