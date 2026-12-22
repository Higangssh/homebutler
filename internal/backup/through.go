package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// This file reads a bind mount through a container, for a user who may not read
// all of it. An app that runs as a user of its own keeps files in there which
// only that user can read: gitea's SSH keys, pi-hole's settings. It gives nobody
// a right they did not have, since who may talk to Docker can mount any folder.
//
// Whether a mount needs that is found out before anything is paused, and whether
// it works too.

// through is what a container said about such a mount.
type through struct {
	kind     string // as stat names it: "directory", "regular file"
	size     int64  // as measure has it
	database bool
	// uids and gids turn the numbers that the container sees into the host's,
	// and are nil where they are the same.
	uids, gids idMap
}

func (t *through) isFile() bool { return strings.HasPrefix(t.kind, "regular ") }
func (t *through) isDir() bool  { return t.kind == "directory" }

// readThroughDocker looks for the bind mounts that this user cannot read, and
// asks a container about each. The first that a running service has and that a
// container cannot read either is the error; the copy passes over that of a
// stopped one.
func (j *job) readThroughDocker(order []*mountCopy) error {
	for _, mc := range order {
		if mc.mount.Type != "bind" || effectiveUser() == 0 {
			continue
		}
		why := firstUnreadable(mc.mount.Source, true)
		if why == nil {
			continue
		}
		if err := j.lookThrough(mc, why); err != nil {
			if j.interrupted() {
				return err
			}
			if mc.running {
				return fmt.Errorf("failed to backup mount %s: %w (to back up without it: --exclude %s)", mc.mount.Name, err, mc.mount.Source)
			}
		}
	}
	return nil
}

// lookThrough fills in mc.through, for a mount this user cannot read because of
// why, or mc.unread.
func (j *job) lookThrough(mc *mountCopy, why error) error {
	if err := j.mayAsk(mc.mount.Source); err != nil {
		mc.unread = fmt.Errorf("%w, and %w", why, err)
		return mc.unread
	}
	t, err := j.askThrough(mc.mount.Source)
	if err != nil {
		if j.interrupted() {
			return err
		}
		mc.unread = fmt.Errorf("%w. A container could not read it for this user either: %w. To get past that, run: %s", why, err, backupHint(j.folder, j.service))
		return mc.unread
	}
	mc.through = t
	return nil
}

// errOtherFolder is a Docker that is on another machine, or in a virtual one, or
// that homebutler sees from inside a container. What is at the path there is
// something else, or nothing.
var errOtherFolder = errors.New("what Docker has at that path is not the same folder")

func (j *job) askThrough(source string) (*through, error) {
	if err := j.pullHelper(); err != nil {
		return nil, err
	}
	// What Docker mounts is compared with the deepest part of the path that this
	// user can look at, which is all of it as a rule.
	seen, at := source, ""
	for {
		info, err := os.Stat(seen)
		if err == nil {
			at = fileNumber(info)
			break
		}
		if !errors.Is(err, fs.ErrPermission) || filepath.Dir(seen) == seen {
			return nil, err
		}
		seen = filepath.Dir(seen)
	}
	folder, err := os.Stat(j.folder)
	if err != nil {
		return nil, err
	}
	to := fileNumber(folder)
	if at == "" || to == "" {
		return nil, errOtherFolder
	}
	flags := throughFlags
	flags = append(flags[:len(flags):len(flags)], "--mount", bindFlag(source, "/data", true), "--mount", bindFlag(seen, "/seen", true),
		"--mount", bindFlag(j.folder, "/backup", true)) // the copy is to arrive there
	out, err := j.helper(helperRun{flags: flags, script: lookScript})
	if err != nil {
		return nil, err
	}
	t := &through{size: -1}
	var uids, gids string
	var nobodys []string
	for line := range strings.Lines(out) {
		word, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch word {
		case "seen":
			if rest != at {
				return nil, errOtherFolder
			}
			at = ""
		case "to":
			if rest != to {
				return nil, fmt.Errorf("the copy would not arrive in %s: %w", j.folder, errOtherFolder)
			}
			to = ""
		case "is":
			t.kind = rest
		case "uid":
			uids += rest + "\n"
		case "gid":
			gids += rest + "\n"
		case "unreadable":
			return nil, errors.New(rest)
		case "nobody":
			nobodys = append(nobodys, filepath.Join(source, rest))
		case "size":
			if size, database, ok := strings.Cut(rest, " "); ok {
				if n, err := strconv.ParseInt(size, 10, 64); err == nil {
					t.size, t.database = n, database == "1"
				}
			}
		}
	}
	if at != "" || to != "" || t.kind == "" {
		return nil, errors.New("the helper container did not say what is there")
	}
	if t.isFile() {
		t.database = namesDatabase(filepath.Base(source))
	}
	t.uids, t.gids = hostIDs("uid", uids), hostIDs("gid", gids)
	if !t.mapped() {
		return t, nil
	}
	for _, path := range nobodys {
		info, err := os.Lstat(path)
		if err != nil {
			continue // in a folder of a user of Docker's, and so is what it holds
		}
		uid, _ := ownerOf(info)
		gid, _ := groupOf(info)
		if !t.uids.has(uid) || !t.gids.has(gid) {
			return nil, fmt.Errorf("%s belongs to a user or group that a rootless Docker does not have", path)
		}
	}
	return t, nil
}

