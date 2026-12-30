package config

import (
	"cmp"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/backup"
	"github.com/Higangssh/homebutler/internal/notify"
	"github.com/Higangssh/homebutler/internal/proxmox"
	"github.com/Higangssh/homebutler/internal/watch"
	"gopkg.in/yaml.v3"
)

type Config struct {
	Path      string                `yaml:"-"` // resolved config file path (not serialized)
	Source    Source                `yaml:"-"` // the rule that chose Path, where the caller knows it
	Servers   []ServerConfig        `yaml:"servers"`
	Proxmox   []ProxmoxConfig       `yaml:"proxmox,omitempty"`
	Wake      []WakeTarget          `yaml:"wake,omitempty"`
	Alerts    AlertConfig           `yaml:"alerts"`
	Notify    notify.ProviderConfig `yaml:"notify,omitempty"`
	Watch     WatchRuntimeConfig    `yaml:"watch,omitempty"`
	Backup    BackupConfig          `yaml:"backup,omitempty"`
	BackupDir string                `yaml:"backup_dir,omitempty"`
	Web       WebConfig             `yaml:"web,omitempty"`
	Chat      ChatConfig            `yaml:"chat,omitempty"`
	MCP       *MCPConfig            `yaml:"mcp,omitempty"` // nil when the file has no mcp key

	// Certificates lists host:port TLS endpoints whose certificate doctor
	// reads for expiry and name. Proxmox endpoints are checked without being
	// listed here.
	Certificates []string     `yaml:"certificates,omitempty"`
	Doctor       DoctorConfig `yaml:"doctor,omitempty"`

	// wanted is the file that was chosen, kept when there is none there yet and
	// Path is empty. See File.
	wanted string
}

// CertificateEndpoint splits one entry of the certificates list into the name
// to connect to and the port. A bare host means 443, because that is what
// someone writing "home.example.com" means; anything else that is not
// host:port is refused rather than guessed at.
func CertificateEndpoint(entry string) (host, port string, err error) {
	entry = strings.TrimSpace(entry)
	if entry == "" {
		return "", "", fmt.Errorf("empty certificate endpoint")
	}
	if strings.Contains(entry, "://") || strings.Contains(entry, "/") {
		return "", "", fmt.Errorf("%q is a URL, not host:port", entry)
	}
	host, port, err = net.SplitHostPort(entry)
	if err != nil {
		bracketed := strings.HasPrefix(entry, "[") && strings.HasSuffix(entry, "]")
		if strings.Contains(entry, ":") && !bracketed {
			return "", "", fmt.Errorf("%q is not host:port", entry)
		}
		host, port = strings.Trim(entry, "[]"), "443"
	}
	if host == "" {
		return "", "", fmt.Errorf("%q has no host", entry)
	}
	if MetadataHost(host) {
		return "", "", fmt.Errorf("%q is a link-local or cloud metadata address, which doctor does not read", entry)
	}
	n, perr := strconv.Atoi(port)
	if perr != nil || n < 1 || n > 65535 {
		return "", "", fmt.Errorf("%q has port %q, which is not 1-65535", entry, port)
	}
	return host, port, nil
}

// metadataNames are the names cloud providers give their metadata service.
var metadataNames = map[string]bool{
	"metadata":                   true,
	"metadata.google.internal":   true,
	"instance-data":              true,
	"instance-data.ec2.internal": true,
}

// MetadataHost reports a host doctor will not dial for a certificate: a
// link-local address, where cloud metadata services answer, or one of their
// names. A certificate check against those reads nothing anyone asked about,
// and the answer — up, down, not TLS — is a way to learn what answers there.
// Loopback and private addresses are fine: a reverse proxy on this machine or
// the LAN is what the check is for.
func MetadataHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.Trim(host, "[]"), "."))
	if metadataNames[h] {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return MetadataIP(ip)
	}
	return false
}

// MetadataIP reports a link-local address, or AWS's IPv6 metadata address,
// which is not link-local.
func MetadataIP(ip net.IP) bool {
	return ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.Equal(net.ParseIP("fd00:ec2::254"))
}

// DoctorConfig holds settings for checks doctor runs.
type DoctorConfig struct {
	ImageUpdates ImageUpdatesConfig `yaml:"image_updates,omitempty"`
	// AcceptedPorts lists ports that are meant to listen on every interface,
	// such as "8080/tcp", so doctor warns only about the others.
	AcceptedPorts PortList `yaml:"accepted_ports,omitempty"`
}

