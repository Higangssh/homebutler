package install

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// moment is one container as docker inspect gives it at one look.
type moment struct {
	status   string
	restarts int
	exit     int
}

// withContainers answers for an installed app whose services are at moments[0]
// at the first look, moments[1] at the second, and at the last one from then
// on, and makes the waits short. It returns the number of looks taken.
func withContainers(t *testing.T, services []string, moments ...map[string]moment) *int {
	t.Helper()
	looks := 0
	const id = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcd"
	withInstalledCompose(t, "uptime-kuma", fakeCompose{})
	dockerStdout = func(args ...string) (string, error) {
		now := moments[min(looks, len(moments)-1)]
		var lines []string
		switch {
		case args[0] == "compose" && args[3] == "config":
			return strings.Join(services, "\n"), nil
		case args[0] == "compose" && args[3] == "ps":
			for i, s := range services {
				if m, ok := now[s]; ok {
					b, _ := json.Marshal(map[string]string{"ID": fmt.Sprintf("%02x%s", i, id)[:12], "Service": s, "State": m.status})
					lines = append(lines, string(b))
				}
			}
			// A `compose run` somebody left behind is not the app.
			lines = append(lines, `{"ID":"ffffffffffff","Service":"`+services[0]+`","State":"exited","Labels":"com.docker.compose.oneoff=True"}`)
		case args[0] == "inspect":
			looks++
			for i, s := range services {
				if m, ok := now[s]; ok && strings.Contains(strings.Join(args, " "), fmt.Sprintf("%02x%s", i, id)[:12]) {
					lines = append(lines, fmt.Sprintf("%02x%s|/%s|%s|%d|2026-12-22T04:32:%02d.5Z|%d", i, id, s, m.status, m.restarts, m.restarts, m.exit))
				}
			}
		}
		return strings.Join(lines, "\n"), nil
	}
	shortWaits(t)
	return &looks
}

func shortWaits(t *testing.T) {
	t.Helper()
	f, l, p := settleFor, settleLimit, settlePoll
	settleFor, settleLimit, settlePoll = 40*time.Millisecond, time.Second, 2*time.Millisecond
	t.Cleanup(func() { settleFor, settleLimit, settlePoll = f, l, p })
}

func one(ms ...moment) []map[string]moment {
	var out []map[string]moment
	for _, m := range ms {
		out = append(out, map[string]moment{"app": m})
	}
	return out
}

func TestAnInstallIsCompleteOnlyOnceTheAppStaysUp(t *testing.T) {
	up := moment{status: "running"}
	tests := []struct {
		name     string
		services []string
		moments  []map[string]moment
		want     string // in the error, empty for none
		state    string
	}{
		{"stays up", []string{"app"}, one(up), "", ""},
		{"one restart and then up", []string{"app"}, one(up, moment{"restarting", 0, 1}, moment{"running", 1, 0}), "", ""},
		{"was crash-looping before and now stays up", []string{"app"}, one(moment{"running", 50, 0}), "", ""},
		// The first look is the one install used to go by.
		{"crash loop", []string{"app"}, one(up, moment{"running", 1, 0}, moment{"restarting", 2, 3}, moment{"restarting", 3, 3}), "did not stay up: restarting, 3 restarts, last exit code 3", "restarting"},
		{"seen between two crashes", []string{"app"}, one(up, moment{"running", 3, 0}), "did not stay up: restarting, 3 restarts", "restarting"},
		{"waiting out a long backoff", []string{"app"}, one(moment{"restarting", 9, 1}), "restarting, 9 restarts, last exit code 1", "restarting"},
		{"exited for good", []string{"app"}, one(up, moment{"exited", 0, 137}), "did not stay up: stopped, last exit code 137", "stopped"},
		{"only one of two services", []string{"web", "worker"}, []map[string]moment{
			{"web": up, "worker": up}, {"web": up, "worker": {"exited", 0, 1}},
		}, "did not stay up: worker exited, last exit code 1", "worker exited"},
		{"a service with no container", []string{"web", "worker"}, []map[string]moment{{"web": up}}, "worker missing", "worker missing"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			withContainers(t, tt.services, tt.moments...)
			err := settle(Registry["uptime-kuma"])
			if tt.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var notUp *NotUpError
			if !errors.As(err, &notUp) {
				t.Fatalf("got %v, want a NotUpError", err)
			}
			if !strings.Contains(err.Error(), tt.want) || notUp.State != tt.state {
				t.Errorf("got %q in state %q, want %q in %q", err, notUp.State, tt.want, tt.state)
			}
		})
	}
}

// Still running at the next look is not staying up: the run has to have lasted
// settleFor. It never does here, however slowly the test runs.
func TestARunShorterThanTheWaitIsNotComplete(t *testing.T) {
	up := moment{status: "running"}
	withContainers(t, []string{"app"}, one(up, up, up, moment{"running", 3, 0})...)
	settleFor, settleLimit = time.Hour, time.Hour
	var notUp *NotUpError
	if err := settle(Registry["uptime-kuma"]); !errors.As(err, &notUp) || notUp.Restarts != 3 {
		t.Errorf("got %v, want the 3 restarts that followed", err)
	}
}

