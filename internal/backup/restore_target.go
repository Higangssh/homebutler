package backup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// restoreTarget is one place a restore replaces: a Docker volume, a host folder
// or a single host file. The steps are run for every target of a restore before the next one
// begins, so nothing changes anywhere until everything has been unpacked, and
// each step before swap can be given up without the old data noticing.
type restoreTarget interface {
	// name is what messages call it: the volume's name or the host path.
	name() string
	// place is where its data lives, to find the containers that use it.
	place() place
	// prepare looks for what would make the swap fail, while it is free to
	// say so.
	prepare(j *job) error
	// stage unpacks and checks the payload beside the target.
	stage(j *job) error
	// keep saves the old data, for a target where the swap itself cannot.
	// No container is using the target by now.
	keep(j *job) error
	// swap puts the staged data in place.
	swap(j *job) error
	// undo takes a finished or half-finished swap back.
	undo(j *job) error
	// spareOld makes finish leave the old data in place and named, although
	// --no-keep was given.
	spareOld()
	// finish removes what is only needed until every swap has succeeded, and
	// with --no-keep the old data.
	finish(j *job) error
	// discard removes what stage and keep left, after undo or instead of swap.
	discard(j *job) error
	// kept is where the old data is, and what earlier restores left there.
	kept() []keptCopy
	// claims are the mounts of the archive this target answers for.
	claims() *claimList
}

// claim is one mount in the manifest, as it is reported.
type claim struct{ service, typ, target string }

type claimList struct {
	restored []claim
	refused  []RefusedMount
	leftOut  []string
}

// leaveOut keeps what an earlier restore had put at the top of a mount, its
// old data or its staging, from being restored as if it were the app's. A
// backup taken while it was there holds it, and restoring that one failed for
// as long as the original was still in the folder.
func (c *claimList) leaveOut(top string) bool {
	if !ourFolder(top) {
		return false
	}
	if !slices.Contains(c.leftOut, top) {
		c.leftOut = append(c.leftOut, top)
	}
	return true
}

func (c *claimList) claims() *claimList { return c }

type keptCopy struct {
	path    string
	volume  string
	earlier bool
	// remove deletes it, for one that lies where rm cannot reach.
	remove string
}

// bindTarget is a folder on the host, or one file.
//
// The usual swap is two renames in the parent folder: the old folder gets a
// name that says what it is, the staged one gets its place. That is as good as
// instant, needs no permission on what is inside the old folder, and leaves
// the old data untouched under its new name.
//
// A folder that is itself a mount point, or whose parent this user cannot
// write to, cannot be renamed. Its contents are swapped instead, entry by
// entry, and the old ones stay in a hidden folder inside the target, which is
// the only place sure to be on the same filesystem. The result says so,
// because the app will see that folder.
//
// A file is swapped by the same two renames, and has no inside to fall back on:
// one that cannot be renamed is refused before anything changes.
type bindTarget struct {
	claimList
	path    string // resolved; no part of it is a symlink
	payload string
	file    bool // the payload is one file, and so is the target
	noKeep  bool
	nested  []nestedPayload
	asRoot  func(op string, cause error) error

	existed     bool
	inPlace     bool
	mountPoint  bool
	madeParent  string // topmost folder created to hold the target
	stageDir    string // holds the new data, and stays until the restore is over
	keptPath    string
	keptDone    bool        // the old folder has been renamed to keptPath
	placed      bool        // the staged data has been renamed to path
	put         os.FileInfo // what it was, for undo to know it by
	hold        *os.File    // it, open; see holdOpen
	earlierKept []string
	lostOwner   int      // a user the archive gives files to and this one cannot
	lostGroup   int      // the same for a group
	noPipes     []string // named pipes that the filesystem here cannot hold
}

// nestedPayload is a mount that lies inside another one of the same archive.
// It is unpacked into the staged copy of the outer one. The two used to be
// written one over the other in manifest order; both came from one backup, and
// the inner mount's own payload is the one that speaks for its folder.
type nestedPayload struct {
	rel     string
	payload string
	file    bool
	claim   claim
}

