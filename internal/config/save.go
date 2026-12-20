package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/Higangssh/homebutler/internal/notify"

	"gopkg.in/yaml.v3"
)

// ErrStale is returned when the file changed after the revision being saved
// against was taken.
var ErrStale = errors.New("the config file changed on disk since it was read")

// Revision identifies the config file as it was when it was read.
//
// Someone with the dashboard open and an editor in another window is the
// ordinary case, not an edge one: without this, saving a threshold from the
// browser silently discards whatever they wrote in vim. A save carries the
// revision it was made against and is refused if the file has moved on.
type Revision struct {
	sum string // sha-256 of the bytes; empty means the file did not exist
}

// Exists reports whether the file was there when the revision was taken.
func (r Revision) Exists() bool { return r.sum != "" }

// String is the form that crosses to a browser and comes back with the save it
// was made against.
func (r Revision) String() string { return r.sum }

// ParseRevision reads back what String wrote. An empty string is the revision
// of a file that was not there, which is how creating one is expressed.
func ParseRevision(s string) (Revision, error) {
	if s == "" {
		return Revision{}, nil
	}
	if len(s) != 64 {
		return Revision{}, errors.New("not a config revision")
	}
	if _, err := hex.DecodeString(s); err != nil {
		return Revision{}, errors.New("not a config revision")
	}
	return Revision{sum: s}, nil
}

// ReadRevision returns the revision of the file at path. A file that does not
// exist has a revision too, so that creating one can also be refused if
// something else created it first.
func ReadRevision(path string) (Revision, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Revision{}, nil
		}
		return Revision{}, fmt.Errorf("failed to read config: %w", err)
	}
	return revisionOf(data), nil
}

func revisionOf(data []byte) Revision {
	sum := sha256.Sum256(data)
	return Revision{sum: hex.EncodeToString(sum[:])}
}

// AlertsPatch changes alert thresholds. A nil field is not written.
type AlertsPatch struct {
	CPU    *float64
	Memory *float64
	Disk   *float64
	// Ignore replaces alerts.ignore whole; an empty list removes it.
	Ignore *[]string
	// Sustain is a duration; an empty string removes it, which is one minute.
	Sustain *string
}

func (a *AlertsPatch) isEmpty() bool {
	return a == nil || (a.CPU == nil && a.Memory == nil && a.Disk == nil && a.Ignore == nil && a.Sustain == nil)
}

// Patch is the set of settings to change.
//
// It is a patch of the fields being changed rather than a whole document, and
// that is a decision about secrets rather than a convenience. /api/config
// redacts a password to bullets, so a caller that sent back what it was given
// would write those bullets into the file as the password. A field nobody set
// is not written, so a secret nobody is changing cannot be damaged by a save
// that was about something else.
// NotifyPatch changes one notification channel.
//
// Values carries the keys that are not credentials; a key that is absent is
// left as it is. Secrets carries the ones that are, because those have three
// states rather than two. Remove deletes the whole block.
type NotifyPatch struct {
	Values  map[string]string
	Secrets map[string]*Secret
	Remove  bool
}

// WakePatch adds or removes one Wake-on-LAN target by name.
type WakePatch struct {
	Name      string
	MAC       string
	Broadcast string
	Remove    bool
}

// ServerPatch changes one server, addressed by the name it has now. A field
// left nil is not written, so a save about the port cannot disturb the user.
//
// KeyFile is deliberately absent. It names a path on the machine homebutler
// runs on, and a browser is the wrong place to be choosing one; the CLI still
// edits it.
type ServerPatch struct {
	Name     string
	Rename   string
	Host     *string
	Port     *int
	User     *string
	AuthMode *string
	Password *Secret
	Remove   bool
}

// ProxmoxPatch changes one Proxmox endpoint. The read credential and the one
// that performs guest actions are separate on purpose, and stay separate here.
//
// The *_file paths are absent for the same reason KeyFile is.
type ProxmoxPatch struct {
	Name          string
	Rename        string
	Host          *string
	Port          *int
	TokenID       *string
	Token         *Secret
	ActionTokenID *string
	ActionToken   *Secret
	// The TLS fields. An empty string removes the key, and Insecure false
	// removes insecure. ca_file is a path on this machine, like the *_file
	// keys above, but it names a certificate to trust rather than a secret
	// to read, and it is checked to exist before it is written.
	Fingerprint *string
	CAFile      *string
	Insecure    *bool
	Timeout     *string
	Remove      bool
}

type Patch struct {
	Alerts *AlertsPatch
	Watch  *WatchPatch
	// Notify is keyed by channel name, as internal/notify spells it.
	Notify map[string]*NotifyPatch
	// Rules are alerts.rules entries. One that runs a command cannot be
	// reached through this; see AlertRulePatch.
	Rules   []AlertRulePatch
	Wake    []WakePatch
	Servers []ServerPatch
	Proxmox []ProxmoxPatch
	Chat    *ChatPatch
	Backup  *BackupPatch
	Doctor  *DoctorPatch
	// Certificates replaces the list whole; an empty list removes it.
	Certificates *[]string
}

// IsEmpty reports whether the patch would change nothing.
func (p Patch) IsEmpty() bool {
	if !p.Alerts.isEmpty() {
		return false
	}
	if !p.Watch.isEmpty() {
		return false
	}
	if !p.Chat.isEmpty() {
		return false
	}
	if !p.Backup.isEmpty() || !p.Doctor.isEmpty() || p.Certificates != nil {
		return false
	}
	return len(p.Notify) == 0 && len(p.Rules) == 0 && len(p.Wake) == 0 && len(p.Servers) == 0 && len(p.Proxmox) == 0
}

// Validate reports what is wrong with the patch itself, before any file is
// read. A channel or key homebutler does not have is a caller mistake rather
// than a config problem, and saying so here keeps it out of the file.
func (p Patch) Validate() error {
	if p.Watch != nil {
		if err := p.Watch.validate(); err != nil {
			return err
		}
	}
	if a := p.Alerts; a != nil {
		if a.Sustain != nil && *a.Sustain != "" {
			if d, err := time.ParseDuration(*a.Sustain); err != nil || d < 0 {
				return fmt.Errorf(`alerts.sustain: %q is not a duration; use one such as "1m" or "90s", or "0s" to report every change at once`, *a.Sustain)
			}
		}
		if a.Ignore != nil {
			for i, name := range *a.Ignore {
				if strings.TrimSpace(name) == "" {
					return fmt.Errorf("alerts.ignore[%d]: an empty name matches no container", i)
				}
			}
		}
	}
	seen := map[string]bool{}
	for _, r := range p.Rules {
		if err := r.validate(); err != nil {
			return err
		}
		if seen[r.Name] {
			return fmt.Errorf("alerts.rules[%s]: the rule is in the request twice", r.Name)
		}
		seen[r.Name] = true
	}
	for name, channel := range p.Notify {
		fields, ok := notify.FieldsFor(notify.Channel(name))
		if !ok {
			return fmt.Errorf("%q is not a notification channel", name)
		}
		if channel.Remove {
			continue
		}
		known := map[string]bool{}
		secret := map[string]bool{}
		for _, f := range fields {
			known[f.Name] = true
			secret[f.Name] = f.Secret
		}
		for key := range channel.Values {
			switch {
			case !known[key]:
				return fmt.Errorf("%s has no setting called %q", name, key)
			case secret[key]:
				// Sending a credential as a plain value would put it in the
				// two-state world where an empty box means "clear".
				return fmt.Errorf("%s.%s is a credential and has to be sent as one", name, key)
			}
		}
		for key := range channel.Secrets {
			if !known[key] {
				return fmt.Errorf("%s has no setting called %q", name, key)
			}
			if !secret[key] {
				return fmt.Errorf("%s.%s is not a credential", name, key)
			}
		}
	}
	for _, target := range p.Wake {
		if target.Name == "" {
			return errors.New("a wake target needs a name")
		}

		if target.Remove {
			continue
		}
		if err := CheckWakeTarget(target.Name, target.MAC); err != nil {
			return err
		}
	}

	for _, server := range p.Servers {
		if server.Name == "" {
			return errors.New("a server needs a name")
		}
		if server.AuthMode != nil && *server.AuthMode != "key" && *server.AuthMode != "password" {
			return fmt.Errorf("%q is not a way to sign in; it is either key or password", *server.AuthMode)
		}
		if server.Port != nil && (*server.Port < 1 || *server.Port > 65535) {
			return fmt.Errorf("%d is not a port", *server.Port)
		}
	}

	for _, endpoint := range p.Proxmox {
		if endpoint.Name == "" {
			return errors.New("a Proxmox endpoint needs a name")
		}
		if endpoint.Port != nil && (*endpoint.Port < 1 || *endpoint.Port > 65535) {
			return fmt.Errorf("%d is not a port", *endpoint.Port)
		}
		if err := validateProxmoxTLS(endpoint); err != nil {
			return err
		}
	}
	if p.Backup != nil {
		if err := p.Backup.validate(); err != nil {
			return err
		}
	}
	if p.Doctor != nil {
		if err := p.Doctor.validate(); err != nil {
			return err
		}
	}
	if p.Certificates != nil {
		if err := validateCertificates(*p.Certificates); err != nil {
			return err
		}
	}
	if p.Chat != nil {
		if err := p.Chat.validate(); err != nil {
			return err
		}
	}
	return nil
}

