// Command telegram-bot is the Telegram bot of SESTelemetry.
//
// It long-polls the Bot API (outbound HTTPS only: the dashboard's domain
// is not reachable from the internet, so a webhook is not an option),
// links a Telegram account to a dashboard user by the phone number the
// user gave on the dashboard, and answers in private chats. It reads the
// database and never controls a site.
//
// The token comes from the TELEGRAM_BOT_TOKEN environment variable only.
// Without it, or while the bot is switched off in telegram_settings
// (the default), the process idles and does not talk to Telegram.
//
// config.yaml is read for the organizations' names, like the other
// daemons do; nothing in it is specific to the bot.
package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/nesh/sestelemetry/internal/config"
	"github.com/nesh/sestelemetry/internal/storage"
	"github.com/nesh/sestelemetry/internal/tgbot"
)

func main() {
	configPath := flag.String("config", "config.yaml", "path to YAML config")
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Error("config", "err", err)
		os.Exit(1)
	}
	if v := strings.TrimSpace(os.Getenv("DATABASE_URL")); v != "" {
		cfg.DatabaseURL = v
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	token := strings.TrimSpace(os.Getenv("TELEGRAM_BOT_TOKEN"))
	if token == "" {
		// Not an error: a deployment without a bot keeps this container
		// quiet instead of restarting it in a loop.
		log.Info("telegram_bot_idle", "hint", "TELEGRAM_BOT_TOKEN is not set")
		<-ctx.Done()
		return
	}
	if cfg.DatabaseURL == "" {
		log.Error("database_url missing", "hint", "set in config YAML or DATABASE_URL")
		os.Exit(1)
	}
	pool, err := storage.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Error("db_open", "err", err)
		os.Exit(1)
	}
	defer pool.Close()
	// Also owned by the API, but this service may come up first on a
	// fresh host. users.phone belongs to the auth schema.
	if err := storage.InitAuthSchema(ctx, pool); err != nil {
		log.Error("db_schema_auth", "err", err)
		os.Exit(1)
	}
	if err := storage.InitTelegramSchema(ctx, pool); err != nil {
		log.Error("db_schema_telegram", "err", err)
		os.Exit(1)
	}

	orgs := make([]tgbot.Org, 0, len(cfg.Organizations))
	for _, o := range cfg.Organizations {
		orgs = append(orgs, tgbot.Org{ID: o.ID, Name: o.Name})
	}
	client := tgbot.NewClient(token, os.Getenv("TELEGRAM_API_BASE"), nil)
	bot := &tgbot.Bot{Store: tgbot.PgStore{Pool: pool}, Send: client, Orgs: orgs, Log: log}

	log.Info("telegram_bot_start", "organizations", len(orgs))
	bot.Run(ctx, client)
	log.Info("telegram_bot_stop")
}
