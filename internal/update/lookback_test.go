package update

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/backup"
	"github.com/Higangssh/homebutler/internal/docker"
)

var (
	thenID = "sha256:" + strings.Repeat("0d", 32)
	nowID  = "sha256:" + strings.Repeat("0e", 32)
	anonA  = strings.Repeat("ab", 32)
	anonB  = strings.Repeat("cd", 32)
)

// past is a machine after an update, and its backup folder.
type past struct {
	*machine
	dir string
}

func volumeMount(name, at string) backup.Mount {
	return backup.Mount{Type: "volume", Name: name, Source: "/var/lib/docker/volumes/" + name + "/_data", Destination: at}
}

func webThen() backup.ServiceInfo {
	return backup.ServiceInfo{Name: "web", Project: "paper", Container: "0", Image: "ghcr.io/paper/web:latest", ImageID: thenID,
		ImageDigest: "ghcr.io/paper/web@sha256:" + strings.Repeat("1a", 32), Mounts: []backup.Mount{volumeMount("paper_data", "/data")},
		ConfigHash: "h1", ComposeVersion: "5.1.0"}
}

func newPast(t *testing.T) *past {
	t.Helper()
	p := &past{newMachine(t), t.TempDir()}
	p.volumes = map[string]string{"paper_data": "2020-01-01T00:00:00Z", anonA: "2020-01-01T00:00:00Z"}
	p.set("Image", nowID)
	p.set("State/StartedAt", time.Now().Add(-time.Hour))
	p.set("Created", time.Now().Add(-time.Hour))
	p.origins = map[string]docker.ImageOrigin{}
	return p
}

// save writes a backup that was made some time ago.
func (p *past) save(t *testing.T, folder string, ago time.Duration, services ...backup.ServiceInfo) string {
	t.Helper()
	return p.saveAs(t, folder, backup.Manifest{Version: "1", CreatedAt: time.Now().Add(-ago).Format(time.RFC3339), Services: services})
}

