package report

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/docker"
	"github.com/Higangssh/homebutler/internal/doctor"
	"github.com/Higangssh/homebutler/internal/inventory"
	"github.com/Higangssh/homebutler/internal/ports"
	"github.com/Higangssh/homebutler/internal/schema"
	"github.com/Higangssh/homebutler/internal/style"
	"github.com/Higangssh/homebutler/internal/system"
)

// Snapshot persists inventory state for future comparison.
type Snapshot struct {
	Timestamp  string             `json:"timestamp"`
	ServerName string             `json:"server_name"`
	System     *system.StatusInfo `json:"system"`
	Containers []docker.Container `json:"containers"`
	// ImageIDs is the image each container ran, keyed by container ID. The
	// image in Containers is the reference docker ps prints, which stays
	// nginx:latest across a pull and a recreate; this is what moves. A
	// snapshot an earlier release wrote has none, and a container missing
	// here on either side is compared by its reference alone.
	ImageIDs  map[string]string `json:"image_ids,omitempty"`
	Ports     []ports.PortInfo  `json:"ports"`
	Processes []ProcessIdentity `json:"processes,omitempty"`
	// ProcessesReadAt is when the process list was read, to the nanosecond.
	// A process's age is measured then, so the time between two of these is
	// what says whether a process started after the last list or before it.
	// The timestamp above is taken after every collector has answered, and
	// rounded to the second.
	ProcessesReadAt string   `json:"processes_read_at,omitempty"`
	Warnings        []string `json:"warnings,omitempty"`
	// Failed records which collectors did not answer when this snapshot was
	// taken. A diff that does not know this would report every container as
	// having disappeared when Docker was simply down at collection time.
	Failed          []string `json:"failed_collectors,omitempty"`
	RunningCount    int      `json:"running_count"`
	StoppedCount    int      `json:"stopped_count"`
	PublicPortCount int      `json:"public_port_count"`

	// The processes this run left out as belonging to a container or to the
	// watch process, and those it kept. Never written: they exist so that
	// comparing against a snapshot from before the split can leave the same
	// processes out of the older side. A snapshot read from disk has neither.
	ownedProcesses []system.ProcessInfo
	keptProcesses  []system.ProcessInfo
}

// ChangeLine is one change as a caller acts on it: the kind to branch on, the
// thing it happened to, what happened, and the sentence a person reads.
//
// Text is what the terminal prints, unchanged. It is here so that a caller
// that only wants to show the line does not have to reassemble it, and so
// that adding structure took nothing away.
type ChangeLine struct {
	Kind   string `json:"kind"`
	Target string `json:"target"`
	Detail string `json:"detail,omitempty"`
	Text   string `json:"text"`
	// Origin is the action of homebutler's own that made this change. Absent
	// is not "a person did it": it is that no action recorded here is known
	// to have.
	Origin *Origin `json:"origin,omitempty"`
}

// Finding is one thing that needs attention. Kind says what it is about, so a
// caller can act on a stopped container differently from a full disk without
// matching on the sentence.
type Finding struct {
	Kind   string `json:"kind"`
	Target string `json:"target,omitempty"`
	Text   string `json:"text"`
}

// Action is something to do about it. Command is the part that can be run, and
// Runner says who can run it — the classification doctor gained in #157, so an
// agent knows whether it can carry the action out or has to ask a person.
type Action struct {
	Text    string `json:"text"`
	Command string `json:"command,omitempty"`
	Runner  string `json:"runner,omitempty"`
	Tool    string `json:"tool,omitempty"`
}

