package backup

import (
	"errors"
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
	// A link to a protected place, and a protected place that is a link itself.
	link, dotfiles := s.path("link"), s.path("dotfiles")
	if err := errors.Join(os.Symlink(home, link), os.Symlink("/etc", s.path("etc")), os.Mkdir(filepath.Join(home, ".config"), 0o755),
		os.MkdirAll(filepath.Join(dotfiles, "keys"), 0o755), os.Symlink(filepath.Join(dotfiles, "keys"), filepath.Join(home, ".ssh")),
		os.Symlink(filepath.Join(home, "Library"), s.path("agents"))); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(home, "Library"), 0o755); err != nil {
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
		link:                        "home folder",
		link + "/.config/systemd":   "hidden .config",
		link + "/.ssh":              "hidden .ssh",
		home + "/.ssh":              "hidden .ssh",
		dotfiles + "/keys/x":        "hidden .ssh",
		dotfiles:                    "hidden .ssh",
		s.path("etc/cron.d"):        "part of the system",
		s.path("agents/x"):          "Library",
		"/etc/localtime":            "own setting",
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
		// Whoever adds the flag by hand sees the place it allows.
		if at := "--allow-bind " + allowBindValue(m.LeadsTo); m.LeadsTo != "" && why != "own setting" && !strings.HasSuffix(m.Reason, at) {
			t.Errorf("%q: %s, want it to end in %s", p, m.Reason, at)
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
		"/run/media/alex/SSD/apps/x", "/home/alex/composer/data", "/home/alex/apps/x/binaries", "/srv/app/Library",
	} {
		if why := notAnAppsFolder(p); why != "" {
			t.Errorf("%s: %s", p, why)
		}
	}
	for _, p := range []string{
		"/", "/etc", "/ETC/cron.d", "/etc/localtime", "/usr/local/bin", "/lib64/x", "/var/run/docker.sock", "/var/lib/docker/volumes", "/srv", "/home", "/home/me", "/root", "/root/.ssh",
		"/private/etc/x", "/Library/LaunchDaemons", "/home/me/.homebutler/apps/gitea", "/home/me/.homebutler/apps/gitea/docker-compose.yml",
		"/home/me/.homebutler/apps/gitea/.env", "/srv/.homebutler/apps/gitea/data",
		"/home/me/.homebutler/apps/gitea/compose.yaml", "/home/me/.homebutler/apps/gitea/docker-compose.override.yml", "/home/me/.homebutler/apps/gitea/Docker-Compose.YML", "/srv/app/compose.yml",
		"/Users/alex/Library/LaunchAgents", "/Users/alex/Library", "/home/me/Library/x", "/Users/alex/Applications/x.app", "/home/alex/bin", "/opt/x/bin", "/opt/homebrew/bin", "/opt/homebrew/etc",
		"/var/lib/cloud/scripts/per-boot", "/var/lib/systemd", "/var/lib/dpkg/info", "/var/at/tabs", "/var/cron/tabs", "/private/var/at/tabs", "/private/var/spool/cron", "/private/tmp", "/private/var/root", "/run/x", "/u\u017fr/x",
	} {
		if notAnAppsFolder(p) == "" {
			t.Errorf("%s would be allowed by a copied command", p)
		}
	}
	if runtime.GOOS == "darwin" && notAnAppsFolder("/USERS/alex/library/launchagents") == "" {
		t.Error("macOS takes it for the Library too")
	}
	// Nobody should put that one back, so nothing says how.
	if why := (&notAllowed{"/etc/localtime", "/usr/share/zoneinfo/UTC"}).leftOut(); strings.Contains(why, "--allow-bind") {
		t.Errorf("/etc/localtime: %s", why)
	}
}

// A home folder that was moved to another disk is the same one by either name.
func TestAHomeBehindALinkIsStillAHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("paths of another kind")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, real := filepath.Join(dir, "home"), filepath.Join(dir, "disk", "me")
	if err := errors.Join(os.MkdirAll(real, 0o755), os.Symlink(real, home)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	for _, p := range []string{real, filepath.Dir(real), filepath.Join(real, "Library/LaunchAgents"), filepath.Join(real, ".homebutler/apps/gitea/compose.yaml")} {
		if notAnAppsFolder(p) == "" {
			t.Errorf("%s would be allowed by a copied command", p)
		}
	}
	for _, p := range []string{filepath.Join(real, "apps/paper"), filepath.Join(real, ".homebutler/apps/gitea/data")} {
		if why := notAnAppsFolder(p); why != "" {
			t.Errorf("%s: %s", p, why)
		}
	}
}

// The command allows the place a link leads to, by its own name, and the answer
// has both.
func TestTheCommandAllowsThePlaceALinkLeadsTo(t *testing.T) {
	s := newSite(t, map[string]map[string]string{"a": {"f": "1"}}, "a")
	useDocker(t)
	link := s.path("link")
	if err := os.Symlink(s.path("a"), link); err != nil {
		t.Skip(err)
	}
	s.pack(t, Manifest{Version: "1", Services: []ServiceInfo{{Name: "x", Mounts: []Mount{{Type: "bind", Name: link, Source: link, Payload: filepath.Base(payloadOf(s.path("a"), ""))}}}}})
	// Also when the folder the link is in was allowed.
	for _, allowed := range [][]string{nil, {s.path("other")}} {
		r, err := Restore(s.archive, RestoreOptions{AllowBind: allowed})
		if err != nil {
			t.Fatal(err)
		}
		if m := refusedAt(t, r, link); !m.NeedsAllowBind || m.LeadsTo != s.path("a") || !strings.HasSuffix(r.FinishCommand, " --allow-bind "+s.path("a")) {
			t.Errorf("command = %q, refused = %+v", r.FinishCommand, m)
		}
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
