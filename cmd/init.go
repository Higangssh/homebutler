package cmd

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/remote"
	"github.com/Higangssh/homebutler/internal/util"
	"github.com/charmbracelet/x/term"
	"gopkg.in/yaml.v3"
)

// The login check, and whether somebody types the answers, swapped out by tests.
var (
	checkLogin      = remote.CheckLogin
	stdinIsTerminal = func() bool { return term.IsTerminal(os.Stdin.Fd()) }
)

// errInputEnded is Ctrl+D, or a script that ran out of answers.
var errInputEnded = errors.New("the input ended before the setup was finished; nothing was saved")

func runInit() error {
	p := &prompter{in: bufio.NewScanner(os.Stdin), terminal: stdinIsTerminal()}

	fmt.Println()
	fmt.Println("  🏠 HomeButler Setup")
	fmt.Println("  ───────────────────")
	fmt.Println("  💡 Press Enter to accept [default] values")
	fmt.Println()

	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("cannot determine home directory: %w", err)
	}
	path := initConfigPath(home)

	cfg := &config.Config{
		Alerts: config.AlertConfig{CPU: 90, Memory: 85, Disk: 90},
	}

	addMode := false    // true = keep the existing config, just add servers to it
	askedToAdd := false // the person chose to add servers, rather than having none yet
	var existing []byte // the file as it is now

	// Check existing config
	if _, err := os.Stat(path); err == nil {
		fmt.Printf("  📂 Config found: %s\n", path)
		fmt.Println()

		approval, err := approvalToKeep(path)
		if err != nil {
			return err
		}
		if cfg.MCP = approval; approval != nil {
			fmt.Println("  " + approvalStays)
			fmt.Println()
		}

		if existing, err = os.ReadFile(path); err != nil {
			return fmt.Errorf("failed to read config: %w", err)
		}
		existingCfg, loadErr := config.Load(path)
		switch {
		case errors.Is(loadErr, config.ErrOpenPermissions):
			// One chmod away from loading, which is no reason to start anew.
			return loadErr
		case loadErr != nil:
			fmt.Printf("  ⚠️  It does not load, so it will be replaced: %s\n", config.DescribeLoadError(loadErr))
			fmt.Println("  A copy is kept beside it.")
			fmt.Println()
		case len(existingCfg.Servers) == 0:
			// Nothing to choose between: what the file sets stays.
			cfg = existingCfg
			addMode = true
		default:
			fmt.Println("  Current servers:")
			for _, s := range existingCfg.Servers {
				fmt.Println("    • " + serverLine(s))
			}
			fmt.Println()

			fmt.Println("  What would you like to do?")
			fmt.Println("    [1] Add servers to existing config (default)")
			fmt.Println("    [2] Start fresh (overwrite)")
			fmt.Println("    [3] Cancel")
			choice := p.withDefault("  Choice", "1")

			switch choice {
			case "2":
				fmt.Println()
				fmt.Println("  ⚠️  This will DELETE all existing servers:")
				for _, s := range existingCfg.Servers {
					fmt.Println("    • " + serverLine(s))
				}
				fmt.Println()
				if !p.yesNo("  Are you sure?", false) {
					fmt.Println("  Aborted.")
					return nil
				}
				// fresh start, cfg stays empty
			case "3":
				fmt.Println("  Aborted.")
				return nil
			default:
				// keep existing
				cfg = existingCfg
				addMode, askedToAdd = true, true
			}
			fmt.Println()
		}
	}
	kept := len(cfg.Servers)

	// Step 1: Local machine (skip if add mode already has one)
	hasLocal := false
	for _, s := range cfg.Servers {
		if s.Local {
			hasLocal = true
			break
		}
	}

	if !hasLocal {
		fmt.Println("  📍 Step 1: Local Machine")
		fmt.Println()

		localName := detectHostname()
		localIP := detectLocalIP()
		if localName != "" || localIP != "" {
			desc := localName
			if localIP != "" {
				desc += " (" + localIP + ")"
			}
			fmt.Printf("  Detected: %s\n", desc)

			name := p.withDefault("  Name for this machine", shortHostname(localName))
			cfg.Servers = append(cfg.Servers, config.ServerConfig{
				Name:  name,
				Host:  localIP,
				Local: true,
			})
			fmt.Printf("  ✅ Added local: %s\n", name)
		} else {
			fmt.Println("  Could not detect local machine.")
			if p.yesNo("  Add it manually?", true) {
				name := p.required("  Name: ", "A name is required.")
				if p.err != nil {
					return p.err
				}
				cfg.Servers = append(cfg.Servers, config.ServerConfig{
					Name:  name,
					Host:  "127.0.0.1",
					Local: true,
				})
				fmt.Printf("  ✅ Added local: %s\n", name)
			}
		}
	} else if addMode {
		fmt.Println("  📍 Local machine already configured, skipping.")
	}

	// Step 2: Remote servers
	fmt.Println()
	fmt.Println("  🌐 Step 2: Remote Servers")
	if askedToAdd {
		fmt.Println()
		fmt.Println("  Existing servers:")
		for _, s := range cfg.Servers {
			fmt.Println("    • " + serverLine(s))
		}
	}
	fmt.Println()

	// Enter means yes only right after somebody chose to add servers. With yes
	// as the default every time, pressing Enter through the wizard led to an
	// empty "Name:" that nothing but Ctrl+C got out of.
	var first todo // what the new servers need before they answer
	for add := askedToAdd; p.yesNo("  Add a remote server?", add); {
		add = false
		fmt.Println()

		server, needs := addRemoteServer(p, home, cfg)
		if p.err != nil {
			return p.err
		}
		if server != nil {
			cfg.Servers = append(cfg.Servers, *server)
			first.commands = append(first.commands, needs.commands...)
			first.warnings = append(first.warnings, needs.warnings...)
			fmt.Printf("  ✅ Added remote: %s (%s@%s)\n", server.Name, server.SSHUser(), server.Host)
		}
		fmt.Println()
	}
	if p.err != nil {
		return p.err
	}

	// Step 3: Summary
	fmt.Println()
	fmt.Println("  📋 Summary")
	fmt.Println("  ──────────")
	for _, s := range cfg.Servers {
		fmt.Println("  • " + serverLine(s))
	}
	fmt.Printf("  • Alerts: CPU %g%% / Memory %g%% / Disk %g%%\n",
		cfg.Alerts.CPU, cfg.Alerts.Memory, cfg.Alerts.Disk)
	fmt.Println()

	if !p.yesNo("  Save config?", true) {
		if p.err != nil {
			return p.err
		}
		fmt.Println("  Aborted.")
		return nil
	}

	// Save
	var data []byte
	anew := !addMode // the file is written out again, and a copy kept
	if addMode {
		if data, err = config.AddServers(existing, cfg.Servers[kept:]); err != nil {
			anew = true
			data, err = withServers(existing, cfg, kept)
		}
	} else {
		data, err = yaml.Marshal(cfg)
	}
	if err != nil {
		return fmt.Errorf("failed to marshal config: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("failed to create config directory: %w", err)
	}
	fmt.Println()
	if existing != nil {
		if anew {
			backup := path + time.Now().Format(".bak-20060102-150405")
			if err := os.WriteFile(backup, existing, 0o600); err != nil {
				return fmt.Errorf("could not keep a copy of the config, so it was not replaced: %w", err)
			}
			fmt.Printf("  📂 The file as it was: %s\n", backup)
		}
		// Before the write, because a file that is there keeps its mode and a
		// password may be in the new one.
		_ = os.Chmod(path, 0o600)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("failed to write config: %w", err)
	}

	fmt.Printf("  ✨ Config saved to %s\n", path)
	if info, err := os.Stat(path); err == nil && runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		fmt.Printf("  ⚠️  Other users can read it (mode %o). Run: chmod 600 %s\n", info.Mode().Perm(), util.ShellQuote(path))
	} else {
		fmt.Println("  🔐 Config permissions set to 600 (owner-only)")
	}
	fmt.Println("  💡 Prefer SSH keys over password auth when possible")
	fmt.Println()
	if cfgPath != "" {
		fmt.Printf("  Other commands use this file only with --config %s.\n", util.ShellQuote(cfgPath))
		fmt.Println()
	}
	for _, warning := range first.warnings {
		fmt.Printf("  ⚠️  %s\n", warning)
		fmt.Println()
	}
	if len(first.commands) > 0 {
		fmt.Println("  First, for the servers you added:")
		for _, command := range first.commands {
			fmt.Printf("    homebutler %s\n", command)
		}
		fmt.Println()
	}
	for _, step := range nextSteps {
		fmt.Printf("  %s\n", step.heading)
		for _, command := range step.commands {
			fmt.Printf("    homebutler %s\n", command)
		}
		fmt.Println()
	}
	return nil
}

