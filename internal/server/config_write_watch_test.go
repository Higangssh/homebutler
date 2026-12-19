package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/config"
)

// serverWith is a serve over a real file holding contents. token is empty for
// a dashboard that cannot write.
func serverWith(t *testing.T, contents, token string) (*Server, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	srv := New(cfg, "127.0.0.1", 8080)
	if token != "" {
		srv.SetToken(token)
	}
	return srv, path
}

func configBody(t *testing.T, srv *Server) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(do(t, srv, "GET", "/api/config", "").Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body
}

const watchConfigFile = `servers:
  - name: local
    host: 127.0.0.1
    local: true
watch:
  enabled: true      # the README spelling
  on_incident: true
`

func TestWatchSettingsAreServedInTheShapeTheyAreSaved(t *testing.T) {
	srv, _ := serverWith(t, watchConfigFile, "test-token")
	w := configBody(t, srv)["watch"].(map[string]any)

	notify := w["notify"].(map[string]any)
	if notify["enabled"] != true || notify["notify_on"] != "all" || notify["cooldown"] != "5m" {
		t.Fatalf("notify: %v", notify)
	}
	if _, ok := notify["on_incident"]; ok {
		t.Fatal("the dashboard was offered the boolean notify_on replaced")
	}
	flapping := w["flapping"].(map[string]any)
	if flapping["short_window"] != "10m" || flapping["long_window"] != "24h" {
		t.Fatalf("flapping: %v", flapping)
	}
	if got := w["retention"].(map[string]any)["max_incidents"]; got != float64(200) {
		t.Fatalf("retention: %v", got)
	}
}

func TestSavingWatchRewritesTheFlatKeysAndSaysSo(t *testing.T) {
	srv, path := serverWith(t, watchConfigFile, "test-token")
	rev := currentRevision(t, srv)

	w := do(t, srv, "PUT", "/api/config/watch", fmt.Sprintf(`{"revision":%q,"notify":{"cooldown":"2m"},"retention":{"max_incidents":-1}}`, rev))
	if w.Code != http.StatusOK {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
	var resp saveResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.RestartNeeded) != 1 || resp.RestartNeeded[0] != "watch" {
		t.Fatalf("restart_needed: %v", resp.RestartNeeded)
	}
	if len(resp.Notices) != 1 || !strings.Contains(resp.Notices[0], "watch.enabled, watch.on_incident") {
		t.Fatalf("notices: %v", resp.Notices)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "on_incident") {
		t.Fatalf("the boolean is still in the file:\n%s", data)
	}

	notify := configBody(t, srv)["watch"].(map[string]any)["notify"].(map[string]any)
	if notify["enabled"] != true || notify["notify_on"] != "all" || notify["cooldown"] != "2m" {
		t.Fatalf("after the save: %v", notify)
	}
	if got := configBody(t, srv)["watch"].(map[string]any)["retention"].(map[string]any)["max_incidents"]; got != float64(-1) {
		t.Fatalf("unlimited retention read back as %v", got)
	}
}

func TestSavingWatchRefusesAValueConfigValidateWould(t *testing.T) {
	srv, path := serverWith(t, watchConfigFile, "test-token")
	for _, body := range []string{
		`"notify":{"notify_on":"sometimes"}`,
		`"notify":{"cooldown":"soon"}`,
		`"flapping":{"short_window":"0s"}`,
		`"flapping":{"long_threshold":0}`,
		`"retention":{"max_incidents":0}`,
	} {
		w := do(t, srv, "PUT", "/api/config/watch", fmt.Sprintf(`{"revision":%q,%s}`, currentRevision(t, srv), body))
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `"error":"watch.`) {
			t.Errorf("%s: got %d %s, want a 400 naming the field", body, w.Code, w.Body)
		}
	}
	data, _ := os.ReadFile(path)
	if string(data) != watchConfigFile {
		t.Fatalf("a refused save changed the file:\n%s", data)
	}
}

func TestSavingWatchRefusesAStaleRevision(t *testing.T) {
	srv, path := serverWith(t, watchConfigFile, "test-token")
	rev := currentRevision(t, srv)
	if err := os.WriteFile(path, []byte(watchConfigFile+"# edited in vim\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w := do(t, srv, "PUT", "/api/config/watch", fmt.Sprintf(`{"revision":%q,"notify":{"enabled":false}}`, rev))
	if w.Code != http.StatusConflict {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
}

func TestSavingWatchNeedsSomethingToChange(t *testing.T) {
	srv, _ := serverWith(t, watchConfigFile, "test-token")
	w := do(t, srv, "PUT", "/api/config/watch", fmt.Sprintf(`{"revision":%q,"notify":{}}`, currentRevision(t, srv)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
}

func TestSavingWatchIsAbsentWithoutAToken(t *testing.T) {
	srv, _ := serverWith(t, watchConfigFile, "")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest("PUT", "/api/config/watch", strings.NewReader(`{"notify":{"enabled":false}}`)))
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected the route not to exist, got %d", w.Code)
	}
}

func TestDemoWatchSaveRefusesWhatTheRealOneWould(t *testing.T) {
	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	srv := New(cfg, "127.0.0.1", 8080, true)
	srv.SetToken("test-token")

	ok := do(t, srv, "PUT", "/api/config/watch", fmt.Sprintf(`{"revision":%q,"notify":{"notify_on":"incident"}}`, demoRevision))
	if ok.Code != http.StatusOK {
		t.Fatalf("got %d: %s", ok.Code, ok.Body)
	}
	bad := do(t, srv, "PUT", "/api/config/watch", fmt.Sprintf(`{"revision":%q,"notify":{"notify_on":"sometimes"}}`, demoRevision))
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("got %d: %s", bad.Code, bad.Body)
	}
	if _, ok := configBody(t, srv)["watch"]; !ok {
		t.Fatal("the demo config has no watch section")
	}
}
