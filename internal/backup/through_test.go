package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/util"
)

// rootDocker is composeDocker with containers that can read what this user
// cannot, as root in one can. looks is what it says about a mount instead of what
// is there, and log what was asked of it, in order.
type rootDocker struct {
	looks   func(source string) (string, error)
	copying func()
	log     []string
}

func newRootDocker(t *testing.T, containers ...composeContainer) *rootDocker {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root can read everything")
	}
	composeDocker(t, nil, containers...)
	r := &rootDocker{}
	real := execDocker // composeDocker puts it back
	execDocker = func(ctx context.Context, stdin io.Reader, args ...string) (string, error) {
		mounts := map[string]string{}
		for i, a := range args {
			if a == "--mount" {
				fields := strings.Split(args[i+1], ",")
				mounts[strings.TrimPrefix(fields[2], "target=")] = strings.TrimPrefix(fields[1], "source=")
			}
		}
		switch {
		case args[0] == "info":
			return "/var/lib/docker", nil
		case mounts["/data"] != "":
			r.log = append(r.log, "look")
			if r.looks != nil {
				return r.looks(mounts["/data"])
			}
			return lookAt(t, mounts["/data"], mounts["/seen"], mounts["/backup"]), nil
		case mounts["/backup"] != "":
			r.log = append(r.log, "copy")
			if r.copying != nil {
				r.copying()
			}
			at := slices.Index(args, "sh") + 4 // sh -c script sh
			how, name := args[at], args[at+1]
			from, what := mounts["/source"], "."
			for target, source := range mounts {
				if one, ok := strings.CutPrefix(target, "/source/"); ok {
					from, what = filepath.Dir(source), one
				}
			}
			defer asRoot(t, filepath.Join(from, what))()
			return util.RunCmd("tar", how, filepath.Join(mounts["/backup"], name), "-C", from, what)
		case args[0] == "pause" || args[0] == "unpause":
			r.log = append(r.log, args[0])
		}
		return real(ctx, stdin, args...)
	}
	return r
}

// asRoot makes everything under dir readable, and returns what undoes it.
func asRoot(t *testing.T, dir string) (undo func()) {
	t.Helper()
	var closed []func()
	var open func(p string)
	open = func(p string) {
		info, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&0o400 == 0 {
			_ = os.Chmod(p, 0o700)
			closed = append(closed, func() { _ = os.Chmod(p, info.Mode().Perm()) })
		}
		entries, _ := os.ReadDir(p)
		for _, e := range entries {
			open(filepath.Join(p, e.Name()))
		}
	}
	open(dir)
	return func() {
		for _, f := range closed {
			f()
		}
	}
}

func lookAt(t *testing.T, source, seen, backup string) string {
	t.Helper()
	at, err := os.Stat(seen)
	if err != nil {
		t.Fatal(err)
	}
	kind := "directory"
	if info, err := os.Stat(source); err == nil && info.Mode().IsRegular() {
		kind = "regular file"
	}
	to, err := os.Stat(backup)
	if err != nil {
		t.Fatal(err)
	}
	return "seen " + fileNumber(at) + "\nto " + fileNumber(to) + "\nis " + kind + "\nuid 0 0 4294967295\ngid 0 0 4294967295\nsize 2048 0"
}

// closed takes the right to read a file or folder away until the test ends.
func closed(t *testing.T, path string) string {
	t.Helper()
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o700) })
	return path
}

func TestWhatThisUserCannotReadIsCopiedThroughAContainer(t *testing.T) {
	data := tree(t, filepath.Join(t.TempDir(), "data"), map[string]string{"app.ini": "a", "ssh/key": "secret"})
	key := filepath.Join(t.TempDir(), "key.pem")
	writeFile(t, key, "pem")
	closed(t, filepath.Join(data, "ssh"))
	closed(t, key)
	d := newRootDocker(t, composeContainer{project: "git", service: "gitea", running: true, mounts: []Mount{bind(data, "/data"), bind(key, "/key.pem")}})

	for _, noPause := range []bool{false, true} {
		d.log = nil
		res, err := Run(t.TempDir(), Options{NoPause: noPause})
		if err != nil {
			t.Fatal(err)
		}
		// What can go wrong has to do so before the app waits for it.
		want := "look look pause copy copy unpause"
		if noPause {
			want = "look look copy copy"
		}
		if got := strings.Join(d.log, " "); got != want {
			t.Errorf("asked docker for %q, want %q", got, want)
		}
		if res.Volumes != 2 || len(res.Warnings) != 0 || len(res.LeftOut) != 0 {
			t.Errorf("result %+v", res)
		}
		dir, manifest := unpack(t, res.Archive)
		mounts := manifest.Services[0].Mounts
		if mounts[0].Type != "bind" || mounts[1].Type != typeFile {
			t.Errorf("mounts %+v", mounts)
		}
		for i, want := range []string{"app.ini=a ssh/key=secret", "key.pem=pem"} {
			to := t.TempDir()
			if err := extractTarGz(mountArchivePath(mounts[i], filepath.Join(dir, "volumes")), to); err != nil {
				t.Fatal(err)
			}
			if got := contents(t, to); got != want {
				t.Errorf("%s holds %q, want %q", mounts[i].Source, got, want)
			}
		}
	}
}

