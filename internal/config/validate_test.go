package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// writeConfig writes content to a temp file and returns its path.
func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

// findingFor returns the first finding whose field or message matches substr.
func findingFor(r *ValidationResult, substr string) (Finding, bool) {
	for _, f := range r.Findings {
		if strings.Contains(f.Field, substr) || strings.Contains(f.Message, substr) {
			return f, true
		}
	}
	return Finding{}, false
}

func requireFinding(t *testing.T, r *ValidationResult, substr, severity string) Finding {
	t.Helper()
	f, ok := findingFor(r, substr)
	if !ok {
		t.Fatalf("expected a finding matching %q, got %+v", substr, r.Findings)
	}
	if f.Severity != severity {
		t.Errorf("finding %q: severity = %q, want %q", substr, f.Severity, severity)
	}
	return f
}

// isolateResolution points config resolution at an empty directory so tests
// never pick up the developer's real ~/.config/homebutler/config.yaml.
func isolateResolution(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOMEBUTLER_CONFIG", "")
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir) // os.UserHomeDir on Windows
	t.Chdir(dir)
}

func TestValidateValidConfig(t *testing.T) {
	path := writeConfig(t, `
servers:
  - name: local
    host: 127.0.0.1
    local: true
  - name: pve1
    host: 192.168.1.10
    user: root
    port: 22
wake:
  - name: desktop
    mac: "AA:BB:CC:DD:EE:FF"
alerts:
  cpu: 90
  memory: 85
  disk: 90
notify:
  telegram:
    bot_token: "token"
    chat_id: "123"
`)

	r := Validate(path)

	if !r.Valid {
		t.Errorf("expected valid config, got findings: %+v", r.Findings)
	}
	if r.Errors() != 0 {
		t.Errorf("expected 0 errors, got %d: %+v", r.Errors(), r.Findings)
	}
	if r.Warnings() != 0 {
		t.Errorf("expected 0 warnings, got %d: %+v", r.Warnings(), r.Findings)
	}
	if !r.Exists {
		t.Error("expected Exists=true")
	}
	if r.Source != string(SourceFlag) {
		t.Errorf("source = %q, want %q", r.Source, SourceFlag)
	}
}

// A path the user named explicitly must be an error when it is missing.
// Load() returns defaults in this case, so commands succeed against a config
// that was never read — the failure this command exists to surface.
func TestValidateMissingExplicitFileIsAnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nope.yaml")

	r := Validate(path)

	if r.Valid {
		t.Error("expected invalid result for a missing explicit path")
	}
	if r.Exists {
		t.Error("expected Exists=false")
	}
	requireFinding(t, r, "does not exist", SeverityError)

	// Load() must still tolerate it, so existing behavior is unchanged.
	if _, err := Load(path); err != nil {
		t.Errorf("Load should still fall back to defaults, got %v", err)
	}
}

func TestValidateNoConfigFound(t *testing.T) {
	isolateResolution(t)

	r := Validate("")

	if !r.Valid {
		t.Errorf("running on defaults is valid, got findings: %+v", r.Findings)
	}
	if r.Source != string(SourceNone) {
		t.Errorf("source = %q, want %q", r.Source, SourceNone)
	}
	requireFinding(t, r, "No config file found", SeverityWarning)
}

// The notifiy/notify typo: yaml.Unmarshal drops unknown keys without a word.
func TestValidateUnknownTopLevelKeySuggestsTheRealOne(t *testing.T) {
	path := writeConfig(t, `
notifiy:
  telegram:
    bot_token: "token"
    chat_id: "123"
`)

	r := Validate(path)

	f := requireFinding(t, r, "notifiy", SeverityWarning)
	if !strings.Contains(f.Hint, `"notify"`) {
		t.Errorf("expected a did-you-mean hint naming notify, got %q", f.Hint)
	}
	// An ignored key is not an error: the file still parses and runs.
	if !r.Valid {
		t.Error("unknown keys are warnings, not errors")
	}
}

