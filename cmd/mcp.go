package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/chat"
	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/mcp"
	"github.com/spf13/cobra"
)

// answerWithin is how long the owner has to answer, as a duration, and five
// minutes when it is empty. Only a test's own build sets it, with -ldflags -X:
// there is no flag, key or environment variable for it.
var answerWithin string

func newMCPCmd() *cobra.Command {
	var demo, requireApproval bool
	var maxRisk, apiURL string

	cmd := &cobra.Command{
		Use:   "mcp",
		Args:  cobra.NoArgs,
		Short: "Start MCP server (JSON-RPC over stdio)",
		Long: `Start the Model Context Protocol server for AI agent integration.

With an mcp.approval block in the config, a call that changes something runs
only after the owner approves it on Telegram. When the block cannot be used the
server still starts and answers reads, and refuses what it would have to ask
about. The config is read at the start only.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkTestAPI(apiURL); err != nil {
				return err
			}
			if err := loadConfig(); err != nil {
				return err
			}
			srv := mcp.NewServer(cfg, Version, demo)
			if err := srv.SetMaxRisk(capability.Risk(maxRisk)); err != nil {
				return err
			}
			// So config_validate checks the file this server is running on
			// rather than resolving one of its own.
			srv.SetConfigPath(cfgPath)
			if err := setApproval(srv, cfg, requireApproval, apiURL, cmd.ErrOrStderr()); err != nil {
				return err
			}
			return srv.Run()
		},
	}

	cmd.Flags().BoolVar(&demo, "demo", false, "Run with realistic demo data")
	cmd.Flags().StringVar(&maxRisk, "max-risk", string(capability.RiskDestructive),
		"Highest tool risk to offer: read, write or destructive. With read, an agent can look but this server changes nothing; report runs without saving a snapshot, and install_update only as a dry run")
	cmd.Flags().BoolVar(&requireApproval, "require-approval", false,
		"Refuse every write and destructive tool unless the config has an mcp.approval block that can be used, so a config that is not found does not turn approval off")
	cmd.Flags().StringVar(&apiURL, "api-url", "", "Bot API to ask through instead of Telegram, on this computer only")
	_ = cmd.Flags().MarkHidden("api-url")
	return cmd
}

// checkTestAPI refuses an --api-url that is not on this computer. Whoever
// answers there says who pressed Approve, and is sent the bot token. The flag
// is for tests against a fake Bot API. An agent does not choose the flags of
// the server it talks to, and one that can start its own server, or edit the
// client's config, needs no fake Telegram to get around approval: it can leave
// the approval out, or run docker. What is left is somebody copying a command
// line with an address in it, or a network between here and there, and a
// loopback address has neither. A name is refused too, because what it resolves
// to is decided somewhere else.
func checkTestAPI(raw string) error {
	if raw == "" {
		return nil
	}
	if u, err := url.Parse(raw); err == nil && u.Scheme == "http" && u.User == nil {
		if ip := net.ParseIP(u.Hostname()); ip != nil && ip.IsLoopback() {
			return nil
		}
	}
	return errors.New("--api-url is for testing and takes a loopback address only, such as http://127.0.0.1:8081")
}

// setApproval makes srv ask before it changes something, if the config says so
// or required does, and says on log that it does.
func setApproval(srv *mcp.Server, c *config.Config, required bool, apiURL string, log io.Writer) error {
	if c.MCP == nil && !required {
		return nil
	}
	risk, asker, err := newApprover(c, apiURL, log)
	if err != nil {
		// The server starts, because one that does not cannot tell the agent
		// why, and an agent can pass that on. Everything that changes
		// something is refused, whatever min_risk says.
		_, _ = fmt.Fprintf(log, "approval: every write and destructive tool is refused: %v\n", err)
		return srv.SetApprover(cannotAsk{err}, capability.RiskWrite)
	}
	which := "write and destructive tools run"
	if risk == capability.RiskDestructive {
		which = "destructive tools run"
	}
	where := "on Telegram"
	if apiURL != "" {
		where = "at " + apiURL + ", which is not Telegram"
	}
	_, _ = fmt.Fprintf(log, "approval: %s only after the owner approves them %s\n", which, where)
	return srv.SetApprover(asker, risk)
}

// newApprover is what the config says to ask, and from which risk on. The error
// completes "the owner has to approve it first, and ...".
func newApprover(c *config.Config, apiURL string, log io.Writer) (capability.Risk, mcp.Approver, error) {
	if c.MCP == nil {
		return "", nil, fmt.Errorf("this server was started with --require-approval but %s", noApprovalBlock(c))
	}
	if problems := c.MCPProblems(); len(problems) > 0 {
		said := make([]string, 0, len(problems))
		for _, p := range problems {
			said = append(said, p.Field+": "+strings.TrimSuffix(p.Message, "."))
		}
		in := " in " + c.Path
		if c.Source == config.SourceNone || c.Source == config.SourceCwd {
			in = "" // the problem says which file it is about
		}
		return "", nil, fmt.Errorf("its settings%s cannot be used (%s)", in, strings.Join(said, "; "))
	}
	home, err := os.UserHomeDir()
	if err == nil && !filepath.IsAbs(home) {
		err = fmt.Errorf("the home directory %q is not a full path", home)
	}
	if err != nil {
		// Beside the working directory it would be a count of its own for
		// every folder a client starts in, and no limit at all.
		return "", nil, fmt.Errorf("there is no place to keep the records of it (%w)", err)
	}
	within, _ := time.ParseDuration(answerWithin)
	asker, err := chat.NewAsker(chat.AskOptions{
		Token:    c.MCP.Approval.BotToken,
		APIURL:   apiURL,
		Approver: c.MCP.Approval.Approver,
		Dir:      filepath.Join(home, ".homebutler", "approval"),
		Within:   within,
		Log:      log,
	})
	if err != nil {
		return "", nil, err
	}
	return c.MCP.Approval.Risk(), asker.ForMCP(), nil
}

// noApprovalBlock says why no mcp block was loaded.
func noApprovalBlock(c *config.Config) string {
	switch path := config.Resolve(cfgPath); {
	case c.Path != "":
		return c.Path + " has no mcp.approval block"
	case path != "":
		return "the config file " + path + " does not exist"
	}
	return "no config file was found"
}

// cannotAsk is the Approver of a server that has nobody to ask.
type cannotAsk struct{ why error }

func (c cannotAsk) Ask(context.Context, mcp.ApprovalQuestion) (mcp.Approval, error) {
	return nil, &mcp.NotApproved{Status: mcp.ApprovalUnavailable, Reason: c.why.Error()}
}
