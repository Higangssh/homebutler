package cmd

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/Higangssh/homebutler/internal/backup"
	"github.com/Higangssh/homebutler/internal/ledger"
	"github.com/Higangssh/homebutler/internal/util"
)

// printRestore says first how much came back. It used to open with "Restore
// complete" whatever had happened, over a list of everything it had refused.
//
// Names and paths are the archive's, and are printed as one line of text each.
func printRestore(v *backup.RestoreResult) {
	line := func(format string, args ...any) { fmt.Println(util.OneLine(fmt.Sprintf(format, args...))) }
	switch {
	case v.NothingRestored():
		line("Nothing was restored from: %s", v.Archive)
	case v.Status == backup.RestoreNone:
		line("Nothing to restore: the archive holds no data for this: %s", v.Archive)
	case v.Status == backup.RestorePartial:
		line("Partly restored from: %s", v.Archive)
	default:
		line("Restore complete from: %s", v.Archive)
	}
	line("  Services: %s", strings.Join(v.Services, ", "))
	line("  Volumes:  %d", len(v.Restored))
	if len(v.Refused) > 0 {
		line("  Refused:  %d, see the end", len(v.Refused))
	}
	if len(v.Stopped) > 0 {
		line("  Stopped for the swap: %s", strings.Join(v.Stopped, ", "))
	}
	if len(v.Started) > 0 {
		line("  Started again:        %s", strings.Join(v.Started, ", "))
	}

	for _, w := range v.Warnings {
		fmt.Println()
		line("⚠️  %s", w)
	}
	printKept(v.Kept, false, "The data that was replaced is kept. When the app works, delete it with:")
	printKept(v.Kept, true, "Kept by earlier restores of the same data, and still there:")
	printRefused(v)
}

// printRefused comes last, and what finishes the restore last of all: on the day
// somebody needs it, the end of the output is what they see.
func printRefused(v *backup.RestoreResult) {
	line := func(format string, args ...any) { fmt.Println(util.OneLine(fmt.Sprintf(format, args...))) }
	var left, no []backup.RefusedMount
	for _, r := range v.Refused {
		if r.NeedsAllowBind {
			left = append(left, r)
		} else {
			no = append(no, r)
		}
	}
	if len(no) > 0 {
		beside := ""
		if v.FinishCommand != "" {
			beside = ". The command below leaves them out"
		}
		fmt.Println()
		line("⚠️  Refused %d mount(s) the archive asked for%s:", len(no), beside)
		for _, r := range no {
			line("  %s (%s, service %s)", r.Target, r.Type, r.Service)
			line("    → %s", r.Reason)
		}
	}
	if len(left) == 0 {
		return
	}
	fmt.Println()
	line("⚠️  NOT RESTORED: %s. Nothing there was changed.", foldersAndFiles(left))
	for _, r := range left {
		line("    %s (service %s)", r.Target, r.Service)
		if r.LeadsTo != "" {
			line("      → a link leads to %s", r.LeadsTo)
		}
	}
	fmt.Println()
	line("  A restore writes to a folder of this machine only when you allow it, because the archive chose the path.")
	if v.FinishCommand == "" {
		line("  If these are your apps' folders, restore again with --allow-bind for each of them.")
		return
	}
	where := ""
	if ledger.CLIOrigin().Remote {
		if host, err := os.Hostname(); err == nil {
			where = " on " + host
		}
	}
	finish := "  If these are your apps' folders, finish the restore with this one command" + where
	if len(v.Restored) > 0 {
		line("%s. Run it before the apps", finish)
		line("  are used, because it also restores again what came back just now:")
	} else {
		line("%s:", finish)
	}
	fmt.Println()
	line("    %s", v.FinishCommand)
}

func foldersAndFiles(mounts []backup.RefusedMount) string {
	seen := map[string]bool{}
	folders, files := 0, 0
	for _, m := range mounts {
		switch {
		case seen[m.Target]: // two services can share one
		case m.Type == "bind":
			folders++
		default:
			files++
		}
		seen[m.Target] = true
	}
	var parts []string
	if folders > 0 {
		parts = append(parts, count(folders, "folder"))
	}
	if files > 0 {
		parts = append(parts, count(files, "file"))
	}
	return strings.Join(parts, " and ")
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
		fmt.Printf("    %s\n", util.OneLine(k.RemoveCommand()))
	}
}

// archiveError is an error of a restore or a drill, which can quote a name from
// the archive.
type archiveError struct{ err error }

func (e *archiveError) Error() string {
	return util.Lines(util.FormatError(e.err, verboseOutput))
}

// Is and not Unwrap: whoever finds the hint in it would print that as it is.
func (e *archiveError) Is(target error) bool { return errors.Is(e.err, target) }

// shown makes such an error fit for a terminal. Most need nothing done.
func shown(err error) error {
	if err == nil || util.Lines(err.Error()) == err.Error() {
		return err
	}
	return &archiveError{err}
}
