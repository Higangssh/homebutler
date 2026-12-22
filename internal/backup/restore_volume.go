package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/util"
)

// volumeTarget is a named Docker volume, reached through helper containers.
//
// Inside a container the top of a volume is a mount point, so the volume
// cannot be renamed aside. The payload is unpacked into a hidden folder in the
// volume, where the swap is a rename per top-level entry. The old data is
// copied to a volume of its own first: left inside, it would be in the app's
// data directory and in every backup from then on. The copy is the one step
// that takes as long as the data is large while the app is down.
type volumeTarget struct {
	claimList
	volume  string
	payload string
	noKeep  bool

	hasRoot     bool
	existed     bool
	staged      bool
	swapped     bool
	keptVolume  string
	earlierKept []string
	dir         string // the hidden folder in the volume

	// spare is set when the old data must not be deleted although there is no
	// copy of it. It then stays at the top of the volume, in the folder inside,
	// where a mount point keeps its own; spared says that there was any.
	// insideBefore are such folders of earlier restores, which no swap moves.
	spare        bool
	spared       bool
	inside       string
	insideBefore []string
	mountpoint   string // the volume's folder as docker names it, for the two above
}

func (v *volumeTarget) name() string { return v.volume }
func (v *volumeTarget) place() place { return place{volume: v.volume} }

func (v *volumeTarget) spareOld() { v.spare = true }

func (v *volumeTarget) mount() string { return v.volume + ":/target" }

func (v *volumeTarget) prepare(j *job) error {
	v.dir = stagePrefix + j.id
	var err error
	if v.hasRoot, err = checkPayload(j.ctx, v.payload, v.leaveOut); err != nil {
		return err
	}
	out, err := j.docker("volume", "ls", "-q", "--filter", "name="+v.volume)
	if err != nil {
		return err
	}
	for _, name := range strings.Fields(out) {
		v.existed = v.existed || name == v.volume // the filter matches parts of names
	}
	if !v.existed {
		return nil
	}
	return v.findEarlier(j)
}

// earlierScript says whether the copy into a kept volume was cut short. A kill
// between making the volume and the first write leaves it empty, and a whole
// copy never is: keep drops the volume when there was nothing to copy.
const earlierScript = `if [ -e "/kept/$1" ] || [ -z "$(ls -A /kept)" ]; then echo unfinished; fi`

// findEarlier lists the kept volumes of earlier restores, and removes the ones
// a kill cut short: the swap comes after the copy, so the data such a copy was
// made from never left the volume.
func (v *volumeTarget) findEarlier(j *job) error {
	out, err := j.docker("volume", "ls", "--format", `{{.Name}}|{{.Label "`+keptByLabel+`"}}`, "--filter", "label="+keptLabel+"="+v.volume)
	if err != nil {
		return err
	}
	for _, line := range strings.Fields(out) {
		name, by, _ := strings.Cut(line, "|")
		if restoreRuns(stagePrefix + by) {
			continue // being filled right now, by a restore that stage will find
		}
		state, err := j.helper(helperRun{
			mounts: []string{name + ":/kept:ro"},
			script: earlierScript,
			args:   []string{keptUnfinished},
		})
		if err != nil {
			return err
		}
		if state != "unfinished" {
			v.earlierKept = append(v.earlierKept, name)
			continue
		}
		if _, err := j.docker("volume", "rm", name); err != nil {
			return err
		}
	}
	return nil
}

// checkPayload reads a payload to its end before any of it is unpacked, so a
// damaged one is found while there is nothing to clean up. It also holds a
// volume's archive to the rule memberTarget holds a folder's to: no member
// leaves the top of the tree, by name or through a symlink planted before it.
// The staging folder is inside the live volume, and "../db" from there is the
// app's own data.
func checkPayload(ctx context.Context, file string, leaveOut func(top string) bool) (hasRoot bool, err error) {
	f, err := os.Open(file)
	if err != nil {
		return false, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(ctxReader{ctx, f})
	if err != nil {
		return false, fmt.Errorf("read the archived data: %w", err)
	}
	defer gz.Close()

	links := map[string]bool{}
	inside := func(name string) (string, error) {
		clean := path.Clean(name)
		if name == "" || path.IsAbs(name) || clean == ".." || strings.HasPrefix(clean, "../") {
			return "", fmt.Errorf("refusing member %q: it lies outside the archive root", name)
		}
		for up := path.Dir(clean); up != "."; up = path.Dir(up) {
			if links[up] {
				return "", fmt.Errorf("refusing member %q: %s is a symlink from the same archive", name, up)
			}
		}
		return clean, nil
	}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return false, fmt.Errorf("read the archived data: %w", err)
		}
		name, err := inside(hdr.Name)
		if err != nil {
			return false, err
		}
		// Only noted. stageScript has tar leave these out, so every member is
		// held to the rules below.
		if rest, ok := strings.CutPrefix(hdr.Name, "./"); ok {
			if top, _, folder := strings.Cut(rest, "/"); folder || hdr.Typeflag == tar.TypeDir {
				leaveOut(top)
			}
		}
		if links[name] {
			// Whether tar replaces the link or writes through it is up to
			// the tar. A backup never holds one name twice.
			return false, fmt.Errorf("refusing member %q: the archive already holds a symlink of that name", hdr.Name)
		}
		if isSparse(hdr) {
			// The tar of the helper container writes the list of holes into the
			// file as if it were data, and says nothing.
			return false, fmt.Errorf("refusing member %q: it is stored as a sparse file, which cannot be unpacked into a volume; pack this data again without the holes, as GNU tar does unless it is given --sparse", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			hasRoot = hasRoot || name == "."
		case tar.TypeSymlink:
			links[name] = true
		case tar.TypeLink:
			if _, err := inside(hdr.Linkname); err != nil {
				return false, err
			}
		}
	}
	if err := readToChecksum(gz); err != nil {
		return false, fmt.Errorf("read the archived data: %w", err)
	}
	return hasRoot, nil
}