// PortList is a list of ports that may also be written as the one port it
// holds. As a plain list, `accepted_ports: 8080/tcp` did not load, and with it
// no command did, the watch service included.
type PortList []string

func (l *PortList) UnmarshalYAML(node *yaml.Node) error {
	entries := []*yaml.Node{node}
	if node.Kind == yaml.SequenceNode {
		entries = node.Content
	}
	out := make(PortList, 0, len(entries))
	for _, e := range entries {
		if e.Kind == yaml.AliasNode {
			e = e.Alias
		}
		if e.Kind != yaml.ScalarNode {
			return fmt.Errorf("line %d: doctor.accepted_ports takes ports, one per entry; write\n  accepted_ports: [8080/tcp, 443/tcp]", e.Line)
		}
		out = append(out, e.Value)
	}
	*l = out
	return nil
}

// AcceptedPort reads one entry of doctor.accepted_ports as port and protocol,
// such as "8080/tcp". A bare number means TCP, as it does in a Compose ports:
// line. UDP is refused rather than taken: doctor does not look at UDP ports,
// and an entry that can never match would read as one that does something.
func AcceptedPort(entry string) (string, error) {
	number, protocol, given := strings.Cut(strings.TrimSpace(entry), "/")
	if given && !strings.EqualFold(protocol, "tcp") {
		if strings.EqualFold(protocol, "udp") {
			return "", fmt.Errorf("%q is a UDP port, and doctor looks only at TCP ports", entry)
		}
		return "", fmt.Errorf("%q is not a port such as 8080 or 8080/tcp", entry)
	}
	n, err := strconv.Atoi(number)
	if err != nil || strconv.Itoa(n) != number {
		return "", fmt.Errorf("%q is not a port such as 8080 or 8080/tcp", entry)
	}
	if n < 1 || n > 65535 {
		return "", fmt.Errorf("%q is not between 1 and 65535", entry)
	}
	return number + "/tcp", nil
}

// Accepted is accepted_ports as port and protocol. The errors are the entries
// that could not be read, which accept nothing.
func (c DoctorConfig) Accepted() (accepted map[string]bool, unread []error) {
	accepted = map[string]bool{}
	for _, entry := range c.AcceptedPorts {
		port, err := AcceptedPort(entry)
		if err != nil {
			unread = append(unread, err)
			continue
		}
		accepted[port] = true
	}
	return accepted, unread
}

// ImageUpdatesConfig controls the doctor check that asks registries, from the
// machine it runs on, which digest each running image's tag names now.
type ImageUpdatesConfig struct {
	// Enabled is a pointer so that leaving it out keeps the check on, and
	// `enabled: false` is the way to keep doctor off the network.
	Enabled *bool `yaml:"enabled,omitempty"`
	// CacheTTL is how long a registry's answer is reused, as a Go duration.
	CacheTTL string `yaml:"cache_ttl,omitempty"`
}

// DefaultImageUpdatesTTL is how long a registry's answer is reused when
// cache_ttl is not set. Docker Hub counts anonymous requests over six hours.
const DefaultImageUpdatesTTL = 6 * time.Hour

// The range cache_ttl is held to. Under five minutes, a dashboard polling
// doctor asks Docker Hub about every tag often enough to meet its limit;
// past a week, an answer is old enough that saying it is misleading.
const (
	MinImageUpdatesTTL = 5 * time.Minute
	MaxImageUpdatesTTL = 7 * 24 * time.Hour
)

// UnmarshalYAML refuses `image_updates: false` with a sentence that says
// what to write instead. yaml's own message names a Go type, and the
// spelling is the one a person reaches for first.
func (c *ImageUpdatesConfig) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		what := "a list"
		if node.Kind == yaml.ScalarNode {
			what = fmt.Sprintf("%q", node.Value)
		}
		return fmt.Errorf("line %d: doctor.image_updates is a section, not %s; to turn the check off write\n  image_updates:\n    enabled: false", node.Line, what)
	}
	type plain ImageUpdatesConfig
	var p plain
	if err := node.Decode(&p); err != nil {
		return err
	}
	*c = ImageUpdatesConfig(p)
	return nil
}

// On reports whether doctor asks registries about running images.
func (c ImageUpdatesConfig) On() bool {
	return c.Enabled == nil || *c.Enabled
}

