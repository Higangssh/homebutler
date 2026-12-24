package cmd

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/install"
	"github.com/Higangssh/homebutler/internal/mcp"
)

func readPage(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", filepath.FromSlash(path)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// The README is the first thing somebody copies a command from, so its commands
// are held to the binary the way the skill's are.
func TestEveryCommandInTheReadmeExists(t *testing.T) {
	lines := commandLines(readPage(t, "README.md"))
	if len(lines) < 10 {
		t.Fatalf("only %d homebutler commands found in the README; if the format changed, this test has to change with it", len(lines))
	}
	for _, line := range lines {
		command, flags := resolve(rootCmd, line)
		words := strings.Fields(line)
		if command == nil || command == rootCmd && !strings.HasPrefix(words[1], "--") {
			t.Errorf("%q is not a homebutler command", line)
			continue
		}
		for _, flag := range flags {
			if command.Flag(flag) == nil && flag != "help" {
				t.Errorf("%q passes --%s, which %q does not take", line, flag, command.CommandPath())
			}
		}
	}
}

// The site's build fails on a broken link between its own pages. Nothing looks
// at the links that lead there from the repository, and those are the ones a
// newcomer follows first.
func TestLinksIntoTheDocsSiteLeadSomewhere(t *testing.T) {
	files, err := filepath.Glob("../docs/*.md")
	if err != nil {
		t.Fatal(err)
	}
	files = append(files, "../README.md", "../CONTRIBUTING.md", "../SECURITY.md", "../npm/README.md", "../skills/SKILL.md")

	link := regexp.MustCompile(`https://docs\.homebutler\.dev(/[A-Za-z0-9/_-]*)?(#[A-Za-z0-9_-]+)?`)
	found := 0
	for _, file := range files {
		text, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range link.FindAllStringSubmatch(string(text), -1) {
			found++
			page := strings.Trim(m[1], "/")
			if page == "" {
				page = "index"
			}
			body, err := os.ReadFile(filepath.FromSlash("../docs/docs/" + page + ".mdx"))
			if err != nil {
				body, err = os.ReadFile(filepath.FromSlash("../docs/docs/" + page + "/index.mdx"))
			}
			if err != nil {
				t.Errorf("%s links to %s, and there is no such page", file, m[0])
				continue
			}
			if m[2] != "" && !headingIDs(string(body))[m[2][1:]] {
				t.Errorf("%s links to %s, and the page has no such section", file, m[0])
			}
		}
	}
	if found < 20 {
		t.Fatalf("only %d links into the docs site found; if the address changed, this test has to change with it", found)
	}
}

// headingIDs is the anchors the site gives a page: the heading in lower case,
// without punctuation, with a hyphen for each space.
func headingIDs(page string) map[string]bool {
	ids := map[string]bool{}
	inBlock := false
	for _, line := range strings.Split(page, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inBlock = !inBlock
		}
		if inBlock || !strings.HasPrefix(line, "#") {
			continue
		}
		id := strings.Map(func(r rune) rune {
			switch {
			case r == ' ':
				return '-'
			case r == '-' || r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r):
				return unicode.ToLower(r)
			}
			return -1
		}, strings.TrimSpace(strings.TrimLeft(line, "#")))
		ids[id] = true
	}
	return ids
}