func (b *bindTarget) name() string { return b.path }
func (b *bindTarget) place() place { return place{paths: []string{b.path}} }

func (b *bindTarget) spareOld() { b.noKeep = false }

// newRoot is the staged folder or file that takes the target's place. It is not
// stageDir itself: that one is what tells another restore that this one is at
// work, and it can still have to put things back after the swap.
func (b *bindTarget) newRoot() string { return filepath.Join(b.stageDir, "new") }

func (b *bindTarget) prepare(j *job) error {
	parent := filepath.Dir(b.path)
	if parent == b.path {
		return fmt.Errorf("refusing to replace %s, the root of the filesystem", b.path)
	}
	// What the restore itself needs must not be inside what it moves away.
	for what, p := range map[string]string{"the backup folder": j.folder, "the folder the archive is unpacked in": os.TempDir()} {
		if _, inside := pathInside(b.path, p); inside {
			return fmt.Errorf("%s (%s) is inside %s, which this restore replaces; copy the archive somewhere else, or set TMPDIR to somewhere else, and restore from there", what, p, b.path)
		}
	}

	info, err := os.Lstat(b.path)
	switch {
	case err == nil:
		b.existed = true
	case !os.IsNotExist(err):
		return b.asRoot("cannot read "+b.path, err)
	}

	if b.existed && b.file && !info.Mode().IsRegular() {
		// Docker makes a folder of this name when it starts a container and
		// the file is missing. Whatever it is, it is not what was backed up.
		return fmt.Errorf("%s was a file when it was backed up and is not one now; move it away and restore again", b.path)
	}
	if b.existed {
		for _, m := range mountPoints() {
			if m == b.path {
				b.mountPoint = true
			} else if strings.HasPrefix(m, b.path+string(filepath.Separator)) {
				// The rename would take that filesystem along with the old
				// data, and the new data would land on this disk instead.
				return fmt.Errorf("%s has another filesystem mounted inside it, at %s; restore replaces the whole folder, so unmount that first", b.path, m)
			}
		}
		// Not for a file: an overlay filesystem may report another device for
		// a file than for the folder it is in.
		if up, err := os.Stat(parent); err == nil && !b.file && !sameFilesystem(info, up) {
			b.mountPoint = true
		}
		if b.mountPoint && b.file {
			return fmt.Errorf("%s is a mount point itself, so it cannot be replaced from here; mount the folder it is in instead, or restore on the host", b.path)
		}
		if b.mountPoint && !info.IsDir() {
			return fmt.Errorf("%s is a mount point but not a folder, and the archive holds a folder", b.path)
		}
		if uid, foreign := foreignOwner(b.path); foreign {
			// Renaming would go through, and the app would then find files
			// it does not own: Postgres refuses to start on them.
			what := "holds files of"
			if b.file {
				what = "belongs to"
			}
			return b.asRoot(fmt.Sprintf("%s %s another user (uid %d), and only root can give the restored files back to them", b.path, what, uid), nil)
		}
	} else if err := b.makeParent(parent); err != nil {
		return err
	}

	b.sweepBeside()
	b.inPlace = b.mountPoint
	if !b.inPlace {
		b.stageDir = filepath.Join(parent, "."+filepath.Base(b.path)+stagePrefix+j.id)
		err := os.Mkdir(b.stageDir, 0o700)
		if err != nil && (!b.existed || !info.IsDir()) {
			b.stageDir = ""
			return b.asRoot("cannot create a folder in "+parent, err)
		}
		// The parent is not ours to write to; the folder itself may be.
		b.inPlace = err != nil
	}
	if b.inPlace {
		b.stageDir = filepath.Join(b.path, stagePrefix+j.id)
		if err := os.Mkdir(b.stageDir, 0o700); err != nil {
			b.stageDir = ""
			return b.asRoot("cannot write to "+b.path, err)
		}
	}
	if err := b.otherRestore(); err != nil {
		return err
	}
	// Not before: what a restore that still runs has kept is no earlier one's.
	b.earlierKept = b.keptBefore()
	return nil
}

