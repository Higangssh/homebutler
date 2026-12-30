package cmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/Higangssh/homebutler/internal/alerts"
	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/docker"
	"github.com/Higangssh/homebutler/internal/notify"
	"github.com/Higangssh/homebutler/internal/watch"
	"github.com/charmbracelet/lipgloss"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

func newAlertsCmd() *cobra.Command {
	var watchMode bool
	var interval string
	var alertsConfig string

	cmd := &cobra.Command{
		Use:   "alerts",
		Short: "Advanced resource threshold checks (CPU, memory, disk)",
		Long: `Check system resource thresholds for CPU, memory, and disk usage.

Without --watch this is a one-shot reading of the current thresholds.

'homebutler watch start' now runs these same checks alongside restart
detection, through one notifier and one process, so --watch here is the
narrower option: it prints when a threshold is crossed and when a container
stops or comes back, and sends no notification. With a rules file it runs
those rules and nothing else. Prefer 'watch start' unless you specifically
want to see this in a terminal.

Use --watch to continuously monitor resources (Ctrl+C to stop).
Use --interval to set the monitoring interval (default: 30s).
Use --alerts-config to load YAML rules for self-healing mode.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := loadConfig(); err != nil {
				return err
			}
			if watchMode {
				if err := refuseWatchOnServer(cfg); err != nil {
					return err
				}
			}
			if handled, err := maybeRouteRemote(cmd); handled {
				return err
			}
			if watchMode {
				return runAlertsWatch(interval, alertsConfig)
			}
			result, err := alerts.Check(&config.AlertConfig{CPU: cfg.Alerts.CPU, Memory: cfg.Alerts.Memory, Disk: cfg.Alerts.Disk})
			if err != nil {
				return fmt.Errorf("failed to check alerts: %w", err)
			}
			return output(result, jsonOutput)
		},
	}

	cmd.Flags().BoolVar(&watchMode, "watch", false, "Continuously monitor resources (Ctrl+C to stop)")
	cmd.Flags().StringVar(&interval, "interval", "30s", "Monitoring interval (e.g. 30s, 1m)")
	cmd.Flags().StringVar(&alertsConfig, "alerts-config", "", "Path to alerts YAML config for self-healing rules")

	cmd.AddCommand(newAlertsInitCmd())
	cmd.AddCommand(newAlertsHistoryCmd())
	cmd.AddCommand(newAlertsTestNotifyCmd())

	return cmd
}

func newAlertsInitCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Args:  cobra.NoArgs,
		Short: "Interactively generate a user-friendly config.yaml template",
		RunE: func(cmd *cobra.Command, args []string) error {
			home, err := os.UserHomeDir()
			if err != nil {
				return fmt.Errorf("cannot determine home directory: %w", err)
			}
			path := filepath.Join(home, ".config", "homebutler", "config.yaml")
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return fmt.Errorf("failed to create directory: %w", err)
			}

			// If file exists, ask whether to overwrite
			if _, err := os.Stat(path); err == nil {
				fmt.Printf("%s already exists. Overwrite? [y/N]: ", path)
				scanner := bufio.NewScanner(os.Stdin)
				scanner.Scan()
				ans := strings.TrimSpace(strings.ToLower(scanner.Text()))
				if ans != "y" && ans != "yes" {
					fmt.Println("Aborted.")
					return nil
				}
			}
			approval, err := approvalToKeep(path)
			if err != nil {
				return err
			}
			if approval != nil {
				fmt.Println(approvalStays)
			}

			result, err := alerts.RunInitPrompt(os.Stdin, os.Stdout, docker.List)
			if err != nil {
				return err
			}

			yamlStr, err := alerts.BuildYAML(result)
			if err != nil {
				return err
			}

			if approval != nil {
				block, err := yaml.Marshal(map[string]*config.MCPConfig{"mcp": approval})
				if err != nil {
					return err
				}
				yamlStr += "\n" + string(block)
			}

			if err := os.WriteFile(path, []byte(yamlStr), 0o600); err != nil {
				return fmt.Errorf("failed to write config: %w", err)
			}

			okStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("82"))
			fmt.Println()
			fmt.Println(okStyle.Render(fmt.Sprintf("✅ Created %s", path)))
			fmt.Println(okStyle.Render("🛡️  Run: homebutler alerts --watch"))
			fmt.Println("Legacy ~/.homebutler/alerts.yaml is still supported as fallback, but config.yaml is now preferred.")
			return nil
		},
	}
}

func newAlertsHistoryCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "history",
		Args:  cobra.NoArgs,
		Short: "Show recent alert and remediation history",
		RunE: func(cmd *cobra.Command, args []string) error {
			entries, err := alerts.LoadHistory()
			if err != nil {
				return fmt.Errorf("failed to load history: %w", err)
			}
			if jsonOutput {
				return output(entries, true)
			}
			fmt.Print(alerts.FormatHistory(entries))
			return nil
		},
	}
}

func newAlertsTestNotifyCmd() *cobra.Command {
	var alertsConfig string

	cmd := &cobra.Command{
		Use:   "test-notify",
		Args:  cobra.NoArgs,
		Short: "Send a test notification to all configured providers",
		Long: `Send a test notification to all configured providers.

For new users, prefer 'homebutler notify test'.
This command remains for backward compatibility.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			// Without this the package-level cfg is nil, loadAlertsConfig skips
			// the config.yaml branch entirely, and the command that exists to
			// test notify cannot see the notify block in the file the docs tell
			// people to put it in. A missing config file is not an error here —
			// Load returns defaults — so the legacy path still works.
			if err := loadConfig(); err != nil {
				return err
			}

			rulesCfg, err := loadAlertsConfig(alertsConfig)
			if err != nil {
				return err
			}
			var notifyCfg *alerts.NotifyConfig
			if rulesCfg != nil {
				notifyCfg = alerts.ResolveNotifyConfig(rulesCfg)
			}
			if len(notifyCfg.EnabledChannels()) == 0 {
				if notifyCfg != nil && cfg.Notify.IsEmpty() {
					// The incomplete channel is in a legacy alerts file, which
					// config validate does not read.
					return fmt.Errorf("the alerts file has a notification channel without all its required keys")
				}
				return errors.New(notifyCfg.WhyNone(cfg.File()))
			}

			event := alerts.TestEvent()

			// Which channel failed comes from the error's type. Searching the
			// message for the channel name reported a Discord failure as a
			// webhook failure too, because the error quotes a URL containing
			// the word (#177).
			done := beginAction("notify_test", nil)
			results := alerts.TestNotify(notifyCfg, event)
			done(notify.AllSent(results))

			if jsonOutput {
				if err := output(results, true); err != nil {
					return err
				}
			} else {
				fmt.Println("Sending test notification...")
				for _, r := range results {
					if r.Sent {
						fmt.Printf("  ✅ %s: sent\n", r.Channel)
						continue
					}
					fmt.Printf("  ❌ %s: %s\n", r.Channel, r.Error)
				}
			}

			failures := 0
			for _, r := range results {
				if !r.Sent {
					failures++
				}
			}
			if failures > 0 {
				return fmt.Errorf("%d provider(s) failed", failures)
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&alertsConfig, "alerts-config", "", "Path to alerts YAML config")
	return cmd
}

func loadAlertsConfig(alertsConfigPath string) (*alerts.AlertsConfig, error) {
	if cfg != nil {
		uc := &alerts.UserConfig{}
		uc.Notify = cfg.Notify
		uc.Watch.Enabled = cfg.Watch.Notify.Enabled
		uc.Watch.NotifyOn = cfg.Watch.Notify.NotifyOn
		uc.Watch.Cooldown = cfg.Watch.Notify.Cooldown
		uc.Alerts.CPU = cfg.Alerts.CPU
		uc.Alerts.Memory = cfg.Alerts.Memory
		uc.Alerts.Disk = cfg.Alerts.Disk
		data, err := os.ReadFile(cfg.Path)
		if err == nil {
			_ = yaml.Unmarshal(data, uc)
		}
		if len(uc.Alerts.Rules) > 0 || !uc.Notify.IsEmpty() {
			return alerts.FromConfigRules(uc.Alerts.Rules, uc.Notify)
		}
	}
	if alertsConfigPath != "" {
		return loadRulesFile(alertsConfigPath)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, nil
	}
	defaultPath := filepath.Join(home, ".homebutler", "alerts.yaml")
	if _, statErr := os.Stat(defaultPath); statErr != nil {
		return nil, nil
	}
	fmt.Fprintln(os.Stderr, "warning: ~/.homebutler/alerts.yaml is deprecated, move rules/notify into config.yaml")
	return loadRulesFile(defaultPath)
}

// rulesFileError is a failure to load a standalone alerts file rather than
// config.yaml's rules. Only then are that file's notification channels lost
// with its rules, which watch start's warning needs to tell apart.
type rulesFileError struct {
	path string
	err  error
}

func (e *rulesFileError) Error() string { return e.err.Error() }
func (e *rulesFileError) Unwrap() error { return e.err }

func loadRulesFile(path string) (*alerts.AlertsConfig, error) {
	rules, err := alerts.LoadRules(path)
	if err != nil {
		return nil, &rulesFileError{path: path, err: err}
	}
	nameHost(rules)
	return rules, nil
}

// nameHost gives the channels of a legacy alerts file, which knows no servers,
// the name config.yaml has for this machine.
func nameHost(rules *alerts.AlertsConfig) { rules.Notify.SetHost(cfg.LocalName()) }

func runAlertsWatch(intervalStr, alertsConfigPath string) error {
	interval, err := time.ParseDuration(intervalStr)
	if err != nil {
		return fmt.Errorf("invalid interval %q: %w", intervalStr, err)
	}

	// Try to load YAML rules for self-healing
	var rulesCfg *alerts.AlertsConfig
	if alertsConfigPath != "" {
		rulesCfg, err = alerts.LoadRules(alertsConfigPath)
		if err != nil {
			return fmt.Errorf("failed to load alerts config: %w", err)
		}
	} else {
		// Try default path
		home, _ := os.UserHomeDir()
		if home != "" {
			defaultPath := filepath.Join(home, ".homebutler", "alerts.yaml")
			if _, statErr := os.Stat(defaultPath); statErr == nil {
				rulesCfg, err = alerts.LoadRules(defaultPath)
				if err != nil {
					return fmt.Errorf("failed to load alerts config: %w", err)
				}
			}
		}
	}

	if rulesCfg != nil {
		nameHost(rulesCfg)
	}

	// If we have rules, run self-healing watch
	if rulesCfg != nil && len(rulesCfg.Rules) > 0 {
		return runSelfHealingWatch(interval, rulesCfg)
	}

	// Fallback to basic watch mode
	watchCfg := alerts.WatchConfig{
		Interval: interval,
		Alert:    cfg.Alerts,
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		cancel()
	}()

	fmt.Fprintf(os.Stderr, "🔍 Watching local server (interval: %s, Ctrl+C to stop)\n\n", interval)

	events := alerts.Watch(ctx, watchCfg)
	for e := range events {
		fmt.Println(alerts.FormatEvent(e))
	}
	fmt.Fprintln(os.Stderr, "\n👋 Stopped watching.")
	return nil
}

func runSelfHealingWatch(interval time.Duration, rulesCfg *alerts.AlertsConfig) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		cancel()
	}()

	warnUnprivilegedSystemdRules(rulesCfg)

	fmt.Fprintf(os.Stderr, "🛡️ Self-Healing active — watching %d rules (interval: %s, Ctrl+C to stop)\n\n",
		len(rulesCfg.Rules), interval)

	// Restarting a target that is already in a restart loop feeds the loop, so
	// the playbook asks the recorded incident history before acting. A watch
	// directory that cannot be resolved means no history to consult, not a
	// reason to refuse to run.
	var flap alerts.FlapChecker
	if dir, err := watch.WatchDir(); err == nil {
		flap = watch.IncidentHistory{Dir: dir, Flapping: resolveFlappingConfig(dir)}
	}

	resent := resendAlerts(ctx, alerts.ResolveNotifyConfig(rulesCfg), nil)
	events := alerts.WatchRules(ctx, interval, rulesCfg, flap)
	for e := range events {
		fmt.Println(e)
	}
	cancel()
	waitForResend(resent, sigCh)
	fmt.Fprintln(os.Stderr, "\n👋 Stopped watching.")
	return nil
}