func TestValidateUnknownNestedKey(t *testing.T) {
	path := writeConfig(t, `
servers:
  - name: pve1
    host: 192.168.1.10
    usr: root
`)

	r := Validate(path)

	f := requireFinding(t, r, "usr", SeverityWarning)
	if strings.Contains(f.Message, "config.ServerConfig") {
		t.Errorf("message should not leak Go type names: %q", f.Message)
	}
	if !strings.Contains(f.Message, "servers[] entry") {
		t.Errorf("message should locate the key in the config, got %q", f.Message)
	}
}

func TestValidateServerErrors(t *testing.T) {
	path := writeConfig(t, `
servers:
  - name: pve1
    port: 99999
    auth: publickey
  - name: pve1
    host: 192.168.1.11
  - host: 192.168.1.12
`)

	r := Validate(path)

	if r.Valid {
		t.Fatal("expected invalid config")
	}
	requireFinding(t, r, "servers[0].host", SeverityError)
	requireFinding(t, r, "servers[0].port", SeverityError)
	requireFinding(t, r, "servers[0].auth", SeverityError)
	requireFinding(t, r, "servers[1].name", SeverityError) // duplicate
	requireFinding(t, r, "servers[2].name", SeverityError) // missing
}

func TestValidateProxmoxErrors(t *testing.T) {
	path := writeConfig(t, `
proxmox:
  - name: pve
    port: 65536
    timeout: 0s
  - name: pve
    host: pve.example
    token_id: monitoring@pve!readonly
    token: inline-token
    token_file: /does/not/exist
`)

	r := Validate(path)
	if r.Valid {
		t.Fatal("expected invalid config")
	}
	for _, field := range []string{
		"proxmox[0].host", "proxmox[0].token_id", "proxmox[0].port", "proxmox[0].timeout",
		"proxmox[0]", "proxmox[1].name", "Both Proxmox token and token_file", "proxmox[1].token_file",
	} {
		requireFinding(t, r, field, SeverityError)
	}
}

func TestValidateProxmoxGuestErrors(t *testing.T) {
	path := writeConfig(t, `proxmox:
  - name: pve
    host: pve.example
    token: token
    token_id: monitor@pve!readonly
    guests:
      - node: pve1
        type: docker
        vmid: 0
`)
	r := Validate(path)
	if r.Valid {
		t.Fatal("invalid guest was accepted")
	}
	for _, finding := range r.Findings {
		if finding.Field == "proxmox[0].guests[0]" {
			return
		}
	}
	t.Fatalf("findings = %+v, want invalid guest finding", r.Findings)
}

func TestValidateProxmoxActionCredentialErrors(t *testing.T) {
	path := writeConfig(t, `
proxmox:
  - name: pve
    host: pve.example
    token_id: monitoring@pve!readonly
    token: read-token
    action_token_id: monitoring@pve!action
    action_token: inline-action
    action_token_file: /does/not/exist
  - name: pve2
    host: pve2.example
    token_id: monitoring@pve!readonly
    token: read-token
    action_token_id: monitoring@pve!action
    action_token: inline-action
`)

	r := Validate(path)
	if r.Valid {
		t.Fatal("expected invalid config")
	}
	for _, field := range []string{
		"proxmox[0]", "proxmox[0].action_token_file",
	} {
		requireFinding(t, r, field, SeverityError)
	}
	if _, found := findingFor(r, "proxmox[1]"); found {
		t.Errorf("action_token_id with action_token alone should be valid: %+v", r.Findings)
	}
}

func TestValidateProxmoxActionTokenIDRequired(t *testing.T) {
	path := writeConfig(t, `
proxmox:
  - name: pve
    host: pve.example
    token_id: monitoring@pve!readonly
    token: read-token
    action_token: inline-action-without-id
`)

	r := Validate(path)
	requireFinding(t, r, "proxmox[0].action_token_id", SeverityError)
}

func TestValidateProxmoxNoActionCredentialIsValid(t *testing.T) {
	path := writeConfig(t, `
proxmox:
  - name: pve
    host: pve.example
    token_id: monitoring@pve!readonly
    token: read-token
`)

	r := Validate(path)
	if !r.Valid {
		t.Errorf("expected valid config without an action credential, got findings: %+v", r.Findings)
	}
}

