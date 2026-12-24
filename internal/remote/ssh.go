package remote

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/ledger"
	"github.com/Higangssh/homebutler/internal/util"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

const (
	dialTimeout = 10 * time.Second
)

// Run executes a homebutler command on a remote server via SSH and returns
// what it printed on stdout. It expects homebutler to be installed on the
// remote host.
//
// A command that ran and exited non-zero fails with an *ExitError, which
// keeps what it printed on each stream. Some commands print their whole
// answer and then exit non-zero because the answer is a failure, a backup
// drill that did not come back being one; Answered gets that answer back.
func Run(server *config.ServerConfig, args ...string) ([]byte, error) {
	out, _, err := RunSplit(server, args...)
	return out, err
}

// RunSplit is Run that also returns what the command printed on stderr
// when it succeeded, for a caller that passes both streams on.
//
// The streams used to come back as one. Anything the remote wrote to
// stderr, a deprecation warning included, was then part of the JSON a
// caller decoded, and a failing exit hid the answer printed before it.
func RunSplit(server *config.ServerConfig, args ...string) (stdout, stderr []byte, err error) {
	client, err := connect(server)
	if err != nil {
		return nil, nil, err // connect() already returns detailed error messages
	}
	defer client.Close()

	session, err := client.NewSession()
	if err != nil {
		return nil, nil, classified(ClassRemote, "[%s] failed to open SSH session: %w\n  → Check if the server is accepting new connections", server.Name, err)
	}
	defer session.Close()

	// Try configured bin path, then common locations
	// A configured bin may start with ~ or $HOME, and quoting it whole kept the
	// remote shell from expanding either, the same mistake as #303.
	binPath, err := quotePath(server.SSHBinPath())
	if err != nil {
		return nil, nil, classified(ClassRemote, "[%s] %w", server.Name, err)
	}
	// Quote all arguments to prevent shell injection
	cmd := fmt.Sprintf("%s%s%s %s", remotePATH, originExport(server), binPath, util.ShellQuoteArgs(args))
	var outBuf, errBuf bytes.Buffer
	session.Stdout = &outBuf
	session.Stderr = &errBuf
	if err := session.Run(inShell(cmd)); err != nil {
		// The reason is on stderr. Only when there is none is stdout the
		// best account of what happened.
		reason := errBuf.Bytes()
		if len(bytes.TrimSpace(reason)) == 0 {
			reason = outBuf.Bytes()
		}
		failure := remoteCommandError(server, remoteVersionVia(client, server), args, reason, err)
		var exit *ssh.ExitError
		if errors.As(err, &exit) {
			return nil, nil, &ExitError{
				Status: exit.ExitStatus(),
				Stdout: outBuf.Bytes(),
				Stderr: errBuf.Bytes(),
				Err:    failure,
			}
		}
		return nil, nil, failure
	}

	return outBuf.Bytes(), errBuf.Bytes(), nil
}

// remotePATH is where a remote command looks for homebutler, before what the
// server's own PATH has: a non-interactive session reads no shell rc file.
const remotePATH = "export PATH=$HOME/.local/bin:$HOME/bin:$HOME/go/bin:/opt/homebrew/bin:/usr/local/bin:/usr/local/sbin:/snap/bin:$PATH; "

// originExport hands who asked for this command to the homebutler that runs
// it, for its action ledger. It goes in the environment because a release
// from before the ledger refuses a flag it does not know and ignores a
// variable. Only a recorded action carries one, so a read is sent as it was.
func originExport(server *config.ServerConfig) string {
	if server.Origin() == "" {
		return ""
	}
	return "export " + ledger.OriginEnv + "=" + quoteLiteral(server.Origin()) + "; "
}

// ExitError is a remote homebutler that ran and exited non-zero. Its message
// is the one Run has always given, stderr included; Stdout and Stderr are
// what it printed on each.
type ExitError struct {
	Status int
	Stdout []byte
	Stderr []byte
	Err    error // the message, stderr included
}

func (e *ExitError) Error() string { return e.Err.Error() }
func (e *ExitError) Unwrap() error { return e.Err }

