package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/util"
)

// drillDocker puts a docker on PATH that is this script's case arms, and writes
// down what it is asked. Helper containers use it as well.
func drillDocker(t *testing.T, script string) (calls func() string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as docker")
	}
	bin := t.TempDir()
	log := filepath.Join(bin, "log")
	text := "#!/bin/sh\necho \"$*\" >>'" + log + "'\ncase \"$1 $2\" in\n" + script + "\nesac\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	saved := execDocker
	execDocker = runDocker
	t.Cleanup(func() { execDocker = saved })
	return func() string {
		data, _ := os.ReadFile(log)
		return string(data)
	}
}

// drillArchiveWith is an archive of one service whose volume holds these files.
func drillArchiveWith(t *testing.T, svc ServiceInfo, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	root := filepath.Join(dir, "backup_2026-04-05_1200")
	data := tree(t, filepath.Join(dir, "data"), files)
	svc.Mounts = []Mount{volume("data", "/data")}
	manifest, err := json.Marshal(Manifest{Version: "1", Services: []ServiceInfo{svc}})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, "manifest.json"), string(manifest))
	if err := os.MkdirAll(filepath.Join(root, "volumes"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"czf", filepath.Join(root, "volumes", "data.tar.gz"), "-C", data, "."},
		{"czf", root + ".tar.gz", "-C", dir, filepath.Base(root)},
	} {
		if _, err := util.RunCmd("tar", args...); err != nil {
			t.Fatal(err)
		}
	}
	return root + ".tar.gz"
}

func TestABackupRecordsWhichImageTheDataIsOf(t *testing.T) {
	const digest = "@sha256:e7642ac3e515e24afb33f63eb6a21f3326e4c0ae6110129f5ef206ee48502c93"
	saved := execDocker
	t.Cleanup(func() { execDocker = saved })
	execDocker = func(_ context.Context, _ io.Reader, args ...string) (string, error) {
		if got := strings.Join(args[4:], " "); got != "sha256:a sha256:b sha256:gone" {
			t.Errorf("asked for %q, want each image once", got)
		}
		return `sha256:a ["mirror.example/app` + digest + `","app` + digest + `"]` + "\n" + `sha256:b null`, errors.New("exit status 1: No such image: sha256:gone")
	}
	var list []container
	for _, c := range [][2]string{{"app:1", "sha256:a"}, {"app:1", "sha256:a"}, {"built-here", "sha256:b"}, {"x", "sha256:gone"}, {"y", ""}} {
		list = append(list, container{ServiceInfo: ServiceInfo{Image: c[0], ImageID: c[1]}})
	}
	recordImages(context.Background(), list)
	for i, want := range []string{"app" + digest, "app" + digest, "", "", ""} {
		if list[i].ImageDigest != want {
			t.Errorf("container %d: digest %q, want %q", i, list[i].ImageDigest, want)
		}
	}
}

func TestADrillRunsTheImageTheBackupWasTakenFrom(t *testing.T) {
	const digest = "gitea/gitea@sha256:e7642ac3e515e24afb33f63eb6a21f3326e4c0ae6110129f5ef206ee48502c93"
	id := "sha256:" + fullID("a")
	exact := ServiceInfo{Name: "gitea", Image: "gitea/gitea:1", ImageID: id, ImageDigest: digest}
	built := ServiceInfo{Name: "gitea", Image: "gitea/gitea:1", ImageID: id}
	// Archives that somebody else wrote.
	forged := ServiceInfo{Name: "gitea", Image: "gitea/gitea:1", ImageID: id, ImageDigest: strings.Replace(digest, "e764", "0000", 1)}
	named := ServiceInfo{Name: "gitea", Image: "gitea/gitea:1", ImageID: "nginx:1", ImageDigest: "--help@" + digest[len("gitea/gitea@"):]}
	old := ServiceInfo{Name: "gitea", Image: "gitea/gitea:1"}
	for name, tc := range map[string]struct {
		svc               ServiceInfo
		here, pullable    string
		runs, named, note string
	}{
		"still here":             {exact, id, "", id, digest, ""},
		"pulled by its digest":   {exact, "gitea/gitea:1", digest, digest, digest, ""},
		"digest is gone":         {exact, "gitea/gitea:1", "", "gitea/gitea:1", "gitea/gitea:1", "could not be pulled"},
		"built here, and gone":   {built, "gitea/gitea:1", "", "gitea/gitea:1", "gitea/gitea:1", "is not here any more"},
		"another image's digest": {forged, id, "", id, id, ""},
		"another image's name":   {named, "gitea/gitea:1", "", "gitea/gitea:1", "gitea/gitea:1", "does not say which build"},
		"an archive of 1.15.0":   {old, "", "gitea/gitea:1", "gitea/gitea:1", "gitea/gitea:1", "does not say which build"},
		"nothing can be pulled":  {old, "", "", "", "gitea/gitea:1", "does not say which build"},
	} {
		t.Run(name, func(t *testing.T) {
			calls := drillDocker(t, `"image inspect") [ "$5" = "`+tc.here+`" ] || { echo "No such image: $5" >&2; exit 1; }; echo '["`+digest+`"]' ;;
"pull "*) [ "$2" = "`+tc.pullable+`" ] || { echo "pull access denied" >&2; exit 1; } ;;
"run -d") exit 1 ;;`)
			result, err := RunDrill("gitea", DrillOptions{Archive: drillArchiveWith(t, tc.svc, map[string]string{"f": "x"})})
			if err != nil {
				t.Fatal(err)
			}
			var ran string
			for _, line := range strings.Split(calls(), "\n") {
				if !strings.HasPrefix(line, "run -d") {
					continue
				}
				ran = line[strings.LastIndex(line, " ")+1:]
				// Reachable from this machine only, and marked for the next
				// drill to remove if this one is killed.
				if !strings.Contains(line, " -p 127.0.0.1:"+result.HealthPort+":3000 ") || !strings.Contains(line, "--label homebutler.helper=drill") {
					t.Errorf("docker %s", line)
				}
			}
			if ran != tc.runs || result.Image != tc.named {
				t.Errorf("ran %q and named %q, want %q and %q", ran, result.Image, tc.runs, tc.named)
			}
			if said := strings.Join(result.Warnings, "\n"); (said == "") != (tc.note == "") || !strings.Contains(said, tc.note) {
				t.Errorf("warnings %q, want %q", said, tc.note)
			}
			if !strings.Contains(result.String(), tc.note) {
				t.Errorf("not shown:\n%s", result)
			}
		})
	}
}

