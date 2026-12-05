package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Higangssh/homebutler/internal/chat"
	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/mcp"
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
// and returns a channel closed once it has stopped. One that cannot start is
// reported and left out rather than stopping the monitors, which are why
// this process exists — the same call watch start makes for alert rules that
// do not load, and the one a supervisor needs, since exiting here would only
// restart the process into the same refusal every few seconds.
func startWatchChat(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	if cfg == nil || !cfg.Chat.Enabled {
		close(done)
		return done
	}
	bot, err := newChatBot(cfg, cfgPath, chat.DefaultAPIURL, false, os.Stderr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: %v\n  The monitors run without it; `homebutler config validate` lists the same problems.\n", err)
		close(done)
		return done
	}
	fmt.Println("  Chat: answering on Telegram")
	go func() {
		defer close(done)
		runChat(ctx, bot.Run)
	}()
	return done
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

	srv := mcp.NewServer(c, Version, demo)
	if err := srv.SetMaxRisk(c.Chat.Risk()); err != nil {
		return nil, err
	}
	srv.SetConfigPath(path)

	opts := chat.Options{
		Token:        c.Notify.Telegram.BotToken,
		APIURL:       apiURL,
		AllowedUsers: c.Chat.AllowedUsers,
		MaxRisk:      c.Chat.Risk(),
		Tools:        srv,
		AuditPath:    c.Chat.AuditLogPath(),
		Log:          log,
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
	return chat.New(opts)
}