func TestValidateProxmoxActionCredentialSameIDWarns(t *testing.T) {
	path := writeConfig(t, `
proxmox:
  - name: pve
    host: pve.example
    token_id: monitoring@pve!readonly
    token: read-token
    action_token_id: monitoring@pve!readonly
    action_token: different-token
`)

	r := Validate(path)
	if !r.Valid {
		t.Fatalf("a warning should not invalidate the config: %+v", r.Findings)
	}
	requireFinding(t, r, "proxmox[0].action_token_id", SeverityWarning)
}

func TestValidateProxmoxActionCredentialSameTokenWarns(t *testing.T) {
	path := writeConfig(t, `
proxmox:
  - name: pve
    host: pve.example
    token_id: monitoring@pve!readonly
    token: shared-token
    action_token_id: monitoring@pve!action
    action_token: shared-token
`)

	r := Validate(path)
	requireFinding(t, r, "proxmox[0].action_token", SeverityWarning)
}

func TestValidateProxmoxActionCredentialSameFileWarns(t *testing.T) {
	dir := t.TempDir()
	tokenPath := filepath.Join(dir, "pve.token")
	if err := os.WriteFile(tokenPath, []byte("token"), 0600); err != nil {
		t.Fatalf("write token: %v", err)
	}

	path := writeConfig(t, fmt.Sprintf(`
proxmox:
  - name: pve
    host: pve.example
    token_id: monitoring@pve!readonly
    token_file: %s
    action_token_id: monitoring@pve!action
    action_token_file: %s
`, tokenPath, tokenPath))

	r := Validate(path)
	requireFinding(t, r, "proxmox[0].action_token", SeverityWarning)
}

func TestValidateProxmoxActionTokenFilePermissionsWarns(t *testing.T) {
	dir := t.TempDir()
	tokenPath := filepath.Join(dir, "pve.token")
	if err := os.WriteFile(tokenPath, []byte("token"), 0600); err != nil {
		t.Fatalf("write token: %v", err)
	}
	actionTokenPath := filepath.Join(dir, "pve.action.token")
	if err := os.WriteFile(actionTokenPath, []byte("token"), 0644); err != nil {
		t.Fatalf("write action token: %v", err)
	}

	path := writeConfig(t, fmt.Sprintf(`
proxmox:
  - name: pve
    host: pve.example
    token_id: monitoring@pve!readonly
    token_file: %s
    action_token_id: monitoring@pve!action
    action_token_file: %s
`, tokenPath, actionTokenPath))

	r := Validate(path)
	requireFinding(t, r, "proxmox[0].action_token_file", SeverityWarning)
}

func TestValidateProxmoxTokenFile(t *testing.T) {
	dir := t.TempDir()
	tokenPath := filepath.Join(dir, "pve.token")
	if err := os.WriteFile(tokenPath, []byte("token"), 0600); err != nil {
		t.Fatalf("write token: %v", err)
	}
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("proxmox:\n  - name: pve\n    host: pve.example\n    token_id: monitoring@pve!readonly\n    token_file: "+tokenPath+"\n"), 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	r := Validate(path)
	if !r.Valid {
		t.Errorf("expected valid config, got findings: %+v", r.Findings)
	}
}

// local: true means "the machine homebutler runs on", so host is optional.
func TestValidateLocalServerNeedsNoHost(t *testing.T) {
	path := writeConfig(t, `
servers:
  - name: here
    local: true
`)

	r := Validate(path)

	if _, found := findingFor(r, "host"); found {
		t.Errorf("local servers should not require a host: %+v", r.Findings)
	}
}

// A password under key auth is silently ignored at connection time.
func TestValidatePasswordIgnoredUnderKeyAuth(t *testing.T) {
	path := writeConfig(t, `
servers:
  - name: pve1
    host: 192.168.1.10
    password: "hunter2"
`)

	r := Validate(path)

	f := requireFinding(t, r, "servers[0].password", SeverityWarning)
	if !strings.Contains(f.Message, "ignored") {
		t.Errorf("expected the message to say the password is ignored, got %q", f.Message)
	}
}