// Report is the structured output of a report run.
//
// The three lists below carry their parts rather than only a sentence. An
// agent that wants to treat a `replaced` differently from a `disk` used to
// have to split the sentence on ": " and hunt for the name in prose that also
// held an em dash, an address and a port — which is reading prose with extra
// steps, and the kind column exists to avoid exactly that.
type Report struct {
	SchemaVersion schema.Version `json:"schema_version"`
	Timestamp     string         `json:"timestamp"`
	ServerName    string         `json:"server_name"`
	IsBaseline    bool           `json:"is_baseline"`
	SnapshotSaved bool           `json:"snapshot_saved"`

	// System, Running, Stopped and PublicPorts are the values Status is
	// rendered from. Status is the same information written for a person —
	// "CPU: 4.0% (4 cores), Memory: 1.2/8.0 GB (15%)" — and an agent wanting
	// the memory percentage had to split that string, which is the thing #199
	// removed one field over.
	//
	// They are not a new vocabulary. They are the snapshot's own fields,
	// passed through: a second description of a machine's state beside
	// system.StatusInfo would be two things to keep in agreement, and one day
	// they would not be.
	System *system.StatusInfo `json:"system,omitempty"`
	// null when the collector behind the number did not answer. A count that
	// means both "none" and "not counted" is the shape this repository has
	// already refused once, in `runner`/`tool`: the value says what it is,
	// and a separate field says why. Here the value is the count and the
	// reason is Failed — so the count has to be able to be absent, or Failed
	// becomes a footnote correcting a number that already lied.
	Running     *int `json:"running_count"`
	Stopped     *int `json:"stopped_count"`
	PublicPorts *int `json:"public_port_count"`

	Status         []string     `json:"status"`
	NeedsAttention []Finding    `json:"needs_attention"`
	NotableChanges []ChangeLine `json:"notable_changes"`
	// ComparedTo is the timestamp of the snapshot this run was compared
	// against. Without it a reader cannot tell whether "what changed" covers
	// the last hour or the last three weeks.
	ComparedTo       string   `json:"compared_to,omitempty"`
	SuggestedActions []Action `json:"suggested_actions"`
	Warnings         []string `json:"warnings,omitempty"`
	// Failed names the collectors that did not answer on this run, so a
	// caller can tell an absent count from a real zero. Without it
	// `running_count: 0` on a machine whose Docker was down reads as "no
	// containers", and the only thing saying otherwise is a sentence in
	// Warnings — which nothing should be parsing.
	Failed []string `json:"failed_collectors,omitempty"`

	// changes is the same set as NotableChanges, kept as the diff produced it
	// so the human renderer can group and align it. NotableChanges stays
	// complete and ungrouped.
	changes []Change
}

// action separates the part of a suggestion that can be run from the sentence
// around it, and says who can run it — the same classification doctor gives
// its findings, from the same function, so an agent is not told one thing by
// one command and another by the other.
func action(text string) Action {
	a := Action{Text: text}
	if i := strings.LastIndex(text, ": homebutler "); i >= 0 {
		a.Command = strings.TrimSuffix(text[i+2:], ".")
	}
	a.Runner, a.Tool = doctor.ClassifyCommand(a.Command)
	return a
}

// changeTexts is the sentences on their own, for the renderer that only ever
// wanted those.
func changeTexts(lines []ChangeLine) []string {
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = line.Text
	}
	return out
}

// findingTexts and actionTexts are the same for the other two sections.
func findingTexts(findings []Finding) []string {
	out := make([]string, len(findings))
	for i, f := range findings {
		out[i] = f.Text
	}
	return out
}

func actionTexts(actions []Action) []string {
	out := make([]string, len(actions))
	for i, a := range actions {
		out[i] = a.Text
	}
	return out
}

// note is a line saying the comparison could not be made: a first run, or a
// previous snapshot that could not be read. It carries skipped, which is what
// the kind means.
//
// "No significant changes" is not one of these. It used to be, and on a quiet
// day an agent reading kind was told the comparison had not been made when it
// had and found nothing — the 0.40.0 soak's first quiet report. A comparison
// with nothing to say now leaves the list empty, and the sentence is the human
// renderer's.
func note(text string) ChangeLine {
	return ChangeLine{Kind: kindSkipped, Text: text}
}

// DefaultKeep is how many snapshots a save leaves behind. It lives here rather
// than only in the command's flag because every caller that saves has to agree
// on it: Options.Keep of zero means "keep one", so a caller that forgets to
// set it saves a snapshot and prunes the baseline it was about to be compared
// against — which is the opposite of what saving one is for.
const DefaultKeep = 30

// Options controls report behavior.
type Options struct {
	SnapshotDir string // Override snapshot directory (for testing)
	Keep        int    // Number of snapshots to retain
	NoSave      bool   // Skip writing snapshot
}

// CollectFuncs allows injecting data sources for testing.
type CollectFuncs = inventory.CollectFuncs

// DefaultCollectFuncs returns real system/docker/ports functions, plus the
// process collector: report is the only caller that compares runs, so it is
// the only one that asks for it, and for which of them systemd starts on
// demand.
func DefaultCollectFuncs() CollectFuncs {
	fns := inventory.DefaultCollectFuncs()
	fns.ProcessesFn = func() ([]system.ProcessInfo, error) {
		procs, err := system.AllProcesses()
		if err != nil {
			return nil, err
		}
		// Right after ps, while the processes it listed are still there to
		// have their cgroups read.
		system.MarkOnDemand(procs)
		return procs, nil
	}
	fns.ImageIDsFn = docker.ImageIDs
	return fns
}

