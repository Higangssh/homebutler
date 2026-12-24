package backup

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Higangssh/homebutler/internal/util"
)

// RestoreStatus says how much of what the archive holds was put back.
type RestoreStatus string

const (
	// RestoreComplete: everything the archive holds for the chosen services.
	RestoreComplete RestoreStatus = "complete"
	// RestorePartial: some mounts, and others were refused.
	RestorePartial RestoreStatus = "partial"
	// RestoreNone: nothing was written, because every mount was refused or
	// the archive holds no data for these services.
	RestoreNone RestoreStatus = "none"
)

// RestoreStatuses is the whole vocabulary.
func RestoreStatuses() []RestoreStatus {
	return []RestoreStatus{RestoreComplete, RestorePartial, RestoreNone}
}

// RestoreResult is returned after a restore.
type RestoreResult struct {
	Archive  string   `json:"archive"`
	Services []string `json:"services"`
	// Volumes counts the mounts that were restored, which Restored lists. One
	// that the archive does not hold is in neither.
	Volumes  int             `json:"volumes"`
	Status   RestoreStatus   `json:"status"`
	Restored []RestoredMount `json:"restored"`
	// Refused lists mounts the archive asked for and restore declined to
	// perform. A refusal is never silent: an operator who sees fewer volumes
	// than expected must be able to find out why from the result alone.
	Refused []RefusedMount `json:"refused,omitempty"`
	// FinishCommand is this restore with an --allow-bind for each refused mount
	// that needs nothing else. It restores the others again.
	FinishCommand string `json:"finish_command,omitempty"`
	// Kept is where the data that was replaced is now. Nothing removes it
	// but the operator.
	Kept []KeptData `json:"kept,omitempty"`
	// Stopped names the containers that were using the data and were stopped
	// for the swap, and Started the ones running again after it.
	Stopped []string `json:"stopped,omitempty"`
	Started []string `json:"started,omitempty"`
	// Warnings are sentences about what the restore could not do or check.
	Warnings []string `json:"warnings,omitempty"`
}

// NothingRestored reports whether the restore wrote nothing because it was not
// allowed to. An archive with no data in it is not that.
func (r *RestoreResult) NothingRestored() bool {
	return r.Status == RestoreNone && len(r.Refused) > 0
}

// Partial reports whether some of it was restored and some was refused. There is
// no result, and so no, for a restore that failed.
func (r *RestoreResult) Partial() bool { return r != nil && r.Status == RestorePartial }

// RestoredMount is one mount that now holds what the archive holds.
type RestoredMount struct {
	Service string `json:"service"`
	Type    string `json:"type"`
	Target  string `json:"target"`
}

// KeptData is old data a restore moved out of the way: a folder or a file at
// Path, or a Docker volume named Volume.
type KeptData struct {
	Target string `json:"target"`
	Path   string `json:"path,omitempty"`
	Volume string `json:"volume,omitempty"`
	// Earlier marks what an earlier restore of the same target left. After a
	// restore that was killed, the data from before it is there.
	Earlier bool `json:"earlier,omitempty"`

	remove string // see keptCopy
}

// RemoveCommand is what deletes it.
func (k KeptData) RemoveCommand() string {
	if k.remove != "" {
		return k.remove
	}
	if k.Volume != "" {
		return "docker volume rm " + k.Volume
	}
	rm := "rm -rf " + util.ShellQuote(k.Path)
	if _, others := ownedByOther(k.Path, func(int) bool { return false }); others {
		return "sudo " + rm
	}
	return rm
}

// RefusedMount records one mount that was declined, and why.
type RefusedMount struct {
	Service string `json:"service"`
	Type    string `json:"type"`
	Target  string `json:"target"`
	Reason  string `json:"reason"`
	// NeedsAllowBind says that FinishCommand restores it. One without it was
	// refused for another reason, or is no place an app keeps its data in.
	NeedsAllowBind bool `json:"needs_allow_bind,omitempty"`

	lacks string // the path to allow, when that is all it was refused for
}

// RestoreOptions carries what the operator asked for, as distinct from what
// the archive declares. Every filesystem target restore writes to has to be
// traceable to this struct rather than to manifest.json.
type RestoreOptions struct {
	// Service restores only the named service when set.
	Service string
	// AllowBind lists host paths the operator has explicitly permitted as
	// bind-mount targets. A target under one of them is restored too.
	AllowBind []string
	// NoKeep deletes the replaced data once every mount is in place, instead
	// of keeping it. A volume then needs no room on Docker's own disk.
	NoKeep bool
	// AppData lists the data folders of apps homebutler installed on this
	// machine, from install.DataMounts and never from the archive. Each one
	// permits itself and nothing under or beside it.
	AppData []string
}

