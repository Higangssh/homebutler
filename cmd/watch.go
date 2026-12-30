package cmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Higangssh/homebutler/internal/alerts"
	"github.com/Higangssh/homebutler/internal/backup"
	"github.com/Higangssh/homebutler/internal/chat"
	"github.com/Higangssh/homebutler/internal/docker"
	"github.com/Higangssh/homebutler/internal/notify"
	"github.com/Higangssh/homebutler/internal/report"
	"github.com/Higangssh/homebutler/internal/service"
	"github.com/Higangssh/homebutler/internal/tui"
	"github.com/Higangssh/homebutler/internal/util"
	"github.com/Higangssh/homebutler/internal/watch"
	isatty "github.com/mattn/go-isatty"
	"github.com/spf13/cobra"
)

func newWatchCmd() *cobra.Command {
	watchCmd := &cobra.Command{
		Use:   "watch",
		Short: "Restart tracker for Docker, systemd, and PM2, plus TUI dashboard",
		Long: `Track restarts of Docker containers, systemd units, and PM2 apps, capture the
logs around each one, and browse history.
Records are stored under ~/.homebutler/watch/.`,
	}

	watchCmd.AddCommand(
		newWatchTUICmd(),
		newWatchAddCmd(),
		newWatchListCmd(),
		newWatchRemoveCmd(),
		newWatchCheckCmd(),
		newWatchStartCmd(),
		newWatchHistoryCmd(),
		newWatchInstallCmd(),
		newWatchUninstallCmd(),
		newWatchStatusCmd(),
		newWatchShowCmd(),
	)

	return watchCmd
}

func newWatchTUICmd() *cobra.Command {
	return &cobra.Command{
		Use:   "tui",
		Args:  cobra.NoArgs,
		Short: "TUI dashboard (monitors all configured servers)",
		Long:  "Launch the terminal UI dashboard that monitors all configured servers in real-time.",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := loadConfig(); err != nil {
				return err
			}
			return tui.Run(cfg, nil)
		},
	}
}