// CheckWakeTarget reports why a target cannot be saved, in the words config
// validate uses for the same mistake.
//
// It is one function rather than a rule written twice because a save and a
// `config validate` that disagreed about what a MAC looks like would be two
// answers to one question — and the disagreement would only surface after the
// packet had gone nowhere. Wake-on-LAN is fire and forget: nothing replies, so
// a typed address shows up as a machine that simply did not turn on, which is
// exactly the case a form has to catch before it writes.
func CheckWakeTarget(name, mac string) error {
	if name == "" {
		return errors.New("a wake target needs a name")
	}
	message, hint := macProblem(mac)
	switch {
	case message == "":
		return nil
	case hint == "":
		return errors.New(lowerFirst(message))
	default:
		return errors.New(lowerFirst(message) + " " + hint)
	}
}

// lowerFirst starts a sentence the way an error is expected to: Go's errors
// are lowercase because they are wrapped into longer ones, and config
// validate's findings are sentences on their own.
func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	r[0] = unicode.ToLower(r[0])
	return strings.TrimSuffix(string(r), ".")
}

// Save applies patch to the config file at path.
//
// The file is edited rather than regenerated: it is written by a person, and
// keeps their comments, their key order, the keys this version of homebutler
// does not recognise, and their indentation. Only the values the patch names
// are touched.
//
// #154 calls it as:
//
//	rev, _ := config.ReadRevision(path)
//	err := config.Save(path, rev, config.Patch{Alerts: &config.AlertsPatch{CPU: &v}})
func Save(path string, rev Revision, patch Patch) error {
	_, err := SaveRevision(path, rev, patch)
	return err
}

// SaveRevision is Save, answering with the revision of what it wrote: the
// bytes it put in the file, not what the file holds when somebody reads it
// back, which another writer may already have changed. A save that changed
// nothing answers with rev.
func SaveRevision(path string, rev Revision, patch Patch) (Revision, error) {
	if path == "" {
		return Revision{}, errors.New("no config path")
	}
	if patch.IsEmpty() {
		return Revision{}, errors.New("nothing to change")
	}
	if err := patch.Validate(); err != nil {
		return Revision{}, err
	}

	// The current revision is computed the way ReadRevision computes it,
	// including for a file that is not there, so the two are comparable
	// without a special case for creating one.
	var current []byte
	var currentRev Revision
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		current, currentRev = data, revisionOf(data)
	case os.IsNotExist(err):
	default:
		return Revision{}, fmt.Errorf("failed to read config: %w", err)
	}

	if currentRev != rev {
		return Revision{}, ErrStale
	}

	// Whether a change moves a credential depends on where the item points
	// now, so this is checked against the file as it is rather than against
	// the patch alone.
	if len(patch.Servers) > 0 || len(patch.Proxmox) > 0 {
		var onDisk Config
		if err := yaml.Unmarshal(current, &onDisk); err != nil {
			return Revision{}, fmt.Errorf("failed to parse config: %w", err)
		}
		if err := checkDestinations(&onDisk, patch); err != nil {
			return Revision{}, err
		}
	}

	if len(patch.Rules) > 0 {
		if err := checkRuleLocks(current, patch.Rules); err != nil {
			return Revision{}, err
		}
	}
	if p := patch.Chat; p != nil {
		if err := checkChatDestination(current, p); err != nil {
			return Revision{}, err
		}
	}
	if p := patch.Backup; p != nil {
		if err := checkBackupTarget(current, p); err != nil {
			return Revision{}, err
		}
	}

	edited, err := applyPatch(current, patch)
	if err != nil {
		return Revision{}, err
	}
	if err := checkExecRulesUnchanged(current, edited); err != nil {
		return Revision{}, err
	}
	if err := checkLegacyRulesUnaffected(current, edited); err != nil {
		return Revision{}, err
	}
	if bytes.Equal(edited, current) {
		// Nothing changed, so nothing is written: not a byte, not the file's
		// permissions, not its modification time.
		return rev, nil
	}

	if err := writeAtomic(path, edited); err != nil {
		return Revision{}, err
	}
	return revisionOf(edited), nil
}

// ErrFlowStyle is returned for a section written on one line. Editing text at
// a position cannot change one value inside `alerts: {cpu: 90}` without
// rewriting the line, and rewriting it would lose whatever else it holds.
var ErrFlowStyle = errors.New("that section is written on one line, which homebutler cannot edit in place")

// step is one move along a path: into a key of a mapping, or into the item of
// a sequence. Both are needed because homebutler's config is both — `alerts`
// is a mapping of thresholds, `wake` is a list of machines — and an editor
// that could only walk mappings could reach a threshold but not a target.
//
// A sequence item is addressed by the name its owner gave it rather than by
// its position. Every list in this config is a list of named things, it is how
// the CLI and the dashboard already refer to them, and a save that meant "the
// second one" would rewrite the wrong machine after somebody reordered the
// file in an editor.
type step struct {
	key  string // a key of a mapping
	name string // the item of a sequence whose name field holds this
}

func mapKey(key string) step   { return step{key: key} }
func seqItem(name string) step { return step{name: name} }

func (s step) isItem() bool { return s.key == "" }

func (s step) String() string {
	if s.isItem() {
		return "[" + s.name + "]"
	}
	return s.key
}

// pathString names a path in a message someone has to act on.
func pathString(path []step) string {
	var b strings.Builder
	for i, s := range path {
		if i > 0 && !s.isItem() {
			b.WriteString(".")
		}
		b.WriteString(s.String())
	}
	return b.String()
}

// edit is one value to write, addressed by its path from the root:
// ["alerts", "cpu"], ["notify", "ntfy", "topic"], or ["wake", [nas], "mac"].
// A path rather than a section and key because notify nests one level deeper
// than alerts, and the next thing to be editable will nest somewhere else
// again.
type edit struct {
	path  []step
	value string
	// list is set instead of value for a key that holds a list of strings,
	// each already quoted. An empty list removes the key: nothing in this
	// config means something different by `[]` than by leaving the key out.
	list   []string
	isList bool
	// text is the string a value or list is meant to read back as, when it
	// is one. The check on the result compares against this rather than
	// against what the written text happens to decode to, so a value written
	// bare that YAML reads as a number or a date is caught, not agreed with.
	text     *string
	listText []string
}

// textEdit writes s at path as a string.
func textEdit(path []step, s string) edit {
	return edit{path: path, value: quoteIfNeeded(s), text: &s}
}

// listEdit writes a list of plain strings at path.
func listEdit(path []step, items []string) edit {
	quoted := make([]string, len(items))
	for i, item := range items {
		quoted[i] = quoteIfNeeded(item)
	}
	return edit{path: path, list: quoted, isList: true, listText: items}
}

