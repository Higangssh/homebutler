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

const chatConfigFile = `servers:
  - name: local
    host: 127.0.0.1
    local: true
notify:
  telegram:
    bot_token: "123:abc"
    chat_id: "42"
chat:
  enabled: true
  allowed_users: [111]
  max_risk: write
  model:
    provider: anthropic
    model: claude-haiku-4-5
    api_key: sk-ant-secret
`

func chatServer(t *testing.T, token string) (*Server, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(chatConfigFile), 0o600); err != nil {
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

func getChat(t *testing.T, srv *Server) (chatSettings, string) {
	t.Helper()
	raw := do(t, srv, "GET", "/api/config", "").Body.String()
	var body struct {
		Chat chatSettings `json:"chat"`
	}
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatal(err)
	}
	return body.Chat, raw
}

func putChat(t *testing.T, srv *Server, fields string) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, srv, "PUT", "/api/config/chat", fmt.Sprintf(`{"revision":%q,%s}`, currentRevision(t, srv), fields))
}

func TestChatIsServedWithoutItsKey(t *testing.T) {
	srv, _ := chatServer(t, "test-token")
	chat, raw := getChat(t, srv)
	if strings.Contains(raw, "sk-ant-secret") {
		t.Fatalf("the api_key was served: %s", raw)
	}
	if !chat.Enabled || chat.MaxRisk != "write" || chat.MaxRiskEditable || chat.Model == nil || !chat.Model.APIKeySet || chat.Model.IsLocal {
		t.Fatalf("chat: %+v %+v", chat, chat.Model)
	}
}

func TestSavingChatNeverTouchesMaxRisk(t *testing.T) {
	for _, fields := range []string{`"max_risk":"destructive"`, `"max_risk":"write"`, `"max_risk":null`, `"enabled":true,"max_risk":"read"`} {
		srv, path := chatServer(t, "test-token")
		w := putChat(t, srv, fields)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "chat.max_risk") {
			t.Errorf("%s: got %d %s", fields, w.Code, w.Body)
		}
		if data, _ := os.ReadFile(path); string(data) != chatConfigFile {
			t.Errorf("%s: the file changed", fields)
		}
	}
}

func TestSavingChatKeepsTheKeyItWasNotSent(t *testing.T) {
	srv, path := chatServer(t, "test-token")
	w := putChat(t, srv, `"confirm":true,"allowed_users":[111,222],"model":{"model":"claude-sonnet-4-5","local":null},"digest":{"at":"08:00"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
	var resp saveResponse
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if strings.Join(resp.RestartNeeded, ",") != "watch,chat" {
		t.Fatalf("restart_needed: %v", resp.RestartNeeded)
	}
	if len(resp.Notices) != 1 || !strings.Contains(resp.Notices[0], "222") {
		t.Fatalf("notices: %v", resp.Notices)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "api_key: sk-ant-secret") || !strings.Contains(string(data), "max_risk: write") {
		t.Fatalf("the key or max_risk moved:\n%s", data)
	}
	chat, _ := getChat(t, srv)
	if len(chat.AllowedUsers) != 2 || chat.Model.Model != "claude-sonnet-4-5" || chat.Digest == nil || chat.Digest.At != "08:00" {
		t.Fatalf("after the save: %+v", chat)
	}
}

func TestSavingChatSetsAndClearsTheKey(t *testing.T) {
	srv, path := chatServer(t, "test-token")
	if w := putChat(t, srv, `"model":{"api_key":{"value":"sk-ant-new"}}`); w.Code != http.StatusOK {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "api_key: sk-ant-new") {
		t.Fatalf("the key was not set:\n%s", data)
	}
	// An empty value is not a way to clear: the form's untouched box.
	if w := putChat(t, srv, `"confirm":true,"model":{"provider":"openai-compatible","base_url":"http://127.0.0.1:11434/v1","api_key":{"clear":true}}`); w.Code != http.StatusOK {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
	if chat, _ := getChat(t, srv); chat.Model.APIKeySet || !chat.Model.IsLocal {
		t.Fatalf("after clearing: %+v", chat.Model)
	}
}

func TestSavingChatWillNotSendTheKeySomewhereNew(t *testing.T) {
	srv, path := chatServer(t, "test-token")
	// Confirmed, the move is still refused: confirm says where the
	// conversations go, not that the saved key may follow them.
	w := putChat(t, srv, `"confirm":true,"model":{"provider":"openai-compatible","base_url":"https://llm.example.net/v1"}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "api_key") {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
	if data, _ := os.ReadFile(path); string(data) != chatConfigFile {
		t.Fatalf("the file changed:\n%s", data)
	}
}

func TestSavingChatRefusesWhatValidateWould(t *testing.T) {
	srv, path := chatServer(t, "test-token")
	for _, fields := range []string{
		`"allowed_users":[-1001234]`,
		`"allowed_users":[]`,
		`"model":{"provider":"gemini"}`,
		`"digest":{"at":"25:00"}`,
		`"audit_log":"~/.bashrc"`,
		`"model":{"local":"yes"}`,
		`"model":{"temperature":1}`,
	} {
		w := putChat(t, srv, fields)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: got %d %s", fields, w.Code, w.Body)
		}
	}
	if data, _ := os.ReadFile(path); string(data) != chatConfigFile {
		t.Fatalf("the file changed:\n%s", data)
	}
}