// isSparse reports whether a file is stored without its holes, in any of the
// forms GNU tar and that of macOS have for it.
func isSparse(hdr *tar.Header) bool {
	for key := range hdr.PAXRecords {
		if strings.HasPrefix(key, "GNU.sparse.") {
			return true
		}
	}
	return hdr.Typeflag == tar.TypeGNUSparse
}

// stageScript unpacks stdin into $1/new in the volume, without the names after
// "--", which the archive has of earlier restores; see leaveOut.
//
// The staging of another restore in the volume is either left by a killed run or
// in use this moment, and only the host can tell. So the script prints what it
// finds and stops, and is run again with the names of the dead ones before the
// "--". Those are removed, unless a swap had begun from one: that may hold old
// data, and waits for keepScript, when no container is using the volume.
//
// Its own folder is made before it looks, so of two that start together at
// least one sees the other.
var stageScript = stagingFunc + `set -e
cd /target
own=$1
shift
dead=" "
while [ "$1" != -- ]; do dead="$dead$1 "; shift; done
shift
mkdir -m 700 "$own"
found=
for d in ` + stagingGlob + `; do
  if [ "$d" = "$own" ] || ! staging "$d"; then continue; fi
  case $dead in
  *" $d "*) if [ ! -e "$d/old" ]; then rm -rf -- "$d"; fi ;;
  *) echo "$d"; found=1 ;;
  esac
done
if [ -n "$found" ]; then rmdir "$own" || true; exit 0; fi
mkdir "$own/new"
n=$#
while [ "$n" -gt 0 ]; do set -- "$@" --exclude "./$1"; shift; n=$((n-1)); done
tar xzf - --numeric-owner "$@" -C "$own/new"
sync -f . 2>/dev/null || sync
`

func (v *volumeTarget) stage(j *job) error {
	v.staged = true
	var dead []string
	for {
		found, err := v.unpack(j, dead)
		if err != nil || len(found) == 0 {
			return err
		}
		for _, name := range found {
			if restoreRuns(name) || slices.Contains(dead, name) {
				return otherRestore(name)
			}
		}
		dead = append(dead, found...)
	}
}

func otherRestore(staging string) error {
	return fmt.Errorf("another homebutler restore is replacing the same data, in %s; wait for it to finish", staging)
}

// unpack runs stageScript, and returns the staging it stopped at.
func (v *volumeTarget) unpack(j *job, dead []string) (found []string, err error) {
	f, err := os.Open(v.payload)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	// Wrapped, so that the client reads from a pipe this process feeds and
	// not from the file itself: when the process dies the input ends.
	out, err := j.helper(helperRun{
		mounts: []string{v.mount()},
		script: stageScript,
		args:   slices.Concat([]string{v.dir}, dead, []string{"--"}, v.leftOut),
		stdin:  struct{ io.Reader }{f},
	})
	return ourNames(out), err
}

