package docker

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/util"
)

// A container is thrown away and made anew to update it or to change its
// settings, and only what is in a named volume or a folder of the host comes
// along. An app that was started without one runs just as well, so nobody
// notices until the new container is empty.
//
// What was written outside a volume is mostly of no worth: a pid file, a
// cache, a configuration the image writes at every start. Of 24 apps from
// Docker Hub started with the volumes their documentation names, 16 wrote something. So only
// two things are reported, which none of the 24 had and 18 of them did when
// started without their volumes:
//
//   - a volume without a name, which Docker makes when the image asks for a
//     volume and nobody gave one;
//   - a database that was created in the container. A file the image brought
//     and the app changed is not counted, since a new container brings it too,
//     nor is a link: some images link a database to the volume it is in.
//
// It can miss data, such as plain files, and finding nothing is no promise.

// WhereAtRisk is where data is that a new container would not have.
type WhereAtRisk string

const (
	// InContainer is a file in the container itself. It is deleted with it.
	InContainer WhereAtRisk = "container"
	// InUnnamedVolume is a volume with no name of its own. It stays on disk
	// for a while, attached to nothing.
	InUnnamedVolume WhereAtRisk = "unnamed_volume"
)

// WheresAtRisk is the whole vocabulary.
func WheresAtRisk() []WhereAtRisk { return []WhereAtRisk{InContainer, InUnnamedVolume} }

// DataAtRisk is data that is lost, or left behind, when the container is
// removed and made anew.
type DataAtRisk struct {
	Path  string      `json:"path"`
	Where WhereAtRisk `json:"where"`
}

const (
	// maxAtRisk is how many places are named for one container.
	maxAtRisk = 10
	// maxLookedAt is how many files are asked about to find them.
	maxLookedAt = 20
)

// lookWithin is how long docker has for each question. Tests shorten it.
var lookWithin = 5 * time.Second

var (
	unnamedVolume = regexp.MustCompile(`^[0-9a-f]{64}$`)
	// passing is where programs keep what they can make again. Plex, as homebutler
	// installs it too, has a volume for the video it converts, /transcode. MongoDB has
	// /data/configdb, which only a config server of a cluster uses.
	passing = regexp.MustCompile(`^/(tmp|run|proc|sys|dev|var/(tmp|run|cache|log))(/|$)|(?i)/\.?(cache|caches|logs?|tmp|temp|transcodes?)(/|$)|/node_modules/|^/data/configdb$`)
	// database is a file that is one by its name, or that only the data folder
	// of PostgreSQL, MySQL or MongoDB holds.
	database = regexp.MustCompile(`(?i:\.(db|db3|sqlite|sqlite3|mdb|duckdb|rdb))$|/(PG_VERSION|ibdata1|WiredTiger)$`)
)

// HoldsNothing reports whether a place in a container is one where programs keep
// only what they can make again.
func HoldsNothing(place string) bool { return passing.MatchString(place) }

// IsDatabaseFile reports whether a file is a database by its name.
func IsDatabaseFile(file string) bool { return database.MatchString(file) }

// atRiskIn finds what a new container would not have in the mounts of docker
// inspect and in what docker diff says. isLink is asked about the files found.
func atRiskIn(mounts []inspectMount, diff string, isLink func(string) bool) []DataAtRisk {
	out := []DataAtRisk{}
	for _, m := range mounts {
		if m.Type == "volume" && m.RW && unnamedVolume.MatchString(m.Name) && !passing.MatchString(m.Destination) {
			out = append(out, DataAtRisk{m.Destination, InUnnamedVolume})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })

	var files []string
	for _, line := range strings.Split(diff, "\n") {
		if p, added := strings.CutPrefix(strings.TrimRight(line, "\r"), "A "); added && database.MatchString(p) && !passing.MatchString(p) {
			files = append(files, p)
		}
	}
	sort.Strings(files)
	// One file for each folder: a second says nothing more.
	seen := map[string]bool{}
	asked := 0
	for _, p := range files {
		if len(out) >= maxAtRisk || asked >= maxLookedAt {
			break
		}
		dir := path.Dir(p)
		if seen[dir] {
			continue
		}
		asked++
		if !isLink(p) {
			seen[dir] = true
			out = append(out, DataAtRisk{p, InContainer})
		}
	}
	return out[:min(len(out), maxAtRisk)]
}

// changes is what docker diff says about the container's own files.
func changes(name string) (string, error) {
	ctx, done := context.WithTimeout(context.Background(), lookWithin)
	defer done()
	out, err := dockerUntil(ctx, "diff", name).Output()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return string(out), nil
	case ctx.Err() != nil:
		return "", fmt.Errorf("no answer within %s", lookWithin)
	case errors.As(err, &exit) && len(exit.Stderr) > 0:
		return "", errors.New(strings.TrimSpace(string(exit.Stderr)))
	}
	return "", err
}

// dockerUntil is a docker command that is killed when ctx ends, and not waited
// for when something it started holds on to its output.
func dockerUntil(ctx context.Context, args ...string) *exec.Cmd {
	util.EnsureDockerHost()
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.WaitDelay = time.Second
	return cmd
}

// isLink reports whether a path in the container is a symbolic link. docker cp
// sends it as a tar stream, whose first header says so; the rest is not read.
// It works on a stopped container and on an image without a shell.
func isLink(name, p string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), lookWithin)
	defer cancel()
	cmd := dockerUntil(ctx, "cp", name+":"+p, "-")
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return false
	}
	// The read below ends with ctx too, whoever still holds the other end.
	context.AfterFunc(ctx, func() { _ = out.Close() })
	header, err := tar.NewReader(out).Next()
	cancel()
	_ = cmd.Wait()
	return err == nil && header.Typeflag == tar.TypeSymlink
}