// Answered reports what a remote command printed on stdout before it exited
// non-zero, when that is a JSON document. Under --json such a command printed
// its whole answer, and the exit status is its verdict on it, as with a
// backup drill that failed or a notification channel that did not send.
//
// Whether the answer stands is the caller's decision, because a non-zero exit
// after a complete document is not always a verdict. Anything that is not a
// remote exit with JSON on stdout, a connection that failed or a missing
// binary among them, reports false.
func Answered(err error) ([]byte, bool) {
	var exit *ExitError
	if !errors.As(err, &exit) {
		return nil, false
	}
	out := bytes.TrimSpace(exit.Stdout)
	if len(out) == 0 || !json.Valid(out) {
		return nil, false
	}
	return exit.Stdout, true
}

// Reason is the remote's own account of why it exited non-zero: the last
// line it printed on stderr that starts `error: `, without that prefix,
// which is the line homebutler's main prints on the way out. It is empty for
// an error that is not a remote exit, or one that printed no such line.
func Reason(err error) string {
	var exit *ExitError
	if !errors.As(err, &exit) {
		return ""
	}
	_, reason := SplitReason(exit.Stderr)
	return reason
}

// SplitReason separates the remote's closing error from what it printed on
// stderr before it. The error starts at the last line beginning `error: `
// and runs to the end, since an error can carry a hint on the lines after it.
// A warning printed earlier, such as the alerts.yaml deprecation, is in
// before, in order, so it can be shown on its own line as it is when the
// command runs here. With no `error: ` line, before is all of stderr and
// reason is empty.
func SplitReason(stderr []byte) (before []byte, reason string) {
	text := string(stderr)
	start := -1
	if strings.HasPrefix(text, "error: ") {
		start = 0
	}
	if i := strings.LastIndex(text, "\nerror: "); i >= 0 {
		start = i + 1
	}
	if start < 0 {
		return stderr, ""
	}
	return []byte(text[:start]), strings.TrimSpace(strings.TrimPrefix(text[start:], "error: "))
}

// configLocation names the file a fix belongs in: the one this server was
// read from, else the one the resolution rules would pick now, which honours
// $HOMEBUTLER_CONFIG (/config/config.yaml in the image). Naming
// ~/.config/homebutler/config.yaml regardless sent people to a file that was
// not the one being read.
func configLocation(server *config.ServerConfig) string {
	if p := server.ConfigPath(); p != "" {
		return p
	}
	if p := config.Resolve(""); p != "" {
		return p
	}
	return "your config file"
}

