package chat

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/Higangssh/homebutler/internal/util"
)

// Messages go out with no parse_mode. Tool output is full of names somebody
// else chose — a container called <b>, a log line with an underscore — and
// under HTML or MarkdownV2 each of those is either markup or a 400 from
// Telegram for an entity that does not close. Plain text has nothing to
// escape, so there is nothing to get wrong.

// telegramMaxText is the Bot API's limit on a message's text. Telegram counts
// it in UTF-16 code units, so an emoji outside the basic plane is two.
const telegramMaxText = 4096

const truncatedNote = "\n… (cut to fit Telegram's message limit)"

// fitMessage cuts text to what one Telegram message holds, on a character
// boundary, and says it was cut.
func fitMessage(text string) string {
	if utf16Len(text) <= telegramMaxText {
		return text
	}
	room := telegramMaxText - utf16Len(truncatedNote)
	var b strings.Builder
	used := 0
	for _, r := range text {
		n := utf16.RuneLen(r)
		if n < 0 {
			n = 1
		}
		if used+n > room {
			break
		}
		used += n
		b.WriteRune(r)
	}
	return b.String() + truncatedNote
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if l := utf16.RuneLen(r); l > 0 {
			n += l
		} else {
			n++
		}
	}
	return n
}

// clip shortens s to max runes with an ellipsis, for the audit log and the
// one-line results in an edited proposal.
func clip(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max-1]) + "…"
}

// decode reads a tool's result into a view of the fields a renderer needs.
// It goes through JSON rather than a type assertion because the demo server
// answers with maps where the real one answers with structs, and a renderer
// should read both the same way a client does.
func decode(result any, into any) error {
	b, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, into)
}

// jsonText is a result as the MCP server would send it, indented for a
// phone: the fallback for any tool without a renderer of its own.
func jsonText(result any) string {
	b, err := json.MarshalIndent(util.EmptyLists(result), "", "  ")
	if err != nil {
		return fmt.Sprintf("(cannot show the result: %v)", err)
	}
	return string(b)
}

type statusView struct {
	Hostname string `json:"hostname"`
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	Uptime   string `json:"uptime"`
	CPU      struct {
		Usage float64 `json:"usage_percent"`
		Cores int     `json:"cores"`
	} `json:"cpu"`
	Memory struct {
		Used    float64 `json:"used_gb"`
		Total   float64 `json:"total_gb"`
		Percent float64 `json:"usage_percent"`
	} `json:"memory"`
	Disks []struct {
		Mount   string  `json:"mount"`
		Used    float64 `json:"used_gb"`
		Total   float64 `json:"total_gb"`
		Percent float64 `json:"usage_percent"`
	} `json:"disks"`
}