// Each of these sends something somewhere new or lets someone in. Without
// confirm the file is left alone; with confirm the answer says what it did;
// and the string "true" is what a form sends by accident.
func TestChatChangesThatMoveDataNeedConfirm(t *testing.T) {
	for name, fields := range map[string]string{
		"user added": `"allowed_users":[111,222]`,
		"base_url":   `"model":{"base_url":"https://proxy.example.net/v1","api_key":{"value":"sk-ant-proxy"}}`,
		"provider":   `"model":{"provider":"openai","api_key":{"value":"sk-openai"}}`,
		"local on":   `"model":{"local":true}`,
		"local off":  `"model":{"local":false}`,
	} {
		srv, path := chatServer(t, "test-token")
		if name == "local off" {
			// From local to hosted needs a model that is local first.
			if w := putChat(t, srv, `"confirm":true,"model":{"local":true}`); w.Code != http.StatusOK {
				t.Fatalf("setup: %d %s", w.Code, w.Body)
			}
		}
		before, _ := os.ReadFile(path)
		w := putChat(t, srv, fields)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "confirm=true") {
			t.Errorf("%s without confirm: got %d %s", name, w.Code, w.Body)
		}
		if w := putChat(t, srv, `"confirm":"true",`+fields); w.Code != http.StatusBadRequest {
			t.Errorf("%s with confirm as a string: got %d", name, w.Code)
		}
		if after, _ := os.ReadFile(path); string(after) != string(before) {
			t.Errorf("%s: the file changed without confirm", name)
		}
		w = putChat(t, srv, `"confirm":true,`+fields)
		var resp saveResponse
		_ = json.Unmarshal(w.Body.Bytes(), &resp)
		if w.Code != http.StatusOK || len(resp.Notices) == 0 {
			t.Errorf("%s with confirm: got %d %s", name, w.Code, w.Body)
		}
	}
}

func TestChatChangesThatTakeAwayNeedNoConfirm(t *testing.T) {
	srv, _ := chatServer(t, "test-token")
	for _, fields := range []string{`"allowed_users":[111]`, `"enabled":false`, `"model":{"model":"claude-sonnet-4-5"}`, `"model":{"remove":true}`} {
		if w := putChat(t, srv, fields); w.Code != http.StatusOK {
			t.Errorf("%s: got %d %s", fields, w.Code, w.Body)
		}
	}
}

// The check reads the file, not serve's copy of it: a user someone added in
// an editor is not "new" to a page built from that file.
func TestChatConfirmIsJudgedAgainstTheFileOnDisk(t *testing.T) {
	srv, path := chatServer(t, "test-token")
	edited := strings.Replace(chatConfigFile, "allowed_users: [111]", "allowed_users: [111, 222]", 1)
	if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	if w := putChat(t, srv, `"allowed_users":[111,222],"enabled":true`); w.Code != http.StatusOK {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
}

// A field this endpoint does not take is refused even beside one it does:
// dropped, "maxrisk" would be answered "saved".
func TestSavingChatRefusesAnUnknownKeyBesideAKnownOne(t *testing.T) {
	srv, path := chatServer(t, "test-token")
	w := putChat(t, srv, `"enabled":false,"maxrisk":"destructive"`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
	if data, _ := os.ReadFile(path); string(data) != chatConfigFile {
		t.Fatalf("the file changed:\n%s", data)
	}
}

func TestChatAuditLogStaysInsideHomebutlersDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	srv, path := chatServer(t, "test-token")
	for _, bad := range []string{
		"~/.bashrc",
		"~/audit.jsonl",
		"/tmp/audit.jsonl",
		"~/.homebutler/../.ssh/audit.jsonl",
		"~/.homebutler/chat/audit.log",
		home + "/.homebutler",
		"audit.jsonl",
	} {
		w := putChat(t, srv, fmt.Sprintf(`"audit_log":%q`, bad))
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "chat.audit_log") {
			t.Errorf("%s: got %d %s", bad, w.Code, w.Body)
		}
	}
	if data, _ := os.ReadFile(path); string(data) != chatConfigFile {
		t.Fatalf("the file changed:\n%s", data)
	}
	for _, good := range []string{"~/.homebutler/chat/web.jsonl", home + "/.homebutler/audit.jsonl"} {
		if w := putChat(t, srv, fmt.Sprintf(`"audit_log":%q`, good)); w.Code != http.StatusOK {
			t.Errorf("%s: got %d %s", good, w.Code, w.Body)
		}
	}
}