func connect(server *config.ServerConfig) (*ssh.Client, error) {
	var authMethods []ssh.AuthMethod

	if server.UseKeyAuth() {
		signer, err := loadKey(server.KeyFile)
		if err != nil {
			return nil, classified(ClassAuthentication, "[%s] failed to load SSH key (%s): %w\n  → Check this server's 'key' in %s", server.Name, server.KeyFile, err, configLocation(server))
		}
		authMethods = append(authMethods, ssh.PublicKeys(signer))
	} else {
		if server.Password == "" {
			return nil, classified(ClassAuthentication, "[%s] no SSH credentials configured\n  → Add 'key' or 'password' to this server in %s", server.Name, configLocation(server))
		}
		authMethods = append(authMethods, ssh.Password(server.Password))
	}

	hostKeyCallback, err := newKnownHostsCallback()
	if err != nil {
		return nil, err
	}

	cfg := &ssh.ClientConfig{
		User:            server.SSHUser(),
		Auth:            authMethods,
		HostKeyCallback: hostKeyCallback,
		Timeout:         dialTimeout,
	}

	addr := fmt.Sprintf("%s:%d", server.Host, server.SSHPort())
	client, err := ssh.Dial("tcp", addr, cfg)
	if err != nil {
		if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
			return nil, classified(ClassUnreachable, "[%s] connection timed out (%s)\n  → Check if the server is online and reachable\n  → Verify host/port in %s", server.Name, addr, configLocation(server))
		}
		// Wrap known_hosts errors with actionable messages
		var keyErr *knownhosts.KeyError
		if errors.As(err, &keyErr) {
			if pinnedOnlyByDSA(keyErr.Want) {
				// Not a changed key, and not an unknown host either: the
				// pin is there, and nothing can compare against it any more.
				return nil, classified(ClassHostKey, "[%s] ~/.ssh/known_hosts pins this host only with DSA (ssh-dss): a DSA key, a certificate involving one, or a DSA certificate authority, which homebutler can no longer check (%s)\n"+
					"  DSA is no longer supported, so the key the server presents now cannot be compared with what was recorded.\n"+
					"  → Check the fingerprint it shows against the server's own (ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub there), then: homebutler trust %s --reset", server.Name, addr, server.Name)
			}
			if len(keyErr.Want) > 0 {
				// Key mismatch — known_hosts has a different key
				return nil, classified(ClassHostKey, "[%s] ⚠️  SSH HOST KEY CHANGED (%s)\n"+
					"  The server's host key does not match the one in ~/.ssh/known_hosts.\n"+
					"  This could mean:\n"+
					"    1. The server was reinstalled or its SSH keys were regenerated\n"+
					"    2. A man-in-the-middle attack is in progress\n\n"+
					"  → If you trust this change: homebutler trust %s --reset\n"+
					"  → If unexpected: do NOT connect and investigate", server.Name, addr, server.Name)
			}
			// Unknown host. Trusting it on sight is a reasonable trade for key
			// authentication: the private key never leaves this machine, and
			// the worst a stranger at that address learns is that somebody
			// tried to reach it.
			//
			// A password is not that. Trusting the address and then sending
			// the password to it hands the credential to whoever answered —
			// a machine reached by a typo, by a stale DNS record, or by an
			// address someone with access to the config changed on purpose.
			// There is no signal afterwards either: the failure looks like a
			// wrong password. So a password stops here and asks for the host
			// to be trusted deliberately, which `homebutler trust` does.
			if !server.UseKeyAuth() {
				return nil, classified(ClassHostKey, "[%s] this host is not in ~/.ssh/known_hosts, and this server signs in with a password (%s)\n"+
					"  homebutler will not send a password to a host it has not been told to trust: whatever answers at that\n"+
					"  address would receive it, and a wrong address looks exactly like a wrong password afterwards.\n"+
					"  → Check that the address is the machine you mean, then: homebutler trust %s", server.Name, addr, server.Name)
			}

			// Key authentication: TOFU — record the host key and retry.
			tofuErr := tofuConnect(addr, cfg)
			if tofuErr == nil {
				// Reload known_hosts and retry
				newCb, cbErr := newKnownHostsCallback()
				if cbErr == nil {
					retryCfg := *cfg
					retryCfg.HostKeyCallback = newCb
					retryClient, retryErr := ssh.Dial("tcp", addr, &retryCfg)
					if retryErr != nil {
						// The host key was right and the login was not, which
						// trusting the host again does nothing about.
						if authenticationRefused(retryErr) {
							return nil, connectionFailed(server, addr, retryErr)
						}
						return nil, classified(ClassHostKey, "[%s] connected but failed to establish session after registering host key (%s): %w\n  → Try again, or manually: homebutler trust %s", server.Name, addr, retryErr, server.Name)
					}
					return retryClient, nil
				}
			}
			return nil, tofuFailureError(server, addr, tofuErr)
		}
		return nil, connectionFailed(server, addr, err)
	}

	return client, nil
}

// connectionFailed is an SSH connection that ended for a reason other than the
// host key.
func connectionFailed(server *config.ServerConfig, addr string, err error) error {
	class := ClassUnreachable
	if authenticationRefused(err) {
		class = ClassAuthentication
	}
	return classified(class, "[%s] SSH connection failed (%s): %w\n  → Check: server online? correct host/port? firewall rules?\n  → Config: %s", server.Name, addr, err, configLocation(server))
}

// authenticationRefused says whether the server answered and refused the
// credentials. x/crypto reports that in the message rather than a distinct
// type, and the difference matters to anything downstream: one is a machine
// that is down, the other is a machine that is up and said no.
func authenticationRefused(err error) bool {
	return strings.Contains(err.Error(), "unable to authenticate")
}

// CheckLogin signs in to server the way every command does and returns the
// version of the homebutler a command would run there, or "" when there is
// none. It changes nothing on the server. Host keys are treated as on any
// connection: a password is not sent to a host that is not trusted yet, and
// with a key the host is recorded on first use.
func CheckLogin(server *config.ServerConfig) (version string, err error) {
	client, err := connect(server)
	if err != nil {
		return "", err
	}
	defer client.Close()

	bin, err := quotePath(server.SSHBinPath())
	if err != nil {
		return "", err
	}
	version, err = versionFrom(client, remotePATH+bin+" version")
	if err != nil {
		return "", nil // signed in, and no homebutler answered
	}
	return version, nil
}

