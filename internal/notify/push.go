package notify

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// ntfy and Gotify are the two servers people self-host to receive exactly this
// kind of message. Neither takes homebutler's webhook payload: ntfy wants the
// message as the request body with the title and priority as headers, and
// Gotify wants {title, message, priority} with an application token.

// pushTitle is the one line a phone shows before it is unlocked, so it names
// what happened, to what and on which machine, and nothing else.
func pushTitle(event Event) string {
	from := "homebutler"
	if event.Host != "" {
		from += " on " + event.Host
	}
	if event.Title != "" {
		return from + ": " + event.Title
	}
	name := event.Name
	if name == "" {
		name = event.Source
	}
	if name == "" {
		return from
	}
	return fmt.Sprintf("%s: %s %s", from, name, event.Status)
}

// pushBody is what is read after unlocking: the detail, and what homebutler did
// about it when it did anything.
func pushBody(event Event) string {
	lines := []string{}
	if d := chatDetails(event); d != "" {
		lines = append(lines, d)
	}
	switch {
	case event.Action != "":
		action := "Action: " + event.Action
		if event.Result != "" {
			action += " (" + event.Result + ")"
		}
		lines = append(lines, action)
	case event.Result != "":
		lines = append(lines, "Result: "+event.Result)
	}
	if !event.Time.IsZero() {
		lines = append(lines, event.Time.Format("2006-01-02 15:04:05"))
	}
	if len(lines) == 0 {
		return event.Status
	}
	return strings.Join(lines, "\n")
}

// ntfyPriority and gotifyPriority are the two servers' own scales. 4 and 8 are
// each server's "high", the level that bypasses a quiet-hours rule on a phone.
func ntfyPriority(p Priority) string {
	if p == PriorityHigh {
		return "4"
	}
	return "3"
}

func gotifyPriority(p Priority) int {
	if p == PriorityHigh {
		return 8
	}
	return 4
}

// sendNtfy publishes to a topic. The message is the body and everything else
// is a header, which is ntfy's own shape rather than a translation of ours.
func sendNtfy(cfg *NtfyConfig, event Event) error {
	// Go's own words for an address it cannot use quote all of it, with the
	// topic and any password in it.
	unusable := errors.New("the ntfy url or topic in the config cannot be used")
	endpoint, err := url.JoinPath(cfg.URL, cfg.Topic)
	if err != nil {
		return unusable
	}

	req, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(pushBody(event)))
	if err != nil {
		return unusable
	}
	req.Header.Set("Title", pushTitle(event))
	req.Header.Set("Priority", ntfyPriority(priorityFor(event)))
	// The token is a header rather than a query parameter so that an error
	// quoting the request cannot carry it (#176).
	if cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
	}

	return post(req, event.Late)
}

// sendGotify posts a message to an application. The token identifies which
// application it belongs to, so Gotify has no unauthenticated publish.
func sendGotify(cfg *GotifyConfig, event Event) error {
	unusable := errors.New("the gotify url in the config cannot be used")
	endpoint, err := url.JoinPath(cfg.URL, "message")
	if err != nil {
		return unusable
	}

	payload := map[string]any{
		"title":    pushTitle(event),
		"message":  pushBody(event),
		"priority": gotifyPriority(priorityFor(event)),
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal payload: %w", err)
	}

	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return unusable
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Gotify-Key", cfg.Token)

	return post(req, event.Late)
}
