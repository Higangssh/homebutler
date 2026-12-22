package backup

import (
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
	copyWith := func(says string) error {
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
		return cmd.Run()
	}
	if err := copyWith("tar: ./new.3: No such file or directory\ntar: error exit delayed from previous errors"); err != nil {
		t.Errorf("a deleted file failed the copy: %v", err)
	}
	if err := copyWith("tar: write error: No space left on device"); err == nil {
		t.Error("a full disk did not")
	}
}