// dockerVolumeName is docker's own volume name grammar. A manifest value that
// does not match is not naming a volume; it is naming a path, and
// `docker run -v <path>:/target` would bind-mount that host path into a
// container the daemon runs as root.
var dockerVolumeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

// resolveBindTarget returns the real path target refers to, and an error when
// that path is not inside a root the operator permitted.
//
// A lexical prefix check is not enough, and the reason is that one archive can
// contain two bind mounts. The first extracts normally inside the allowed root
// and its payload plants a symlink there; the second names that symlink as its
// source. Lexically the second is inside the allowed root, so it passes —
// os.MkdirAll follows the symlink, finds a directory and does nothing, and
// `tar -C` follows it too and writes wherever it points. That defeats the
// containment entirely, and neither mount looks unusual on its own.
//
// So the check is made against the resolved path. Every payload is unpacked
// beside its target before any target changes, so while mounts are being checked
// no payload is in place yet; a mount that lies inside another one of the same
// archive is checked again against what that one unpacked (stagedPlace), and
// the path is resolved once more right before the swap (bindTarget.swap).
func resolveBindTarget(target string, allowed []string) (string, error) {
	resolved, err := resolvePath(target)
	if err != nil {
		return "", err
	}
	abs, err := filepath.Abs(target)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", target, err)
	}

	for _, root := range allowed {
		rootAbs, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		// The permitted root is resolved too: an operator who names a path that
		// is itself a symlink meant the place it points to.
		rootResolved, err := filepath.EvalSymlinks(filepath.Clean(rootAbs))
		if err != nil {
			rootResolved = filepath.Clean(rootAbs)
		}
		if resolved == rootResolved || strings.HasPrefix(resolved, rootResolved+string(filepath.Separator)) {
			return resolved, nil
		}
	}
	if resolved != filepath.Clean(abs) {
		why := fmt.Sprintf("bind target %s resolves to %s, which is outside every permitted root", target, resolved)
		if notAnAppsFolder(resolved) == "" {
			why += ". If that is where you keep it, add --allow-bind " + allowBindValue(resolved)
		}
		return "", errors.New(why)
	}
	return "", &notAllowed{resolved}
}

// resolvePath returns the path target leads to once every symlink in it has
// been followed, whether or not the end of it exists yet.
func resolvePath(target string) (string, error) {
	abs, err := filepath.Abs(target)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", target, err)
	}
	abs = filepath.Clean(abs)

	// The deepest part of the path that exists is the most that can be
	// resolved; the rest is what restore is about to create, and a path that
	// does not exist yet cannot be a symlink.
	existing := abs
	var pending []string
	for {
		if _, err := os.Lstat(existing); err == nil {
			break
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			break
		}
		pending = append([]string{filepath.Base(existing)}, pending...)
		existing = parent
	}
	resolvedBase, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", target, err)
	}
	return filepath.Join(append([]string{resolvedBase}, pending...)...), nil
}

// Restore extracts an archive and puts its volumes and bind mounts in place of
// what is there.
//
// Paths declared in manifest.json are attacker-controlled whenever the archive
// came from somewhere else, which is the normal case for a tool built around
// portable backups. Nothing in the manifest selects a filesystem target on its
// own: volume names must look like volume names, and bind targets must have
// been named by the operator in opts.AllowBind, or be the data folder of an app
// homebutler installed here (opts.AppData). For a permitted target the restore
// also creates two names of its own next to it, its staging and the old data.
//
// A result can come with an error: the data was restored, and something after
// it was not, such as starting a container again. The error says both.
func Restore(archivePath string, opts RestoreOptions) (*RestoreResult, error) {
	if _, err := os.Stat(archivePath); err != nil {
		return nil, fmt.Errorf("archive not found: %s", archivePath)
	}
	folder := filepath.Dir(archivePath)
	release, err := lockFolder(folder, "a restore")
	if err != nil {
		return nil, err
	}
	defer release()
	j := startJob("restore", folder)
	defer j.end()

	// Create temp dir for extraction
	sweepTemp()
	tmpDir, err := os.MkdirTemp("", tempPrefix+j.id+"-*")
	if err != nil {
		return nil, fmt.Errorf("failed to create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	// Extract archive
	if _, err := extractTree(j.ctx, archivePath, tmpDir, extractOptions{}); err != nil {
		return nil, j.unchanged(fmt.Errorf("failed to extract archive: %w", err))
	}

	// Find the backup directory inside the extracted content
	extractedDir, err := findExtractedDir(tmpDir)
	if err != nil {
		return nil, err
	}

	// Read manifest
	manifestPath := filepath.Join(extractedDir, "manifest.json")
	manifestData, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("manifest.json not found in archive: %w", err)
	}

	var manifest Manifest
	if err := json.Unmarshal(manifestData, &manifest); err != nil {
		return nil, fmt.Errorf("failed to parse manifest: %w", err)
	}

	r := &restorer{job: j, archive: archivePath, opts: opts, volDir: filepath.Join(extractedDir, "volumes")}
	r.plan(manifest)
	if opts.Service != "" && len(r.result.Services) == 0 {
		return nil, notInArchive(manifest, opts.Service)
	}
	free, err := r.lockApps()
	if err != nil {
		return nil, j.unchanged(err)
	}
	defer free()
	if err := r.replace(); err != nil {
		return nil, err
	}
	return r.finish()
}

// findExtractedDir locates the backup_* directory inside the temp extraction dir.
func findExtractedDir(tmpDir string) (string, error) {
	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		return "", fmt.Errorf("failed to read extracted dir: %w", err)
	}
	for _, e := range entries {
		if e.IsDir() {
			return filepath.Join(tmpDir, e.Name()), nil
		}
	}
	// If no subdirectory, the content is directly in tmpDir
	if _, err := os.Stat(filepath.Join(tmpDir, "manifest.json")); err == nil {
		return tmpDir, nil
	}
	return "", fmt.Errorf("invalid archive structure: no backup directory found")
}

