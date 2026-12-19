package config

import (
	"strings"
	"testing"
)

const chatFile = `notify:
  telegram:
    bot_token: "123:abc"
    chat_id: "42"
chat:
  enabled: true
  allowed_users: [111, 222]   # me and my partner
  max_risk: write
  model:
    provider: openai
    model: gpt-4o-mini
    api_key: sk-old
  # morning summary
  digest:
    at: "08:00"
experimental:
  something: true
`

func chatStr(v string) *string    { return &v }
func chatIDs(v ...int64) *[]int64 { return &v }

func TestChatSaveKeepsCommentsUnknownKeysAndMaxRisk(t *testing.T) {
	path := writeSaveFixture(t, chatFile)
	saveOne(t, path, Patch{Chat: &ChatPatch{
		AllowedUsers: chatIDs(111, 333),
		Model:        &ChatModelPatch{Model: chatStr("gpt-4.1-mini")},
		Digest:       &ChatDigestPatch{At: chatStr("07:30")},
	}})
	got := readFile(t, path)
	want := strings.NewReplacer(
		"  allowed_users: [111, 222]   # me and my partner\n", "  allowed_users: [111, 333]   # me and my partner\n",
		"    model: gpt-4o-mini\n", "    model: gpt-4.1-mini\n",
		`    at: "08:00"`, `    at: "07:30"`,
	).Replace(chatFile)
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Chat.MaxRisk != "write" || cfg.Chat.Model.APIKey != "sk-old" || len(cfg.Chat.AllowedUsers) != 2 || cfg.Chat.AllowedUsers[1] != 333 {
		t.Fatalf("read back %+v %+v", cfg.Chat, cfg.Chat.Model)
	}
}

func TestChatSaveSetsAndClearsTheKey(t *testing.T) {
	path := writeSaveFixture(t, chatFile)
	saveOne(t, path, Patch{Chat: &ChatPatch{Model: &ChatModelPatch{APIKey: SetSecret("sk-new")}}})
	if got := readFile(t, path); !strings.Contains(got, "    api_key: sk-new\n") {
		t.Fatalf("got:\n%s", got)
	}
	saveOne(t, path, Patch{Chat: &ChatPatch{Model: &ChatModelPatch{
		Provider: chatStr("openai-compatible"), BaseURL: chatStr("http://127.0.0.1:11434/v1"), APIKey: ClearSecret(),
	}}})
	got := readFile(t, path)
	if strings.Contains(got, "api_key") {
		t.Fatalf("the key was not removed:\n%s", got)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if m := cfg.Chat.Model; m.Provider != "openai-compatible" || m.BaseURL != "http://127.0.0.1:11434/v1" || !m.IsLocal() {
		t.Fatalf("read back %+v", m)
	}
}

// The key goes wherever provider and base_url point. Moving either without
// sending the key again would hand a working key to a new address.
func TestChatSaveWillNotCarryTheKeyToANewAddress(t *testing.T) {
	for name, m := range map[string]*ChatModelPatch{
		"base_url": {BaseURL: chatStr("https://llm.example.net/v1")},
		"provider": {Provider: chatStr("anthropic")},
	} {
		path := writeSaveFixture(t, chatFile)
		err := chatSaveErr(t, path, Patch{Chat: &ChatPatch{Model: m}})
		if err == nil || !strings.Contains(err.Error(), "api_key") {
			t.Errorf("%s: got %v", name, err)
		}
		if readFile(t, path) != chatFile {
			t.Errorf("%s: the file changed", name)
		}
	}
	// Sending the key with the move is the person saying it belongs there.
	path := writeSaveFixture(t, chatFile)
	saveOne(t, path, Patch{Chat: &ChatPatch{Model: &ChatModelPatch{BaseURL: chatStr("https://llm.example.net/v1"), APIKey: SetSecret("sk-proxy")}}})
}

func TestChatSaveWritesLocalAndTakesItAway(t *testing.T) {
	path := writeSaveFixture(t, chatFile)
	no := false
	saveOne(t, path, Patch{Chat: &ChatPatch{Model: &ChatModelPatch{LocalSet: true, Local: &no}}})
	if got := readFile(t, path); !strings.Contains(got, "    local: false\n") {
		t.Fatalf("got:\n%s", got)
	}
	saveOne(t, path, Patch{Chat: &ChatPatch{Model: &ChatModelPatch{LocalSet: true}}})
	if got := readFile(t, path); strings.Contains(got, "local:") {
		t.Fatalf("local was not removed:\n%s", got)
	}
}

func TestChatSaveWritesTheSectionWhenThereIsNone(t *testing.T) {
	path := writeSaveFixture(t, handWritten)
	saveOne(t, path, Patch{Chat: &ChatPatch{AllowedUsers: chatIDs(5), Digest: &ChatDigestPatch{At: chatStr("21:00")}}})
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Chat.AllowedUsers) != 1 || cfg.Chat.AllowedUsers[0] != 5 || cfg.Chat.Digest == nil || cfg.Chat.Digest.At != "21:00" {
		t.Fatalf("read back %+v from:\n%s", cfg.Chat, readFile(t, path))
	}
}

func TestChatPatchRefusesWhatValidateWould(t *testing.T) {
	for _, tc := range []struct {
		patch ChatPatch
		field string
	}{
		{ChatPatch{AllowedUsers: chatIDs(1, -100123)}, "chat.allowed_users[1]"},
		{ChatPatch{Model: &ChatModelPatch{Provider: chatStr("gemini")}}, "chat.model.provider"},
		{ChatPatch{Model: &ChatModelPatch{Model: chatStr(" ")}}, "chat.model.model"},
		{ChatPatch{Model: &ChatModelPatch{BaseURL: chatStr("ftp://x"), APIKey: SetSecret("k")}}, "chat.model.base_url"},
		{ChatPatch{Digest: &ChatDigestPatch{At: chatStr("8am")}}, "chat.digest.at"},
		{ChatPatch{AuditLog: chatStr("~/.bashrc")}, "chat.audit_log"},
		{ChatPatch{AuditLog: chatStr("audit.jsonl")}, "chat.audit_log"},
		// validate's own rules still run on the result: enabled with
		// nobody allowed is refused there.
		{ChatPatch{AllowedUsers: chatIDs()}, "chat.allowed_users"},
		// And so is a key sent in the clear to an address that is not
		// local.
		{ChatPatch{Model: &ChatModelPatch{BaseURL: chatStr("http://llm.example.net/v1"), APIKey: SetSecret("k")}}, "chat.model.base_url"},
	} {
		path := writeSaveFixture(t, chatFile)
		err := chatSaveErr(t, path, Patch{Chat: &tc.patch})
		if err == nil || !strings.Contains(err.Error(), tc.field) {
			t.Errorf("%+v: got %v, want a refusal naming %s", tc.patch, err, tc.field)
		}
		if readFile(t, path) != chatFile {
			t.Errorf("%+v: the file changed", tc.patch)
		}
	}
}

func chatSaveErr(t *testing.T, path string, patch Patch) error {
	t.Helper()
	rev, err := ReadRevision(path)
	if err != nil {
		t.Fatal(err)
	}
	return Save(path, rev, patch)
}
