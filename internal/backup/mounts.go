package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Higangssh/homebutler/internal/util"
)

// typeFile is the manifest's type for a bind mount whose source is one file.
//
// It is a type of its own, rather than a mark beside "bind", for the sake of
// the homebutler that is already installed: up to 1.14.1, restoring a bind
// starts by making its source a folder, so a "bind" that is a file came back
// as a folder of that name with the file inside. A type those versions do not
// know they refuse by name, and leave the host alone.
const typeFile = "file"

// LeftOut is something a backup was asked for and does not hold, and why. It
// is for what homebutler left out on its own; what --exclude left out is in
// Skipped.
type LeftOut struct {
	Project string `json:"project,omitempty"`
	// Service is empty for a compose file, which belongs to the project.
	Service string `json:"service,omitempty"`
	Type    string `json:"type"`   // "volume", "bind", "compose", or docker's own word for another mount
	Target  string `json:"target"` // volume name or host path
	Reason  string `json:"reason"`
}

// Reasons for a mount that never held data, so that nothing is missing without
// it. A restore says nothing about those.
const (
	noDataSocket = "a socket holds no data"
	noDataPipe   = "a named pipe holds no data"
	noDataDevice = "it is a device, not a file or a folder"
)

// container is what discovery learned about one container.
type container struct {
	ServiceInfo
	project string
	running bool
}

// mountCopy is one mount to archive, however many containers have it.
type mountCopy struct {
	mount Mount
	// running is whether any container that has the mount is running. A mount
	// that cannot be read is an error for a running service. For a stopped one
	// it is reported and passed over: projects whose folders were deleted long
	// ago are still in `docker compose ls --all`, and one of those must not
	// cost every other app its backup.
	running bool
	// leftOut is why the archive does not hold the mount, and lost says that
	// it held data once, as a socket never did.
	leftOut string
	lost    bool
	// ours are the folders at the top of the mount that a restore put there,
	// and the archive does not hold.
	ours []string
	// half is set when the restore that left its staging there had begun to
	// swap.
	half bool
	// users are the containers that have it.
	users []container
	// written is whether a running one of them can write to it.
	written bool
	// movedOn is set when tar said that files changed or were gone by the time
	// it read them.
	movedOn bool
	// plain leaves the copy uncompressed; see payloadPath.
	plain bool
	// through is set for a bind mount that a container reads, because this user
	// cannot, and unread is why nothing can.
	through *through
	unread  error
	// devices are those in the copy, when it was looked at before it was
	// compressed. That is much faster than afterwards.
	devices *devices
}

// payloadPath is where a mount is copied to. A name that does not end in .gz is
// what makes the copy an uncompressed one, and compress makes the payload of it.
func payloadPath(mc *mountCopy, volDir string) string {
	payload := mountArchivePath(mc.mount, volDir)
	if mc.plain {
		return strings.TrimSuffix(payload, ".gz")
	}
	return payload
}

// tarFlags are what tar needs to write such a file.
func tarFlags(payload string) string {
	if strings.HasSuffix(payload, ".gz") {
		return "czf"
	}
	return "cf"
}

// planCopies lists each distinct mount once, in the order it is met. Two
// replicas, or two services that share a volume, are one copy.
func planCopies(containers []container) map[string]*mountCopy {
	copies := make(map[string]*mountCopy)
	byPayload := make(map[string][]*mountCopy)
	plain := func(m Mount) string { return filepath.Base(mountArchivePath(m, "")) }
	for _, c := range containers {
		for _, m := range c.Mounts {
			key := mountKey(m)
			if have, ok := copies[key]; ok {
				have.running = have.running || c.running
				have.written = have.written || (c.running && m.writable)
				have.users = append(have.users, c)
				continue
			}
			mc := &mountCopy{mount: m, running: c.running, written: c.running && m.writable, users: []container{c}}
			copies[key] = mc
			// Compared without case: the backup folder can be on a disk where
			// Data.tar.gz and data.tar.gz are one file.
			name := strings.ToLower(plain(m))
			byPayload[name] = append(byPayload[name], mc)
		}
	}
	for _, group := range byPayload {
		if len(group) == 1 && len(plain(group[0].mount)) <= maxPayloadName {
			continue
		}
		// Every one of them gets a name of its own, the first included. A
		// homebutler that does not read Payload then finds nothing for any of
		// them; left the plain name, it would find one mount's data for all.
		for _, mc := range group {
			mc.mount.Payload = uniquePayload(mc.mount)
		}
	}
	return copies
}

func mountKey(m Mount) string { return m.Type + "\x00" + m.Name }

// maxPayloadName is the longest file name a filesystem takes, in bytes. A bind
// mount's whole path is in its payload's name. Up to here the name is left
// alone, because 1.14.1 and earlier find a mount's data by it and by nothing
// else; past here they could not make the archive at all.
const maxPayloadName = 255

