package cmd

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/Higangssh/homebutler/internal/install"
	"github.com/spf13/cobra"
)

func newInstallCmd() *cobra.Command {
	installCmd := &cobra.Command{
		Use:   "install <app> [options]",
		Short: "Install and manage homelab apps",
		Long: `Install and manage homelab apps via Docker Compose.

Usage:
  homebutler install <app>                Install an app
  homebutler install <app> --port 8080    Custom port
  homebutler install list                 List available apps
  homebutler install status <app>         Check app status
  homebutler install uninstall <app>      Stop (keep data)
  homebutler install purge <app>          Stop + delete data`,
		Args:                  cobra.ArbitraryArgs,
		DisableFlagParsing:    false,
		DisableFlagsInUseLine: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return cmd.Help()
			}
			// This handles the case where someone types "homebutler install <appname>"
			// directly (not via a subcommand).
			return runInstallApp(args[0], cmd)
		},
	}

	installCmd.Flags().String("port", "", "Custom host port")
	installCmd.Flags().String("media", "", "Media directory to mount (jellyfin)")
	installCmd.Flags().Bool("dry-run", false, "Do not actually install, just show what would happen")

	installCmd.AddCommand(
		newInstallListCmd(),
		newInstallStatusCmd(),
		newInstallUninstallCmd(),
		newInstallPurgeCmd(),
	)

	return installCmd
}

func newInstallListCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Args:    cobra.NoArgs,
		Aliases: []string{"ls"},
		Short:   "List available apps",
		RunE: func(cmd *cobra.Command, args []string) error {
			apps := install.List()
			jsonOut, _ := cmd.Root().PersistentFlags().GetBool("json")
			if jsonOut {
				return output(apps, true)
			}
			fmt.Fprintf(os.Stderr, "📦 Available apps (%d):\n\n", len(apps))
			for _, app := range apps {
				fmt.Fprintf(os.Stderr, "  %-20s %s\n", app.Name, app.Description)
			}
			fmt.Fprintln(os.Stderr)
			fmt.Fprintln(os.Stderr, "Usage: homebutler install <app>")
			return nil
		},
	}
}

func newInstallStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status <app>",
		Short: "Check app status",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			status, err := install.Status(args[0])
			if err != nil {
				return err
			}
			icon := "🔴"
			if status == "running" {
				icon = "🟢"
			}
			fmt.Fprintf(os.Stderr, "%s %s: %s\n", icon, args[0], status)
			return nil
		},
	}
}

func newInstallUninstallCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "uninstall <app>",
		Aliases: []string{"rm"},
		Short:   "Stop an app (keep data)",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			appName := args[0]
			if err := install.ValidateAppName(appName); err != nil {
				return err
			}
			fmt.Fprintf(os.Stderr, "🛑 Stopping %s...\n", appName)
			appDir := install.GetInstalledPath(appName)
			done := beginAction("install_uninstall", map[string]any{"app": appName}, install.ContainerIDs(appName)...)
			carried, err := install.Uninstall(appName)
			done(err == nil)
			for _, line := range carried.Lines(appName, "") {
				fmt.Fprintln(os.Stderr, line)
			}
			if err != nil {
				return err
			}
			fmt.Fprintln(os.Stderr, "✅ Stopped and removed containers")
			fmt.Fprintf(os.Stderr, "💡 Data preserved at: %s\n", appDir)
			fmt.Fprintf(os.Stderr, "   To delete everything: homebutler install purge %s\n", appName)
			// Said after the line above, which it qualifies.
			for _, line := range (install.Carryover{}).Lines(appName, carried.UninstallWarning(appName, appDir)) {
				fmt.Fprintln(os.Stderr, line)
			}
			return nil
		},
	}
}

func newInstallPurgeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "purge <app>",
		Short: "Stop an app and delete all data",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			appName := args[0]
			if err := install.ValidateAppName(appName); err != nil {
				return err
			}
			fmt.Fprintf(os.Stderr, "⚠️  Purging %s (containers + data)...\n", appName)
			done := beginAction("install_purge", map[string]any{"app": appName}, install.ContainerIDs(appName)...)
			result, err := install.Purge(appName)
			done(err == nil)
			if err != nil {
				return err
			}
			fmt.Fprint(os.Stderr, purgeSummary(result))
			return nil
		},
	}
}

