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

const miscConfigFile = `servers:
  - name: local
    host: 127.0.0.1
    local: true
proxmox:
  - name: pve
    host: 192.168.1.100
    token_id: root@pam!homebutler
    token: secret
`

func miscServer(t *testing.T, token string) (*Server, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(miscConfigFile), 0o600); err != nil {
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

func miscBody(t *testing.T, srv *Server) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(do(t, srv, "GET", "/api/config", "").Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body
}

func miscPut(t *testing.T, srv *Server, route, fields string) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, srv, "PUT", route, fmt.Sprintf(`{"revision":%q,%s}`, currentRevision(t, srv), fields))
}

func TestSavingBackupAndDoctorSettings(t *testing.T) {
	srv, _ := miscServer(t, "test-token")
	dir, err := os.MkdirTemp("/tmp", "homebutler-backup-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if w := miscPut(t, srv, "/api/config/backup", fmt.Sprintf(`"dir":%q,"retention":{"max_archives":7,"max_bytes":"5GB"}`, dir)); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "confirm=true") {
		t.Fatalf("moving the folder with retention on, unconfirmed: got %d: %s", w.Code, w.Body)
	}
	if w := miscPut(t, srv, "/api/config/backup", fmt.Sprintf(`"confirm":true,"dir":%q,"retention":{"max_archives":7,"max_bytes":"5GB"}`, dir)); w.Code != http.StatusOK {
		t.Fatalf("backup: got %d: %s", w.Code, w.Body)
	}
	if w := miscPut(t, srv, "/api/config/doctor", `"image_updates":{"enabled":false,"cache_ttl":"1h"},"certificates":["home.example.com","nas.lan:8443"]`); w.Code != http.StatusOK {
		t.Fatalf("doctor: got %d: %s", w.Code, w.Body)
	}

	body := miscBody(t, srv)
	backup := body["backup"].(map[string]any)
	if backup["dir"] != dir || backup["path"] != dir || backup["retention"].(map[string]any)["max_bytes"] != "5GB" {
		t.Fatalf("backup: %v", backup)
	}
	doctor := body["doctor"].(map[string]any)
	img := doctor["image_updates"].(map[string]any)
	if img["enabled"] != false || img["cache_ttl"] != "1h" || img["cache_ttl_effective"] != "1h" || len(doctor["certificates"].([]any)) != 2 {
		t.Fatalf("doctor: %v", doctor)
	}
}

// A running watch that looks after the backups looks in the folder it started
// with. Saved without a word, the move is an overdue backup a day later.
func TestMovingABackupFolderThatIsWatchedNeedsARestart(t *testing.T) {
	for _, tt := range []struct {
		alert, fields string
		want          bool
	}{
		{"backup:\n  alert_after: 26h\n", `"dir":"/srv/b"`, true},
		{"backup:\n  alert_after: 26h\n", `"retention":{"max_archives":3}`, false},
		{"", `"dir":"/srv/b"`, false},
	} {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte("web:\n  token: test-token\n"+tt.alert), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := config.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		srv := New(cfg, "127.0.0.1", 8080)
		srv.SetToken("test-token")
		w := miscPut(t, srv, "/api/config/backup", tt.fields)
		if got := strings.Contains(w.Body.String(), `"restart_needed":["watch"]`); w.Code != http.StatusOK || got != tt.want {
			t.Errorf("%q, %s: got %d: %s", tt.alert, tt.fields, w.Code, w.Body)
		}
		if data, _ := os.ReadFile(path); !strings.Contains(string(data), strings.TrimSpace(strings.TrimPrefix(tt.alert, "backup:\n"))) {
			t.Errorf("the save lost the key:\n%s", data)
		}
	}
}

func TestSavingBackupAndDoctorRefusesWhatValidateWould(t *testing.T) {
	srv, path := miscServer(t, "test-token")
	for route, fields := range map[string]string{
		"/api/config/backup":  `"retention":{"max_bytes":"InfGB"}`,
		"/api/config/doctor":  `"certificates":["https://x.example.com/"]`,
		"/api/config/proxmox": `"endpoints":[{"name":"pve","timeout":"soon"}]`,
	} {
		w := miscPut(t, srv, route, fields)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s %s: got %d %s", route, fields, w.Code, w.Body)
		}
	}
	if data, _ := os.ReadFile(path); string(data) != miscConfigFile {
		t.Fatalf("the file changed:\n%s", data)
	}
}