// initConfigPath is the file init reads and writes: the one --config or
// $HOMEBUTLER_CONFIG names, as for every other command, or the default. A
// ./homebutler.yaml is not picked up, because init has always made the default
// file.
func initConfigPath(home string) string {
	if path, source := config.ResolveWithSource(cfgPath); source == config.SourceFlag || source == config.SourceEnv {
		return path
	}
	return filepath.Join(home, ".config", "homebutler", "config.yaml")
}

func serverLine(s config.ServerConfig) string {
	if s.Local {
		return s.Name + " (local)"
	}
	return fmt.Sprintf("%s → %s@%s:%d", s.Name, s.SSHUser(), s.Host, s.SSHPort())
}

// withServers is the config file old with cfg's servers from the kept-th on
// added to it, for a file config.AddServers cannot add to in place, such as one
// with its servers on one line. It edits the YAML and does not write cfg out:
// what Config does not hold would go, alerts.rules among it. Some comments and
// the blank lines still do.
func withServers(old []byte, cfg *config.Config, kept int) ([]byte, error) {
	var docs []*yaml.Node
	for dec := yaml.NewDecoder(bytes.NewReader(old)); ; {
		var doc yaml.Node
		if err := dec.Decode(&doc); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, err
		}
		docs = append(docs, &doc)
	}
	if len(docs) == 0 || len(docs[0].Content) == 0 || docs[0].Content[0].Kind != yaml.MappingNode {
		return yaml.Marshal(cfg) // it holds nothing, as in `null`
	}

	root := docs[0].Content[0]
	if len(root.Content) == 0 {
		root.Style = 0 // {}
	}
	var servers *yaml.Node
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "servers" {
			servers = root.Content[i+1]
		}
	}
	if servers == nil {
		servers = &yaml.Node{}
		root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "servers"}, servers)
	}
	add := cfg.Servers[kept:]
	if servers.Kind != yaml.SequenceNode || len(servers.Content) != kept {
		// Not a list of its own, such as an alias: write all of them here.
		*servers, add = yaml.Node{Kind: yaml.SequenceNode}, cfg.Servers
	}
	if len(servers.Content) == 0 {
		servers.Style = 0 // not on one line, as in `servers: []`
	}
	for _, s := range add {
		var item yaml.Node
		if err := item.Encode(s); err != nil {
			return nil, err
		}
		servers.Content = append(servers.Content, &item)
	}

	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	for _, doc := range docs {
		if err := enc.Encode(doc); err != nil {
			return nil, err
		}
	}
	return out.Bytes(), enc.Close()
}

