package cmd

import (
	"fmt"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/backup"
	"github.com/Higangssh/homebutler/internal/update"
)

// updateText is the result for a person. It begins with the state the app is in.
func updateText(r update.Result, opts update.Options) string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }

	if r.Recovered != "" {
		line("%s\n", r.Recovered)
	}
	switch r.Status {
	case update.Available:
		line("The registry has another image for %s.", r.App)
	case update.Unchanged:
		line("✅ %s already runs the image its registry has.", r.App)
	case update.Updated:
		if r.Recovered != "" {
			line("✅ %s %s.", r.App, map[bool]string{true: "runs the new version", false: "works"}[r.Running == update.New])
			break
		}
		line("✅ %s was updated.", r.App)
	case update.Refused:
		if r.Recovered != "" {
			line("⚠️  %s needs you: that update is still to be finished or undone.%s", r.App, map[update.Version]string{update.None: " It is down."}[r.Running])
			break
		}
		if opts.Revert != "" {
			line("Nothing of %s was changed.", r.App)
			break
		}
		line("%s was not updated, and nothing was changed.", r.App)
	case update.NotUpdated:
		line("⚠️  %s was not updated. %s", r.App, map[update.Version]string{
			update.None: "It is down.",
			update.Old:  "The version it had runs, on its own data.",
			update.New:  "The new version runs.",
			update.Else: "homebutler could not see which version runs.",
		}[r.Running])
	case update.RolledBack:
		if r.Reverted {
			line("✅ %s went back to the version before the update, on the data from then.", r.App)
			break
		}
		line("⚠️  %s was not updated. The old version runs again, on the data from before.", r.App)
	case update.RollbackFailed:
		line("❌ %s needs you. %s", r.App, map[update.Version]string{
			update.None: "It is down.",
			update.Old:  "The old version is started and does not work.",
			update.New:  "The new version is still started.",
			update.Else: "homebutler could not see which version runs.",
		}[r.Running])
	}
	if r.Reason != "" && !r.Reverted {
		line("  Why:  %s", r.Reason)
	}
	if r.Next != "" {
		line("  Next: %s", r.Next)
	}

	if len(r.Services) > 0 {
		line("")
	}
	had := "had "
	if r.Running == update.Old {
		had = "runs"
	}
	for _, s := range r.Services {
		line("  %s: %s", s.Service, s.Image)
		before, after := versionText(s.BeforeVersion, s.Before), versionText(s.AfterVersion, s.After)
		switch {
		case s.After == "":
			line("    %s %s", had, before)
		case s.Before == s.After:
			line("    %s, no change", before)
		case r.Status == update.Updated:
			line("    was %s", before)
			line("    now %s", after)
		default:
			line("    %s %s", had, before)
			line("    new  %s", after)
		}
	}

	switch r.Status {
	case update.Available:
		line("\n  Nothing was pulled or changed. To update: homebutler update %s", r.App)
		line("  The app is down while its data is copied, and goes back to this version if the new one does not work.")
	case update.Updated:
		line("")
		if r.DownSeconds > 0 {
			line("  It was down for %s.", seconds(r.DownSeconds))
		}
		line("  It answers its health check. That does not show that everything in it works, so have a look.")
		if r.Snapshot != "" {
			line("  Its data from before the update is in %s", r.Snapshot)
			line("  That takes %s and stays, like the old image, until the next update.", backup.FormatSize(r.SnapshotBytes))
			line("  To go back to both, run homebutler update %s --revert. It says first what that would do.", r.App)
		}
	case update.NotUpdated, update.RolledBack:
		if r.DownSeconds > 0 {
			line("\n  It was away for %s, and answers its health check again.", seconds(r.DownSeconds))
		} else if r.Status == update.NotUpdated && r.Recovered == "" && r.Running == update.Old {
			line("\n  It was not stopped.")
		}
	}
	if r.Kept != "" {
		from, to := clock(r.SnapshotAt), clock(r.FailedAt)
		line("\n  What was written from %s to %s is not in the live data. It is kept, and nothing deletes it but a purge:", from, to)
		line("    %s", r.Kept)
	}
	if len(r.EarlierKept) > 0 {
		line("\n  Kept from updates that were undone before, and yours to delete:")
		for _, k := range r.EarlierKept {
			line("    %s", k)
		}
	}
	for _, w := range r.Warnings {
		line("\n⚠️  %s", w)
	}
	if opts.DryRun && r.Status == update.Refused {
		line("\n  This was a dry run.")
	}
	return b.String()
}

// versionText is a version as the image calls itself, when it does, and the
// digest, which is what tells two images apart.
func versionText(version, digest string) string {
	if algo, hex, ok := strings.Cut(digest, ":"); ok && len(hex) > 12 {
		digest = algo + ":" + hex[:12]
	}
	switch {
	case digest == "":
		return "an image whose digest is not known"
	case version == "":
		return digest
	}
	return version + " (" + digest + ")"
}

func seconds(n int) string { return (time.Duration(n) * time.Second).String() }

func clock(t time.Time) string { return t.Local().Format(time.DateTime) }