// insecure: true, or a new pin or CA, changes which machine the token is
// handed to. Each needs confirm=true, like a guest shutdown.
func TestProxmoxTrustChangesNeedConfirm(t *testing.T) {
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	fp := strings.Repeat("ab:", 31) + "ab"
	for _, endpoint := range []string{
		`{"name":"pve","insecure":true}`,
		fmt.Sprintf(`{"name":"pve","fingerprint":%q}`, fp),
		fmt.Sprintf(`{"name":"pve","ca_file":%q}`, ca),
	} {
		srv, path := miscServer(t, "test-token")
		w := miscPut(t, srv, "/api/config/proxmox", `"endpoints":[`+endpoint+`]`)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "confirm=true") {
			t.Errorf("%s without confirm: got %d %s", endpoint, w.Code, w.Body)
		}
		// The string "true" is what a form sends by accident.
		if w := miscPut(t, srv, "/api/config/proxmox", `"confirm":"true","endpoints":[`+endpoint+`]`); w.Code != http.StatusBadRequest {
			t.Errorf("%s with confirm as a string: got %d", endpoint, w.Code)
		}
		if data, _ := os.ReadFile(path); string(data) != miscConfigFile {
			t.Errorf("%s: the file changed without confirm", endpoint)
		}

		w = miscPut(t, srv, "/api/config/proxmox", `"confirm":true,"endpoints":[`+endpoint+`]`)
		if w.Code != http.StatusOK {
			t.Fatalf("%s with confirm: got %d %s", endpoint, w.Code, w.Body)
		}
		var resp saveResponse
		_ = json.Unmarshal(w.Body.Bytes(), &resp)
		if len(resp.Notices) != 1 || !strings.HasPrefix(resp.Notices[0], "pve:") {
			t.Errorf("%s: notices %v", endpoint, resp.Notices)
		}
	}
}