// render is the edit as new lines under a mapping whose keys sit at col.
func (e edit) render(col, indent int) []string {
	pad := strings.Repeat(" ", col)
	key := e.path[len(e.path)-1].key
	if !e.isList {
		return []string{pad + key + ": " + e.value}
	}
	out := []string{pad + key + ":"}
	for _, item := range e.list {
		out = append(out, pad+strings.Repeat(" ", indent)+"- "+item)
	}
	return out
}

// removal is a whole mapping — a notification channel, a wake target — to
// delete, addressed the same way.
type removal struct{ path []step }

// collectEdits turns a patch into paths and values in a fixed order, so the
// same patch always produces the same file.
func collectEdits(patch Patch) ([]edit, []removal) {
	var edits []edit
	var removals []removal

	if patch.Alerts != nil {
		for _, kv := range []struct {
			key   string
			value *float64
		}{
			{"cpu", patch.Alerts.CPU},
			{"memory", patch.Alerts.Memory},
			{"disk", patch.Alerts.Disk},
		} {
			if kv.value != nil {
				edits = append(edits, edit{path: []step{mapKey("alerts"), mapKey(kv.key)}, value: formatNumber(*kv.value)})
			}
		}
		if s := patch.Alerts.Sustain; s != nil {
			if *s == "" {
				removals = append(removals, removal{path: []step{mapKey("alerts"), mapKey("sustain")}})
			} else {
				edits = append(edits, edit{path: []step{mapKey("alerts"), mapKey("sustain")}, value: quoteIfNeeded(*s)})
			}
		}
		if patch.Alerts.Ignore != nil {
			edits = append(edits, listEdit([]step{mapKey("alerts"), mapKey("ignore")}, *patch.Alerts.Ignore))
		}
	}

	for _, name := range sortedKeys(patch.Notify) {
		channel := patch.Notify[name]
		if channel.Remove {
			removals = append(removals, removal{path: []step{mapKey("notify"), mapKey(name)}})
			continue
		}
		fields, _ := notify.FieldsFor(notify.Channel(name))
		// Written in the order the channel declares, so a new block reads the
		// way the documentation does.
		for _, f := range fields {
			if f.Secret {
				if value, write := channel.Secrets[f.Name].resolve(); write {
					edits = append(edits, textEdit([]step{mapKey("notify"), mapKey(name), mapKey(f.Name)}, value))
				}
				continue
			}
			if value, ok := channel.Values[f.Name]; ok {
				edits = append(edits, textEdit([]step{mapKey("notify"), mapKey(name), mapKey(f.Name)}, value))
			}
		}
	}

	for _, target := range patch.Wake {
		if target.Remove {
			removals = append(removals, removal{path: []step{mapKey("wake"), seqItem(target.Name)}})
			continue
		}
		// name comes first, because it is what the item is addressed by and a
		// new target reads as a list of machines rather than of addresses.
		// The broadcast address is written under `ip`, which is what the key
		// is called in the file. The dashboard and the JSON call it broadcast,
		// because that is what it is, and the writer has to speak the file's
		// spelling rather than the API's.
		for _, kv := range []struct{ key, value string }{
			{"name", target.Name},
			{"mac", target.MAC},
			{"ip", target.Broadcast},
		} {
			if kv.value == "" && kv.key != "name" {
				continue
			}
			edits = append(edits, textEdit([]step{mapKey("wake"), seqItem(target.Name), mapKey(kv.key)}, kv.value))
		}
	}

	for _, server := range patch.Servers {
		if server.Remove {
			removals = append(removals, removal{path: []step{mapKey("servers"), seqItem(server.Name)}})
			continue
		}

		// The item is addressed by the name it has in the file, and renaming is
		// writing that one key: a rename is an edit rather than a delete and an
		// add, so everything else about the server stays where it is, comments
		// included. A server that is not being renamed does not have its name
		// rewritten — that would requote a name somebody wrote their own way.
		item := func(key, value string) edit {
			return edit{path: []step{mapKey("servers"), seqItem(server.Name), mapKey(key)}, value: value}
		}
		textItem := func(key, s string) edit {
			return textEdit([]step{mapKey("servers"), seqItem(server.Name), mapKey(key)}, s)
		}
		if server.Rename != "" {
			edits = append(edits, textItem("name", server.Rename))
		}
		if server.Host != nil {
			edits = append(edits, textItem("host", *server.Host))
		}
		if server.Port != nil {
			edits = append(edits, item("port", strconv.Itoa(*server.Port)))
		}
		if server.User != nil {
			edits = append(edits, textItem("user", *server.User))
		}
		if server.AuthMode != nil {
			edits = append(edits, textItem("auth", *server.AuthMode))
		}
		if value, write := server.Password.resolve(); write {
			edits = append(edits, textItem("password", value))
		}
	}

	for _, endpoint := range patch.Proxmox {
		if endpoint.Remove {
			removals = append(removals, removal{path: []step{mapKey("proxmox"), seqItem(endpoint.Name)}})
			continue
		}

		item := func(key, value string) edit {
			return edit{path: []step{mapKey("proxmox"), seqItem(endpoint.Name), mapKey(key)}, value: value}
		}
		textItem := func(key, s string) edit {
			return textEdit([]step{mapKey("proxmox"), seqItem(endpoint.Name), mapKey(key)}, s)
		}
		if endpoint.Rename != "" {
			edits = append(edits, textItem("name", endpoint.Rename))
		}
		if endpoint.Host != nil {
			edits = append(edits, textItem("host", *endpoint.Host))
		}
		if endpoint.Port != nil {
			edits = append(edits, item("port", strconv.Itoa(*endpoint.Port)))
		}
		if endpoint.TokenID != nil {
			edits = append(edits, textItem("token_id", *endpoint.TokenID))
		}
		if value, write := endpoint.Token.resolve(); write {
			edits = append(edits, textItem("token", value))
		}
		if endpoint.ActionTokenID != nil {
			edits = append(edits, textItem("action_token_id", *endpoint.ActionTokenID))
		}
		if value, write := endpoint.ActionToken.resolve(); write {
			edits = append(edits, textItem("action_token", value))
		}
		more, gone := proxmoxTLSEdits(endpoint, item)
		edits, removals = append(edits, more...), append(removals, gone...)
	}

	return edits, removals
}