func newWatchAddCmd() *cobra.Command {
	var kind, unit string

	cmd := &cobra.Command{
		Use:   "add [name]",
		Short: "Add a container, unit, or PM2 app to the watch list",
		Long: `Add a Docker container, systemd unit, or PM2 app to the watch list.
If no name is given and kind is docker, lists running containers for reference.
When a name is given without --kind, an interactive prompt lets you choose the type.

Examples:
  homebutler watch add nginx                      # interactive type selection
  homebutler watch add --kind docker nginx        # non-interactive
  homebutler watch add --kind systemd nginx.service
  homebutler watch add --kind pm2 my-api
  homebutler watch add --kind systemd web --unit nginx.service`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			kindChanged := cmd.Flags().Changed("kind")

			// If --kind was explicitly provided, validate it
			if kindChanged {
				switch kind {
				case "docker", "systemd", "pm2":
				default:
					return fmt.Errorf("invalid kind %q: must be docker, systemd, or pm2", kind)
				}
			}

			if len(args) == 0 {
				if !kindChanged {
					kind = "docker"
				}
				if kind == "docker" {
					containers, err := docker.List()
					if err != nil {
						return fmt.Errorf("cannot list containers: %w", err)
					}
					if len(containers) == 0 {
						fmt.Println("No running containers found.")
						return nil
					}
					fmt.Println("Running containers:")
					for _, c := range containers {
						if c.State == "running" {
							fmt.Printf("  %s  (%s)\n", c.Name, c.Image)
						}
					}
					fmt.Println("\nUsage: homebutler watch add <container-name>")
				} else {
					fmt.Printf("Usage: homebutler watch add --kind %s <name>\n", kind)
				}
				return nil
			}

			name := args[0]

			// If --kind was not explicitly given, prompt interactively
			if !kindChanged {
				if !isatty.IsTerminal(os.Stdin.Fd()) && !isatty.IsCygwinTerminal(os.Stdin.Fd()) {
					return fmt.Errorf("--kind flag is required when stdin is not a terminal")
				}
				options := []string{"docker", "systemd", "pm2"}
				labels := []string{"Docker container", "systemd service", "PM2 application"}
				idx, err := promptSelect(bufio.NewScanner(os.Stdin), "Select process type", options, labels)
				if err != nil {
					return err
				}
				kind = options[idx]
			}
			if !isValidTargetName(name) {
				return fmt.Errorf("invalid name: %s", name)
			}
			// The unit goes to the same docker, systemctl and pm2 commands the
			// name would, so it is held to the same rule.
			if unit != "" && !isValidTargetName(unit) {
				return fmt.Errorf("invalid unit: %s", unit)
			}

			dir, err := watch.WatchDir()
			if err != nil {
				return err
			}

			done := beginAction("watch_add", map[string]any{"container": name, "kind": kind, "unit": unit})
			added, err := watch.AddTarget(dir, watch.Target{Container: name, Kind: kind, Unit: unit})
			done(err == nil)
			if err != nil {
				return err
			}
			// What watch_add answers with, because the MCP server forwards a
			// call naming a server to this command and hands back what it prints.
			warnMissing([]watch.Target{{Container: name, Kind: kind, Unit: unit}})
			if jsonOutput {
				return output(watch.WatchAddResult{Container: name, Kind: kind, Added: added}, true)
			}
			if !added {
				fmt.Printf("%s %q is already being watched.\n", kind, name)
				return nil
			}

			fmt.Printf("Added %s %q to watch list.\n", kind, name)
			if cmdline := service.RestartNote(); cmdline != "" {
				fmt.Printf("  The running service reads the watch list at startup:\n    %s\n", cmdline)
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&kind, "kind", "docker", "Target kind: docker, systemd, or pm2")
	cmd.Flags().StringVar(&unit, "unit", "", "Actual container, unit, or app name when it differs from the name given (default: the name)")
	return cmd
}

// warnMissing says on stderr which Docker targets have no container, and which
// are the ID of one. A typo on the watch list was counted as a target everywhere
// and watched by nothing. It says nothing when docker cannot be asked.
func warnMissing(targets []watch.Target) {
	if !slices.ContainsFunc(targets, func(t watch.Target) bool { return t.EffectiveKind() == watch.KindDocker }) {
		return
	}
	containers, err := docker.List()
	if err != nil {
		return
	}
	missing, byID := watch.ByName(targets, containers)
	for _, u := range byID {
		fmt.Fprintf(os.Stderr, "warning: %s is the ID of container %s; watch check reads it, but watch start follows names. Add %s instead, and take this one off with: homebutler watch remove %s\n",
			u.Unit, u.IDOf, u.IDOf, u.Target)
	}
	if len(missing) == 0 {
		return
	}
	names := make([]string, len(missing))
	for i, m := range missing {
		names[i] = m.Unit
		if m.Unit != m.Target {
			names[i] += " (" + m.Target + " on the watch list)"
		}
	}
	here := make([]string, 0, len(containers))
	for _, c := range containers {
		here = append(here, c.Name)
	}
	slices.Sort(here)
	const most = 10
	if len(here) > most {
		here = append(here[:most:most], fmt.Sprintf("+%d", len(here)-most))
	}
	said := "There are no containers here."
	if len(here) > 0 {
		said = "Containers here: " + strings.Join(here, ", ") + "."
	}
	fmt.Fprintf(os.Stderr, "warning: no container named %s here now; nothing is watched under that name until there is one. %s\n",
		strings.Join(names, " or "), said)
}

func newWatchListCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Args:    cobra.NoArgs,
		Short:   "Show watched containers, units, and PM2 apps",
		Aliases: []string{"ls"},
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, err := watch.WatchDir()
			if err != nil {
				return err
			}
			watched, err := watch.ListWatched(dir)
			if err != nil {
				return err
			}
			if jsonOutput {
				return output(watched, true)
			}
			if len(watched) == 0 {
				fmt.Println("No targets being watched. Use 'homebutler watch add <name>' to add one.")
				return nil
			}

			fmt.Printf("%-25s %-10s %-22s %-10s %s\n", "NAME", "KIND", "ADDED", "RESTARTS", "LAST CHECKED")
			for _, w := range watched {
				restarts := "-"
				lastChecked := "-"
				if w.LastChecked != "" {
					restarts = fmt.Sprintf("%d", w.RestartCount)
					lastChecked = w.LastChecked
				}
				fmt.Printf("%-25s %-10s %-22s %-10s %s\n", w.Container, w.Kind, w.AddedAt, restarts, lastChecked)
			}
			// LAST CHECKED is the last `watch add` or `watch check`. With the
			// service running, neither happens, and the column stayed at the
			// moment a target was added while it was being watched throughout.
			if kind, err := service.Detect(); err == nil {
				if running, since, known := service.Running(kind, service.Watch); known && running {
					live := "live"
					if !since.IsZero() {
						live = "live since " + since.Local().Format("2006-01-02 15:04:05")
					}
					fmt.Printf("\nwatch service: %s. It sees restarts as they happen; LAST CHECKED is the last 'watch check'.\n", live)
				}
			}
			return nil
		},
	}
}

func newWatchRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "remove <name>",
		Short: "Remove a container, unit, or PM2 app from the watch list",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			dir, err := watch.WatchDir()
			if err != nil {
				return err
			}
			done := beginAction("watch_remove", map[string]any{"container": name})
			removed, err := watch.RemoveTarget(dir, name)
			done(err == nil && removed)
			if err != nil {
				return err
			}
			if !removed {
				return fmt.Errorf("container %q is not in the watch list", name)
			}
			if jsonOutput {
				return output(watch.WatchRemoveResult{Container: name, Removed: true}, true)
			}
			fmt.Printf("Removed %q from watch list.\n", name)
			if cmdline := service.RestartNote(); cmdline != "" {
				fmt.Printf("  The running service reads the watch list at startup:\n    %s\n", cmdline)
			}
			return nil
		},
	}
}

func newWatchCheckCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "check",
		Args:  cobra.NoArgs,
		Short: "Run a one-shot restart check on watched Docker containers",
		Long: `Run a one-shot restart check on watched Docker containers.
systemd units and PM2 apps are listed as skipped; they are only monitored
while 'homebutler watch start' is running.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			// Loaded so config.yaml's watch settings reach this command too;
			// without it check and start would disagree about retention.
			if err := loadConfig(); err != nil {
				return err
			}
			dir, err := watch.WatchDir()
			if err != nil {
				return err
			}
			for _, said := range backup.ResumeCutOff() {
				fmt.Fprintln(os.Stderr, said)
			}
			targets, err := watch.LoadTargets(dir)
			if err != nil {
				return err
			}
			// An empty list still answers in JSON: watch_check forwards here
			// for a server, and a sentence is not a RunResult.
			if len(targets) == 0 && !jsonOutput {
				fmt.Println("No targets being watched.")
				return nil
			}

			result, err := watch.CheckTargets(dir, resolveIncidentCap(dir))
			if err != nil {
				return err
			}

			if jsonOutput {
				return output(result, true)
			}

			fmt.Printf("Checked %d docker target(s).\n", result.Checked)
			if len(result.Incidents) == 0 {
				fmt.Println("No restarts detected.")
			} else {
				fmt.Printf("%d restart(s) detected:\n", len(result.Incidents))
				for _, inc := range result.Incidents {
					fmt.Printf("  %s: %s (%s)\n", inc.Container, inc.ID, restartLabel(inc.RestartCount))
				}
			}

			// Without this, a watch list of only systemd/pm2 targets prints
			// "No restarts detected" without having looked at anything.
			if len(result.Skipped) > 0 {
				fmt.Printf("\n⚠️  Skipped %d target(s) that check cannot inspect:\n", len(result.Skipped))
				for _, s := range result.Skipped {
					fmt.Printf("  %s (%s)\n", s.Name, s.Kind)
				}
				fmt.Println("  → These are only monitored while running: homebutler watch start")
			}
			return nil
		},
	}
}

// monitorStopTimeout bounds how long watch start waits for its monitors to
// stop after a signal. They normally stop at once; this is for one stuck in a
// command that will not return. It stays well inside systemd's default
// TimeoutStopSec of 90s.
const monitorStopTimeout = 10 * time.Second

func newWatchStartCmd() *cobra.Command {
	var interval string
	var chatAPIURL string

	cmd := &cobra.Command{
		Use:   "start",
		Args:  cobra.NoArgs,
		Short: "Start continuous monitoring",
		Long: `Start foreground monitoring using event-based or polling monitors.
