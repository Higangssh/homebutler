package composefile

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnv(t *testing.T) {
	const key = "base64:q83vEjRWeJCrze8SNFZ4kKvN7xI0VniQq83vEjRWeJA="
	const list = "services:\n  app:\n    environment:\n      - A=1\n      - %s\n"
	for _, tt := range []struct {
		name, compose, dotenv, want string
		fails                       bool
	}{
		{name: "list", compose: strings.Replace(list, "%s", "APP_KEY="+key, 1), want: key},
		{name: "quoted list", compose: strings.Replace(list, "%s", `"APP_KEY=`+key+`"`, 1), want: key},
		{name: "map", compose: "services:\n  app:\n    environment:\n      APP_KEY: " + key + "\n", want: key},
		{name: "not set", compose: strings.Replace(list, "%s", "B=2", 1)},
		{name: "a longer name is another variable", compose: strings.Replace(list, "%s", "APP_KEY_OLD=x", 1)},
		{name: "no environment", compose: "services:\n  app:\n    image: x\n"},
		{name: "from .env", compose: strings.Replace(list, "%s", "APP_KEY=${APP_KEY}", 1), dotenv: "# keys\nAPP_KEY=\"" + key + "\"\n", want: key},
		{name: "another variable", compose: strings.Replace(list, "%s", "APP_KEY=$THE_KEY", 1), dotenv: "THE_KEY=" + key + "\n", want: key},
		{name: "a default", compose: strings.Replace(list, "%s", "APP_KEY=${APP_KEY:-abc}", 1), want: "abc"},
		{name: "an escaped dollar", compose: strings.Replace(list, "%s", "APP_KEY=a$$b", 1), want: "a$b"},
		{name: "passed on by name", compose: strings.Replace(list, "%s", "APP_KEY", 1), dotenv: "APP_KEY=" + key + "\n", want: key},
		{name: "a variable that is nowhere", compose: strings.Replace(list, "%s", "APP_KEY=${APP_KEY}", 1), fails: true},
		{name: "a form that is not read", compose: strings.Replace(list, "%s", "APP_KEY=${APP_KEY:?missing}", 1), dotenv: "APP_KEY=" + key + "\n", fails: true},
		{name: "not YAML", compose: "services: [\n  APP_KEY=" + key, fails: true},
		{name: "merged into the map", compose: "x-env: &env\n  APP_KEY: " + key + "\nservices:\n  app:\n    environment:\n      <<: *env\n      A: 1\n", want: key},
		{name: "merged into the service", compose: "x-app: &app\n  environment: [APP_KEY=" + key + "]\nservices:\n  app:\n    <<: *app\n    image: x\n", want: key},
		{name: "over a merged one", compose: "x-env: &env\n  APP_KEY: old\nservices:\n  app:\n    environment:\n      <<: *env\n      APP_KEY: " + key + "\n", want: key},
		{name: "an alias", compose: "x-key: &k " + key + "\nservices:\n  app:\n    environment:\n      APP_KEY: *k\n", want: key},
		{name: "env_file", compose: "services:\n  app:\n    env_file: .env\n", dotenv: "APP_KEY=" + key + "\n", want: key},
		{name: "env_file beside other variables", compose: "services:\n  app:\n    env_file: [./.env]\n    environment: [A=1]\n", dotenv: "APP_KEY=" + key + "\n", want: key},
		{name: "env_file by path", compose: "services:\n  app:\n    env_file:\n      - path: .env\n        required: true\n", dotenv: "APP_KEY=" + key + "\n", want: key},
		{name: "environment goes before env_file", compose: "services:\n  app:\n    env_file: .env\n    environment: [APP_KEY=" + key + "]\n", dotenv: "APP_KEY=old\n", want: key},
		{name: "the last env_file goes first", compose: "services:\n  app:\n    env_file: [docker-compose.yml, .env]\n", dotenv: "APP_KEY=" + key + "\n", want: key},
		{name: "env_file without it", compose: "services:\n  app:\n    env_file: .env\n", dotenv: "#APP_KEY=" + key + "\nAPP_KEY_OLD=x\n"},
		{name: "env_file that may be missing", compose: "services:\n  app:\n    env_file: [{path: app.env, required: false}]\n"},
		{name: "env_file that is missing", compose: "services:\n  app:\n    env_file: app.env\n", fails: true},
		{name: "env_file in another folder", compose: "services:\n  app:\n    env_file: ../app.env\n", fails: true},
		{name: "env_file with a reference in it", compose: "services:\n  app:\n    env_file: .env\n", dotenv: "K=" + key + "\nAPP_KEY=${K}\n", fails: true},
		{name: "env_file that passes it on", compose: "services:\n  app:\n    env_file: .env\n", dotenv: "APP_KEY\n", fails: true},
		{name: "extends", compose: "services:\n  app:\n    extends: {file: base.yml, service: app}\n", fails: true},
		{name: "a map in the map", compose: "services:\n  app:\n    environment:\n      APP_KEY: {a: " + key + "}\n", fails: true},
		{name: "another service", compose: "services:\n  db:\n    image: x\n", fails: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "docker-compose.yml")
			if err := os.WriteFile(path, []byte(tt.compose), 0o600); err != nil {
				t.Fatal(err)
			}
			if tt.dotenv != "" {
				if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(tt.dotenv), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := Env(path, "app", "APP_KEY")
			if (err != nil) != tt.fails {
				t.Fatalf("Env() error = %v, want one: %v", err, tt.fails)
			}
			if err != nil && strings.Contains(err.Error(), "q83vEjRW") {
				t.Errorf("the error holds the key: %v", err)
			}
			if errors.Is(err, os.ErrNotExist) {
				t.Errorf("reads as a missing compose file: %v", err)
			}
			if got != tt.want {
				t.Errorf("Env() = %q, want %q", got, tt.want)
			}
		})
	}
	if _, err := Env(filepath.Join(t.TempDir(), "gone.yml"), "app", "A"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing file: %v", err)
	}
}

func TestUser(t *testing.T) {
	path := filepath.Join(t.TempDir(), "docker-compose.yml")
	for user, want := range map[string]string{`user: "501:20"`: "501:20", "user: 1000": "1000", "image: x": "", "user: ${U:-7}:7": "7:7"} {
		if err := os.WriteFile(path, []byte("services:\n  app:\n    "+user+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := User(path, "app"); err != nil || got != want {
			t.Errorf("%s: User() = %q, %v, want %q", user, got, err, want)
		}
	}
}