func sortedKeys(m map[string]*NotifyPatch) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// quoteIfNeeded writes a value YAML will read back as the same string. A token
// is the case that matters: one starting with a digit and containing a colon
// parses as something other than a string if it is left bare.
//
// A value that is not one printable line is always quoted. Left bare, a line
// break in a value from the dashboard would end the line the writer put it on
// and start another, which is a way to write a key nobody asked for; inside
// quotes it is an escape, and the value reads back as what was sent. A
// leading - or ! is quoted too: bare, the first starts a list and the second
// a YAML tag.
func quoteIfNeeded(value string) string {
	if value == "" {
		return `""`
	}
	if strings.ContainsAny(value, ":#{}[],&*?|>'\"%@`") || strings.TrimSpace(value) != value {
		return strconv.Quote(value)
	}
	if strings.IndexFunc(value, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 ||
		strings.HasPrefix(value, "-") || strings.HasPrefix(value, "!") {
		return strconv.Quote(value)
	}
	// Anything else is quoted unless YAML reads it bare as exactly this
	// string. Listing the shapes that are not — floats, booleans — missed
	// 0x1F, 010, 2024-01-01 and the rest: a wake target named 0x1F was
	// written as a number, and every save of it after that failed.
	var doc yaml.Node
	if yaml.Unmarshal([]byte(value), &doc) != nil || len(doc.Content) != 1 {
		return strconv.Quote(value)
	}
	if n := doc.Content[0]; n.Kind != yaml.ScalarNode || n.Tag != "!!str" || n.Value != value || n.Style != 0 {
		return strconv.Quote(value)
	}
	return value
}

// applyPatch rewrites only the lines the patch names.
//
// The document is parsed to find where each value lives and then the original
// text is edited at that position, rather than being re-encoded from the parse
// tree. Re-encoding keeps comments and unknown keys, but it also drops the
// blank lines between sections and re-emits every line, so a request to change
// one threshold arrives as a diff touching the whole file. A person wrote this
// file; a save should read like something they did.
func applyPatch(current []byte, patch Patch) ([]byte, error) {
	edits, removals := collectEdits(patch)
	if !patch.Watch.isEmpty() {
		more, gone, err := watchEdits(current, patch.Watch)
		if err != nil {
			return nil, err
		}
		edits, removals = append(edits, more...), append(removals, gone...)
	}
	if !patch.Chat.isEmpty() {
		more, gone := chatEdits(patch.Chat)
		edits, removals = append(edits, more...), append(removals, gone...)
	}
	more, gone := miscEdits(patch)
	edits, removals = append(edits, more...), append(removals, gone...)
	out, err := applyEdits(current, edits, removals)
	if err != nil || len(patch.Rules) == 0 {
		return out, err
	}

	// One rule at a time, each against the file the last one left. Two new
	// rules in a file with no alerts.rules would otherwise each write the
	// rules: key they both found missing, and the result would not parse.
	existing, err := AlertRuleLocks(current)
	if err != nil {
		return nil, err
	}
	for _, rule := range patch.Rules {
		edits, removals, err := ruleEdits([]AlertRulePatch{rule}, existing)
		if err != nil {
			return nil, err
		}
		if out, err = applyEdits(out, edits, removals); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// applyEdits is the editor itself, with nothing in it that knows what a wake
// target or a notification channel is: it writes values at paths and deletes
// what paths name. Keeping it separate from collectEdits is what lets a
// section become editable by describing it rather than by teaching this code
// about it, and it is how the machine is tested against shapes no Patch can
// build yet.
func applyEdits(current []byte, edits []edit, removals []removal) ([]byte, error) {
	var doc yaml.Node
	if len(bytes.TrimSpace(current)) > 0 {
		if err := yaml.Unmarshal(current, &doc); err != nil {
			return nil, fmt.Errorf("failed to parse config: %w", err)
		}
	}

	lines := splitLines(current)
	// Each line keeps its own ending, so a save leaves the lines it did not
	// touch byte for byte as they were; new lines take the file's usual one.
	crlf := mostlyCRLF(current)
	finalNewline := bytes.HasSuffix(current, []byte("\n"))
	if !finalNewline && crlf && len(lines) > 0 {
		// The last line of a CRLF file with no final newline has no ending
		// of its own. Given one now, a line added after it does not leave a
		// bare LF there; the file's last line loses it again on the way out.
		lines[len(lines)-1] += "\r"
	}
	root := rootMapping(&doc)
	if root != nil && root.Style == yaml.FlowStyle {
		return nil, ErrFlowStyle
	}

	indent := indentOf(current)

	// `servers: []` holds nothing a line edit could disturb, so it is opened
	// up to `servers:` and the edit made against that. Every other one-line
	// collection is still refused, because rewriting it loses what it holds.
	if opened, ok := openEmptyFlow(root, lines, edits); ok {
		return applyEdits([]byte(joinLines(opened, current)), edits, removals)
	}

	// 2: a list item is found by the text of its name. A name that YAML
	// reads as something other than that text — 010, 0x1F, true — is
	// refused here, with what to do about it, rather than failing later.
	for _, r := range removals {
		if err := checkItemNames(root, r.path); err != nil {
			return nil, err
		}
	}
	for _, e := range edits {
		if err := checkItemNames(root, e.path); err != nil {
			return nil, err
		}
	}

	// Deletions and insertions both move the lines below them, so everything
	// is collected first and applied from the bottom up.
	var changes []change
	// touched is whether this pass changed any line. A pass that did not
	// returns the file exactly as it came, final newline and all.
	touched := false

	for _, r := range removals {
		node, parent, flow := resolve(root, r.path)
		if flow {
			return nil, fmt.Errorf("%w: %s", ErrFlowStyle, pathString(r.path))
		}
		if node == nil {
			continue // already absent
		}
		// A key is deleted from the line its key is on; a sequence item from
		// the line its dash is on, which is the line its first key shares.
		first := node.Line - 1
		if last := r.path[len(r.path)-1]; !last.isItem() {
			first = keyLineOf(parent, last.key)
		} else if first > 0 && strings.TrimSpace(lines[first-1]) == "-" {
			// `-` on a line of its own, with the item's keys below it.
			// Starting at the first key left the dash behind, and the list
			// gained an empty item where the removed one had been.
			first--
		}
		changes = append(changes, change{at: first, drop: sectionEnd(node, lines) - first + 1})
	}

	// Sections created by this patch, so two keys for the same new channel do
	// not each write the block.
	created := map[string]bool{}
	// opened is the first missing key of every block this pass writes, and
	// deferred the edits that need one of those keys but a different block
	// under it: chat.enabled and chat.digest.at in a file with no chat would
	// each write `chat:`. They are applied in another pass, against the file
	// this one leaves, where the key they share is there to write under.
	opened := map[string]bool{}
	var deferred []edit
	// applied is every edit this pass writes, which is what the result is
	// checked against.
	var applied []edit

	for _, e := range edits {
		node, parent, flow := resolve(root, e.path)
		if node != nil && holdsAlready(node, e) {
			// A value sent back as it was is not written: requoting it, or
			// turning a one-line list into a block, would make a save that
			// changed nothing show up as a diff, and lose the comments on it.
			continue
		}
		if node == nil {
			parent, _, _ = resolve(root, e.path[:len(e.path)-1])
		}
		if node != nil && node.Anchor != "" {
			return nil, fmt.Errorf("%s carries a YAML anchor (&%s), so other keys in the file may share its value; change it in the config file", pathString(e.path), node.Anchor)
		}
		applied = append(applied, e)
		if e.isList && node != nil {
			changes = append(changes, replaceList(e, node, parent, lines, indent))
			continue
		}
		if flow {
			return nil, fmt.Errorf("%w: %s", ErrFlowStyle, pathString(e.path))
		}
		if e.isList && len(e.list) == 0 {
			continue // already absent
		}
		if node != nil && node.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
			// `key: |` holds its value on the lines below. Writing over the
			// indicator alone left those lines behind, where they were read
			// as part of the file's next key or broke it.
			last := blockScalarEnd(node, parent, e.path, lines)
			line := replaceValue(lines[node.Line-1], node.Column, e.value)
			changes = append(changes, change{at: node.Line - 1, drop: last - node.Line + 2, lines: []string{line}})
			continue
		}
		if inheritsAlready(parent, node, e) {
			// Sent back as the value a `<<` merge already gives it: writing
			// it out would add a line that says nothing new.
			applied = applied[:len(applied)-1]
			continue
		}
		touched = true
		if node != nil && node.Kind == yaml.ScalarNode && node.Tag == "!!null" && node.Value == "" {
			// `cpu:` with nothing after it, or only a comment. The value
			// has no position of its own to write at; writing at the one the
			// parser gives produced `cpu:50`.
			lines[node.Line-1] = fillEmptyValue(lines[node.Line-1], keyNodeOf(parent, e.path[len(e.path)-1].key), e.value)
			continue
		}
		if node != nil {
			lines[node.Line-1] = replaceValue(lines[node.Line-1], node.Column, e.value)
			continue
		}

		parentPath := e.path[:len(e.path)-1]
		var parentFlow bool
		parent, _, parentFlow = resolve(root, parentPath)
		if parentFlow {
			return nil, fmt.Errorf("%w: %s", ErrFlowStyle, pathString(parentPath))
		}

		if parent != nil && parent.Kind == yaml.MappingNode {
			at := sectionEnd(parent, lines)
			col := containerIndent(parent, lines, len(parentPath)*indent)
			changes = append(changes, change{at: at, lines: e.render(col, indent)})
			continue
		}

		// Part of the path may already be there. Writing all of it again put a
		// second `notify:` in the file, which is what adding a second
		// notification channel did: the save was refused because the result no
		// longer parsed, and the channel could not be added at all. Only the
		// missing part is written, under the deepest key that does exist.
		joined := pathString(parentPath)
		if created[joined] {
			continue
		}
		anchor, depth := deepestExisting(root, parentPath)
		first := pathString(parentPath[:depth+1])
		if opened[first] {
			deferred = append(deferred, e)
			applied = applied[:len(applied)-1]
			continue
		}
		opened[first] = true
		created[joined] = true

		switch {
		case anchor == nil:
			// None of it is there: the whole path goes at the end of the file.
			changes = append(changes, change{at: -1, lines: newBlock(parentPath, parentPath, edits, indent, 0)})
		case anchor.Kind == yaml.MappingNode || anchor.Kind == yaml.SequenceNode:
			at := sectionEnd(anchor, lines)
			base := containerIndent(anchor, lines, depth*indent)
			changes = append(changes, change{at: at, lines: newBlock(parentPath, parentPath[depth:], edits, indent, base)})
		default:
			// The key is there with nothing under it — a `notify:` left behind
			// when its last channel was removed, or written empty by hand. Its
			// children belong on the lines after it, one level in.
			changes = append(changes, change{at: anchor.Line - 1, lines: newBlock(parentPath, parentPath[depth:], edits, indent, depth*indent)})
		}
	}

	changes = mergeInsertions(changes)
	if len(changes) > 0 {
		touched = true
	}
	if !touched && len(deferred) == 0 {
		return current, nil
	}

	// Bottom up, and at the same line an insertion before a deletion: lines
	// are inserted after `at`, which leaves `at` where it was, while deleting
	// it first would move the insertion down onto whatever follows — the next
	// section, when the deleted key was the last one in its own.
	sort.SliceStable(changes, func(i, j int) bool {
		if changes[i].at != changes[j].at {
			return changes[i].at > changes[j].at
		}
		return changes[i].drop == 0 && changes[j].drop > 0
	})

	for i := range changes {
		for j, l := range changes[i].lines {
			if crlf && !strings.HasSuffix(l, "\r") {
				changes[i].lines[j] = l + "\r"
			}
		}
	}

	for _, c := range changes {
		switch {
		case c.drop > 0:
			// A deletion, or a replacement when it carries lines of its own.
			rest := append([]string{}, lines[c.at+c.drop:]...)
			lines = append(append(lines[:c.at], c.lines...), rest...)
		case c.at < 0:
			if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) != "" {
				blank := ""
				if crlf {
					blank = "\r"
				}
				lines = append(lines, blank)
			}
			lines = append(lines, c.lines...)
		default:
			lines = append(lines[:c.at+1], append(c.lines, lines[c.at+1:]...)...)
		}
	}

	if !finalNewline && crlf && len(lines) > 0 {
		lines[len(lines)-1] = strings.TrimSuffix(lines[len(lines)-1], "\r")
	}
	text := strings.Join(lines, "\n")
	if finalNewline || len(current) == 0 {
		text += "\n"
	}
	out := []byte(text)
	if err := verifyEdits(current, out, applied, removals); err != nil {
		return nil, err
	}
	if len(deferred) > 0 {
		return applyEdits(out, deferred, nil)
	}
	return out, nil
}

// mergeInsertions joins every insertion after one line into a single change,
// with the lines of the innermost block first.
//
// Several blocks can end on the same line: the last key of watch.notify is
// also the last line of watch. A key for watch.notify and a new
// watch.flapping block are then both inserted after it, and applied one at a
// time the second landed above the first — notify_on and cooldown were
// written under flapping:, and the save reported success. Lines after a
// nested block have to close it from the inside out, so the deeper an
// insertion is indented, the earlier it goes; two at the same depth keep the
// order they were made in.
func mergeInsertions(changes []change) []change {
	var out []change
	byLine := map[int]int{} // line -> index in out of its merged insertion
	var groups [][]change
	for _, c := range changes {
		if c.drop > 0 || c.at < 0 {
			out = append(out, c)
			continue
		}
		i, ok := byLine[c.at]
		if !ok {
			i = len(groups)
			byLine[c.at] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], c)
	}
	for _, g := range groups {
		sort.SliceStable(g, func(i, j int) bool {
			return firstIndent(g[i].lines) > firstIndent(g[j].lines)
		})
		merged := change{at: g[0].at}
		for _, c := range g {
			merged.lines = append(merged.lines, c.lines...)
		}
		out = append(out, merged)
	}
	return out
}