var notPayloadChar = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func uniquePayload(m Mount) string {
	sum := sha256.Sum256([]byte(mountKey(m)))
	readable := notPayloadChar.ReplaceAllString(sanitizeName(m.Name), "_")
	if len(readable) > 100 {
		readable = readable[:100]
	}
	return readable + "." + hex.EncodeToString(sum[:6]) + archiveSuffix
}

// copyOrder lists what is to be copied, in the order the containers have it.
func copyOrder(containers []container, copies map[string]*mountCopy) []*mountCopy {
	var order []*mountCopy
	listed := make(map[*mountCopy]bool, len(copies))
	for _, c := range containers {
		for _, m := range c.Mounts {
			if mc := copies[mountKey(m)]; !listed[mc] && !mc.mount.Excluded && mc.leftOut == "" {
				listed[mc] = true
				order = append(order, mc)
			}
		}
	}
	return order
}

// copyMounts writes every mount's payload into volDir. All reading of live
// data happens in copyOne and nowhere else in a backup.
func copyMounts(j *job, order []*mountCopy, volDir string) error {
	for _, mc := range order {
		if err := copyOne(j, mc, volDir); err != nil {
			return err
		}
	}
	return nil
}

func copyOne(j *job, mc *mountCopy, volDir string) error {
	if err := copyMount(j, mc, volDir); err != nil {
		return fmt.Errorf("failed to backup mount %s: %w", mc.mount.Name, err)
	}
	return nil
}

// copyMount archives one mount, or records in mc why it did not.
func copyMount(j *job, mc *mountCopy, volDir string) error {
	payload := payloadPath(mc, volDir)
	var err error
	switch mc.mount.Type {
	case "volume":
		err = copyVolume(j, mc, payload)
	case "bind":
		err = copyBindOrThrough(j, mc, payload)
	case "tmpfs":
		return nil // in memory: there is nothing to keep, and nothing missing
	default:
		mc.leftOut = fmt.Sprintf("homebutler does not archive a mount of type %q", mc.mount.Type)
		return nil
	}
	if err == nil {
		return nil
	}
	// Whatever was written is part of a mount, and must not be packed as one.
	_ = os.Remove(payload)
	if j.interrupted() || errors.Is(err, errRestoring) {
		return err
	}
	if !mc.running {
		why := sourceGone(mc.mount, err)
		if mc.unread != nil {
			why = "it cannot be read: " + mc.unread.Error()
		}
		if why != "" {
			mc.leftOut = "the service is stopped and " + why
			mc.lost = true
			return nil
		}
	}
	if mc.mount.Type == "bind" {
		return fmt.Errorf("%w (to back up without it: --exclude %s)", err, mc.mount.Source)
	}
	return err
}

// whyOurs says what such a folder is, for the list of what was left out.
func whyOurs(name string) string {
	if strings.HasPrefix(name, stagePrefix) {
		return "a restore that was cut off left it there; run that restore again"
	}
	return "it is the data an earlier restore replaced; delete it when the app works"
}

// halfReplaced warns of the mounts a restore was cut off in the middle of
// swapping. cutOffWarnings knows more, and only of a restore from the folder that
// is being backed up into.
func halfReplaced(copies map[string]*mountCopy) []string {
	var out []string
	for _, mc := range copies {
		if mc.half {
			out = append(out, fmt.Sprintf("a restore was cut off while it was replacing %s, so this backup may hold some of the old data and some of the restored. Run that restore again, then back up again", mountTarget(mc.mount)))
		}
	}
	slices.Sort(out)
	return out
}

// changedMeanwhile warns of the mounts that something wrote to while they were
// copied, and marks them, unless they are known to have been copied live. That is
// mostly a program outside Docker, which nothing pauses.
func changedMeanwhile(copies map[string]*mountCopy) []string {
	var out []string
	for _, mc := range copies {
		if mc.movedOn && !mc.mount.Live {
			mc.mount.Live = true
			out = append(out, fmt.Sprintf("%s: files in there were changed or deleted while they were copied, by something that was not paused for it. One that was written to may be damaged in this backup", mountTarget(mc.mount)))
		}
	}
	slices.Sort(out)
	return out
}

// ourFolders lists the folders at the top of dir that a restore put there.
func ourFolders(dir string) []string {
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		if e.IsDir() && ourFolder(e.Name()) {
			names = append(names, e.Name())
		}
	}
	return names
}

// topOfTar begins an --exclude for something at the top of the folder only. The
// tar of macOS and FreeBSD takes "./name" for that name at any depth, and has a
// sign for the start that GNU tar would take for part of the name.
func topOfTar(ctx context.Context) string {
	out, err := util.RunCmdContext(ctx, commandTimeout, "tar", "--version")
	if err == nil && strings.Contains(out.Stdout, "bsdtar") {
		return "^./"
	}
	return "./"
}

