package alerts

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/backup"
	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/deliberate"
	"github.com/Higangssh/homebutler/internal/docker"
	"github.com/Higangssh/homebutler/internal/install"
	"github.com/Higangssh/homebutler/internal/system"
	"github.com/Higangssh/homebutler/internal/util"
	"github.com/Higangssh/homebutler/internal/watch"
)

// Event represents a single alert event fired by the watcher.
type Event struct {
	Time     time.Time `json:"time"`
	Severity string    `json:"severity"` // "warning", "critical"
	Resource string    `json:"resource"` // "cpu", "memory", "disk:/mount", "container:name"
	Message  string    `json:"message"`
	Current  float64   `json:"current,omitempty"`
	// Label and Threshold name what was measured and the level it was
	// held against, for a title a phone can read. Empty for a container.
	Label     string  `json:"label,omitempty"`
	Threshold float64 `json:"threshold,omitempty"`
}

// Title is the event as one line for a chat app or a push notification:
// what it is about and where it stands, without the terminal's column
// padding. "CPU at 91% (threshold 90%)", "CPU back to 10%", "web is
// restarting".
func (e Event) Title() string {
	if name, ok := strings.CutPrefix(e.Resource, "container:"); ok {
		if e.Severity == string(LevelOK) {
			return name + " is running again"
		}
		_, state, found := strings.Cut(e.Message, "' is ")
		if !found {
			state = "down"
		}
		return name + " is " + state
	}
	label := e.Label
	if label == "" {
		label = e.Resource
	}
	if e.Severity == string(LevelOK) {
		return fmt.Sprintf("%s back to %.0f%%", label, e.Current)
	}
	return fmt.Sprintf("%s at %.0f%% (threshold %.0f%%)", label, e.Current, e.Threshold)
}

// WatchConfig holds watcher parameters.
type WatchConfig struct {
	Interval time.Duration
	Alert    config.AlertConfig
}

// DefaultWatchConfig returns sensible defaults.
func DefaultWatchConfig() WatchConfig {
	return WatchConfig{
		Interval: 30 * time.Second,
		Alert: config.AlertConfig{
			CPU:    90,
			Memory: 85,
			Disk:   90,
		},
	}
}

// prevState tracks the last known state to avoid duplicate alerts.
type prevState struct {
	resources  map[string]string // resource -> last severity
	containers map[string]string // container name -> last status
	// history is each resource's recent samples, for alerts.sustain.
	history map[string][]sample
	// asked holds containers whose last change down was a restart or stop
	// homebutler performed, so their coming back is not reported either.
	// The time is the death that was excused, as docker recorded it.
	asked map[string]time.Time
	// pausedNow are the containers a backup had paused when they were listed.
	pausedNow map[string]bool
	// acting are the ones homebutler was working on then; see deliberate.Acting.
	acting map[string]bool
}

func newPrevState() *prevState {
	return &prevState{
		resources:  make(map[string]string),
		containers: make(map[string]string),
		asked:      make(map[string]time.Time),
		history:    make(map[string][]sample),
	}
}

type sample struct {
	at    time.Time
	level int
	value float64
}

// levelRank orders the levels, so a stretch of samples can be read as the
// level it never fell below and the level it never rose above.
var levelRank = map[string]int{string(LevelOK): 0, string(LevelWarning): 1, string(LevelCritical): 2}
var rankLevel = []string{string(LevelOK), string(LevelWarning), string(LevelCritical)}