// otherRestore refuses a target another restore is at work on, or on a folder
// around it, or right inside it. This one has made its own staging by now, so of
// two that start together at least one sees the other.
func (b *bindTarget) otherRestore() error {
	running := func(folder string, is func(name string) bool) error {
		entries, _ := os.ReadDir(folder)
		for _, e := range entries {
			// Its staging is ".<name>" and then what stagingName is, beside the
			// target, or only the second, inside it.
			at := filepath.Join(folder, e.Name())
			i := strings.LastIndex(e.Name(), stagePrefix)
			if i >= 0 && at != b.stageDir && is(e.Name()[:i]) && restoreRuns(e.Name()[i:]) {
				return otherRestore(at)
			}
		}
		return nil
	}
	if err := running(b.path, func(string) bool { return true }); err != nil {
		return err
	}
	for at := b.path; at != filepath.Dir(at); at = filepath.Dir(at) {
		if err := running(filepath.Dir(at), func(name string) bool { return name == "" || name == "."+filepath.Base(at) }); err != nil {
			return err
		}
	}
	return nil
}

// makeParent creates the folders above a target that is not there at all, as
// on a new machine.
func (b *bindTarget) makeParent(parent string) error {
	missing := parent
	for {
		if _, err := os.Lstat(filepath.Dir(missing)); err == nil {
			break
		}
		missing = filepath.Dir(missing)
	}
	if _, err := os.Lstat(parent); err != nil {
		b.madeParent = missing
	}
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return b.asRoot("cannot create "+parent, err)
	}
	return nil
}

// sweepBeside removes staging that a killed run left next to the target. It
// was never in use, and may be what filled the disk.
func (b *bindTarget) sweepBeside() {
	parent := filepath.Dir(b.path)
	prefix := "." + filepath.Base(b.path) + stagePrefix
	entries, _ := os.ReadDir(parent)
	for _, e := range entries {
		if id, ok := strings.CutPrefix(e.Name(), prefix); ok && jobID.MatchString(id) && !ownerRuns(id) {
			_ = removeTree(filepath.Join(parent, e.Name()))
		}
	}
	// Inside the target, only staging that no swap had begun from: the rest
	// may hold old data, and waits until the containers are stopped.
	for _, w := range b.leftoversInside() {
		if _, err := os.Lstat(filepath.Join(w, "kept")); os.IsNotExist(err) {
			_ = removeTree(w)
		}
	}
}

func (b *bindTarget) leftoversInside() []string {
	var out []string
	entries, _ := os.ReadDir(b.path)
	for _, e := range entries {
		if m := stagingName.FindStringSubmatch(e.Name()); m != nil && e.IsDir() && !ownerRuns(m[1]) {
			if w := filepath.Join(b.path, e.Name()); w != b.stageDir {
				out = append(out, w)
			}
		}
	}
	return out
}

// keptBefore lists the old data earlier restores of this target left. A
// restore that was killed never said where it put it.
func (b *bindTarget) keptBefore() []string {
	var out []string
	parent := filepath.Dir(b.path)
	entries, _ := os.ReadDir(parent)
	for _, e := range entries {
		if stamp, ok := strings.CutPrefix(e.Name(), filepath.Base(b.path)+keptInfix); ok && keptStamp.MatchString(stamp) {
			out = append(out, filepath.Join(parent, e.Name()))
		}
	}
	entries, _ = os.ReadDir(b.path)
	for _, e := range entries {
		if e.IsDir() && insideName.MatchString(e.Name()) {
			out = append(out, filepath.Join(b.path, e.Name()))
		}
	}
	return out
}