func renderStatus(result any) string {
	var s statusView
	if err := decode(result, &s); err != nil {
		return jsonText(result)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s (%s/%s)\n", s.Hostname, s.OS, s.Arch)
	fmt.Fprintf(&b, "Uptime: %s\n", s.Uptime)
	fmt.Fprintf(&b, "CPU: %.1f%% of %d cores\n", s.CPU.Usage, s.CPU.Cores)
	fmt.Fprintf(&b, "Memory: %.1f / %.1f GB (%.0f%%)\n", s.Memory.Used, s.Memory.Total, s.Memory.Percent)
	for _, d := range s.Disks {
		fmt.Fprintf(&b, "Disk %s: %.0f / %.0f GB (%.0f%%)\n", d.Mount, d.Used, d.Total, d.Percent)
	}
	return strings.TrimRight(b.String(), "\n")
}

type reportView struct {
	ServerName     string   `json:"server_name"`
	Timestamp      string   `json:"timestamp"`
	ComparedTo     string   `json:"compared_to"`
	IsBaseline     bool     `json:"is_baseline"`
	Status         []string `json:"status"`
	NeedsAttention []struct {
		Text string `json:"text"`
	} `json:"needs_attention"`
	NotableChanges []struct {
		Text string `json:"text"`
	} `json:"notable_changes"`
	SuggestedActions []struct {
		Text string `json:"text"`
	} `json:"suggested_actions"`
	Warnings []string `json:"warnings"`
}

func (r reportView) since() string {
	if r.ComparedTo == "" {
		return ""
	}
	return " since " + r.ComparedTo
}

func renderReport(result any) string {
	var r reportView
	if err := decode(result, &r); err != nil {
		return jsonText(result)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Report: %s\n%s\n", r.ServerName, r.Timestamp)
	if r.IsBaseline {
		b.WriteString("\nNo earlier snapshot to compare with, and the chat does not save one. Run homebutler report on the server, or let its cron do it, and the next report compares against that.\n")
	}
	if len(r.NeedsAttention) > 0 {
		b.WriteString("\nNeeds attention\n")
		for _, f := range r.NeedsAttention {
			fmt.Fprintf(&b, "- %s\n", f.Text)
		}
	}
	b.WriteString("\nChanged" + r.since() + "\n")
	writeChanges(&b, r)
	if len(r.Status) > 0 {
		b.WriteString("\nNow\n")
		for _, s := range r.Status {
			fmt.Fprintf(&b, "- %s\n", s)
		}
	}
	if len(r.SuggestedActions) > 0 {
		b.WriteString("\nSuggested\n")
		for _, a := range r.SuggestedActions {
			fmt.Fprintf(&b, "- %s\n", a.Text)
		}
	}
	for _, w := range r.Warnings {
		fmt.Fprintf(&b, "\nWarning: %s\n", w)
	}
	return strings.TrimRight(b.String(), "\n")
}

func writeChanges(b *strings.Builder, r reportView) {
	if len(r.NotableChanges) == 0 {
		b.WriteString("- Nothing notable.\n")
		return
	}
	for _, c := range r.NotableChanges {
		fmt.Fprintf(b, "- %s\n", c.Text)
	}
}

// renderChanges is the part of a report that only report has: what moved
// since the last snapshot.
func renderChanges(result any) string {
	var r reportView
	if err := decode(result, &r); err != nil {
		return jsonText(result)
	}
	var b strings.Builder
	if r.IsBaseline {
		b.WriteString("There is no earlier snapshot to compare with yet, so nothing can be said to have changed. Run homebutler report on the server once, and changes are counted from there.")
		return b.String()
	}
	fmt.Fprintf(&b, "Changed on %s%s\n", r.ServerName, r.since())
	writeChanges(&b, r)
	return strings.TrimRight(b.String(), "\n")
}

type doctorView struct {
	ServerName string `json:"server_name"`
	Status     string `json:"status"`
	Summary    struct {
		Pass int `json:"pass"`
		Warn int `json:"warn"`
		Fail int `json:"fail"`
		Info int `json:"info"`
	} `json:"summary"`
	Findings []struct {
		Severity string `json:"severity"`
		Category string `json:"category"`
		Title    string `json:"title"`
		Detail   string `json:"detail"`
		Action   string `json:"action"`
		Command  string `json:"command"`
	} `json:"findings"`
}

func renderDoctor(result any) string {
	var d doctorView
	if err := decode(result, &d); err != nil {
		return jsonText(result)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Doctor: %s — %s\npass %d · warn %d · fail %d · info %d\n",
		d.ServerName, strings.ToUpper(d.Status), d.Summary.Pass, d.Summary.Warn, d.Summary.Fail, d.Summary.Info)
	for _, f := range d.Findings {
		if f.Severity == "pass" {
			continue
		}
		fmt.Fprintf(&b, "\n[%s] %s: %s\n", f.Severity, f.Category, f.Title)
		if f.Detail != "" {
			fmt.Fprintf(&b, "  %s\n", f.Detail)
		}
		if f.Action != "" {
			fmt.Fprintf(&b, "  → %s\n", f.Action)
		}
		if f.Command != "" {
			fmt.Fprintf(&b, "  $ %s\n", f.Command)
		}
	}
	if d.Summary.Warn+d.Summary.Fail+d.Summary.Info == 0 {
		b.WriteString("\nNothing needs attention.\n")
	}
	return strings.TrimRight(b.String(), "\n")
}