Docker targets use docker events (real-time). Systemd and PM2 targets use polling.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			// Other commands load the global config here; this one didn't,
			// so config.yaml's notify settings were never reachable below.
			if err := loadConfig(); err != nil {
				return err
			}

			dur, err := time.ParseDuration(interval)
			if err != nil {
				return fmt.Errorf("invalid interval %q: %w", interval, err)
			}
			if dur < 5*time.Second {
				return fmt.Errorf("interval must be at least 5s")
			}

			dir, err := watch.WatchDir()
			if err != nil {
				return err
			}

			targets, err := watch.LoadTargets(dir)
			if err != nil {
				return err
			}
			// An empty watch list is not a reason to stop. Since #97 this process
			// also checks resource thresholds and runs remediation rules, and
			// neither needs a target. Exiting here made a supervisor restart the
			// process every ThrottleInterval for as long as the list stayed
			// empty — a loop found by installing it rather than by any test.
			if len(targets) == 0 {
				fmt.Println("Nothing on the watch list; monitoring thresholds only.")
				fmt.Println("  Add something with: homebutler watch add <name>")
			}

			// Load watch config (config.yaml preferred, watch/config.json fallback)
			watchCfg, cfgErr := watch.LoadWatchConfig(dir)
			if cfgErr != nil {
				fmt.Fprintf(os.Stderr, "warning: cannot load watch config: %v, using defaults\n", cfgErr)
				defaultCfg := watch.DefaultWatchConfig()
				watchCfg = &defaultCfg
			}
			if cfg != nil {
				watchCfg.Notify = cfg.Watch.Notify
				watchCfg.Flapping = cfg.Watch.Flapping
				watchCfg.Retention = cfg.Watch.Retention
			}
			watchCfg.Retention.Normalize()

			// One read serves both the notification providers and the rules
			// engine. loadAlertsConfig already prefers rules declared in
			// config.yaml and only falls back to the deprecated
			// ~/.homebutler/alerts.yaml, so reading it a second time would
			// print its deprecation and permission warnings twice.
			//
			// A configuration that will not load is reported and skipped. The
			// restart monitors are why this process exists and they should not
			// fail to start because remediation rules do not parse.
			alertsCfg, alertsErr := loadAlertsConfig("")
			if alertsErr != nil {
				fmt.Fprintln(os.Stderr, alertsLoadWarning(alertsErr))
			}

			providers := &alerts.NotifyConfig{}
			if cfg != nil {
				providers = &cfg.Notify
			}
			if providers.IsEmpty() && alertsCfg != nil {
				providers = alerts.ResolveNotifyConfig(alertsCfg)
			}

			var notifier *watch.WatchNotifier
			if watchCfg.Notify.Enabled {
				notifier = watch.NewWatchNotifier(watchCfg.Notify, providers)
			}

			// Group targets by kind
			var dockerTargets, systemdTargets, pm2Targets []watch.Target
			for _, t := range targets {
				switch t.EffectiveKind() {
				case "systemd":
					systemdTargets = append(systemdTargets, t)
				case "pm2":
					pm2Targets = append(pm2Targets, t)
				default:
					dockerTargets = append(dockerTargets, t)
				}
			}

			fmt.Printf("Starting monitors (polling interval=%s). Press Ctrl+C to stop.\n", dur)
			fmt.Printf("  Docker targets: %d, Systemd targets: %d, PM2 targets: %d\n",
				len(dockerTargets), len(systemdTargets), len(pm2Targets))
			// Beside the monitors: a docker that hangs must not keep them
			// from starting.
			go warnMissing(dockerTargets)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			sig := make(chan os.Signal, 1)
			signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)

			chatDone, chatBot := startWatchChat(ctx, chatAPIURL)
			alertThroughChat(notifier, chatBot, cfg)
			var chatUsers []int64
			if chatBot != nil {
				chatUsers = cfg.Chat.AllowedUsers
			}
			resent := resendAlerts(ctx, providers, chatUsers)

			// Resource thresholds and, when configured, the rules engine run in
			// this same process. Polling a level is a different detection model
			// from reacting to a restart, but it is the same job from the
			// operator's side, and splitting it across two processes is what
			// #97 is about. The rules engine matters most here: it holds the
			// only remediation path there is, and it could not previously see a
			// restart incident because it ran somewhere else.
			// Bound the file this process's own output goes into. Only launchd
			// needs it: journald rotates what systemd collects, and macOS
			// rotates nothing without a newsyslog.d entry that needs root.
			var logTick <-chan time.Time
			var logPath string
			if kind, err := service.Detect(); err == nil {
				if home, err := os.UserHomeDir(); err == nil {
					if lp := service.LogPath(kind, home, service.Watch); lp != "" {
						logPath = lp
						_ = service.TrimLog(logPath, service.MaxLogBytes)
						ticker := time.NewTicker(time.Hour)
						defer ticker.Stop()
						logTick = ticker.C
					}
				}
			}

			thresholdCh := alerts.Watch(ctx, alerts.WatchConfig{Interval: dur, Alert: cfg.Alerts})

			var ruleCh <-chan string
			if alertsCfg != nil && len(alertsCfg.Rules) > 0 {
				warnUnprivilegedSystemdRules(alertsCfg)
				var flap alerts.FlapChecker = watch.IncidentHistory{Dir: dir, Flapping: watchCfg.Flapping}
				ruleCh = alerts.WatchRules(ctx, dur, alertsCfg, flap)
				fmt.Printf("  Rules: %d loaded, remediation active\n", len(alertsCfg.Rules))
			}

			watchBackups(ctx, providers)

			incCh := make(chan watch.Incident, 64)
			lines := newStateLines()

			// Generic command runner for systemd/pm2 (non-docker)
			genericRunner := func(name string, args ...string) (string, error) {
				return util.RunCmd(name, args...)
			}

			// Launch monitors with WaitGroup to track goroutine completion
			var wg sync.WaitGroup
			monitorCount := 0

			if len(dockerTargets) > 0 {
				monitorCount++
				wg.Add(1)
				dm := &watch.DockerMonitor{Dir: dir, PostLogDelay: 5 * time.Second}
				go func() {
					defer wg.Done()
					if err := dm.Watch(ctx, dockerTargets, incCh); err != nil && ctx.Err() == nil {
						fmt.Fprintf(os.Stderr, "[docker-monitor] error: %v\n", err)
					}
				}()
			}

			if len(systemdTargets) > 0 {
				monitorCount++
				wg.Add(1)
				sm := &watch.SystemdMonitor{Run: genericRunner, Dir: dir, Interval: dur}
				go func() {
					defer wg.Done()
					if err := sm.Watch(ctx, systemdTargets, incCh); err != nil && ctx.Err() == nil {
						fmt.Fprintf(os.Stderr, "[systemd-monitor] error: %v\n", err)
					}
				}()
			}

			if len(pm2Targets) > 0 {
				monitorCount++
				wg.Add(1)
				pm := &watch.PM2Monitor{Run: genericRunner, Dir: dir, Interval: dur}
				go func() {
					defer wg.Done()
					if err := pm.Watch(ctx, pm2Targets, incCh); err != nil && ctx.Err() == nil {
						fmt.Fprintf(os.Stderr, "[pm2-monitor] error: %v\n", err)
					}
				}()
			}

			proxmoxTargets := buildProxmoxTargets()
			if len(proxmoxTargets) > 0 {
				monitorCount++
				wg.Add(1)
				proxmoxMon := &watch.ProxmoxMonitor{Targets: proxmoxTargets, Dir: dir, Interval: dur, Keep: watchCfg.Retention.MaxIncidents, Flapping: watchCfg.Flapping}
				go func() {
					defer wg.Done()
					if err := proxmoxMon.Watch(ctx, incCh); err != nil && ctx.Err() == nil {
						fmt.Fprintf(os.Stderr, "[proxmox-monitor] error: %v\n", err)
					}
				}()
				fmt.Printf("  Proxmox endpoints: %d\n", len(proxmoxTargets))
			}

			// With no restart monitors there is nothing to close incCh, and a
			// nil channel is never selected — so the loop below waits on the
			// thresholds and the signal instead of seeing a closed channel and
			// treating it as "all monitors stopped".
			var incidents <-chan watch.Incident
			if monitorCount == 0 {
				fmt.Println("  No restart monitors to start.")
			} else {
				incidents = incCh
			}

			// Close incCh when all monitors are done
			monitorsDone := make(chan struct{})
			go func() {
				wg.Wait()
				close(monitorsDone)
				close(incCh)
			}()

			// Print incidents as they arrive
			for {
				select {
				case inc, ok := <-incidents:
					if !ok {
						fmt.Println("\nAll monitors stopped.")
						cancel()
						waitForChat(chatDone)
						waitForResend(resent, sig)
						return nil
					}

					// Proxmox incidents are state transitions on an endpoint or a
					// configured guest, not a process restart: they carry no exit
					// code or logs to analyze, and "flapping" would only measure
					// how often a poll caught a different answer. The monitor has
					// already saved the incident itself.
					if inc.Source == "proxmox" {
						if notifier != nil {
							flap := watch.FlappingResult{}
							if inc.Flapping != nil {
								flap = *inc.Flapping
							}
							sayNotifyErrors(os.Stderr, notifier.NotifyIncident(inc, flap, nil, time.Now()))
						}
						ts := time.Now().Format("15:04:05")
						verb := "INCIDENT"
						if inc.Recovered {
							verb = "RECOVERED"
						}
						fmt.Printf("[%s] PROXMOX %s: %s\n", ts, verb, inc.PostLogs)
						continue
					}

					// The exit code is the analyser's highest-confidence signal —
					// 139 a segfault, 143 a SIGTERM, 137 a SIGKILL that is only
					// called OOM when OOMKilled says so — and leaving it
					// unset meant every incident reached `case 0` and was
					// reported as a clean exit (#108).
					crashInfo := watch.CrashInfo{
						ErrorLog:  inc.PreLogs,
						Backend:   getBackendKind(inc.Container, targets),
						OOMKilled: inc.OOMKilled,
					}
					if inc.ExitCode != nil {
						crashInfo.ExitCode = *inc.ExitCode
					}
					summary := watch.Analyze(crashInfo)
					inc.CrashAnalysis = &summary

					// Refs, not incidents: this runs on every save, and the
					// decision only needs the container and the time, both of
					// which the filename already carries.
					refs, _ := watch.ListIncidentRefs(dir)
					flapResult := watchCfg.Flapping.CheckRefs(inc.Container, refs, time.Now())
					if flapResult.IsFlapping {
						inc.Flapping = &flapResult
					}

					_ = watch.SaveIncident(dir, &inc, watchCfg.Retention.MaxIncidents)

					if notifier != nil {
						sayNotifyErrors(os.Stderr, notifier.NotifyIncident(inc, flapResult, &summary, time.Now()))
					}

					ts := time.Now().Format("15:04:05")
					fmt.Printf("[%s] INCIDENT: %s (incident %s)\n", ts, inc.Container, inc.ID)
					fmt.Printf("  Crash: %s (%s, confidence: %s)\n", summary.Reason, summary.Category, summary.Confidence)
					if flapResult.IsFlapping {
						fmt.Printf("  ⚠ FLAPPING: %s (%d restarts in %s window)\n", flapResult.Level, flapResult.Count, flapResult.Window)
					}
				case e, ok := <-thresholdCh:
					if !ok {
						thresholdCh = nil
						continue
					}
					fmt.Println(alerts.FormatEvent(e))
					if providers != nil && !providers.IsEmpty() {
						// The terminal line above pads its columns; a chat
						// app shows the readable title instead. Details stays
						// that line, as the webhook payload has always
						// carried it.
						event := alerts.NotifyEvent{
							RuleName: e.Resource,
							Status:   e.Severity,
							Details:  e.Message,
							Title:    e.Title(),
							Time:     e.Time.Format(time.RFC3339),
						}
						lines.route(e, providers, dockerTargets, notifier, func(to *alerts.NotifyConfig) {
							if to != nil && !to.IsEmpty() {
								sayNotifyErrors(os.Stderr, alerts.NotifyAll(to, event)...)
							}
						})
					}
				case msg, ok := <-ruleCh:
					if !ok {
						ruleCh = nil
						continue
					}
					fmt.Println(msg)
				case <-logTick:
					if err := service.TrimLog(logPath, service.MaxLogBytes); err != nil {
						fmt.Fprintf(os.Stderr, "warning: trim %s: %v\n", logPath, err)
					}
				case <-sig:
					fmt.Println("\nStopping all monitors.")
					cancel()
					// Cancelling only asks: exec.CommandContext kills docker
					// events from its own goroutine, and returning here let the
					// process exit first, leaving the child reparented to pid 1
					// (#360). Wait for the monitors, but not for ever, and let
					// a second signal cut the wait short.
					stopped := make(chan struct{})
					go func() {
						<-monitorsDone
						<-chatDone
						close(stopped)
					}()
					select {
					case <-stopped:
						waitForResend(resent, sig)
					case <-sig:
					case <-time.After(monitorStopTimeout):
						fmt.Fprintf(os.Stderr, "warning: monitors did not stop within %s; exiting anyway\n", monitorStopTimeout)
					}
					return nil
				}
			}
		},
	}

	cmd.Flags().StringVar(&interval, "interval", "30s", "Check/poll interval (e.g. 30s, 1m, 5m)")
	// The chat's Bot API base, as homebutler chat --api-url: for a
	// self-hosted Bot API server, and for testing against a fake one.
	cmd.Flags().StringVar(&chatAPIURL, "chat-api-url", chat.DefaultAPIURL, "Telegram Bot API base URL for the chat")
	_ = cmd.Flags().MarkHidden("chat-api-url")
	return cmd
}