func (b *bindTarget) stage(j *job) error {
	root := b.newRoot()
	if b.file {
		if err := b.unpackFile(j, b.payload, root, b.path); err != nil {
			return err
		}
		for _, n := range b.nested {
			b.refuse(n.claim, fmt.Sprintf("bind target %s lies inside %s, which is a file in this archive", n.claim.target, b.path))
		}
		flushFilesystem(root)
		return nil
	}
	if err := os.Mkdir(root, 0o700); err != nil {
		return err
	}
	if err := b.unpack(j, b.payload, root, b.path); err != nil {
		return err
	}
	for _, n := range b.nested {
		dest, reason := stagedPlace(root, n.rel)
		if reason != "" {
			b.refuse(n.claim, fmt.Sprintf("bind target %s %s, which is outside every permitted root", n.claim.target, reason))
			continue
		}
		if err := removeTree(dest); err != nil {
			return err
		}
		live := filepath.Join(b.path, n.rel)
		if n.file {
			if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
				return err
			}
			if err := b.unpackFile(j, n.payload, dest, live); err != nil {
				return err
			}
		} else if err := b.unpack(j, n.payload, dest, live); err != nil {
			return err
		}
		b.restored = append(b.restored, n.claim)
	}
	flushFilesystem(root)
	return nil
}

func (b *bindTarget) refuse(c claim, reason string) {
	b.refused = append(b.refused, RefusedMount{Service: c.service, Type: c.typ, Target: c.target, Reason: reason})
}

// unpackFile puts one file in dest, standing in for the file live.
func (b *bindTarget) unpackFile(j *job, payload, dest, live string) error {
	return unpackFile(j.ctx, payload, dest, func() {
		if info, err := os.Lstat(live); err == nil && info.Mode().IsRegular() {
			copyXattrs(live, dest)
		}
	}, b.loseOwner, b.loseGroup)
}

// loseOwner notes a user the archive gives files to and this one cannot. Root's
// files are left out for the reason foreignOwner does.
func (b *bindTarget) loseOwner(uid int) {
	if uid != 0 {
		b.lostOwner = uid
	}
}

func (b *bindTarget) loseGroup(gid int) {
	if gid != 0 {
		b.lostGroup = gid
	}
}

// unpack puts one payload in dest, standing in for the folder live.
func (b *bindTarget) unpack(j *job, payload, dest, live string) error {
	old, err := os.Lstat(live)
	known := err == nil && old.IsDir()
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	if known {
		copyXattrs(live, dest)
	}
	hasRoot, err := extractTree(j.ctx, payload, dest, extractOptions{
		asOriginal: true,
		leaveOut:   b.leaveOut,
		lostOwner:  b.loseOwner,
		lostGroup:  b.loseGroup,
		noPipe:     func(rel string) { b.noPipes = append(b.noPipes, filepath.Join(live, rel)) },
		dirMade: func(rel, path string) {
			if !known {
				return
			}
			was := filepath.Join(live, rel)
			if info, err := os.Lstat(was); err == nil && info.IsDir() {
				copyXattrs(was, path)
			}
		},
	})
	if err != nil {
		return err
	}
	if hasRoot {
		return nil
	}
	// An archive homebutler did not write may say nothing about the folder
	// itself. It stays as it was, or as a new folder is made.
	mode := os.FileMode(0o755)
	if known {
		mode = old.Mode() & (os.ModePerm | os.ModeSetgid | os.ModeSticky)
		uid, ok1 := ownerOf(old)
		gid, ok2 := groupOf(old)
		if ok1 && ok2 && os.Geteuid() == 0 {
			if err := os.Lchown(dest, uid, gid); err != nil {
				return err
			}
		}
	}
	return os.Chmod(dest, mode)
}

// stagedPlace resolves a nested mount inside the staged outer one, and says why
// it may not be written there. The outer payload is the archive's to choose:
// a symlink in it, on the way to the inner mount, would send the inner payload
// wherever it points (#91). On disk the link does not exist yet, so the check
// on the live path that every mount goes through cannot see it.
func stagedPlace(root, rel string) (dest, reason string) {
	at := root
	for _, part := range strings.Split(filepath.Clean(rel), string(filepath.Separator)) {
		if part == ".." {
			return "", "climbs out of the mount it lies in"
		}
		at = filepath.Join(at, part)
		info, err := os.Lstat(at)
		if err != nil {
			continue // not there yet, so created here
		}
		if info.Mode()&os.ModeSymlink != 0 {
			to, _ := os.Readlink(at)
			return "", "goes through a symlink another mount of this archive puts there, to " + to
		}
	}
	return at, ""
}