func TestDrillAllNamesWhatItDidNotDrill(t *testing.T) {
	drillDocker(t, `"network create") exit 1 ;;`)
	archive := createDrillArchive(t, []ServiceInfo{{Name: "gitea", Image: "g:1"}, {Name: "postgres", Image: "p:1"}, {Name: "gitea", Image: "g:2"}})
	report, err := RunDrillAll(DrillOptions{Archive: archive})
	if err != nil {
		t.Fatal(err)
	}
	if report.Total != 1 || len(report.NotDrilled) != 2 || report.NotDrilled[0].Service != "postgres" || !strings.Contains(report.NotDrilled[1].Reason, "another service of this name") {
		t.Errorf("report %+v", report)
	}
	if out := report.String(); !strings.Contains(out, "Not drilled:\n    postgres — there is no health check for it") {
		t.Errorf("not shown:\n%s", out)
	}
	if _, err := RunDrillAll(DrillOptions{Archive: createDrillArchive(t, []ServiceInfo{{Name: "postgres"}})}); err == nil || !strings.Contains(err.Error(), "postgres") {
		t.Errorf("err = %v, want it to name postgres", err)
	}
}

// What SQLite says about a database, on the way through a drill.
func TestADrillChecksTheDatabasesInTheData(t *testing.T) {
	const db = "SQLite format 3\x00rest"
	for name, tc := range map[string]struct {
		files   map[string]string
		out     string
		offline bool
		damaged string
		warning string
	}{
		"sound":                             {map[string]string{"gitea.db": db, "notes.txt": "SQLite"}, " ok\n\n@@ 0 0", false, "", ""},
		"torn":                              {map[string]string{"gitea.db": db}, " *** in database main ***\n Freelist: size is 2 but should be 1\n\n@@ 0 0", false, "data/gitea.db (Freelist: size is 2 but should be 1)", ""},
		"torn, and SQLite gave up":          {map[string]string{"gitea.db": db}, " *** in database main ***\n Tree 9 page 9: btreeInitPage() returns error code 11\n Tree 9 page 10: btreeInitPage() returns error code 11\n Error in 3rd command line argument: database disk image is malformed\n\n@@ 0 1", false, "data/gitea.db (Tree 9 page 9", ""},
		"torn, and then a full disk":        {map[string]string{"gitea.db": db}, " Tree 9 page 9: btreeInitPage() returns error code 11\n Error in 3rd command line argument: disk I/O error\n\n@@ 0 1", false, "data/gitea.db (Tree 9 page 9", ""},
		"SQLite was killed":                 {map[string]string{"gitea.db": db}, "\n@@ 0 137", false, "", "was not checked: SQLite ended with status 137"},
		"no memory":                         {map[string]string{"gitea.db": db}, " Error in 3rd command line argument: out of memory\n\n@@ 0 1", false, "", "was not checked"},
		"malformed":                         {map[string]string{"gitea.db": db}, " Error: stepping, database disk image is malformed (11)\n\n@@ 0 11", false, "malformed", ""},
		"put aside":                         {map[string]string{"gitea.db.old": db}, " Tree 2 page 5: btreeInitPage() returns error code 11\n\n@@ 0 0", false, "", "gitea.db.old is a damaged"},
		"rows its own rules would not take": {map[string]string{"gitea.db": db}, " NULL value in user.name\n CHECK constraint failed in user\n TEXT value in user.age\n\n@@ 0 0", false, "", ""},
		"a SQLite of its own":               {map[string]string{"gitea.db": db}, " Error: in prepare, unknown tokenizer: collating\n\n@@ 0 1", false, "", "gitea.db was not checked: Error: in prepare, unknown tokenizer"},
		"a schema it does not know":         {map[string]string{"gitea.db": db}, " Error: malformed database schema (x) - near STRICT: syntax error (11)\n\n@@ 0 11", false, "", "was not checked"},
		"cut short":                         {map[string]string{"a.db": db, "b.db": db}, " ok\n\n@@ 0 0", false, "", "data/b.db and what comes after it were not checked"},
		"offline":                           {map[string]string{"gitea.db": db}, "", true, "", "were not checked: the program for it could not be fetched"},
		"no database":                       {map[string]string{"f": "x"}, "", true, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "out")
			writeFile(t, out, tc.out+"\n")
			fetch := ":"
			if tc.offline {
				fetch = "echo 'no route to host' >&2; exit 1"
			}
			calls := drillDocker(t, `"run --rm") case "$*" in *:/data*) cat "`+out+`" ;; *) `+fetch+` ;; esac ;;
"run -d") exit 1 ;;`)
			result, err := RunDrill("gitea", DrillOptions{Archive: drillArchiveWith(t, ServiceInfo{Name: "gitea", Image: "g", ImageID: "sha256:" + fullID("a")}, tc.files)})
			if err != nil {
				t.Fatal(err)
			}
			if (tc.damaged == "" && !strings.HasPrefix(result.Error, "boot failed")) || !strings.Contains(result.Error, tc.damaged) {
				t.Errorf("error %q, want %q", result.Error, tc.damaged)
			}
			if started := strings.Contains(calls(), "run -d"); started != (tc.damaged == "") {
				t.Errorf("app started: %v", started)
			}
			if said := strings.Join(result.Warnings, "\n"); (said == "") != (tc.warning == "") || !strings.Contains(said, tc.warning) {
				t.Errorf("warnings %q, want %q", said, tc.warning)
			}
			for _, line := range strings.Split(calls(), "\n") {
				if strings.HasPrefix(line, "run --rm") && strings.Contains(line, ":/data") != strings.Contains(line, "--network none") {
					t.Errorf("a container that sees the data can reach the network, or the other way round: %s", line)
				}
			}
		})
	}
}