// resendAlerts sends what a channel could not take when it happened, beside the
// monitors, and returns a channel closed once it has stopped.
func resendAlerts(ctx context.Context, providers *notify.ProviderConfig, chats []int64) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		notify.Resend(ctx, providers, chats, os.Stderr)
	}()
	return done
}

// waitForResend lets a late message that is under way come to its end, so it is
// not sent again after the restart. Not for long: what is lost otherwise is
// that a message arrives twice.
func waitForResend(done <-chan struct{}, sig <-chan os.Signal) {
	select {
	case <-done:
	case <-sig:
	case <-time.After(3 * time.Second):
	}
}

// sayNotifyErrors prints a line for each channel that failed, also for those
// that were joined into one error.
func sayNotifyErrors(w io.Writer, errs ...error) {
	for _, err := range errs {
		if joined, ok := err.(interface{ Unwrap() []error }); ok {
			sayNotifyErrors(w, joined.Unwrap()...)
		} else if err != nil {
			_, _ = fmt.Fprintf(w, "  → notify error: %v\n", err)
		}
	}
}

// watchBackups looks after the backups beside the monitors when the config says
// how old the newest may get. A value that cannot be read, or no channel to
// send through, is said and is no reason not to watch the rest.
func watchBackups(ctx context.Context, providers *alerts.NotifyConfig) {
	after, err := cfg.BackupAlertAfter()
	if err == nil && after == 0 {
		return
	}
	if err == nil && len(providers.EnabledChannels()) == 0 {
		err = errors.New(providers.WhyNone(cfg.File()))
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: nobody is told about backups: %v\n", err)
		return
	}
	folder := cfg.ResolveBackupDir()
	fmt.Printf("  Backups: you are told when one fails, or when the newest in %s is older than %s\n", folder, alerts.Age(after))
	sender := notify.NewDispatcher(providers, 0)
	go alerts.WatchBackups(ctx, alerts.BackupWatch{Folder: folder, After: after, Log: os.Stderr, Send: func(e notify.Event) bool {
		fmt.Printf("[%s] %s %s: %s\n", e.Time.Format("15:04:05"), e.Name, e.Status, e.Details)
		errs := sender.SendImmediate(e)
		sayNotifyErrors(os.Stderr, errs...)
		// One that is kept arrives late, and is not to be told a second time.
		lost := 0
		for _, err := range errs {
			if errors.Is(err, notify.ErrLost) {
				lost++
			}
		}
		return lost < len(providers.EnabledChannels())
	}})
}