func firstIndent(lines []string) int {
	if len(lines) == 0 {
		return 0
	}
	return indentWidth(lines[0])
}

// blockScalarEnd is the last line of a `|` or `>` value: the lines after its
// indicator that are indented past its key, or blank between them.
func blockScalarEnd(node, parent *yaml.Node, path []step, lines []string) int {
	keyCol := indentWidth(lines[node.Line-1])
	if k := keyNodeOf(parent, path[len(path)-1].key); k != nil {
		keyCol = k.Column - 1
	}
	last := node.Line - 1
	for i := node.Line; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "" {
			continue
		}
		if indentWidth(lines[i]) <= keyCol {
			break
		}
		last = i
	}
	return last
}

// holdsAlready reports whether the node already reads as the value an edit
// would write.
func holdsAlready(node *yaml.Node, e edit) bool {
	if node.Kind == yaml.AliasNode && node.Alias != nil {
		// `disk: *thr` sent back as what thr is: the alias stays.
		node = node.Alias
	}
	if e.isList {
		if node.Kind != yaml.SequenceNode || len(node.Content) != len(e.list) {
			return false
		}
		for i, item := range e.list {
			if !sameScalar(node.Content[i], item) {
				return false
			}
		}
		return len(e.list) > 0
	}
	return node.Kind == yaml.ScalarNode && sameScalar(node, e.value)
}

// sameScalar compares a node with a value as the writer would put it in the
// file, by what each decodes to: 'a b' and "a b" are the same value.
func sameScalar(node *yaml.Node, written string) bool {
	if node.Kind != yaml.ScalarNode {
		return false
	}
	var have, want any
	if node.Decode(&have) != nil || yaml.Unmarshal([]byte(written), &want) != nil {
		return false
	}
	// A string field holding text that would parse as something else: the
	// dashboard sends chat_id back as "-100123", and the file has it bare.
	// Read into the string it is, it is the same value.
	if text, ok := want.(string); ok && node.Tag != "!!str" && node.Value == text && node.Tag != "!!null" {
		return true
	}
	return reflect.DeepEqual(asNumber(have), asNumber(want))
}

// asNumber makes 90 and 90.0 the same value, as they are to every reader of
// the file.
func asNumber(v any) any {
	switch n := v.(type) {
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case uint64:
		return float64(n)
	}
	return v
}

// ErrMisplaced is a save whose result does not say what the patch asked for.
// It is a bug in the writer when it happens, and the file is left alone.
var ErrMisplaced = errors.New("the edited file did not read back as the change asked for, so nothing was saved")

// verifyEdits reads the edited file back and requires it to be exactly the
// file it was made from with the edits applied: every path in the document,
// not only the ones the edits name.
//
// The writer edits text at positions it worked out from a parse, and every
// bug it has had put a correct line in the wrong place — under the next
// block, one level out, or under a new item that then took the keys below it
// — where it still parsed, so validation passed and the save reported
// success. Checking only the paths that were written misses the last kind: a
// password that moves to another server is not a path the patch named. So
// the file as it was is decoded, the edits are applied to that in memory,
// and the result has to match the edited file decoded, whole.
func verifyEdits(before, out []byte, edits []edit, removals []removal) error {
	var was, now any
	if err := yaml.Unmarshal(before, &was); err != nil {
		return fmt.Errorf("%w: %v", ErrMisplaced, err)
	}
	if err := yaml.Unmarshal(out, &now); err != nil {
		return fmt.Errorf("%w: %v", ErrMisplaced, err)
	}
	want, err := applyInMemory(was, edits, removals)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrMisplaced, err)
	}
	if where := firstDifference("", normalizeDecoded(want), normalizeDecoded(now)); where != "" {
		return fmt.Errorf("%w: %s is not what the change left it as", ErrMisplaced, where)
	}
	return nil
}

// target is where one edit or removal lands in the decoded document.
type target struct {
	m     map[string]any // the mapping holding the key
	key   string
	item  map[string]any // for a removed list item: the item itself
	owner map[string]any // and the mapping holding its list
	list  string
}