// LocalVersion is the version of the binary doing the asking, set by cmd at
// startup. It is only used to explain a version mismatch, so an empty value
// makes the explanation shorter rather than breaking anything.
var LocalVersion string

// remoteVersionVia asks the far side what it is running, on the connection that
// is already open. It is called only when a command has already failed, so it
// adds a round trip to the failure path and to nothing else.
func remoteVersionVia(client *ssh.Client, server *config.ServerConfig) string {
	version, err := remoteGetVersion(client, server)
	if err != nil {
		return ""
	}
	return version
}

// unknownFlag is homebutler refusing a flag its release does not define:
// cobra's error as main prints it, at the start of a line. Unanchored, a
// cobra error from docker quoted inside `failed to restart web: …` read as an
// old homebutler.
var unknownFlag = regexp.MustCompile(`(?m)^error: unknown flag: (--\S+)`)

// remoteCommandError explains a command the far side refused.
//
// "unknown command" almost always means the homebutler over there is older
// than the one asking. Saying "check if homebutler is installed" sends someone
// to verify a thing that is already true, while the thing that is not — that
// it is four releases behind — goes unmentioned. This is easy to walk into:
// the commands that existed back then still work, so the setup looks correct
// until the first one that did not.
func remoteCommandError(server *config.ServerConfig, remoteVersion string, args []string, out []byte, err error) error {
	text := strings.TrimSpace(string(out))

	if strings.Contains(text, "unknown command") && remoteVersion != "" {
		command := "that command"
		if len(args) > 0 {
			command = "`" + strings.Join(args[:1], " ") + "`"
		}
		hint := "  → Bring them level: homebutler upgrade"
		if LocalVersion != "" {
			hint = fmt.Sprintf("  → This one is %s. Bring them level: homebutler upgrade", LocalVersion)
		}
		return classified(ClassRemote, "[%s] the homebutler on %s is %s, and does not have %s\n%s",
			server.Name, server.Name, remoteVersion, command, hint)
	}

	// The same gap one flag at a time: an argument a newer client forwards
	// with a flag the remote's release does not have yet. The flag is refused
	// before the command runs, so nothing on the remote has changed.
	if m := unknownFlag.FindStringSubmatch(text); m != nil && remoteVersion != "" {
		command := "command"
		if len(args) > 0 {
			command = "`" + args[0] + "`"
		}
		hint := "  → Bring them level: homebutler upgrade"
		if LocalVersion != "" {
			hint = fmt.Sprintf("  → This one is %s. Bring them level: homebutler upgrade", LocalVersion)
		}
		return classified(ClassRemote, "[%s] the homebutler on %s is %s, and its %s does not have %s\n%s",
			server.Name, server.Name, remoteVersion, command, m[1], hint)
	}

	// 127 is the server's shell not finding homebutler, and 126 is it finding
	// one it cannot run, such as a build for another processor. Any other
	// status came from a homebutler that ran, and pointing at the install sent
	// people to put it there again over a mistyped container name.
	hint := ""
	if status := exitStatus(err); status == 126 || status == 127 {
		hint = "\n  → Check if homebutler is installed on the remote server: homebutler deploy --server " + quoteLiteral(server.Name)
		if server.BinPath != "" {
			// deploy does not install to bin, so it is not the answer here.
			hint = fmt.Sprintf("\n  → bin is %q for this server. Check it in %s", server.BinPath, configLocation(server))
		}
	} else if before, reason := SplitReason(out); reason != "" && len(bytes.TrimSpace(before)) == 0 {
		return classified(ClassRemote, "[%s] %s", server.Name, reason)
	}
	return classified(ClassRemote, "[%s] remote command failed: %w\n  → Output: %s%s", server.Name, err, text, hint)
}

// exitStatus is the status a remote command exited with, or -1 when err is not
// about one.
func exitStatus(err error) int {
	var exit interface{ ExitStatus() int }
	if errors.As(err, &exit) {
		return exit.ExitStatus()
	}
	return -1
}

// knownHostsPath returns the path to ~/.ssh/known_hosts.
func knownHostsPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot determine home directory: %w", err)
	}
	return filepath.Join(home, ".ssh", "known_hosts"), nil
}