// The pages said 47 tools in one place and 48 in the next, because a tool was
// added and the prose was not. The numbers are read from a running server, one
// for each ceiling a page describes.
func TestTheDocsCountTheToolsThereAre(t *testing.T) {
	offered := func(ceiling capability.Risk) int {
		s := mcp.NewServer(cfg, "test", true)
		if err := s.SetMaxRisk(ceiling); err != nil {
			t.Fatal(err)
		}
		return len(s.ListTools())
	}
	classed := map[capability.Risk]int{}
	for _, c := range capability.Registry {
		classed[c.Risk]++
	}
	all := offered(capability.RiskDestructive)

	for _, claim := range []struct {
		page, pattern string
		want          []int
	}{
		{"docs/docs/agents/mcp-server.mdx", `\[(\d+) typed tools\]`, []int{all}},
		{"docs/docs/agents/mcp-server.mdx", `lists all (\d+) tools`, []int{all}},
		{"docs/docs/agents/read-only-mode.mdx", "offers (\\d+) of the (\\d+) \\[tools\\]\\(/mcp\\): the (\\d+) classed `read`",
			[]int{offered(capability.RiskRead), all, classed[capability.RiskRead]}},
		{"docs/docs/agents/read-only-mode.mdx", "With `write`, the server offers (\\d+) tools", []int{offered(capability.RiskWrite)}},
		{"docs/docs/agents/agent-skill.mdx", "by class: (\\d+) `read`, (\\d+) `write`, (\\d+) `destructive`",
			[]int{classed[capability.RiskRead], classed[capability.RiskWrite], classed[capability.RiskDestructive]}},
		{"docs/docs/agents/agent-skill.mdx", `process with (\d+) tools`, []int{all}},
		{"docs/docs/mcp/index.mdx", `homebutler's (\d+) MCP tools`, []int{all}},
		{"docs/docs/mcp/index.mdx", `server offers (\d+) tools`, []int{all}},
		{"docs/docs/mcp/index.mdx", "`read` \\((\\d+)\\)", []int{classed[capability.RiskRead]}},
		{"docs/docs/mcp/index.mdx", "`write` \\((\\d+)\\)", []int{classed[capability.RiskWrite]}},
		{"docs/docs/mcp/index.mdx", "`destructive` \\((\\d+)\\)", []int{classed[capability.RiskDestructive]}},
	} {
		m := regexp.MustCompile(claim.pattern).FindStringSubmatch(readPage(t, claim.page))
		if m == nil {
			t.Errorf("%s no longer says %q; if it was reworded, this test has to be too", claim.page, claim.pattern)
			continue
		}
		for i, want := range claim.want {
			if m[i+1] != strconv.Itoa(want) {
				t.Errorf("%s says %q, and the number is %d", claim.page, m[0], want)
			}
		}
	}
}

// Somebody pastes the first config a page shows and stops reading. That one
// must not hand an agent backup_restore and install_purge.
func TestTheFirstMCPConfigIsReadOnly(t *testing.T) {
	sections := []struct{ page, from, to string }{
		{"README.md", "## MCP Server", "### Handing work"},
		{"docs/mcp-server.md", "## Setup", "## Read-only mode"},
		{"docs/docs/agents/mcp-server.mdx", "## Add homebutler to a client", "## Choose the config file"},
	}
	starts := regexp.MustCompile(`(?m)^.*(?:args"?\s*[:=]\s*\[|claude mcp add).*$`)
	for _, s := range sections {
		_, text, ok := strings.Cut(readPage(t, s.page), s.from)
		if !ok {
			t.Errorf("%s has no section %q", s.page, s.from)
			continue
		}
		text, _, _ = strings.Cut(text, s.to)
		lines := starts.FindAllString(text, -1)
		if len(lines) == 0 {
			t.Errorf("%s shows no config under %q", s.page, s.from)
		}
		for _, line := range lines {
			if !strings.Contains(line, "--max-risk") {
				t.Errorf("%s, under %q, starts the server with every tool: %s", s.page, s.from, strings.TrimSpace(line))
			}
		}
	}
}

// CONTRIBUTING.md asks whoever adds an app to add it to the list on the site.
func TestTheDocsListEveryApp(t *testing.T) {
	page := readPage(t, "docs/docs/apps/install-apps.mdx")
	_, table, ok := strings.Cut(page, "## Available apps")
	if !ok {
		t.Fatal("the install page has no list of apps; if it moved, this test has to move with it")
	}
	listed := map[string]string{}
	row := regexp.MustCompile("(?m)^\\| `([a-z-]+)` \\| [^|]+ \\| (\\d+) \\|")
	for _, m := range row.FindAllStringSubmatch(table, -1) {
		listed[m[1]] = m[2]
	}
	for name, app := range install.Registry {
		if port, ok := listed[name]; !ok {
			t.Errorf("%s can be installed and is not on the page", name)
		} else if port != app.DefaultPort {
			t.Errorf("the page says %s is on port %s, and it is on %s", name, port, app.DefaultPort)
		}
	}
	for name := range listed {
		if _, ok := install.Registry[name]; !ok {
			t.Errorf("the page lists %s, which cannot be installed", name)
		}
	}
}