func TestValidateWakeMAC(t *testing.T) {
	path := writeConfig(t, `
wake:
  - name: nas
    mac: "ZZ:GG:not-a-mac"
  - name: desktop
`)

	r := Validate(path)

	if r.Valid {
		t.Fatal("expected invalid config")
	}
	requireFinding(t, r, "wake[0].mac", SeverityError)
	requireFinding(t, r, "wake[1].mac", SeverityError) // missing entirely
}

func TestValidateAlertThresholds(t *testing.T) {
	path := writeConfig(t, `
alerts:
  cpu: 150
  memory: -1
  disk: 0
`)

	r := Validate(path)

	if r.Valid {
		t.Fatal("expected invalid config")
	}
	requireFinding(t, r, "alerts.cpu", SeverityError)
	requireFinding(t, r, "alerts.memory", SeverityError)
	requireFinding(t, r, "alerts.disk", SeverityWarning) // 0 alerts on everything
}

func TestValidateWatchSettings(t *testing.T) {
	path := writeConfig(t, `
watch:
  notify:
    notify_on: sometimes
    cooldown: 5minutes
`)

	r := Validate(path)

	if r.Valid {
		t.Fatal("expected invalid config")
	}
	requireFinding(t, r, "watch.notify_on", SeverityError)
	requireFinding(t, r, "watch.cooldown", SeverityError)
}

// The #31 shape: watch notifications on, nothing configured to deliver them.
func TestValidateWatchEnabledWithoutProvider(t *testing.T) {
	path := writeConfig(t, `
watch:
  notify:
    enabled: true
    notify_on: flapping
`)

	r := Validate(path)

	f := requireFinding(t, r, "watch.enabled", SeverityWarning)
	if !strings.Contains(f.Message, "no notify provider") {
		t.Errorf("unexpected message: %q", f.Message)
	}
}

func TestValidateWatchEnabledWithProviderIsClean(t *testing.T) {
	path := writeConfig(t, `
notify:
  telegram:
    bot_token: "token"
    chat_id: "123"
watch:
  notify:
    enabled: true
`)

	r := Validate(path)

	if _, found := findingFor(r, "no notify provider"); found {
		t.Errorf("provider is configured, should not warn: %+v", r.Findings)
	}
}

func TestValidateIncompleteNotifyProvider(t *testing.T) {
	path := writeConfig(t, `
notify:
  telegram:
    bot_token: "token"
  slack:
    webhook_url: "not-a-url"
`)

	r := Validate(path)

	requireFinding(t, r, "notify.telegram.chat_id", SeverityWarning)
	requireFinding(t, r, "notify.slack.webhook_url", SeverityWarning)
	if !r.Valid {
		t.Error("an incomplete provider is a warning, not an error")
	}
}

