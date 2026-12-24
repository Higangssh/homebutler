package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Higangssh/homebutler/internal/chat"
	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/ledger"
	"github.com/Higangssh/homebutler/internal/mcp"
	"github.com/Higangssh/homebutler/internal/watch"
	"github.com/spf13/cobra"
)

func newChatCmd() *cobra.Command {
	var demo bool
	var apiURL string

	cmd := &cobra.Command{
		Use:   "chat",
		Args:  cobra.NoArgs,
		Short: "Answer commands from Telegram, and ask before acting",
		Long: `Long-poll Telegram and answer /status, /report, /changes and /doctor from the
users in chat.allowed_users. Anything above read is proposed with Approve and
Decline buttons, and runs only when the person who asked approves it.

With chat.model set, a message that is not a command is answered by that
model through the same tools. It runs reads, and can only propose the rest.

With chat.digest.at set, it sends the allowed users a digest once a day.

watch start runs the same chat when chat.enabled is true; run this instead when
nothing is being watched. Only one process can read a bot's updates at a time.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := loadConfig(); err != nil {
				return err
			}
			bot, err := newChatBot(cfg, cfgPath, apiURL, demo, os.Stderr)
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			return bot.Run(ctx)
		},
	}

	cmd.Flags().BoolVar(&demo, "demo", false, "Answer with demo data instead of this machine's")
	// For a self-hosted Bot API server, and for testing against a fake one.
	cmd.Flags().StringVar(&apiURL, "api-url", chat.DefaultAPIURL, "Telegram Bot API base URL")
	_ = cmd.Flags().MarkHidden("api-url")
	return cmd
}

// startWatchChat runs the chat inside watch start when chat.enabled is true,
// and returns a channel closed once it has stopped, and the chat, which is
// nil when it is not running. One that cannot start is
// reported and left out rather than stopping the monitors, which are why
// this process exists — the same call watch start makes for alert rules that
// do not load, and the one a supervisor needs, since exiting here would only
// restart the process into the same refusal every few seconds.
func startWatchChat(ctx context.Context, apiURL string) (<-chan struct{}, *chat.Bot) {
	done := make(chan struct{})
	if cfg == nil || !cfg.Chat.Enabled {
		close(done)
		return done, nil
	}
	bot, err := newChatBot(cfg, cfgPath, apiURL, false, os.Stderr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: %v\n  The monitors run without it; `homebutler config validate` lists the same problems.\n", err)
		close(done)
		return done, nil
	}
	fmt.Println("  Chat: answering on Telegram")
	go func() {
		defer close(done)
		runChat(ctx, bot.Run)
	}()
	return done, bot
}

// alertThroughChat has the watcher's alerts also arrive as chat messages,
// with context and buttons. Which incidents are told, and how often, stays
// watch.notify's decision. When notify.telegram.chat_id is the private chat
// of a user the chat already alerts, an alert the chat took skips the plain
// Telegram line there, so one incident reaches the phone once; a chat_id
// that is a group, a channel or someone else keeps getting the plain line.
func alertThroughChat(n *watch.WatchNotifier, bot *chat.Bot, c *config.Config) {
	if bot == nil {
		return
	}
	if n == nil {
		fmt.Println("  Chat: incidents are not sent to the chat while watch.notify.enabled is false")
		return
	}
	n.Chat = bot
	n.CoveredChat = coveredChat(c)
	fmt.Println("  Chat: incidents watch.notify tells you about arrive with their context")
}

// coveredChat is notify.telegram.chat_id when it is one of the chat's
// allowed users, and zero otherwise. A private chat's ID is its user's ID.
func coveredChat(c *config.Config) int64 {
	if c == nil || c.Notify.Telegram == nil {
		return 0
	}
	id, err := strconv.ParseInt(strings.TrimSpace(c.Notify.Telegram.ChatID), 10, 64)
	if err != nil || !slices.Contains(c.Chat.AllowedUsers, id) {
		return 0
	}
	return id
}

// runChat runs the chat and keeps a panic in it from reaching the process.
// The chat already recovers per update; this is for anything outside one,
// because an unrecovered panic in any goroutine ends watch start and every
// monitor with it.
func runChat(ctx context.Context, run func(context.Context) error) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(os.Stderr, "warning: the chat stopped after a panic: %v\n  The monitors keep running.\n", r)
		}
	}()
	_ = run(ctx)
}

// waitForChat gives the chat as long as the monitors get to stop.
func waitForChat(done <-chan struct{}) {
	select {
	case <-done:
	case <-time.After(monitorStopTimeout):
		fmt.Fprintf(os.Stderr, "warning: chat did not stop within %s; exiting anyway\n", monitorStopTimeout)
	}
}

// chatToolServer runs the chat's tools, which the action ledger records as the
// chat's and not as an MCP client's.
func chatToolServer(c *config.Config, path string, demo bool) *mcp.Server {
	srv := mcp.NewServer(c, Version, demo)
	srv.SetConfigPath(path)
	srv.SetOrigin(ledger.Origin{Via: ledger.ViaChat})
	return srv
}

// newChatBot builds the chat from config, or says why it cannot start. The
// refusal is config validate's list, so the two never disagree.
func newChatBot(c *config.Config, path, apiURL string, demo bool, log io.Writer) (*chat.Bot, error) {
	if c == nil {
		return nil, errors.New("chat needs a config file with notify.telegram and chat blocks")
	}
	if !c.Chat.Enabled {
		return nil, errors.New("chat.enabled is not true in the config; the chat starts only when it is")
	}
	if problems := c.ChatProblems(); len(problems) > 0 {
		lines := make([]string, 0, len(problems))
		for _, p := range problems {
			lines = append(lines, fmt.Sprintf("  %s: %s", p.Field, p.Message))
		}
		return nil, fmt.Errorf("chat will not start:\n%s", strings.Join(lines, "\n"))
	}

	srv := chatToolServer(c, path, demo)
	if err := srv.SetMaxRisk(c.Chat.Risk()); err != nil {
		return nil, err
	}

	opts := chat.Options{
		Token:        c.Notify.Telegram.BotToken,
		APIURL:       apiURL,
		AllowedUsers: c.Chat.AllowedUsers,
		MaxRisk:      c.Chat.Risk(),
		Tools:        srv,
		AuditPath:    c.Chat.AuditLogPath(),
		Log:          log,
		Host:         c.HostLabel(),
	}
	if m := c.Chat.Model; m != nil {
		opts.Model = &chat.ModelOptions{
			Provider: m.Provider,
			Model:    m.Model,
			APIKey:   m.APIKey,
			BaseURL:  m.BaseURL,
			Local:    m.IsLocal(),
		}
	} else {
		// Only asked whether it is there, and only when someone writes in
		// plain words; nothing is sent to a model nobody configured.
		opts.OllamaURL = chat.OllamaURL
	}
	if d := c.Chat.Digest; d != nil {
		hour, minute, _ := d.DigestTime()
		opts.Digest = &chat.DigestOptions{Hour: hour, Minute: minute}
	}
	return chat.New(opts)
}