// newKnownHostsCallback returns an ssh.HostKeyCallback that verifies against known_hosts.
func newKnownHostsCallback() (ssh.HostKeyCallback, error) {
	path, err := knownHostsPath()
	if err != nil {
		return nil, err
	}
	// Ensure ~/.ssh directory exists
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, fmt.Errorf("cannot create ~/.ssh directory: %w", err)
	}
	// Create known_hosts if it doesn't exist
	if _, err := os.Stat(path); os.IsNotExist(err) {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0600)
		if err != nil {
			return nil, fmt.Errorf("cannot create known_hosts: %w", err)
		}
		f.Close()
	}
	cb, err := loadKnownHosts(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read known_hosts: %w", err)
	}
	return cb, nil
}

// tofuConnect performs Trust On First Use: connects to get the host key,
// then adds it to known_hosts automatically.
func tofuConnect(addr string, cfg *ssh.ClientConfig) error {
	path, err := knownHostsPath()
	if err != nil {
		return err
	}

	// The probe carries no credentials. A host key arrives during the key
	// exchange, before authentication, so nothing has to be offered to read
	// it — and this connection is to a machine homebutler has decided nothing
	// about yet. Copying the whole config here meant the password was sent to
	// whatever answered at that address: a config pointed at the wrong host,
	// by a typo or by someone who could edit it, gave the password away before
	// the host key was so much as written down.
	var hostKey ssh.PublicKey
	captureCfg := *cfg
	captureCfg.Auth = nil
	captureCfg.HostKeyCallback = func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		hostKey = key
		return nil
	}

	client, err := ssh.Dial("tcp", addr, &captureCfg)
	if err == nil {
		client.Close()
	}

	// Without credentials the handshake is expected to end at authentication.
	// The key exchange came first, so the failure says nothing about whether
	// the host key was read: only whether hostKey is set does.
	if hostKey == nil {
		return &tofuDialError{err: err}
	}

	fingerprint := ssh.FingerprintSHA256(hostKey)
	fmt.Fprintf(os.Stderr, "[%s] trusting new SSH host key for %s: %s\n", addr, addr, fingerprint)

	// Write to known_hosts
	line := knownhosts.Line([]string{addr}, hostKey)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("cannot write known_hosts: %w", err)
	}
	defer f.Close()
	if _, err := fmt.Fprintln(f, line); err != nil {
		return err
	}

	return nil
}

// TrustServer connects to a server, displays its host key fingerprint,
// and adds it to known_hosts if the user confirms.
//
// With replace, the entries already recorded for the server's address are
// dropped in the same write that adds the new one, and not before. --reset is
// run when a host key has changed, and someone who reads the new fingerprint
// and answers no must still have the old key standing between them and
// whatever is answering: an address with no entry is trusted on first use by
// the next key-authenticated connection.
func TrustServer(server *config.ServerConfig, replace bool, confirm func(fingerprint string) bool) error {
	// Said early rather than after a round trip: a server with no usable
	// credential cannot be connected to once it is trusted, so there is no
	// point recording its key.
	if server.UseKeyAuth() {
		if _, err := loadKey(server.KeyFile); err != nil {
			return fmt.Errorf("load SSH key: %w", err)
		}
	} else if server.Password == "" {
		return fmt.Errorf("password auth selected but no password configured for %s", server.Name)
	}

	addr := fmt.Sprintf("%s:%d", server.Host, server.SSHPort())
	var serverKey ssh.PublicKey

	// Connect with a callback that captures the host key but always fails, so
	// we can show the fingerprint before committing.
	//
	// It carries no credentials. The key exchange comes before authentication
	// and the callback stops the handshake there, so nothing is offered to a
	// host that is, by definition, not trusted yet — the checks above are for
	// saying early that the credential is missing, not for using it here.
	captureCfg := &ssh.ClientConfig{
		User: server.SSHUser(),
		HostKeyCallback: func(hostname string, remote net.Addr, key ssh.PublicKey) error {
			serverKey = key
			return fmt.Errorf("key captured") // intentional: we just want the key
		},
		Timeout: dialTimeout,
	}

	ssh.Dial("tcp", addr, captureCfg) // expected to fail
	if serverKey == nil {
		return fmt.Errorf("could not retrieve host key from %s (%s)", server.Name, addr)
	}

	fingerprint := ssh.FingerprintSHA256(serverKey)
	if !confirm(fingerprint) {
		return fmt.Errorf("trust cancelled by user")
	}

	khPath, err := knownHostsPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(khPath), 0700); err != nil {
		return fmt.Errorf("cannot create ~/.ssh directory: %w", err)
	}

	normalized := knownhosts.Normalize(addr)
	line := knownhosts.Line([]string{normalized}, serverKey)
	if replace {
		return replaceHostKeys(khPath, server.Name, addr, serverKey, line)
	}

	f, err := os.OpenFile(khPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("cannot write to known_hosts: %w", err)
	}
	defer f.Close()

	if _, err := fmt.Fprintln(f, line); err != nil {
		return fmt.Errorf("failed to write known_hosts entry: %w", err)
	}

	return nil
}