// applyInMemory applies edits to a decoded document the way the writer means
// to apply them to the text. Every target is found against the document as
// it was before anything is changed, as the writer finds them, so a rename
// does not move the item out from under the edits that follow it.
func applyInMemory(doc any, edits []edit, removals []removal) (any, error) {
	root, ok := doc.(map[string]any)
	if doc == nil {
		root, ok = map[string]any{}, true
	}
	if !ok {
		return nil, errors.New("the document is not a mapping")
	}

	edited := make([]target, len(edits))
	for i, e := range edits {
		m, err := walk(root, e.path[:len(e.path)-1], true)
		if err != nil {
			return nil, err
		}
		edited[i] = target{m: m, key: e.path[len(e.path)-1].key}
	}
	var removed []target
	for _, r := range removals {
		last := r.path[len(r.path)-1]
		if !last.isItem() {
			m, err := walk(root, r.path[:len(r.path)-1], false)
			if err != nil || m == nil {
				continue // not there to remove
			}
			removed = append(removed, target{m: m, key: last.key})
			continue
		}
		owner, err := walk(root, r.path[:len(r.path)-2], false)
		if err != nil || owner == nil {
			continue
		}
		key := r.path[len(r.path)-2].key
		list, _ := owner[key].([]any)
		if item := findItem(list, last.name); item != nil {
			removed = append(removed, target{item: item, owner: owner, list: key})
		}
	}

	for i, e := range edits {
		t := edited[i]
		switch {
		case e.isList && len(e.list) == 0:
			delete(t.m, t.key)
		case e.isList && e.listText != nil:
			items := make([]any, len(e.listText))
			for j, item := range e.listText {
				items[j] = item
			}
			t.m[t.key] = items
		case e.isList:
			items := make([]any, len(e.list))
			for j, item := range e.list {
				if err := yaml.Unmarshal([]byte(item), &items[j]); err != nil {
					return nil, err
				}
			}
			t.m[t.key] = items
		case e.text != nil:
			t.m[t.key] = *e.text
		default:
			var v any
			if err := yaml.Unmarshal([]byte(e.value), &v); err != nil {
				return nil, err
			}
			t.m[t.key] = v
		}
	}
	for _, t := range removed {
		if t.item == nil {
			delete(t.m, t.key)
			continue
		}
		list, _ := t.owner[t.list].([]any)
		kept := list[:0:0]
		for _, x := range list {
			if m, ok := x.(map[string]any); ok && sameMap(m, t.item) {
				continue
			}
			kept = append(kept, x)
		}
		t.owner[t.list] = kept
	}
	return root, nil
}

// walk follows a path of keys and named items, creating what is missing when
// create is set, as the writer does for a key or an item it adds.
func walk(m map[string]any, path []step, create bool) (map[string]any, error) {
	for i := 0; i < len(path); i++ {
		s := path[i]
		if s.isItem() {
			return nil, errors.New("a path cannot start with a list item")
		}
		if i+1 < len(path) && path[i+1].isItem() {
			list, isList := m[s.key].([]any)
			if !isList && m[s.key] != nil {
				return nil, fmt.Errorf("%s is not a list", s.key)
			}
			item := findItem(list, path[i+1].name)
			if item == nil {
				if !create {
					return nil, nil
				}
				item = map[string]any{"name": path[i+1].name}
				m[s.key] = append(list, item)
			}
			m = item
			i++
			continue
		}
		next, isMap := m[s.key].(map[string]any)
		if !isMap {
			if m[s.key] != nil || !create {
				if !create {
					return nil, nil
				}
				return nil, fmt.Errorf("%s is not a mapping", s.key)
			}
			next = map[string]any{}
			m[s.key] = next
		}
		m = next
	}
	return m, nil
}

func findItem(list []any, name string) map[string]any {
	for _, x := range list {
		if m, ok := x.(map[string]any); ok && fmt.Sprint(m["name"]) == name {
			return m
		}
	}
	return nil
}

// sameMap is identity, not equality: two items can hold the same keys.
func sameMap(a, b map[string]any) bool {
	return reflect.ValueOf(a).Pointer() == reflect.ValueOf(b).Pointer()
}

// normalizeDecoded makes every number a float64, so 90 and 90.0 compare
// equal, and an empty list or mapping the same as a key with nothing after
// it: removing the last wake target leaves `wake:`, which every reader takes
// as no targets.
func normalizeDecoded(v any) any {
	switch x := v.(type) {
	case map[string]any:
		if len(x) == 0 {
			return nil
		}
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = normalizeDecoded(val)
		}
		return out
	case []any:
		if len(x) == 0 {
			return nil
		}
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = normalizeDecoded(val)
		}
		return out
	case nil:
		return nil
	}
	return asNumber(v)
}

// firstDifference names the first path where two decoded documents differ,
// or nothing when they do not.
func firstDifference(at string, a, b any) string {
	join := func(k string) string {
		if at == "" {
			return k
		}
		return at + "." + k
	}
	switch x := a.(type) {
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok {
			return orRoot(at)
		}
		keys := map[string]bool{}
		for k := range x {
			keys[k] = true
		}
		for k := range y {
			keys[k] = true
		}
		sorted := make([]string, 0, len(keys))
		for k := range keys {
			sorted = append(sorted, k)
		}
		sort.Strings(sorted)
		for _, k := range sorted {
			if d := firstDifference(join(k), x[k], y[k]); d != "" {
				return d
			}
		}
		return ""
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return orRoot(at)
		}
		for i := range x {
			if d := firstDifference(fmt.Sprintf("%s[%d]", at, i), x[i], y[i]); d != "" {
				return d
			}
		}
		return ""
	}
	if !reflect.DeepEqual(a, b) {
		return orRoot(at)
	}
	return ""
}

func orRoot(at string) string {
	if at == "" {
		return "the file"
	}
	return at
}

// fillEmptyValue writes a value after a key that has none, keeping a comment
// that follows it.
func fillEmptyValue(line string, key *yaml.Node, value string) string {
	from := 0
	if key != nil && key.Column-1 < len(line) {
		from = key.Column - 1
	}
	colon := strings.Index(line[from:], ":")
	if colon < 0 {
		return line
	}
	at := from + colon + 1
	rest := line[at:]
	trimmed := strings.TrimLeft(rest, " \t")
	if trimmed == "" || trimmed == "\r" {
		return line[:at] + " " + value + trimmed
	}
	return line[:at] + " " + value + " " + trimmed
}

// inheritsAlready reports whether a key that is not written in the mapping
// already has the edit's value through a `<<` merge key.
func inheritsAlready(parent, node *yaml.Node, e edit) bool {
	if node != nil || parent == nil || parent.Kind != yaml.MappingNode || !hasMappingKey(parent, "<<") {
		return false
	}
	var merged map[string]yaml.Node
	if parent.Decode(&merged) != nil {
		return false
	}
	v, ok := merged[e.path[len(e.path)-1].key]
	return ok && holdsAlready(&v, e)
}

// checkItemNames refuses a path through a list item whose name YAML does not
// read as the text it is addressed by.
func checkItemNames(root *yaml.Node, path []step) error {
	current := root
	for i, s := range path {
		if current == nil {
			return nil
		}
		if s.isItem() {
			if current.Kind != yaml.SequenceNode {
				return nil
			}
			var found *yaml.Node
			for _, item := range current.Content {
				if n := lookup(item, "name"); n != nil && n.Value == s.name {
					found = item
					if n.Tag != "!!str" {
						return fmt.Errorf("%s: the name %s is written in the config file without quotes, so it reads as a %s rather than as text. Put it in quotes there (name: %q) and save again",
							pathString(path[:i+1]), n.Value, strings.TrimPrefix(n.Tag, "!!"), n.Value)
					}
				}
			}
			current = found
			continue
		}
		current = lookup(current, s.key)
	}
	return nil
}

