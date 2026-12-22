package mcp

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/system"
)

// Prepare and Execute are tools/call without the JSON-RPC around it, for a
// caller in this process. The chat answers with the same tools an MCP client
// calls, and if it decided for itself what a tool may do under a ceiling, or
// how a tool runs, the two would drift: a tool reclassified here and not
// there, or report saving a snapshot under one read mode and not the other.
// handleToolCall goes through the same two functions, so it cannot.

// Refusal is a call the ceiling does not allow. Error is the sentence MCP has
// always answered with; a caller with a ceiling of its own, such as the
// chat's chat.max_risk, builds its own sentence from the fields.
type Refusal struct {
	Tool    string
	Risk    capability.Risk
	MaxRisk capability.Risk
}

func (r *Refusal) Error() string {
	return fmt.Sprintf("tool %q is not available: this server was started with --max-risk %s, and %s is classed %s",
		r.Tool, r.MaxRisk, r.Tool, r.Risk)
}

// Call is a tool call the ceiling allows, with the arguments it will run with.
type Call struct {
	Tool string
	Args map[string]any
	// Risk is what this call does to the machine with these arguments. It is
	// the registry's class, except for a readModeTools call carrying the
	// arguments that keep it from writing — report with no_save — which is a
	// read whatever the ceiling. A name the registry does not know counts as
	// destructive, as it does in allowedFor.
	Risk capability.Risk
}

// Prepare decides a call the way tools/call does: a *Refusal when the
// ceiling does not allow it, otherwise the call with any arguments the
// ceiling forces on it.
func (s *Server) Prepare(name string, args map[string]any) (Call, error) {
	ok, forced := s.allowed(name)
	if !ok {
		c, _ := capability.For(name)
		return Call{}, &Refusal{Tool: name, Risk: c.Risk, MaxRisk: s.maxRisk}
	}
	if len(forced) > 0 {
		merged := make(map[string]any, len(args)+len(forced))
		for k, v := range args {
			merged[k] = v
		}
		for k, v := range forced {
			merged[k] = v
		}
		args = merged
	}
	return Call{Tool: name, Args: args, Risk: effectiveRisk(name, args)}, nil
}

// effectiveRisk is the class of a call once its arguments are known.
func effectiveRisk(name string, args map[string]any) capability.Risk {
	c, ok := capability.For(name)
	if !ok {
		return capability.RiskDestructive
	}
	if forced, ok := readModeTools[name]; ok {
		carried := true
		for k, v := range forced {
			if !reflect.DeepEqual(args[k], v) {
				carried = false
				break
			}
		}
		if carried {
			return capability.RiskRead
		}
	}
	return c.Risk
}

// ListTools is tools/list for this server's ceiling: the tools Prepare
// allows, as an MCP client would be shown them. The chat offers a model the
// same list, so a model cannot be shown a tool an agent would not be.
func (s *Server) ListTools() []capability.Definition {
	return s.listedTools()
}

// Execute runs a call Prepare allowed.
func (s *Server) Execute(call Call) (any, error) {
	return s.executeTool(call.Tool, call.Args)
}

// Check refuses a prepared call that could not run as it reads: a tool the
// registry does not know, arguments the tool's own rules refuse, or a server
// the config does not name or the tool cannot be pointed at. A caller that
// asks a person before running a call uses it so nobody is asked to approve
// something that would only fail.
//
// tools/call does not go through it. MCP has always let an unknown name
// reach executeTool and answered with that error, and its answers stay as
// they were; the rules here are the ones executeTool applies, checked first.
func (s *Server) Check(call Call) error {
	c, ok := capability.For(call.Tool)
	if !ok {
		return fmt.Errorf("unknown tool: %s", call.Tool)
	}
	// An argument the schema does not declare would be ignored when the
	// call runs, and shown when it is proposed: a name a model chose, such
	// as "Risk", reads as part of the proposal and does nothing.
	for _, name := range sortedKeys(call.Args) {
		// server has rules of its own below, with a better answer.
		if _, declared := c.Tool.InputSchema.Properties[name]; !declared && name != "server" {
			return fmt.Errorf("tool %q has no argument %q", call.Tool, name)
		}
	}
	if err := validateContainerArgs(call.Tool, call.Args); err != nil {
		return err
	}
	server := stringArg(call.Args, "server")
	if server == "" {
		return nil
	}
	if c.Supports(capability.TargetProxmox) {
		return fmt.Errorf("tool %q cannot be pointed at a server; use endpoint", call.Tool)
	}
	var srv *config.ServerConfig
	if s.cfg != nil {
		srv = s.cfg.FindServer(server)
	}
	if srv == nil {
		return fmt.Errorf("server %q not found in config", server)
	}
	if !srv.Local && !c.Supports(capability.TargetServer) {
		return fmt.Errorf("tool %q cannot be pointed at a server", call.Tool)
	}
	return nil
}

