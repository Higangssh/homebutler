package testhome

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// OneAppDocker puts a docker on PATH that has one running compose service, web,
// with one folder that it writes to. pauses returns what was paused and resumed
// since the last time it was asked.
func OneAppDocker(t *testing.T) (pauses func() string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as docker")
	}
	bin, data := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(data, "f"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(bin, "log")
	inspect := `[{"Id":"c1","Name":"/app-web-1","State":{"Running":true,"Status":"running","StartedAt":"2026-12-01T00:00:00Z"},` +
		`"Config":{"Image":"app:1","Labels":{"com.docker.compose.service":"web","com.docker.compose.oneoff":"False"}},` +
		`"Mounts":[{"Type":"bind","Source":"` + data + `","Destination":"/data","RW":true}]}]`
	script := `#!/bin/sh
case "$1 $2" in
"compose ls") echo '[{"Name":"app","Status":"running(1)","ConfigFiles":""}]' ;;
"ps --all") echo 'app-web-1|c1|False' ;;
"ps -q") echo c1 ;;
"ps -a") ;;
"inspect --type") if [ "$4" = --format ]; then echo 'c1|paused|2026-12-01T00:00:00Z'; else echo ' ` + inspect + `'; fi ;;
"events "*) echo pause ;;
"inspect "*) echo '` + inspect + `' ;;
"pause "*|"unpause "*) echo "$*" >>'` + log + `' ;;
"volume inspect") echo '[]' ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("DOCKER_HOST", "unix:///nowhere") // not the one on this machine
	return func() string {
		said, _ := os.ReadFile(log)
		_ = os.Remove(log)
		return strings.ReplaceAll(strings.TrimSpace(string(said)), "\n", ", ")
	}
}