// settled reports a resource's level once it has held for sustain, and
// records it as reported. Held means every sample over the last sustain:
// a resource reported ok whose readings stayed at or above warning for the
// whole time is reported at the lowest level they all reached, even when
// they flipped between warning and critical; one reported critical whose
// readings stayed below critical is reported at the highest level they all
// stayed under. A level that comes and goes inside sustain, such as one
// sample from a build, is not reported, going up or coming back; nor is a
// sawtooth that drops back to ok within every sustain. Zero sustain reports
// every change at once, as before.
//
// The reading it returns is the latest one at the level reported, so the
// message never says a reading that belongs to another level.
func (p *prevState) settled(resource, severity string, value float64, now time.Time, sustain time.Duration) (string, float64, bool) {
	reported, exists := p.resources[resource]
	if !exists {
		reported = string(LevelOK)
	}
	if sustain <= 0 {
		p.resources[resource] = severity
		if severity == reported {
			return "", 0, false
		}
		return severity, value, true
	}

	h := append(p.history[resource], sample{at: now, level: levelRank[severity], value: value})
	// Keep what covers the last sustain: everything after the cutoff, and
	// the last sample at or before it, which stood for the time up to the
	// next one.
	cutoff := now.Add(-sustain)
	first := 0
	for first+1 < len(h) && !h[first+1].at.After(cutoff) {
		first++
	}
	h = h[first:]
	p.history[resource] = h
	if h[0].at.After(cutoff) {
		// Not watched for sustain yet.
		return "", 0, false
	}
	lowest, highest := h[0].level, h[0].level
	for _, x := range h[1:] {
		lowest, highest = min(lowest, x.level), max(highest, x.level)
	}
	current := levelRank[reported]
	next := current
	switch {
	case lowest > current:
		next = lowest
	case highest < current:
		next = highest
	}
	if next == current {
		if !exists {
			p.resources[resource] = reported
		}
		return "", 0, false
	}
	p.resources[resource] = rankLevel[next]
	reading := value
	for i := len(h) - 1; i >= 0; i-- {
		if h[i].level == next {
			reading = h[i].value
			break
		}
	}
	return rankLevel[next], reading, true
}

// containerChanged returns true if a container's status changed.
func (p *prevState) containerChanged(name, status string) bool {
	prev, exists := p.containers[name]
	p.containers[name] = status
	if !exists {
		return status != "running"
	}
	return prev != status
}

// Watch starts a blocking loop that checks system resources at the given interval.
// It writes alert events to the returned channel. Cancel the context to stop.
func Watch(ctx context.Context, cfg WatchConfig) <-chan Event {
	ch := make(chan Event, 32)

	go func() {
		defer close(ch)
		prev := newPrevState()

		// check immediately on start
		checkAndEmit(cfg, prev, ch)

		ticker := time.NewTicker(cfg.Interval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				checkAndEmit(cfg, prev, ch)
			}
		}
	}()

	return ch
}

func checkAndEmit(cfg WatchConfig, prev *prevState, ch chan<- Event) {
	now := time.Now()

	// System resource checks
	info, err := system.Status()
	if err == nil {
		sustain := cfg.Alert.SustainFor()
		checkResource(prev, ch, now, "cpu", info.CPU.UsagePercent, cfg.Alert.CPU, "CPU", sustain)
		checkResource(prev, ch, now, "memory", info.Memory.Percent, cfg.Alert.Memory, "Memory", sustain)
		for _, d := range info.Disks {
			res := fmt.Sprintf("disk:%s", d.Mount)
			label := fmt.Sprintf("Disk %s", d.Mount)
			checkResource(prev, ch, now, res, d.Percent, cfg.Alert.Disk, label, sustain)
		}
	}

	// A backup that was killed leaves containers paused, and nothing but
	// homebutler knows that nobody meant them to be.
	for _, said := range resumeCutOff() {
		ch <- Event{Time: now, Severity: string(LevelWarning), Resource: "backup", Message: said}
	}

	// Docker container checks
	var containers []docker.Container
	var listErr error
	var asked time.Time
	prev.pausedNow = deliberate.PausedDuring(func() { asked = time.Now(); containers, listErr = docker.List() })
	if listErr == nil {
		prev.acting = deliberate.Acting(asked)
		emitContainerChanges(cfg, prev, containers, now, ch)
	}
}

func checkResource(prev *prevState, ch chan<- Event, now time.Time, resource string, current, threshold float64, label string, sustain time.Duration) {
	level, reading, report := prev.settled(resource, string(statusFor(current, threshold)), current, now, sustain)
	if !report {
		return
	}
	current = reading
	severity := Level(level)

	switch severity {
	case LevelWarning:
		ch <- Event{
			Time:     now,
			Severity: string(LevelWarning),
			Resource: resource,
			Message:  fmt.Sprintf("%-10s %5.1f%% (threshold: %.0f%%)", label, current, threshold),
			Current:  current,
			Label:    label, Threshold: threshold,
		}
	case LevelCritical:
		ch <- Event{
			Time:     now,
			Severity: string(LevelCritical),
			Resource: resource,
			Message:  fmt.Sprintf("%-10s %5.1f%% (threshold: %.0f%%)", label, current, threshold),
			Current:  current,
			Label:    label, Threshold: threshold,
		}
	case LevelOK:
		ch <- Event{
			Time:     now,
			Severity: string(LevelOK),
			Resource: resource,
			Message:  fmt.Sprintf("%-10s recovered (%.1f%%)", label, current),
			Current:  current,
			Label:    label, Threshold: threshold,
		}
	}
}