// keepScript copies the volume, without the staging and the old data of earlier
// restores in it, to /kept, or nowhere when it is given no name for the note
// there. Before that it deals with a swap that was cut off by the daemon or the
// machine going down: during its first half the old entries are partly in old/,
// and belong back; after it, old/ is a second copy of what an earlier kept volume
// holds, and the volume is taken as it is.
var keepScript = helperWatchdog + stagingFunc + `(
set -e -o pipefail
cd /target
own=$1
note=$2
for d in ` + stagingGlob + `; do
  if [ "$d" = "$own" ] || ! staging "$d"; then continue; fi
  if [ -d "$d/old" ] && [ ! -e "$d/swapping" ]; then
    for e in "$d"/old/* "$d"/old/.[!.]* "$d"/old/..?*; do
      n=${e##*/}
      if { [ -e "$e" ] || [ -L "$e" ]; } && [ ! -e "$n" ] && [ ! -L "$n" ]; then mv -- "$e" "./$n"; fi
    done
  fi
  rm -rf -- "$d"
done
if [ -z "$note" ]; then exit 0; fi
if [ -z "$(find . -mindepth 1 -maxdepth 1 ! -name "$own"` + notInside + ` | head -n 1)" ]; then echo empty; exit 0; fi
echo "homebutler was copying old data here when it was stopped. The copy is not complete, and the volume it came from was not changed. This volume can be removed." > "/kept/$note"
set -- --exclude "./$own"
for d in ` + strings.Join(insideGlobs, " ") + `; do
  if [ -d "$d" ] && [ ! -L "$d" ]; then set -- "$@" --exclude "./$d"; fi
done
tar cf - "$@" . | tar xf - --numeric-owner -C /kept
sync -f /kept 2>/dev/null || sync
rm "/kept/$note"
) &
wait $!
`

func (v *volumeTarget) keep(j *job) error {
	if !v.existed {
		return nil
	}
	if v.noKeep {
		// Only what a killed run left is put right. The swap itself keeps the
		// old data in the volume until finish.
		_, err := j.helper(helperRun{mounts: []string{v.mount()}, script: keepScript, args: []string{v.dir, ""}})
		return err
	}
	name := v.volume
	if len(name) > 200 {
		name = name[:200] // docker's limit is 255
	}
	name += keptInfix + time.Now().Format(stampLayout) + "-" + randomHex(2)
	if _, err := j.docker("volume", "create", "--label", keptLabel+"="+v.volume, "--label", keptByLabel+"="+j.id, name); err != nil {
		return fmt.Errorf("create a volume for the old data: %w", err)
	}
	v.keptVolume = name
	out, err := j.helper(helperRun{
		mounts: []string{v.mount(), name + ":/kept"},
		script: keepScript,
		args:   []string{v.dir, keptUnfinished},
	})
	if err != nil {
		err = fmt.Errorf("copy the old data to volume %s: %w", name, err)
		if strings.Contains(strings.ToLower(err.Error()), "no space left") {
			disk := "Docker's own disk"
			if root, rerr := j.docker("info", "--format", "{{.DockerRootDir}}"); rerr == nil && root != "" {
				disk += " (" + root + ")"
			}
			err = fmt.Errorf("%w. The copy goes to %s, wherever %s itself is. Free some space there, or run homebutler restore with --no-keep to delete the old data instead of keeping it", err, disk, v.volume)
		}
		return err
	}
	if out == "empty" {
		v.dropKept(j)
	}
	return nil
}

func (v *volumeTarget) dropKept(j *job) {
	if v.keptVolume == "" {
		return
	}
	if _, err := j.docker("volume", "rm", v.keptVolume); err == nil {
		v.keptVolume = ""
	}
}

// moveAll defines a shell function that renames everything at the top of one
// folder into another, but for what a restore kept there, and fails unless all of
// it went. busybox find does not
// pass on the failure of a command it ran, so what is left is looked at.
var moveAll = `
left() { find . -mindepth 1 -maxdepth 1 ! -name "$skip"` + notInside + ` | head -n 1; }
moveall() {
  cd "$1" || return 1
  find . -mindepth 1 -maxdepth 1 ! -name "$skip"` + notInside + ` -exec sh -c 'd=$1; shift; mv -- "$@" "$d"' sh "$2" {} +
  [ -z "$(left)" ]
}
meta() { set -- $(cat "$1"); chown "$1" /target && chmod "$2" /target; }
W=/target/$1
`

// swapScript renames the old entries into old/, then the new ones up, and
// gives the volume's top folder its archived owner and mode. The empty file
// swapping stands between the halves; undoScript and keepScript read it. It
// prints what earlier restores kept in the volume.
var swapScript = moveAll + `
stat -c '%u:%g %a' /target > "$W/was" || exit 1
if [ "$2" = root ]; then stat -c '%u:%g %a' "$W/new" > "$W/is" || exit 1; else cp "$W/was" "$W/is" || exit 1; fi
mkdir "$W/old" || exit 1
skip=$1
moveall /target "$W/old" || exit 1
: > "$W/swapping" || exit 1
skip=
moveall "$W/new" /target || exit 1
meta "$W/is" || exit 1
sync -f /target 2>/dev/null || sync
cd /target || exit 1
for d in ` + strings.Join(insideGlobs, " ") + `; do if [ -d "$d" ]; then echo "$d"; fi; done
`