// TTL returns cache_ttl held to MinImageUpdatesTTL..MaxImageUpdatesTTL, or
// the default when it is unset or unreadable. Validation reports a malformed
// or out-of-range value; the check still runs on what this returns.
func (c ImageUpdatesConfig) TTL() time.Duration {
	if c.CacheTTL == "" {
		return DefaultImageUpdatesTTL
	}
	d, err := time.ParseDuration(c.CacheTTL)
	if err != nil || d <= 0 {
		return DefaultImageUpdatesTTL
	}
	return min(max(d, MinImageUpdatesTTL), MaxImageUpdatesTTL)
}

// WebConfig holds what the dashboard needs that cannot be passed on a command
// line.
type WebConfig struct {
	// Token authenticates the dashboard's API. It lives here rather than in a
	// flag because --token is visible in ps to every user on the machine, and
	// a supervised dashboard would have to keep it in a unit file that is not
	// ours to protect. The secret tag is what makes the 0600 check apply to a
	// config that holds one.
	Token string `yaml:"token,omitempty" json:"-" secret:"true"`
}

type WatchRuntimeConfig struct {
	Notify    watch.NotifySettings  `yaml:"notify,omitempty"`
	Flapping  watch.FlappingConfig  `yaml:"flapping,omitempty"`
	Retention watch.RetentionConfig `yaml:"retention,omitempty"`
}

// watchRuntimeYAML is the decode target for WatchRuntimeConfig. It carries the
// canonical nested shape plus the flat keys, as pointers so that "absent" and
// "set to the zero value" stay distinguishable.
type watchRuntimeYAML struct {
	Notify    watch.NotifySettings  `yaml:"notify,omitempty"`
	Flapping  watch.FlappingConfig  `yaml:"flapping,omitempty"`
	Retention watch.RetentionConfig `yaml:"retention,omitempty"`

	Enabled    *bool   `yaml:"enabled,omitempty"`
	NotifyOn   *string `yaml:"notify_on,omitempty"`
	OnIncident *bool   `yaml:"on_incident,omitempty"`
	OnFlapping *bool   `yaml:"on_flapping,omitempty"`
	Cooldown   *string `yaml:"cooldown,omitempty"`
}

// UnmarshalYAML accepts both spellings of the watch notification settings:
//
//	watch:            # canonical
//	  notify:
//	    enabled: true
//
//	watch:            # flat, as the README documented it
//	  enabled: true
//
// The flat keys were never part of the schema, so a config copied from the
// README parsed without complaint and then ran with notifications off — the
// same symptom as #31, from a different cause. Correcting only the docs would
// have left those configs silently broken, so both spellings are read.
//
// A file containing both forms gets the nested block; the flat keys are a
// compatibility path, not an override.
func (w *WatchRuntimeConfig) UnmarshalYAML(node *yaml.Node) error {
	// Seeded with the current value so that defaults applied before decoding
	// survive keys the file does not mention.
	//
	// notify_on is the exception. The default mode is also carried by the
	// default booleans, and a seeded notify_on would outrank an on_incident or
	// on_flapping the file sets: `on_incident: true` on its own read as
	// notify_on "flapping", and a single crash was never sent. Left empty, the
	// file's notify_on wins when it has one, and otherwise the mode is derived
	// from the booleans, defaults included.
	seed := w.Notify
	seed.NotifyOn = ""
	raw := watchRuntimeYAML{Notify: seed, Flapping: w.Flapping, Retention: w.Retention}
	if err := node.Decode(&raw); err != nil {
		return err
	}
	w.Flapping = raw.Flapping
	w.Retention = raw.Retention

	w.Notify = raw.Notify
	if !hasMappingKey(node, "notify") {
		applyFlatNotify(&w.Notify, &raw)
	}

	// Derived here and not only in Load, so that config validate reads the
	// mode watch will act on. An explicit notify_on is kept as written,
	// unknown values included, for validate to report.
	if w.Notify.NotifyOn == "" {
		w.Notify.Normalize()
	}
	return nil
}

// applyFlatNotify copies the flat watch.* keys the file sets onto n.
func applyFlatNotify(n *watch.NotifySettings, raw *watchRuntimeYAML) {
	if raw.Enabled != nil {
		n.Enabled = *raw.Enabled
	}
	if raw.NotifyOn != nil {
		n.NotifyOn = *raw.NotifyOn
	}
	if raw.OnIncident != nil {
		n.OnIncident = *raw.OnIncident
	}
	if raw.OnFlapping != nil {
		n.OnFlapping = *raw.OnFlapping
	}
	if raw.Cooldown != nil {
		n.Cooldown = *raw.Cooldown
	}
}

// hasMappingKey reports whether a YAML mapping contains the given key.
func hasMappingKey(node *yaml.Node, key string) bool {
	if node == nil || node.Kind != yaml.MappingNode {
		return false
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return true
		}
	}
	return false
}