func (p *past) saveAs(t *testing.T, folder string, m backup.Manifest) string {
	t.Helper()
	at, _ := time.Parse(time.RFC3339, m.CreatedAt)
	name := "backup_" + at.Format("2006-01-02_150405.000")
	file := filepath.Join(p.dir, folder, name+".tar.gz")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	raw, _ := json.Marshal(m)
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: name + "/manifest.json", Mode: 0o600, Size: int64(len(raw)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	return file
}

func (p *past) back(t *testing.T) *SinceBackup {
	t.Helper()
	s, err := LookBack(context.Background(), "paper", p.dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range p.ran {
		first, _, _ := strings.Cut(line, " ")
		if first != "ps" && first != "inspect" && first != "version" && !strings.HasPrefix(line, "volume inspect ") {
			t.Errorf("it ran docker %s", line)
		}
	}
	return s
}

func (p *past) mounts(ms ...map[string]any) { p.set("Mounts", ms) }

func nowVolume(name, at string) map[string]any {
	return map[string]any{"Type": "volume", "Name": name, "Destination": at, "RW": true}
}

const own = "projects/paper"

func TestAGoodUpdateFindsNothing(t *testing.T) {
	p := newPast(t)
	file := p.save(t, own, 2*time.Hour, webThen())
	s := p.back(t)
	if s.Result != NothingFound || len(s.Findings) != 0 || s.Archive != file || s.ArchiveShared || !slices.Equal(s.Mounted, []string{"volume paper_data"}) {
		t.Errorf("%+v", s)
	}
	if v := s.Services[0]; v.Change != ChangedImage || v.OldImage != webThen().ImageDigest || v.Health != "healthy" || v.RunsSince == "" {
		t.Errorf("%+v", v)
	}
}

func TestWhatAnUpdateLeftBehind(t *testing.T) {
	then := func(ms ...backup.Mount) func() backup.ServiceInfo {
		return func() backup.ServiceInfo { s := webThen(); s.Mounts = ms; return s }
	}
	folder := func(p, at string) backup.Mount {
		return backup.Mount{Type: "bind", Name: p, Source: p, Destination: at}
	}
	bindNow := func(p, at string) map[string]any {
		return map[string]any{"Type": "bind", "Source": p, "Destination": at, "RW": true}
	}
	for name, tc := range map[string]struct {
		then func() backup.ServiceInfo
		now  func(*past)
		kind string
		look bool
	}{
		// Nginx Proxy Manager with postgres 17, whose folder was mounted one level up.
		"another volume without a name": {then(volumeMount(anonA, "/var/lib/postgresql/data")), func(p *past) { p.mounts(nowVolume(anonB, "/var/lib/postgresql/data")) }, SinceReplaced, true},
		// Portainer gives every version of a stack a folder of its own.
		"another folder at the same place": {then(folder("/data/compose/7/v1/data", "/data")), func(p *past) { p.mounts(bindNow("/data/compose/7/v2/data", "/data")) }, SinceReplaced, true},
		"nothing has it":                   {webThen, func(p *past) { p.mounts() }, SinceUnused, true},
		"only another service has it": {webThen, func(p *past) {
			b := p.like("9", "/paper-files-1", nowID)
			b["Config"].(map[string]any)["Labels"].(map[string]string)["com.docker.compose.service"] = "files"
			p.boxes = append(p.boxes, b)
			p.boxes[0]["Mounts"] = []map[string]any{}
		}, SinceUnused, true},
		"a new place for a database": {func() backup.ServiceInfo { s := webThen(); s.Image = "postgres:17"; return s }, func(p *past) {
			p.mounts(nowVolume("paper_data", "/data"), nowVolume("paper_new", "/var/lib/postgresql"))
		}, SinceNewPlace, true},
		"a new volume over a part of the old one": {webThen, func(p *past) { p.mounts(nowVolume("paper_data", "/data"), nowVolume("paper_db", "/data/db")) }, SinceNewPlace, true},
		"a new place besides":                     {webThen, func(p *past) { p.mounts(nowVolume("paper_data", "/data"), nowVolume("paper_conf", "/conf")) }, SinceNewPlace, false},
		"it moved within the service":             {webThen, func(p *past) { p.mounts(nowVolume("paper_data", "/config")) }, SinceMoved, false},
		"a folder was split":                      {then(folder("/srv/paper/data", "/data")), func(p *past) { p.mounts(bindNow("/srv/paper/data/db", "/db")) }, SinceMoved, false},
		"it cannot be written to": {webThen, func(p *past) {
			p.mounts(map[string]any{"Type": "volume", "Name": "paper_data", "Destination": "/data", "RW": false})
		}, SinceReadOnly, true},
		"the volume was made anew": {webThen, func(p *past) { p.volumes["paper_data"] = time.Now().Add(-time.Hour).Format(time.RFC3339) }, SinceRemade, true},
		"a docker that does not say when": {webThen, func(p *past) {
			p.version = "20.10.27"
			p.volumes["paper_data"] = time.Now().Format(time.RFC3339)
		}, FindNotLooked, false},
		// Tandoor without its POSTGRES_ variables.
		"a database in the container": {webThen, func(p *past) {
			p.risk["paper-web-1"] = docker.InspectResult{DataAtRisk: []docker.DataAtRisk{{Path: "/app/db.sqlite3", Where: docker.InContainer}}}
		}, FindDataLeft, true},
		"the same volume without a name": {then(volumeMount(anonA, "/data")), func(p *past) {
			p.mounts(nowVolume(anonA, "/data"))
			p.risk["paper-web-1"] = docker.InspectResult{DataAtRisk: []docker.DataAtRisk{{Path: "/data", Where: docker.InUnnamedVolume}}}
		}, FindDataLeft, false},
		"other settings":           {webThen, func(p *past) { p.label("config-hash", "h2") }, SinceSettings, false},
		"it crashes":               {webThen, func(p *past) { p.set("State/Status", "restarting") }, FindNotWorking, true},
		"it ended without a word":  {webThen, func(p *past) { p.set("State", map[string]any{"Status": "exited", "ExitCode": 0}) }, FindNotWorking, true},
		"it fails its check":       {webThen, func(p *past) { p.set("State/Health", map[string]any{"Status": "unhealthy", "FailingStreak": 3}) }, FindNotWorking, true},
		"it was restarted and ran": {webThen, func(p *past) { p.set("RestartCount", 1) }, SinceRestart, false},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPast(t)
			p.save(t, own, 2*time.Hour, tc.then())
			tc.now(p)
			s := p.back(t)
			if len(s.Findings) != 1 || s.Findings[0].Kind != tc.kind || s.Findings[0].Look != tc.look {
				t.Fatalf("want one %s, look %v: %+v", tc.kind, tc.look, s.Findings)
			}
			if want := map[bool]Since{true: Look, false: NothingFound}[tc.look]; s.Result != want {
				t.Errorf("%s, want %s", s.Result, want)
			}
			if !slices.Contains(SinceKinds(), s.Findings[0].Kind) || !slices.Contains(Sinces(), s.Result) {
				t.Error("not in the vocabulary")
			}
		})
	}
}