// A webhook URL is the credential for Discord, Slack and generic webhooks, and
// leaving off the scheme while pasting one is exactly when this warning fires.
// config_validate is an MCP read tool, so whatever it quotes reaches the agent
// too (#358).
func TestValidateSchemelessNotifyURLDoesNotEchoTheSecret(t *testing.T) {
	cases := []struct {
		name, yaml, field string
		secrets           []string
		shown             string
	}{
		{
			name:    "discord",
			yaml:    "notify:\n  discord:\n    webhook_url: discord.com/api/webhooks/123/SECRETTOKEN\n",
			field:   "notify.discord.webhook_url",
			secrets: []string{"SECRETTOKEN"},
			shown:   `"discord.com/…"`,
		},
		{
			name:    "slack",
			yaml:    "notify:\n  slack:\n    webhook_url: hooks.slack.com/services/T000/B000/SECRETTOKEN\n",
			field:   "notify.slack.webhook_url",
			secrets: []string{"SECRETTOKEN"},
			shown:   `"hooks.slack.com/…"`,
		},
		{
			name:    "ntfy with credentials and no path",
			yaml:    "notify:\n  ntfy:\n    url: alice:SECRETTOKEN@ntfy.example.com\n    topic: alerts\n",
			field:   "notify.ntfy.url",
			secrets: []string{"SECRETTOKEN"},
			shown:   `"…@ntfy.example.com"`,
		},
		{
			name:    "gotify with a port and a token in the query",
			yaml:    "notify:\n  gotify:\n    url: gotify:8080/message?token=SECRETTOKEN\n    token: x\n",
			field:   "notify.gotify.url",
			secrets: []string{"SECRETTOKEN"},
			shown:   `"gotify:8080/…"`,
		},
		{
			name:    "gotify with a token in the query and no path",
			yaml:    "notify:\n  gotify:\n    url: gotify.example.com?token=SECRETTOKEN\n    token: x\n",
			field:   "notify.gotify.url",
			secrets: []string{"SECRETTOKEN"},
			shown:   `"gotify.example.com…"`,
		},
	}

	// The rest go in notify.webhook.url, single-quoted so YAML takes them
	// exactly as written. Each is a way a malformed URL could make the host
	// look like it ends somewhere other than where it does.
	webhook := []struct {
		name, url string
		secrets   []string
		shown     string
	}{
		{"misspelt scheme", "htps://discord.com/api/webhooks/123/SECRETTOKEN", []string{"SECRETTOKEN"}, `"htps://discord.com/…"`},
		{"credentials before the host", "alice:SECRETTOKEN@hooks.example.com/notify", []string{"SECRETTOKEN"}, `"…@hooks.example.com/…"`},
		{"bracketed IPv6 with a port", "[fd00::1]:8080/hooks/SECRETTOKEN", []string{"SECRETTOKEN"}, `"[fd00::1]:8080/…"`},
		{"localhost", "localhost/hooks/SECRETTOKEN", []string{"SECRETTOKEN"}, `"localhost/…"`},
		{"slash inside the password", "alice:SECRETHEAD/SECRETTAIL@ntfy.sh", []string{"SECRETHEAD", "SECRETTAIL", "alice"}, `"…"`},
		{"question mark inside the password", "alice:SECRETHEAD?SECRETTAIL@ntfy.sh", []string{"SECRETHEAD", "SECRETTAIL", "alice"}, `"…"`},
		{"hash inside the password", "alice:SECRETHEAD#SECRETTAIL@ntfy.sh", []string{"SECRETHEAD", "SECRETTAIL", "alice"}, `"…"`},
		{"token where the port goes", "hooks.example.com:SECRETTOKEN", []string{"SECRETTOKEN"}, `"…"`},
		{"token where the port goes, then a path", "hooks.example.com:SECRETTOKEN/notify", []string{"SECRETTOKEN"}, `"…"`},
		{"bare token", "SECRETTOKEN", []string{"SECRETTOKEN"}, `"…"`},
		{"backslashes", `discord.com\api\webhooks\123\SECRETTOKEN`, []string{"SECRETTOKEN"}, `"…"`},
		{"percent-encoded slashes", "discord.com%2Fapi%2Fwebhooks%2F123%2FSECRETTOKEN", []string{"SECRETTOKEN"}, `"…"`},
		{"semicolons", "discord.com;api;webhooks;123;SECRETTOKEN", []string{"SECRETTOKEN"}, `"…"`},
		{"fullwidth slashes", "discord.com\uff0fapi\uff0fwebhooks\uff0f123\uff0fSECRETTOKEN", []string{"SECRETTOKEN"}, `"…"`},
		{"division slashes", "discord.com\u2215api\u2215webhooks\u2215123\u2215SECRETTOKEN", []string{"SECRETTOKEN"}, `"…"`},
		{"scheme-like text after the token", "discord.com/api/webhooks/123/SECRETTOKEN://x", []string{"SECRETTOKEN"}, `"discord.com/…"`},
	}
	for _, w := range webhook {
		cases = append(cases, struct {
			name, yaml, field string
			secrets           []string
			shown             string
		}{
			name:    w.name,
			yaml:    "notify:\n  webhook:\n    url: '" + w.url + "'\n",
			field:   "notify.webhook.url",
			secrets: w.secrets,
			shown:   w.shown,
		})
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := Validate(writeConfig(t, tc.yaml))

			out, err := json.Marshal(r)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			for _, secret := range tc.secrets {
				if strings.Contains(string(out), secret) {
					t.Errorf("validation result contains %q: %s", secret, out)
				}
			}

			f := requireFinding(t, r, tc.field, SeverityWarning)
			if f.Field != tc.field {
				t.Errorf("field = %q, want %q", f.Field, tc.field)
			}
			if !strings.Contains(f.Message, "does not start with http:// or https://") {
				t.Errorf("message no longer says what is wrong: %q", f.Message)
			}
			if want := "URL " + tc.shown + " does not"; !strings.Contains(f.Message, want) {
				t.Errorf("message = %q, want it to quote %s", f.Message, tc.shown)
			}
		})
	}
}