// Run collects current state, compares against previous snapshot, and produces a report.
func Run(cfg *config.Config, fns CollectFuncs, opts Options) (*Report, error) {
	began := now()
	var readAt time.Time
	if collect := fns.ProcessesFn; collect != nil {
		fns.ProcessesFn = func() ([]system.ProcessInfo, error) {
			readAt = now()
			return collect()
		}
	}
	inv, err := inventory.Collect(cfg, fns)
	if err != nil {
		return nil, fmt.Errorf("collecting inventory: %w", err)
	}

	snap := buildSnapshot(inv)
	if !readAt.IsZero() && !snap.collectorFailed(inventory.CollectorProcesses) {
		snap.ProcessesReadAt = readAt.UTC().Format(time.RFC3339Nano)
	}

	snapshotDir := opts.SnapshotDir
	if snapshotDir == "" {
		snapshotDir = defaultSnapshotDir()
	}

	// Load the latest previous snapshot. None at all is a first run. One that
	// exists and cannot be read is not: the run still becomes a baseline, but
	// it says so, because otherwise a format change or a damaged file ends the
	// comparison history with nothing on the screen to show it happened.
	prev, err := loadLatest(snapshotDir)
	unreadable := err != nil && !errors.Is(err, errNoSnapshots)

	report := buildReport(snap, prev)
	addOrigins(report, prev, snap, began)
	if unreadable {
		report.Warnings = append(report.Warnings, "the previous snapshot could not be read, so nothing was compared: "+err.Error())
	}

	if opts.Keep < 1 {
		opts.Keep = 1
	}

	if processesCompared(prev, snap) {
		snap.Processes = settleProcesses(snap.Processes, prev.Processes, timeBetween(prev, snap))
	}

	if !opts.NoSave {
		if err := saveSnapshot(snapshotDir, snap); err != nil {
			return nil, fmt.Errorf("saving snapshot: %w", err)
		}
		report.SnapshotSaved = true
		if err := pruneSnapshots(snapshotDir, opts.Keep); err != nil {
			report.Warnings = append(report.Warnings, "retention cleanup: "+err.Error())
		}
	}
	updateBaselineWording(report, opts.NoSave, unreadable)

	return report, nil
}

func updateBaselineWording(r *Report, noSave, unreadable bool) {
	if !r.IsBaseline {
		return
	}
	if unreadable {
		// Not a first inspection: there is history, and it could not be read.
		if noSave {
			r.NotableChanges = []ChangeLine{note("Nothing compared — the previous snapshot could not be read. --no-save skipped a new baseline.")}
			return
		}
		r.NotableChanges = []ChangeLine{note("Nothing compared — the previous snapshot could not be read. A new baseline was created.")}
		return
	}
	if noSave {
		r.NotableChanges = []ChangeLine{note("First inspection — no previous snapshot found. --no-save skipped baseline creation.")}
		return
	}
	r.NotableChanges = []ChangeLine{note("First inspection — baseline snapshot created.")}
}

// now is the clock a snapshot is stamped with. Tests that run several reports
// in a row advance it, so each run writes its own snapshot and reads back the
// one before rather than overwriting a file named for the same second.
var now = time.Now

// timeBetween is how long before snap's process list prev's was read, or zero
// when either was not recorded, as in a snapshot from an earlier release.
// Zero says nothing restarted since, which is the direction that adds no
// line. It is a difference of wall-clock readings, so a clock stepped back
// between the two makes it negative, and for that run `restarting` is silent
// and every unconfirmed process is taken to be the one seen before.
func timeBetween(prev, snap *Snapshot) time.Duration {
	from, err := time.Parse(time.RFC3339Nano, prev.ProcessesReadAt)
	if err != nil {
		return 0
	}
	to, err := time.Parse(time.RFC3339Nano, snap.ProcessesReadAt)
	if err != nil {
		return 0
	}
	return to.Sub(from)
}

// withoutPauses shows a container that a backup has paused as running, which it is
// again in a moment. Otherwise a report taken during a nightly backup says that
// apps went down, and the next one that they came back.
func withoutPauses(inv *inventory.Inventory) []docker.Container {
	out := slices.Clone(inv.Containers)
	for i := range out {
		if out[i].State == "paused" && inv.HeldStill[out[i].Name] {
			out[i].State = "running"
		}
	}
	return out
}

