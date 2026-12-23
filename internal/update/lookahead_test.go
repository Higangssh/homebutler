package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/docker"
	"github.com/Higangssh/homebutler/internal/registry"
)

// machine is docker and the registries, as far as LookAhead asks them.
type machine struct {
	boxes   []map[string]any
	origins map[string]docker.ImageOrigin
	hub     map[string]string // the digest of each reference
	risk    map[string]docker.InspectResult
	hashes  string // docker compose config --hash
	images  string // docker compose config --images
	store   string
	volumes map[string]string // when each was made
	version string            // of docker
	ran     []string
	asked   []string
}

const (
	runs  = "sha256:aaaa"
	newer = "sha256:bbbb"
)

func newMachine(t *testing.T) *machine {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "compose.yaml")
	if err := os.WriteFile(file, []byte("services: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := &machine{
		boxes: []map[string]any{{
			"Id": "1", "Name": "/paper-web-1", "Image": "sha256:01d",
			"State": map[string]any{"Status": "running", "Health": map[string]any{"Status": "healthy"}},
			"Config": map[string]any{"Image": "ghcr.io/paper/web:latest", "Labels": map[string]string{
				"com.docker.compose.project": "paper", "com.docker.compose.service": "web",
				"com.docker.compose.project.config_files": file, "com.docker.compose.project.working_dir": dir,
				"com.docker.compose.version": "5.1.0", "com.docker.compose.config-hash": "h1"}},
			"Mounts": []map[string]any{{"Type": "volume", "Name": "paper_data", "Destination": "/data", "RW": true}},
		}},
		origins: map[string]docker.ImageOrigin{"sha256:01d": {RepoDigests: []string{"ghcr.io/paper/web@" + runs}}},
		hub:     map[string]string{"ghcr.io/paper/web:latest": newer},
		risk:    map[string]docker.InspectResult{},
		hashes:  "web h1\n",
		images:  "ghcr.io/paper/web:latest\n",
		store:   docker.StoreClassic,
		version: "29.1.0",
	}
	oldRun, oldOrigins, oldStore, oldResolve, oldInspect := runDocker, imageOrigins, imageStore, resolve, inspectOne
	t.Cleanup(func() {
		runDocker, imageOrigins, imageStore, resolve, inspectOne = oldRun, oldOrigins, oldStore, oldResolve, oldInspect
	})
	runDocker = func(_ context.Context, _ time.Duration, _ io.Reader, _ *os.File, args ...string) (string, error) {
		line := strings.Join(args, " ")
		m.ran = append(m.ran, line)
		switch {
		case strings.HasPrefix(line, "ps -a"):
			ids := ""
			for _, b := range m.boxes {
				ids += b["Id"].(string) + "\n"
			}
			return ids, nil
		case strings.HasPrefix(line, "inspect --type container"):
			raw, err := json.Marshal(m.boxes)
			return string(raw), err
		case line == "compose version --short":
			return "v5.1.0\n", nil
		case strings.HasSuffix(line, "config --hash *"):
			if m.hashes == "" {
				return "", errors.New("exit status 15: SEKRET is not a valid value")
			}
			return m.hashes, nil
		case strings.HasSuffix(line, "config --images"):
			return m.images, nil
		case strings.HasPrefix(line, "version "):
			return m.version + "\n", nil
		case strings.HasPrefix(line, "volume inspect "):
			return fakeVolumes(m, args[2:])
		}
		return "", fmt.Errorf("LookAhead ran docker %s", line)
	}
	imageOrigins = func([]string) (map[string]docker.ImageOrigin, error) { return m.origins, nil }
	imageStore = func() (string, error) { return m.store, nil }
	resolve = func(_ context.Context, ref registry.Ref) registry.Result {
		m.asked = append(m.asked, ref.String())
		if d := m.hub[ref.String()]; d != "" {
			return registry.Result{Outcome: registry.OutcomeDigest, Digest: d}
		}
		return registry.Result{Outcome: registry.OutcomeUnreachable, Reason: "no route"}
	}
	inspectOne = func(name string) (*docker.InspectResult, error) {
		r := m.risk[name]
		return &r, nil
	}
	return m
}

