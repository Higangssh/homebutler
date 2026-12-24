package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/Higangssh/homebutler/internal/update"
	"github.com/Higangssh/homebutler/internal/util"
)

// lookAhead is update.LookAhead, swapped out by tests.
var lookAhead = update.LookAhead

func runUpdateCheck(name string) error {
	if name == "" {
		fmt.Fprintln(os.Stderr, "Looking at every Compose project...")
	} else {
		fmt.Fprintf(os.Stderr, "Looking at %s...\n", name)
	}
	found, err := lookAhead(context.Background(), name)
	if errors.Is(err, update.ErrNoProject) {
		return &ExitError{exitRefused, fmt.Errorf("%w. homebutler update --check without a name lists the projects there are", err)}
	}
	if err != nil {
		return err
	}
	if jsonOutput {
		return output(update.Outlooks{Projects: found}, true)
	}
	if name == "" {
		fmt.Print(outlooksText(found))
		return nil
	}
	fmt.Print(outlookText(found[0]))
	return nil
}

// outlooksText is a line for each project, those with a gap first.
func outlooksText(all []update.Outlook) string {
	if len(all) == 0 {
		return "No Compose project has a container here.\n"
	}
	var b strings.Builder
	for _, want := range []update.WayBack{update.Gaps, update.NotKnown, update.WithBackup} {
		for _, o := range all {
			if o.WayBack != want {
				continue
			}
			fmt.Fprintf(&b, "%s %s: %s\n", outlookMark(o), o.Project, outlookVerdict(o))
			for _, f := range o.Findings {
				if f.Gap {
					fmt.Fprintf(&b, "     %s\n", f.Text)
				} else if want == update.NotKnown && f.Kind == update.FindNotLooked {
					// What the ❔ is about. Often it is only too early to tell.
					fmt.Fprintf(&b, "     %s\n", strings.TrimSuffix(f.Text+". "+f.Next, ". "))
				}
			}
		}
	}
	b.WriteString("\nNothing was changed, and no registry was asked. For one of them, with its data and the way back:\n  homebutler update <project> --check\n")
	return b.String()
}

func outlookMark(o update.Outlook) string {
	return map[update.WayBack]string{update.WithBackup: "✅", update.Gaps: "⚠️ ", update.NotKnown: "❔"}[o.WayBack]
}

func outlookVerdict(o update.Outlook) string {
	switch o.WayBack {
	case update.Gaps:
		return "something is in the way of taking an update back"
	case update.NotKnown:
		return "not everything is known yet, so whether an update could be taken back is open"
	}
	if o.Installed {
		return "homebutler update can update it and take that back"
	}
	return "the next update can be taken back, if you make a backup first"
}

func outlookText(o update.Outlook) string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	line("%s %s: %s.", outlookMark(o), o.Project, outlookVerdict(o))

	line("\nImages")
	another, unknown := false, false
	for _, s := range o.Services {
		says := map[update.NewImage]string{
			update.AnotherImage: "the registry has another image",
			update.SameImage:    "the registry has the same image",
			update.PinnedImage:  "pinned by digest, so a pull brings nothing",
			update.LocalImage:   "not from a registry under that name, so there is nothing to pull",
		}[s.NewImage]
		if says == "" {
			says = "not known: " + s.Why
		}
		another = another || s.NewImage == update.AnotherImage
		unknown = unknown || s.NewImage == update.ImageNotKnown
		line("  %s  %s", s.Name, s.Image)
		line("    %s", says)
		if s.OldImage != "" && s.NewImage != update.PinnedImage {
			line("    runs now: %s", s.OldImage)
		}
	}
	if len(o.Data) > 0 {
		line("\nData it writes, to copy before the update")
		for _, d := range o.Data {
			line("  %s %s  (%s)", map[string]string{"volume": "volume", "bind": "folder"}[d.Type], d.Source, strings.Join(d.Services, ", "))
		}
	}
	for _, gap := range []bool{true, false} {
		title := map[bool]string{true: "\nIn the way of going back", false: "\nGood to know"}[gap]
		for _, f := range o.Findings {
			if f.Gap != gap {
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

	line("")
	switch {
	case o.Installed:
		line("homebutler installed this one: homebutler update %s copies the data and goes back by itself when the new version does not work.", util.ShellQuote(o.Project))
	case o.WayBack == update.Gaps:
		line("See to what is in the way, then run this again.")
	default:
		switch {
		case !another && !unknown:
			// Only the tags in use were asked about. Somebody whose tag names a
			// version still has an update ahead, and needs the backup for it.
			line("A pull brings nothing: each image name in use still means the image that runs. Whether there is a newer version under another tag was not looked for.")
		case !another:
			line("Whether there is a newer image is not known.")
		}
		line("Before the update, keep the lines above that say what runs now, and make a backup of this project alone:")
		line("  homebutler backup --project %s", o.Project)
		if o.Compose != "" {
			line("This project needs more than plain docker compose:\n  %s", o.Compose)
		}
		line("After the update, compare the app with that backup:\n  homebutler update %s --check --since-backup", o.Project)
		line("How to update and how to go back: https://docs.homebutler.dev/apps/compose-updates")
	}
	line("Nothing was changed. Not looked for: plain files outside a volume, and data in a database or a service of another project or machine.")
	return b.String()
}