// resolveIncidentCap resolves the incident retention cap the way watch start
// does: config.yaml wins over watch/config.json, and an unset value takes the
// default rather than reading as unlimited.
func resolveIncidentCap(dir string) int {
	watchCfg, err := watch.LoadWatchConfig(dir)
	if err != nil || watchCfg == nil {
		defaults := watch.DefaultWatchConfig()
		watchCfg = &defaults
	}
	if cfg != nil {
		watchCfg.Retention = cfg.Watch.Retention
	}
	watchCfg.Retention.Normalize()
	return watchCfg.Retention.MaxIncidents
}

func newWatchHistoryCmd() *cobra.Command {
	var (
		limit     int
		container string
		logs      bool
	)
	cmd := &cobra.Command{
		Use:     "history",
		Args:    cobra.NoArgs,
		Aliases: []string{"incidents"},
		Short:   "List restart history",
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, err := watch.WatchDir()
			if err != nil {
				return err
			}
			incidents, warnings, err := watch.HistoryWithWarnings(dir, watch.HistoryOptions{
				Limit:     limit,
				Container: container,
				Logs:      logs,
			})
			if err != nil {
				return err
			}
			// On stderr, so --json stays the list it has always been.
			for _, w := range warnings {
				fmt.Fprintln(os.Stderr, "warning: "+w)
			}
			if jsonOutput {
				return output(incidents, true)
			}
			if len(incidents) == 0 {
				fmt.Println("No restart history recorded.")
				return nil
			}

			fmt.Printf("%-20s  %-36s  %-20s  %s\n", "CONTAINER", "INCIDENT ID", "DETECTED", "INFO")
			for _, inc := range incidents {
				id := inc.ID
				if inc.RestartCount > 0 {
					id = fmt.Sprintf("%s (restart #%d)", inc.ID, inc.RestartCount)
				}
				info := ""
				if inc.Flapping != nil {
					info += "[FLAPPING] "
				}
				if inc.CrashAnalysis != nil {
					info += inc.CrashAnalysis.Category
				}
				if inc.Source == "proxmox" {
					if inc.Recovered {
						info += "[RECOVERED] "
					}
					info += inc.ProxmoxState + " " + inc.PostLogs
				}
				fmt.Printf("%-20s  %-36s  %-20s  %s\n",
					inc.Container, id,
					inc.DetectedAt.Format("2006-01-02 15:04:05"),
					info)
			}
			return nil
		},
	}

	cmd.Flags().IntVar(&limit, "limit", 0, "Show only the most recent N incidents (0 = all)")
	cmd.Flags().StringVar(&container, "container", "", "Show only incidents for this target")
	// Only affects --json. The table never printed logs, and a hundred lines of
	// container output twice per incident is not something to put in a table.
	cmd.Flags().BoolVar(&logs, "logs", false, "Include captured logs in --json output")
	return cmd
}