// keep puts right what a killed run left inside the target. The old data
// itself is kept by the swap.
func (b *bindTarget) keep(*job) error {
	for _, w := range b.leftoversInside() {
		// The first half of a swap moves the old entries out. Cut off there,
		// the old data is in two places, and this puts it back in one.
		name, err := readRegular(filepath.Join(w, "kept")) // the app can write here
		_, halfway := os.Lstat(filepath.Join(w, "swapping"))
		if err == nil && os.IsNotExist(halfway) {
			from := filepath.Join(b.path, filepath.Base(string(name)))
			if info, err := os.Lstat(from); err == nil && info.IsDir() && insideName.MatchString(filepath.Base(from)) {
				// A name the app has written again since stays in from,
				// which is reported as kept by an earlier restore.
				taken := func(e os.DirEntry) bool {
					_, err := os.Lstat(filepath.Join(b.path, e.Name()))
					return err == nil
				}
				if err := moveEntries(from, b.path, taken); err != nil {
					return fmt.Errorf("put back what an interrupted restore had moved to %s: %w", from, err)
				}
				_ = os.Remove(from)
			}
		}
		if err := removeTree(w); err != nil {
			return err
		}
	}
	b.earlierKept = b.keptBefore()
	return nil
}

func (b *bindTarget) swap(j *job) error {
	// Again, at the moment of writing: every check so far was made on the
	// path as it was when the restore began.
	real, err := resolvePath(b.path)
	if err != nil {
		return err
	}
	if real != b.path {
		return fmt.Errorf("%s now leads to %s; it was changed while the restore ran", b.path, real)
	}
	info, err := os.Lstat(b.path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	b.existed = err == nil

	stamp := time.Now().Format(stampLayout)
	if b.inPlace {
		if !b.existed || !info.IsDir() {
			return fmt.Errorf("%s was replaced while the restore ran", b.path)
		}
		return b.swapInside(stamp)
	}
	if b.existed && b.file && !info.Mode().IsRegular() {
		return fmt.Errorf("%s was replaced while the restore ran", b.path)
	}
	if b.existed {
		kept, err := unusedName(b.path+keptInfix+stamp, b.file)
		if err != nil {
			return b.asRoot("cannot move "+b.path+" aside", err)
		}
		if err := os.Rename(b.path, kept); err != nil {
			if b.file {
				_ = os.Remove(kept) // the empty one from unusedName
			}
			return b.asRoot("cannot move "+b.path+" aside", err)
		}
		b.keptPath, b.keptDone = kept, true
	}
	if b.put, b.hold, err = holdOpen(b.newRoot()); err != nil {
		return err
	}
	if err := moveEntry(b.newRoot(), b.path); err != nil {
		return b.asRoot("cannot put the restored data at "+b.path, err)
	}
	b.placed = true
	return nil
}

// swapInside swaps the contents of a folder that cannot be renamed.
func (b *bindTarget) swapInside(stamp string) error {
	kept, err := unusedName(filepath.Join(b.path, insidePrefix+stamp), false)
	if err != nil {
		return err
	}
	if err := os.Mkdir(kept, 0o700); err != nil {
		return b.asRoot("cannot write to "+b.path, err)
	}
	b.keptPath = kept
	// Written before the first move, so that a run after a kill knows which
	// folder the entries went to; see keep.
	if err := os.WriteFile(filepath.Join(b.stageDir, "kept"), []byte(filepath.Base(kept)), 0o600); err != nil {
		return err
	}
	b.keptDone = true
	if err := moveEntries(b.path, kept, b.staysInside); err != nil {
		return b.asRoot("cannot move the old files in "+b.path+" aside", err)
	}
	if err := os.WriteFile(filepath.Join(b.stageDir, "swapping"), nil, 0o600); err != nil {
		return err
	}
	b.placed = true
	root := b.newRoot()
	if err := moveEntries(root, b.path, b.skipsLostFound); err != nil {
		return b.asRoot("cannot move the restored files into "+b.path, err)
	}
	return copyOwnerAndMode(root, b.path)
}

// staysInside are the entries of an in-place target that are not its data.
func (b *bindTarget) staysInside(e os.DirEntry) bool {
	return e.IsDir() && ourFolder(e.Name()) || b.skipsLostFound(e)
}

// skipsLostFound leaves the folder fsck uses at the top of a disk alone.
func (b *bindTarget) skipsLostFound(e os.DirEntry) bool {
	return b.mountPoint && e.Name() == "lost+found"
}

func (b *bindTarget) letGo() {
	if b.hold != nil {
		_ = b.hold.Close()
		b.hold = nil
	}
}

// undo moves away only what this restore put there. Another one is refused while
// this one runs, but it may not have been able to see it.
func (b *bindTarget) undo(*job) error {
	defer b.letGo()
	if b.inPlace {
		for _, kept := range b.keptBefore() {
			if kept != b.keptPath && !slices.Contains(b.earlierKept, kept) {
				return fmt.Errorf("another restore has replaced it since, and kept what was there in %s", kept)
			}
		}
		if b.placed {
			if err := moveEntries(b.path, b.newRoot(), b.staysInside); err != nil {
				return err
			}
			b.placed = false
			_ = os.Remove(filepath.Join(b.stageDir, "swapping"))
		}
		if b.keptDone {
			if err := moveEntries(b.keptPath, b.path, nil); err != nil {
				return err
			}
			b.keptDone = false
			_ = os.Remove(b.keptPath)
			b.keptPath = ""
		}
		return nil
	}
	if b.placed {
		switch now, err := os.Lstat(b.path); {
		case os.IsNotExist(err):
		case err != nil:
			return err
		case !os.SameFile(now, b.put):
			return errors.New("something else has replaced it since")
		default:
			if err := moveEntry(b.path, b.newRoot()); err != nil {
				return err
			}
		}
		b.placed = false
	}
	if b.keptDone {
		if err := os.Rename(b.keptPath, b.path); err != nil {
			return err
		}
		b.keptDone, b.keptPath = false, ""
	}
	return nil
}

func (b *bindTarget) finish(*job) error {
	b.letGo()
	if b.noKeep && b.keptPath != "" {
		if err := removeTree(b.keptPath); err != nil {
			return err // still listed as kept
		}
		b.keptPath = ""
		if !b.inPlace {
			// What earlier restores kept inside the old folder went with it.
			b.earlierKept = slices.DeleteFunc(b.earlierKept, func(p string) bool {
				return strings.HasPrefix(p, b.path+string(filepath.Separator))
			})
		}
	}
	if b.inPlace {
		if entries, err := os.ReadDir(b.keptPath); err == nil && len(entries) == 0 {
			_ = os.Remove(b.keptPath)
			b.keptPath = ""
		}
	}
	return removeTree(b.stageDir)
}

func (b *bindTarget) discard(*job) error {
	b.letGo()
	var err error
	if b.stageDir != "" {
		err = removeTree(b.stageDir)
	}
	if b.madeParent != "" {
		// Only the empty folders this run made; os.Remove refuses the rest.
		for at := filepath.Dir(b.path); ; at = filepath.Dir(at) {
			if os.Remove(at) != nil || at == b.madeParent {
				break
			}
		}
	}
	return err
}

func (b *bindTarget) kept() []keptCopy {
	var out []keptCopy
	if b.keptPath != "" {
		out = append(out, keptCopy{path: b.keptPath})
	}
	for _, p := range b.earlierKept {
		if b.keptPath != "" && !b.inPlace {
			// What lay inside the old folder went aside with it.
			if rel, inside := strings.CutPrefix(p, b.path+string(filepath.Separator)); inside {
				p = filepath.Join(b.keptPath, rel)
			}
		}
		out = append(out, keptCopy{path: p, earlier: true})
	}
	return out
}

// unusedName is base, or base with a number, whichever is free. rename would
// replace an empty folder of that name without a word, and a file whatever is in
// it. A restore that this one cannot see could take the name meanwhile, so for a
// file it is taken here, with an empty one for the rename to replace.
func unusedName(base string, file bool) (string, error) {
	for i := 1; i < 100; i++ {
		name := base
		if i > 1 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		if file {
			f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err == nil {
				return name, f.Close()
			}
			if !os.IsExist(err) {
				return "", err
			}
		} else if _, err := os.Lstat(name); os.IsNotExist(err) {
			return name, nil
		}
	}
	return "", fmt.Errorf("no free name for the old data at %s", base)
}

// moveEntries renames everything in from into to, except what skip names. An
// entry whose name is taken there stays, and is an error.
func moveEntries(from, to string, skip func(os.DirEntry) bool) error {
	entries, err := os.ReadDir(from)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if skip != nil && skip(e) {
			continue
		}
		src, dst := filepath.Join(from, e.Name()), filepath.Join(to, e.Name())
		if _, err := os.Lstat(dst); err == nil {
			return fmt.Errorf("%s is already there", dst)
		}
		if err := moveEntry(src, dst); err != nil {
			return err
		}
	}
	return nil
}

