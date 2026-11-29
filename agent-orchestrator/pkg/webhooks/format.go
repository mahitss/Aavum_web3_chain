package webhooks

import (
	"encoding/json"
	"strings"
)

const explorerBase = "https://explorer-test.qday.info"

type slackMessage struct {
	Text   string       `json:"text"`
	Blocks []slackBlock `json:"blocks"`
}

type slackBlock struct {
	Type     string      `json:"type"`
	Text     *slackText  `json:"text,omitempty"`
	Elements []slackElem `json:"elements,omitempty"`
}

type slackText struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type slackElem struct {
	Type string    `json:"type"`
	Text slackText `json:"text"`
	URL  string    `json:"url"`
}

type discordMessage struct {
	Embeds []discordEmbed `json:"embeds"`
}

type discordEmbed struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	URL         string `json:"url"`
	Color       int    `json:"color"`
}

// FormatSlack renders a high-severity event as Slack Block Kit. The HMAC covers these bytes.
func FormatSlack(event string, fields map[string]string) (string, error) {
	link := explorerLink(fields["txHash"])
	message := slackMessage{
		Text: event,
		Blocks: []slackBlock{
			{Type: "header", Text: &slackText{Type: "plain_text", Text: event}},
			{Type: "section", Text: &slackText{Type: "mrkdwn", Text: summary(fields)}},
			{Type: "actions", Elements: []slackElem{{
				Type: "button",
				Text: slackText{Type: "plain_text", Text: "Aevum explorer"},
				URL:  link,
			}}},
		},
	}
	raw, err := json.Marshal(message)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// FormatDiscord renders a high-severity event as a Discord embed. The HMAC covers these bytes.
func FormatDiscord(event string, fields map[string]string) (string, error) {
	link := explorerLink(fields["txHash"])
	message := discordMessage{Embeds: []discordEmbed{{
		Title:       event,
		Description: summary(fields),
		URL:         link,
		Color:       0xE11D48,
	}}}
	raw, err := json.Marshal(message)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func summary(fields map[string]string) string {
	parts := []string{}
	for _, key := range []string{"jobId", "status", "taskId", "amount", "txHash"} {
		if fields[key] != "" {
			parts = append(parts, key+" "+fields[key])
		}
	}
	if len(parts) == 0 {
		return "Nexus402 high-severity event"
	}
	return strings.Join(parts, " · ")
}

func explorerLink(tx string) string {
	tx = strings.TrimSpace(tx)
	if strings.HasPrefix(tx, "0x") && len(tx) == 66 {
		return explorerBase + "/tx/" + tx
	}
	return explorerBase
}

func decodePayload(canonical string, into map[string]string) error {
	var parsed map[string]string
	if err := json.Unmarshal([]byte(canonical), &parsed); err != nil {
		return err
	}
	for key, value := range parsed {
		into[key] = value
	}
	return nil
}