// StillTrustedError is returned by a replacing TrustServer that wrote the new
// key but left lines in known_hosts that still accept a different key for the
// server. They are wildcard or negated patterns, which name more than this one
// host, so they are not rewritten on anyone's behalf; saying "replaced" while
// one of them still accepts the old key would be the reassurance --reset is
// run for, given falsely.
type StillTrustedError struct {
	Server string
	Lines  []string
}

func (e *StillTrustedError) Error() string {
	return fmt.Sprintf("the new host key for %s was recorded, but known_hosts still accepts another key for it through %d line(s) that --reset does not rewrite:\n  %s\n  → Remove or narrow those lines by hand",
		e.Server, len(e.Lines), strings.Join(e.Lines, "\n  "))
}

// replaceHostKeys rewrites known_hosts with every entry for addr dropped and
// line added, and swaps it in with one rename, so the file on disk never holds
// neither the old key nor the new one.
func replaceHostKeys(khPath, name, addr string, newKey ssh.PublicKey, line string) error {
	target, err := knownHostsTarget(khPath)
	if err != nil {
		return err
	}

	data, err := os.ReadFile(target)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("cannot read known_hosts: %w", err)
	}
	mode := os.FileMode(0600)
	if info, statErr := os.Stat(target); statErr == nil {
		mode = info.Mode().Perm()
	}

	// A line nothing can parse is reported here, against the file and line
	// number someone can open and fix. Found later, in the rewritten copy, it
	// named a temporary file that was already gone and counted only the lines
	// that had been kept.
	if len(data) > 0 {
		if _, err := loadKnownHosts(target); err != nil {
			return fmt.Errorf("cannot read known_hosts: %w", err)
		}
	}

	kept := withoutHostKeys(string(data), knownhosts.Normalize(addr))
	if kept != "" && !strings.HasSuffix(kept, "\n") {
		kept += "\n"
	}

	tmp, err := os.CreateTemp(filepath.Dir(target), ".known_hosts.homebutler-*")
	if err != nil {
		return fmt.Errorf("cannot write to known_hosts: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // nothing left to remove once the rename is done

	_, writeErr := tmp.WriteString(kept + line + "\n")
	if writeErr == nil {
		writeErr = tmp.Chmod(mode)
	}
	if closeErr := tmp.Close(); writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		return fmt.Errorf("failed to write known_hosts entry: %w", writeErr)
	}

	// Asked of the file about to be swapped in, with the same matcher a
	// connection uses, so a pattern line is judged by the rules that will
	// actually be applied to it rather than by a second reading of them.
	stale, err := linesStillTrusting(tmpName, kept, addr, newKey)
	if err != nil {
		// Only the temporary copy is involved, and it is removed on return,
		// so its name is no use to anyone; the real file is what to name.
		return fmt.Errorf("could not read the rewritten copy of %s back, so it was not replaced", target)
	}
	if err := os.Rename(tmpName, target); err != nil {
		return fmt.Errorf("failed to write known_hosts entry: %w", err)
	}
	if len(stale) > 0 {
		return &StillTrustedError{Server: name, Lines: stale}
	}
	return nil
}