func newWatchShowCmd() *cobra.Command {
	var (
		withContext bool
		container   string
		logs        bool
	)
	cmd := &cobra.Command{
		Use:   "show [incident-id]",
		Short: "Show incident details",
		Long: `Show one recorded incident: by ID, or the latest one for a target with
--container.

--context adds what report saw change around it: the newest snapshot before
the incident compared with the first one after it, or with the current state
when no report has run since, split into the changes to the incident's own
container and everything else. The window is placed at the new run's start
when the incident has one earlier than its detection, since watch check
records the time it ran. --logs adds the captured logs, which --context
otherwise leaves out.`,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 1 {
				return fmt.Errorf("accepts at most one incident ID, received %d", len(args))
			}
			if (len(args) == 1) == (container != "") {
				return fmt.Errorf("give an incident ID or --container, not both and not neither")
			}
			if logs && !withContext {
				return fmt.Errorf("--logs only applies with --context; watch show already prints the logs")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, err := watch.WatchDir()
			if err != nil {
				return err
			}
			id := ""
			if len(args) == 1 {
				id = args[0]
			}
			if withContext {
				if err := loadConfig(); err != nil {
					return err
				}
				ctx, err := report.ContextFor(cfg, dir, id, container, logs)
				if err != nil {
					return err
				}
				if jsonOutput {
					return output(ctx, true)
				}
				printIncidentContext(ctx, logs)
				return nil
			}
			inc, warnings, err := watch.FindIncident(dir, id, container)
			for _, w := range warnings {
				fmt.Fprintln(os.Stderr, "warning: "+w)
			}
			if err != nil {
				return err
			}
			if jsonOutput {
				return output(inc, true)
			}

			fmt.Printf("Incident:  %s\n", inc.ID)
			fmt.Printf("Container: %s\n", inc.Container)
			fmt.Printf("Detected:  %s\n", inc.DetectedAt.Format("2006-01-02 15:04:05"))
			if inc.RestartCount > 0 {
				fmt.Printf("Restarts:  %d\n", inc.RestartCount)
			}
			if inc.Source == "proxmox" {
				fmt.Printf("State:     %s\n", inc.ProxmoxState)
				if inc.ProxmoxClass != "" {
					fmt.Printf("Class:     %s\n", inc.ProxmoxClass)
				}
				fmt.Printf("Recovered: %t\n", inc.Recovered)
			}
			fmt.Printf("Previous Start: %s\n", inc.PrevStarted)
			fmt.Printf("Current Start:  %s\n", inc.CurrStarted)
			if inc.CrashAnalysis != nil {
				fmt.Println()
				fmt.Println("=== Crash Analysis ===")
				fmt.Printf("Category:   %s\n", inc.CrashAnalysis.Category)
				fmt.Printf("Reason:     %s\n", inc.CrashAnalysis.Reason)
				fmt.Printf("Confidence: %s\n", inc.CrashAnalysis.Confidence)
				if inc.CrashAnalysis.Signal != "" {
					fmt.Printf("Signal:     %s\n", inc.CrashAnalysis.Signal)
				}
				if len(inc.CrashAnalysis.Patterns) > 0 {
					fmt.Printf("Patterns:   %s\n", strings.Join(inc.CrashAnalysis.Patterns, ", "))
				}
			}
			if inc.Flapping != nil {
				fmt.Println()
				fmt.Printf("⚠ FLAPPING: %s (%d restarts in %s window, since %s)\n",
					inc.Flapping.Level, inc.Flapping.Count, inc.Flapping.Window,
					inc.Flapping.Since.Format("15:04:05"))
			}
			fmt.Println()
			printIncidentLogs(*inc)
			return nil
		},
	}
	cmd.Flags().BoolVar(&withContext, "context", false, "Add what report saw change around the incident")
	cmd.Flags().StringVar(&container, "container", "", "Show the latest incident for this target instead of one by ID")
	// --context leaves the logs out, as watch history --json does, so the
	// changes are what the screen shows. Plain watch show has always printed
	// them, so the flag means nothing there and is refused.
	cmd.Flags().BoolVar(&logs, "logs", false, "With --context, include the captured logs")
	return cmd
}

// printIncidentLogs prints the captured logs, each cut to 5000 characters.
func printIncidentLogs(inc watch.Incident) {
	if inc.PreLogs != "" {
		fmt.Println("=== Pre-Death Logs ===")
		fmt.Println(truncateLog(inc.PreLogs))
		fmt.Println()
	}
	fmt.Println("=== Post-Restart Logs ===")
	fmt.Println(truncateLog(inc.PostLogs))
}

func truncateLog(s string) string {
	if runes := []rune(s); len(runes) > 5000 {
		return string(runes[:5000]) + "\n... (truncated)"
	}
	return s
}