func buildSnapshot(inv *inventory.Inventory) *Snapshot {
	kept, owned := splitOwnedProcesses(inv.Processes)
	snap := &Snapshot{
		Timestamp:  now().UTC().Format(time.RFC3339),
		ServerName: inv.ServerName,
		System:     inv.System,
		Containers: withoutPauses(inv),
		ImageIDs:   inv.ImageIDs,
		Ports:      inv.Ports,
		Processes:  processIdentities(kept),
		Warnings:   inv.Warnings,
		Failed:     inv.Failed,
	}
	for _, c := range snap.Containers {
		switch c.State {
		case "running":
			snap.RunningCount++
		default:
			snap.StoppedCount++
		}
	}
	snap.PublicPortCount = countPublicPorts(inv.Ports)
	snap.ownedProcesses, snap.keptProcesses = owned, kept
	return snap
}

// collectorFailed reports whether the named collector did not answer when this
// snapshot was taken.
func (s *Snapshot) collectorFailed(name string) bool {
	for _, f := range s.Failed {
		if f == name {
			return true
		}
	}
	return false
}

// processesCompared reports whether this run's processes are compared
// against prev's. When they are not, this run is the processes' baseline,
// whatever else it was compared against, and keeps its young processes as
// unconfirmed rather than settling them.
func processesCompared(prev, snap *Snapshot) bool {
	return prev != nil && collectorAnswered(prev, snap, inventory.CollectorProcesses) && len(prev.Processes) > 0
}

func countPublicPorts(pp []ports.PortInfo) int {
	count := 0
	for _, p := range pp {
		if ports.IsPublicBind(p.Address) {
			count++
		}
	}
	return count
}