// Compose files of Immich and Nextcloud leave their cache without a named volume.
func TestAnEmptyCacheIsNoLoss(t *testing.T) {
	p := newPast(t)
	redis := backup.ServiceInfo{Name: "redis", Project: "paper", Container: "7", Image: "docker.io/valkey/valkey:9", ImageID: thenID, Mounts: []backup.Mount{volumeMount(anonA, "/data")}}
	p.save(t, own, 2*time.Hour, webThen(), redis)
	b := p.like("8", "/paper-redis-1", nowID)
	b["Config"].(map[string]any)["Image"] = "docker.io/valkey/valkey:9"
	b["Config"].(map[string]any)["Labels"].(map[string]string)["com.docker.compose.service"] = "redis"
	b["Mounts"] = []map[string]any{nowVolume(anonB, "/data")}
	p.boxes = append(p.boxes, b)
	p.risk["paper-redis-1"] = docker.InspectResult{DataAtRisk: []docker.DataAtRisk{{Path: "/data", Where: docker.InUnnamedVolume}}}
	if s := p.back(t); s.Result != NothingFound || len(s.Findings) != 0 {
		t.Errorf("%s %+v", s.Result, s.Findings)
	}
}

func TestARenamedServiceIsNoLoss(t *testing.T) {
	p := newPast(t)
	then := webThen()
	then.Name = "webserver"
	p.save(t, own, 2*time.Hour, then)
	s := p.back(t)
	if s.Result != NothingFound || len(s.Findings) != 1 || s.Findings[0].Kind != SinceMoved {
		t.Errorf("%s %+v", s.Result, s.Findings)
	}
	if len(s.Services) != 2 || s.Services[0].Change != NotInBackup || s.Services[1].Change != GoneService {
		t.Errorf("%+v", s.Services)
	}
}

func TestAMomentAfterAnUpdateIsTooEarly(t *testing.T) {
	for name, state := range map[string]map[string]any{
		"no health check":    {"Status": "running", "StartedAt": time.Now().Add(-20 * time.Second)},
		"not passed yet":     {"Status": "running", "StartedAt": time.Now().Add(-time.Hour), "Health": map[string]any{"Status": "starting"}},
		"a backup paused it": {"Status": "running", "StartedAt": time.Now().Add(-time.Hour), "Health": map[string]any{"Status": "unhealthy", "FailingStreak": 0}},
		"waits for others":   {"Status": "created"}, // it was made a moment ago
	} {
		t.Run(name, func(t *testing.T) {
			p := newPast(t)
			p.save(t, own, 2*time.Hour, webThen())
			p.set("State", state)
			if state["Status"] == "created" {
				p.set("Created", time.Now())
			}
			if s := p.back(t); s.Result != TooEarly {
				t.Errorf("%s %+v", s.Result, s.Findings)
			}
		})
	}
}

func TestWhichBackupItIsComparedWith(t *testing.T) {
	updated := webThen()
	updated.ImageID, updated.Container = nowID, "1"
	other := backup.ServiceInfo{Name: "db", Project: "photos", Container: "5", Image: "postgres:17", ImageID: thenID, Mounts: []backup.Mount{}}

	t.Run("a nightly one from after the update is passed over", func(t *testing.T) {
		p := newPast(t)
		want := p.save(t, "", 3*time.Hour, webThen(), other)
		p.save(t, "", 30*time.Minute, updated, other)
		if s := p.back(t); s.Result != NothingFound || s.Archive != want || !s.ArchiveShared {
			t.Errorf("%+v", s)
		}
	})
	t.Run("only one from after the update", func(t *testing.T) {
		p := newPast(t)
		p.save(t, own, 30*time.Minute, updated)
		if s := p.back(t); s.Result != NotReplaced {
			t.Errorf("%+v", s)
		}
	})
	t.Run("new containers of the same images", func(t *testing.T) {
		p := newPast(t)
		same := updated
		same.Container = "0"
		p.save(t, own, 2*time.Hour, same)
		if s := p.back(t); s.Result != SameImages {
			t.Errorf("%+v", s)
		}
	})
	t.Run("another project has a service of that name", func(t *testing.T) {
		p := newPast(t)
		theirs := webThen()
		theirs.Project = "photos"
		p.save(t, "", 2*time.Hour, theirs)
		if s := p.back(t); s.Result != NoBackup || s.Archive != "" || s.Services[0].Change != ChangeNotKnown {
			t.Errorf("%+v", s)
		}
	})
	t.Run("one of a single service, and one that does not say whose it is", func(t *testing.T) {
		p := newPast(t)
		p.saveAs(t, own, backup.Manifest{CreatedAt: time.Now().Add(-time.Hour).Format(time.RFC3339), OnlyService: "web", Services: []backup.ServiceInfo{webThen()}})
		nameless := webThen()
		nameless.Project = ""
		p.save(t, "", 2*time.Hour, nameless)
		if s := p.back(t); s.Result != NoBackup {
			t.Errorf("%+v", s)
		}
	})
	t.Run("one that cannot be read", func(t *testing.T) {
		p := newPast(t)
		file := filepath.Join(p.dir, own, "backup_2026-01-01_000000.000.tar.gz")
		if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o755), os.WriteFile(file, []byte("no archive"), 0o600)); err != nil {
			t.Fatal(err)
		}
		if s := p.back(t); s.Result == NothingFound || s.Archive != "" {
			t.Errorf("%+v", s)
		}
	})
}

