package backup

import (
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/util"
)

// asking is a site whose archive asks for these paths too, each with the data of
// the folder "a".
func asking(t *testing.T, s *site, paths ...string) {
	t.Helper()
	m := Manifest{Version: "1", Services: []ServiceInfo{{Name: "s0", Mounts: []Mount{{Type: "bind", Name: s.path("a"), Source: s.path("a")}}}}}
	payload := filepath.Base(payloadOf(s.path("a"), ""))
	for _, p := range paths {
		m.Services = append(m.Services, ServiceInfo{Name: "x", Mounts: []Mount{{Type: "bind", Name: p, Source: p, Payload: payload}}})
	}
	s.pack(t, m)
}

func refusedAt(t *testing.T, r *RestoreResult, target string) RefusedMount {
	t.Helper()
	i := slices.IndexFunc(r.Refused, func(m RefusedMount) bool { return m.Target == target })
	if i < 0 {
		t.Fatalf("%q was not refused: %+v", target, r.Refused)
	}
	return r.Refused[i]
}

// The folders are left out of a plain restore, and the answer has the whole
// command that brings them back: with what was asked for already.
func TestARestoreThatLeavesFoldersOutGivesTheCommandThatFinishesIt(t *testing.T) {
	s := twoSites(t)
	useDocker(t)
	r, err := Restore(s.archive, RestoreOptions{AllowBind: []string{s.path("a")}, NoKeep: true})
	if err != nil {
		t.Fatal(err)
	}
	want := "homebutler restore " + s.archive + " --allow-bind " + s.path("a") + " --allow-bind " + s.path("b") + " --no-keep"
	if strings.TrimPrefix(r.FinishCommand, "sudo ") != want {
		t.Errorf("command = %q\nwant      %q", r.FinishCommand, want)
	}
	if !r.Partial() || !refusedAt(t, r, s.path("b")).NeedsAllowBind {
		t.Errorf("result = %+v", r)
	}

	if r, err = s.restore(); err != nil || r.FinishCommand != "" || r.Partial() {
		t.Errorf("with everything allowed: %+v, %v", r, err)
	}
}

// What the archive asks for beside the apps' folders is not slipped into the
// command, and its reason says what it is.
func TestTheCommandAllowsNoPlaceAnAppDoesNotKeepDataIn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("paths of another kind")
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	s := newSite(t, map[string]map[string]string{"a": {"f": "1"}}, "a")
	useDocker(t)
	link := s.path("link")
	if err := os.Symlink(home, link); err != nil {
		t.Fatal(err)
	}
	bad := map[string]string{
		"/":                         "whole disk",
		"/usr/share/x":              "part of the system",
		"/boot/x":                   "part of the system",
		"/nowhere":                  "far more than one app",
		home:                        "home folder",
		filepath.Dir(home):          "home folder",
		"/Users/alex":               "home folder",
		"/Users/alex/.ssh":          "hidden .ssh",
		s.path(".config/systemd"):   "hidden .config",
		s.path("b\x1b[2K\rfine"):    "does not show",
		s.path("c") + "\u202egnp":   "does not show",
		link + "/data":              "resolves to",
		"/Users/alex/.homebutler/x": "hidden .homebutler",
	}
	asking(t, &s, slices.Collect(maps.Keys(bad))...)

	r, err := Restore(s.archive, RestoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if want := "homebutler restore " + s.archive + " --allow-bind " + s.path("a"); strings.TrimPrefix(r.FinishCommand, "sudo ") != want {
		t.Errorf("command = %q\nwant      %q", r.FinishCommand, want)
	}
	for p, why := range bad {
		m := refusedAt(t, r, p)
		if m.NeedsAllowBind || !strings.Contains(m.Reason, why) || !util.Shown(m.Reason) {
			t.Errorf("%q: %+v, want a reason with %q", p, m, why)
		}
	}
}

func TestWhatIsAnAppsFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("paths of another kind")
	}
	t.Setenv("HOME", "/home/me")
	for _, p := range []string{
		"/home/alex/apps/notes/data", "/srv/app", "/opt/stacks/x/data", "/mnt/user/appdata/plex", "/var/lib/plex", "/volume1/docker/app", "/root/docker/x",
		"/etcetera/app", "/libs/app", "/home/me/.homebutler/apps/gitea/data", "/Users/alex/.homebutler/apps/gitea/data",
	} {
		if why := notAnAppsFolder(p); why != "" {
			t.Errorf("%s: %s", p, why)
		}
	}
	for _, p := range []string{
		"/", "/etc", "/ETC/cron.d", "/etc/localtime", "/usr/local/bin", "/lib64/x", "/var/run/docker.sock", "/var/lib/docker/volumes", "/srv", "/home", "/home/me", "/root", "/root/.ssh",
		"/private/etc/x", "/Library/LaunchDaemons", "/home/me/.homebutler/apps/gitea", "/home/me/.homebutler/apps/gitea/docker-compose.yml",
		"/home/me/.homebutler/apps/gitea/.env", "/srv/.homebutler/apps/gitea/data",
	} {
		if notAnAppsFolder(p) == "" {
			t.Errorf("%s would be allowed by a copied command", p)
		}
	}
	// Nobody should put that one back, so nothing says how.
	if why := notAnAppsFolder("/etc/localtime"); strings.Contains(why, "--allow-bind") {
		t.Errorf("/etc/localtime: %s", why)
	}
}

func TestAFolderAllowsWhatIsInIt(t *testing.T) {
	s := newSite(t, map[string]map[string]string{"a": {"f": "1"}}, "a")
	useDocker(t)
	asking(t, &s, s.path("a-b"), s.path("a/in"), s.path("a/.hidden"))
	r, err := Restore(s.archive, RestoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if want := " --allow-bind " + s.path("a") + " --allow-bind " + s.path("a-b"); !strings.HasSuffix(r.FinishCommand, want) {
		t.Errorf("command = %q, want it to end in %q", r.FinishCommand, want)
	}
	// It comes back with the folder it is in, so it is not one that does not.
	if !refusedAt(t, r, s.path("a/.hidden")).NeedsAllowBind {
		t.Errorf("refused = %+v", r.Refused)
	}
}

func TestAServiceThatIsNotInTheArchiveIsAnsweredWithTheOnesThatAre(t *testing.T) {
	s := newSite(t, map[string]map[string]string{"a": {"f": "1"}}, "a")
	useDocker(t)
	restore := func(service string, services ...ServiceInfo) string {
		t.Helper()
		s.pack(t, Manifest{Version: "1", Services: services})
		_, err := Restore(s.archive, RestoreOptions{Service: service})
		if err == nil {
			t.Fatal("no error")
		}
		return err.Error()
	}
	redis, vault := ServiceInfo{Name: "redis", Project: "notes"}, ServiceInfo{Name: "vaultwarden", Project: "passwords"}
	for _, c := range []struct{ got, want string }{
		{restore("nots", redis, vault), `service "nots" not found in backup archive; it has notes/redis, passwords/vaultwarden. --service takes the part after the slash`},
		{restore("notes", redis, vault), `service "notes" not found in backup archive. That is a project in it, and --service takes a service of its Compose file: redis`},
		{restore("notes", ServiceInfo{Name: "redis"}, ServiceInfo{Name: "a\x1b[2J\nb"}), `service "notes" not found in backup archive; it has redis, a?[2J?b`},
	} {
		if c.got != c.want {
			t.Errorf("got  %s\nwant %s", c.got, c.want)
		}
	}
}

func TestABackupListsTheFoldersARestoreHasToBeAllowed(t *testing.T) {
	data := t.TempDir()
	own, theirs, media := filepath.Join(data, "own"), filepath.Join(data, "theirs"), filepath.Join(data, "media")
	for _, dir := range []string{own, theirs, media} {
		writeFile(t, filepath.Join(dir, "f"), "hello")
	}
	composeDocker(t, nil,
		composeContainer{project: "app", service: "web", running: true, mounts: []Mount{bind(own, "/own"), bind(theirs, "/data"), bind(media, "/m"), bind("/etc/hosts", "/etc/hosts")}},
		composeContainer{project: "app", service: "job", running: true, mounts: []Mount{bind(theirs, "/data")}})
	res, err := Run(t.TempDir(), Options{AppData: []string{own}, Exclude: []string{media}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.NeedsAllowBind, []string{theirs}) {
		t.Errorf("needs --allow-bind = %q, want only %s", res.NeedsAllowBind, theirs)
	}
}

func TestABackupSaysWhichPausedContainerHasAHealthCheck(t *testing.T) {
	checked, plain := app("p", "vault", "a"), app("p", "web", "b")
	checked.healthCheck = true
	s := newStillTest(t, checked, plain)
	users, err := s.job.inspectContainers([]string{checked.id, plain.id})
	if err != nil {
		t.Fatal(err)
	}
	held := &still{job: s.job}
	held.pause(users)
	held.resume()
	if len(held.spent) != 2 || held.spent[0].HealthCheck != (held.spent[0].Container == "vault") || held.spent[0].HealthCheck == held.spent[1].HealthCheck {
		t.Errorf("paused = %+v", held.spent)
	}
}