// With a token set, every /api/ route answers 401 without it, the settings
// read included, so none of allowed_users, base_url or the audit log path
// reaches a caller who does not have it.
func TestChatSettingsAreNotReadWithoutTheToken(t *testing.T) {
	srv, _ := chatServer(t, "test-token")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/config", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("got %d", w.Code)
	}
	for _, leak := range []string{"allowed_users", "111", "base_url", "audit"} {
		if strings.Contains(w.Body.String(), leak) {
			t.Errorf("the 401 carried %q: %s", leak, w.Body)
		}
	}
}

func TestSavingChatRefusesAStaleRevision(t *testing.T) {
	srv, path := chatServer(t, "test-token")
	rev := currentRevision(t, srv)
	if err := os.WriteFile(path, []byte(chatConfigFile+"# edited\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w := do(t, srv, "PUT", "/api/config/chat", fmt.Sprintf(`{"revision":%q,"enabled":false}`, rev))
	if w.Code != http.StatusConflict {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
}

func TestSavingChatIsAbsentWithoutAToken(t *testing.T) {
	srv, _ := chatServer(t, "")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest("PUT", "/api/config/chat", strings.NewReader(`{"enabled":false}`)))
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected the route not to exist, got %d", w.Code)
	}
}

func TestDemoChatSaveRefusesMaxRisk(t *testing.T) {
	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	srv := New(cfg, "127.0.0.1", 8080, true)
	srv.SetToken("test-token")
	if w := do(t, srv, "PUT", "/api/config/chat", fmt.Sprintf(`{"revision":%q,"max_risk":"write"}`, demoRevision)); w.Code != http.StatusBadRequest {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
	if w := do(t, srv, "PUT", "/api/config/chat", fmt.Sprintf(`{"revision":%q,"enabled":false}`, demoRevision)); w.Code != http.StatusOK {
		t.Fatalf("got %d: %s", w.Code, w.Body)
	}
	if w := do(t, srv, "PUT", "/api/config/chat", fmt.Sprintf(`{"revision":%q,"allowed_users":[123456789,5]}`, demoRevision)); w.Code != http.StatusBadRequest {
		t.Fatalf("a new user without confirm: got %d: %s", w.Code, w.Body)
	}
}

// A first model block decides where conversations go as much as changing one.
func TestCreatingAChatModelNeedsConfirm(t *testing.T) {
	srv, path := chatServer(t, "test-token")
	if w := putChat(t, srv, `"model":{"remove":true}`); w.Code != http.StatusOK {
		t.Fatalf("setup: %d %s", w.Code, w.Body)
	}
	before, _ := os.ReadFile(path)
	fields := `"model":{"provider":"openai-compatible","model":"llama3.1:8b","base_url":"http://127.0.0.1:11434/v1"}`
	if w := putChat(t, srv, fields); w.Code != http.StatusBadRequest {
		t.Fatalf("without confirm: got %d %s", w.Code, w.Body)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatal("the file changed without confirm")
	}
	if w := putChat(t, srv, `"confirm":true,`+fields); w.Code != http.StatusOK {
		t.Fatalf("with confirm: got %d %s", w.Code, w.Body)
	}
}

// A Telegram ID above 2^53 is rounded by any browser that reads it as a JSON
// number, so the list also goes out as strings, digit for digit.
func TestChatSendsAllowedUsersAsText(t *testing.T) {
	_, path := chatServer(t, "")
	edited := strings.Replace(chatConfigFile, "allowed_users: [111]", "allowed_users: [111, 9007199254740993]", 1)
	if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	_, raw := getChat(t, New(cfg, "127.0.0.1", 8080))
	if !strings.Contains(raw, `"allowed_users_text":["111","9007199254740993"]`) {
		t.Fatalf("allowed_users_text missing or not exact in %s", raw)
	}
}
