package slack

import (
	"fmt"

	"github.com/slack-go/slack"
)

func (s *Slack) GetFeatureDeployFailedMessageOptions(feature, tenant, environment string, userID ...string) []slack.MsgOption {
	text := fmt.Sprintf("*:x: Feature deploy failed*\n\n*Feature:* %s\n*Tenant:* %s\n*Environment:* %s", feature, tenant, environment)
	if len(userID) > 0 && userID[0] != "" {
		text += fmt.Sprintf("\n*Assignment creator:* <@%s>", userID[0])
	}
	blocks := []slack.Block{
		slack.NewSectionBlock(
			slack.NewTextBlockObject("mrkdwn", text, false, false),
			nil, nil,
		),
	}

	return []slack.MsgOption{
		slack.MsgOptionBlocks(blocks...),
	}
}