// BackupConfig groups everything about where backups go and how many are kept.
//
// `backup: dir:` is the spelling docs/backup.md has documented all along, and
// the schema only ever had the top-level `backup_dir`. A config copied from the
// documentation parsed without complaint and then wrote to the home directory,
// so an operator pointing backups at a NAS got neither the destination they
// asked for nor any indication they had not. Both spellings are read; the
// nested one wins.
type BackupConfig struct {
	Dir       string                 `yaml:"dir,omitempty"`
	Retention backup.RetentionConfig `yaml:"retention,omitempty"`
	// Pause is whether containers are paused while their data is copied. Unset
	// is yes.
	Pause *bool `yaml:"pause,omitempty"`
	// MaxPause is how long the containers of an app are paused at most, as a
	// duration. Unset is backup.DefaultMaxPause, and 0 has no limit.
	MaxPause string `yaml:"max_pause,omitempty"`
	// AlertAfter is how old the newest backup may get before watch start tells
	// the notification channels, such as 26h or 8d. Unset, nobody is told
	// about backups.
	AlertAfter string `yaml:"alert_after,omitempty"`
}

// BackupAlertAfter is AlertAfter as a duration, or 0 when nobody is to be told.
// It takes whole days besides what a duration does, because a weekly backup is
// not thought of in hours.
func (c *Config) BackupAlertAfter() (time.Duration, error) {
	if c == nil || strings.TrimSpace(c.Backup.AlertAfter) == "" {
		return 0, nil
	}
	s := strings.TrimSpace(c.Backup.AlertAfter)
	d, err := time.ParseDuration(s)
	if days, ok := strings.CutSuffix(s, "d"); ok {
		var n uint64
		n, err = strconv.ParseUint(days, 10, 16) // more would not fit a duration
		d = time.Duration(n) * 24 * time.Hour
	}
	if err != nil {
		return 0, fmt.Errorf("backup.alert_after: %q is not an age", s)
	}
	if d < time.Hour {
		return 0, fmt.Errorf("backup.alert_after: %q is less than an hour, and watch looks once an hour", s)
	}
	return d, nil
}

// BackupMaxPause is how long a backup may pause the containers of an app, or 0
// for as long as it takes. What cannot be read counts as not set: validate says
// so, and a backup that fails for it every night helps nobody.
func (c *Config) BackupMaxPause() time.Duration {
	if c != nil {
		if d, err := time.ParseDuration(strings.TrimSpace(c.Backup.MaxPause)); err == nil && d >= 0 {
			return d
		}
	}
	return backup.DefaultMaxPause
}

// BackupPauses reports whether a backup pauses containers while it copies their
// data, which it does unless the operator said no.
func (c *Config) BackupPauses() bool {
	return c == nil || c.Backup.Pause == nil || *c.Backup.Pause
}

// ResolveBackupRetention returns the configured retention policy, which is
// unlimited unless the operator asked for something narrower.
func (c *Config) ResolveBackupRetention() backup.RetentionConfig {
	if c == nil {
		return backup.RetentionConfig{}
	}
	return c.Backup.Retention
}

// ResolveBackupDir returns the backup directory from config or the default ~/.homebutler/backups/.
func (c *Config) ResolveBackupDir() string {
	if c.Backup.Dir != "" {
		return c.Backup.Dir
	}
	if c.BackupDir != "" {
		return c.BackupDir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".homebutler/backups"
	}
	return filepath.Join(home, ".homebutler", "backups")
}

type ServerConfig struct {
	Name     string `yaml:"name"`
	Host     string `yaml:"host"`
	Local    bool   `yaml:"local,omitempty"`
	User     string `yaml:"user,omitempty"`
	Port     int    `yaml:"port,omitempty"`
	KeyFile  string `yaml:"key,omitempty"`
	Password string `yaml:"password,omitempty" json:"-" secret:"true"`
	AuthMode string `yaml:"auth,omitempty"` // "key" (default) or "password"
	BinPath  string `yaml:"bin,omitempty"`  // remote homebutler path (default: homebutler)

	// configPath is the file this entry was read from, so an SSH failure can
	// point at the file that needs fixing rather than at the default location,
	// which in the container image is not where the config is.
	configPath string

	// origin is who asked for the command about to run there, for the ledger
	// on that server. See WithOrigin.
	origin string
}

// WithOrigin is this server for one command asked for by origin, which the
// homebutler there records the command under. It is ledger.Origin.Encode's
// value; a homebutler too old to know it runs the command all the same.
func (s *ServerConfig) WithOrigin(origin string) *ServerConfig {
	c := *s
	c.origin = origin
	return &c
}

