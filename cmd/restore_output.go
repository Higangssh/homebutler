package cmd

import (
	"fmt"
	"strings"

	"github.com/Higangssh/homebutler/internal/backup"
)

// printRestore says first how much came back. It used to open with "Restore
// complete" whatever had happened, over a list of everything it had refused.
func printRestore(v *backup.RestoreResult) {
	switch {
	case v.NothingRestored():
		fmt.Printf("Nothing was restored from: %s\n", v.Archive)
	case v.Status == backup.RestoreNone:
		fmt.Printf("Nothing to restore: the archive holds no data for this: %s\n", v.Archive)
	case v.Status == backup.RestorePartial:
		fmt.Printf("Partly restored from: %s\n", v.Archive)
	default:
		fmt.Printf("Restore complete from: %s\n", v.Archive)
	}
	fmt.Printf("  Services: %s\n", strings.Join(v.Services, ", "))
	fmt.Printf("  Volumes:  %d\n", len(v.Restored))
	if len(v.Stopped) > 0 {
		fmt.Printf("  Stopped for the swap: %s\n", strings.Join(v.Stopped, ", "))
	}
	if len(v.Started) > 0 {
		fmt.Printf("  Started again:        %s\n", strings.Join(v.Started, ", "))
	}

	if len(v.Refused) > 0 {
		fmt.Printf("\n⚠️  Refused %d mount(s) the archive asked for:\n", len(v.Refused))
		for _, r := range v.Refused {
			fmt.Printf("  %s (%s, service %s)\n    → %s\n", r.Target, r.Type, r.Service, r.Reason)
		}
	}
	for _, w := range v.Warnings {
		fmt.Printf("\n⚠️  %s\n", w)
	}
	printKept(v.Kept, false, "The data that was replaced is kept. When the app works, delete it with:")
	printKept(v.Kept, true, "Kept by earlier restores of the same data, and still there:")
}

func printKept(kept []backup.KeptData, earlier bool, title string) {
	for _, k := range kept {
		if k.Earlier != earlier {
			continue
		}
		if title != "" {
			fmt.Printf("\n  %s\n", title)
			title = ""
		}
		fmt.Printf("    %s\n", k.RemoveCommand())
	}
}
