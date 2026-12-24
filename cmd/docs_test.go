package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/config"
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

// allPages is the README and every page of both sets of docs.
func allPages(t *testing.T) []string {
	t.Helper()
	pages := []string{"README.md"}
	old, err := filepath.Glob("../docs/*.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range old {
		pages = append(pages, "docs/"+filepath.Base(path))
	}
	err = filepath.WalkDir("../docs/docs", func(path string, d os.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(path, ".mdx") {
			pages = append(pages, strings.TrimPrefix(filepath.ToSlash(path), "../"))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return pages
}

// Somebody pastes the first arguments a page shows and stops reading. Those
// must not hand an agent backup_restore and install_purge, so every one on
// every page carries the limit. The demo touches nothing, and with
// --require-approval nothing changes unasked.
func TestEveryMCPConfigIsReadOnly(t *testing.T) {
	args := regexp.MustCompile(`\[[^\[\]\n]*"(?:mcp|homebutler@[^"]*)"[^\[\]\n]*\]|claude mcp add[^` + "`" + `\n]*`)
	limited := regexp.MustCompile(`--max-risk"?,?\s*"?read\b|--demo\b|--require-approval\b`)
	found := map[string]int{}
	for _, page := range append(allPages(t), "npm/README.md") {
		for _, m := range args.FindAllString(readPage(t, page), -1) {
			found[page]++
			if !limited.MatchString(m) {
				t.Errorf("%s starts the server with every tool: %s", page, m)
			}
		}
	}
	for page, least := range map[string]int{"README.md": 1, "docs/mcp-server.md": 3, "docs/docs/agents/mcp-server.mdx": 10, "npm/README.md": 2} {
		if found[page] < least {
			t.Errorf("only %d MCP configs found on %s; if the format changed, this test has to change with it", found[page], page)
		}
	}
}

// The npm page told people to run homebutler-mcp, a name that stopped at 0.7.3,
// for as long as the package has been published as homebutler.
func TestTheNpmPageNamesThePackageItIsPublishedAs(t *testing.T) {
	var pkg struct{ Name string }
	if err := json.Unmarshal([]byte(readPage(t, "npm/package.json")), &pkg); err != nil {
		t.Fatal(err)
	}
	page := readPage(t, "npm/README.md")
	runs := regexp.MustCompile(`"-y", "([^"@]+)`).FindAllStringSubmatch(page, -1)
	if len(runs) == 0 || !strings.HasPrefix(page, "# "+pkg.Name+"\n") {
		t.Errorf("npm/README.md does not open with %s and show how to run it", pkg.Name)
	}
	for _, m := range runs {
		if m[1] != pkg.Name {
			t.Errorf("npm/README.md runs %s, and the package is %s", m[1], pkg.Name)
		}
	}
}

// npx and the Claude Desktop extension start the MCP server and put no
// homebutler command on the machine, so advice to run one has to say where it
// comes from.
func TestReportAdviceForAnAgentSaysToInstallHomebutler(t *testing.T) {
	says := regexp.MustCompile(`(?i)\binstall(?:ed)?\s+homebutler\b|\[install it\]`)
	for _, s := range []struct{ page, from, to string }{
		{"README.md", "## MCP Server", "### Handing work"},
		{"docs/mcp-server.md", "## Claude Desktop extension", "## Read-only mode"},
		{"docs/docs/agents/mcp-server.mdx", "## Install the Claude Desktop extension", "## Your agent is on another machine"},
		{"docs/docs/agents/read-only-mode.mdx", "## Report without saving", "## Look for an update"},
		{"docs/docs/troubleshooting.mdx", "### Every report is a first look", "## Configuration"},
	} {
		text := section(t, s.page, s.from, s.to)
		found := 0
		for _, at := range regexp.MustCompile("`homebutler report`").FindAllStringIndex(text, -1) {
			found++
			// The paragraph it is in and the one after.
			start := strings.LastIndex(text[:at[0]], "\n\n") + 1
			near := strings.SplitN(strings.TrimLeft(text[start:], "\n"), "\n\n", 3)
			if !says.MatchString(strings.Join(near[:min(2, len(near))], "\n\n")) {
				t.Errorf("%s, under %q, says to run homebutler report and not that it has to be installed", s.page, s.from)
			}
		}
		if found == 0 {
			t.Errorf("%s no longer mentions homebutler report under %q; if it was reworded, this test has to be too", s.page, s.from)
		}
	}
}

// A systemd user unit stops at logout and does not start at boot unless
// lingering is on. A page that says to install one and not that promises alerts
// which end with the SSH session.
func TestPagesThatInstallAServiceMentionLingering(t *testing.T) {
	for _, s := range []struct{ page, from, to string }{
		{"README.md", "### Crash watching", "### Backups"},
		{"docs/docs/monitoring/notifications.mdx", "## Get one message on your phone", "## Configure channels"},
		{"docs/docs/running/multi-server.mdx", "## Alerts are per machine", "## Add servers"},
		{"docs/docs/monitoring/watch.mdx", "### Run watch as a service", "## Read an incident"},
		{"docs/docs/running/web-dashboard.mdx", "serve install", "## Read the report"},
		{"docs/docs/cli/watch.mdx", "## `watch install`", "## `watch installed`"},
		{"docs/docs/cli/serve.mdx", "## `serve install`", "## `serve installed`"},
	} {
		if !strings.Contains(section(t, s.page, s.from, s.to), "loginctl enable-linger") {
			t.Errorf("%s, under %q, installs a service and does not say that it stops at logout without lingering", s.page, s.from)
		}
	}
}

func section(t *testing.T, page, from, to string) string {
	t.Helper()
	_, text, ok := strings.Cut(readPage(t, page), from)
	if !ok {
		t.Fatalf("%s has no section %q", page, from)
	}
	text, _, ok = strings.Cut(text, to)
	if !ok {
		t.Fatalf("%s has no %q after %q", page, to, from)
	}
	return text
}

// yamlBlocks is the text of each yaml example, without the indent it has inside
// a numbered step.
func yamlBlocks(text string) []string {
	var blocks []string
	for _, m := range regexp.MustCompile("(?ms)^( *)```yaml[^\n]*\n(.*?)^ *```").FindAllStringSubmatch(text, -1) {
		blocks = append(blocks, regexp.MustCompile("(?m)^"+m[1]).ReplaceAllString(m[2], ""))
	}
	return blocks
}

func writeExample(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// A channel in the wrong place is ignored without an error, so an example
// somebody copies has to be one that config validate has nothing to say about.
func TestNotifyExamplesPassConfigValidate(t *testing.T) {
	found := 0
	for _, page := range allPages(t) {
		for _, block := range yamlBlocks(readPage(t, page)) {
			if !regexp.MustCompile(`(?m)^(notify|mcp):`).MatchString(block) {
				continue
			}
			found++
			// The placeholder is not a token and is refused as one, and the
			// example's files and folders are not on this machine.
			block = strings.ReplaceAll(block, "<bot-token>", "987654321:"+strings.Repeat("A", 35))
			for _, f := range config.Validate(writeExample(t, block)).Findings {
				if !strings.Contains(f.Message, "exist") {
					first, _, _ := strings.Cut(block, "\n")
					t.Errorf("%s has an example, starting %q, that config validate objects to: %s: %s", page, first, f.Field, f.Message)
				}
			}
		}
	}
	if found < 8 {
		t.Fatalf("only %d examples with a channel found; if the format changed, this test has to change with it", found)
	}
}

// Each recipe is put in the file as it stands, so each has to turn on both the
// channel and the messages of watch, which are off by default.
func TestPhoneRecipesAreCompleteConfigs(t *testing.T) {
	text := section(t, "docs/docs/monitoring/notifications.mdx", "## Get one message on your phone", "## Configure channels")
	blocks := yamlBlocks(text)
	if len(blocks) != 2 {
		t.Fatalf("found %d configs, and there is one for ntfy and one for Telegram", len(blocks))
	}
	for _, block := range blocks {
		got, err := config.Load(writeExample(t, block))
		if err != nil {
			t.Errorf("%v:\n%s", err, block)
			continue
		}
		if got.Notify.Ntfy == nil && got.Notify.Telegram == nil {
			t.Errorf("no channel comes out of this config:\n%s", block)
		}
		if !got.Watch.Notify.Enabled {
			t.Errorf("watch sends nothing with this config:\n%s", block)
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