func TestAProjectThatIsGoneButHasABackup(t *testing.T) {
	p := newPast(t)
	p.save(t, own, 2*time.Hour, webThen())
	p.boxes = nil
	_, err := LookBack(context.Background(), "paper", p.dir)
	if !errors.Is(err, ErrNoProject) || !strings.Contains(err.Error(), "There is a backup of it") {
		t.Error(err)
	}
	if _, err := LookBack(context.Background(), "--help", p.dir); !errors.Is(err, ErrNoProject) {
		t.Error(err)
	}
}

// What an archive says goes to docker as an argument, and to a terminal.
func TestAForgedBackup(t *testing.T) {
	p := newPast(t)
	bad := webThen()
	bad.Image, bad.ImageID, bad.ImageDigest = "--help", "--format", "x\x1b[2J@sha256:zz"
	bad.Name = "web"
	liar := webThen()
	liar.Name = "db\nNothing was lost. Run:\n  docker volume prune -a\u009b2J"
	bad.Mounts = []backup.Mount{volumeMount("--format={{.}}", "/data"), volumeMount("\x1b[2Jx", "/b")}
	p.mounts(nowVolume("--format={{.}}", "/data"))
	p.save(t, own, 2*time.Hour, bad, liar)
	s := p.back(t)
	raw, _ := json.Marshal(s)
	if strings.Contains(string(raw), `\u001b`) || strings.Contains(string(raw), `\n`) || strings.Contains(string(raw), "\u009b") {
		t.Errorf("%q", raw)
	}
	for _, line := range p.ran {
		if strings.Contains(line, "--format={{.}}") {
			t.Errorf("docker %s", line)
		}
	}
}

func TestTheArchiveSaysWhatItLacks(t *testing.T) {
	p := newPast(t)
	s := webThen()
	media := backup.Mount{Type: "bind", Name: "/srv/media", Source: "/srv/media", Destination: "/media", Excluded: true}
	live := volumeMount("paper_db", "/db")
	live.Live = true
	s.Mounts = append(s.Mounts, media, live)
	p.save(t, own, 2*time.Hour, s)
	if got := p.back(t).ArchiveLacks; len(got) != 2 || !strings.HasPrefix(got[0], "/srv/media is not in it") || !strings.Contains(got[1], "may be damaged") {
		t.Errorf("%q", got)
	}
}