const approvalStays = "The mcp block of the file is kept. To turn approval of an agent's changes off, delete it by hand."

// approvalToKeep is the mcp block of the config at path, for a command that is
// about to write that file anew. Without the block nobody is asked any more,
// and nothing would say so. A file that may hold one and does not load is an
// error, because it would be lost.
func approvalToKeep(path string) (*config.MCPConfig, error) {
	existing, err := config.Load(path)
	if err == nil {
		return existing.MCP, nil
	}
	if data, readErr := os.ReadFile(path); readErr == nil && !bytes.Contains(data, []byte("mcp")) {
		return nil, nil
	}
	return nil, fmt.Errorf("not writing over %s, which may say who approves an agent's changes: %w", path, err)
}

// nextSteps is what init offers once the config is written. The commands are
// data rather than Println calls so that TestNextStepsResolve can look each one
// up in the command tree: `homebutler tui` was printed here from the day the
// wizard was written and has never been a command (#159). This screen appears
// on a machine being set up for the first time and nobody runs it twice, which
// is why it went six months without anyone saying so.
var nextSteps = []struct {
	heading  string
	commands []string
}{
	{
		heading:  "Try it out:",
		commands: []string{"status", "watch tui"},
	},
	{
		// The second interaction is the one that sells a change-detection tool,
		// and it only happens if something is running when nothing is watched
		// by hand.
		heading:  "Then keep it watching, so it can tell you what changed:",
		commands: []string{"watch add <container>", "watch install"},
	},
}

// todo is what a new server needs once the config is saved before it answers:
// commands to run as they stand, and warnings, which are for the person to look
// into and not to copy.
type todo struct{ commands, warnings []string }

// addRemoteServer asks for one server and tries to sign in to it, until the
// person keeps the entry or leaves it out, which is nil.
func addRemoteServer(p *prompter, home string, cfg *config.Config) (server *config.ServerConfig, needs todo) {
	entry := &config.ServerConfig{}
	for {
		entry = promptRemoteServer(p, home, cfg, entry)
		if p.err != nil || entry == nil {
			return nil, todo{}
		}
		needs, ok := testLogin(entry)
		// A script gets the reason and keeps the entry, as it always has: a
		// question it does not expect would take the answer to the next one.
		if ok || !p.terminal {
			return entry, needs
		}
		fmt.Println("    [1] Enter it again (default)")
		fmt.Println("    [2] Keep it as it is")
		fmt.Println("    [3] Leave it out")
		switch p.withDefault("  Choice", "1") {
		case "2":
			return entry, needs
		case "3":
			return nil, todo{}
		}
		if p.err != nil {
			return nil, todo{}
		}
		fmt.Println()
	}
}