// mountHasPayload reports whether the archive actually carries data for this
// mount. A backup records a mount it left out, and 1.14.1 did the same for a bind
// source that did not exist, so a manifest can name mounts that restore has
// nothing to write for. Those are not worth refusing: that would report a
// permission problem where there is only an empty mount.
func mountHasPayload(m Mount, volDir string) bool {
	_, err := os.Stat(mountArchivePath(m, volDir))
	return err == nil
}

// mountArchivePath is where a mount's payload lives inside an extracted backup.
//
// It has one definition because the containment checks are only correct while
// every caller agrees which archive a mount refers to. mountHasPayload decides
// whether refuseMount runs at all, and the target's payload decides what to
// write; if those two ever disagreed about the name, a mount could be cleared
// as empty and then restored anyway. The backup writes to the same name.
//
// Payload is read from the manifest like everything else in it, so it goes
// through sanitizeName too and can only ever be a file directly in volDir.
func mountArchivePath(m Mount, volDir string) string {
	if m.Payload != "" {
		return filepath.Join(volDir, sanitizeName(strings.TrimSuffix(m.Payload, archiveSuffix))+archiveSuffix)
	}
	return filepath.Join(volDir, sanitizeName(m.Name)+archiveSuffix)
}

// mountTarget names what a mount would write to, for reporting a refusal.
func mountTarget(m Mount) string {
	if m.Type == "bind" || m.Type == typeFile {
		return m.Source
	}
	return m.Name
}

// refuseMount returns a human-readable reason to decline a mount, or nil to
// allow it. This is the only gate between manifest.json and the filesystem,
// so it runs before a target is made of any mount, of every type.
func refuseMount(m Mount, opts RestoreOptions) (Mount, error) {
	switch m.Type {
	case "volume":
		// Anything that is not a bare volume name reaches `docker run -v` as a
		// host path, and the daemon mounts it as root.
		if !dockerVolumeName.MatchString(m.Name) {
			return m, fmt.Errorf("%q is not a Docker volume name; the archive may be trying to select a host path", m.Name)
		}
		return m, nil
	case "bind", typeFile:
		if m.Source == "" {
			return m, errors.New("the archive declares a bind mount with no source path")
		}
		if !filepath.IsAbs(m.Source) {
			return m, fmt.Errorf("bind target %q is not an absolute path", m.Source)
		}
		resolved, ok := ownAppData(m.Source, opts.AppData)
		if !ok {
			var err error
			if resolved, err = resolveBindTarget(m.Source, opts.AllowBind); err != nil {
				return m, err
			}
		}
		// The caller writes to the resolved path, not the declared one, so the
		// path that was checked is the path that gets extracted into.
		m.Source = resolved
		return m, nil
	default:
		return m, fmt.Errorf("unknown mount type %q", m.Type)
	}
}

// ownAppData reports whether target is the data folder of an app homebutler
// installed here, and where it leads.
//
// Only the very folder counts, not one inside it or above it. The app's own
// directory also holds docker-compose.yml, and an archive that could replace
// that would choose what the next `docker compose up` runs. Both sides are
// resolved, so an app whose data folder was moved to another disk and linked
// back still counts, and a link that leads anywhere else does not.
func ownAppData(target string, folders []string) (string, bool) {
	resolved, err := resolvePath(target)
	if err != nil {
		return "", false
	}
	for _, folder := range folders {
		if own, err := resolvePath(folder); err == nil && own == resolved {
			return resolved, true
		}
	}
	return "", false
}