func (m *machine) set(path string, v any) {
	at := m.boxes[0]
	keys := strings.Split(path, "/")
	for _, k := range keys[:len(keys)-1] {
		at = at[k].(map[string]any)
	}
	at[keys[len(keys)-1]] = v
}

func (m *machine) label(name, v string) {
	m.boxes[0]["Config"].(map[string]any)["Labels"].(map[string]string)["com.docker.compose."+name] = v
}

// like is another container of the same service.
func (m *machine) like(id, name, image string) map[string]any {
	raw, _ := json.Marshal(m.boxes[0])
	var b map[string]any
	_ = json.Unmarshal(raw, &b)
	labels := map[string]string{}
	for k, v := range b["Config"].(map[string]any)["Labels"].(map[string]any) {
		labels[k] = v.(string)
	}
	b["Id"], b["Name"], b["Image"] = id, name, image
	b["Config"].(map[string]any)["Labels"] = labels
	return b
}

func (m *machine) look(t *testing.T) Outlook {
	t.Helper()
	out, err := LookAhead(t.Context(), "paper")
	if err != nil || len(out) != 1 {
		t.Fatalf("%v, %v", out, err)
	}
	return out[0]
}

func gaps(o Outlook) (kinds []string) {
	for _, f := range o.Findings {
		if f.Gap {
			kinds = append(kinds, f.Kind)
		}
	}
	return kinds
}

func has(o Outlook, kind string) bool {
	return slices.ContainsFunc(o.Findings, func(f OutlookFinding) bool { return f.Kind == kind })
}

func TestAnUpdateThatCanBeTakenBack(t *testing.T) {
	m := newMachine(t)
	o := m.look(t)
	if o.WayBack != WithBackup || len(o.Findings) != 0 {
		t.Fatalf("%s, %+v", o.WayBack, o.Findings)
	}
	if s := o.Services[0]; s.NewImage != AnotherImage || s.OldImage != "ghcr.io/paper/web@"+runs {
		t.Errorf("%+v", s)
	}
	if len(o.Data) != 1 || o.Data[0].Type != "volume" || o.Data[0].Source != "paper_data" || !slices.Equal(o.Data[0].Services, []string{"web"}) {
		t.Errorf("%+v", o.Data)
	}
	m.hub["ghcr.io/paper/web:latest"] = runs
	if s := m.look(t).Services[0]; s.NewImage != SameImage {
		t.Errorf("%+v", s)
	}
}

