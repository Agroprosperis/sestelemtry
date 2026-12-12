package tgbot

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nesh/sestelemetry/internal/auth"
	"github.com/nesh/sestelemetry/internal/storage"
)

// PgStore is the Store over the storage package's tables.
type PgStore struct {
	Pool *pgxpool.Pool
}

func (s PgStore) Settings(ctx context.Context) (storage.TelegramSettings, error) {
	settings, _, err := storage.GetTelegramSettings(ctx, s.Pool)
	return settings, err
}

func (s PgStore) BotToken(ctx context.Context) (string, error) {
	return storage.GetTelegramBotToken(ctx, s.Pool)
}

func (s PgStore) LinkByTgUser(ctx context.Context, tgUserID int64) (storage.TelegramLinkedUser, bool, error) {
	return storage.GetTelegramLinkByTgUser(ctx, s.Pool, tgUserID)
}

func (s PgStore) UserByPhone(ctx context.Context, phone string) (storage.UserRow, bool, error) {
	return storage.GetUserByPhone(ctx, s.Pool, phone)
}

func (s PgStore) UserGrants(ctx context.Context, userID int64) ([]auth.Grant, error) {
	rows, err := storage.ListRoleGrants(ctx, s.Pool, userID)
	if err != nil {
		return nil, err
	}
	out := make([]auth.Grant, 0, len(rows))
	for _, r := range rows {
		out = append(out, auth.Grant{Role: auth.Role(r.Role), OrganizationID: r.OrganizationID})
	}
	return out, nil
}

func (s PgStore) PutLink(ctx context.Context, link storage.TelegramLink) error {
	return storage.PutTelegramLink(ctx, s.Pool, link)
}

func (s PgStore) DeleteLink(ctx context.Context, tgUserID int64) (bool, error) {
	return storage.DeleteTelegramLink(ctx, s.Pool, tgUserID)
}

func (s PgStore) Audit(ctx context.Context, kind string, userID, tgUserID int64, detail string) error {
	return storage.InsertTelegramAudit(ctx, s.Pool, kind, userID, tgUserID, detail)
}

func (s PgStore) RefusalsSince(ctx context.Context, tgUserID int64, since time.Time) (int, error) {
	return storage.CountTelegramAudit(ctx, s.Pool, []string{storage.TelegramAuditRefused}, 0, tgUserID, since)
}