// copyScript archives /source as $2, with the tar flags in $1, and prints the
// folders it leaves out.
//
// It does not begin on a volume with the staging of a restore in it that is not
// named after $2: it prints "asks", and the names, and leaves it to the host to
// say whether that restore is running; see stageScript. A tar that fails prints
// the same, for a restore that began meanwhile.
var copyScript = helperWatchdog + stagingFunc + `cd /source || exit 1
how=$1
to=/backup/$2
dead=" $* "
set --
asks=
for d in ` + stagingGlob + " " + strings.Join(insideGlobs, " ") + `; do
  if [ ! -d "$d" ] || [ -L "$d" ]; then continue; fi
  case $d in ` + stagePrefix + `*)
    staging "$d" || continue
    if [ -d "$d/old" ] || [ -f "$d/kept" ]; then echo half; fi
    case $dead in *" $d "*) ;; *) asks=asks ;; esac ;;
  esac
  echo "$d"
  set -- "$@" --exclude "./$d"
done
if [ -n "$asks" ]; then echo asks; exit 0; fi
said=$(mktemp)
tar "$how" "$to" "$@" . 2>"$said" &
wait $! && exit 0
cat "$said" >&2
new=
for d in ` + stagingGlob + `; do
  if [ -d "$d" ]; then case $dead in *" $d "*) ;; *) echo "$d"; new=new ;; esac; fi
done
if [ -n "$new" ] || [ ! -s "$said" ] || grep -q '` + stagePrefix + `' "$said"; then exit 1; fi
if grep -Eqv '` + tarMovedOn + `' "$said"; then exit 1; fi
echo moved
`

// tarMovedOn is what a tar says, busybox's, GNU's and that of macOS, about files
// that an app deleted or wrote to while it was reading them. It fails then, with
// everything else in the archive, and an app that runs does that all the time.
const tarMovedOn = `^tar: (` +
	`\.(/.*)?: ([A-Za-z ]+: )?No such file or directory|` +
	`can.t (open|stat) .\./.*: No such file or directory|` +
	`\.(/.*)?: ([Ff]ile changed as we read it|File removed before we read it|File shrank by [0-9]+ bytes; padding with zeros)|` +
	`([Ee]xiting with failure status due to|[Ee]rror exit delayed from) previous errors\.?)$`

var tarMovedOnLine = regexp.MustCompile(tarMovedOn)

// onlyMovedOn reports whether a tar failed for nothing else.
func onlyMovedOn(err error, stderr string) bool {
	var exit *exec.ExitError
	if !errors.As(err, &exit) || stderr == "" || stagingIn.MatchString(stderr) {
		return false
	}
	for line := range strings.Lines(stderr) {
		if !tarMovedOnLine.MatchString(strings.TrimSpace(line)) {
			return false
		}
	}
	return true
}

// copyVolume archives a named volume through a container, since the host
// cannot be relied on to reach Docker's own folders.
func copyVolume(j *job, mc *mountCopy, payload string) error {
	err := copyFolder(j, mc, payload, helperRun{mounts: []string{mc.mount.Name + ":/source:ro", filepath.Dir(payload) + ":/backup"}})
	if err != nil && !errors.Is(err, errRestoring) {
		return fmt.Errorf("failed to backup volume %s: %w", mc.mount.Name, err)
	}
	return err
}

// copyFolder archives what run mounts at /source into the folder it mounts at
// /backup.
func copyFolder(j *job, mc *mountCopy, payload string, run helperRun) error {
	args := []string{tarFlags(payload), filepath.Base(payload)}
	for {
		run.script, run.args = copyScript, args
		out, err := j.helper(run)
		names := ourNames(out)
		if i := slices.IndexFunc(names, restoreRuns); i >= 0 {
			return fmt.Errorf("%w (it works in %s)", errRestoring, names[i])
		}
		if err != nil {
			return meanwhile(err)
		}
		if !strings.HasSuffix(out, "asks") {
			mc.ours = names
			mc.half = slices.Contains(strings.Split(out, "\n"), "half")
			mc.movedOn = strings.HasSuffix(out, "moved")
			return nil
		}
		if len(args) > 2 {
			return errRestoring // another one since, and that is no accident
		}
		args = append(args, names...)
	}
}

// errRestoring fails a backup of data that a restore is replacing. What it read
// would be old files and restored ones in one archive.
var errRestoring = errors.New("a homebutler restore is replacing this data; wait for it to finish, then back up again")

// meanwhile turns tar's complaint about a restore's staging, which came or went
// while it was reading, into what it means.
func meanwhile(err error) error {
	if stagingIn.MatchString(err.Error()) {
		return errRestoring
	}
	return err
}