// renameEntry is os.Rename. A test replaces it to stop between two of them, as a
// kill does.
var renameEntry = os.Rename

// moveEntry renames across folders. Moving a folder to another parent writes to
// the folder itself, so one its owner has made read-only is opened for that.
func moveEntry(src, dst string) error {
	err := renameEntry(src, dst)
	if err == nil || !os.IsPermission(err) {
		return err
	}
	info, serr := os.Lstat(src)
	if serr != nil || !info.IsDir() || info.Mode().Perm()&0o200 != 0 {
		return err
	}
	if os.Chmod(src, info.Mode()|0o200) != nil {
		return err
	}
	if err := os.Rename(src, dst); err != nil {
		_ = os.Chmod(src, info.Mode())
		return err
	}
	return os.Chmod(dst, info.Mode())
}

// copyOwnerAndMode gives to what from has. The owner first: changing it clears
// the setgid bit.
func copyOwnerAndMode(from, to string) error {
	info, err := os.Lstat(from)
	if err != nil {
		return err
	}
	uid, ok1 := ownerOf(info)
	gid, ok2 := groupOf(info)
	if ok1 && ok2 && os.Geteuid() == 0 {
		if err := os.Lchown(to, uid, gid); err != nil {
			return err
		}
	}
	return chmodFolder(to, info.Mode()&(os.ModePerm|os.ModeSetuid|os.ModeSetgid|os.ModeSticky))
}