// printIncidentContext is --context for a person: the incident in a few
// lines, then the two lists, then the note. Every time is UTC, written as
// RFC 3339, so the incident and the snapshots compared read in one clock.
func printIncidentContext(c *report.IncidentContext, logs bool) {
	inc := c.Incident
	fmt.Printf("Incident:  %s\n", inc.ID)
	fmt.Printf("Container: %s\n", inc.Container)
	fmt.Printf("Detected:  %s\n", inc.DetectedAt.UTC().Format(time.RFC3339))
	if c.AnchoredOn != "detected_at" {
		fmt.Printf("Anchored:  %s (%s)\n", c.AnchoredAt, c.AnchoredOn)
	}
	if inc.CrashAnalysis != nil {
		fmt.Printf("Analysis:  %s — %s\n", inc.CrashAnalysis.Category, inc.CrashAnalysis.Reason)
	}
	if c.Compared {
		after := c.After
		if c.AfterIsCurrent {
			after += " (current state)"
		}
		fmt.Printf("Compared:  %s → %s\n", c.Before, after)
		if c.Unattributed == "" {
			printChangeLines("About "+inc.Container, c.AboutTarget)
		}
		printChangeLines("Other changes", c.OtherChanges)
	}
	if c.Unattributed != "" {
		fmt.Println()
		fmt.Println("No change is tied to " + inc.Container + ": " + c.Unattributed + ".")
	}
	if c.Note != "" {
		fmt.Println()
		fmt.Println(c.Note)
	}
	for _, w := range c.Warnings {
		fmt.Println()
		fmt.Println("Warning: " + w)
	}
	if logs {
		fmt.Println()
		printIncidentLogs(inc)
	}
}

func printChangeLines(title string, lines []report.ChangeLine) {
	fmt.Println()
	fmt.Printf("=== %s ===\n", title)
	if len(lines) == 0 {
		fmt.Println("No changes.")
		return
	}
	for _, l := range lines {
		fmt.Println(l.Text)
	}
}

func getBackendKind(container string, targets []watch.Target) string {
	for _, t := range targets {
		if t.Container == container || t.EffectiveUnit() == container {
			return t.EffectiveKind()
		}
	}
	return "docker"
}

func restartLabel(count int) string {
	if count > 0 {
		return fmt.Sprintf("restart #%d", count)
	}
	return "restart detected"
}

// promptSelect displays a numbered list of options and returns the chosen index.
// labels are the display strings; options are the underlying values (used only for caller).
func promptSelect(scanner *bufio.Scanner, prompt string, options, labels []string) (int, error) {
	fmt.Printf("? %s:\n", prompt)
	for i, label := range labels {
		fmt.Printf("  %d) %s\n", i+1, label)
	}
	for {
		fmt.Print("Enter number [1]: ")
		if !scanner.Scan() {
			return 0, fmt.Errorf("interrupted")
		}
		input := strings.TrimSpace(scanner.Text())
		if input == "" {
			return 0, nil
		}
		n, err := strconv.Atoi(input)
		if err != nil || n < 1 || n > len(options) {
			fmt.Printf("Please enter a number between 1 and %d.\n", len(options))
			continue
		}
		return n - 1, nil
	}
}

func isValidTargetName(name string) bool { return watch.ValidName(name) }

// alertsLoadWarning is what watch start prints when loadAlertsConfig fails.
// Only the rules are lost: the threshold watcher reads cfg.Alerts, which
// loadConfig has already loaded, so it starts either way. Notification
// channels are lost too only when the failure is in a standalone alerts file,
// which loadAlertsConfig reads only when config.yaml has neither rules nor
// channels of its own.
func alertsLoadWarning(err error) string {
	msg := fmt.Sprintf("warning: cannot load alerts configuration: %v; continuing without these rules; %s", err, alerts.ChecksStillRun)
	var fileErr *rulesFileError
	if errors.As(err, &fileErr) {
		msg += fmt.Sprintf(" (notification channels in %s are skipped too)", fileErr.path)
	}
	return msg
}

// stateLines decides where the watcher's container state lines go. Every
// channel, as always, with one exception, decided without timers: when the
// chat covers notify.telegram.chat_id and the container is on the docker
// watch list, Telegram does not get "web is restarting" or the "web is
// running again" that ends it. A container restarting itself is a crash the
// incident path reports, under watch.notify's notify_on and cooldown, which
// is what the user set for hearing about those. Every state that means it
// stays down or is stuck, exited, dead, paused, created, still goes to
// Telegram, even when the chat has said so too: a container that is down for
// good is never left silent.
type stateLines struct {
	mu sync.Mutex
	// last is each watched container's last state line, so a "running
	// again" goes where the line it ends went.
	last map[string]string
}

func newStateLines() *stateLines {
	return &stateLines{last: map[string]string{}}
}

func (s *stateLines) route(e alerts.Event, providers *alerts.NotifyConfig, docker []watch.Target, n *watch.WatchNotifier, send func(*alerts.NotifyConfig)) {
	name, isContainer := strings.CutPrefix(e.Resource, "container:")
	if providers == nil || providers.Telegram == nil || !isContainer || n == nil || n.Chat == nil || n.CoveredChat == 0 || !watchedDocker(name, docker) {
		send(providers)
		return
	}
	rest := *providers
	rest.Telegram = nil

	s.mu.Lock()
	var restarting bool
	if e.Severity == "ok" {
		restarting = s.last[name] == "restarting"
		delete(s.last, name)
	} else {
		_, state, _ := strings.Cut(e.Message, "' is ")
		s.last[name] = state
		restarting = state == "restarting"
	}
	s.mu.Unlock()

	if restarting {
		send(&rest)
		return
	}
	send(providers)
}

func watchedDocker(name string, docker []watch.Target) bool {
	for _, t := range docker {
		if t.EffectiveUnit() == name {
			return true
		}
	}
	return false
}
