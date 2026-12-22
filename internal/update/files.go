package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// What an update does to the app's folder. Everything of one update is in
// .update/<id>, in the app's folder and so on the same disk:
//
//	copying    the copy of the data while it is made
//	snapshot   the same, once it is whole
//	failed     what the new version wrote, after a rollback
//
// A unit is one name at the top of the app's folder, such as data, that the app
// writes to or into.
const (
	copyingDir  = "copying"
	snapshotDir = "snapshot"
	failedDir   = "failed"
)

// fileJob is one step on the files. It is done by this process, or, as root, by
// this same program in a container; see (*engine).files.
type fileJob struct {
	Op    string   `json:"op"`
	Dir   string   `json:"dir"` // the app's folder
	ID    string   `json:"id"`
	Units []string `json:"units"`
}

const (
	opMeasure = "measure" // how much the units take, and whether they can be copied
	opCopy    = "copy"
	opSwap    = "swap" // put the snapshot in place
	opDrop    = "drop" // remove the copies, but not what a failed update wrote
)

func (j fileJob) path(parts ...string) string {
	return filepath.Join(append([]string{j.Dir, ".update", j.ID}, parts...)...)
}

func (j fileJob) do(ctx context.Context) (size int64, err error) {
	switch j.Op {
	case opMeasure:
		return j.measure(ctx)
	case opCopy:
		return 0, j.copy(ctx)
	case opSwap:
		return 0, j.swap()
	case opDrop:
		return 0, j.drop()
	}
	return 0, fmt.Errorf("unknown step %q", j.Op)
}

// flush writes out everything on the disk that holds a folder; see toDisk.
var flush = flushDisk

func (j fileJob) copy(ctx context.Context) error {
	c := newCopier(ctx)
	for _, u := range j.Units {
		if err := c.copy(filepath.Join(j.Dir, u), j.path(copyingDir, u)); err != nil {
			return err
		}
	}
	if err := flush(j.path(copyingDir)); err != nil {
		return err
	}
	return j.rename(j.path(copyingDir), j.path(snapshotDir))
}

// swap moves the data the new version used to failed, and the snapshot to where
// it was. Each unit is two renames. Whichever of them a kill comes between, doing
// it again does the rest: a unit is done when it is no longer in the snapshot.
func (j fileJob) swap() error {
	for _, u := range j.Units {
		live, snap := filepath.Join(j.Dir, u), j.path(snapshotDir, u)
		if _, err := os.Lstat(snap); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		if _, err := os.Lstat(live); err == nil {
			aside := j.path(failedDir, u)
			for n := 2; exists(aside); n++ { // something made the folder anew after a kill
				aside = j.path(failedDir, u+"."+strconv.Itoa(n))
			}
			if err := j.rename(live, aside); err != nil {
				return err
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := j.rename(snap, live); err != nil {
			return err
		}
	}
	_ = os.Remove(j.path(snapshotDir)) // empty
	return nil
}

// drop takes the name away from a snapshot before it removes any of it: what is
// called a snapshot is always whole.
func (j fileJob) drop() error {
	if err := os.RemoveAll(j.path(copyingDir)); err != nil {
		return err
	}
	if err := j.rename(j.path(snapshotDir), j.path(copyingDir)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.RemoveAll(j.path(copyingDir))
}

func (j fileJob) rename(from, to string) error {
	if err := os.Rename(from, to); err != nil {
		return err
	}
	return errors.Join(syncDir(filepath.Dir(to)), syncDir(filepath.Dir(from)))
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

// asRootArg is the argument that makes this program do one fileJob, given as
// JSON in the next one, and nothing else.
const asRootArg = "__update-files"

// asRootDir is where the container has the app's folder.
const asRootDir = "/app"

// FileHelper is for main to call before anything else, with the arguments of the
// process. It returns false for everything but the call an update makes in its
// helper container.
func FileHelper(args []string) (code int, mine bool) {
	if len(args) != 2 || args[0] != asRootArg {
		return 0, false
	}
	// The other end of stdin is held open by the update. When that is killed,
	// nothing may go on changing the app's folder behind the next one's back.
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(1)
	}()
	var j fileJob
	err := json.Unmarshal([]byte(args[1]), &j)
	var size int64
	if err == nil {
		size, err = j.do(context.Background())
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, strings.ReplaceAll(err.Error(), "\n", "; "))
		return 1, true
	}
	fmt.Println(size)
	return 0, true
}