// FormatEvent returns a human-readable line for a single event.
func FormatEvent(e Event) string {
	icon := "✅"
	switch e.Severity {
	case "warning":
		icon = "⚠️"
	case "critical":
		icon = "🔴"
	}
	return fmt.Sprintf("[%s] %s %s", e.Time.Format("15:04:05"), icon, e.Message)
}

// WatchRules runs the self-healing watch loop using YAML-defined rules.
// Returns a channel of formatted log lines. Cancel the context to stop.
// flap may be nil, which disables flapping suppression on restart actions.
func WatchRules(ctx context.Context, interval time.Duration, rulesCfg *AlertsConfig, flap FlapChecker) <-chan string {
	ch := make(chan string, 32)

	go func() {
		defer close(ch)
		cooldowns := newCooldownTracker()
		mem := newRuleMemory()

		// Check immediately
		evaluateRules(rulesCfg, cooldowns, mem, ch, flap)

		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				evaluateRules(rulesCfg, cooldowns, mem, ch, flap)
			}
		}
	}()

	return ch
}

// ruleMemory is what evaluateRules carries from one check to the next besides
// cooldowns, keyed by rule and target: how many checks in a row a target has
// been between states, and why a target could not be read, so that is said
// when it starts and when it changes rather than on every check.
type ruleMemory struct {
	// seq numbers the checks. A rule in cooldown is not checked, so a
	// target's run between states counts only checks with adjacent numbers.
	seq     int
	pending map[string]pendingRun
	unread  map[string]string
}

type pendingRun struct{ checks, lastSeq int }

func newRuleMemory() *ruleMemory {
	return &ruleMemory{pending: map[string]pendingRun{}, unread: map[string]string{}}
}

// between counts this check towards the target's run between states and
// says whether it has now been seen that way on two checks in a row.
func (m *ruleMemory) between(key string) bool {
	p := m.pending[key]
	if p.lastSeq == m.seq-1 {
		p.checks++
	} else {
		p.checks = 1
	}
	p.lastSeq = m.seq
	m.pending[key] = p
	return p.checks >= 2
}

// unreadAll is every target of a rule whose states could not be read at all.
func unreadAll(names []string, err error) []ContainerStatus {
	out := make([]ContainerStatus, 0, len(names))
	for _, n := range names {
		out = append(out, ContainerStatus{Name: n, Unread: err.Error()})
	}
	return out
}