// Origin is what WithOrigin set, or "".
func (s *ServerConfig) Origin() string { return s.origin }

// ConfigPath returns the file this server was read from, or "" for an entry
// that did not come from a file.
func (s *ServerConfig) ConfigPath() string { return s.configPath }

// ProxmoxConfig describes one Proxmox VE API endpoint. It is separate from
// ServerConfig because Proxmox uses its HTTP API rather than SSH.
type ProxmoxConfig struct {
	Name        string `yaml:"name"`
	Host        string `yaml:"host"`
	Port        int    `yaml:"port,omitempty"`
	TokenID     string `yaml:"token_id"`
	Token       string `yaml:"token,omitempty" json:"-" secret:"true"`
	TokenFile   string `yaml:"token_file,omitempty"`
	Fingerprint string `yaml:"fingerprint,omitempty"`
	CAFile      string `yaml:"ca_file,omitempty"`
	Insecure    bool   `yaml:"insecure,omitempty"`
	Timeout     string `yaml:"timeout,omitempty"`

	// ActionTokenID/ActionToken/ActionTokenFile configure an optional second
	// credential used only for guest power actions (start/reboot/shutdown).
	// The credential above stays read-only; if no action credential is
	// configured, guest actions are unavailable rather than falling back to
	// the read credential.
	ActionTokenID   string `yaml:"action_token_id,omitempty"`
	ActionToken     string `yaml:"action_token,omitempty" json:"-" secret:"true"`
	ActionTokenFile string `yaml:"action_token_file,omitempty"`

	// Guests names guests `watch start` expects to stay running on this
	// endpoint. A guest not listed here is observational only: watch never
	// alerts on it, deliberately stopped or not.
	Guests []proxmox.ExpectedGuest `yaml:"guests,omitempty"`
}

// APIPort returns the configured API port or Proxmox's default HTTPS port.
func (p ProxmoxConfig) APIPort() int {
	if p.Port != 0 {
		return p.Port
	}
	return 8006
}

// TimeoutDuration returns the configured timeout or the default 10 seconds.
// Validation reports malformed values before a client is constructed.
func (p ProxmoxConfig) TimeoutDuration() time.Duration {
	if p.Timeout != "" {
		if timeout, err := time.ParseDuration(p.Timeout); err == nil && timeout > 0 {
			return timeout
		}
	}
	return 10 * time.Second
}

// TokenFilePath expands a leading ~/ in the configured token file path.
func (p ProxmoxConfig) TokenFilePath() string {
	return expandHome(p.TokenFile)
}

// TokenValue returns the API token from the configured file or inline value.
// Validation rejects configuring both sources, but the file takes precedence
// here to keep token_file the preferred source for direct callers.
func (p ProxmoxConfig) TokenValue() (string, error) {
	if p.TokenFile == "" {
		if p.Token == "" {
			return "", proxmox.WithFailureClass(proxmox.FailureConfiguration, fmt.Errorf("proxmox token is not configured"))
		}
		return p.Token, nil
	}

	data, err := os.ReadFile(p.TokenFilePath())
	if err != nil {
		return "", proxmox.WithFailureClass(proxmox.FailureAuthentication, fmt.Errorf("read Proxmox token file %s: %w", p.TokenFile, err))
	}
	if token := strings.TrimSpace(string(data)); token != "" {
		return token, nil
	}
	return "", proxmox.WithFailureClass(proxmox.FailureAuthentication, fmt.Errorf("proxmox token file %s is empty", p.TokenFile))
}

// HasActionCredential reports whether an action credential is configured for
// guest power actions. Guest actions are unavailable when this is false;
// there is no fallback to the read credential.
func (p ProxmoxConfig) HasActionCredential() bool {
	return p.ActionTokenID != "" && (p.ActionToken != "" || p.ActionTokenFile != "")
}

// ActionTokenFilePath expands a leading ~/ in the configured action token
// file path.
func (p ProxmoxConfig) ActionTokenFilePath() string {
	return expandHome(p.ActionTokenFile)
}

