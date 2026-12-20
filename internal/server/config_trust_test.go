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
)

// confirmReasonsOf is the confirm_reasons of a refusal that needs confirm.
func confirmReasonsOf(t *testing.T, w *httptest.ResponseRecorder) []string {
	t.Helper()
	var body struct {
		Reasons []string `json:"confirm_reasons"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return body.Reasons
}

// One confirm covers what its reasons name and nothing else: a pin and a CA
// file saved together are two reasons, and taking the pin away later, so the
// CA file that was only standing by starts deciding, is asked about again.
func TestProxmoxTrustGivesAReasonForEachChange(t *testing.T) {
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	fp := strings.Repeat("ab:", 31) + "ab"
	srv, _ := miscServer(t, "test-token")

	both := fmt.Sprintf(`"endpoints":[{"name":"pve","fingerprint":%q,"ca_file":%q}]`, fp, ca)
	w := miscPut(t, srv, "/api/config/proxmox", both)
	reasons := confirmReasonsOf(t, w)
	if w.Code != http.StatusBadRequest || len(reasons) != 2 ||
		!strings.Contains(reasons[0], "new fingerprint") || !strings.Contains(reasons[1], "new ca_file") {
		t.Fatalf("pin and CA together: %d %v", w.Code, reasons)
	}
	if w := miscPut(t, srv, "/api/config/proxmox", `"confirm":true,`+both); w.Code != http.StatusOK {
		t.Fatalf("with confirm: %d %s", w.Code, w.Body)
	}

	w = miscPut(t, srv, "/api/config/proxmox", `"endpoints":[{"name":"pve","fingerprint":""}]`)
	reasons = confirmReasonsOf(t, w)
	if w.Code != http.StatusBadRequest || len(reasons) != 1 || !strings.Contains(reasons[0], "without the pin, the ca_file "+ca+" decides") {
		t.Fatalf("removing the pin in front of a CA file: %d %v", w.Code, reasons)
	}

	// Removing the CA file as well leaves the system's CAs, which needs none.
	if w := miscPut(t, srv, "/api/config/proxmox", `"endpoints":[{"name":"pve","fingerprint":"","ca_file":""}]`); w.Code != http.StatusOK {
		t.Fatalf("back to the system's CAs: %d %s", w.Code, w.Body)
	}
}

// Removing a CA file in front of insecure leaves nothing checked.
func TestProxmoxRemovingACAFileInFrontOfInsecureNeedsConfirm(t *testing.T) {
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv, _ := miscServer(t, "test-token")
	if w := miscPut(t, srv, "/api/config/proxmox", fmt.Sprintf(`"confirm":true,"endpoints":[{"name":"pve","ca_file":%q,"insecure":true}]`, ca)); w.Code != http.StatusOK {
		t.Fatalf("setup: %d %s", w.Code, w.Body)
	}
	w := miscPut(t, srv, "/api/config/proxmox", `"endpoints":[{"name":"pve","ca_file":""}]`)
	reasons := confirmReasonsOf(t, w)
	if len(reasons) != 1 || !strings.Contains(reasons[0], "removing the ca_file leaves the certificate unchecked") {
		t.Fatalf("got %d %v", w.Code, reasons)
	}
}

func TestProxmoxTrustNamesEveryEndpoint(t *testing.T) {
	srv, path := miscServer(t, "test-token")
	two := strings.Replace(miscConfigFile, "    token: secret\n", "    token: secret\n  - name: pve2\n    host: 192.168.1.101\n    token_id: root@pam!homebutler\n    token: secret2\n", 1)
	if err := os.WriteFile(path, []byte(two), 0o600); err != nil {
		t.Fatal(err)
	}
	fp := strings.Repeat("ab:", 31) + "ab"
	w := miscPut(t, srv, "/api/config/proxmox", fmt.Sprintf(`"endpoints":[{"name":"pve","fingerprint":%q},{"name":"pve2","insecure":true}]`, fp))
	reasons := confirmReasonsOf(t, w)
	if len(reasons) != 2 || !strings.HasPrefix(reasons[0], "pve: ") || !strings.HasPrefix(reasons[1], "pve2: ") {
		t.Fatalf("got %d %v", w.Code, reasons)
	}
}

// A trailing slash names the same folder, so it is not a move to confirm.
func TestTheSameBackupFolderWithASlashIsNotAMove(t *testing.T) {
	srv, path := miscServer(t, "test-token")
	dir := homebutlerDir(t)
	withRetention := miscConfigFile + "backup:\n  dir: " + dir + "\n  retention:\n    max_archives: 3\n"
	if err := os.WriteFile(path, []byte(withRetention), 0o600); err != nil {
		t.Fatal(err)
	}
	if w := miscPut(t, srv, "/api/config/backup", fmt.Sprintf(`"dir":%q`, dir+"/")); w.Code != http.StatusOK {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
}

// Somebody else's archives in the new folder are refused before the move is
// asked about: confirming the move could not make retention safe there.
func TestForeignArchivesAreRefusedBeforeTheMoveIsConfirmed(t *testing.T) {
	srv, path := miscServer(t, "test-token")
	withRetention := miscConfigFile + "backup:\n  retention:\n    max_archives: 3\n"
	if err := os.WriteFile(path, []byte(withRetention), 0o600); err != nil {
		t.Fatal(err)
	}
	// Not the default folder, so this is a move.
	dir := filepath.Join(homebutlerDir(t), "elsewhere")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "photos.tar.gz"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	w := miscPut(t, srv, "/api/config/backup", fmt.Sprintf(`"dir":%q`, dir))
	if w.Code != http.StatusBadRequest || strings.Contains(w.Body.String(), "confirm=true") || !strings.Contains(w.Body.String(), "photos.tar.gz") {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
}

// homebutlerDir is a folder a dashboard may point backups at: inside
// ~/.homebutler, with HOME a temporary directory. The system's temporary
// directory itself is refused as a directory the system owns.
func homebutlerDir(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".homebutler", "backups")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}