// openEmptyFlow rewrites the first empty one-line list or mapping an edit
// has to write into (`servers: []`, `notify: {}`) as the bare key, which
// means the same, so the edit can add lines under it.
func openEmptyFlow(root *yaml.Node, lines []string, edits []edit) ([]string, bool) {
	for _, e := range edits {
		current := root
		for i := 0; i < len(e.path) && current != nil; i++ {
			s := e.path[i]
			var next *yaml.Node
			switch {
			case s.isItem() && current.Kind == yaml.SequenceNode:
				next = itemNamed(current, s.name)
			case !s.isItem() && current.Kind == yaml.MappingNode:
				next = lookup(current, s.key)
			}
			if next == nil {
				break
			}
			if next.Style == yaml.FlowStyle && len(next.Content) == 0 && i < len(e.path)-1 {
				line := lines[next.Line-1]
				open := next.Column - 1
				close := strings.IndexAny(line[open:], "]}")
				if open >= len(line) || close < 0 {
					return nil, false
				}
				opened := append([]string{}, lines...)
				opened[next.Line-1] = strings.TrimRight(line[:open], " ") + line[open+close+1:]
				return opened, true
			}
			current = next
		}
	}
	return nil, false
}

// joinLines puts split lines back together the way the file had them.
func joinLines(lines []string, current []byte) string {
	text := strings.Join(lines, "\n")
	if bytes.HasSuffix(current, []byte("\n")) {
		text += "\n"
	}
	return text
}

// change is one move on the file's lines, made after every position has been
// worked out against the file as it was.
type change struct {
	at    int      // 0-based line to act on or insert after; -1 appends
	drop  int      // lines to remove at `at`; lines then replace them
	lines []string // lines to insert after `at`, or in place of those dropped
}

// replaceList rewrites a key that holds a list, from its key line to the end
// of its value. A list written as a block keeps its key line, comment
// included, and the column its dashes were at; one written on the key line,
// or a key with nothing after it, becomes a block under the key.
func replaceList(e edit, node, parent *yaml.Node, lines []string, indent int) change {
	key := e.path[len(e.path)-1].key
	keyLine := keyLineOf(parent, key)
	end := valueEnd(node, keyLine, lines)
	if len(e.list) == 0 {
		return change{at: keyLine, drop: end - keyLine + 1}
	}

	head := lines[keyLine]
	if node.Kind == yaml.SequenceNode && node.Style == yaml.FlowStyle && end == keyLine {
		// Written on one line, it stays on one line, with whatever comment
		// follows it.
		open := node.Column - 1
		if close := strings.Index(head[open:], "]"); close >= 0 {
			line := head[:open] + "[" + strings.Join(e.list, ", ") + "]" + head[open+close+1:]
			return change{at: keyLine, drop: 1, lines: []string{line}}
		}
	}
	col := indentWidth(head) + indent
	if k := keyNodeOf(parent, key); k != nil {
		col = k.Column - 1 + indent
	}
	block := node.Kind == yaml.SequenceNode && node.Style != yaml.FlowStyle && len(node.Content) > 0
	switch {
	case block:
		col = indentWidth(lines[node.Content[0].Line-1])
	case node.Line-1 == keyLine && node.Column-1 <= len(head):
		head = strings.TrimRight(head[:node.Column-1], " ")
	}

	out := []string{head}
	for _, item := range e.list {
		out = append(out, strings.Repeat(" ", col)+"- "+item)
	}
	return change{at: keyLine, drop: end - keyLine + 1, lines: out}
}

// valueEnd is the last line a key's value occupies.
func valueEnd(node *yaml.Node, keyLine int, lines []string) int {
	last := keyLine
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		if n.Line-1 > last {
			last = n.Line - 1
		}
		for _, c := range n.Content {
			walk(c)
		}
	}
	walk(node)

	switch {
	case node.Kind == yaml.SequenceNode && node.Style == yaml.FlowStyle:
		// The closing bracket can sit on a line of its own.
		for !strings.Contains(lines[last], "]") && last+1 < len(lines) {
			last++
		}
	case node.Kind == yaml.SequenceNode && len(node.Content) > 0:
		// An item that runs onto further lines is indented past its dash.
		dash := indentWidth(lines[node.Content[0].Line-1])
		for last+1 < len(lines) {
			next := lines[last+1]
			if strings.TrimSpace(next) == "" || indentWidth(next) <= dash {
				break
			}
			last++
		}
	}
	return last
}

func keyNodeOf(mapping *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i]
		}
	}
	return nil
}

// newBlock writes the part of a path that is not in the file yet, with every
// key of the patch that belongs under it.
//
// full is the whole path, which is what the other keys of the patch are matched
// against; missing is the part that has to be created; base is how far the
// first created level is indented, so a block written under a key that already
// exists lines up with the keys beside it.
func newBlock(full, missing []step, all []edit, indent, base int) []string {
	var block []string
	col := base

	for _, s := range missing {
		if !s.isItem() {
			block = append(block, strings.Repeat(" ", col)+s.key+":")
			col += indent
			continue
		}
		// A sequence item opens with a dash, and its keys line up after it.
		// The name is written here rather than left to the loop below, because
		// it is the key the dash has to share a line with.
		block = append(block, strings.Repeat(" ", col)+"- name: "+quoteIfNeeded(s.name))
		col += 2
	}

	for _, other := range all {
		if len(other.path) != len(full)+1 || pathString(other.path[:len(full)]) != pathString(full) {
			continue
		}
		key := other.path[len(other.path)-1]
		if key.key == "name" {
			continue // already on the dash line
		}
		if other.isList && len(other.list) == 0 {
			continue
		}
		block = append(block, other.render(col, indent)...)
	}
	return block
}

// deepestExisting returns the last step along the path that is actually in the
// file, and how much of the path it covers.
func deepestExisting(root *yaml.Node, path []step) (*yaml.Node, int) {
	for depth := len(path); depth > 0; depth-- {
		if node, _, _ := resolve(root, path[:depth]); node != nil {
			return node, depth
		}
	}
	return nil, 0
}

// resolve walks a path and returns the node it names along with the mapping or
// sequence that holds it, or nil when any step is missing.
//
// flow reports a mapping or a list written on one line anywhere along the way,
// not only at the end: a value inside `alerts: {cpu: 90}` has a position, and
// editing at it produces a broken line. Catching it here means the refusal
// names the real reason rather than arriving later as a parse error.
func resolve(root *yaml.Node, path []step) (node, parent *yaml.Node, flow bool) {
	current := root
	for i, s := range path {
		if current == nil {
			return nil, nil, false
		}
		if current.Style == yaml.FlowStyle {
			return nil, nil, true
		}

		var next *yaml.Node
		switch {
		case s.isItem():
			if current.Kind != yaml.SequenceNode {
				return nil, nil, false
			}
			next = itemNamed(current, s.name)
		default:
			if current.Kind != yaml.MappingNode {
				return nil, nil, false
			}
			next = lookup(current, s.key)
		}
		if next == nil {
			return nil, nil, false
		}
		if i == len(path)-1 {
			return next, current, next.Kind != yaml.ScalarNode && next.Style == yaml.FlowStyle
		}
		current = next
	}
	return nil, nil, false
}

// itemNamed finds the item of a sequence whose name field holds name. An item
// that is not a mapping, or has no name, is not addressable and is skipped
// rather than refused: it is somebody else's key in their file.
func itemNamed(sequence *yaml.Node, name string) *yaml.Node {
	for _, item := range sequence.Content {
		if item.Kind != yaml.MappingNode {
			continue
		}
		if value := lookup(item, "name"); value != nil && value.Value == name {
			return item
		}
	}
	return nil
}

func keyLineOf(mapping *yaml.Node, key string) int {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i].Line - 1
		}
	}
	return 0
}

// mostlyCRLF reports whether most of the file's lines end in CRLF, which is
// the ending new lines are given. A config edited on Windows and copied to a
// Pi carries CRLF; one CRLF line in an LF file is not a reason to rewrite the
// rest.
func mostlyCRLF(current []byte) bool {
	crlf := bytes.Count(current, []byte("\r\n"))
	return crlf > 0 && crlf*2 >= bytes.Count(current, []byte("\n"))
}