// ActionTokenValue returns the action API token from the configured file or
// inline value, mirroring TokenValue's file-wins precedence.
func (p ProxmoxConfig) ActionTokenValue() (string, error) {
	if p.ActionTokenFile == "" {
		if p.ActionToken == "" {
			return "", proxmox.WithFailureClass(proxmox.FailureConfiguration, fmt.Errorf("proxmox action token is not configured"))
		}
		return p.ActionToken, nil
	}

	data, err := os.ReadFile(p.ActionTokenFilePath())
	if err != nil {
		return "", proxmox.WithFailureClass(proxmox.FailureAuthentication, fmt.Errorf("read Proxmox action token file %s: %w", p.ActionTokenFile, err))
	}
	if token := strings.TrimSpace(string(data)); token != "" {
		return token, nil
	}
	return "", proxmox.WithFailureClass(proxmox.FailureAuthentication, fmt.Errorf("proxmox action token file %s is empty", p.ActionTokenFile))
}

// ResolveCredential returns the token ID and token value for either the read
// or action credential, wrapping resolution failures the same way across
// every caller. Guest actions never fall back to the read credential: when
// action is true and no action credential is configured, this fails before
// any token is read.
func (p ProxmoxConfig) ResolveCredential(action bool) (tokenID, token string, err error) {
	if !action {
		token, err = p.TokenValue()
		if err != nil {
			return "", "", fmt.Errorf("read token for Proxmox endpoint %q: %w", p.Name, err)
		}
		return p.TokenID, token, nil
	}
	if !p.HasActionCredential() {
		return "", "", proxmox.WithFailureClass(proxmox.FailureConfiguration,
			fmt.Errorf("no action credential configured for Proxmox endpoint %q; guest actions require action_token_id and action_token or action_token_file — see docs/proxmox.md", p.Name))
	}
	token, err = p.ActionTokenValue()
	if err != nil {
		return "", "", fmt.Errorf("read action token for Proxmox endpoint %q: %w", p.Name, err)
	}
	return p.ActionTokenID, token, nil
}

type WakeTarget struct {
	Name      string `yaml:"name"`
	MAC       string `yaml:"mac"`
	Broadcast string `yaml:"ip,omitempty"`
}

type AlertConfig struct {
	CPU    float64 `yaml:"cpu"`
	Memory float64 `yaml:"memory"`
	Disk   float64 `yaml:"disk"`
	// Ignore names containers whose stopping and starting is intended, such
	// as one a cron job stops every night. The watcher reports neither their
	// going down nor their recovery (#338). Every other container is still
	// watched, as before.
	Ignore []string `yaml:"ignore,omitempty"`
	// Sustain is how long CPU, memory or disk has to stay at a new level
	// before it is reported, going up and coming back alike, so one sample
	// from a build does not send a pair of messages. Empty is one minute;
	// "0s" reports every change at once, as before 1.12.
	Sustain string `yaml:"sustain,omitempty"`
}

// DefaultSustain is how long a threshold level has to hold before it is
// reported, when alerts.sustain is not set.
const DefaultSustain = time.Minute

// SustainFor is alerts.sustain with its default applied. A value that does
// not parse, which config validate reports, takes the default.
func (a AlertConfig) SustainFor() time.Duration {
	if strings.TrimSpace(a.Sustain) == "" {
		return DefaultSustain
	}
	d, err := time.ParseDuration(strings.TrimSpace(a.Sustain))
	if err != nil || d < 0 {
		return DefaultSustain
	}
	return d
}

// Source identifies which resolution rule produced the config path.
type Source string

const (
	SourceFlag Source = "flag" // --config
	SourceEnv  Source = "env"  // $HOMEBUTLER_CONFIG
	SourceXDG  Source = "xdg"  // ~/.config/homebutler/config.yaml
	SourceCwd  Source = "cwd"  // ./homebutler.yaml
	SourceNone Source = "none" // nothing found; built-in defaults apply
)

// Describe returns a human-readable form of the rule that produced the path.
func (s Source) Describe() string {
	switch s {
	case SourceFlag:
		return "--config flag"
	case SourceEnv:
		return "$HOMEBUTLER_CONFIG"
	case SourceXDG:
		return "~/.config/homebutler/config.yaml (XDG)"
	case SourceCwd:
		return "./homebutler.yaml"
	default:
		return "no config file found (using defaults)"
	}
}