func runInstallApp(appName string, cmd *cobra.Command) error {
	app, ok := install.Registry[appName]
	if !ok {
		available := make([]string, 0)
		for name := range install.Registry {
			available = append(available, name)
		}
		return fmt.Errorf("unknown app %q. Available: %s", appName, strings.Join(available, ", "))
	}

	// Parse flags from the parent command
	portFlag, _ := cmd.Flags().GetString("port")
	mediaFlag, _ := cmd.Flags().GetString("media")
	dryRunFlag, _ := cmd.Flags().GetBool("dry-run")

	// Validate custom port early
	if portFlag != "" {
		if err := install.ValidatePort(portFlag); err != nil {
			return err
		}
	}

	opts := install.InstallOptions{
		Port:     portFlag,
		MediaDir: mediaFlag,
		DryRun:   dryRunFlag,
	}

	port := app.DefaultPort
	if opts.Port != "" {
		port = opts.Port
	}

	// Pre-check
	fmt.Fprintf(os.Stderr, "🔍 Checking prerequisites for %s...\n", app.Name)
	issues := install.PreCheck(app, port)
	if len(issues) > 0 {
		fmt.Fprintln(os.Stderr, "❌ Pre-check failed:")
		for _, issue := range issues {
			fmt.Fprintf(os.Stderr, "  • %s\n", issue)
		}
		return fmt.Errorf("fix the issues above and try again")
	}
	fmt.Fprintln(os.Stderr, "✅ All checks passed")

	// Special app warnings (non-blocking)
	if warning := install.IsSpecialWarning(app.Name); warning != "" {
		fmt.Fprintln(os.Stderr, warning)
	}

	// Show what will be installed
	appDir := install.AppDir(app.Name)

	fmt.Fprintf(os.Stderr, "\n📦 Installing %s\n", app.Name)
	fmt.Fprintf(os.Stderr, "  Port:    %s (default: %s)\n", port, app.DefaultPort)
	fmt.Fprintf(os.Stderr, "  Path:    %s\n", appDir)
	fmt.Fprintln(os.Stderr)

	// Install
	done := func(bool) {}
	if !opts.DryRun {
		done = beginAction("install_app", map[string]any{"app": app.Name, "port": port})
	}
	carried, err := install.Install(app, opts)
	done(err == nil)
	for _, line := range carried.Lines(app.Name, carried.InstallWarning(app.Name)) {
		fmt.Fprintln(os.Stderr, line)
	}
	var notUp *install.NotUpError
	if errors.As(err, &notUp) {
		fmt.Fprint(os.Stderr, notUpSummary(notUp, appDir, notUp.Logs()))
	}
	if err != nil {
		return err
	}

	if opts.DryRun {
		return nil
	}

	fmt.Fprintln(os.Stderr, "✅ Installation complete!")
	fmt.Fprintf(os.Stderr, "🌐 Access: http://localhost:%s\n", port)
	fmt.Fprintf(os.Stderr, "📁 Config: %s/docker-compose.yml\n", appDir)
	if msg := install.PostInstallMessage(app.Name, port); msg != "" {
		fmt.Fprintf(os.Stderr, "📋 %s\n", msg)
	}
	if (app.Name == "jellyfin" || app.Name == "plex") && mediaFlag == "" {
		fmt.Fprintln(os.Stderr, "\n📂 Media: No media directory mounted.")
		fmt.Fprintln(os.Stderr, "   To add media, reinstall with --media flag:")
		fmt.Fprintf(os.Stderr, "   homebutler install %s --media /path/to/movies\n", app.Name)
	}
	fmt.Fprintf(os.Stderr, "\n💡 Useful commands:\n")
	fmt.Fprintf(os.Stderr, "  homebutler install status %s\n", app.Name)
	fmt.Fprintf(os.Stderr, "  homebutler docker logs %s\n", app.ContainerName())
	fmt.Fprintf(os.Stderr, "  homebutler install uninstall %s\n", app.Name)

	return nil
}

// notUpSummary is what the CLI says about an app that did not stay up, before
// the error itself.
func notUpSummary(e *install.NotUpError, appDir string, logs []string) string {
	var b strings.Builder
	if e.Err != nil {
		b.WriteString("⚠️  Started, but homebutler could not see whether it stayed up. It was left in place.\n")
	} else {
		b.WriteString("⚠️  Started, but it did not stay up. It was left in place.\n")
	}
	if len(logs) > 0 {
		fmt.Fprintf(&b, "📋 Last log lines of %s:\n", e.Container)
		for _, line := range logs {
			fmt.Fprintf(&b, "   %s\n", line)
		}
	}
	b.WriteString("\n💡 Useful commands:\n")
	fmt.Fprintf(&b, "  homebutler docker logs %s\n", e.Container)
	fmt.Fprintf(&b, "  homebutler install status %s\n", e.App)
	fmt.Fprintf(&b, "  homebutler install uninstall %s\n", e.App)
	fmt.Fprintf(&b, "📁 Config: %s/docker-compose.yml\n", appDir)
	return b.String()
}

// purgeSummary is what the CLI says after a purge. "Completely removed" is
// only printed when every volume the app used is confirmed gone; otherwise the
// first line says what was not, before listing what was.
func purgeSummary(r install.PurgeResult) string {
	var b strings.Builder
	if r.Complete() {
		b.WriteString("✅ Completely removed\n")
	} else {
		b.WriteString("⚠️  Removed, except:\n")
		for _, v := range r.Kept {
			fmt.Fprintf(&b, "   kept volume %s (still exists)\n", v)
		}
		for _, v := range r.Unchecked {
			fmt.Fprintf(&b, "   volume %s (could not check whether it was removed)\n", v)
		}
	}
	for _, v := range r.Removed {
		fmt.Fprintf(&b, "   removed volume %s\n", v)
	}
	return b.String()
}