// loginWait is how long the wizard waits for a server. Something that takes the
// connection and says nothing would otherwise hold it, and every answer in it,
// for ever.
const loginWait = 20 * time.Second

// testLogin signs in to server and says what came of it. ok is false when the
// entry cannot work as it is, or should not be used before somebody has looked
// into it.
func testLogin(server *config.ServerConfig) (needs todo, ok bool) {
	fmt.Println("  🔌 Testing the login...")
	type result struct {
		version string
		err     error
	}
	done := make(chan result, 1)
	go func(server config.ServerConfig) {
		version, err := checkLogin(&server)
		done <- result{version, err}
	}(*server)
	var got result
	select {
	case got = <-done:
	case <-time.After(loginWait):
		got.err = fmt.Errorf("no answer within %s", loginWait)
	}

	name := util.ShellQuote(server.Name)
	switch {
	case got.err == nil && got.version != "":
		fmt.Printf("  ✅ Signed in, and homebutler %s is there\n", got.version)
		return todo{}, true
	case got.err == nil:
		fmt.Println("  ✅ Signed in. homebutler is not on that server yet.")
		return todo{commands: []string{"deploy --server " + name}}, true
	case remote.Classify(got.err) == remote.ClassHostKey:
		// Nothing was sent, so nothing is known about the entry. Trusting the
		// host is for the person to do, with the fingerprint in front of them.
		fmt.Println("  ⚠️  The login was not checked:")
		fmt.Println("  " + strings.ReplaceAll(got.err.Error(), "\n", "\n  "))
		if remote.IsHostKeyMismatch(got.err) {
			// Somebody else may be answering at that address. In a list of
			// steps to run, trust --reset would read as the way to go on.
			return todo{warnings: []string{server.Name + ": its host key could not be matched with the one recorded for it. Find out why before you run `homebutler trust " + name + " --reset`"}}, false
		}
		return todo{commands: []string{"trust " + name, "status --server " + name}}, true
	default:
		// The lines after the first say to look in a config that is not saved.
		reason, _, _ := strings.Cut(got.err.Error(), "\n")
		fmt.Printf("  ❌ Could not sign in: %s\n", reason)
		return todo{}, false
	}
}

// promptRemoteServer asks for one server, offering what was typed the last
// time. It is nil when no name is given, the way out for somebody who has no
// more servers.
func promptRemoteServer(p *prompter, home string, cfg *config.Config, last *config.ServerConfig) *config.ServerConfig {
	server := &config.ServerConfig{}

	// A second server of the same name is never reached, and the config is not
	// valid with it.
	taken := func() bool {
		if cfg.FindServer(server.Name) == nil {
			return false
		}
		fmt.Printf("  There is a server called %s already.\n", server.Name)
		return true
	}
	if last.Name == "" {
		for ok := false; !ok; ok = !taken() {
			fmt.Print("  Name (Enter to go back): ")
			if server.Name = p.line(); server.Name == "" {
				if p.ended {
					p.err = errInputEnded
				}
				return nil
			}
		}
		server.Host = p.required("  Host/IP: ", "A host name or IP address is required.")
	} else {
		for ok := false; !ok; ok = !taken() {
			server.Name = p.withDefault("  Name", last.Name)
		}
		server.Host = p.withDefault("  Host/IP", last.Host)
	}

	// User — default to current user
	user := last.User
	if user == "" {
		user = os.Getenv("USER")
	}
	if user == "" {
		user = "root"
	}
	server.User = p.withDefault("  SSH user", user)

	// Port
	for {
		port, err := strconv.Atoi(p.withDefault("  SSH port", strconv.Itoa(last.SSHPort())))
		if err == nil && port >= 1 && port <= 65535 {
			if port != 22 {
				server.Port = port
			}
			break
		}
		// It used to become 22 without a word.
		fmt.Println("  A port is a number from 1 to 65535.")
	}

	// Auth method
	keyFile := shortPath(detectSSHKey(home), home)
	auth := "key"
	if last.AuthMode == "password" || last.Name == "" && keyFile == "" {
		auth = "password"
	}
	if strings.ToLower(p.withDefault("  Auth method (key/password)", auth)) == "password" {
		server.AuthMode = "password"
		server.Password = p.secret("  Password: ", "A password is required.")
	} else {
		if last.KeyFile != "" {
			keyFile = last.KeyFile
		}
		if keyFile == "" {
			keyFile = "~/.ssh/id_rsa"
		}
		server.KeyFile = p.withDefault("  Key file", keyFile)
	}
	if p.err != nil {
		return nil
	}
	return server
}