// ResolveWithSource finds the config file path using the following priority:
//  1. Explicit path (--config flag)
//  2. $HOMEBUTLER_CONFIG environment variable
//  3. ~/.config/homebutler/config.yaml (XDG standard)
//  4. ./homebutler.yaml (current directory)
//
// Returns an empty path and SourceNone if no config file is found (defaults
// will be used). Note that the first two rules do not check that the file
// exists: a path the user named explicitly is returned as-is, so that a
// mistyped one can be reported rather than silently falling through to the
// next rule.
func ResolveWithSource(explicit string) (string, Source) {
	if explicit != "" {
		return explicit, SourceFlag
	}
	if env := os.Getenv("HOMEBUTLER_CONFIG"); env != "" {
		return env, SourceEnv
	}
	if home, err := os.UserHomeDir(); err == nil {
		xdg := filepath.Join(home, ".config", "homebutler", "config.yaml")
		if _, err := os.Stat(xdg); err == nil {
			return xdg, SourceXDG
		}
	}
	if _, err := os.Stat("homebutler.yaml"); err == nil {
		return "homebutler.yaml", SourceCwd
	}
	return "", SourceNone
}

// Resolve finds the config file path. See ResolveWithSource for the priority.
func Resolve(explicit string) string {
	path, _ := ResolveWithSource(explicit)
	return path
}

// File is the file to write a setting in, for a sentence that tells someone to:
// the one c was read from, or the one that was asked for and is not there yet,
// and with neither the one homebutler would read, or
// ~/.config/homebutler/config.yaml where nothing exists yet. It is absolute: an
// agent does not know which folder homebutler was started in.
func (c *Config) File() string {
	path := ""
	if c != nil {
		path = cmp.Or(c.Path, c.wanted)
	}
	if path == "" {
		path = Resolve("")
	}
	if path != "" {
		if abs, err := filepath.Abs(path); err == nil {
			return abs
		}
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "~/.config/homebutler/config.yaml"
	}
	return filepath.Join(home, ".config", "homebutler", "config.yaml")
}

// newDefaultConfig returns the config Load starts from before a file is
// applied. Validate uses it too, so both see the same baseline.
func newDefaultConfig() *Config {
	defaultWatch := watch.DefaultWatchConfig()
	return &Config{
		Alerts: AlertConfig{
			CPU:    90,
			Memory: 85,
			Disk:   90,
		},
		Watch: WatchRuntimeConfig{
			Notify:    defaultWatch.Notify,
			Flapping:  defaultWatch.Flapping,
			Retention: defaultWatch.Retention,
		},
	}
}

func Load(path string) (*Config, error) {
	return load(path, true)
}

// LoadResolved loads the file that ResolveWithSource picks for explicit, and
// keeps which rule picked it.
func LoadResolved(explicit string) (*Config, error) {
	return loadResolved(explicit, true)
}

func loadResolved(explicit string, refuseOpenPermissions bool) (*Config, error) {
	path, source := ResolveWithSource(explicit)
	cfg, err := load(path, refuseOpenPermissions)
	if err != nil {
		return nil, err
	}
	cfg.Source, cfg.wanted = source, path
	cfg.addUnseenMCP()
	return cfg, nil
}

func load(path string, refuseOpenPermissions bool) (*Config, error) {
	cfg := newDefaultConfig()

	if path == "" {
		return cfg, nil // no config file, use defaults
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil // use defaults
		}
		return nil, fmt.Errorf("failed to read config: %w", err)
	}
	return parse(data, path, refuseOpenPermissions)
}

// LoadWithRevision loads the config and the revision of the very bytes it was
// loaded from. Loading and then reading the revision separately is two reads
// of the file, and an edit landing between them pairs the old values with the
// new revision: a save made from those values then passes the staleness check
// and writes them over the edit.
//
// An empty file is refused rather than loaded as the defaults. An editor that
// truncates the file and then writes it leaves it empty for a moment, and
// serve picking that moment up would swap every setting for the defaults.
func LoadWithRevision(path string) (*Config, Revision, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, Revision{}, fmt.Errorf("failed to read config: %w", err)
	}
	if holdsNothing(data) {
		return nil, Revision{}, ErrEmptyConfig
	}
	cfg, err := parse(data, path, true)
	if err != nil {
		return nil, Revision{}, err
	}
	return cfg, revisionOf(data), nil
}

// decode reads a config file over the defaults.
func decode(data []byte) (*Config, error) {
	cfg := newDefaultConfig()
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, err
	}
	if cfg.MCP == nil {
		var err error
		if cfg.MCP, err = bareMCP(data); err != nil {
			return nil, err
		}
	}
	cfg.addLaterMCP(data)
	return cfg, nil
}