func TestWhatStandsInTheWay(t *testing.T) {
	other := map[string]any{"Id": "2", "Name": "/sync", "Image": "sha256:9", "State": map[string]any{"Status": "running"},
		"Config": map[string]any{"Image": "sync", "Labels": map[string]string{}}, "Mounts": []map[string]any{{"Type": "volume", "Name": "paper_data", "RW": true}}}
	for name, tc := range map[string]struct {
		do   func(*machine)
		want WayBack
		kind string
	}{
		"a database in the container": {func(m *machine) {
			m.risk["paper-web-1"] = docker.InspectResult{DataAtRisk: []docker.DataAtRisk{{Path: "/app/app.db", Where: docker.InContainer}}}
		}, Gaps, FindDataLeft},
		"docker diff refused": {func(m *machine) {
			m.risk["paper-web-1"] = docker.InspectResult{DataAtRiskError: "docker diff: forbidden"}
		}, NotKnown, FindNotLooked},
		"built here":          {func(m *machine) { m.origins["sha256:01d"] = docker.ImageOrigin{} }, Gaps, FindNoOldImage},
		"built here, says so": {func(m *machine) { m.origins["sha256:01d"] = docker.ImageOrigin{Known: true, Built: true} }, Gaps, FindNoOldImage},
		"pulled under another name": {func(m *machine) {
			m.origins["sha256:01d"] = docker.ImageOrigin{Known: true, PulledFrom: []string{"docker.io/someone/web"}, RepoDigests: []string{"ghcr.io/paper/web@" + runs}}
		}, Gaps, FindNoOldImage},
		"a store that does not tell a pull from a build": {func(m *machine) { m.store = docker.StoreContainerd }, NotKnown, FindNotLooked},
		"podman":                   {func(m *machine) { m.store = "" }, NotKnown, FindNotLooked},
		"not passed its check yet": {func(m *machine) { m.set("State/Health", map[string]any{"Status": "starting"}) }, NotKnown, FindNotLooked},
		"a backup paused it":       {func(m *machine) { m.set("State/Health", map[string]any{"Status": "unhealthy", "FailingStreak": 0}) }, NotKnown, FindNotLooked},
		"caught between two crashes": {func(m *machine) {
			m.set("RestartCount", 5)
			m.set("State/StartedAt", time.Now().Add(-10*time.Second))
		}, Gaps, FindNotWorking},
		"the second replica was built here": {func(m *machine) {
			m.origins["sha256:02"] = docker.ImageOrigin{}
			m.boxes = append(m.boxes, m.like("5", "/paper-web-2", "sha256:02"))
		}, Gaps, FindNoOldImage},
		"started by another Compose":                  {func(m *machine) { m.label("version", "2.40.0") }, WithBackup, FindFileNotRead},
		"started by another Compose and edited since": {func(m *machine) { m.label("version", "2.40.0"); m.images = "ghcr.io/paper/web:2\n" }, Gaps, FindFileChanged},
		"a service that is not in the file":           {func(m *machine) { m.hashes = "website h1\n" }, WithBackup, FindFileNotRead},
		"started from two folders": {func(m *machine) {
			b := m.like("5", "/paper-web-2", "sha256:01d")
			b["Config"].(map[string]any)["Labels"].(map[string]string)["com.docker.compose.project.working_dir"] = "/elsewhere"
			m.boxes = append(m.boxes, b)
		}, WithBackup, FindFileNotRead},
		"the whole disk": {func(m *machine) {
			m.set("Mounts", []map[string]any{{"Type": "bind", "Source": "/", "Destination": "/host", "RW": true}})
		}, Gaps, FindOtherMount},
		"the folder of every volume": {func(m *machine) {
			m.set("Mounts", []map[string]any{{"Type": "bind", "Source": "/var/lib/docker/volumes", "Destination": "/v", "RW": true}})
		}, Gaps, FindOtherMount},
		"a database of another project": {func(m *machine) {
			on := map[string]any{"Networks": map[string]any{"db": map[string]any{}, "bridge": map[string]any{}}}
			m.set("NetworkSettings", on)
			m.boxes = append(m.boxes, map[string]any{"Id": "6", "Name": "/shared-db", "Image": "sha256:8", "State": map[string]any{"Status": "running"},
				"Config": map[string]any{"Image": "postgres:16", "Labels": map[string]string{"com.docker.compose.project": "dbs"}}, "NetworkSettings": on})
		}, WithBackup, FindDatabaseElse},
		"no word of the image": {func(m *machine) { m.origins = nil }, NotKnown, FindNotLooked},
		"crash loop":           {func(m *machine) { m.set("State/Status", "restarting") }, Gaps, FindNotWorking},
		"unhealthy":            {func(m *machine) { m.set("State/Health", map[string]any{"Status": "unhealthy", "FailingStreak": 3}) }, Gaps, FindNotWorking},
		"stopped":              {func(m *machine) { m.set("State/Status", "exited") }, Gaps, FindNotWorking},
		"no health check":      {func(m *machine) { m.set("State/Health", nil) }, WithBackup, FindNoHealth},
		"edited since":         {func(m *machine) { m.hashes = "web h2\n" }, Gaps, FindFileChanged},
		"unreadable file":      {func(m *machine) { m.hashes = "" }, WithBackup, FindFileNotRead},
		"file of Portainer":    {func(m *machine) { m.label("project.config_files", "/data/compose/7/docker-compose.yml") }, WithBackup, FindFileNotRead},
		"shared data":          {func(m *machine) { m.boxes = append(m.boxes, other) }, WithBackup, FindDataShared},
		"a database's major version": {func(m *machine) {
			m.set("Config/Image", "postgres:alpine")
			m.origins["sha256:01d"] = docker.ImageOrigin{RepoDigests: []string{"postgres@" + runs}}
		}, WithBackup, FindMajorVersion},
		"a mount of another type": {func(m *machine) {
			m.set("Mounts", []map[string]any{{"Type": "cluster", "Name": "c", "Destination": "/c", "RW": true}})
		}, Gaps, FindOtherMount},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			tc.do(m)
			o := m.look(t)
			if o.WayBack != tc.want || !has(o, tc.kind) {
				t.Fatalf("%s with %+v, want %s with %s", o.WayBack, o.Findings, tc.want, tc.kind)
			}
			if tc.want == Gaps && !slices.Contains(gaps(o), tc.kind) {
				t.Errorf("%s is no gap: %+v", tc.kind, o.Findings)
			}
			for _, f := range o.Findings {
				if strings.Contains(f.Text+f.Next, "SEKRET") {
					t.Errorf("a finding repeats what compose said: %s", f.Text)
				}
				if !slices.Contains(FindKinds(), f.Kind) {
					t.Errorf("%s is not in the vocabulary", f.Kind)
				}
			}
		})
	}
}