// A token written as the host cannot be told apart from a hostname, so it is
// quoted like one. This pins that limit down rather than letting a later
// change look like it closed it.
func TestValidateSchemelessNotifyURLStillShowsAHostEmbeddedToken(t *testing.T) {
	r := Validate(writeConfig(t, "notify:\n  webhook:\n    url: 'SECRETTOKEN.ntfy.sh/topic'\n"))
	f := requireFinding(t, r, "notify.webhook.url", SeverityWarning)
	if !strings.Contains(f.Message, `"SECRETTOKEN.ntfy.sh/…"`) {
		t.Errorf("message = %q", f.Message)
	}
}

func TestValidateInvalidYAML(t *testing.T) {
	path := writeConfig(t, "servers: [unclosed\n")

	r := Validate(path)

	if r.Valid {
		t.Fatal("expected invalid config")
	}
	requireFinding(t, r, "Invalid YAML", SeverityError)
	if len(r.Sections) != 0 {
		t.Error("sections should be omitted when the file does not parse")
	}
}

func TestValidateSectionsReportPresenceAndContent(t *testing.T) {
	path := writeConfig(t, `
servers:
  - name: pve1
    host: 192.168.1.10
alerts:
  cpu: 95
`)

	r := Validate(path)

	byName := map[string]Section{}
	for _, s := range r.Sections {
		byName[s.Name] = s
	}

	for _, name := range topLevelKeys {
		if _, ok := byName[name]; !ok {
			t.Errorf("section %q missing from result", name)
		}
	}

	if s := byName["servers"]; !s.Present || !strings.Contains(s.Summary, "pve1") {
		t.Errorf("servers section = %+v, want present and naming pve1", s)
	}
	if s := byName["alerts"]; !s.Present || !strings.Contains(s.Summary, "95") {
		t.Errorf("alerts section = %+v, want present with cpu 95", s)
	}
	// A section the file never set must read as unset, which is what explains
	// "my notify config is being ignored".
	if s := byName["notify"]; s.Present || s.Summary != "not set" {
		t.Errorf("notify section = %+v, want absent and 'not set'", s)
	}
	if s := byName["watch"]; s.Present || !strings.Contains(s.Summary, "defaults") {
		t.Errorf("watch section = %+v, want absent and marked as defaults", s)
	}
}

func TestValidateIsADirectory(t *testing.T) {
	r := Validate(t.TempDir())

	if r.Valid {
		t.Fatal("expected invalid config")
	}
	requireFinding(t, r, "is a directory", SeverityError)
}

func TestResolveWithSource(t *testing.T) {
	isolateResolution(t)

	if path, src := ResolveWithSource("/explicit/path.yaml"); src != SourceFlag || path != "/explicit/path.yaml" {
		t.Errorf("explicit: got (%q, %q), want (/explicit/path.yaml, %q)", path, src, SourceFlag)
	}

	t.Setenv("HOMEBUTLER_CONFIG", "/from/env.yaml")
	if path, src := ResolveWithSource(""); src != SourceEnv || path != "/from/env.yaml" {
		t.Errorf("env: got (%q, %q), want (/from/env.yaml, %q)", path, src, SourceEnv)
	}
	// The flag still wins over the environment.
	if _, src := ResolveWithSource("/explicit/path.yaml"); src != SourceFlag {
		t.Errorf("flag should outrank env, got %q", src)
	}

	t.Setenv("HOMEBUTLER_CONFIG", "")
	if _, src := ResolveWithSource(""); src != SourceNone {
		t.Errorf("nothing configured: got %q, want %q", src, SourceNone)
	}

	// Resolve stays a thin wrapper, so existing callers are unaffected.
	if got := Resolve("/explicit/path.yaml"); got != "/explicit/path.yaml" {
		t.Errorf("Resolve() = %q", got)
	}
}