func evaluateRules(rulesCfg *AlertsConfig, cooldowns *cooldownTracker, mem *ruleMemory, ch chan<- string, flap FlapChecker) {
	now := time.Now()
	ts := now.Format("15:04:05")
	mem.seq++

	// Gather system metrics once
	info, sysErr := ruleSystemStatus()
	var cpuPct, memPct, diskPct float64
	if sysErr == nil {
		cpuPct = info.CPU.UsagePercent
		memPct = info.Memory.Percent
		if len(info.Disks) > 0 {
			for _, d := range info.Disks {
				if d.Percent > diskPct {
					diskPct = d.Percent
				}
			}
		}
	}

	for _, said := range resumeCutOff() {
		ch <- fmt.Sprintf("  ⏱️  %s  ⚠️  %s", ts, said)
	}

	triggered := false
	var others deliberate.Look
	var unchecked []string
	for _, rule := range rulesCfg.Rules {
		if cooldowns.InCooldown(rule.Name, rule.CooldownDuration()) {
			continue
		}

		var ruleTriggered bool
		var details, target string
		// down is whether any target is down. restartable are the down
		// targets a restart can act on, and leftAlone says why each of the
		// others that tripped the rule is not acted on.
		var down bool
		var restartable, leftAlone []string

		switch rule.Metric {
		case "cpu":
			if sysErr != nil {
				continue
			}
			if cpuPct >= rule.Threshold {
				ruleTriggered = true
				details = fmt.Sprintf("cpu %.1f%% >= %.0f%%", cpuPct, rule.Threshold)
			}
		case "memory":
			if sysErr != nil {
				continue
			}
			if memPct >= rule.Threshold {
				ruleTriggered = true
				details = fmt.Sprintf("memory %.1f%% >= %.0f%%", memPct, rule.Threshold)
			}
		case "disk":
			if sysErr != nil {
				continue
			}
			if diskPct >= rule.Threshold {
				ruleTriggered = true
				details = fmt.Sprintf("disk %.1f%% >= %.0f%%", diskPct, rule.Threshold)
			}
		case "container":
			asked := time.Now()
			statuses, err := CheckTargets(rule.Kind, rule.Watch)
			if err != nil {
				statuses = unreadAll(rule.Watch, err)
			}
			kind := rule.EffectiveKind()
			var acting map[string]bool
			if kind == watch.KindDocker {
				acting = deliberate.Acting(asked)
			}
			var downDetails, pendingDetails, downTarget, pendingTarget string
			for _, s := range statuses {
				key := rule.Name + "\x00" + s.Name
				if s.Unread != "" {
					// Not judged: a target nobody could read is not one
					// that is down, and tripping on it would run the
					// action every cooldown.
					unchecked = append(unchecked, rule.Name)
					delete(mem.pending, key)
					if mem.unread[key] != s.Unread {
						mem.unread[key] = s.Unread
						ch <- fmt.Sprintf("  ⏱️  %s  ⚠️  %s: %q not checked (%s)", ts, rule.Name, s.Name, s.Unread)
					}
					continue
				}
				if _, was := mem.unread[key]; was {
					delete(mem.unread, key)
					ch <- fmt.Sprintf("  ⏱️  %s  ✅  %s: %q checked again", ts, rule.Name, s.Name)
				}
				job, going, held := "", false, false
				if kind == watch.KindDocker && !s.Running {
					var up bool
					job, going, held, up = heldDown(s.Name)
					if !held && !s.Running {
						if job, held = others.Held(s.Name, s.State); held {
							going = true // what says so ends with the job
						}
					}
					// A job may have started it again between the list and
					// this look at it.
					s.Running = up && s.State == "exited"
					if s.State == "paused" && !held {
						s.Running = resumed(s.Name)
					}
				}
				_, busy := acting[s.Name]
				switch {
				case s.Running:
					delete(mem.pending, key)
				case busy:
					// Down in the middle of a restart, or of something else
					// homebutler does to it. The next check judges it.
					unchecked = append(unchecked, rule.Name)
				case held && going:
					// Down because homebutler is replacing its data, and
					// started again by that job, or paused while homebutler
					// copies it. Restarting it now would run it on data that
					// is half replaced, or change what is being copied.
					unchecked = append(unchecked, rule.Name)
				case s.Transitional:
					// systemd or pm2 is bringing it up or down. The rule
					// trips once it is still that way on the next check,
					// and its action is left to the supervisor.
					if mem.between(key) {
						if pendingDetails == "" {
							pendingTarget, pendingDetails = s.Name, fmt.Sprintf("%s is %s", s.Name, s.State)
						}
						leftAlone = append(leftAlone, fmt.Sprintf("%q is %s, left to %s", s.Name, s.State, kind))
					}
				default:
					delete(mem.pending, key)
					down = true
					if downDetails == "" {
						downTarget, downDetails = s.Name, fmt.Sprintf("%s is %s", s.Name, s.State)
						if s.Note != "" {
							downDetails += ", and " + s.Note
						}
					}
					if held {
						// Down for good unless somebody acts, so it is
						// reported, but not on this data.
						leftAlone = append(leftAlone, cutOff(s.Name, job, s.State == "paused"))
					} else if kind == watch.KindDocker && s.State == "paused" {
						// Nothing pauses a container but a person or a program
						// that means to, and may be copying its data.
						leftAlone = append(leftAlone, isPaused(s.Name))
					} else if kind != watch.KindDocker && s.State == "not found" {
						// Nothing to restart: systemctl or pm2 would only
						// say the same.
						leftAlone = append(leftAlone, fmt.Sprintf("%q is not found, %s does not know it", s.Name, kind))
					} else {
						restartable = append(restartable, s.Name)
					}
				}
			}
			switch {
			case downDetails != "":
				ruleTriggered, details, target = true, downDetails, downTarget
			case pendingDetails != "":
				ruleTriggered, details, target = true, pendingDetails, pendingTarget
			}
		}

		if !ruleTriggered {
			continue
		}

		triggered = true
		cooldowns.MarkFired(rule.Name)

		// Log the trigger
		icon := "⚠️"
		if rule.Metric == "container" {
			icon = "🔴"
		}
		ch <- fmt.Sprintf("  ⏱️  %s  %s  %s triggered (%s)", ts, icon, rule.Name, details)

		// Execute action. A systemd or pm2 restart restarts the targets
		// that are down and known, not the rule's others: those are
		// running, unknown, or their supervisor is already starting or
		// stopping them. Docker restarts every target, as it always has,
		// except one that is paused or that a job of homebutler has down. An
		// exec runs only when something is down.
		acted := rule
		run := true
		if rule.Metric == "container" {
			switch rule.Action {
			case "restart":
				if rule.EffectiveKind() != watch.KindDocker {
					acted.Watch = restartable
				} else if len(restartable) > 0 {
					var why map[string]string
					acted.Watch, why = notHeld(rule.Watch)
					for _, name := range restartable {
						if why[name] != "" {
							leftAlone = append(leftAlone, why[name])
						}
					}
				}
				run = len(restartable) > 0 && len(acted.Watch) > 0
			case "exec":
				run = down
			}
		} else if rule.Action == "restart" && rule.EffectiveKind() == watch.KindDocker && len(rule.Watch) > 0 {
			// Copying or packing data is itself what can take cpu or a disk
			// over the threshold.
			var why map[string]string
			acted.Watch, why = notHeld(rule.Watch)
			for _, name := range rule.Watch {
				if why[name] != "" {
					leftAlone = append(leftAlone, why[name])
				}
			}
			run = len(acted.Watch) > 0
		}
		resultStatus := "skipped"
		if run {
			result := ExecuteAction(acted, flap)
			resultStatus = "success"
			if !result.Success {
				resultStatus = "failed"
			}
			if rule.Action != "notify" {
				ch <- fmt.Sprintf("                 → Executing: %s", actionDescription(acted))
				if result.Success {
					ch <- fmt.Sprintf("                 → ✅ %s", result.Output)
				} else {
					ch <- fmt.Sprintf("                 → ❌ %s", result.Output)
				}
			}
		}
		if rule.Action != "notify" && (rule.Action == "restart" || !run) {
			for _, why := range leftAlone {
				ch <- fmt.Sprintf("                 → Not acted on: %s", why)
			}
		}

		// Send notifications to all configured providers
		notifyCfg := ResolveNotifyConfig(rulesCfg)
		if notifyCfg != nil {
			event := NotifyEvent{
				RuleName: rule.Name,
				Status:   "triggered",
				Details:  details,
				Target:   target,
				Action:   rule.Action,
				Result:   resultStatus,
				Time:     now.Format("2006-01-02 15:04:05"),
			}
			for _, err := range NotifyAll(notifyCfg, event) {
				ch <- fmt.Sprintf("                 → notify error: %s", err)
			}
		}

		// Record history
		entry := HistoryEntry{
			Timestamp:    now,
			Rule:         rule.Name,
			Metric:       rule.Metric,
			Details:      details,
			ActionTaken:  rule.Action,
			ActionResult: resultStatus,
		}
		_ = RecordHistory(entry)
	}

	if !triggered {
		// A rule with a target that could not be read is not clear, only
		// unjudged, and the line says which.
		suffix := ""
		if unchecked = slices.Compact(unchecked); len(unchecked) > 0 {
			suffix = ", not checked: " + strings.Join(unchecked, ", ")
		}
		ch <- fmt.Sprintf("  ⏱️  %s  ✅ All clear (cpu %.0f%%, mem %.0f%%, disk %.0f%%)%s",
			ts, cpuPct, memPct, diskPct, suffix)
	}
}