func TestWhatIsNoFinding(t *testing.T) {
	for name, do := range map[string]func(*machine){
		"a job that is done": func(m *machine) {
			job := m.like("3", "/paper-init-1", "sha256:01d")
			job["State"] = map[string]any{"Status": "exited", "ExitCode": 0}
			m.boxes = append(m.boxes, job)
		},
		"the host's own files": func(m *machine) {
			m.set("Mounts", []map[string]any{{"Type": "bind", "Source": "/etc/localtime", "RW": true}, {"Type": "bind", "Source": "/nonexistent/docker.sock", "RW": true}})
		},
		"restarted long ago": func(m *machine) { m.set("RestartCount", 5); m.set("State/StartedAt", time.Now().Add(-time.Hour)) },
		"a database on the default bridge": func(m *machine) {
			on := map[string]any{"Networks": map[string]any{"bridge": map[string]any{}}}
			m.set("NetworkSettings", on)
			m.boxes = append(m.boxes, map[string]any{"Id": "6", "Name": "/db", "State": map[string]any{"Status": "running"}, "Config": map[string]any{"Image": "postgres:16", "Labels": map[string]string{}}, "NetworkSettings": on})
		},
		"a read-only mount": func(m *machine) {
			m.set("Mounts", []map[string]any{{"Type": "cluster", "Name": "c", "Destination": "/c"}, {"Type": "tmpfs", "RW": true}})
		},
		"docker compose run": func(m *machine) {
			m.boxes = append(m.boxes, map[string]any{"Id": "4", "Name": "/paper-run-1", "Image": "sha256:77", "State": map[string]any{"Status": "exited", "ExitCode": 3},
				"Config": map[string]any{"Image": "x", "Labels": map[string]string{"com.docker.compose.project": "paper", "com.docker.compose.service": "web", "com.docker.compose.oneoff": "True"}}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			do(m)
			if o := m.look(t); o.WayBack != WithBackup || len(o.Findings) != 0 {
				t.Errorf("%s, %+v", o.WayBack, o.Findings)
			}
		})
	}
}

// The containerd store takes the old image's name away when its tag is pulled
// again. Its ID is then what it was pulled by.
func TestTheOldImageKeepsANameAfterAPullByHand(t *testing.T) {
	m := newMachine(t)
	m.store = docker.StoreContainerd
	m.origins["sha256:01d"] = docker.ImageOrigin{Known: true, PulledFrom: []string{"ghcr.io/paper/web"}}
	if s := m.look(t).Services[0]; s.OldImage != "ghcr.io/paper/web@sha256:01d" || s.NewImage != AnotherImage {
		t.Errorf("%+v", s)
	}
}

func TestEveryProjectIsLookedAtWithoutAskingARegistry(t *testing.T) {
	m := newMachine(t)
	out, err := LookAhead(t.Context(), "")
	if err != nil || len(out) != 1 || out[0].Services[0].NewImage != ImageNotKnown || len(m.asked) != 0 {
		t.Errorf("%+v, %v, asked %v", out, err, m.asked)
	}
	m.boxes = nil
	if out, err := LookAhead(t.Context(), ""); err != nil || len(out) != 0 {
		t.Errorf("no containers: %v, %v", out, err)
	}
}

func TestANameThatIsNoProject(t *testing.T) {
	m := newMachine(t)
	for _, name := range []string{"paperless", "--undo", "-x", "Paper", "a b", "../x", "a\x1b[2J"} {
		_, err := LookAhead(t.Context(), name)
		if !errors.Is(err, ErrNoProject) || strings.Contains(err.Error(), "\x1b") {
			t.Errorf("%q: %v", name, err)
		}
	}
	for _, line := range m.ran {
		if strings.Contains(line, "undo") {
			t.Errorf("ran docker %s", line)
		}
	}
}

func TestTagsWithoutAMajorVersion(t *testing.T) {
	for image, want := range map[string]string{
		"postgres": "PostgreSQL", "docker.io/library/postgres:alpine": "PostgreSQL", "mariadb:lts": "MariaDB", "localhost:5000/mongo:latest": "MongoDB",
		"postgres:alpine3.22": "PostgreSQL", "mysql:lts-oraclelinux9": "MySQL", "tensorchord/postgres:latest-pg16": "",
		"postgres:16-alpine": "", "mysql:8": "", "postgres@" + runs: "", "nginx:latest": "", "tensorchord/pgvector:pg16": "",
	} {
		if got := databaseWithoutMajor(image); got != want {
			t.Errorf("%s: %q, want %q", image, got, want)
		}
	}
}

// The name an earlier look said to give closes the gap, and is what to go back to.
func TestAKeptNameIsAWayBack(t *testing.T) {
	m := newMachine(t)
	m.origins["sha256:01d"] = docker.ImageOrigin{Known: true, Built: true}
	kept := keepName("paper", "web")
	if o := m.look(t); !strings.HasSuffix(o.Findings[0].Next, " "+kept) {
		t.Fatalf("%+v", o.Findings)
	}
	m.origins["sha256:01d"] = docker.ImageOrigin{Known: true, Built: true, RepoTags: []string{"web:latest", kept}}
	if o := m.look(t); o.WayBack != WithBackup || o.Services[0].OldImage != kept || o.Services[0].NewImage != LocalImage {
		t.Errorf("%+v", o)
	}
	if _, err := registry.ParseReference(keepName("a_-", "My.Web_")); err != nil || keepName("a", "web") == keepName("b", "web") || keepName("a-b", "c") == keepName("a", "b-c") {
		t.Errorf("%s, %v", keepName("a_-", "My.Web_"), err)
	}
}

func TestAnImageNobodyKnowsIsNotAskedAbout(t *testing.T) {
	m := newMachine(t)
	m.store = docker.StoreContainerd
	if s := m.look(t).Services[0]; s.OldImage != "" || s.NewImage != ImageNotKnown || len(m.asked) != 0 {
		t.Errorf("%+v, asked %v", s, m.asked)
	}
}

func TestAPinnedImageIsItsOwnWayBack(t *testing.T) {
	m := newMachine(t)
	m.store = docker.StoreContainerd
	digest := "sha256:" + strings.Repeat("ab", 32)
	m.set("Config/Image", "ghcr.io/paper/web@"+digest)
	if o := m.look(t); o.WayBack != WithBackup || o.Services[0].NewImage != PinnedImage || o.Services[0].OldImage != "ghcr.io/paper/web@"+digest {
		t.Errorf("%+v", o)
	}
}

func TestHowComposeHasToBeCalled(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "paper")
	_ = os.Mkdir(dir, 0o700)
	one := []string{filepath.Join(dir, "compose.yaml")}
	if !plain("paper", dir, one) {
		t.Error("one file of the usual name needs nothing more")
	}
	if err := os.WriteFile(filepath.Join(dir, "compose.override.yaml"), nil, 0o600); err != nil || plain("paper", dir, one) {
		t.Error("an override that it was started without would be read", err)
	}
	for want, files := range map[bool][]string{
		true:  {"/srv/paper/docker-compose.yml", "/srv/paper/docker-compose.override.yml"},
		false: {"/srv/paper/compose.yaml", "/srv/paper/compose.prod.yaml"},
	} {
		if plain("paper", "/srv/paper", files) != want {
			t.Errorf("%v: want %v", files, want)
		}
	}
	if plain("docs", "/srv/paper", []string{"/srv/paper/compose.yaml"}) {
		t.Error("another project name needs -p")
	}
	m := newMachine(t) // its folder is not called paper
	if o := m.look(t); !strings.HasPrefix(o.Compose, "docker compose -p paper --project-directory ") {
		t.Errorf("%q", o.Compose)
	}
}