func parse(data []byte, path string, refuseOpenPermissions bool) (*Config, error) {
	cfg, err := decode(data)
	if err != nil {
		return nil, fmt.Errorf("failed to parse config: %w", err)
	}

	cfg.Watch.Notify.Normalize()
	cfg.Watch.Retention.Normalize()

	cfg.Notify.SetHost(cfg.LocalName())
	cfg.Path = path
	for i := range cfg.Servers {
		cfg.Servers[i].configPath = path
	}

	// Refuse unsafe config permissions when plaintext secrets are present.
	if perm, tooOpen := PermissionProblem(path, cfg); refuseOpenPermissions && tooOpen {
		return nil, openPermissionsError{fmt.Sprintf("config file %s contains plaintext secrets but permissions are too open (%04o); run: chmod 600 %s", path, perm, path)}
	}

	return cfg, nil
}

// LoadForDiagnosis is LoadResolved without refusing open permissions.
//
// Only doctor should call this. The command whose job is to explain what is
// wrong with a machine cannot be the one command that will not start because
// something is wrong — a user whose config is 0644 currently meets a refusal
// they read as homebutler being broken, from every command including the one
// that would have named the problem.
func LoadForDiagnosis(explicit string) (*Config, error) {
	return loadResolved(explicit, false)
}

// PermissionProblem reports whether a config file is more open than one
// holding plaintext secrets should be, and the permissions it found.
//
// One decision, three renderings: Load refuses, config validate reports it as
// an error, and doctor surfaces it before either has to. #47 and #65 were both
// about the version of this where each caller kept its own copy of the rule.
func PermissionProblem(path string, cfg *Config) (os.FileMode, bool) {
	if runtime.GOOS == "windows" || !hasSecrets(cfg) {
		return 0, false
	}
	info, err := os.Stat(path)
	if err != nil {
		return 0, false
	}
	perm := info.Mode().Perm()
	return perm, perm&0o077 != 0
}

// LocalName is what the config calls the machine homebutler runs on: the name
// of its local: true server, or "" when it names none.
func (c *Config) LocalName() string {
	if c == nil {
		return ""
	}
	for _, s := range c.Servers {
		if s.Local {
			return s.Name
		}
	}
	return ""
}

// HostLabel is LocalName, or the hostname where there is none.
func (c *Config) HostLabel() string {
	if name := c.LocalName(); name != "" {
		return name
	}
	name, _ := os.Hostname()
	return name
}

// FindServer returns the server config by name, or nil if not found.
func (c *Config) FindServer(name string) *ServerConfig {
	for i := range c.Servers {
		if c.Servers[i].Name == name {
			return &c.Servers[i]
		}
	}
	return nil
}

// FindProxmox returns the Proxmox endpoint config by name, or nil if absent.
func (c *Config) FindProxmox(name string) *ProxmoxConfig {
	for i := range c.Proxmox {
		if c.Proxmox[i].Name == name {
			return &c.Proxmox[i]
		}
	}
	return nil
}

// SelectProxmox returns the named endpoint, or the sole configured endpoint.
func (c *Config) SelectProxmox(name string) (*ProxmoxConfig, error) {
	if name != "" {
		endpoint := c.FindProxmox(name)
		if endpoint == nil {
			return nil, fmt.Errorf("proxmox endpoint %q not found in config. Available endpoints: %s", name, c.listProxmoxNames())
		}
		return endpoint, nil
	}
	if len(c.Proxmox) == 0 {
		return nil, fmt.Errorf("no Proxmox endpoints configured. Add proxmox entries to your config file")
	}
	if len(c.Proxmox) > 1 {
		return nil, fmt.Errorf("multiple Proxmox endpoints configured; specify endpoint. Available endpoints: %s", c.listProxmoxNames())
	}
	return &c.Proxmox[0], nil
}

func (c *Config) listProxmoxNames() string {
	names := make([]string, len(c.Proxmox))
	for i, endpoint := range c.Proxmox {
		names[i] = endpoint.Name
	}
	return fmt.Sprintf("%v", names)
}

// SSHPort returns the configured port or default 22.
func (s *ServerConfig) SSHPort() int {
	if s.Port > 0 {
		return s.Port
	}
	return 22
}

// SSHUser returns the configured user or default "root".
func (s *ServerConfig) SSHUser() string {
	if s.User != "" {
		return s.User
	}
	return "root"
}

// UseKeyAuth returns true if key-based auth should be used (default).
func (s *ServerConfig) UseKeyAuth() bool {
	return s.AuthMode != "password"
}

// SSHBinPath returns the remote homebutler binary path.
func (s *ServerConfig) SSHBinPath() string {
	if s.BinPath != "" {
		return s.BinPath
	}
	return "homebutler"
}

func (c *Config) FindWakeTarget(name string) *WakeTarget {
	for _, t := range c.Wake {
		if t.Name == name {
			return &t
		}
	}
	return nil
}