// Nothing starts an exited container again, so there is nothing to wait for.
func TestAnExitedAppIsReportedAtOnce(t *testing.T) {
	looks := withContainers(t, []string{"app"}, one(moment{"exited", 0, 1})...)
	if err := settle(Registry["uptime-kuma"]); err == nil {
		t.Fatal("an exited app was called complete")
	}
	if *looks != 1 {
		t.Errorf("looked %d times", *looks)
	}
}

func TestAnAppThatCouldNotBeCheckedIsNotCalledComplete(t *testing.T) {
	withInstalledCompose(t, "uptime-kuma", fakeCompose{})
	shortWaits(t)
	dockerStdout = func(...string) (string, error) { return "", errors.New("cannot connect to the Docker daemon") }
	err := settle(Registry["uptime-kuma"])
	var notUp *NotUpError
	if !errors.As(err, &notUp) || notUp.State != "" || !strings.Contains(err.Error(), "could not be checked: cannot connect") {
		t.Errorf("got %v", err)
	}
}

// The app is left where uninstall and status find it.
func TestAnAppThatDoesNotStayUpIsStillInstalled(t *testing.T) {
	withContainers(t, []string{"app"}, one(moment{"exited", 0, 1})...)
	_, err := Install(Registry["uptime-kuma"], InstallOptions{})
	var notUp *NotUpError
	if !errors.As(err, &notUp) {
		t.Fatalf("got %v, want a NotUpError", err)
	}
	if notUp.Container != "app" || !strings.Contains(notUp.Issue(), "homebutler docker logs app") {
		t.Errorf("issue %q", notUp.Issue())
	}
	if _, ok := loadInstalled()["uptime-kuma"]; !ok || !Installed("uptime-kuma") {
		t.Error("the app is not on record as installed")
	}
}

func TestLogLinesCannotSteerTheTerminal(t *testing.T) {
	withInstalledCompose(t, "uptime-kuma", fakeCompose{})
	dockerCmd = func(...string) (string, error) { return "a\x1b[2J\rb\nc", nil }
	if got := (&NotUpError{Container: "x"}).Logs(); len(got) != 2 || got[0] != "a[2Jb" || got[1] != "c" {
		t.Errorf("%q", got)
	}
}

// The CLI prints its heading for the log only when there are lines under it.
func TestAnAppThatLoggedNothingHasNoLogLines(t *testing.T) {
	withInstalledCompose(t, "uptime-kuma", fakeCompose{})
	for _, out := range []string{"", " \n\n", "\x1b\r\n"} {
		dockerCmd = func(...string) (string, error) { return out, nil }
		if got := (&NotUpError{Container: "x"}).Logs(); len(got) != 0 {
			t.Errorf("%q gave %q", out, got)
		}
	}
}

// Gitea exits at once with USER_UID=0, which is what a root install gave it.
func TestARootInstallGivesGiteaAUserItRunsAs(t *testing.T) {
	saved := getuid
	t.Cleanup(func() { getuid = saved })
	getuid = func() int { return 0 }
	gitea, empty := Registry["gitea"], filepath.Join(t.TempDir(), "none-yet")

	if uid, gid, own := processUser(gitea, empty); uid != 1000 || gid != 1000 || !own {
		t.Errorf("a new install: %d:%d own=%v, want 1000:1000 and the folder", uid, gid, own)
	}
	// php-fpm in speedtest-tracker's image refuses to run as root too (#490).
	if uid, gid, own := processUser(Registry["speedtest-tracker"], empty); uid != 911 || gid != 911 || !own {
		t.Errorf("speedtest-tracker: %d:%d own=%v, want 911:911 and the folder", uid, gid, own)
	}
	// Other templates get what they always got.
	if uid, _, own := processUser(Registry["uptime-kuma"], empty); uid != 0 || own {
		t.Errorf("uptime-kuma: uid %d own=%v", uid, own)
	}
	if uid, _, own := processUser(Registry["filebrowser"], empty); uid != 0 || own {
		t.Errorf("filebrowser: uid %d own=%v; containerUser decides for it", uid, own)
	}

	// Data that is somebody's already stays theirs.
	data := t.TempDir()
	if err := os.Mkdir(filepath.Join(data, "gitea"), 0o755); err != nil {
		t.Fatal(err)
	}
	if me := os.Getuid(); me > 0 {
		if uid, _, own := processUser(gitea, data); uid != me || own {
			t.Errorf("existing data: uid %d own=%v, want its owner %d and no change", uid, own, me)
		}
	}

	getuid = func() int { return 501 }
	if uid, _, own := processUser(gitea, empty); uid != 501 || own {
		t.Errorf("not root: uid %d own=%v", uid, own)
	}
}
