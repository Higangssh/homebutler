package cmd

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/notify"
	"github.com/Higangssh/homebutler/internal/watch"
)

// watch start threw these errors away, so a channel that had been dead for
// months said nothing anywhere.
func TestWatchSaysWhichChannelsFailed(t *testing.T) {
	dir, old := t.TempDir(), notify.Dir
	t.Cleanup(func() { notify.Dir = old })
	notify.Dir = func() (string, error) { return dir, nil }
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.Close()
	n := watch.NewWatchNotifier(watch.NotifySettings{Enabled: true, OnIncident: true}, &notify.ProviderConfig{
		Slack: &notify.SlackConfig{WebhookURL: srv.URL + "/SECRET"},
		Ntfy:  &notify.NtfyConfig{URL: srv.URL, Topic: "SECRET", Token: "SECRET"},
	})
	var out strings.Builder
	sayNotifyErrors(&out, n.NotifyIncident(watch.Incident{Container: "web", DetectedAt: time.Now()}, watch.FlappingResult{}, nil, time.Now()))
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "  → notify error: slack: request to "+srv.URL+" failed: ") ||
		!strings.HasPrefix(lines[1], "  → notify error: ntfy: ") || !strings.HasSuffix(lines[1], "; kept, and sent once it works") {
		t.Errorf("printed %q", out.String())
	}
	if strings.Contains(out.String(), "SECRET") {
		t.Errorf("a secret in %q", out.String())
	}
	out.Reset()
	sayNotifyErrors(&out, nil)
	if out.Len() != 0 {
		t.Errorf("printed %q for nothing", out.String())
	}
}