func TestWhatNoContainerCanReadEitherFailsBeforeThePause(t *testing.T) {
	data := tree(t, filepath.Join(t.TempDir(), "data"), map[string]string{"ssh/key": "secret"})
	closed(t, filepath.Join(data, "ssh"))
	number := func() string {
		info, err := os.Stat(data)
		if err != nil {
			t.Fatal(err)
		}
		return fileNumber(info)
	}()
	for _, tt := range []struct {
		name, says, want string
		err              error
	}{
		{name: "another folder at that path", says: "seen 1:2\nis directory\nsize 512 0", want: errOtherFolder.Error()},
		{name: "none there", err: errors.New("bind source path does not exist"), want: "bind source path does not exist"},
		{name: "a container that may not", says: "seen " + number + "\nis directory\nunreadable ./ssh: Permission denied\nsize 512 0", want: "./ssh: Permission denied"},
		{name: "another backup folder", says: "seen " + number + "\nto 1:2\nis directory\nsize 512 0", want: "would not arrive in"},
		{name: "one that says nothing", want: "did not say"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			app := composeContainer{project: "git", service: "gitea", running: true, mounts: []Mount{bind(data, "/data")}}
			d := newRootDocker(t, app)
			d.looks = func(string) (string, error) { return tt.says, tt.err }
			dir := t.TempDir()
			_, err := Run(dir, Options{Service: "gitea"})
			if err == nil {
				t.Fatal("a folder that was not read is no backup")
			}
			for _, want := range []string{tt.want, "permission denied", "sudo homebutler backup --to " + dir + " --service gitea", "--exclude " + data} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%v\ndoes not say %q", err, want)
				}
			}
			if slices.Contains(d.log, "pause") || slices.Contains(d.log, "copy") {
				t.Errorf("asked docker for %q", d.log)
			}
			if left := leftIn(t, dir); len(left) != 0 {
				t.Errorf("left %v", left)
			}

			// Beside a stopped service, the others are backed up.
			app.running = false
			other := filepath.Join(t.TempDir(), "other")
			writeFile(t, filepath.Join(other, "f"), "1")
			d = newRootDocker(t, app, composeContainer{project: "web", service: "web", running: true, mounts: []Mount{bind(other, "/data")}})
			d.looks = func(string) (string, error) { return tt.says, tt.err }
			res, err := Run(dir, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if l := findLeftOut(res.LeftOut, data); l == nil || !strings.Contains(l.Reason, tt.want) || !strings.Contains(l.Reason, "sudo") {
				t.Errorf("left out %+v", res.LeftOut)
			}
		})
	}
}

// A monitoring container has all of the host mounted.
func TestTheWholeHostIsNotCopiedThroughAContainer(t *testing.T) {
	host := tree(t, filepath.Join(t.TempDir(), "host"), map[string]string{"etc/shadow": "x", "backups/": ""})
	closed(t, filepath.Join(host, "etc", "shadow"))
	d := newRootDocker(t, composeContainer{project: "mon", service: "exporter", running: true, mounts: []Mount{bind(host, "/host")}})
	_, err := Run(filepath.Join(host, "backups"), Options{})
	if err == nil || !strings.Contains(err.Error(), "the backup folder is in it") || !strings.Contains(err.Error(), "--exclude") || strings.Contains(err.Error(), "sudo") {
		t.Errorf("err = %v", err)
	}
	if len(d.log) != 0 {
		t.Errorf("asked docker for %q", d.log)
	}
	for _, source := range []string{"/", "/var/lib/docker", "/var/lib", "/proc"} {
		if (newJob(context.Background(), "backup", t.TempDir())).mayAsk(source) == nil {
			t.Errorf("would copy %s", source)
		}
	}
}