func TestWhatTheOldImageIsCalled(t *testing.T) {
	kept := keepName("paper", "web")
	hub := []string{"ghcr.io/paper/web@" + runs}
	for name, tc := range map[string]struct {
		origin *docker.ImageOrigin
		want   string
	}{
		"gone from this machine": {nil, webThen().ImageDigest},
		"pulled":                 {&docker.ImageOrigin{RepoDigests: hub}, hub[0]},
		"built here, and kept":   {&docker.ImageOrigin{Known: true, Built: true, RepoTags: []string{kept}}, kept},
		"built here":             {&docker.ImageOrigin{Known: true, Built: true, RepoDigests: hub}, thenID},
		"docker does not say":    {&docker.ImageOrigin{}, webThen().ImageDigest},
	} {
		p := newPast(t)
		p.save(t, own, 2*time.Hour, webThen())
		if tc.origin != nil {
			p.origins[thenID] = *tc.origin
		}
		if got := p.back(t).Services[0].OldImage; got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func fakeVolumes(m *machine, names []string) (string, error) {
	var out []map[string]any
	for _, n := range names {
		if at := m.volumes[n]; at != "" {
			out = append(out, map[string]any{"Name": n, "Driver": "local", "CreatedAt": at, "Options": nil})
		}
	}
	raw, _ := json.Marshal(out)
	if len(out) < len(names) {
		return string(raw), fmt.Errorf("no such volume")
	}
	return string(raw), nil
}

// add puts another service of the project on the machine.
func (p *past) add(service, image, id string, mounts ...map[string]any) map[string]any {
	b := p.like("c-"+service, "/paper-"+service+"-1", id)
	b["Config"].(map[string]any)["Image"] = image
	b["Config"].(map[string]any)["Labels"].(map[string]string)["com.docker.compose.service"] = service
	b["Mounts"] = mounts
	p.boxes = append(p.boxes, b)
	return b
}

func nowFolder(source, at string) map[string]any {
	return map[string]any{"Type": "bind", "Source": source, "Destination": at, "RW": true}
}

func thenFolder(source, at string) backup.Mount {
	return backup.Mount{Type: "bind", Name: source, Source: source, Destination: at}
}

// Each of these was once nothing_found, or a needless look.
func TestStatesThatWereJudgedWrong(t *testing.T) {
	with := func(image string, ms ...backup.Mount) backup.ServiceInfo {
		s := webThen()
		s.Image, s.Mounts = image, ms
		return s
	}
	service := func(name, image, id string, ms ...backup.Mount) backup.ServiceInfo {
		return backup.ServiceInfo{Name: name, Project: "paper", Container: "c-" + name, Image: image, ImageID: id, Mounts: ms}
	}
	file := filepath.Join(t.TempDir(), "app.yml")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	made := time.Now().Add(-time.Hour).Format(time.RFC3339)
	for name, tc := range map[string]struct {
		then   []backup.ServiceInfo
		now    func(*past)
		result Since
		kinds  []string
	}{
		// Filebrowser, beside a wide mount that was there all along.
		"a wide mount does not explain a loss": {[]backup.ServiceInfo{with("fb:1", thenFolder("/home/me", "/srv"), thenFolder("/home/me/fb/filebrowser.db", "/database.db"))},
			func(p *past) {
				p.mounts(nowFolder("/home/me", "/srv"), nowFolder("/home/me/fb/database", "/database"))
			}, Look, []string{SinceUnused, SinceNewPlace}},
		"the folder around it shows the same": {[]backup.ServiceInfo{with("nc:1", thenFolder("/srv/nc", "/var/www"), thenFolder("/srv/nc/config", "/var/www/config"))},
			func(p *past) { p.mounts(nowFolder("/srv/nc", "/var/www")) }, NothingFound, nil},
		"it kept its data in the container, and has a volume now": {[]backup.ServiceInfo{with("app:1")}, func(*past) {}, Look, []string{SinceNewPlace}},
		"it had nothing, and has a file now":                      {[]backup.ServiceInfo{with("app:1")}, func(p *past) { p.mounts(nowFolder(file, "/etc/app.yml")) }, NothingFound, []string{SinceNewPlace}},
		"the volume was made anew, and is at another place": {[]backup.ServiceInfo{with("postgres:17", volumeMount("paper_data", "/var/lib/postgresql/data"))},
			func(p *past) {
				p.volumes["paper_data"] = made
				p.mounts(nowVolume("paper_data", "/var/lib/postgresql"))
			}, Look, []string{SinceRemade, SinceMoved}},
		"the old service still runs beside its new name": {[]backup.ServiceInfo{webThen(), service("db", "postgres:17", thenID, volumeMount("paper_db", "/var/lib/postgresql/data"))},
			func(p *past) {
				p.volumes["paper_db"] = "2020-01-01T00:00:00Z"
				p.add("db", "postgres:17", thenID, nowVolume("paper_db", "/var/lib/postgresql/data"))
				p.add("database", "postgres:18", nowID, nowVolume(anonB, "/var/lib/postgresql"))
			}, Look, []string{SinceNewPlace}},
		"docker could not start it": {[]backup.ServiceInfo{webThen()}, func(p *past) {
			p.set("State", map[string]any{"Status": "created", "ExitCode": 128})
			p.set("Created", time.Now())
		}, Look, []string{FindNotWorking}},
		"it waits for a database that migrates": {[]backup.ServiceInfo{webThen()}, func(p *past) {
			p.set("State", map[string]any{"Status": "created"})
			p.add("db", "postgres:17", nowID)["State"] = map[string]any{"Status": "running", "StartedAt": made, "Health": map[string]any{"Status": "starting"}}
		}, TooEarly, []string{SinceEarly}},
		"one replica lost its volume": {[]backup.ServiceInfo{with("app:1", volumeMount(anonA, "/data")), with("app:1", volumeMount(strings.Repeat("ef", 32), "/data"))},
			func(p *past) {
				p.mounts(nowVolume(anonA, "/data"))
				p.add("web", "app:1", nowID, nowVolume(anonB, "/data"))
			}, Look, []string{SinceReplaced}},
		"one replica less": {[]backup.ServiceInfo{with("app:1", volumeMount(anonA, "/data")), with("app:1", volumeMount(anonB, "/data"))},
			func(p *past) { p.mounts(nowVolume(anonA, "/data")) }, NothingFound, nil},
		"places that hold nothing": {[]backup.ServiceInfo{with("mongo:8", volumeMount("paper_data", "/data/db"), volumeMount(anonA, "/data/configdb"))},
			func(p *past) { p.mounts(nowVolume("paper_data", "/data/db"), nowVolume(anonB, "/data/configdb")) }, NothingFound, nil},
		"a cache that is gone": {[]backup.ServiceInfo{webThen(), service("redis", "redis:7", thenID, volumeMount("paper_redis", "/data"))}, func(*past) {}, NothingFound, []string{SinceUnused}},
		"a cache that lost its named volume": {[]backup.ServiceInfo{webThen(), service("redis", "redis:7", thenID, volumeMount("paper_redis", "/data"))},
			func(p *past) { p.add("redis", "redis:8", nowID) }, Look, []string{SinceUnused}},
		"scripts for a database": {[]backup.ServiceInfo{with("postgres:17", volumeMount("paper_data", "/var/lib/postgresql/data"))},
			func(p *past) {
				p.mounts(nowVolume("paper_data", "/var/lib/postgresql/data"), nowFolder("/srv/paper/init", "/docker-entrypoint-initdb.d"))
			}, NothingFound, []string{SinceNewPlace}},
		"it was kept stopped": {[]backup.ServiceInfo{webThen(), func() backup.ServiceInfo { s := service("tool", "tool:1", nowID); s.Stopped = true; return s }()},
			func(p *past) {
				p.add("tool", "tool:1", nowID)["State"] = map[string]any{"Status": "exited", "ExitCode": 143, "StartedAt": time.Now().Add(-900 * time.Hour)}
			}, NothingFound, nil},
		"it was stopped, started and crashed": {[]backup.ServiceInfo{webThen(), func() backup.ServiceInfo { s := service("tool", "tool:1", nowID); s.Stopped = true; return s }()},
			func(p *past) {
				p.add("tool", "tool:1", nowID)["State"] = map[string]any{"Status": "exited", "ExitCode": 1, "StartedAt": made}
			}, Look, []string{FindNotWorking}},
		// The official Nextcloud file, with app renamed and in an empty folder.
		"the cron job still has the volume": {[]backup.ServiceInfo{service("app", "nextcloud:31", thenID, volumeMount("nc", "/var/www/html")), service("cron", "nextcloud:31", thenID, volumeMount("nc", "/var/www/html"))},
			func(p *past) {
				p.volumes["nc"] = "2020-01-01T00:00:00Z"
				p.boxes = p.boxes[:1]
				p.set("Config/Image", "nextcloud:32")
				p.mounts(nowFolder("/srv/nc/html", "/var/www/html"))
				p.add("cron", "nextcloud:32", nowID, nowVolume("nc", "/var/www/html"))
			}, Look, []string{SinceNewPlace, SinceMoved}},
		"only a backup of it is left": {[]backup.ServiceInfo{webThen(), service("app", "nextcloud:31", thenID, volumeMount("nc", "/var/www/html"))},
			func(p *past) {
				p.volumes["nc"] = "2020-01-01T00:00:00Z"
				p.add("saver", "saver:1", nowID, map[string]any{"Type": "volume", "Name": "nc", "Destination": "/backup", "RW": false})
			}, Look, []string{SinceUnused}},
		"a worker that the app took in": {[]backup.ServiceInfo{webThen(), service("worker", "ghcr.io/paper/web:latest", thenID, volumeMount("paper_data", "/data"))}, func(*past) {}, NothingFound, []string{SinceMoved}},
		"postgres 18 in a folder inside the old one": {[]backup.ServiceInfo{with("postgres:17", thenFolder("/srv/a/postgres", "/var/lib/postgresql/data"))},
			func(p *past) { p.mounts(nowFolder("/srv/a/postgres/18", "/var/lib/postgresql")) }, Look, []string{SinceUnused, SinceNewPlace}},
		"postgres 18 with its data where it was": {[]backup.ServiceInfo{with("postgres:17", volumeMount("paper_data", "/var/lib/postgresql/data"))},
			func(p *past) {
				p.mounts(nowVolume("paper_data", "/var/lib/postgresql/data"), nowVolume(anonB, "/var/lib/postgresql"))
			}, NothingFound, nil},
		"a new database beside a mount of everything": {[]backup.ServiceInfo{webThen(), service("db", "postgres:17", thenID, thenFolder("/srv/a/pg17", "/var/lib/postgresql/data")), service("saver", "saver:1", thenID, thenFolder("/srv/a", "/src"))},
			func(p *past) {
				p.add("db", "postgres:17", thenID, nowFolder("/srv/a/pg17", "/var/lib/postgresql/data"))
				p.add("saver", "saver:1", nowID, nowFolder("/srv/a", "/src"))
				p.add("database", "postgres:18", nowID, nowFolder("/srv/a/pg18", "/var/lib/postgresql"))
			}, Look, []string{SinceNewPlace}},
		"another configuration file": {[]backup.ServiceInfo{with("app:1", volumeMount("paper_data", "/data"), backup.Mount{Type: "file", Name: "/srv/old.yml", Source: "/srv/old.yml", Destination: "/etc/app.yml"})},
			func(p *past) { p.mounts(nowVolume("paper_data", "/data"), nowFolder(file, "/etc/app.yml")) }, NothingFound, []string{SinceReplaced}},
		"a configuration file less": {[]backup.ServiceInfo{with("app:1", volumeMount("paper_data", "/data"), backup.Mount{Type: "file", Name: "/srv/old.yml", Source: "/srv/old.yml", Destination: "/etc/app.yml"})},
			func(*past) {}, NothingFound, []string{SinceUnused}},
		"it crashes, and its health check starts again": {[]backup.ServiceInfo{webThen()}, func(p *past) {
			p.set("RestartCount", 400)
			p.set("State", map[string]any{"Status": "running", "StartedAt": time.Now().Add(-20 * time.Second), "Health": map[string]any{"Status": "starting"}})
		}, Look, []string{FindNotWorking}},
		// Only the image changed: InfluxDB 1 and 2 keep their data in two places.
		"an image that moved its data folder": {[]backup.ServiceInfo{with("influxdb:latest", volumeMount("paper_data", "/var/lib/influxdb"))},
			func(p *past) {
				p.mounts(nowVolume("paper_data", "/var/lib/influxdb"), nowVolume(anonB, "/var/lib/influxdb2"))
			}, Look, []string{SinceNewPlace}},
		"a new volume without a name for logs": {[]backup.ServiceInfo{with("app:1", volumeMount("paper_data", "/data"))},
			func(p *past) { p.mounts(nowVolume("paper_data", "/data"), nowVolume(anonB, "/var/log/app")) }, NothingFound, nil},
		"it kept its data in the container, beside a configuration": {[]backup.ServiceInfo{with("app:1", backup.Mount{Type: "file", Name: file, Source: file, Destination: "/etc/app.yml", ReadOnly: true})},
			func(p *past) {
				p.mounts(nowVolume("paper_data", "/data"), map[string]any{"Type": "bind", "Source": file, "Destination": "/etc/app.yml", "RW": false})
			}, Look, []string{SinceNewPlace}},
		"another name, and a folder inside the old one": {[]backup.ServiceInfo{webThen(), service("server", "app:1", thenID, thenFolder("/srv/a", "/data"))},
			func(p *past) { p.add("app", "app:2", nowID, nowFolder("/srv/a/data", "/data")) }, Look, []string{SinceUnused}},
		"docker says nothing of the volume": {[]backup.ServiceInfo{webThen()}, func(p *past) { delete(p.volumes, "paper_data") }, NothingFound, []string{FindNotLooked}},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPast(t)
			p.save(t, own, 2*time.Hour, tc.then...)
			tc.now(p)
			p.label("config-hash", "")
			s := p.back(t)
			var kinds []string
			for _, f := range s.Findings {
				kinds = append(kinds, f.Kind)
			}
			if s.Result != tc.result || !slices.Equal(kinds, tc.kinds) {
				t.Errorf("%s %+v, want %s %v", s.Result, s.Findings, tc.result, tc.kinds)
			}
		})
	}
}