// removeTree is os.RemoveAll for a tree that may hold folders its owner made
// read-only, which staging copies faithfully and then cannot empty.
func removeTree(path string) error {
	err := os.RemoveAll(path)
	if err == nil || !os.IsPermission(err) {
		return err
	}
	_ = filepath.WalkDir(path, func(p string, d os.DirEntry, err error) error {
		if d != nil && d.IsDir() {
			_ = os.Chmod(p, 0o700)
		}
		return nil
	})
	return os.RemoveAll(path)
}

var errFound = errors.New("found")

// foreignOwner looks for a file under path that belongs to neither this user
// nor root, when this process could not give a restored file back to its
// owner. Root's files are not counted: a container that runs as root reads and
// writes whatever it is given.
func foreignOwner(path string) (uid int, foreign bool) {
	return ownedByOther(path, func(owner int) bool { return owner == 0 })
}

// ownedByOther finds the first owner under path that is neither this user nor
// one except allows. Root and Windows users have no others.
func ownedByOther(path string, except func(uid int) bool) (uid int, found bool) {
	me := os.Geteuid()
	if me <= 0 {
		return 0, false
	}
	err := filepath.WalkDir(path, func(p string, d os.DirEntry, err error) error {
		if d == nil {
			return nil
		}
		info, ierr := os.Lstat(p)
		if ierr != nil {
			return nil
		}
		if owner, ok := ownerOf(info); ok && owner != me && !except(owner) {
			uid = owner
			return errFound
		}
		if err != nil && d.IsDir() {
			return filepath.SkipDir
		}
		return nil
	})
	return uid, errors.Is(err, errFound)
}