// An app can make such a file after homebutler looked, while it is copied.
func TestAFileThatIsClosedMeanwhileIsCopiedThroughAContainer(t *testing.T) {
	data := tree(t, filepath.Join(t.TempDir(), "data"), map[string]string{"f": "1", "key": "secret"})
	d := newRootDocker(t, composeContainer{project: "git", service: "gitea", running: true, mounts: []Mount{bind(data, "/data")}})
	real := execDocker
	execDocker = func(ctx context.Context, stdin io.Reader, args ...string) (string, error) {
		if args[0] == "pause" {
			closed(t, filepath.Join(data, "key"))
		}
		return real(ctx, stdin, args...)
	}
	res, err := Run(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(d.log, " "); got != "pause look copy unpause" {
		t.Errorf("asked docker for %q", got)
	}
	dir, manifest := unpack(t, res.Archive)
	to := t.TempDir()
	if err := extractTarGz(mountArchivePath(manifest.Services[0].Mounts[0], filepath.Join(dir, "volumes")), to); err != nil {
		t.Fatal(err)
	}
	if got := contents(t, to); got != "f=1 key=secret" {
		t.Errorf("holds %q", got)
	}
}

func TestTheCopyHasToArriveInTheBackupFolder(t *testing.T) {
	data := tree(t, filepath.Join(t.TempDir(), "data"), map[string]string{"key": "secret"})
	useDocker(t).on["run"] = func([]string) error { return nil } // it wrote it to its own machine
	mc := &mountCopy{mount: bind(data, "/data"), through: &through{kind: "directory"}}
	err := copyThrough(newJob(context.Background(), "backup", t.TempDir()), mc, filepath.Join(t.TempDir(), "data.tar.gz"))
	if !errors.Is(err, errOtherFolder) {
		t.Errorf("err = %v", err)
	}
}

func TestFirstUnreadable(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a file this user cannot read")
	}
	data := tree(t, filepath.Join(t.TempDir(), "data"), map[string]string{"f": "1", "sub/key": "x", insidePrefix + "20261222-101500/f": "old"})
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(data, link); err != nil {
		t.Fatal(err)
	}
	closed(t, filepath.Join(data, insidePrefix+"20261222-101500"))
	check := func(want bool, sources ...string) {
		t.Helper()
		for _, source := range sources {
			for _, byMode := range []bool{false, true} {
				if err := firstUnreadable(source, byMode); (err != nil) != want {
					t.Errorf("%s: %v, want an error: %v", source, err, want)
				}
			}
		}
	}
	check(false, data, link, filepath.Join(data, "f"), filepath.Join(data, "gone"))
	closed(t, filepath.Join(data, "sub", "key"))
	check(true, data, link, filepath.Join(data, "sub", "key"))
	closed(t, filepath.Join(data, "sub"))
	check(true, data, link, filepath.Join(data, "sub", "key"))
}

func TestAPathIsOneFieldOfAMount(t *testing.T) {
	for source, want := range map[string]string{
		"/srv/data":     "type=bind,source=/srv/data,target=/t,readonly",
		"/srv/a, b":     `type=bind,"source=/srv/a, b",target=/t,readonly`,
		`/srv/say "hi"`: `type=bind,"source=/srv/say ""hi""",target=/t,readonly`,
	} {
		if got := bindFlag(source, "/t", true); got != want {
			t.Errorf("%s: %s, want %s", source, got, want)
		}
	}
	if got := bindFlag("/b", "/backup", false); got != "type=bind,source=/b,target=/backup" {
		t.Errorf("got %s", got)
	}
}

