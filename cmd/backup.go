package cmd

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Higangssh/homebutler/internal/backup"
	"github.com/Higangssh/homebutler/internal/install"
	"github.com/Higangssh/homebutler/internal/ledger"
	"github.com/spf13/cobra"
)

func newBackupCmd() *cobra.Command {
	var service, project string
	var backupTo string
	var exclude []string
	var noPause bool
	var maxPause time.Duration

	cmd := &cobra.Command{
		Use:   "backup",
		Short: "Backup all Docker service volumes",
		Long: `Backup Docker service volumes to a tar archive, stopped services included.

The containers that write to a project's data are paused while it is copied, so
that its files come from one moment, and resumed right after. What would take
longer than --max-pause is copied while the apps go on writing, and named in a
warning; --no-pause copies everything like that.

Use --project to back up one Compose project. A restore of that archive leaves
every other app alone, unless it shares a volume or a folder with this one. It
goes to projects/<name> in the backup folder, and retention deletes none of it.
Use --service to backup a specific service only.
Use --to to specify a custom backup destination.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := loadConfig(); err != nil {
				return err
			}
			if handled, err := maybeRouteRemote(cmd); handled {
				return err
			}

			if maxPause < 0 {
				return fmt.Errorf("--max-pause %s is less than nothing; 0 means no limit, and --no-pause pauses nothing", maxPause)
			}
			if !cmd.Flags().Changed("max-pause") {
				maxPause = cfg.BackupMaxPause()
			}

			backupDir := backupTo
			if backupDir == "" {
				backupDir = cfg.ResolveBackupDir()
				if project != "" {
					var err error
					if backupDir, err = backup.ProjectFolder(backupDir, project); err != nil {
						return err
					}
				}
			}

			ctx, stop := untilInterrupted()
			defer stop()

			done := beginAction("backup_create", map[string]any{"service": service, "project": project, "to": backupTo, "no_pause": noPause})
			result, err := backup.RunContext(ctx, backupDir, backup.Options{
				Service:   service,
				Project:   project,
				Exclude:   exclude,
				Retention: cfg.ResolveBackupRetention(),
				NoPause:   noPause || !cfg.BackupPauses(),
				MaxPause:  maxPause,
				AppData:   install.DataMounts(),
			})
			done(err == nil)
			// The archive can be there and something after it have failed.
			// Then both are shown.
			if result != nil {
				if err := output(result, jsonOutput); err != nil {
					return err
				}
			}
			return err
		},
	}

	cmd.Flags().StringVar(&service, "service", "", "Backup a specific service only")
	cmd.Flags().StringVar(&project, "project", "", "Back up one Compose project only")
	cmd.Flags().StringVar(&backupTo, "to", "", "Custom backup destination")
	cmd.Flags().StringSliceVar(&exclude, "exclude", nil, "Host path not to archive; repeatable. Covers bind mounts at or under it")

	cmd.Flags().BoolVar(&noPause, "no-pause", false,
		"Copy the data while the apps go on writing to it. A database can then be archived damaged. backup.pause: false in the config does the same")
	cmd.Flags().DurationVar(&maxPause, "max-pause", 0,
		"How long the containers of an app are paused at most, such as 5m, or 0 for as long as the copy takes (default backup.max_pause in the config, or 1m)")

	cmd.AddCommand(newBackupListCmd())
	cmd.AddCommand(newDrillCmd())

	return cmd
}

// untilInterrupted is a context that Ctrl-C, a stopped cron job or service, or
// a terminal that goes away ends, so that they end the backup rather than the
// process and it can take its unfinished files with it. A second Ctrl-C ends
// the process as usual.
func untilInterrupted() (context.Context, context.CancelFunc) {
	signals := []os.Signal{syscall.SIGTERM}
	// Asking for a signal undoes its being ignored, which is how nohup keeps a
	// backup going after logout, and how a shell script keeps Ctrl-C from what
	// it runs in the background.
	for _, s := range []os.Signal{os.Interrupt, syscall.SIGHUP} {
		if !signal.Ignored(s) {
			signals = append(signals, s)
		}
	}
	// A closing terminal says so more than once, the shell first and then the
	// system. The second must not end the process while it is clearing up, so
	// something still listens for it after the context has stopped to.
	again := make(chan os.Signal, 1)
	if !signal.Ignored(syscall.SIGHUP) {
		signal.Notify(again, syscall.SIGHUP)
	}
	ctx, stop := signal.NotifyContext(context.Background(), signals...)
	context.AfterFunc(ctx, stop)
	return ctx, func() {
		stop()
		signal.Stop(again)
	}
}

func newBackupListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Args:  cobra.NoArgs,
		Short: "List existing backups",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := loadConfig(); err != nil {
				return err
			}
			if handled, err := maybeRouteRemote(cmd); handled {
				return err
			}

			backupDir := cfg.ResolveBackupDir()
			entries, err := backup.List(backupDir)
			if err != nil {
				return err
			}
			if err := output(entries, jsonOutput); err != nil || jsonOutput {
				return err
			}
			// They are left out on purpose, and whoever has just made one looks
			// for it here.
			if folder, n := backup.ProjectBackups(backupDir); n > 0 {
				fmt.Printf("\nNot listed here: %s made with --project, in %s\n", count(n, "backup"), folder)
			}
			return nil
		},
	}
}

// drillVerdict is the drill's answer as an exit status. A drill exists to say
// whether a backup comes back, so a failure has to leave through the exit code
// too — a cron job or a CI step is where this is most likely to run and least
// likely to be read.
func drillVerdict(app string, result *backup.DrillResult) error {
	if result.Passed {
		return nil
	}
	return fmt.Errorf("%s did not come back from the backup", app)
}

func drillAllVerdict(report *backup.DrillReport) error {
	if report.Failed == 0 {
		return nil
	}
	return fmt.Errorf("%d of %d apps did not come back from the backup", report.Failed, report.Total)
}

func newDrillCmd() *cobra.Command {
	var archive string
	var all bool

	cmd := &cobra.Command{
		Use:   "drill [service]",
		Short: "Verify that a backup can actually boot and respond",
		Long: `Run a backup drill in an isolated Docker environment.

By default, homebutler picks the latest backup archive from the configured backup directory.
Use --archive to drill a specific archive, or --all to verify every supported app in the archive.`,
		Args: func(cmd *cobra.Command, args []string) error {
			if all {
				if len(args) != 0 {
					return fmt.Errorf("backup drill --all does not take a service name")
				}
				return nil
			}
			if len(args) != 1 {
				return fmt.Errorf("accepts 1 arg(s), received %d", len(args))
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := loadConfig(); err != nil {
				return err
			}
			if handled, err := maybeRouteRemote(cmd); handled {
				return err
			}

			opts := backup.DrillOptions{
				BackupDir: cfg.ResolveBackupDir(),
				Archive:   archive,
			}

			// A drill that fails is the answer the command exists to give, so
			// it leaves through the exit code as well as the page. Reporting
			// "this backup does not come back" with a successful exit hides it
			// from the cron job and the CI step, which is where a drill is
			// most likely to be run and least likely to be read.
			if all {
				done := beginAction("backup_drill", map[string]any{"all": true, "archive": archive})
				report, err := backup.RunDrillAll(opts)
				done(err == nil && report.Failed == 0)
				if err != nil {
					return shown(err)
				}
				if err := output(report, jsonOutput); err != nil {
					return err
				}
				return drillAllVerdict(report)
			}

			if err := backup.CheckDrillable(args[0]); err != nil {
				return err
			}
			done := beginAction("backup_drill", map[string]any{"app": args[0], "archive": archive})
			result, err := backup.RunDrill(args[0], opts)
			done(err == nil && result.Passed)
			if err != nil {
				return shown(err)
			}
			if err := output(result, jsonOutput); err != nil {
				return err
			}
			return drillVerdict(args[0], result)
		},
	}

	cmd.Flags().StringVar(&archive, "archive", "", "Specific backup archive to verify")
	cmd.Flags().BoolVar(&all, "all", false, "Verify all supported apps in the backup archive")

	return cmd
}

func newRestoreCmd() *cobra.Command {
	var service string
	var allowBind []string
	var noKeep bool

	cmd := &cobra.Command{
		Use:   "restore <archive>",
		Short: "Restore volumes from a backup archive",
		Long: `Restore Docker service volumes from a previously created backup archive.

Each volume or folder is replaced by what the archive holds. Containers that
use one are stopped for the swap and started again, and the data that was there
is kept; the output says where. --no-keep deletes it instead.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := loadConfig(); err != nil {
				return err
			}
			if handled, err := maybeRouteRemote(cmd); handled {
				return err
			}

			action := ledger.Begin(ledger.CLIOrigin(), "backup_restore", map[string]any{"archive": args[0], "service": service})
			result, err := backup.Restore(args[0], backup.RestoreOptions{
				Service:   service,
				AllowBind: allowBind,
				AppData:   install.DataMounts(),
				NoKeep:    noKeep,
			})
			// A restore that wrote nothing exits non-zero, and what it recorded
			// is the same answer.
			action.EndAs(err == nil && !result.NothingRestored(), result.Partial())
			// The data can be back and something after it have failed. Then
			// both are shown: where the old data is, and what to do.
			if result != nil {
				if err := output(result, jsonOutput); err != nil {
					return err
				}
			}
			if err != nil {
				return shown(err)
			}
			return restoreVerdict(result)
		},
	}

	cmd.Flags().StringVar(&service, "service", "", "Restore a specific service only")
	cmd.Flags().BoolVar(&noKeep, "no-keep", false,
		"Delete the data that was there once the restore is done, instead of keeping it")
	cmd.Flags().StringSliceVar(&allowBind, "allow-bind", nil,
		"Host path a bind mount may be restored to. Repeatable. Bind targets come from the archive, so they are refused unless named here or the data folder of an app homebutler installed")

	return cmd
}

// restoreVerdict makes a restore that was refused everything it was asked for
// a failure. The reasons are in the output; a script only sees the exit code,
// and it used to read a restore that wrote nothing as done.
func restoreVerdict(result *backup.RestoreResult) error {
	if result.NothingRestored() {
		return fmt.Errorf("nothing was restored: every mount was refused")
	}
	return nil
}