// mayAsk refuses what is no app's data and has no end: a monitoring container
// mounts the whole host, with the backup folder and Docker's own in it. Without
// root that has always failed the backup, and says to leave it out.
func (j *job) mayAsk(source string) error {
	if systemFile(hostPath(source)) {
		return errors.New("it belongs to the system")
	}
	if _, inside := pathInside(source, j.folder); inside {
		return errors.New("the backup folder is in it")
	}
	root, err := execDocker(j.ctx, nil, "info", "--format", "{{.DockerRootDir}}")
	if err != nil {
		return err
	}
	if filepath.IsAbs(root) {
		if _, inside := pathInside(source, root); inside {
			return errors.New("all of Docker's containers and volumes are in it")
		}
	}
	return nil
}

// throughFlags let a helper read a folder as root of this machine, and change
// nothing about it. The first is for a Docker that gives its containers other
// user numbers (userns-remap), and the second for SELinux: the folder has the
// label of the app's container, which another one may not read, and mounting it
// with :z would give it a new one.
var throughFlags = []string{"--userns", "host", "--security-opt", "label=disable"}

// bindFlag is the value of --mount for a folder or file of the host. Unlike -v it
// fails for one that is not there, where -v makes an empty folder.
func bindFlag(source, target string, readOnly bool) string {
	fields := []string{"type=bind", "source=" + source, "target=" + target}
	if readOnly {
		fields = append(fields, "readonly")
	}
	var b strings.Builder
	w := csv.NewWriter(&b)
	_ = w.Write(fields) // to memory
	w.Flush()
	return strings.TrimSuffix(b.String(), "\n")
}

// lookScript says what is at /data and whether it can be read to its end, one
// thing a line, and closes with its size. /seen is the part of the path that the
// host looked at, and /backup the backup folder.
//
// In a rootless Docker, root is root of a part of the users only. What belongs to
// any other shows as nobody's, 65534, as does what belongs to its own nobody.
var lookScript = helperWatchdog + `stat -c 'seen %d:%i' /seen
stat -c 'to %d:%i' /backup
stat -c 'is %F' /data
sed 's/^/uid /' /proc/self/uid_map
sed 's/^/gid /' /proc/self/gid_map
if [ ! -d /data ]; then
  if [ -f /data ]; then
    { true </data; } 2>/dev/null || echo unreadable /data: Permission denied
    stat -c 'size %s 0' /data
  fi
  exit 0
fi
cd /data || exit 1
(find . -type f -exec sh -c 'for f; do { true <"$f"; } 2>/dev/null || [ ! -e "$f" ] || echo "$f: Permission denied"; done' sh {} + 2>&1 |
grep -v 'No such file or directory$' | head -n 1 | sed 's/^/unreadable /'
if ! grep -q '^ *0 *0 *4294967295$' /proc/self/uid_map; then
  find . \( -user 65534 -o -group 65534 \) 2>/dev/null | sed 's/^/nobody /'
fi) & wait $!
printf 'size '
` + measureData

