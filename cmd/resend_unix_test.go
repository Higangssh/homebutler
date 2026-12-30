//go:build unix

package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/notify"
)

// The commands that send alerts, run for real against a webhook that takes a
// late alert and refuses every other: what an earlier run kept goes out, and
// what is refused now is kept and said.
func TestAlertsAreKeptAndSentLateByTheCommandsThatSendThem(t *testing.T) {
	if testing.Short() {
		t.Skip("starts homebutler")
	}
	for args, sources := range map[string][]string{
		"watch start --interval 5s":    {"alerts", "watch"},
		"alerts --watch --interval 5s": {"alerts"},
	} {
		t.Run(args, func(t *testing.T) {
			t.Parallel()
			var mu sync.Mutex
			late, refused := 0, map[string]int{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var p notify.WebhookPayload
				_ = json.NewDecoder(r.Body).Decode(&p)
				mu.Lock()
				defer mu.Unlock()
				if p.Late && p.Name == "earlier" {
					late++
					return
				}
				if !p.Late {
					refused[p.Source]++
				}
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			defer srv.Close()

			home, bin := t.TempDir(), t.TempDir()
			waiting := filepath.Join(home, ".homebutler", "notify", "waiting")
			at, err := json.Marshal(time.Now().Add(-time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(waiting, "1-webhook-1.json"),
				`{"channel":"webhook","event":{"source":"alerts","name":"earlier","status":"critical","time":`+string(at)+`},"kept_at":`+string(at)+`}`)
			writeFile(t, filepath.Join(home, ".homebutler", "watch", "targets.json"),
				`[{"container":"web","kind":"pm2","added_at":"2026-01-01T00:00:00Z"}]`)
			// Every look finds one more restart.
			writeFile(t, filepath.Join(bin, "pm2"), "#!/bin/sh\necho x >> "+bin+"/n\n"+
				`echo "[{\"name\":\"web\",\"pm2_env\":{\"restart_time\":$(wc -l < `+bin+`/n),\"status\":\"online\"}}]"`+"\n")
			writeFile(t, filepath.Join(bin, "docker"), "#!/bin/sh\nexit 1\n")
			for _, name := range []string{"pm2", "docker"} {
				if err := os.Chmod(filepath.Join(bin, name), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			channel := "notify:\n  webhook:\n    url: " + srv.URL + "\n"
			configPath := filepath.Join(t.TempDir(), "config.yaml")
			writeFile(t, configPath, channel+"watch:\n  notify:\n    enabled: true\n    notify_on: all\nalerts:\n  memory: 1\n  sustain: 0s\n")
			if strings.HasPrefix(args, "alerts") {
				// The one place this command reads rules from.
				writeFile(t, filepath.Join(home, ".homebutler", "alerts.yaml"),
					channel+"rules:\n  - {name: space, metric: memory, threshold: 1, action: notify}\n")
			}

			helper := exec.Command(os.Args[0], "-test.run=^TestHelperWatchStart$")
			helper.Env = append(os.Environ(), "HOMEBUTLER_TEST_WATCH_START=1", "HOMEBUTLER_TEST_ARGS="+args,
				"HOME="+home, "HOMEBUTLER_CONFIG="+configPath, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
				"DOCKER_HOST=unix:///nonexistent/docker.sock")
			var out strings.Builder
			helper.Stdout, helper.Stderr = &out, &out
			if err := helper.Start(); err != nil {
				t.Fatal(err)
			}
			exited := make(chan error, 1)
			go func() { exited <- helper.Wait() }()
			seen := func() bool {
				mu.Lock()
				defer mu.Unlock()
				for _, source := range sources {
					if refused[source] == 0 {
						return false
					}
				}
				return late > 0
			}
			for deadline := time.Now().Add(30 * time.Second); !seen() && time.Now().Before(deadline); {
				time.Sleep(20 * time.Millisecond)
			}
			if err := helper.Process.Signal(syscall.SIGTERM); err != nil {
				t.Error(err)
			}
			select {
			case <-exited:
			case <-time.After(30 * time.Second):
				_ = helper.Process.Kill()
				<-exited
				t.Error("did not stop")
			}

			mu.Lock()
			defer mu.Unlock()
			if late != 1 {
				t.Errorf("the earlier alert arrived %d times, want 1", late)
			}
			n := 0
			for _, source := range sources {
				if refused[source] == 0 {
					t.Errorf("no alert of %s was sent", source)
				}
				n += refused[source]
			}
			if files, _ := filepath.Glob(filepath.Join(waiting, "*.json")); len(files) != n {
				t.Errorf("%d alerts are kept, want %d", len(files), n)
			}
			if said := strings.Count(out.String(), "→ notify error: webhook: returned status 503; kept, and sent once it works"); said != n {
				t.Errorf("%d failures were said, want %d", said, n)
			}
			if t.Failed() {
				t.Log(out.String())
			}
		})
	}
}