func buildReport(snap *Snapshot, prev *Snapshot) *Report {
	// Empty, not nil. The three lists have no omitempty, so nil went out as
	// null, and null says the field is missing where [] says there is nothing
	// in it. A quiet day is the second.
	r := &Report{
		Timestamp:        snap.Timestamp,
		ServerName:       snap.ServerName,
		Warnings:         snap.Warnings,
		NeedsAttention:   []Finding{},
		NotableChanges:   []ChangeLine{},
		SuggestedActions: []Action{},
	}
	if prev != nil {
		r.ComparedTo = prev.Timestamp
	}

	// The same values the Status lines below are rendered from, passed through
	// so a caller does not have to read them back out of a sentence.
	r.System = snap.System
	r.Failed = snap.Failed
	if !snap.collectorFailed(inventory.CollectorDocker) {
		r.Running = &snap.RunningCount
		r.Stopped = &snap.StoppedCount
	}
	if !snap.collectorFailed(inventory.CollectorPorts) {
		r.PublicPorts = &snap.PublicPortCount
	}

	// Status section
	if snap.System != nil {
		r.Status = append(r.Status,
			fmt.Sprintf("Host: %s (%s/%s), uptime %s", snap.System.Hostname, snap.System.OS, snap.System.Arch, snap.System.Uptime),
		)
		r.Status = append(r.Status,
			fmt.Sprintf("CPU: %.1f%% (%d cores), Memory: %.1f/%.1f GB (%.0f%%)",
				snap.System.CPU.UsagePercent, snap.System.CPU.Cores,
				snap.System.Memory.UsedGB, snap.System.Memory.TotalGB, snap.System.Memory.Percent),
		)
		for _, d := range snap.System.Disks {
			r.Status = append(r.Status,
				fmt.Sprintf("Disk %s: %.1f/%.1f GB (%.0f%%)", d.Mount, d.UsedGB, d.TotalGB, d.Percent),
			)
		}
	}
	// A count nobody collected is not zero. The comparison above already
	// refuses to call an uncollected section unchanged; the status lines have
	// to refuse to call it empty for the same reason.
	if snap.collectorFailed(inventory.CollectorDocker) {
		r.Status = append(r.Status, "Containers: not collected — Docker did not answer")
	} else {
		r.Status = append(r.Status,
			fmt.Sprintf("Containers: %d running, %d stopped", snap.RunningCount, snap.StoppedCount),
		)
	}
	if snap.collectorFailed(inventory.CollectorPorts) {
		r.Status = append(r.Status, "Public ports: not collected — the port collector did not answer")
	} else {
		r.Status = append(r.Status,
			fmt.Sprintf("Public ports: %d", snap.PublicPortCount),
		)
	}

	// Needs attention
	if snap.System != nil {
		if snap.System.Memory.Percent > 85 {
			r.NeedsAttention = append(r.NeedsAttention, Finding{
				Kind: "memory",
				Text: fmt.Sprintf("Memory usage is high at %.0f%%", snap.System.Memory.Percent),
			})
		}
		for _, d := range snap.System.Disks {
			if d.Percent > 85 {
				r.NeedsAttention = append(r.NeedsAttention, Finding{
					Kind:   "disk",
					Target: d.Mount,
					Text:   fmt.Sprintf("Disk %s usage is high at %.0f%%", d.Mount, d.Percent),
				})
			}
		}
	}
	if snap.StoppedCount > 0 && !snap.collectorFailed(inventory.CollectorDocker) {
		r.NeedsAttention = append(r.NeedsAttention, Finding{
			Kind: "container",
			Text: fmt.Sprintf("%d container(s) stopped", snap.StoppedCount),
		})
	}
	// What moved is the other half of what needs attention. The checks above
	// answer "is something wrong right now"; a port that stopped being local
	// is wrong because of what changed, and no threshold can see it.
	if prev != nil {
		r.NeedsAttention = append(r.NeedsAttention, attentionFromChanges(prev, snap)...)
	}

	if prev == nil {
		r.IsBaseline = true
		r.NotableChanges = append(r.NotableChanges, note("First inspection — no previous snapshot found."))
		r.SuggestedActions = append(r.SuggestedActions, action("Run report again later to see changes over time."))
		return r
	}

	// Notable changes (diff against previous)
	// Compare identities rather than counts. A container replaced by a
	// different container leaves every count identical, and that is the case
	// this section used to answer with "no significant changes".
	var changes []Change
	if prev.System != nil && snap.System != nil {
		changes = append(changes, diffDisks(prev.System.Disks, snap.System.Disks)...)
	}
	// A skipped comparison is reported in the section itself, not only as a
	// trailing warning. "No significant changes since last report" handed to
	// an agent while the caveat sits in another field is an all-clear the
	// report cannot stand behind.
	if collectorAnswered(prev, snap, inventory.CollectorDocker) {
		changes = append(changes, diffContainers(prev.Containers, snap.Containers, prev.ImageIDs, snap.ImageIDs)...)
	} else {
		changes = append(changes, Change{
			Kind:    kindSkipped,
			Subject: nounContainers,
			Detail:  "not compared — Docker did not answer",
			noun:    nounContainers,
		})
	}
	switch {
	case processesCompared(prev, snap):
		older := withoutOwned(prev.Processes, snap.ownedProcesses, snap.keptProcesses)
		changes = append(changes, diffProcesses(older, snap.Processes, timeBetween(prev, snap))...)
	case !collectorAnswered(prev, snap, inventory.CollectorProcesses):
		changes = append(changes, Change{
			Kind:    kindSkipped,
			Subject: nounProcesses,
			Detail:  "not compared — the process collector did not answer",
			noun:    nounProcesses,
		})
	case len(prev.Processes) == 0:
		// A snapshot written before process tracking existed has no
		// processes at all. Diffing against it would report every process on
		// the machine as new on the first run after upgrading.
		changes = append(changes, Change{
			Kind:    kindSkipped,
			Subject: nounProcesses,
			Detail:  "not compared — the previous snapshot has none",
			noun:    nounProcesses,
		})
	}
	if collectorAnswered(prev, snap, inventory.CollectorPorts) {
		changes = append(changes, diffPorts(prev.Ports, snap.Ports)...)
	} else {
		changes = append(changes, Change{
			Kind:    kindSkipped,
			Subject: nounPorts,
			Detail:  "not compared — the port collector did not answer",
			noun:    nounPorts,
		})
	}

	sortChanges(changes)
	changes = dedupeChanges(changes)
	r.changes = changes
	for _, c := range changes {
		r.NotableChanges = append(r.NotableChanges, c.line())
	}

	// Suggested actions, built from what changed rather than from counts. A
	// count cannot say which port or which container, and a port that changed
	// hands without changing the count produced no action at all.
	r.SuggestedActions = append(r.SuggestedActions, actionsFromChanges(prev, snap)...)
	if len(r.NeedsAttention) > 0 && len(r.SuggestedActions) == 0 {
		r.SuggestedActions = append(r.SuggestedActions,
			action("Address items in 'Needs attention' above."))
	}

	return r
}