func TestResolveWithSourceFindsCwdConfig(t *testing.T) {
	isolateResolution(t)

	if err := os.WriteFile("homebutler.yaml", []byte("alerts:\n  cpu: 80\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	path, src := ResolveWithSource("")
	if src != SourceCwd || path != "homebutler.yaml" {
		t.Errorf("got (%q, %q), want (homebutler.yaml, %q)", path, src, SourceCwd)
	}
}

func TestFormatValidationOutput(t *testing.T) {
	path := writeConfig(t, `
servers:
  - name: pve1
`)

	out := FormatValidation(Validate(path))

	for _, want := range []string{"Config validation", "Sections", "Findings", "servers[0].host", "Config is invalid"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}

func TestFormatValidationValidConfig(t *testing.T) {
	path := writeConfig(t, `
servers:
  - name: pve1
    host: 192.168.1.10
`)

	out := FormatValidation(Validate(path))

	if !strings.Contains(out, "Config is valid") {
		t.Errorf("expected a valid verdict:\n%s", out)
	}
	if strings.Contains(out, "Findings") {
		t.Errorf("clean config should print no findings section:\n%s", out)
	}
}

// WatchRuntimeConfig has a custom unmarshaler, which bypasses KnownFields —
// so the watch subtree needs its own unknown-key check.
func TestValidateWatchUnknownKeys(t *testing.T) {
	path := writeConfig(t, `
watch:
  enabld: true
  notify:
    cooldwn: 5m
  flapping:
    short_windo: 10m
`)

	r := Validate(path)

	f := requireFinding(t, r, "watch.enabld", SeverityWarning)
	if !strings.Contains(f.Hint, `"enabled"`) {
		t.Errorf("expected a did-you-mean hint, got %q", f.Hint)
	}
	requireFinding(t, r, "watch.notify.cooldwn", SeverityWarning)
	requireFinding(t, r, "watch.flapping.short_windo", SeverityWarning)
}

func TestValidateWatchAcceptsBothForms(t *testing.T) {
	for name, body := range map[string]string{
		"flat": `
watch:
  enabled: true
  notify_on: flapping
  cooldown: 5m
`,
		"nested": `
watch:
  notify:
    enabled: true
    notify_on: flapping
    cooldown: 5m
`,
	} {
		t.Run(name, func(t *testing.T) {
			r := Validate(writeConfig(t, body))

			if _, found := findingFor(r, "not found in watch"); found {
				t.Errorf("%s form should be accepted: %+v", name, r.Findings)
			}
			for _, s := range r.Sections {
				if s.Name == "watch" && !strings.Contains(s.Summary, "enabled=true") {
					t.Errorf("%s form did not reach the runtime config: %q", name, s.Summary)
				}
			}
		})
	}
}

func TestValidateWatchBothFormsWarns(t *testing.T) {
	path := writeConfig(t, `
watch:
  enabled: true
  cooldown: 9m
  notify:
    enabled: false
`)

	r := Validate(path)

	f := requireFinding(t, r, "Both watch.notify and the flat form", SeverityWarning)
	if !strings.Contains(f.Message, "enabled") || !strings.Contains(f.Message, "cooldown") {
		t.Errorf("message should name the flat keys in play, got %q", f.Message)
	}
}

func TestValidateAcceptsWatchRetention(t *testing.T) {
	path := writeConfig(t, `
watch:
  retention:
    max_incidents: 50
`)

	r := Validate(path)

	// watch has a custom unmarshaler, so a new subtree that nobody added to the
	// key list gets reported as unknown even though it parses fine.
	if _, ok := findingFor(r, "retention"); ok {
		t.Errorf("watch.retention should be a known key, got %+v", r.Findings)
	}
	if !r.Valid {
		t.Error("a config setting only watch.retention should be valid")
	}
}

func TestValidateUnknownWatchRetentionKey(t *testing.T) {
	path := writeConfig(t, `
watch:
  retention:
    max_incident: 50
`)

	r := Validate(path)

	requireFinding(t, r, "max_incident", SeverityWarning)
}

// topLevelKeys says it mirrors the yaml tags on Config, and until now nothing
// read the other half of that sentence. The list drives what `config validate`
// prints and what a misspelled key is suggested against, so a section added to
// Config and not to the list is one the file can set and validate never
// mentions — which is the report somebody checks when a setting seems to be
// ignored.
func TestEveryConfigSectionIsReported(t *testing.T) {
	listed := map[string]bool{}
	for _, name := range topLevelKeys {
		listed[name] = true
	}

	tagged := map[string]bool{}
	typ := reflect.TypeOf(Config{})
	for i := 0; i < typ.NumField(); i++ {
		tag := typ.Field(i).Tag.Get("yaml")
		name, _, _ := strings.Cut(tag, ",")
		if name == "" || name == "-" {
			continue
		}
		tagged[name] = true
		if !listed[name] {
			t.Errorf("Config has a %q section that config validate never reports; add it to topLevelKeys", name)
		}
	}

	for name := range listed {
		if !tagged[name] {
			t.Errorf("topLevelKeys names %q, which is not a yaml key on Config", name)
		}
	}
}

// The token is why doctor makes people chmod this file, so the command that
// prints the file's contents back must not print it.
func TestValidateNeverPrintsTheWebToken(t *testing.T) {
	const token = "tok_must_not_be_printed"
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("web:\n  token: "+token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	r := Validate(path)
	for _, s := range r.Sections {
		if strings.Contains(s.Summary, token) {
			t.Errorf("section %q prints the token: %s", s.Name, s.Summary)
		}
		if s.Name == "web" && !strings.Contains(s.Summary, "token set") {
			t.Errorf("web section = %q, want it to say a token is set", s.Summary)
		}
	}
}

func TestValidateShowsIgnoredContainersAndFlagsAnEmptyName(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("alerts:\n  ignore: [nightly-job, \"\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := Validate(path)
	var summary string
	for _, s := range r.Sections {
		if s.Name == "alerts" {
			summary = s.Summary
		}
	}
	if !strings.Contains(summary, "ignoring 2 container(s): nightly-job, ") {
		t.Errorf("alerts summary should list what is ignored, got %q", summary)
	}
	var empty, unknown bool
	for _, f := range r.Findings {
		if f.Field == "alerts.ignore[1]" {
			empty = true
		}
		if strings.Contains(f.Message, "not found") {
			unknown = true
		}
	}
	if !empty || unknown {
		t.Errorf("want the empty name flagged and ignore accepted as a key: empty=%v unknown=%v %+v", empty, unknown, r.Findings)
	}
}

// The number that was just set is read back, as it is for alerts and watch.
func TestTheBackupLineSaysWhatIsKept(t *testing.T) {
	isolateResolution(t)
	for _, c := range []struct{ config, want string }{
		{"backup:\n  dir: /b\n", "/b · keeps every archive"},
		{"backup:\n  dir: /b\n  retention:\n    max_archives: 7\n", "/b · keeps 7 archives"},
		{"backup:\n  dir: /b\n  retention:\n    max_archives: 1\n    max_bytes: 20GB\n", "/b · keeps 1 archive · at most 20.0 GB"},
		{"backup:\n  dir: /b\n  retention:\n    max_archives: 7\n    max_bytes: lots\n", "/b · deletes nothing until max_bytes is a size"},
	} {
		sections := map[string]string{}
		for _, s := range Validate(writeConfig(t, c.config)).Sections {
			sections[s.Name] = s.Summary
		}
		if sections["backup"] != c.want {
			t.Errorf("%q: backup = %q, want %q", c.config, sections["backup"], c.want)
		}
		if strings.Contains(sections["backup_dir"], "archive") {
			t.Errorf("said twice: %q", sections["backup_dir"])
		}
	}
}