// knownHostsTarget is the file a rewrite of khPath should replace. A
// known_hosts that is a symlink, into a dotfiles checkout say, stays one: the
// file it points at is the one rewritten, including when that file does not
// exist yet. Renaming over the link itself would quietly turn it into a
// regular file.
func knownHostsTarget(khPath string) (string, error) {
	target, err := filepath.EvalSymlinks(khPath)
	if err == nil {
		return target, nil
	}
	if !os.IsNotExist(err) {
		return "", fmt.Errorf("cannot read known_hosts: %w", err)
	}

	// Something on the way does not exist. Follow the links by hand to the
	// first name that is not one, which is where the file belongs.
	target = khPath
	end := false
	for range 40 {
		info, lerr := os.Lstat(target)
		if os.IsNotExist(lerr) {
			end = true
			break
		}
		if lerr != nil {
			return "", fmt.Errorf("cannot read known_hosts: %w", lerr)
		}
		if info.Mode()&os.ModeSymlink == 0 {
			return target, nil
		}
		link, rerr := os.Readlink(target)
		if rerr != nil {
			return "", fmt.Errorf("cannot read known_hosts: %w", rerr)
		}
		if !filepath.IsAbs(link) {
			link = filepath.Join(filepath.Dir(target), link)
		}
		target = link
	}
	// Out of hops, target is still a link, and renaming over it would turn
	// one link in the chain into a regular file.
	if !end {
		return "", fmt.Errorf("%s is a chain of more than 40 symlinks; it was left as it was", khPath)
	}
	if target == khPath {
		return khPath, nil
	}
	if _, err := os.Stat(filepath.Dir(target)); err != nil {
		return "", fmt.Errorf("%s is a symlink to %s, and that directory cannot be written to: %w", khPath, target, err)
	}
	return target, nil
}

// linesStillTrusting returns the lines of kept, the content written to path,
// that make known_hosts accept a key other than newKey for addr.
func linesStillTrusting(path, kept, addr string, newKey ssh.PublicKey) ([]string, error) {
	cb, err := loadKnownHosts(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read known_hosts back: %w", err)
	}
	// Only the hostname is consulted when one is given; the remote address
	// just has to be well formed.
	remoteAddr := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 22}

	var stale []string
	for _, line := range strings.Split(kept, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		marker, _, key, _, _, err := ssh.ParseKnownHosts([]byte(trimmed))
		if err != nil || marker != "" || bytes.Equal(key.Marshal(), newKey.Marshal()) {
			continue
		}
		// The whole file accepting the key does not say this line is why:
		// another line may hold the same key. Asking the line alone does,
		// and asking the whole file first keeps an @revoked line in charge.
		if cb(addr, remoteAddr, key) != nil {
			continue
		}
		alone, err := lineAccepts(filepath.Dir(path), trimmed, addr, remoteAddr, key)
		if err != nil {
			return nil, err
		}
		if alone {
			stale = append(stale, trimmed)
		}
	}
	return stale, nil
}

// lineAccepts says whether a known_hosts holding only line accepts key for
// addr. knownhosts reads files only, so the line gets one of its own.
func lineAccepts(dir, line, addr string, remoteAddr net.Addr, key ssh.PublicKey) (bool, error) {
	f, err := os.CreateTemp(dir, ".known_hosts.homebutler-line-*")
	if err != nil {
		return false, fmt.Errorf("failed to read known_hosts back: %w", err)
	}
	defer os.Remove(f.Name())
	_, werr := f.WriteString(line + "\n")
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return false, fmt.Errorf("failed to read known_hosts back: %w", werr)
	}
	cb, err := loadKnownHosts(f.Name())
	if err != nil {
		return false, fmt.Errorf("failed to read known_hosts back: %w", err)
	}
	return cb(addr, remoteAddr, key) == nil, nil
}

