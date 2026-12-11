package watch

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// The kinds of thing homebutler can watch. Spelled out here rather than as
// bare strings in each place that compares one, so adding a kind is a change
// in one file rather than a search.
const (
	KindDocker  = "docker"
	KindSystemd = "systemd"
	KindPM2     = "pm2"
)

// Kinds returns every valid target kind.
func Kinds() []string { return []string{KindDocker, KindSystemd, KindPM2} }

type Target struct {
	Container string    `json:"container"`
	Kind      string    `json:"kind,omitempty"` // "docker" | "systemd" | "pm2"
	Unit      string    `json:"unit,omitempty"` // actual container/service/app name (defaults to Container)
	AddedAt   time.Time `json:"added_at"`
}

// EffectiveKind returns the target kind, defaulting to "docker".
func (t Target) EffectiveKind() string {
	if t.Kind == "" {
		return KindDocker
	}
	return t.Kind
}

// CheckSupported reports whether a one-shot check can inspect this target.
//
// Docker records restart count and start time on the container itself, so a
// single inspect call is enough. Systemd and pm2 state is only meaningful when
// compared against a previous poll, which is what `watch start` does.
func (t Target) CheckSupported() bool {
	return t.EffectiveKind() == KindDocker
}

// EffectiveUnit returns the unit name, defaulting to Container.
func (t Target) EffectiveUnit() string {
	if t.Unit == "" {
		return t.Container
	}
	return t.Unit
}

type ContainerState struct {
	Container    string    `json:"container"`
	RestartCount int       `json:"restart_count"`
	StartedAt    string    `json:"started_at"`
	LastChecked  time.Time `json:"last_checked"`
}

// StartTime is how an incident writes prev_started_at and curr_started_at:
// RFC 3339 in UTC, or empty when the monitor does not know. Each monitor
// learns the time in its own shape — Docker's RFC 3339, systemd's local
// timestamp, pm2's epoch milliseconds — and they used to be written as they
// came, sentences included, into two fields a caller parses as one thing.
func StartTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

type Incident struct {
	ID           string    `json:"id"`
	Container    string    `json:"container"`
	DetectedAt   time.Time `json:"detected_at"`
	RestartCount int       `json:"restart_count"`
	PrevStarted  string    `json:"prev_started_at"`
	CurrStarted  string    `json:"curr_started_at"`
	PreLogs      string    `json:"pre_logs"`
	PostLogs     string    `json:"post_logs"`
	// ExitCode is how the process ended, when the backend reported it. Nil
	// means it was not reported — zero is a real exit code, so the two cannot
	// share a representation (#108).
	ExitCode      *int            `json:"exit_code,omitempty"`
	OOMKilled     bool            `json:"oom_killed,omitempty"`
	Flapping      *FlappingResult `json:"flapping,omitempty"`
	CrashAnalysis *CrashSummary   `json:"crash_analysis,omitempty"`

	// Source distinguishes an incident that did not come from a restart
	// monitor. Empty means docker/systemd/pm2, as it always has; a non-empty
	// value opts the incident out of restart-shaped handling (crash analysis,
	// flapping) in cmd/watch.go's print loop.
	Source string `json:"source,omitempty"`
	// ProxmoxState is the state the incident transitioned into: "unavailable",
	// "acl_filtered", or "guest_down". Empty outside Source == "proxmox".
	ProxmoxState string `json:"proxmox_state,omitempty"`
	// ProxmoxClass is the specific failure behind ProxmoxState: configuration,
	// tls, authentication, authorization, response, transport, or empty_result, kept
	// alongside the coarser state per #104.
	ProxmoxClass string `json:"proxmox_class,omitempty"`
	// Recovered marks a transition back to healthy rather than into failure.
	Recovered bool `json:"recovered,omitempty"`
	// Kind is the kind of monitor that recorded the incident: docker,
	// systemd or pm2. Empty for a Proxmox incident, which Source names, and
	// for one recorded before this field existed. The watch list cannot say
	// after the fact, because it keys on name and kind together and a
	// target can be removed.
	Kind string `json:"kind,omitempty"`
}

func WatchDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot determine home directory: %w", err)
	}
	return filepath.Join(home, ".homebutler", "watch"), nil
}

func ensureDir(dir string) error {
	return os.MkdirAll(dir, 0o755)
}

func targetsPath(dir string) string {
	return filepath.Join(dir, "targets.json")
}

func statePath(dir string) string {
	return filepath.Join(dir, "state.json")
}

func incidentsDir(dir string) string {
	return filepath.Join(dir, "incidents")
}

func LoadTargets(dir string) ([]Target, error) {
	data, err := os.ReadFile(targetsPath(dir))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var targets []Target
	if err := json.Unmarshal(data, &targets); err != nil {
		return nil, fmt.Errorf("corrupt targets.json: %w", err)
	}
	// Validate kind values
	validKinds := map[string]bool{"": true}
	for _, k := range Kinds() {
		validKinds[k] = true
	}
	for i, t := range targets {
		if !validKinds[t.Kind] {
			fmt.Fprintf(os.Stderr, "warning: target %q has unknown kind %q, defaulting to docker\n", t.Container, t.Kind)
			targets[i].Kind = KindDocker
		}
	}
	return targets, nil
}

func SaveTargets(dir string, targets []Target) error {
	if err := ensureDir(dir); err != nil {
		return err
	}
	data, err := json.MarshalIndent(targets, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(targetsPath(dir), data, 0o644)
}

func LoadState(dir string) (map[string]*ContainerState, error) {
	data, err := os.ReadFile(statePath(dir))
	if err != nil {
		if os.IsNotExist(err) {
			return make(map[string]*ContainerState), nil
		}
		return nil, err
	}
	var states map[string]*ContainerState
	if err := json.Unmarshal(data, &states); err != nil {
		return nil, fmt.Errorf("corrupt state.json: %w", err)
	}
	return states, nil
}

func SaveState(dir string, states map[string]*ContainerState) error {
	if err := ensureDir(dir); err != nil {
		return err
	}
	data, err := json.MarshalIndent(states, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(statePath(dir), data, 0o644)
}

// SaveIncident writes an incident and then enforces the retention cap.
//
// keep is the number of incidents to retain; zero or less keeps everything.
// Pruning happens here rather than at the call sites because every monitor
// writes through this function, and a cap that each caller had to remember to
// apply would be a cap that one of them eventually forgets.
func SaveIncident(dir string, inc *Incident, keep int) error {
	idir := incidentsDir(dir)
	if err := ensureDir(idir); err != nil {
		return err
	}

	// Bounded here rather than at each capture site. There are five writers —
	// the three monitors, CheckTargets, and the enrichment re-save in
	// cmd/watch.go — and a cap each of them had to remember to apply is a cap
	// one of them eventually forgets. Same reasoning as the file count below.
	inc.PreLogs = TruncateLog(inc.PreLogs)
	inc.PostLogs = TruncateLog(inc.PostLogs)

	data, err := json.MarshalIndent(inc, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(idir, inc.ID+".json"), data); err != nil {
		return err
	}

	// The incident is already on disk. A failed prune is a housekeeping problem,
	// not a reason to tell the caller the incident was lost.
	if _, err := PruneIncidents(dir, keep); err != nil {
		fmt.Fprintf(os.Stderr, "warning: prune incidents: %v\n", err)
	}
	return nil
}

// tempSuffix ends the name an incident is written under before it is renamed
// into place. It does not end in .json, so a reader listing the directory
// passes over a file still being written, or one left by a crash mid-write.
const tempSuffix = ".tmp"

// tempRandBytes is how many random bytes name a temp file, written as hex.
const tempRandBytes = 6

// tempName is a fresh temp file path beside path, for writeFileAtomic.
func tempName(path string) string {
	dir, base := filepath.Split(path)
	b := make([]byte, tempRandBytes)
	_, _ = rand.Read(b)
	return filepath.Join(dir, "."+base+"."+hex.EncodeToString(b)+tempSuffix)
}

// isTempName is whether name is exactly one writeFileAtomic writes under:
// .<id>.json.<12 hex digits>.tmp. Anything else is left alone, a backup of
// the operator's included.
func isTempName(name string) bool {
	rest, ok := strings.CutSuffix(name, tempSuffix)
	if !ok || !strings.HasPrefix(rest, ".") || len(rest) < 2*tempRandBytes {
		return false
	}
	random := rest[len(rest)-2*tempRandBytes:]
	if _, err := hex.DecodeString(random); err != nil || strings.ToLower(random) != random {
		return false
	}
	id, ok := strings.CutSuffix(rest[:len(rest)-2*tempRandBytes], ".json.")
	return ok && len(id) > 1
}

// writeFileAtomic writes data to a temporary file beside path and renames it
// over path, so a reader sees the old file or the new one and never half of
// either. A concurrent `watch show --container` used to catch an incident
// being written and warn that it could not be read.
//
// The mode is what os.WriteFile gave: 0644 under the umask for a new file,
// and the existing file's mode when it is replaced, so a file the operator
// narrowed stays narrowed. A failed rename leaves the old file as it was and
// returns the error; Windows refuses the rename while another process has the
// file open, and the caller hears about it rather than a retry hiding it.
func writeFileAtomic(path string, data []byte) error {
	var f *os.File
	var err error
	for range 10 {
		f, err = os.OpenFile(tempName(path), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if !os.IsExist(err) {
			break
		}
	}
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		if old, serr := os.Stat(path); serr == nil {
			err = os.Chmod(tmp, old.Mode().Perm())
		}
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// tempMaxAge is how old a temp file has to be before prune takes it for one
// a crash left behind. No write takes anywhere near this long.
const tempMaxAge = time.Hour

// sweepTempFiles removes temp files older than tempMaxAge from the incident
// directory. A write removes its own on failure, so these are only ever
// left by a process that died between creating one and renaming it.
func sweepTempFiles(dir string, now time.Time) {
	idir := incidentsDir(dir)
	entries, err := os.ReadDir(idir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !isTempName(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil || now.Sub(info.ModTime()) < tempMaxAge {
			continue
		}
		_ = os.Remove(filepath.Join(idir, e.Name()))
	}
}

// PruneIncidents deletes the oldest incidents until at most keep remain, and
// reports how many it removed. keep of zero or less keeps everything.
//
// Files whose names fit neither the current layout
// (container-YYYYMMDD-HHMMSS.mmm-hex) nor the older container-timestamp form
// without milliseconds or a suffix are left alone: ListIncidentRefs skips
// them, so they are never selected for deletion. The one exception is a
// temp file a crashed write left, which is removed once it is an hour old
// whatever keep is, and is not counted: it was never an incident.
func PruneIncidents(dir string, keep int) (int, error) {
	sweepTempFiles(dir, time.Now())
	if keep <= 0 {
		return 0, nil
	}
	refs, err := ListIncidentRefs(dir)
	if err != nil {
		return 0, err
	}
	if len(refs) <= keep {
		return 0, nil
	}

	idir := incidentsDir(dir)
	removed := 0
	for _, ref := range refs[keep:] { // ListIncidentRefs sorts newest first
		if err := os.Remove(filepath.Join(idir, ref.ID+".json")); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return removed, err
		}
		removed++
	}
	return removed, nil
}

// MaxLogBytes bounds each captured log on an incident. docker logs --tail and
// journalctl -n bound the number of *lines*, which says nothing about their
// length: one stack trace, JSON document or base64 payload on a single line
// makes an incident file arbitrarily large, and a cap on the number of files
// does not bound a directory whose files have no size.
//
// The failure mode selects for itself. A container being OOM-killed is exactly
// the one likely to dump something enormous on the way out, which is the moment
// an incident gets written.
const MaxLogBytes = 64 << 10

// TruncateLog bounds a captured log, keeping the end. The tail is what explains
// a crash — the last thing a process said before it stopped — so a log too long
// to keep loses its beginning, and says so where a reader will see it.
func TruncateLog(s string) string {
	if len(s) <= MaxLogBytes {
		return s
	}
	dropped := len(s) - MaxLogBytes
	kept := s[dropped:]
	// Start at a line boundary so the first surviving line is not a fragment.
	if i := strings.IndexByte(kept, '\n'); i >= 0 && i < len(kept)-1 {
		dropped += i + 1
		kept = kept[i+1:]
	}
	return fmt.Sprintf("… truncated %d bytes …\n%s", dropped, kept)
}

// IncidentRef is what an incident's filename already tells us: which container
// it belongs to and when it was detected. GenerateIncidentID builds the name as
// container-timestamp-suffix, so pruning and flapping — the two things that run
// on every single save — can be answered without opening a file.
//
// This matters because those two used to call ListIncidents, which reads and
// unmarshals every incident in the directory including its captured logs. One
// incident cost two full reads of the history, and the moment that happens most
// often is a service restarting in a loop, which is the case flapping detection
// exists for.
type IncidentRef struct {
	ID         string
	Container  string
	DetectedAt time.Time
}

// parseIncidentRef recovers the container and time from an incident filename.
// It accepts the current form (milliseconds + 6-hex suffix) and the older
// container-YYYYMMDD-HHMMSS form homebutler used to write. A name that fits
// neither is unparseable; callers skip those so PruneIncidents never deletes
// a file it does not understand.
//
// The timestamp is wall-clock time in the machine's zone with no offset
// written down, so it is read back in time.Local. Reading it as UTC put every
// incident off by the zone offset: hours in the future east of UTC, so old
// crashes stayed in the acute flapping window, and hours in the past west of
// it, so a restart loop never reached that window at all.
//
// The ID carries no zone, so a process reading it under a different TZ than
// the one that wrote it, or after the system zone changed, reads it shifted by
// the difference; the hour a DST change repeats reads as its first occurrence.
func parseIncidentRef(name string) (IncidentRef, bool) {
	return parseIncidentRefIn(name, time.Local)
}

// parseIncidentRefIn is parseIncidentRef for a machine in local. Tests pass
// the zone rather than set time.Local, which other goroutines read.
func parseIncidentRefIn(name string, local *time.Location) (IncidentRef, bool) {
	id := strings.TrimSuffix(name, ".json")
	if id == name {
		return IncidentRef{}, false
	}
	parts := strings.Split(id, "-")

	// Current: container-20060102-150405.000-xxxxxx
	if len(parts) >= 4 {
		tsStr := parts[len(parts)-3] + "-" + parts[len(parts)-2]
		if detected, err := time.ParseInLocation("20060102-150405.000", tsStr, local); err == nil {
			container := strings.Join(parts[:len(parts)-3], "-")
			if container != "" {
				return IncidentRef{ID: id, Container: container, DetectedAt: detected}, true
			}
		}
	}

	// Older: container-20060102-150405 (no milliseconds, no suffix)
	if len(parts) >= 3 {
		tsStr := parts[len(parts)-2] + "-" + parts[len(parts)-1]
		if detected, err := time.ParseInLocation("20060102-150405", tsStr, local); err == nil {
			container := strings.Join(parts[:len(parts)-2], "-")
			if container != "" {
				return IncidentRef{ID: id, Container: container, DetectedAt: detected}, true
			}
		}
	}

	return IncidentRef{}, false
}

// CountIncidents reports how many incident files ListIncidentRefs can name.
// That is the same set prune and doctor use, including older filenames without
// milliseconds or a suffix.
func CountIncidents(dir string) (int, error) {
	refs, err := ListIncidentRefs(dir)
	if err != nil {
		return 0, err
	}
	return len(refs), nil
}

// ListIncidentRefs returns one ref per parseable incident file, newest first,
// without opening any of them.
func ListIncidentRefs(dir string) ([]IncidentRef, error) {
	return listIncidentRefsIn(dir, time.Local)
}

// listIncidentRefsIn is ListIncidentRefs for a machine in local.
func listIncidentRefsIn(dir string, local *time.Location) ([]IncidentRef, error) {
	entries, err := os.ReadDir(incidentsDir(dir))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	refs := make([]IncidentRef, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if ref, ok := parseIncidentRefIn(e.Name(), local); ok {
			refs = append(refs, ref)
		}
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].DetectedAt.After(refs[j].DetectedAt) })
	return refs, nil
}

// ListIncidents returns every readable incident, newest first. A file that
// cannot be read or parsed is left out; readIncidents says which.
func ListIncidents(dir string) ([]Incident, error) {
	incidents, _, err := readIncidents(dir)
	return incidents, err
}

func LoadIncident(dir string, id string) (*Incident, error) {
	for _, c := range id {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') &&
			(c < '0' || c > '9') && c != '-' && c != '_' && c != '.' {
			return nil, fmt.Errorf("invalid incident ID: %s", id)
		}
	}
	path := filepath.Join(incidentsDir(dir), id+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("incident %q not found", id)
		}
		return nil, fmt.Errorf("incident %q could not be read: %w", id, withoutPath(err))
	}
	var inc Incident
	if err := json.Unmarshal(data, &inc); err != nil {
		return nil, fmt.Errorf("incident %q could not be read: %w", id, err)
	}
	return &inc, nil
}

// GenerateIncidentID names an incident container-timestamp-suffix. The
// timestamp is local wall-clock time whatever zone t carries, because that is
// how every ID already on disk was written and how parseIncidentRef reads it.
func GenerateIncidentID(container string, t time.Time) string {
	return generateIncidentIDIn(container, t, time.Local)
}

// generateIncidentIDIn is GenerateIncidentID for a machine in local.
func generateIncidentIDIn(container string, t time.Time, local *time.Location) string {
	ts := t.In(local).Format("20060102-150405.000")
	// Add a short random suffix to avoid collisions
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	suffix := hex.EncodeToString(b)
	return container + "-" + ts + "-" + suffix
}

// AddTarget puts one target on the watch list and reports whether it was new.
//
// Docker state is seeded here rather than by the caller: the first check
// compares a container's restart count against what was recorded last time, so
// a target added without a baseline reports its whole history as one incident
// the moment anything polls it. The CLI and the MCP tool both go through here
// so that only has to be true in one place.
func AddTarget(dir string, target Target) (bool, error) {
	targets, err := LoadTargets(dir)
	if err != nil {
		return false, err
	}

	kind := target.EffectiveKind()
	for _, t := range targets {
		if t.Container == target.Container && t.EffectiveKind() == kind {
			return false, nil
		}
	}

	if target.Unit == "" {
		target.Unit = target.Container
	}
	if target.AddedAt.IsZero() {
		target.AddedAt = time.Now()
	}
	target.Kind = kind

	if err := SaveTargets(dir, append(targets, target)); err != nil {
		return false, err
	}

	if kind == KindDocker {
		// A container that cannot be inspected is still watched: it may not be
		// running yet, and the next check will record the baseline instead.
		// The unit is the container's real name, which is what check
		// inspects; the state is keyed by the target, as watch list reads it.
		if result, err := inspectContainerFunc(target.Unit); err == nil {
			states, _ := LoadState(dir)
			if states == nil {
				states = make(map[string]*ContainerState)
			}
			states[target.Container] = &ContainerState{
				Container:    target.Unit,
				RestartCount: result.RestartCount,
				StartedAt:    result.StartedAt,
				LastChecked:  time.Now(),
			}
			_ = SaveState(dir, states)
		}
	}
	return true, nil
}

// RemoveTarget takes one off the watch list by container name and reports
// whether it was there. Recorded incidents are left alone: they are what
// happened, and removing the target does not unhappen it.
func RemoveTarget(dir string, container string) (bool, error) {
	targets, err := LoadTargets(dir)
	if err != nil {
		return false, err
	}

	remaining := make([]Target, 0, len(targets))
	found := false
	for _, t := range targets {
		if t.Container == container {
			found = true
			continue
		}
		remaining = append(remaining, t)
	}
	if !found {
		return false, nil
	}
	return true, SaveTargets(dir, remaining)
}