// copyThrough is copyBind for a mount that a container has to read.
func copyThrough(j *job, mc *mountCopy, payload string) error {
	source, t := mc.mount.Source, mc.through
	flags := append(throughFlags[:len(throughFlags):len(throughFlags)], "--mount", bindFlag(filepath.Dir(payload), "/backup", false))
	switch {
	case t.isDir():
		run := helperRun{flags: append(flags, "--mount", bindFlag(source, "/source", true))}
		if err := copyFolder(j, mc, payload, run); err != nil {
			return fmt.Errorf("failed to backup bind mount %s: %w", source, err)
		}
	case t.isFile():
		name := filepath.Base(source)
		_, err := j.helper(helperRun{
			flags:  append(flags, "--mount", bindFlag(source, "/source/"+name, true)),
			script: helperWatchdog + `cd /source && tar "$1" "/backup/$2" "./$3" & wait $!`,
			args:   []string{tarFlags(payload), filepath.Base(payload), name},
		})
		if err != nil {
			return fmt.Errorf("failed to backup bind mount %s: %w", source, err)
		}
		mc.mount.Type = typeFile
	default:
		mc.leftOut = noDataOf(t.kind)
		return nil
	}
	if _, err := os.Stat(payload); err != nil {
		return fmt.Errorf("the container's copy of %s is not in the backup folder: %w", source, errOtherFolder)
	}
	if !t.mapped() || !strings.HasSuffix(payload, ".gz") {
		return nil // compress does it for the others
	}
	return t.giveBack(j.ctx, payload)
}

func noDataOf(kind string) string {
	switch kind {
	case "socket":
		return noDataSocket
	case "fifo":
		return noDataPipe
	}
	return noDataDevice
}

// idMap is a container's user or group numbers, and what they are on the host.
type idMap []idRange

type idRange struct{ inside, outside, count int64 }

func (m idMap) host(id int) int {
	for _, r := range m {
		if n := int64(id) - r.inside; n >= 0 && n < r.count {
			return int(r.outside + n)
		}
	}
	return id
}

// has reports whether a number of the host is one that the container has.
func (m idMap) has(id int) bool {
	return m == nil || slices.ContainsFunc(m, func(r idRange) bool { n := int64(id) - r.outside; return n >= 0 && n < r.count })
}

// hostIDs reads a container's /proc/self/uid_map. It is nil when this process has
// the same one, and with it the same numbers.
func hostIDs(what, said string) idMap {
	parse := func(s string) (m idMap) {
		for line := range strings.Lines(s) {
			var r idRange
			if n, _ := fmt.Sscan(line, &r.inside, &r.outside, &r.count); n == 3 {
				m = append(m, r)
			}
		}
		return m
	}
	m := parse(said)
	own, _ := os.ReadFile("/proc/self/" + what + "_map")
	if fmt.Sprint(m) == fmt.Sprint(parse(string(own))) || fmt.Sprint(m) == fmt.Sprint(idMap{{0, 0, 1<<32 - 1}}) {
		return nil
	}
	return m
}

func (t *through) mapped() bool { return t != nil && (t.uids != nil || t.gids != nil) }

// giveBack puts the host's owners into a compressed copy that has the container's.
func (t *through) giveBack(ctx context.Context, payload string) error {
	in, err := os.Open(payload)
	if err != nil {
		return err
	}
	defer in.Close()
	gz, err := gzip.NewReader(in)
	if err != nil {
		return err
	}
	to := payload + ".owners"
	if err := packTo(to, func(w io.Writer) error { return t.hostOwners(ctx, gz, w) }); err != nil {
		return errors.Join(err, os.Remove(to))
	}
	return os.Rename(to, payload)
}

// hostOwners copies a tar and gives every member the owner it has on the host.
func (t *through) hostOwners(ctx context.Context, from io.Reader, to io.Writer) error {
	tr, tw := tar.NewReader(ctxReader{ctx, from}), tar.NewWriter(to)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return tw.Close()
		}
		if err != nil {
			return err
		}
		hdr.Uid, hdr.Gid = t.uids.host(hdr.Uid), t.gids.host(hdr.Gid)
		hdr.Uname, hdr.Gname = "", "" // the container's
		hdr.Format = tar.FormatGNU
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if _, err := io.Copy(tw, tr); err != nil {
			return err
		}
	}
}
