package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/ledger"
	"github.com/Higangssh/homebutler/internal/update"
	"github.com/spf13/cobra"
)

// The exit statuses of an update. A script reads them, so they are documented,
// and one never comes to mean something else. 1 is every other error, such as a
// flag that does not exist.
const (
	exitRefused        = 2
	exitNotUpdated     = 3
	exitRolledBack     = 4
	exitRollbackFailed = 5
)

// updateApp is update.Run, swapped out by tests.
var updateApp = update.Run

func newUpdateCmd() *cobra.Command {
	var dryRun, undo, retry, check, since bool
	var revert string
	var wait time.Duration

	cmd := &cobra.Command{
		Use:   "update <app>",
		Short: "Update an installed app, and undo it when the new version does not work",
		Long: `Update an app that homebutler install put on this machine.

The new image is pulled while the app runs. Then the app is stopped, its data is
copied beside itself, and the new version is started and watched. When it does
not come up, or stops answering its health check within half a minute, the old
image and the copied data are put back. What the new version wrote until then is
not in the live data afterwards. It is kept, and the output says where.

An app that answers its health check is up. That does not show that everything in
it works.

Ctrl-C undoes the update. If homebutler was killed, run the same command again:
it sees to the update that was cut off, and begins no new one. A new version that
had been started may have been in use since: when it does not work now, nothing is
undone unless you say --undo, which puts the old version and its data back.

After an update that worked, --revert goes back from it. Without the name of the
update it says what would leave the app, and the command that does it. A later
update does not bring that version again, unless you say --retry.

--check is for any Docker Compose project, however it was started. It says which
images are new, which data to copy first and what would be in the way of going
back, and changes nothing. Without a name it looks at every project.

After the update, --check --since-backup compares the project with its newest
backup from before: whether its services still have the volumes and folders they
had, and whether they run. It changes nothing, and its exit status does not say
what it found.

Exit status:
  0  updated, or there was nothing newer; with --dry-run, also when there is;
     with --revert, the old version runs on the data from before
  1  another error, such as a wrong flag
  2  refused: the app was left as it was; with --check, there is no such project
  3  not updated: it was given up before the new version started
  4  rolled back: the old version runs on the data from before
  5  the app needs you: the old version could not be brought back

To upgrade homebutler itself, run homebutler upgrade.`,
		Example: `  homebutler update vaultwarden --dry-run
  homebutler update vaultwarden
  homebutler update gitea --wait 15m
  homebutler update vaultwarden --revert
  homebutler update --check
  homebutler update paperless --check
  homebutler update paperless --check --since-backup`,
		Args: func(cmd *cobra.Command, args []string) error {
			// --revert may stand alone, so the name of an update that comes after
			// it with a space is an argument of its own.
			if len(args) == 2 && revert == update.AskRevert && update.IsUpdateID(args[1]) {
				revert = args[1]
				return nil
			}
			if check && len(args) == 0 {
				return nil
			}
			if len(args) != 1 {
				return errors.New("name one app to update, such as homebutler update vaultwarden. To upgrade homebutler itself, run homebutler upgrade")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if check {
				for _, other := range []string{"dry-run", "undo", "revert", "retry", "wait"} {
					if cmd.Flags().Changed(other) {
						return fmt.Errorf("--check changes nothing and goes with no other flag of update, such as --%s", other)
					}
				}
				if since {
					if len(args) == 0 {
						return errors.New("--since-backup compares one project. Name it, such as homebutler update paperless --check --since-backup")
					}
					return runUpdateSince(args[0])
				}
				return runUpdateCheck(strings.Join(args, ""))
			}
			if since {
				return errors.New("--since-backup goes with --check, and updates nothing: homebutler update <project> --check --since-backup")
			}
			if dryRun && undo {
				return errors.New("--undo changes the app, so it cannot be a --dry-run")
			}
			if revert == "" && cmd.Flags().Changed("revert") {
				return errors.New("--revert= names no update. Leave the = out to see what going back would do")
			}
			if revert != "" && (dryRun || undo || retry || wait != 0) {
				return errors.New("--revert goes with no other flag of update. Without the name of an update it changes nothing")
			}
			if dryRun && retry {
				return errors.New("--retry updates the app, so it cannot be a --dry-run")
			}
			if wait < 0 {
				return errors.New("--wait cannot be negative")
			}
			app := args[0]
			opts := update.Options{DryRun: dryRun, Wait: wait, Undo: undo, Revert: revert, Retry: retry}
			done := func(bool) {}
			if !dryRun {
				opts.Step = updateProgress(os.Stderr)
				opts.Begin = func() {
					if revert != "" {
						done = beginAction(ledger.ToolUpdateRevert, map[string]any{"app": app, "update": revert})
						return
					}
					done = beginAction("install_update", map[string]any{"app": app})
				}
			}
			fmt.Fprintf(os.Stderr, "Checking %s...\n", app)
			result := updateApp(context.Background(), app, opts)
			done(result.Status.Good() || revert != "" && result.Reverted)
			if jsonOutput {
				if err := output(result, true); err != nil {
					return err
				}
			} else {
				fmt.Print(updateText(result, opts))
			}
			return updateVerdict(result, opts)
		},
	}

	cmd.Flags().BoolVar(&check, "check", false, "Say what an update of any Compose project would need to be taken back, and change nothing")
	cmd.Flags().BoolVar(&since, "since-backup", false, "With --check, compare the project with its newest backup from before the update")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Ask the registry whether there is another image, and pull and change nothing")
	cmd.Flags().BoolVar(&undo, "undo", false, "Put the old version and its data back after an update that was cut off")
	cmd.Flags().StringVar(&revert, "revert", "", "Go back from an `update` that worked, by the name that --revert alone tells")
	cmd.Flags().Lookup("revert").NoOptDefVal = update.AskRevert
	cmd.Flags().BoolVar(&retry, "retry", false, "Update to the version you went back from, too")
	cmd.Flags().DurationVar(&wait, "wait", 0, "How long the new version may take before it answers, such as 15m for a large database to migrate (default: 90s or 4m, by app)")
	return cmd
}

// updateVerdict is how the update ended as an exit status.
func updateVerdict(r update.Result, opts update.Options) error {
	switch r.Status {
	case update.Refused:
		if opts.Revert != "" {
			return &ExitError{exitRefused, fmt.Errorf("%s was left as it is", r.App)}
		}
		if r.Recovered != "" {
			return &ExitError{exitRefused, fmt.Errorf("the update of %s is still to be finished or undone", r.App)}
		}
		return &ExitError{exitRefused, fmt.Errorf("%s was not updated", r.App)}
	case update.NotUpdated:
		return &ExitError{exitNotUpdated, fmt.Errorf("%s was not updated", r.App)}
	case update.RolledBack:
		if opts.Revert != "" {
			return nil
		}
		if r.Reverted {
			return &ExitError{exitRolledBack, fmt.Errorf("%s was not updated: this run finished going back to the old version", r.App)}
		}
		return &ExitError{exitRolledBack, fmt.Errorf("%s was not updated: the old version is back, with its data", r.App)}
	case update.RollbackFailed:
		return &ExitError{exitRollbackFailed, fmt.Errorf("%s needs you: its old version could not be brought back", r.App)}
	}
	return nil
}

// updateProgress says what is being done, as it begins. It goes to stderr, so
// that --json has stdout for itself.
func updateProgress(w io.Writer) func(update.State) {
	var before update.State
	return func(s update.State) {
		line := ""
		switch s {
		case update.Prepared:
			line = "Pulling the image. The app runs until that is done"
		case update.Reverting:
			line = "Stopping it"
		case update.Stopping:
			line = "Stopping it"
			if before != update.Prepared {
				line = "Starting the old version again"
			}
		case update.Snapshotting:
			line = "Copying its data"
		case update.Switching:
			line = "Starting the new version"
		case update.Checking:
			line = "Waiting for the new version to answer, then watching it for half a minute"
		case update.RollingBack:
			line = "Putting the old version and its data back"
		}
		if line != "" && s != before {
			fmt.Fprintf(w, "%s...\n", line)
		}
		before = s
	}
}
