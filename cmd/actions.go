package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/Higangssh/homebutler/internal/ledger"
	"github.com/spf13/cobra"
)

// recordedCommands are the commands that take --server and leave a record in
// the action ledger. The server that runs one records it, so these carry who
// asked; a read is sent as it always was.
var recordedCommands = map[string]bool{
	"docker restart": true,
	"docker stop":    true,
	"wake":           true,
	"backup":         true,
	"backup drill":   true,
	"restore":        true,
}

// beginAction records an action asked for on the command line. It is called
// right before what changes something, so a command refused for a missing
// --confirm or a wrong argument leaves no record.
func beginAction(tool string, args map[string]any) func(ok bool) {
	return ledger.Begin(ledger.CLIOrigin(), tool, args).End
}

func newActionsCmd() *cobra.Command {
	var limit int

	cmd := &cobra.Command{
		Use:   "actions",
		Args:  cobra.NoArgs,
		Short: "List what homebutler did, and what asked for it",
		Long: `List the actions homebutler performed on this machine, newest first: when, what,
on which target, how it ended, and whether it was asked for over MCP, in the
chat, in the dashboard, on the command line or by an alert rule.

The name of an MCP client is what that client called itself; nothing verifies
it. "unfinished" is an action with no end recorded: it is still running, or its
process was killed.

A change that is not listed was not made through homebutler. That does not say
who made it: an agent with a shell can run docker itself.

Saving a report snapshot is not listed. The record is in
~/.homebutler/actions/, for the user homebutler runs as.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := loadConfig(); err != nil {
				return err
			}
			if handled, err := maybeRouteRemote(cmd); handled {
				return err
			}
			h, err := ledger.Read(limit)
			if err != nil {
				return err
			}
			if jsonOutput {
				return output(h, true)
			}
			return printActions(os.Stdout, h)
		},
	}

	cmd.Flags().IntVar(&limit, "limit", ledger.DefaultLimit, "Show only the most recent N actions (0 = all)")
	return cmd
}

func printActions(w io.Writer, h ledger.History) error {
	if len(h.Actions) == 0 {
		fmt.Fprintln(w, "No actions recorded.")
	} else {
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "TIME\tACTION\tTARGET\tRESULT\tVIA")
		for _, a := range h.Actions {
			target := a.Target
			if target == "" {
				target = "-"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n",
				a.StartedAt.Local().Format("2006-01-02 15:04:05"), a.Tool, target, a.Result, a.Who())
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		if h.Total > len(h.Actions) {
			fmt.Fprintf(w, "\n%d of %d shown; --limit 0 shows all.\n", len(h.Actions), h.Total)
		}
	}
	if h.UnreadableLines > 0 {
		fmt.Fprintf(w, "\n⚠️  %s in the ledger could not be read, so an action may be missing here.\n", count(h.UnreadableLines, "line"))
	}
	return nil
}

func summarizeActions(data []byte) (string, error) {
	var h struct {
		Actions []ledger.Record `json:"actions"`
		Total   *int            `json:"total"`
	}
	if err := json.Unmarshal(data, &h); err != nil {
		return "", err
	}
	if h.Total == nil {
		return "", errNoFields
	}
	if len(h.Actions) == 0 {
		return "no actions recorded", nil
	}
	last := h.Actions[0]
	what := strings.TrimSpace(last.Tool + " " + last.Target)
	return fmt.Sprintf("%s | last %s, %s, via %s at %s", count(*h.Total, "action"), what, last.Result, last.Who(),
		last.StartedAt.Local().Format("2006-01-02 15:04:05")), nil
}