// spareScript gives the old data the name $2 at the top of the volume instead of
// deleting it with the staging, and says so when there was any.
const spareScript = `
cd /target || exit 1
if [ -d "$1/old" ] && ! rmdir "$1/old" 2>/dev/null; then
  if [ -e "$2" ]; then echo "$2 is already there" >&2; exit 1; fi
  chmod 700 "$1/old" && mv -- "$1/old" "$2" || exit 1
  echo spared
fi
rm -rf -- "$1"
`

// undoScript takes a swap back from wherever it stopped.
var undoScript = moveAll + `
[ -d "$W/old" ] || exit 0
if [ -e "$W/swapping" ]; then
  skip=$1
  moveall /target "$W/new" || exit 1
  rm "$W/swapping"
fi
# An app that was started meanwhile may have made files anew under old names.
cd "$W/old" || exit 1
for e in * .[!.]* ..?*; do
  if { [ -e "$e" ] || [ -L "$e" ]; } && { [ -e "/target/$e" ] || [ -L "/target/$e" ]; }; then
    mkdir -p "$W/anew" && mv -- "/target/$e" "$W/anew/" || exit 1
  fi
done
skip=
moveall "$W/old" /target || exit 1
meta "$W/was" || exit 1
rmdir "$W/old"
`

func (v *volumeTarget) swap(j *job) error {
	v.swapped = true
	root := "keep"
	if v.hasRoot {
		root = "root"
	}
	out, err := j.helper(helperRun{mounts: []string{v.mount()}, script: swapScript, args: []string{v.dir, root}, finish: true})
	if err != nil {
		return err
	}
	v.insideBefore = ourNames(out)
	if len(v.insideBefore) > 0 {
		v.findMountpoint(j)
	}
	return nil
}

func (v *volumeTarget) findMountpoint(j *job) {
	if at, err := j.docker("volume", "inspect", "--format", "{{.Mountpoint}}", v.volume); err == nil {
		v.mountpoint = at
	}
}

func (v *volumeTarget) undo(j *job) error {
	if !v.swapped {
		return nil
	}
	_, err := j.helper(helperRun{mounts: []string{v.mount()}, script: undoScript, args: []string{v.dir}, finish: true})
	if err == nil {
		v.swapped = false
	}
	return err
}

func (v *volumeTarget) finish(j *job) error {
	if v.spare && v.noKeep && v.existed {
		v.findMountpoint(j)
		// Named before it is moved: when that fails the old data is where the
		// swap put it, and the next restore of this volume deletes that.
		v.inside, v.spared = v.dir+"/old", true
		name := insidePrefix + time.Now().Format(stampLayout)
		out, err := j.helper(helperRun{mounts: []string{v.mount()}, script: spareScript, args: []string{v.dir, name}, finish: true})
		if err != nil {
			return fmt.Errorf("%w; copy the old data in %s before you restore %s again, because that deletes it", err, v.inside, v.volume)
		}
		v.inside, v.spared = name, out == "spared"
		return nil
	}
	return v.clear(j)
}

// clear removes the staging, and with --no-keep the old data in it.
func (v *volumeTarget) clear(j *job) error {
	_, err := j.helper(helperRun{mounts: []string{v.mount()}, script: `rm -rf -- "/target/$1"`, args: []string{v.dir}, finish: true})
	return err
}

func (v *volumeTarget) discard(j *job) error {
	v.dropKept(j)
	if !v.staged {
		return nil
	}
	if !v.existed {
		_, err := j.docker("volume", "rm", v.volume)
		if err != nil && strings.Contains(strings.ToLower(err.Error()), "no such volume") {
			return nil
		}
		return err
	}
	return v.clear(j)
}

func (v *volumeTarget) kept() []keptCopy {
	var out []keptCopy
	if v.keptVolume != "" {
		out = append(out, keptCopy{volume: v.keptVolume})
	}
	for _, name := range v.earlierKept {
		out = append(out, keptCopy{volume: name, earlier: true})
	}
	if v.spared {
		out = append(out, v.keptInside(v.inside, false))
	}
	for _, name := range v.insideBefore {
		out = append(out, v.keptInside(name, true))
	}
	return out
}

// keptInside is old data in a folder of the volume itself. It is reported by its
// path and never by the volume, which is the one the app is running on.
func (v *volumeTarget) keptInside(name string, earlier bool) keptCopy {
	return keptCopy{
		path:    path.Join(v.mountpoint, name),
		earlier: earlier,
		remove:  "docker run --rm -v " + v.volume + ":/v " + helperImage + " rm -rf " + util.ShellQuote("/v/"+name),
	}
}
