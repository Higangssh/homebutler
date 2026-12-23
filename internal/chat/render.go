package chat

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Higangssh/homebutler/internal/util"
)

// telegramMaxText is the Bot API's limit on a message's text, counted after
// the markup is parsed. Telegram counts it in UTF-16 code units, so an emoji
// outside the basic plane is two.
const telegramMaxText = 4096

const truncatedNote = "\n… (cut to fit Telegram's message limit)"

func utf16Len(s string) int { return visibleLen(esc(s)) }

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

// renderJSON is jsonText as a message: preformatted, escaped.
func renderJSON(result any) htmlText { return preAs(langJSON, jsonText(result)) }

// bullet is one item of a list.
func bullet(item htmlText) htmlText { return "• " + item }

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

func renderStatus(result any) htmlText {
	var s statusView
	if err := decode(result, &s); err != nil {
		return renderJSON(result)
	}
	var h htmlBuilder
	h.line("🖥 ", bold(s.Hostname))
	h.line(italic(fmt.Sprintf("%s/%s · up %s", s.OS, s.Arch, s.Uptime)))
	h.line()
	h.line("⚙️ ", bold("CPU:"), esc(fmt.Sprintf(" %.1f%% of %d cores", s.CPU.Usage, s.CPU.Cores)))
	h.line("🧠 ", bold("Memory:"), esc(fmt.Sprintf(" %.0f%% (%.1f of %.1f GB)", s.Memory.Percent, s.Memory.Used, s.Memory.Total)))
	for _, d := range s.Disks {
		h.line("💾 ", bold("Disk "+d.Mount+":"), esc(fmt.Sprintf(" %.0f%% (%.0f of %.0f GB)", d.Percent, d.Used, d.Total)))
	}
	return h.String()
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
		Kind string `json:"kind"`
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
	return " since " + readTime(r.ComparedTo)
}

// readTime is a tool's timestamp as a person reads it, in the zone it came
// in. Text that is not one is left as it is.
func readTime(s string) string {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return s
	}
	return t.Format("Mon 2 Jan 15:04 MST")
}

// section writes a bold heading and its items, with a blank line before.
func section(h *htmlBuilder, title htmlText, items []string) {
	h.line()
	h.line(title)
	for _, it := range items {
		h.line(bullet(esc(it)))
	}
}

func renderReport(result any) htmlText {
	var r reportView
	if err := decode(result, &r); err != nil {
		return renderJSON(result)
	}
	var h htmlBuilder
	h.line("📋 ", bold("Report: "+r.ServerName))
	h.line(italic(readTime(r.Timestamp)))
	if r.IsBaseline {
		h.line()
		h.text("No earlier snapshot to compare with, and the chat does not save one. Run homebutler report on the server, or let its cron do it, and the next report compares against that.")
		h.line()
	}
	if len(r.NeedsAttention) > 0 {
		var items []string
		for _, f := range r.NeedsAttention {
			items = append(items, f.Text)
		}
		section(&h, "⚠️ "+bold("Needs attention"), items)
	} else {
		h.line()
		h.line(nothingFound(r))
	}
	if !r.IsBaseline {
		section(&h, "🔄 "+bold("Changed"+r.since()), changeItems(r))
	}
	if len(r.Status) > 0 {
		section(&h, "📊 "+bold("Now"), r.Status)
	}
	if len(r.SuggestedActions) > 0 {
		var items []string
		for _, a := range r.SuggestedActions {
			items = append(items, a.Text)
		}
		section(&h, "💡 "+bold("Suggested"), items)
	}
	for _, w := range r.Warnings {
		h.line()
		h.line("⚠️ ", italic("Warning: "+w))
	}
	return h.String()
}

// nothingFound says that nothing needs attention, or that something could not
// be looked at or compared, which is not the same.
func nothingFound(r reportView) htmlText {
	whole := len(r.Warnings) == 0
	for _, c := range r.NotableChanges {
		whole = whole && c.Kind != "skipped"
	}
	if !whole {
		return "❔ " + bold("Nothing found, but not everything could be checked")
	}
	return "✅ " + bold("Nothing needs attention")
}

func changeItems(r reportView) []string {
	if len(r.NotableChanges) == 0 {
		return []string{"Nothing notable."}
	}
	var out []string
	for _, c := range r.NotableChanges {
		out = append(out, c.Text)
	}
	return out
}

// renderChanges is the part of a report that only report has: what moved
// since the last snapshot.
func renderChanges(result any) htmlText {
	var r reportView
	if err := decode(result, &r); err != nil {
		return renderJSON(result)
	}
	if r.IsBaseline {
		return esc("There is no earlier snapshot to compare with yet, so nothing can be said to have changed. Run homebutler report on the server once, and changes are counted from there.")
	}
	var h htmlBuilder
	h.line("🔄 ", bold("Changed on "+r.ServerName+r.since()))
	h.line()
	for _, it := range changeItems(r) {
		h.line(bullet(esc(it)))
	}
	return h.String()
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

func severityMark(sev string) string {
	switch sev {
	case "fail":
		return "🔴"
	case "warn":
		return "⚠️"
	case "info":
		return "ℹ️"
	}
	return "•"
}

func renderDoctor(result any) htmlText {
	var d doctorView
	if err := decode(result, &d); err != nil {
		return renderJSON(result)
	}
	var h htmlBuilder
	h.line("🩺 ", bold("Doctor: "+d.ServerName+" — "+strings.ToUpper(d.Status)))
	var counts []string
	for _, c := range []struct {
		n    int
		what string
	}{{d.Summary.Fail, "🔴 %d fail"}, {d.Summary.Warn, "⚠️ %d warn"}, {d.Summary.Info, "ℹ️ %d info"}, {d.Summary.Pass, "✅ %d pass"}} {
		if c.n > 0 {
			counts = append(counts, fmt.Sprintf(c.what, c.n))
		}
	}
	h.line(esc(strings.Join(counts, " · ")))
	for _, f := range d.Findings {
		if f.Severity == "pass" {
			continue
		}
		h.line()
		h.line(htmlText(severityMark(f.Severity)+" "), bold(f.Title), esc(" ("+f.Category+")"))
		if f.Detail != "" {
			h.line(esc(f.Detail))
		}
		if f.Action != "" {
			h.line(esc("→ " + f.Action))
		}
		if f.Command != "" {
			h.line(code(f.Command))
		}
	}
	if d.Summary.Warn+d.Summary.Fail+d.Summary.Info == 0 {
		h.line()
		h.line("✅ ", bold("Nothing needs attention"))
	}
	return h.String()
}
