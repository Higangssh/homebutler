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
	"strings"
	"time"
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
}

func (v *volumeTarget) name() string { return v.volume }
func (v *volumeTarget) place() place { return place{volume: v.volume} }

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

// findEarlier lists the kept volumes of earlier restores, and removes the ones
// a kill cut short: the swap comes after the copy, so the data such a copy was
// made from never left the volume.
func (v *volumeTarget) findEarlier(j *job) error {
	out, err := j.docker("volume", "ls", "-q", "--filter", "label="+keptLabel+"="+v.volume)
	if err != nil {
		return err
	}
	for _, name := range strings.Fields(out) {
		state, err := j.helper(helperRun{
			mounts: []string{name + ":/kept:ro"},
			script: `[ -e "/kept/$1" ] && echo unfinished; true`,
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
	gz, err := gzip.NewReader(&stoppableReader{ctx, f})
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
		// Only noted. What is left out is up to tar and the pattern
		// stageScript gives it, so every member is held to the rules below.
		if rest, ok := strings.CutPrefix(hdr.Name, "./"); ok {
			top, _, _ := strings.Cut(rest, "/")
			leaveOut(top)
		}
		if links[name] {
			// Whether tar replaces the link or writes through it is up to
			// the tar. A backup never holds one name twice.
			return false, fmt.Errorf("refusing member %q: the archive already holds a symlink of that name", hdr.Name)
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
	if _, err := io.Copy(io.Discard, gz); err != nil && !errors.Is(err, gzip.ErrHeader) {
		return false, fmt.Errorf("read the archived data: %w", err)
	}
	return hasRoot, nil
}

// stageScript unpacks stdin into $1/new in the volume. Staging a killed run
// left is removed first, unless a swap had begun from it: that one may hold
// old data, and waits for keepScript, when no container is using the volume.
// What the archive has of earlier restores is not unpacked; see leaveOut.
const stageScript = `set -e
cd /target
for d in ` + stagePrefix + `*; do
  if [ -d "$d" ] && [ ! -e "$d/old" ]; then rm -rf -- "$d"; fi
done
mkdir -m 700 "$1"
mkdir "$1/new"
into=$1/new
set --
for p in ` + stagePrefix + ` ` + insidePrefix + `; do set -- "$@" --exclude "./$p*"; done
tar xzf - --numeric-owner "$@" -C "$into"
sync -f . 2>/dev/null || sync
`

func (v *volumeTarget) stage(j *job) error {
	f, err := os.Open(v.payload)
	if err != nil {
		return err
	}
	defer f.Close()
	v.staged = true
	// Wrapped, so that the client reads from a pipe this process feeds and
	// not from the file itself: when the process dies the input ends.
	_, err = j.helper(helperRun{
		mounts: []string{v.mount()},
		script: stageScript,
		args:   []string{v.dir},
		stdin:  struct{ io.Reader }{f},
	})
	return err
}

// keepScript copies the volume, without the staging in it, to /kept, or
// nowhere when it is given no name for the note there. Before that it deals with a swap that was cut off by the daemon or the machine
// going down: during its first half the old entries are partly in old/, and
// belong back; after it, old/ is a second copy of what an earlier kept volume
// holds, and the volume is taken as it is.
const keepScript = helperWatchdog + `(
set -e -o pipefail
cd /target
for d in ` + stagePrefix + `*; do
  if [ ! -d "$d" ] || [ "$d" = "$1" ]; then continue; fi
  if [ -d "$d/old" ] && [ ! -e "$d/swapping" ]; then
    for e in "$d"/old/* "$d"/old/.[!.]* "$d"/old/..?*; do
      n=${e##*/}
      if { [ -e "$e" ] || [ -L "$e" ]; } && [ ! -e "$n" ] && [ ! -L "$n" ]; then mv -- "$e" "./$n"; fi
    done
  fi
  rm -rf -- "$d"
done
if [ -z "$2" ]; then exit 0; fi
if [ -z "$(find . -mindepth 1 -maxdepth 1 ! -name "$1" | head -n 1)" ]; then echo empty; exit 0; fi
echo "homebutler was copying old data here when it was stopped. The copy is not complete, and the volume it came from was not changed. This volume can be removed." > "/kept/$2"
tar cf - --exclude "./$1" . | tar xf - --numeric-owner -C /kept
sync -f /kept 2>/dev/null || sync
rm "/kept/$2"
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
	if _, err := j.docker("volume", "create", "--label", keptLabel+"="+v.volume, name); err != nil {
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
// folder into another, and fails unless all of it went. busybox find does not
// pass on the failure of a command it ran, so what is left is looked at.
const moveAll = `
left() { find . -mindepth 1 -maxdepth 1 ! -name "$skip" | head -n 1; }
moveall() {
  cd "$1" || return 1
  find . -mindepth 1 -maxdepth 1 ! -name "$skip" -exec sh -c 'd=$1; shift; mv -- "$@" "$d"' sh "$2" {} +
  [ -z "$(left)" ]
}
meta() { set -- $(cat "$1"); chown "$1" /target && chmod "$2" /target; }
W=/target/$1
`

// swapScript renames the old entries into old/, then the new ones up, and
// gives the volume's top folder its archived owner and mode. The empty file
// swapping stands between the halves; undoScript and keepScript read it.
const swapScript = moveAll + `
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
`

// undoScript takes a swap back from wherever it stopped.
const undoScript = moveAll + `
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
	_, err := j.helper(helperRun{mounts: []string{v.mount()}, script: swapScript, args: []string{v.dir, root}, finish: true})
	return err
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
	return v.finish(j)
}

func (v *volumeTarget) kept() []keptCopy {
	var out []keptCopy
	if v.keptVolume != "" {
		out = append(out, keptCopy{volume: v.keptVolume})
	}
	for _, name := range v.earlierKept {
		out = append(out, keptCopy{volume: name, earlier: true})
	}
	return out
}