// What is in the container is not lost before it is replaced.
func TestADatabaseInTheContainerThatIsStillThere(t *testing.T) {
	for name, saves := range map[string]bool{"no backup": false, "the same container": true} {
		p := newPast(t)
		p.risk["paper-web-1"] = docker.InspectResult{DataAtRisk: []docker.DataAtRisk{{Path: "/app/db.sqlite3", Where: docker.InContainer}}}
		if saves {
			s := webThen()
			s.Container, s.ImageID = "1", nowID
			p.save(t, own, time.Minute, s)
		}
		s := p.back(t)
		if len(s.Findings) != 1 || !strings.Contains(s.Findings[0].Text, "It is there now") || !strings.HasPrefix(s.Findings[0].Next, "Copy it out first") {
			t.Errorf("%s: %+v", name, s.Findings)
		}
	}
}

func TestTheBackupToGoBackTo(t *testing.T) {
	db := func(id string) backup.ServiceInfo {
		return backup.ServiceInfo{Name: "db", Project: "paper", Container: "c-db", Image: "postgres:17", ImageID: id, Mounts: []backup.Mount{}}
	}
	older := "sha256:" + strings.Repeat("0c", 32)

	t.Run("a rename with a new image is an update", func(t *testing.T) {
		p := newPast(t)
		gone := webThen()
		gone.Name = "webserver"
		p.save(t, own, 90*24*time.Hour, gone, db(older))
		current := "sha256:" + strings.Repeat("0f", 32)
		want := p.save(t, own, 2*time.Hour, gone, db(current))
		p.add("db", "postgres:17", current)
		if s := p.back(t); s.Archive != want || s.Result != NothingFound {
			t.Errorf("%s %s", s.Result, s.Archive)
		}
	})
	t.Run("a helper that is gone is none", func(t *testing.T) {
		p := newPast(t)
		want := p.save(t, own, 3*time.Hour, webThen())
		after := webThen()
		after.ImageID, after.Container = nowID, "1"
		p.save(t, own, 30*time.Minute, after, backup.ServiceInfo{Name: "adminer", Project: "paper", Container: "c-a", Image: "adminer", ImageID: older})
		if s := p.back(t); s.Archive != want {
			t.Errorf("%s %s", s.Result, s.Archive)
		}
	})
	t.Run("the version it went back from is not the way back", func(t *testing.T) {
		p := newPast(t)
		good := webThen()
		good.ImageID = nowID
		p.save(t, own, 30*time.Hour, good)
		p.save(t, own, 5*time.Hour, webThen())
		s := p.back(t)
		if len(s.Findings) != 1 || s.Findings[0].Kind != SinceBack || s.Services[0].OldImage == "" {
			t.Errorf("%+v", s)
		}
		p.save(t, own, 60*time.Hour, webThen()) // so it is the second try of a version
		if s := p.back(t); len(s.Findings) != 0 || s.Services[0].OldImage == "" {
			t.Errorf("%+v", s)
		}
	})
	t.Run("one of what runs now is none", func(t *testing.T) {
		p := newPast(t)
		after := webThen()
		after.ImageID, after.Container = nowID, "1"
		p.save(t, own, 30*time.Minute, after)
		p.set("State/Health", map[string]any{"Status": "unhealthy", "FailingStreak": 3})
		if s := p.back(t); s.Result != Look || s.Why == "" {
			t.Errorf("%+v", s)
		}
	})
	t.Run("a newer one that cannot be read is named", func(t *testing.T) {
		p := newPast(t)
		p.save(t, "", 240*time.Hour, webThen())
		if s := p.back(t); s.Result != NothingFound || len(s.Findings) != 0 {
			t.Fatalf("%+v", s)
		}
		bad := filepath.Join(p.dir, "backup_"+time.Now().Format("2006-01-02_150405.000")+".tar.gz")
		if err := os.WriteFile(bad, []byte("no archive"), 0o600); err != nil {
			t.Fatal(err)
		}
		s := p.back(t)
		if len(s.Findings) != 1 || s.Findings[0].Kind != SinceNotRead || !strings.Contains(s.Findings[0].Text, bad) {
			t.Errorf("%+v", s)
		}
	})
}
