package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/Higangssh/homebutler/internal/update"
)

// lookBack is update.LookBack, swapped out by tests.
var lookBack = update.LookBack

func runUpdateSince(name string) error {
	if err := loadConfig(); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "Comparing %s with its backup...\n", name)
	found, err := lookBack(context.Background(), name, cfg.ResolveBackupDir())
	if errors.Is(err, update.ErrNoProject) {
		return &ExitError{exitRefused, fmt.Errorf("%w. homebutler update --check without a name lists the projects there are", err)}
	}
	if err != nil {
		return err
	}
	if jsonOutput {
		return output(update.Outlooks{Projects: []update.Outlook{}, SinceBackup: found}, true)
	}
	fmt.Print(sinceText(*found, time.Now()))
	return nil
}

const openTheApp = "Open the app and look for something you added lately."

// sinceText has no green mark, whatever was found: an app that lost what is in
// its data looks the same from here as one that did not.
func sinceText(s update.SinceBackup, now time.Time) string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }

	looks := 0
	for _, f := range s.Findings {
		if f.Look {
			looks++
		}
	}
	at, _ := time.Parse(time.RFC3339, s.BackupAt)
	from := fmt.Sprintf("the backup of %s (%s)", at.Local().Format("2006-01-02 15:04"), roughlyAgo(now.Sub(at)))
	compared := s.Archive != ""
	switch {
	case looks > 0 && compared:
		line("⚠️  %s: %s to look at, compared with %s.", s.Project, things(looks), from)
	case looks > 0:
		line("⚠️  %s: %s to look at. There was no backup from before to compare with.", s.Project, things(looks))
	}
	if looks > 0 && compared && s.Why == "" && !slices.ContainsFunc(s.Services, func(v update.SinceService) bool { return v.Change != update.KeptImage }) {
		line("No image changed since that backup, so it does not show the app before an update.")
	}
	switch s.Result {
	case update.NothingFound:
		line("%s: nothing was found, compared with %s.", s.Project, from)
		line("That is no proof that the update went well. %s", openTheApp)
	case update.TooEarly:
		line("❔ %s: too early to tell, compared with %s.", s.Project, from)
	case update.SameImages:
		line("❔ %s: new containers with the same images as at %s. Nothing was found, and this is no comparison across an update.", s.Project, from)
	case update.NotReplaced:
		line("❔ %s: nothing was replaced since %s. Either there was no update, or that backup was made after it.", s.Project, from)
	case update.NoBackup:
		line("❔ %s: no backup from before was found, so there is nothing to compare with.", s.Project)
	case update.NotReadable:
		line("❔ %s: its backup could not be read, so there is nothing to compare with.", s.Project)
	}
	if s.Why != "" {
		line("Why: %s.", s.Why)
	}
	if compared && now.Sub(at) > 24*time.Hour {
		line("Everything since then counts, and not only the last update.")
	}

	for _, look := range []bool{true, false} {
		title := map[bool]string{true: "\nLook at this", false: "\nGood to know"}[look]
		for _, f := range s.Findings {
			if f.Look != look {
				continue
			}
			if title != "" {
				line("%s", title)
				title = ""
			}
			line("  • %s", f.Text)
			if f.Next != "" {
				line("    Next: %s", f.Next)
			}
		}
	}

	line("\nImages")
	for _, v := range s.Services {
		line("  %s  %s", v.Name, v.Image)
		says := map[update.ImageChange]string{
			update.ChangedImage: "another image than at the backup",
			update.KeptImage:    "the same image as at the backup",
			update.GoneService:  "has no container now",
			update.NotInBackup:  "is not in the backup",
		}[v.Change]
		if v.RunsSince != "" {
			since, _ := time.Parse(time.RFC3339, v.RunsSince)
			runs := "runs since " + since.Local().Format("2006-01-02 15:04")
			if v.Health != "" {
				runs += ", health check: " + v.Health
			} else {
				runs += ", no health check"
			}
			if says != "" {
				says += "; "
			}
			says += runs
		}
		if v.RunsSince == "" && v.Container != "" {
			if says != "" {
				says += "; "
			}
			says += "does not run"
		}
		if says != "" {
			line("    %s", says)
		}
	}
	if len(s.Mounted) > 0 {
		line("\nStill mounted where it was. Whether the new version reads it is not known")
		for _, m := range s.Mounted {
			line("  %s", m)
		}
	}

	line("")
	switch {
	case !compared:
		line("Which version ran before, and whether data was left behind, is not known. %s", openTheApp)
		line("If something is missing, run no docker volume prune and no docker system prune: the old data may be in a volume that nothing uses.")
		line("A backup made now cannot tell about this update. It is for the next one, which begins with:\n  homebutler update %s --check", s.Project)
	case s.Result == update.NotReplaced || s.Why != "":
	default:
		if slices.ContainsFunc(s.Findings, func(f update.SinceFinding) bool { return f.Kind == update.SinceBack }) {
			line("If this is another try of that version, keep these in case you go back. If you went back already, they are what you left. What was written since the backup is lost with it:")
		} else {
			line("Keep these in case you go back. What was written since the backup is lost then:")
		}
		told := map[string]bool{}
		for _, v := range s.Services {
			if told[v.Name] || v.Change == update.NotInBackup || v.Change == update.KeptImage {
				continue
			}
			told[v.Name] = true
			old := v.OldImage
			if old == "" {
				old = "(no name is known for it)"
			} else if strings.HasPrefix(old, "sha256:") {
				old += "\n    That one is only on this machine. Give it a name with docker tag before anything prunes it"
			}
			line("  %s ran  %s", v.Name, old)
		}
		line("  backup  %s", strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return '?'
			}
			return r
		}, s.Archive))
		for _, lacks := range s.ArchiveLacks {
			line("    %s", lacks)
		}
		if s.ArchiveShared {
			line("    It holds other apps too. A restore of all of it takes them back as well.")
		}
		if s.Installed {
			line("homebutler installed this one. To see how to go back: homebutler update %s --revert", s.Project)
		} else {
			line("How to go back: https://docs.homebutler.dev/apps/compose-updates#go-back")
		}
	}
	line("Nothing was changed. Not looked for: what is in the data. Some trouble shows only later, so look again tomorrow.")
	return b.String()
}

func things(n int) string {
	if n == 1 {
		return "1 thing"
	}
	return fmt.Sprintf("%d things", n)
}

func roughlyAgo(d time.Duration) string {
	for _, u := range []struct {
		of   time.Duration
		name string
	}{{24 * time.Hour, "day"}, {time.Hour, "hour"}, {time.Minute, "minute"}} {
		if n := int(d / u.of); n == 1 {
			return "1 " + u.name + " ago"
		} else if n > 1 {
			return fmt.Sprintf("%d %ss ago", n, u.name)
		}
	}
	return "just now"
}