// siblingIndent is the column the section's own keys sit at, so an added key
// lines up with them rather than with whatever the first indented line in the
// file happens to use.
// containerIndent is how far the children of a node are pushed in.
//
// A mapping is measured by the column of its first key. A sequence is measured
// by the line its first item starts on instead: the item's first key sits
// after the dash, and the dash is where the item begins.
func containerIndent(node *yaml.Node, lines []string, fallback int) int {
	if len(node.Content) == 0 {
		return fallback
	}
	first := node.Content[0]
	if node.Kind == yaml.SequenceNode {
		// The dash is usually on the item's first line, and sometimes on a
		// line of its own above it.
		for i := first.Line - 1; i >= 0 && i < len(lines); i-- {
			t := strings.TrimSpace(lines[i])
			if strings.HasPrefix(t, "-") {
				return indentWidth(lines[i])
			}
			if i != first.Line-1 && t != "" && !strings.HasPrefix(t, "#") {
				break
			}
		}
		return fallback
	}
	if col := first.Column - 1; col > 0 {
		return col
	}
	return fallback
}

// splitLines returns the file's lines split at LF, each keeping a carriage
// return it had, so a line the save does not touch is written back exactly.
// Only the final LF is taken off; whether there was one is put back on the
// way out.
func splitLines(data []byte) []string {
	text := strings.TrimSuffix(string(data), "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func rootMapping(doc *yaml.Node) *yaml.Node {
	if len(doc.Content) == 0 {
		return nil
	}
	return doc.Content[0]
}

// sectionEnd is the last line the mapping occupies, so a new key lands inside
// it rather than after whatever follows.
func sectionEnd(node *yaml.Node, lines []string) int {
	// Every line any part of the node starts on, at any depth. Counting only
	// the lines of its own items or values stopped at a blank line or a
	// comment inside the last of them, and what was added went in there: a
	// new server took the password of the one above it.
	last := lastLine(node)

	// Then the lines that continue it — a value carried onto further lines,
	// a block scalar. They are indented at least as far as the node's own
	// keys, or past the dash for a list: a zero-indent list's dashes are at
	// the same column as the section after it. Blank lines and comments do
	// not end it by themselves; the next line with content decides.
	inner := containerIndent(node, lines, node.Column-1)
	if node.Kind == yaml.SequenceNode {
		inner++
	}
	for i := last + 1; i < len(lines); i++ {
		t := strings.TrimSpace(lines[i])
		if t == "" {
			continue
		}
		if strings.HasPrefix(t, "#") {
			// A comment indented as part of the node is part of it, so what
			// is added goes below it: `# password: old` left at the end of
			// a server read as the new server's. One further out is left
			// where it is.
			if indentWidth(lines[i]) >= inner {
				last = i
			}
			continue
		}
		if indentWidth(lines[i]) < inner {
			break
		}
		last = i
	}
	return last
}

// lastLine is the last line any node inside n starts on.
func lastLine(n *yaml.Node) int {
	last := n.Line - 1
	for _, c := range n.Content {
		if l := lastLine(c); l > last {
			last = l
		}
	}
	return last
}

// indentWidth is how far a line is pushed in. YAML indents with spaces only,
// so counting them is the whole of it.
func indentWidth(line string) int {
	return len(line) - len(strings.TrimLeft(line, " "))
}

// replaceValue rewrites the value at col and keeps the rest of the line
// exactly: an inline comment, trailing spaces, and the carriage return of a
// CRLF file.
func replaceValue(line string, col int, value string) string {
	if col-1 > len(line) {
		return line
	}
	prefix, rest := line[:col-1], line[col-1:]
	return prefix + value + rest[scalarEnd(rest):]
}

// scalarEnd is where the value at the start of rest stops, so whatever follows
// it on the line — a comment, trailing spaces — is kept.
//
// A quoted value ends at its closing quote, not at the first space: cutting
// "my topic" at the space left `topic"` behind, and the next save of a value
// the dashboard had itself written quoted was refused as unparseable. A plain
// value can hold spaces too; it ends where a comment starts.
func scalarEnd(rest string) int {
	switch {
	case strings.HasPrefix(rest, `"`):
		for i := 1; i < len(rest); i++ {
			switch rest[i] {
			case '\\':
				i++
			case '"':
				return i + 1
			}
		}
		return len(rest)
	case strings.HasPrefix(rest, "'"):
		for i := 1; i < len(rest); i++ {
			if rest[i] != '\'' {
				continue
			}
			if i+1 < len(rest) && rest[i+1] == '\'' {
				i++ // '' is a quote inside the value
				continue
			}
			return i + 1
		}
		return len(rest)
	}
	end := len(rest)
	for i := 0; i < len(rest); i++ {
		if rest[i] == '\r' || (rest[i] == '#' && i > 0 && (rest[i-1] == ' ' || rest[i-1] == '\t')) {
			end = i
			break
		}
	}
	return len(strings.TrimRight(rest[:end], " \t"))
}

func lookup(mapping *yaml.Node, key string) *yaml.Node {
	if mapping == nil || mapping.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i+1]
		}
	}
	return nil
}

// formatNumber writes a threshold the way a person would: 90 rather than 90.0,
// and 92.5 unchanged.
func formatNumber(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

var indentPattern = regexp.MustCompile(`(?m)^( +)\S`)

// indentOf recovers the indentation the file already uses, so a save does not
// reformat every line of a file it was asked to change one value in. Two
// spaces is the default because it is what homebutler writes and what most
// YAML uses.
func indentOf(current []byte) int {
	if m := indentPattern.FindSubmatch(current); m != nil {
		if n := len(m[1]); n > 0 && n <= 8 {
			return n
		}
	}
	return 2
}

// writeAtomic replaces the file at path with data.
//
// The temp file is created beside the real target rather than beside the path
// given, because a config kept in a dotfiles repository is usually a symlink:
// renaming onto the link would replace it with a regular file and quietly
// detach it from the repository.
func writeAtomic(path string, data []byte) error {
	target := path
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		target = resolved
	}

	mode := os.FileMode(0o600)
	if info, err := os.Stat(target); err == nil {
		// Never loosen, and tighten only a file that was too open to hold a
		// secret in the first place.
		if perm := info.Mode().Perm(); perm&0o077 == 0 {
			mode = perm
		}
	}

	dir := filepath.Dir(target)
	tmp, err := os.CreateTemp(dir, ".homebutler-config-*")
	if err != nil {
		return fmt.Errorf("failed to write config: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return fmt.Errorf("failed to write config: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("failed to write config: %w", err)
	}
	// Flushed before the rename: on the SD card in a Pi, a rename that lands
	// before the data does leaves an empty config after a power cut.
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("failed to write config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("failed to write config: %w", err)
	}

	// The new file has to be one homebutler would accept, or a save could
	// produce something config validate then rejects.
	if result := Validate(tmpName); result.Errors() > 0 {
		return fmt.Errorf("refusing to save: %s", firstError(result))
	}

	if err := os.Rename(tmpName, target); err != nil {
		return err
	}
	// The rename is itself a write to the directory, and until that reaches
	// the disk a power cut can bring back the old file. Not every system
	// can sync a directory, so a failure here is not the save's failure.
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// firstError names what is wrong rather than counting, so #154 has something
// to put in front of a person.
func firstError(result *ValidationResult) string {
	for _, f := range result.Findings {
		if f.Severity != SeverityError {
			continue
		}
		if f.Field != "" {
			return f.Field + ": " + f.Message
		}
		return f.Message
	}
	return "the result would be invalid"
}

// Secret is a credential inside a patch, which has three states rather than
// two: absent, replaced, or cleared.
//
// An empty string cannot mean "clear". A form submitted with the token box
// left blank sends an empty string, and reading that as "delete the token"
// destroys a working configuration because someone changed a threshold on the
// same page. Clearing is its own call.
type Secret struct {
	set   bool
	clear bool
	value string
}

// SetSecret replaces the stored value.
func SetSecret(value string) *Secret { return &Secret{set: true, value: value} }

// ClearSecret removes the stored value. Explicit, and never the result of an
// empty input.
func ClearSecret() *Secret { return &Secret{clear: true} }

// resolve reports the text to write and whether to write anything at all.
func (s *Secret) resolve() (string, bool) {
	switch {
	case s == nil:
		return "", false
	case s.clear:
		return "", true
	case s.set:
		return s.value, true
	}
	return "", false
}