// ResolveNotifyConfig merges legacy Webhook config into NotifyConfig.
func ResolveNotifyConfig(cfg *AlertsConfig) *NotifyConfig {
	nc := cfg.Notify

	// Map legacy webhook into NotifyConfig if not already set
	if cfg.Webhook.URL != "" && (nc.Webhook == nil || nc.Webhook.URL == "") {
		nc.Webhook = &WebhookConfig{URL: cfg.Webhook.URL}
	}

	// Return nil if nothing is configured
	if nc.IsEmpty() {
		return nil
	}
	return &nc
}

func actionDescription(rule Rule) string {
	switch rule.Action {
	case "restart":
		switch rule.EffectiveKind() {
		case watch.KindSystemd:
			return "systemctl restart " + strings.Join(rule.Watch, ", ")
		case watch.KindPM2:
			return "pm2 restart " + strings.Join(rule.Watch, ", ")
		}
		return "docker restart " + strings.Join(rule.Watch, ", ")
	case "exec":
		return rule.Exec
	default:
		return rule.Action
	}
}

// emitContainerChanges reports each container whose state changed since the
// last check: down when it leaves running, recovered when it returns. A
// container that stays stopped is reported once, not on every check. Names in
// cfg.Alert.Ignore are skipped in both directions.
func emitContainerChanges(cfg WatchConfig, prev *prevState, containers []docker.Container, now time.Time, ch chan<- Event) {
	var others deliberate.Look
	// Track which containers still exist to prune stale entries
	seen := make(map[string]bool, len(containers))
	down := func(name, status string) {
		ch <- Event{
			Time:     now,
			Severity: "critical",
			Resource: fmt.Sprintf("container:%s", name),
			Message:  fmt.Sprintf("Container '%s' is %s", name, status),
		}
	}
	for _, c := range containers {
		status := strings.ToLower(c.State)
		name := c.Name
		if slices.Contains(cfg.Alert.Ignore, name) || install.OwnContainer(name) {
			continue
		}
		seen[name] = true
		// One that a backup has paused is as it was, and goes on in a moment.
		if status == "paused" && prev.pausedNow[name] {
			continue
		}
		// One that homebutler is working on is judged at the next check, when
		// the action is over: it is up again, down on purpose, or reported. Not
		// one that went down by itself before that.
		if ours, busy := prev.acting[name]; busy && status != "running" && (ours || prev.containers[name] != "running") {
			continue
		}
		// Nor one that a job of another user has paused or down.
		if status != "running" && status != prev.containers[name] {
			if _, held := others.Held(name, status); held || status == "paused" && resumed(name) {
				continue
			}
		}
		changed := prev.containerChanged(name, status)

		// A restart or stop homebutler performed is not news: not the
		// container going down, and not it coming back. It is judged by
		// the run that ended, as docker records it, rather than when this
		// poll happened to look: a run that started before the action and
		// ended inside it is the action's; a run the restart started, which
		// is down now, died after it.
		if status != "running" {
			if excused, ok := prev.asked[name]; ok && !changed {
				// Still down since a death that was excused. One that
				// came after it is a new death, and one that homebutler was
				// to start again and did not is not excused any more.
				if started, f, ok := lastRun(name); ok && (f.After(excused) || deliberate.LeftDown(name, started)) {
					if _, deliberateToo := deliberate.Stopped(name, started, f); !deliberateToo {
						delete(prev.asked, name)
						down(name, status)
					} else {
						prev.asked[name] = f
					}
				}
				continue
			}
			if !changed {
				continue
			}
			if started, f, ok := lastRun(name); ok {
				if _, ok := deliberate.Stopped(name, started, f); ok {
					prev.asked[name] = f
					continue
				}
			}
			delete(prev.asked, name)
			down(name, status)
			continue
		}
		if !changed {
			continue
		}
		if _, ok := prev.asked[name]; ok {
			delete(prev.asked, name)
			continue
		}
		ch <- Event{
			Time:     now,
			Severity: "ok",
			Resource: fmt.Sprintf("container:%s", name),
			Message:  fmt.Sprintf("Container '%s' recovered (running)", name),
		}
	}
	// Prune containers that no longer exist
	for name := range prev.containers {
		if !seen[name] {
			delete(prev.containers, name)
			delete(prev.asked, name)
		}
	}
}