// prompter asks the wizard's questions. At the end of the input an answer that
// has a default takes it, as scripts that pipe fewer answers rely on, and one
// that has none sets err. At a terminal the end is Ctrl+D, somebody leaving,
// so there every question sets err.
type prompter struct {
	in       *bufio.Scanner
	terminal bool
	ended    bool
	err      error
}

// line reads one answer, "" at the end of the input.
func (p *prompter) line() string {
	if p.ended || !p.in.Scan() {
		p.ended = true
		if p.terminal {
			p.err = errInputEnded
		}
		return ""
	}
	return strings.TrimSpace(p.in.Text())
}

// withDefault shows a prompt with a default value in brackets.
// Empty input accepts the default.
func (p *prompter) withDefault(prompt, def string) string {
	fmt.Printf("%s [%s]: ", prompt, def)
	if val := p.line(); val != "" {
		return val
	}
	return def
}

// required asks until there is an answer or no more input, saying why each
// time.
func (p *prompter) required(prompt, why string) string {
	return p.until(prompt, why, p.line)
}

// secret is required without showing what is typed.
func (p *prompter) secret(prompt, why string) string {
	if !p.terminal {
		return p.required(prompt, why)
	}
	return p.until(prompt, why, func() string {
		val, err := readHidden()
		if err != nil {
			p.ended = true
		}
		return strings.TrimSpace(val)
	})
}

func (p *prompter) until(prompt, why string, read func() string) string {
	for p.err == nil {
		fmt.Print(prompt)
		if val := read(); val != "" {
			return val
		}
		if p.ended {
			p.err = errInputEnded
			break
		}
		fmt.Println("  " + why)
	}
	return ""
}

// yesNo asks a yes/no question. Default determines what Enter does.
func (p *prompter) yesNo(prompt string, def bool) bool {
	hint := "Y/n"
	if !def {
		hint = "y/N"
	}
	fmt.Printf("%s [%s]: ", prompt, hint)
	val := strings.ToLower(p.line())
	if p.err != nil {
		return false
	}
	if val == "" {
		return def
	}
	return val == "y" || val == "yes"
}

// readHidden reads a line from the terminal without echo. Ctrl+C there would
// leave the shell with the echo still off, so it is turned on again first.
var readHidden = func() (string, error) {
	fd := os.Stdin.Fd()
	before, err := term.GetState(fd)
	if err != nil {
		return "", err
	}
	stop := make(chan os.Signal, 1)
	done := make(chan struct{})
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	defer func() { signal.Stop(stop); close(done) }()
	go func() {
		select {
		case <-stop:
			_ = term.Restore(fd, before)
			fmt.Println()
			os.Exit(130)
		case <-done:
		}
	}()
	val, err := term.ReadPassword(fd)
	fmt.Println()
	return string(val), err
}

// detectHostname returns the system hostname.
func detectHostname() string {
	name, err := os.Hostname()
	if err != nil {
		return ""
	}
	return name
}

// shortHostname strips domain parts: "my-mac.local" → "my-mac"
func shortHostname(name string) string {
	if i := strings.Index(name, "."); i > 0 {
		return name[:i]
	}
	if name == "" {
		return "localhost"
	}
	return name
}

// detectLocalIP finds the primary LAN IP (non-loopback).
func detectLocalIP() string {
	conn, err := net.DialTimeout("udp", "8.8.8.8:80", 2*time.Second)
	if err != nil {
		return "127.0.0.1"
	}
	defer conn.Close()
	addr := conn.LocalAddr().(*net.UDPAddr)
	return addr.IP.String()
}

// detectSSHKey finds the first existing SSH private key.
func detectSSHKey(home string) string {
	candidates := []string{
		filepath.Join(home, ".ssh", "id_ed25519"),
		filepath.Join(home, ".ssh", "id_rsa"),
		filepath.Join(home, ".ssh", "id_ecdsa"),
	}
	for _, k := range candidates {
		if _, err := os.Stat(k); err == nil {
			return k
		}
	}
	return ""
}

// shortPath replaces home dir prefix with ~
func shortPath(path, home string) string {
	if strings.HasPrefix(path, home) {
		return "~" + path[len(home):]
	}
	return path
}
