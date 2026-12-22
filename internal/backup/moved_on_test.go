package backup

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestFilesThatAnAppDeletesMeanwhileDoNotFailTheCopy(t *testing.T) {
	failed := exec.Command("sh", "-c", "exit 1").Run()
	for said, want := range map[string]bool{
		"tar: ./new.3: No such file or directory\ntar: error exit delayed from previous errors":                     true,
		"tar: can't open './a b': No such file or directory\ntar: error exit delayed from previous errors":          true,
		"tar: ./log: file changed as we read it\ntar: .: file changed as we read it":                                true,
		"tar: ./x: Cannot stat: No such file or directory\ntar: Exiting with failure status due to previous errors": true,
		"tar: ./x: File removed before we read it\ntar: ./y: File shrank by 12 bytes; padding with zeros":           true,
		"":                false,
		"tar: short read": false,
		"tar: /srv/gone: Cannot open: No such file or directory\ntar: Error is not recoverable: exiting now":                     false,
		"tar: ./x: No such file or directory\ntar: write error: No space left on device":                                         false,
		"tar: ./x: Cannot open: Permission denied\ntar: Exiting with failure status due to previous errors":                      false,
		"tar: ./.homebutler-restore-812-0a1b2c3d/new/f: No such file or directory\ntar: error exit delayed from previous errors": false,
	} {
		if onlyMovedOn(failed, said) != want {
			t.Errorf("%q: %v, want %v", said, !want, want)
		}
	}
	if onlyMovedOn(errors.New("tar did not finish within 2h and was stopped"), "tar: ./x: file changed as we read it") {
		t.Error("took a tar that was stopped for one that had finished")
	}
}

// The same in the container that copies a volume, with a tar that says it.
func TestAVolumeCopyGoesOnWhenAFileIsDeletedMeanwhile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as tar")
	}
	bin, to := t.TempDir(), t.TempDir()
	source := tree(t, t.TempDir(), map[string]string{"f": "1"})
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	copyWith := func(says string) (string, error) {
		writeFile(t, filepath.Join(bin, "tar"), "#!/bin/sh\necho '"+says+"' >&2\necho data >\"$2\"\nexit 1\n")
		if err := os.Chmod(filepath.Join(bin, "tar"), 0o755); err != nil {
			t.Fatal(err)
		}
		script := strings.NewReplacer("/source", source, "/backup/", to+"/", "kill -TERM 1", ":").Replace(copyScript)
		cmd := exec.Command("sh", "-c", script, "sh", "cf", "v.tar")
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		defer in.Close()
		to, err := os.Create(filepath.Join(t.TempDir(), "out")) // see inDir
		if err != nil {
			t.Fatal(err)
		}
		defer to.Close()
		cmd.Stdout = to
		runErr := cmd.Run()
		out, _ := os.ReadFile(to.Name())
		return strings.TrimSpace(string(out)), runErr
	}
	said, err := copyWith("tar: ./new.3: No such file or directory\ntar: error exit delayed from previous errors")
	if err != nil {
		t.Errorf("a deleted file failed the copy: %v", err)
	}
	if _, err := copyWith("tar: write error: No space left on device"); err == nil {
		t.Error("a full disk did not")
	}

	d := useDocker(t)
	d.says = func([]string) string { return said }
	j := newJob(context.Background(), "backup", t.TempDir())
	mc := &mountCopy{mount: volume("v", "/data")}
	if err := copyVolume(j, mc, filepath.Join(to, "v.tar")); err != nil || !mc.movedOn {
		t.Errorf("the script printed %q; err %v, noted %v", said, err, mc.movedOn)
	}
	if said = ""; copyVolume(j, mc, filepath.Join(to, "v.tar")) != nil || mc.movedOn {
		t.Error("noted for a copy that nothing disturbed")
	}
}

// What wrote to it was no container, or it would have been paused.
func TestAMountThatChangedWhileNothingWasToWriteToItIsNamed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as tar")
	}
	real, err := exec.LookPath("tar")
	if err != nil {
		t.Fatal(err)
	}
	data := tree(t, filepath.Join(t.TempDir(), "data"), map[string]string{"f": "1"})
	web := composeContainer{project: "app", service: "web", running: true, mounts: []Mount{bind(data, "/data")}, readOnly: []string{data}}
	bin := t.TempDir()
	writeFile(t, filepath.Join(bin, "tar"), "#!/bin/sh\n'"+real+"' \"$@\"\necho 'tar: ./f: file changed as we read it' >&2\nexit 1\n")
	if err := os.Chmod(filepath.Join(bin, "tar"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		written bool // by a container
		opts    Options
		warned  bool
	}{{false, Options{}, true}, {false, Options{NoPause: true}, true}, {true, Options{NoPause: true}, false}} {
		if c.written {
			web.readOnly = nil
		}
		composeDocker(t, nil, web)
		path := os.Getenv("PATH")
		t.Setenv("PATH", bin+string(os.PathListSeparator)+path)
		res, err := Run(t.TempDir(), c.opts)
		t.Setenv("PATH", path)
		if err != nil {
			t.Fatal(err)
		}
		if warned := len(res.Warnings) == 1 && strings.HasPrefix(res.Warnings[0], data+": files in there were changed"); warned != c.warned {
			t.Errorf("%+v: warnings %q", c, res.Warnings)
		}
		if _, m := unpack(t, res.Archive); !m.Services[0].Mounts[0].Live {
			t.Errorf("%+v: not marked in the manifest", c)
		}
	}
}