// FormatHuman renders the report as a butler-style text summary.
func FormatHuman(r *Report) string {
	var b strings.Builder

	fmt.Fprintf(&b, "🏠 %s\n", style.Title.Render("Homebutler Report — "+r.ServerName))
	stamp := r.Timestamp
	if r.ComparedTo != "" {
		stamp += "  ·  compared with " + r.ComparedTo
	}
	fmt.Fprintf(&b, "   %s\n\n", style.Dim.Render(stamp))

	if r.IsBaseline {
		if r.SnapshotSaved {
			fmt.Fprintf(&b, "📋 This is the butler's first look around — baseline created.\n\n")
		} else {
			fmt.Fprintf(&b, "📋 This is the butler's first look around — baseline preview only (--no-save).\n\n")
		}
	}

	// What needs doing, then what moved, then the state that explains it.
	// Current Status used to lead, which put the reading every other tool
	// already shows ahead of the one only this one prints.
	if len(r.NeedsAttention) > 0 {
		fmt.Fprintf(&b, "%s\n", style.Section("Needs Attention"))
		for _, s := range r.NeedsAttention {
			fmt.Fprintf(&b, "   ⚠️  %s\n", style.Warn.Render(s.Text))
		}
		fmt.Fprintln(&b)
	}

	fmt.Fprintf(&b, "%s\n", style.Section("Notable Changes"))
	if len(r.NotableChanges) == 0 {
		b.WriteString("   No significant changes since last report.\n")
	} else if len(r.changes) > 0 {
		b.WriteString(changeBlock(groupChanges(r.changes), "   "))
	} else {
		b.WriteString(style.LabelledBlock(changeTexts(r.NotableChanges), "   "))
	}
	fmt.Fprintln(&b)

	fmt.Fprintf(&b, "%s\n", style.Section("Current Status"))
	b.WriteString(style.LabelledBlock(r.Status, "   "))
	fmt.Fprintln(&b)

	if len(r.SuggestedActions) > 0 {
		fmt.Fprintf(&b, "%s\n", style.Section("Suggested Actions"))
		for _, s := range r.SuggestedActions {
			fmt.Fprintf(&b, "   %s %s\n", style.Accent.Render("→"), s.Text)
		}
		fmt.Fprintln(&b)
	}

	if len(r.Warnings) > 0 {
		for _, w := range r.Warnings {
			fmt.Fprintf(&b, "   ⚠️  %s\n", style.Warn.Render(w))
		}
		fmt.Fprintln(&b)
	}

	if r.SnapshotSaved && !r.IsBaseline && slices.ContainsFunc(r.NotableChanges, func(c ChangeLine) bool { return c.Kind != kindSkipped }) {
		// A second look would say that nothing changed.
		b.WriteString("   Saved: the next report starts from here and does not repeat these changes.\n   To look without saving: homebutler report --no-save\n\n")
	}

	return b.String()
}

// --- Snapshot persistence ---

func defaultSnapshotDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".homebutler", "reports", "snapshots")
}

func saveSnapshot(dir string, snap *Snapshot) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	t, _ := time.Parse(time.RFC3339, snap.Timestamp)
	filename := fmt.Sprintf("snapshot_%s.json", t.Format("20060102T150405Z"))
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, filename), data, 0o644)
}

// errNoSnapshots is a first run: nothing has been saved yet, which is not a
// problem and is not reported as one.
var errNoSnapshots = errors.New("no previous snapshots")

func loadLatest(dir string) (*Snapshot, error) {
	files, err := listSnapshotFiles(dir)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && len(files) == 0) {
		return nil, errNoSnapshots
	}
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, files[len(files)-1])
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var snap Snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &snap, nil
}

func listSnapshotFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), "snapshot_") && strings.HasSuffix(e.Name(), ".json") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names) // lexicographic = chronological with our naming scheme
	return names, nil
}

// pruneSnapshots keeps only the most recent `keep` snapshot files.
func pruneSnapshots(dir string, keep int) error {
	files, err := listSnapshotFiles(dir)
	if err != nil {
		return err
	}
	if len(files) <= keep {
		return nil
	}
	toRemove := files[:len(files)-keep]
	for _, f := range toRemove {
		if err := os.Remove(filepath.Join(dir, f)); err != nil {
			return err
		}
	}
	return nil
}
