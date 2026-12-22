package install

import (
	"encoding/base64"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/composefile"
)

func installedKey(t *testing.T) string {
	t.Helper()
	key, err := composefile.Env(filepath.Join(AppDir("speedtest-tracker"), "docker-compose.yml"), "speedtest-tracker", appKeyVar)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestInstallWritesAnAppKeyAndAReinstallKeepsIt(t *testing.T) {
	withScriptedDocker(t, &fakeDocker{})
	app := Registry["speedtest-tracker"]
	composeFile := filepath.Join(AppDir(app.Name), "docker-compose.yml")

	if _, err := Install(app, InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	first := installedKey(t)
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(first, "base64:"))
	if !strings.HasPrefix(first, "base64:") || err != nil || len(raw) != 32 {
		t.Fatalf("APP_KEY is not base64: and 32 bytes: %d bytes, %v", len(raw), err)
	}
	if info, err := os.Stat(composeFile); err != nil {
		t.Fatal(err)
	} else if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("the compose file that holds the key is %04o, want 0600", info.Mode().Perm())
	}

	if _, err := Install(app, InstallOptions{Port: "9999"}); err != nil {
		t.Fatal(err)
	}
	if installedKey(t) != first {
		t.Error("a reinstall replaced the key")
	}
	if !strings.Contains(readFile(t, composeFile), "9999:80") {
		t.Error("the reinstall did not rewrite the compose file")
	}
	if left, _ := filepath.Glob(filepath.Join(AppDir(app.Name), ".docker-compose-*")); len(left) > 0 {
		t.Errorf("a copy of the key was left in %v", left)
	}

	// Another machine's key is another key.
	t.Setenv("HOME", t.TempDir())
	if _, err := Install(app, InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	if installedKey(t) == first {
		t.Error("two installs got the same key")
	}
}

// What an earlier version installed has no key, and what somebody added by hand
// can be written in any way compose reads.
func TestAReinstallReadsTheKeyThatIsThere(t *testing.T) {
	const byHand = `a"b\c$d=`
	for _, tt := range []struct {
		name, env, dotenv, want string
		compose                 string // the whole file, instead of env in one
		refused                 bool
	}{
		{name: "none, as 1.14.1 wrote it", env: "      - PUID=1000\n"},
		{name: "empty", env: "      - APP_KEY=\n"},
		{name: "in a mapping", env: "      APP_KEY: 'a\"b\\c$$d='\n", want: byHand},
		{name: "in .env", env: "      - APP_KEY=${APP_KEY}\n", dotenv: "APP_KEY=base64:abc=\n", want: "base64:abc="},
		{name: "in an env_file", compose: "services:\n  speedtest-tracker:\n    env_file: .env\n", dotenv: "APP_KEY=base64:abc=\n", want: "base64:abc="},
		{name: "merged in", compose: "x-env: &e\n  APP_KEY: base64:abc=\nservices:\n  speedtest-tracker:\n    environment:\n      <<: *e\n      PUID: 1\n", want: "base64:abc="},
		{name: "in an env_file that is not there", compose: "services:\n  speedtest-tracker:\n    env_file: key.env\n", refused: true},
		{name: "in the shell it was started from", env: "      - APP_KEY=${APP_KEY}\n", refused: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeDocker{}
			withScriptedDocker(t, f)
			dir := AppDir("speedtest-tracker")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			composeFile := filepath.Join(dir, "docker-compose.yml")
			old := "services:\n  speedtest-tracker:\n    environment:\n" + tt.env
			if tt.compose != "" {
				old = tt.compose
			}
			if err := os.WriteFile(composeFile, []byte(old), 0o644); err != nil {
				t.Fatal(err)
			}
			if tt.dotenv != "" {
				if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(tt.dotenv), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			_, err := Install(Registry["speedtest-tracker"], InstallOptions{})
			if tt.refused {
				if err == nil || readFile(t, composeFile) != old || f.saw("compose -f "+composeFile+" up") {
					t.Fatalf("a key that cannot be read has to stop the install and leave the file: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := installedKey(t)
			if tt.want == "" && !strings.HasPrefix(got, "base64:") {
				t.Error("no key was generated")
			}
			if tt.want != "" && got != tt.want {
				t.Errorf("the key is now %q, want %q", got, tt.want)
			}
			if info, err := os.Stat(composeFile); err == nil && runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
				t.Errorf("the compose file kept mode %04o", info.Mode().Perm())
			}
		})
	}
}

func TestADryRunDoesNotPrintTheAppKey(t *testing.T) {
	withScriptedDocker(t, &fakeDocker{})
	app := Registry["speedtest-tracker"]
	if _, err := Install(app, InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = w
	_, err = Install(app, InstallOptions{DryRun: true})
	os.Stdout = stdout
	w.Close()
	if err != nil {
		t.Fatal(err)
	}
	out, _ := io.ReadAll(r)
	if strings.Contains(string(out), "base64:") || !strings.Contains(string(out), "APP_KEY=<kept") {
		t.Errorf("dry run printed:\n%s", out)
	}
}

func TestOnlyAnAppThatNeedsAKeyHasOne(t *testing.T) {
	for name, app := range Registry {
		if app.AppKey != strings.Contains(app.ComposeFile, "{{.AppKey}}") {
			t.Errorf("%s: AppKey is %v and its template disagrees", name, app.AppKey)
		}
	}
}