func TestTheNextDrillRemovesWhatAKilledOneLeftInDocker(t *testing.T) {
	archive := createDrillArchive(t, []ServiceInfo{{Name: "gitea", Image: "g"}})
	folder, err := filepath.Abs(filepath.Dir(archive))
	if err != nil {
		t.Fatal(err)
	}
	const gone = 1 << 30
	lists := t.TempDir()
	for _, name := range []string{"drill", "net"} {
		writeFile(t, filepath.Join(lists, name), fmt.Sprintf("%d|%s-dead|%s\n%d|%s-alive|%s\n%d|%s-elsewhere|/other\n",
			gone, name, folder, os.Getppid(), name, folder, gone, name))
	}
	calls := drillDocker(t, `"ps -a") cat "`+lists+`/drill" ;;
"network ls") cat "`+lists+`/net" ;;
"network create") exit 1 ;;`)
	if _, err := RunDrill("gitea", DrillOptions{Archive: archive}); err != nil {
		t.Fatal(err)
	}
	said := calls()
	for _, want := range []string{"rm -f -v drill-dead\n", "network rm net-dead\n"} {
		if !strings.Contains(said, want) {
			t.Errorf("never asked for %q:\n%s", want, said)
		}
	}
	for _, not := range []string{"-alive\n", "-elsewhere\n"} {
		if strings.Contains(said, not) {
			t.Errorf("removed something of another drill:\n%s", said)
		}
	}
}

func TestTheManifestSaysWhichBuildWroteTheData(t *testing.T) {
	data := t.TempDir()
	inspect := `[{"Id":"c1","Name":"/app-web-1","Image":"sha256:abc","State":{"Status":"exited"},"Config":{"Image":"app:1","Labels":{"com.docker.compose.service":"web","com.docker.compose.oneoff":"False"}},"Mounts":[{"Type":"bind","Source":"` + data + `","Destination":"/data","RW":true}]}]`
	drillDocker(t, `"compose ls") echo '[{"Name":"app","Status":"exited(1)","ConfigFiles":""}]' ;;
"ps --all") echo 'app-web-1|c1|False' ;;
"inspect "*) echo '`+inspect+`' ;;
"image inspect") echo 'sha256:abc ["app@sha256:e7642ac3e515e24afb33f63eb6a21f3326e4c0ae6110129f5ef206ee48502c93"]' ;;`)
	result, err := Run(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	_, m := unpack(t, result.Archive)
	if len(m.Services) != 1 || m.Services[0].ImageID != "sha256:abc" || !strings.HasPrefix(m.Services[0].ImageDigest, "app@sha256:e76") {
		t.Errorf("services %+v", m.Services)
	}
}