// withoutHostKeys returns known_hosts content with every entry for addr
// (already normalized) removed: written plainly, bracketed with the default
// port, or hashed. Comments, blank lines, @revoked and @cert-authority lines,
// and lines it cannot read as an entry are kept as they were, and so are
// wildcard patterns, which name more than this host.
func withoutHostKeys(data, addr string) string {
	var kept []string
	for _, line := range strings.Split(data, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "@") {
			kept = append(kept, line)
			continue
		}
		// known_hosts format: host[,host...] keytype base64key
		fields := strings.Fields(trimmed)
		if len(fields) < 2 {
			kept = append(kept, line)
			continue
		}
		match, negated := false, false
		for _, h := range strings.Split(fields[0], ",") {
			if strings.HasPrefix(h, "!") {
				if hostEntryMatches(h[1:], addr) {
					negated = true
				}
				continue
			}
			if hostEntryMatches(h, addr) {
				match = true
			}
		}
		// A line that excludes this host does not apply to it, whatever else
		// it names.
		if !match || negated {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}

// hostEntryMatches says whether one host entry from a known_hosts line names
// addr exactly. [host]:22 is the same host as host, and a hashed entry is
// matched the way OpenSSH and x/crypto match it: HMAC-SHA1 of the normalized
// address under the entry's salt.
func hostEntryMatches(entry, addr string) bool {
	if strings.HasPrefix(entry, "|1|") {
		parts := strings.Split(entry, "|")
		if len(parts) != 4 {
			return false
		}
		salt, err := base64.StdEncoding.DecodeString(parts[2])
		if err != nil {
			return false
		}
		want, err := base64.StdEncoding.DecodeString(parts[3])
		if err != nil {
			return false
		}
		mac := hmac.New(sha1.New, salt)
		mac.Write([]byte(addr))
		return hmac.Equal(mac.Sum(nil), want)
	}
	return knownhosts.Normalize(entry) == addr
}

func loadKey(keyFile string) (ssh.Signer, error) {
	if keyFile == "" {
		// Try default key locations
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("cannot determine home directory: %w", err)
		}
		defaults := []string{
			filepath.Join(home, ".ssh", "id_ed25519"),
			filepath.Join(home, ".ssh", "id_rsa"),
		}
		for _, path := range defaults {
			if signer, err := readKey(path); err == nil {
				return signer, nil
			}
		}
		return nil, fmt.Errorf("no SSH key found (tried ~/.ssh/id_ed25519, ~/.ssh/id_rsa). Specify key path in config or use auth: password")
	}

	return readKey(expandKeyHome(keyFile))
}

// expandKeyHome resolves a key path that starts at the home directory. On
// Windows that is written ~\.ssh\id_ed25519 as often as ~/.ssh/id_ed25519,
// and config validate already accepted both, so a key it passed could not be
// opened when connecting.
func expandKeyHome(keyFile string) string {
	rest, ok := strings.CutPrefix(keyFile, "~/")
	if !ok && filepath.Separator == '\\' {
		rest, ok = strings.CutPrefix(keyFile, `~\`)
	}
	if !ok {
		return keyFile
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return keyFile
	}
	return filepath.Join(home, rest)
}

func readKey(path string) (ssh.Signer, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ssh.ParsePrivateKey(data)
}

// tofuDialError marks a TOFU failure whose cause was the SSH connection itself
// (network or authentication) rather than host key registration.
type tofuDialError struct{ err error }

func (e *tofuDialError) Error() string { return e.err.Error() }
func (e *tofuDialError) Unwrap() error { return e.err }

// tofuFailureError builds the error returned when TOFU auto-registration fails.
func tofuFailureError(server *config.ServerConfig, addr string, tofuErr error) error {
	connHint := fmt.Sprintf("→ Check SSH connectivity: ssh %s@%s -p %d",
		server.SSHUser(), server.Host, server.SSHPort())

	// The connection itself failed, so the host key never came into play.
	// Pointing at `homebutler trust` here would send the user down the wrong path.
	var dialErr *tofuDialError
	if errors.As(tofuErr, &dialErr) {
		// The connection never got as far as a host key, so this is the host
		// being unreachable rather than a trust problem.
		return classified(ClassUnreachable, "[%s] SSH connection failed while registering a new host key (%s): %w\n  %s",
			server.Name, addr, tofuErr, connHint)
	}

	// known_hosts could not be written because the filesystem holding it is
	// read-only — which is how the container image mounts ~/.ssh, on purpose.
	// "Register manually" is not something that can be done from in there: the
	// same command hits the same read-only file. The way out is to trust the
	// host where the key lives and restart the container, which is what
	// docs/docker.md says.
	if errors.Is(tofuErr, syscall.EROFS) {
		return classified(ClassHostKey, "[%s] the host key for %s is new, and ~/.ssh/known_hosts is read-only here: %w\n"+
			"  → Trust it where the key lives, then restart this container: homebutler trust %s",
			server.Name, addr, tofuErr, server.Name)
	}

	return classified(ClassHostKey, "[%s] failed to auto-register host key for %s: %w\n  → Register manually: homebutler trust %s\n  %s",
		server.Name, addr, tofuErr, server.Name, connHint)
}
