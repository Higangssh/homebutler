package backup

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Higangssh/homebutler/internal/filelock"
	"github.com/Higangssh/homebutler/internal/util"
)

const drillTempPrefix = "homebutler-drill-"

var (
	drillTempName = regexp.MustCompile(`^` + drillTempPrefix + `(?:[a-z]+-)?(` + idPattern + `)-\d+$`)
	// oldDrillTempName is what 1.15.0 and earlier called theirs.
	oldDrillTempName = regexp.MustCompile(`^` + drillTempPrefix + `(?:mounts-|manifest-)?\d+$`)
)

// oldDrillTempAge is how old one of those has to be. Nothing about it says
// whether its drill is running, and none runs for a day.
const oldDrillTempAge = 24 * time.Hour

// effectiveUser is who this process is. A test replaces it.
var effectiveUser = os.Geteuid

// drillTemps keeps a folder from being looked at between its making and its lock.
var drillTemps sync.Mutex

// temp makes a folder for a drill, and locks it for as long as this process has
// it: that is how the next drill knows a folder nobody uses. remove unlocks and
// removes it.
func (j *job) temp(kind string) (dir string, remove func() error, err error) {
	drillTemps.Lock()
	defer drillTemps.Unlock()
	if dir, err = os.MkdirTemp("", drillTempPrefix+kind+"-"+j.id+"-*"); err != nil {
		return "", nil, err
	}
	f, err := os.Open(dir)
	if err == nil {
		_ = filelock.Try(f)
	}
	return dir, func() error {
		if f != nil {
			f.Close() // first: Windows does not remove a folder that is open
		}
		return removeDrillData(dir)
	}, nil
}

// removeDrillData removes a drill's copy of an app's data. An image can have
// given it to a user of its own, and then only root may remove it, which a
// container is. What is left all the same is named, since it is a full copy.
func removeDrillData(dir string) error {
	if os.RemoveAll(dir) == nil {
		return nil
	}
	_, err := newJob(context.Background(), "drill", dir).helper(helperRun{
		mounts: []string{dir + ":/drill"},
		script: helperWatchdog + `find /drill -mindepth 1 -maxdepth 1 -exec rm -rf {} +`,
		finish: true,
	})
	if rmErr := os.RemoveAll(dir); rmErr == nil {
		return nil
	} else if err == nil {
		err = rmErr
	}
	return fmt.Errorf("a drill's copy of the data is still in %s, remove it with sudo: %w", dir, err)
}

// removeLeftoverTemps removes the folders that drills left in the temporary
// folder, be it that they were killed, or that 1.15.0 and earlier could not
// remove what the app had given to another user.
func removeLeftoverTemps() error {
	entries, err := os.ReadDir(os.TempDir())
	if err != nil {
		return nil // then there is no room for a drill either, which says so
	}
	var left []string
	for _, e := range entries {
		if dir := filepath.Join(os.TempDir(), e.Name()); isLeftoverTemp(dir) {
			left = append(left, dir)
		}
	}
	if len(left) == 0 {
		return nil
	}
	// The app of a drill that was killed can still be running on one.
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	mounted, err := dockerCmdContext(ctx, "ps", "--all", "--no-trunc", "--format", "{{.Mounts}}")
	if err != nil {
		return err
	}
	var failed error
	for _, dir := range left {
		if strings.Contains(mounted, filepath.Base(dir)) {
			continue
		}
		if err := removeDrillData(dir); err != nil {
			failed = err
		}
	}
	return failed
}

// isLeftoverTemp reports whether a folder is a drill's, this user's, and nobody
// is using it.
func isLeftoverTemp(dir string) bool {
	name := filepath.Base(dir)
	id := drillTempName.FindStringSubmatch(name)
	if id == nil && !oldDrillTempName.MatchString(name) {
		return false
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	if uid, ok := ownerOf(info); ok && uid != effectiveUser() {
		return false
	}
	if id == nil {
		return info.Mode().Perm()&0o077 == 0 && time.Since(info.ModTime()) > oldDrillTempAge
	}
	if pid := pidOf(id[1]); pid != os.Getpid() && util.ProcessAlive(pid) {
		return false
	}
	// Its process is gone, or is this one, which can be drilling from another
	// backup folder. In another container a process has a number of its own.
	drillTemps.Lock()
	defer drillTemps.Unlock()
	f, err := os.Open(dir)
	if err != nil {
		return false
	}
	defer f.Close()
	if err := filelock.Try(f); err != nil {
		// Windows has no lock for a folder.
		return !filelock.Held(err) && pidOf(id[1]) != os.Getpid()
	}
	return true
}
