package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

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
	var dryRun bool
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
it finishes or undoes the update that was cut off.

Exit status:
  0  updated, or there was nothing newer; with --dry-run, also when there is
  1  another error, such as a wrong flag
  2  refused: not updated, and the app was left as it was
  3  not updated: it was given up before the new version started, and the old
     version runs
  4  rolled back: the new version did not work, and the old one runs on the data
     from before
  5  the app needs you: the old version could not be brought back

To upgrade homebutler itself, run homebutler upgrade.`,
		Example: `  homebutler update vaultwarden --dry-run
  homebutler update vaultwarden
  homebutler update gitea --wait 15m`,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 {
				return errors.New("name one app to update, such as homebutler update vaultwarden. To upgrade homebutler itself, run homebutler upgrade")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if wait < 0 {
				return errors.New("--wait cannot be negative")
			}
			app := args[0]
			opts := update.Options{DryRun: dryRun, Wait: wait}
			done := func(bool) {}
			if !dryRun {
				opts.Step = updateProgress(os.Stderr)
				opts.Begin = func() { done = beginAction("install_update", map[string]any{"app": app}) }
			}
			fmt.Fprintf(os.Stderr, "Checking %s...\n", app)
			result := updateApp(context.Background(), app, opts)
			done(result.Status.Good())
			if jsonOutput {
				if err := output(result, true); err != nil {
					return err
				}
			} else {
				fmt.Print(updateText(result, dryRun))
			}
			return updateVerdict(result)
		},
	}

	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Ask the registry whether there is another image, and pull and change nothing")
	cmd.Flags().DurationVar(&wait, "wait", 0, "How long the new version may take before it answers, such as 15m for a large database to migrate (default: 90s or 4m, by app)")
	return cmd
}

// updateVerdict is how the update ended as an exit status.
func updateVerdict(r update.Result) error {
	switch r.Status {
	case update.Refused:
		return &ExitError{exitRefused, fmt.Errorf("%s was not updated", r.App)}
	case update.NotUpdated:
		return &ExitError{exitNotUpdated, fmt.Errorf("%s was not updated, and runs the version it had", r.App)}
	case update.RolledBack:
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
		if line != "" {
			fmt.Fprintf(w, "%s...\n", line)
		}
		before = s
	}
}