// copyBindOrThrough reads a bind mount as this user, or through a container
// where that has to. An app can make a file only it can read at any moment, so
// one that could be read when homebutler looked is looked at once more.
func copyBindOrThrough(j *job, mc *mountCopy, payload string) error {
	if mc.unread != nil {
		return mc.unread
	}
	if mc.through != nil {
		return copyThrough(j, mc, payload)
	}
	err := copyBind(j.ctx, mc, payload)
	if err == nil || j.interrupted() || errors.Is(err, errRestoring) || effectiveUser() == 0 {
		return err
	}
	why := firstUnreadable(mc.mount.Source, false)
	if why == nil {
		return err
	}
	if err := j.lookThrough(mc, why); err != nil {
		return err
	}
	_ = os.Remove(payload)
	return copyThrough(j, mc, payload)
}

func copyBind(ctx context.Context, mc *mountCopy, payload string) error {
	source := mc.mount.Source
	info, err := os.Stat(source)
	if err != nil {
		// Docker Desktop names the socket by its path inside its own machine,
		// which is not on this one.
		if errors.Is(err, fs.ErrNotExist) && strings.HasSuffix(source, ".sock") {
			mc.leftOut = noDataSocket
			return nil
		}
		return fmt.Errorf("bind mount source %s not accessible: %w", source, err)
	}
	switch mode := info.Mode(); {
	case mode.IsDir():
		args := []string{tarFlags(payload), payload}
		mc.ours = ourFolders(source)
		for _, name := range mc.ours {
			if restoreRuns(name) {
				return fmt.Errorf("%w (it works in %s)", errRestoring, filepath.Join(source, name))
			}
			if _, err := os.Lstat(filepath.Join(source, name, "kept")); err == nil && stagingName.MatchString(name) {
				mc.half = true
			}
		}
		if len(mc.ours) > 0 {
			top := topOfTar(ctx)
			for _, name := range mc.ours {
				args = append(args, "--exclude", top+name)
			}
		}
		out, err := util.RunCmdContext(ctx, commandTimeout, "tar", append(args, "-C", source, ".")...)
		mc.movedOn = onlyMovedOn(err, out.Stderr)
		if err != nil && !mc.movedOn {
			return fmt.Errorf("failed to backup bind mount %s: %w", source, meanwhile(withReason(err, out.Stderr)))
		}
	case mode.IsRegular():
		if err := packFile(ctx, source, payload); err != nil {
			return fmt.Errorf("failed to backup bind mount %s: %w", source, err)
		}
		mc.mount.Type = typeFile
	case mode&fs.ModeSocket != 0:
		mc.leftOut = noDataSocket
	case mode&fs.ModeNamedPipe != 0:
		mc.leftOut = noDataPipe
	default:
		mc.leftOut = noDataDevice
	}
	return nil
}

func readableByMode(d fs.DirEntry) bool {
	info, err := d.Info()
	if err != nil {
		return false
	}
	owner, ok := ownerOf(info)
	return info.Mode().Perm()&0o444 == 0o444 || (ok && owner == effectiveUser() && info.Mode().Perm()&0o400 != 0)
}

// sourceGone says why a mount cannot be read when the reason is the mount
// itself, and "" when it is something every other mount would hit too, such as
// a full disk or a docker that does not answer.
func sourceGone(m Mount, err error) string {
	switch m.Type {
	case "volume":
		// A volume can be a folder or a network share given a name, and that
		// can be gone. Docker says so before the container starts.
		for _, said := range []string{"failed to mount local volume: ", "error while mounting volume "} {
			if _, why, ok := strings.Cut(err.Error(), said); ok {
				return "Docker could not mount its volume: " + why
			}
		}
	case "bind":
		if _, err := os.Stat(m.Source); errors.Is(err, fs.ErrNotExist) {
			return m.Source + " no longer exists"
		}
		if err := firstUnreadable(m.Source, false); err != nil {
			return "it cannot be read: " + err.Error()
		}
	}
	return ""
}

// firstUnreadable walks root for something this user may not read, and is nil
// when there is only something else wrong with it. What a restore left at the
// top is not copied, and does not count. A file is opened to find out, unless
// byMode is set and its mode says it: on a network share with many files that
// takes minutes.
func firstUnreadable(root string, byMode bool) error {
	at, err := filepath.EvalSymlinks(root)
	if err == nil {
		err = filepath.WalkDir(at, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() && filepath.Dir(p) == at && ourFolder(d.Name()) {
				return fs.SkipDir
			}
			if err == nil && d.Type().IsRegular() && (!byMode || !readableByMode(d)) {
				var f *os.File
				if f, err = os.Open(p); err == nil {
					f.Close()
				}
			}
			if errors.Is(err, fs.ErrPermission) {
				return err
			}
			return nil // one that is gone by now, for the most part
		})
	}
	if errors.Is(err, fs.ErrPermission) {
		return err
	}
	return nil
}
