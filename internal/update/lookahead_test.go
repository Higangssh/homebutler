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
	store   string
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
		store:   docker.StoreClassic,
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
		"built here":           {func(m *machine) { m.origins["sha256:01d"] = docker.ImageOrigin{} }, Gaps, FindNoOldImage},
		"built here, says so":  {func(m *machine) { m.origins["sha256:01d"] = docker.ImageOrigin{Known: true, Built: true} }, Gaps, FindNoOldImage},
		"no word of the image": {func(m *machine) { m.origins = nil }, NotKnown, FindNotLooked},
		"crash loop":           {func(m *machine) { m.set("State/Status", "restarting") }, Gaps, FindNotWorking},
		"unhealthy":            {func(m *machine) { m.set("State/Health", map[string]any{"Status": "unhealthy"}) }, Gaps, FindNotWorking},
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
			job := map[string]any{"Id": "3", "Name": "/paper-init-1", "Image": "sha256:01d", "State": map[string]any{"Status": "exited", "ExitCode": 0},
				"Config": map[string]any{"Image": "ghcr.io/paper/web:latest", "Labels": map[string]string{"com.docker.compose.project": "paper", "com.docker.compose.service": "init",
					"com.docker.compose.project.config_files": m.boxes[0]["Config"].(map[string]any)["Labels"].(map[string]string)["com.docker.compose.project.config_files"]}}}
			m.boxes = append(m.boxes, job)
		},
		"another version of Compose": func(m *machine) { m.label("version", "2.40.0"); m.hashes = "web h2\n" },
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
		"postgres:16-alpine": "", "mysql:8": "", "postgres@" + runs: "", "nginx:latest": "", "tensorchord/pgvector:pg16": "",
	} {
		if got := databaseWithoutMajor(image); got != want {
			t.Errorf("%s: %q, want %q", image, got, want)
		}
	}
}