// resumeCutOff is backup.ResumeCutOff. A test replaces it.
var resumeCutOff = backup.ResumeCutOff

// heldDown reports whether a container that is not running was stopped or paused
// by a job of homebutler that brings it back itself, and whether that job is
// still going. up is that it has a run by now that has not ended.
func heldDown(name string) (job string, going, held, up bool) {
	started, finished, ok := lastRun(name)
	if !ok {
		// An update has it gone for a moment, between the old container and
		// the new one.
		job, going, held = deliberate.Held(name, time.Time{})
		return job, going, held, false
	}
	job, going, held = deliberate.Held(name, started)
	return job, going, held, started.After(finished)
}

// resumed reports whether a container that was listed as paused runs by now, as
// one does when a backup ended between the list and the look at who paused it.
func resumed(name string) bool {
	again, err := CheckContainers([]string{name})
	return err == nil && again[0].Running
}

// notHeld leaves out the containers a job of homebutler has down, whoever runs
// it, and those that are paused. It asks at the moment of acting, since the job
// may have begun after the states were read. why has a sentence for each that is
// left out. When docker does not say, none is restarted: a rule trips again, and
// a copy that was damaged does not mend.
func notHeld(names []string) (out []string, why map[string]string) {
	var others deliberate.Look
	why = map[string]string{}
	unknown := func(name string, err error) string {
		return fmt.Sprintf("docker did not say whether %q is paused or a backup is at work on it (%v)", name, err)
	}
	statuses, err := CheckContainers(names)
	if err != nil {
		for _, name := range names {
			why[name] = unknown(name, err)
		}
		return nil, why
	}
	for i := range statuses {
		// docker restart takes an ID as well, and all that is looked up here
		// goes by name.
		if statuses[i].State != "not found" {
			continue
		}
		real, err := nameOf(names[i])
		if err == nil && real != "" {
			var again []ContainerStatus
			if again, err = CheckContainers([]string{real}); err == nil {
				statuses[i] = again[0]
			}
		}
		if err != nil {
			why[names[i]] = unknown(names[i], err)
		}
	}
	for i, name := range names {
		if why[name] != "" {
			continue
		}
		s := statuses[i]
		paused := s.State == "paused"
		// A hold is told from an old one by the run it was made in.
		started, _, ran := lastRun(s.Name)
		job, going, held := deliberate.Held(s.Name, started)
		if held && !going && s.Running {
			held = false // killed before it stopped the container, or resumed since
		}
		if !held && !paused {
			job, held = others.Held(s.Name, "")
			going = held // what says so ends with the job
		}
		switch {
		case held && !going:
			why[name] = cutOff(name, job, paused)
		case held:
			why[name] = fmt.Sprintf("a homebutler %s is at work on %q; it can be restarted once that has ended", job, name)
		case paused:
			why[name] = isPaused(name)
		case others.Err() != nil:
			why[name] = unknown(name, others.Err())
		case !ran && s.State != "not found":
			why[name] = unknown(name, errors.New("docker inspect failed"))
		default:
			out = append(out, name)
		}
	}
	return out, why
}

