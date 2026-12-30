package cmd

import (
	"fmt"
	"os"
	"strings"

	"github.com/Higangssh/homebutler/internal/service"
	"github.com/Higangssh/homebutler/internal/watch"
	"github.com/spf13/cobra"
)

func newWatchInstallCmd() *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Register watch with the host's service supervisor",
		Long: `Write a service unit so monitoring goes on without a terminal.

On Linux it stops at logout, and does not start at boot, until lingering is on:
loginctl enable-linger $USER. On macOS it runs while you are signed in.

homebutler does not run a daemon of its own. This hands the monitoring loop to
whatever the host already supervises with: a systemd user unit on Linux, a
launchd agent on macOS.

Both are user-level, and neither is a preference. On Linux the watch list lives
under the invoking user's home directory, so a unit running as root would find
an empty list and monitor nothing. On macOS Docker Desktop only runs inside a
logged-in session, so a LaunchDaemon would poll a daemon that is not there.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			kind, err := service.Detect()
			if err != nil {
				return err
			}
			home, err := os.UserHomeDir()
			if err != nil {
				return fmt.Errorf("cannot determine home directory: %w", err)
			}
			exe, err := os.Executable()
			if err != nil {
				return fmt.Errorf("cannot determine the homebutler binary path: %w", err)
			}

			path := service.UnitPath(kind, home, service.Watch)
			if service.Installed(path) && !force {
				return fmt.Errorf("%s already exists; pass --force to overwrite it", path)
			}
			// launchctl bootstrap fails on a service that is already loaded, so
			// overwriting the file is not enough to make launchd read it — the
			// old configuration stays live. Unload first; the error is ignored
			// because "was not loaded" is the normal case here.
			if service.Installed(path) {
				_ = service.Run(service.StopCommand(kind, path, service.Watch))
			}
			if err := service.Write(path, service.Render(kind, exe, home, service.Watch)); err != nil {
				return err
			}

			start := service.StartCommand(kind, path, service.Watch)
			if err := service.Run(start); err != nil {
				return startFailed(path, err)
			}

			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "✅ %s unit written to %s\n", kind, path)
			fmt.Fprintf(out, "✅ enabled and started\n")
			if note := service.LingerNote(kind); note != "" {
				fmt.Fprintf(out, "\n⚠️  %s\n", note)
			}
			if dir, err := watch.WatchDir(); err == nil {
				if targets, err := watch.LoadTargets(dir); err == nil && len(targets) == 0 {
					fmt.Fprintf(out, "\nNothing is on the watch list yet — no container or service is watched until you add one:\n    homebutler watch add <name>\n")
				}
			}
			fmt.Fprintf(out, "\nUndo with: homebutler watch uninstall\n")
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "Overwrite an existing unit")
	return cmd
}

// startFailed is for a unit that is written and did not start. It says both, so
// the operator knows what is there and how to go on: a second install refuses
// the file this one left.
func startFailed(path string, err error) error {
	hint := ""
	if strings.Contains(err.Error(), "onnect to bus") || strings.Contains(err.Error(), "user scope bus") {
		hint = "\n  → systemd has no session of this user here. Sign in as this user directly, over SSH or at the console, not through su or sudo"
	}
	return fmt.Errorf("wrote %s but could not start it: %w%s\n  → it is installed and not running; once that is put right, run the same command with --force", path, err, hint)
}

// serviceRunning is service.RunningHere, swapped by tests.
var serviceRunning = service.RunningHere

// runningWord and runningValue say whether an installed unit runs, in text and
// in JSON, where null is that the supervisor could not be asked.
func runningWord(u service.Unit) string {
	switch running, known := serviceRunning(u); {
	case running:
		return "yes"
	case known:
		return "no"
	}
	return "unknown, the supervisor could not be asked"
}

func runningValue(installed bool, u service.Unit) any {
	if !installed {
		return false
	}
	if running, known := serviceRunning(u); known {
		return running
	}
	return nil
}

func newWatchUninstallCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "uninstall",
		Short: "Remove the service unit installed by watch install",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			kind, err := service.Detect()
			if err != nil {
				return err
			}
			home, err := os.UserHomeDir()
			if err != nil {
				return fmt.Errorf("cannot determine home directory: %w", err)
			}
			path := service.UnitPath(kind, home, service.Watch)
			if !service.Installed(path) {
				return fmt.Errorf("no unit installed at %s", path)
			}

			// Stopping can fail on a unit that is already stopped, which is not
			// a reason to leave the file behind.
			stopErr := service.Run(service.StopCommand(kind, path, service.Watch))
			if err := os.Remove(path); err != nil {
				return fmt.Errorf("remove %s: %w", path, err)
			}

			out := cmd.OutOrStdout()
			if stopErr != nil {
				fmt.Fprintf(out, "⚠️  could not stop it cleanly: %v\n", stopErr)
			}
			fmt.Fprintf(out, "✅ removed %s\n", path)
			return nil
		},
	}
}

func newWatchStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "installed",
		Short: "Report whether watch is registered with the supervisor",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			kind, err := service.Detect()
			if err != nil {
				return err
			}
			home, err := os.UserHomeDir()
			if err != nil {
				return fmt.Errorf("cannot determine home directory: %w", err)
			}
			path := service.UnitPath(kind, home, service.Watch)
			plan := service.Plan{Kind: kind, Path: path, Start: service.StartCommand(kind, path, service.Watch)}
			if jsonOutput {
				return output(map[string]any{
					"installed": service.Installed(path), "plan": plan,
					"running": runningValue(service.Installed(path), service.Watch),
				}, true)
			}
			out := cmd.OutOrStdout()
			if service.Installed(path) {
				fmt.Fprintf(out, "Installed: %s (%s)\n", path, kind)
				fmt.Fprintf(out, "Running:   %s\n", runningWord(service.Watch))
				return nil
			}
			fmt.Fprintf(out, "Not installed. %s would be written to %s\n", kind, path)
			fmt.Fprintf(out, "    homebutler watch install\n")
			return nil
		},
	}
}