// CheckStrict is Check for a call that a person is about to be asked to
// approve, and that arrived as JSON. What they read has to be what runs, and
// the helpers a tool reads its arguments with convert a value of another type
// or leave it out: "true" runs as true, 3.7 as 3, null as a server called
// <nil>, and a number in a list of paths is not in the list. So the arguments
// have to be what the tool's schema says, and nothing is converted.
//
// It does not say whether the call can be shown whole. Where it is shown
// decides that.
func (s *Server) CheckStrict(call Call) error {
	c, ok := capability.For(call.Tool)
	if !ok {
		return fmt.Errorf("unknown tool: %s", call.Tool)
	}
	schema := c.Tool.InputSchema
	for _, name := range sortedKeys(call.Args) {
		p, declared := schema.Properties[name]
		if !declared {
			return fmt.Errorf("tool %q has no argument %q", call.Tool, name)
		}
		if err := matches(fmt.Sprintf("argument %q", name), p, call.Args[name]); err != nil {
			return fmt.Errorf("tool %q: %w", call.Tool, err)
		}
	}
	for _, name := range schema.Required {
		v, given := call.Args[name]
		// A tool reads an empty string as an argument that was not sent.
		if text, isText := v.(string); !given || isText && strings.TrimSpace(text) == "" {
			return fmt.Errorf("tool %q: argument %q is required", call.Tool, name)
		}
	}
	if _, confirms := schema.Properties["confirm"]; confirms && call.Args["confirm"] != true {
		return fmt.Errorf("tool %q: argument \"confirm\" must be true", call.Tool)
	}
	return s.Check(call)
}

// matches is the rule of its schema that a value decoded from JSON breaks. what
// names the value.
func matches(what string, p capability.Property, v any) error {
	switch p.Type {
	case "string":
		text, ok := v.(string)
		switch {
		case !ok:
			return fmt.Errorf("%s must be a string", what)
		case strings.HasPrefix(text, "-"):
			// Some values become words of a command line on another server,
			// where this one would be read as a flag.
			return fmt.Errorf("%s must not start with \"-\"", what)
		case len(p.Enum) > 0 && !slices.Contains(p.Enum, text):
			return fmt.Errorf("%s must be one of %s", what, strings.Join(p.Enum, ", "))
		}
	case "integer":
		n, ok := v.(float64)
		switch {
		case !ok || n != math.Trunc(n):
			return fmt.Errorf("%s must be a whole number", what)
		case math.Signbit(n):
			return fmt.Errorf("%s must not be negative", what)
		case n > min(1<<53-1, math.MaxInt):
			// Past this a number in JSON is not read as the one written.
			return fmt.Errorf("%s is too large", what)
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return fmt.Errorf("%s must be true or false", what)
		}
	case "array":
		list, ok := v.([]any)
		if !ok || p.Items == nil {
			return fmt.Errorf("%s must be a list", what)
		}
		for i, item := range list {
			which := fmt.Sprintf("item %d of %s", i+1, what)
			if item == "" {
				return fmt.Errorf("%s must not be empty", which) // it would be left out
			}
			if err := matches(which, *p.Items, item); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("%s is a %s, which cannot be checked", what, p.Type)
	}
	return nil
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// ErrorText is what a failed call answers with. Most errors are their own
// sentence; a container that cannot see its host gets the one serve shows,
// which names both ways out.
func ErrorText(err error) string {
	if errors.Is(err, system.ErrContainerCannotSeeHost) {
		return system.ContainerCannotSeeHost
	}
	return err.Error()
}