// A rootless Docker's root is this user, and its user 77 is some 100076.
func TestTheOwnersAreTheHosts(t *testing.T) {
	ids := hostIDs("uid", "0 1000 1\n1 100000 65536\n")
	for inside, outside := range map[int]int{0: 1000, 1: 100000, 77: 100076, 65534: 165533, 70000: 70000} {
		if got := ids.host(inside); got != outside {
			t.Errorf("%d is %d on the host, want %d", inside, got, outside)
		}
	}
	if !ids.has(1000) || !ids.has(100000) || ids.has(0) || ids.has(999) {
		t.Error("does not know whose files the container can own")
	}
	if hostIDs("uid", "         0          0 4294967295\n") != nil {
		t.Error("the same numbers were taken for others")
	}

	var from bytes.Buffer
	tw := tar.NewWriter(&from)
	long := strings.Repeat("long/", 40) + "key"
	for _, h := range []*tar.Header{
		{Name: "./", Typeflag: tar.TypeDir, Mode: 0o750, Uid: 0, Gid: 0, Uname: "root"},
		{Name: long, Typeflag: tar.TypeReg, Mode: 0o4600, Uid: 77, Gid: 88, Size: 6, Format: tar.FormatGNU},
		{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd", Mode: 0o777, Uid: 77},
	} {
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Size > 0 {
			_, _ = io.WriteString(tw, "secret")
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	// Once in the step that compresses, and once for a copy that is compressed.
	by := &through{kind: "directory", uids: ids, gids: ids}
	dir := t.TempDir()
	plain, first, second := filepath.Join(dir, "m.tar"), filepath.Join(dir, "m.tar.gz"), filepath.Join(dir, "n.tar.gz")
	writeFile(t, plain, from.String())
	if err := compressFile(context.Background(), plain, first, by); err != nil {
		t.Fatal(err)
	}
	if err := packTo(second, func(w io.Writer) error { _, err := w.Write(from.Bytes()); return err }); err != nil {
		t.Fatal(err)
	}
	if err := by.giveBack(context.Background(), second); err != nil {
		t.Fatal(err)
	}
	if left := strings.Join(remaining(t, dir), " "); left != "m.tar.gz n.tar.gz" {
		t.Errorf("left %q", left)
	}
	for _, payload := range []string{first, second} {
		out, err := exec.Command("tar", "tzf", payload).CombinedOutput()
		if err != nil {
			t.Errorf("tar cannot read it: %v: %s", err, out)
		}
		var got []string
		readTarGz(t, payload, func(h *tar.Header, data string) {
			got = append(got, fmt.Sprintf("%s %d:%d %o %s%s%s", filepath.Base(h.Name), h.Uid, h.Gid, h.Mode, h.Uname, h.Linkname, data))
		})
		if want := ". 1000:1000 750 |key 100076:100087 4600 secret|link 100076:1000 777 /etc/passwd"; strings.Join(got, "|") != want {
			t.Errorf("holds\n%s\nwant\n%s", strings.Join(got, "|"), want)
		}
	}
}

func readTarGz(t *testing.T, payload string, member func(*tar.Header, string)) {
	t.Helper()
	in, err := os.Open(payload)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	gz, err := gzip.NewReader(in)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(tr)
		member(hdr, string(data))
	}
}

// What the helper says about a folder, by the script it runs.
func TestTheHelperLooksAtAFolder(t *testing.T) {
	if _, err := util.RunCmd("stat", "-c", "%s", "/"); err != nil {
		t.Skip("not the stat that Alpine has")
	}
	parent := t.TempDir()
	data := tree(t, filepath.Join(parent, "data"), map[string]string{"a": "1", "sub/App.sqlite3": "", "with space": ""})
	info, err := os.Stat(parent)
	if err != nil {
		t.Fatal(err)
	}
	look := func(source string) string {
		return inDir(t, lookScript, map[string]string{"/data": source, "/seen": parent, "/backup": parent})
	}
	out := look(data)
	for _, want := range []string{"seen " + fileNumber(info) + "\n", "\nto " + fileNumber(info) + "\n", "\nis directory\n", "\nuid ", "\ngid ", fmt.Sprintf("\nsize %d 1", 2*512+3*512+512)} {
		if !strings.Contains(out, want) {
			t.Errorf("%q does not say %q", out, want)
		}
	}
	if strings.Contains(out, "unreadable") {
		t.Errorf("%q", out)
	}
	if out := look(filepath.Join(data, "a")); !strings.Contains(out, "\nis regular file\n") || !strings.HasSuffix(out, "\nsize 1 0") {
		t.Errorf("a file: %q", out)
	}
	if os.Geteuid() == 0 {
		return
	}
	closed(t, filepath.Join(data, "a"))
	if out := look(data); !strings.Contains(out, "\nunreadable ./a: Permission denied\n") {
		t.Errorf("a file it cannot read: %q", out)
	}
	if out := look(filepath.Join(data, "a")); !strings.Contains(out, "\nunreadable ") {
		t.Errorf("one such file: %q", out)
	}
	_ = os.Chmod(filepath.Join(data, "a"), 0o644)
	closed(t, filepath.Join(data, "sub"))
	if out := look(data); !strings.Contains(out, "\nunreadable ") || !strings.Contains(out, "sub") {
		t.Errorf("a folder it cannot read: %q", out)
	}
}
