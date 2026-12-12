// Command telegram-bot is the Telegram bot of SESTelemetry.
//
// It long-polls the Bot API (outbound HTTPS only: the dashboard's domain
// is not reachable from the internet, so a webhook is not an option),
// links a Telegram account to a dashboard user by the phone number the
// user gave on the dashboard, and answers in private chats. It reads the
// database and never controls a site.
//
// Its switch and the bot token are settings: an administrator of every
// organization saves them on the dashboard (telegram_settings), and the
// service reads them from the database on every round, so nothing on the
// server is edited and nothing is restarted to turn the bot on, off or
// to replace the token. While the bot is off (the default) or has no
// token, the process idles and does not talk to Telegram.
//
// TELEGRAM_BOT_TOKEN is an optional fallback for a deployment that keeps
// the token in the environment; a token saved in the settings wins.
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
	apiBase := os.Getenv("TELEGRAM_API_BASE")
	bot := &tgbot.Bot{
		Store:         tgbot.PgStore{Pool: pool},
		Orgs:          orgs,
		Log:           log,
		Connect:       func(token string) tgbot.API { return tgbot.NewClient(token, apiBase, nil) },
		FallbackToken: strings.TrimSpace(os.Getenv("TELEGRAM_BOT_TOKEN")),
	}

	log.Info("telegram_bot_start", "organizations", len(orgs))
	bot.Run(ctx)
	log.Info("telegram_bot_stop")
}