func TestProxmoxLoweringTrustNeedsNoConfirm(t *testing.T) {
	srv, _ := miscServer(t, "test-token")
	if w := miscPut(t, srv, "/api/config/proxmox", `"confirm":true,"endpoints":[{"name":"pve","insecure":true}]`); w.Code != http.StatusOK {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
	if w := miscPut(t, srv, "/api/config/proxmox", `"endpoints":[{"name":"pve","insecure":false,"timeout":"20s"}]`); w.Code != http.StatusOK {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
	endpoint := miscBody(t, srv)["proxmox"].([]any)[0].(map[string]any)
	if endpoint["insecure"] != false || endpoint["timeout"] != "20s" {
		t.Fatalf("endpoint: %v", endpoint)
	}
	if _, ok := endpoint["token"]; ok {
		t.Fatal("the token was served")
	}
}

func TestSavingBackupAndDoctorRefusesAStaleRevision(t *testing.T) {
	srv, path := miscServer(t, "test-token")
	rev := currentRevision(t, srv)
	if err := os.WriteFile(path, []byte(miscConfigFile+"# edited\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{"/api/config/backup", "/api/config/doctor"} {
		w := do(t, srv, "PUT", route, fmt.Sprintf(`{"revision":%q,"dir":"/srv/b","certificates":["a.example.com"]}`, rev))
		if w.Code != http.StatusConflict {
			t.Errorf("%s: got %d: %s", route, w.Code, w.Body)
		}
	}
}

func TestSavingBackupAndDoctorIsAbsentWithoutAToken(t *testing.T) {
	srv, _ := miscServer(t, "")
	for _, route := range []string{"/api/config/backup", "/api/config/doctor"} {
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, httptest.NewRequest("PUT", route, strings.NewReader(`{}`)))
		if w.Code != http.StatusNotFound {
			t.Errorf("%s: expected the route not to exist, got %d", route, w.Code)
		}
	}
}

func TestDemoMiscSavesValidate(t *testing.T) {
	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	srv := New(cfg, "127.0.0.1", 8080, true)
	srv.SetToken("test-token")
	for route, fields := range map[string]string{
		"/api/config/backup":  `"retention":{"max_bytes":"lots"}`,
		"/api/config/doctor":  `"image_updates":{"cache_ttl":"30s"}`,
		"/api/config/proxmox": `"endpoints":[{"name":"pve","insecure":true}]`,
	} {
		w := do(t, srv, "PUT", route, fmt.Sprintf(`{"revision":%q,%s}`, demoRevision, fields))
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: got %d %s", route, w.Code, w.Body)
		}
	}
	if w := do(t, srv, "PUT", "/api/config/backup", fmt.Sprintf(`{"revision":%q,"retention":{"max_archives":3}}`, demoRevision)); w.Code != http.StatusOK {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
}

// The trust check reads the file on disk. serve's copy can be older than the
// file the page was built from, and judged against it a change already in the
// file looked new, and one undone in the file looked like nothing.
func TestProxmoxTrustIsJudgedAgainstTheFileOnDisk(t *testing.T) {
	srv, path := miscServer(t, "test-token")
	onDisk := strings.Replace(miscConfigFile, "    token: secret\n", "    token: secret\n    insecure: true\n", 1)
	if err := os.WriteFile(path, []byte(onDisk), 0o600); err != nil {
		t.Fatal(err)
	}
	// Already insecure on disk: nothing new is trusted.
	if w := miscPut(t, srv, "/api/config/proxmox", `"endpoints":[{"name":"pve","insecure":true,"timeout":"20s"}]`); w.Code != http.StatusOK {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}

	// And the reverse: serve's copy says insecure, the file does not.
	srv2, path2 := miscServer(t, "test-token")
	insecure := strings.Replace(miscConfigFile, "    token: secret\n", "    token: secret\n    insecure: true\n", 1)
	if err := os.WriteFile(path2, []byte(insecure), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path2)
	if err != nil {
		t.Fatal(err)
	}
	srv2.cfg.Store(cfg)
	if err := os.WriteFile(path2, []byte(miscConfigFile), 0o600); err != nil {
		t.Fatal(err)
	}
	if w := miscPut(t, srv2, "/api/config/proxmox", `"endpoints":[{"name":"pve","insecure":true}]`); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "confirm=true") {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
	_ = srv
}

func TestClearingThePinWhileInsecureNeedsConfirm(t *testing.T) {
	srv, path := miscServer(t, "test-token")
	fp := strings.Repeat("ab:", 31) + "ab"
	pinned := strings.Replace(miscConfigFile, "    token: secret\n", "    token: secret\n    insecure: true\n    fingerprint: "+fp+"\n", 1)
	if err := os.WriteFile(path, []byte(pinned), 0o600); err != nil {
		t.Fatal(err)
	}
	w := miscPut(t, srv, "/api/config/proxmox", `"endpoints":[{"name":"pve","fingerprint":""}]`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "unchecked") {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
	// Clearing both is lowering nothing: the system's CAs decide again.
	if w := miscPut(t, srv, "/api/config/proxmox", `"endpoints":[{"name":"pve","fingerprint":"","insecure":false}]`); w.Code != http.StatusOK {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
}

func TestMovingTheBackupFolderWithoutRetentionNeedsNoConfirm(t *testing.T) {
	srv, _ := miscServer(t, "test-token")
	if w := miscPut(t, srv, "/api/config/backup", `"dir":"/srv/homebutler-backups"`); w.Code != http.StatusOK {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
}

// A dashboard with a token answers nothing without it, the settings included.
func TestConfigIsNotServedWithoutTheToken(t *testing.T) {
	srv, path := miscServer(t, "test-token")
	withPaths := strings.Replace(miscConfigFile, "    token: secret\n", "    token: secret\n    ca_file: /etc/ssl/pve-root.pem\nbackup:\n  dir: /srv/secret-backups\n", 1)
	if err := os.WriteFile(path, []byte(withPaths), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	srv.cfg.Store(cfg)
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/config", nil))
	if w.Code != http.StatusUnauthorized || strings.Contains(w.Body.String(), "secret-backups") || strings.Contains(w.Body.String(), "pve-root") {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
}

// A folder refused outright says why, rather than asking for a confirm that
// would not help.
func TestARefusedBackupFolderIsRefusedBeforeConfirm(t *testing.T) {
	srv, path := miscServer(t, "test-token")
	withRetention := miscConfigFile + "backup:\n  retention:\n    max_archives: 3\n"
	if err := os.WriteFile(path, []byte(withRetention), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"/etc", "~/backups", "/"} {
		w := miscPut(t, srv, "/api/config/backup", fmt.Sprintf(`"dir":%q`, dir))
		if w.Code != http.StatusBadRequest || strings.Contains(w.Body.String(), "confirm") {
			t.Errorf("%s: got %d %s", dir, w.Code, w.Body)
		}
	}
}