// resolveFlappingConfig resolves the flapping thresholds the way `watch start`
// does: config.yaml wins over watch/config.json, defaults fill the rest. The
// two must not disagree about what counts as flapping, or a target would be
// suppressed by one command and restarted by the other.
func resolveFlappingConfig(dir string) watch.FlappingConfig {
	watchCfg, err := watch.LoadWatchConfig(dir)
	if err != nil || watchCfg == nil {
		d := watch.DefaultWatchConfig()
		watchCfg = &d
	}
	if cfg != nil {
		watchCfg.Flapping = cfg.Watch.Flapping
	}
	return watchCfg.Flapping
}

// warnUnprivilegedSystemdRules says up front that a systemd restart rule will
// not work, rather than letting the user find out when it matters.
//
// systemctl restart needs root or a polkit rule. A remediation that silently
// no-ops is worse than one that was never configured, and the moment it fires
// is the worst time to discover the problem.
func warnUnprivilegedSystemdRules(rulesCfg *alerts.AlertsConfig) {
	if rulesCfg == nil || runtime.GOOS == "windows" || os.Geteuid() == 0 {
		return
	}

	var names []string
	for _, rule := range rulesCfg.Rules {
		if rule.Action == "restart" && rule.EffectiveKind() == watch.KindSystemd {
			names = append(names, rule.Name)
		}
	}
	if len(names) == 0 {
		return
	}

	fmt.Fprintf(os.Stderr,
		"⚠️  %s restart systemd units but homebutler is not running as root: %s\n"+
			"   systemctl will refuse, and the restart will be reported as failed.\n"+
			"   Run as root, or grant a polkit rule for the units involved.\n\n",
		plural(len(names), "rule"), strings.Join(names, ", "))
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun + " will"
	}
	return fmt.Sprintf("%d %ss will", n, noun)
}