// nameOf is the name of the container that docker finds under an ID, and empty
// when docker says that there is none.
func nameOf(id string) (string, error) {
	if !docker.ValidName(id) {
		return "", nil
	}
	out, err := util.DockerCmd("inspect", "--type", "container", "-f", "{{.Name}}", id)
	if err != nil {
		if strings.Contains(strings.ToLower(out), "no such") {
			return "", nil
		}
		return "", fmt.Errorf("docker inspect: %w", err)
	}
	return strings.TrimPrefix(strings.TrimSpace(out), "/"), nil
}

// cutOff is what to do about a container that a killed job of homebutler left
// paused or down.
func cutOff(name, job string, paused bool) string {
	if paused {
		return fmt.Sprintf("%q was paused by a homebutler %s that was cut off; resume it with docker unpause %s", name, job, name)
	}
	return fmt.Sprintf("%q was stopped by a homebutler %s that was cut off, and its data may be half replaced; run that %s again", name, job, job)
}

func isPaused(name string) string {
	return fmt.Sprintf("%q is paused, and may be paused for a reason; resume it with docker unpause %s", name, name)
}

// lastRun is when a container's last run started and finished, from docker
// inspect. finished is zero for one that is in its first run. A test replaces it.
var lastRun = func(name string) (started, finished time.Time, ok bool) {
	if !docker.ValidName(name) {
		return time.Time{}, time.Time{}, false
	}
	out, err := util.DockerCmd("inspect", "-f", "{{.State.StartedAt}}|{{.State.FinishedAt}}", name)
	if err != nil {
		return time.Time{}, time.Time{}, false
	}
	a, b, found := strings.Cut(strings.TrimSpace(out), "|")
	if !found {
		return time.Time{}, time.Time{}, false
	}
	started, err1 := time.Parse(time.RFC3339Nano, a)
	finished, err2 := time.Parse(time.RFC3339Nano, b)
	if err1 != nil || err2 != nil {
		return time.Time{}, time.Time{}, false
	}
	return started, finished, true
}

// ruleSystemStatus is system.Status for evaluateRules. Tests of container
// rules replace it, since reading the CPU takes a second.
var ruleSystemStatus = system.Status
