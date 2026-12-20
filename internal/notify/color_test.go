package notify

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A rule that tripped but was left to systemd or pm2 is neither a success nor
// a failure, and the chat colour says so: amber, not the red of a failed
// restart.
func TestSkippedResultIsAmberInSlackAndDiscord(t *testing.T) {
	var got []byte
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got, _ = io.ReadAll(r.Body)
	}))
	defer srv.Close()

	ev := event("triggered")
	for result, slack := range map[string]string{"success": "#36a64f", "skipped": "#e08a00", "failed": "#ff0000"} {
		ev.Result = result
		if err := sendSlack(&SlackConfig{WebhookURL: srv.URL}, ev); err != nil {
			t.Fatal(err)
		}
		var p struct {
			Attachments []struct{ Color string } `json:"attachments"`
		}
		if err := json.Unmarshal(got, &p); err != nil || len(p.Attachments) == 0 || p.Attachments[0].Color != slack {
			t.Errorf("slack %s: colour %+v, want %s", result, p, slack)
		}
	}
	for result, discord := range map[string]int{"success": 0x36a64f, "skipped": 0xe08a00, "failed": 0xff0000} {
		ev.Result = result
		if err := sendDiscord(&DiscordConfig{WebhookURL: srv.URL}, ev); err != nil {
			t.Fatal(err)
		}
		var p struct {
			Embeds []struct{ Color int } `json:"embeds"`
		}
		if err := json.Unmarshal(got, &p); err != nil || len(p.Embeds) == 0 || p.Embeds[0].Color != discord {
			t.Errorf("discord %s: colour %+v, want %#x", result, p, discord)
		}
	}
}
