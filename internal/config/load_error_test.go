package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadErrorFor(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err := LoadWithRevision(path)
	if err == nil {
		t.Fatalf("expected %q not to load", body)
	}
	return DescribeLoadError(err)
}

// The parser quotes what it could not use, and a config's values include
// credentials the dashboard is never sent. Whatever the error, nothing of the
// file's values comes back: not truncated, not in single quotes, not when a
// backtick inside the value misaligns the quoting, and not from homebutler's
// own UnmarshalYAML.
func TestDescribeLoadErrorHoldsNothingOfTheValues(t *testing.T) {
	for name, tc := range map[string]struct{ body, secret string }{
		"alias to a secret":   {"servers:\n  - name: a\n    password: *Hunter2LongPasswordValue99\n", "Hunter2"},
		"alias, token-shaped": {"notify:\n  telegram:\n    bot_token: *123456:AAsecret\n", "123456"},
		"double quoted":       {"alerts:\n  cpu: \"sk-ant-api03-secret\"\n", "sk-ant"},
		"single quoted":       {"alerts:\n  cpu: 'sk-ant-api03-secret'\n", "sk-ant"},
		"backtick in value":   {"servers:\n  - name: a\n    port: a`ZQ9s`b\n", "ZQ9s"},
		"image_updates %q":    {"doctor:\n  image_updates: hunter2secret\n", "hunter2"},
		"several errors": {
			"alerts:\n  cpu: secretone\n  memory: secrettwo\n  disk: secretthree\n", "secret",
		},
		"duplicate key": {"alerts:\n  cpu: 1\n  cpu: 2\nsk-key-name: 1\nsk-key-name: 2\n", "sk-key"},
	} {
		got := loadErrorFor(t, tc.body)
		if strings.Contains(got, tc.secret) {
			t.Errorf("%s: %q repeats the file's value", name, got)
		}
		if got == "" {
			t.Errorf("%s: no description", name)
		}
	}
}

// A parser line naming something from the file is not repeated, even where
// the parser's own phrase is otherwise passed on.
func TestDescribeLoadErrorDropsAPhraseThatQuotesTheFile(t *testing.T) {
	for _, msg := range []string{
		"failed to parse config: yaml: line 4: unknown anchor 'hunter2secret' referenced",
		"failed to parse config: yaml: line 4: found unknown thing \"hunter2secret\"",
		"failed to parse config: line 4: doctor.image_updates is a section, not \"hunter2secret\"; to turn the check off write\n  image_updates:",
	} {
		got := DescribeLoadError(errors.New(msg))
		if strings.Contains(got, "hunter2") || !strings.HasPrefix(got, "line 4: ") {
			t.Errorf("%q described as %q", msg, got)
		}
	}
}

func TestDescribeLoadErrorKeepsLinesAndPlainPhrases(t *testing.T) {
	got := loadErrorFor(t, "alerts:\n  cpu: secretone\n  memory: secrettwo\n")
	if got != "line 2: a value is not the kind its key takes\nline 3: a value is not the kind its key takes" {
		t.Errorf("unexpected description of several errors: %q", got)
	}
	got = loadErrorFor(t, "alerts: [this is not\n")
	if !strings.HasPrefix(got, "line ") || strings.Contains(got, "this is not") {
		t.Errorf("unexpected syntax description: %q", got)
	}
}

// A file holding no settings is the moment between an editor truncating it
// and writing it; loading it would put every setting back to its default.
func TestAFileWithNoSettingsDoesNotLoad(t *testing.T) {
	for name, body := range map[string]string{
		"empty":         "",
		"whitespace":    "  \n\n\t\n",
		"bom":           "\xef\xbb\xbf",
		"bom and space": "\xef\xbb\xbf\n  \n",
		"comments":      "# nothing yet\n# at all\n",
		"document mark": "---\n",
		"null":          "null\n",
		"tilde":         "~\n",
		"empty map":     "{}\n",
	} {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := LoadWithRevision(path); !errors.Is(err, ErrEmptyConfig) {
			t.Errorf("%s: expected ErrEmptyConfig, got %v", name, err)
		}
	}
}
