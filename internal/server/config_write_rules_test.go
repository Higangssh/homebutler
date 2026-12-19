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

// rulesServer is a serve over a real file with an exec rule in it. HOME is
// moved so a real ~/.homebutler/alerts.yaml on the machine running the tests
// cannot decide what they see.
func rulesServer(t *testing.T, contents, token string) (*Server, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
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

const rulesConfigFile = `servers:
  - name: local
    host: 127.0.0.1
    local: true
alerts:
  cpu: 90
  rules:
    - name: disk-full
      metric: disk
      threshold: 85
      action: notify
    - name: prune
      metric: disk
      threshold: 95
      action: exec
      exec: 'curl -H "Authorization: Bearer s3cret" https://example.com/prune'
`

func getRules(t *testing.T, srv *Server) alertRules {
	t.Helper()
	var body struct {
		AlertRules alertRules `json:"alert_rules"`
	}
	if err := json.Unmarshal(do(t, srv, "GET", "/api/config", "").Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body.AlertRules
}

func TestExecRulesAreServedLockedAndWithoutTheirCommand(t *testing.T) {
	srv, _ := rulesServer(t, rulesConfigFile, "test-token")

	raw := do(t, srv, "GET", "/api/config", "").Body.String()
	if strings.Contains(raw, "s3cret") || strings.Contains(raw, "curl") {
		t.Fatalf("the exec command was served: %s", raw)
	}
	rules := getRules(t, srv)
	if rules.Source != "config" || !rules.Editable || len(rules.Rules) != 2 {
		t.Fatalf("rules: %+v", rules)
	}
	if rules.Rules[0].Locked || !rules.Rules[1].Locked || !strings.Contains(rules.Rules[1].LockReason, "exec") {
		t.Fatalf("locks: %+v", rules.Rules)
	}
}

func TestSavingRulesWritesTheFileAndKeepsTheExecRule(t *testing.T) {
	srv, path := rulesServer(t, rulesConfigFile, "test-token")
	body := fmt.Sprintf(`{"revision":%q,"rules":[
		{"name":"disk-full","threshold":80},
		{"name":"web","metric":"container","watch":["nginx"],"action":"restart","cooldown":"5m"}]}`, currentRevision(t, srv))
	w := do(t, srv, "PUT", "/api/config/alert-rules", body)
	if w.Code != http.StatusOK {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
	data, _ := os.ReadFile(path)
	execLines := rulesConfigFile[strings.Index(rulesConfigFile, "    - name: prune"):]
	if !strings.Contains(string(data), execLines) {
		t.Fatalf("the exec rule changed:\n%s", data)
	}
	if rules := getRules(t, srv); len(rules.Rules) != 3 || rules.Rules[0].Threshold != 80 || rules.Rules[2].Name != "web" {
		t.Fatalf("after the save: %+v", rules.Rules)
	}
}

func TestSavingRulesRefusesExec(t *testing.T) {
	for name, rule := range map[string]string{
		"exec field":           `{"name":"disk-full","exec":"rm -rf /"}`,
		"exec in other case":   `{"name":"disk-full","EXEC":"rm -rf /"}`,
		"timeout field":        `{"name":"disk-full","timeout":"1m"}`,
		"action exec":          `{"name":"disk-full","action":"exec"}`,
		"new exec rule":        `{"name":"new","metric":"cpu","threshold":90,"action":"exec"}`,
		"edit the exec rule":   `{"name":"prune","threshold":90}`,
		"remove the exec rule": `{"name":"prune","remove":true}`,
		"rename the exec rule": `{"name":"prune","rename":"cleanup"}`,
		"rename onto it":       `{"name":"disk-full","rename":"prune"}`,
	} {
		srv, path := rulesServer(t, rulesConfigFile, "test-token")
		w := do(t, srv, "PUT", "/api/config/alert-rules", fmt.Sprintf(`{"revision":%q,"rules":[%s]}`, currentRevision(t, srv), rule))
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "config file") {
			t.Errorf("%s: got %d %s", name, w.Code, w.Body)
		}
		if data, _ := os.ReadFile(path); string(data) != rulesConfigFile {
			t.Errorf("%s: the file changed:\n%s", name, data)
		}
	}
}

func TestSavingRulesRefusesAKeyItDoesNotKnow(t *testing.T) {
	srv, _ := rulesServer(t, rulesConfigFile, "test-token")
	w := do(t, srv, "PUT", "/api/config/alert-rules", fmt.Sprintf(`{"revision":%q,"rules":[{"name":"disk-full","comand":"x"}]}`, currentRevision(t, srv)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
}

func TestSavingRulesRefusesWhatWatchWouldNotLoad(t *testing.T) {
	srv, path := rulesServer(t, rulesConfigFile, "test-token")
	for _, rule := range []string{
		`{"name":"disk-full","metric":"temperature"}`,
		`{"name":"disk-full","threshold":0}`,
		// The rules check the alerts package registers still runs on the
		// result: a container rule has to watch something.
		`{"name":"c","metric":"container","action":"notify"}`,
	} {
		w := do(t, srv, "PUT", "/api/config/alert-rules", fmt.Sprintf(`{"revision":%q,"rules":[%s]}`, currentRevision(t, srv), rule))
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "alerts.rules") {
			t.Errorf("%s: got %d %s", rule, w.Code, w.Body)
		}
	}
	if data, _ := os.ReadFile(path); string(data) != rulesConfigFile {
		t.Fatalf("the file changed:\n%s", data)
	}
}

func TestSavingRulesRefusesAStaleRevision(t *testing.T) {
	srv, path := rulesServer(t, rulesConfigFile, "test-token")
	rev := currentRevision(t, srv)
	if err := os.WriteFile(path, []byte(rulesConfigFile+"# edited\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w := do(t, srv, "PUT", "/api/config/alert-rules", fmt.Sprintf(`{"revision":%q,"rules":[{"name":"disk-full","threshold":70}]}`, rev))
	if w.Code != http.StatusConflict {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
}

func TestSavingRulesIsAbsentWithoutAToken(t *testing.T) {
	srv, _ := rulesServer(t, rulesConfigFile, "")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest("PUT", "/api/config/alert-rules", strings.NewReader(`{"rules":[]}`)))
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected the route not to exist, got %d", w.Code)
	}
}

// Rules in the legacy file are shown, locked, with where they live. Saving a
// rule into the config file would stop watch reading that file, so it is
// refused until they are moved.
func TestLegacyRulesAreShownReadOnly(t *testing.T) {
	const plain = "servers:\n  - name: local\n    host: 127.0.0.1\n    local: true\n"
	srv, path := rulesServer(t, plain, "test-token")
	legacy := filepath.Join(os.Getenv("HOME"), ".homebutler", "alerts.yaml")
	if err := os.MkdirAll(filepath.Dir(legacy), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte("rules:\n  - name: old\n    metric: cpu\n    threshold: 90\n    action: notify\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	rules := getRules(t, srv)
	if rules.Source != "legacy" || rules.Path != legacy || rules.Editable || len(rules.Rules) != 1 || !rules.Rules[0].Locked {
		t.Fatalf("rules: %+v", rules)
	}
	w := do(t, srv, "PUT", "/api/config/alert-rules", fmt.Sprintf(`{"revision":%q,"rules":[{"name":"new","metric":"cpu","threshold":90,"action":"notify"}]}`, currentRevision(t, srv)))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), legacy) {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
	if data, _ := os.ReadFile(path); string(data) != plain {
		t.Fatalf("the config file changed:\n%s", data)
	}
}

func TestSavingIgnoreAndSustainThroughTheAlertsRoute(t *testing.T) {
	srv, _ := rulesServer(t, rulesConfigFile, "test-token")
	w := do(t, srv, "PUT", "/api/config/alerts", fmt.Sprintf(`{"revision":%q,"ignore":["nightly"],"sustain":"2m"}`, currentRevision(t, srv)))
	if w.Code != http.StatusOK {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
	var body map[string]any
	if err := json.Unmarshal(do(t, srv, "GET", "/api/config", "").Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	alerts := body["alerts"].(map[string]any)
	if fmt.Sprint(alerts["ignore"]) != "[nightly]" || alerts["sustain"] != "2m" {
		t.Fatalf("alerts: %v", alerts)
	}
	bad := do(t, srv, "PUT", "/api/config/alerts", fmt.Sprintf(`{"revision":%q,"sustain":"a while"}`, currentRevision(t, srv)))
	if bad.Code != http.StatusBadRequest || !strings.Contains(bad.Body.String(), "alerts.sustain") {
		t.Fatalf("got %d: %s", bad.Code, bad.Body)
	}
}

func TestDemoRulesSaveRefusesTheExecRule(t *testing.T) {
	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	srv := New(cfg, "127.0.0.1", 8080, true)
	srv.SetToken("test-token")
	w := do(t, srv, "PUT", "/api/config/alert-rules", fmt.Sprintf(`{"revision":%q,"rules":[{"name":"prune-on-full","threshold":90}]}`, demoRevision))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
	ok := do(t, srv, "PUT", "/api/config/alert-rules", fmt.Sprintf(`{"revision":%q,"rules":[{"name":"disk-full","threshold":90}]}`, demoRevision))
	if ok.Code != http.StatusOK {
		t.Fatalf("got %d: %s", ok.Code, ok.Body)
	}
}

// With a token configured, every /api/ path needs it, GET /api/config
// included: the rules, and anything else in the config, are not served to a
// request that does not carry it.
func TestRulesAreNotServedWithoutTheToken(t *testing.T) {
	srv, _ := rulesServer(t, rulesConfigFile, "test-token")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/config", nil))
	if w.Code != http.StatusUnauthorized || strings.Contains(w.Body.String(), "disk-full") {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
}
