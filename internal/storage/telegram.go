package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrPhoneTaken is returned when another user already has the number.
var ErrPhoneTaken = errors.New("storage: phone already registered")

// ErrTelegramLinkStale is returned by PutTelegramLink when the user no
// longer has the number the link was being made for, or was disabled.
var ErrTelegramLinkStale = errors.New("storage: user no longer matches the phone")

// Kinds of telegram_audit rows.
const (
	TelegramAuditPhoneSet     = "phone_set"
	TelegramAuditPhoneCleared = "phone_cleared"
	TelegramAuditLinked       = "linked"
	TelegramAuditUnlinked     = "unlinked"
	TelegramAuditRefused      = "link_refused"
)

// InitTelegramSchema creates the Telegram bot's tables (idempotent): its
// switch, the links between Telegram accounts and users, and the journal
// of what happened to them. users.phone belongs to InitAuthSchema, which
// has to run first. Mirrored by migrations/033_telegram.sql.
func InitTelegramSchema(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return fmt.Errorf("storage: nil pool")
	}
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS telegram_settings (
			id         smallint PRIMARY KEY DEFAULT 1 CHECK (id = 1),
			settings   jsonb NOT NULL,
			updated_at timestamptz NOT NULL DEFAULT now()
		)`,
		`CREATE TABLE IF NOT EXISTS telegram_links (
			user_id    bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
			tg_user_id bigint NOT NULL UNIQUE,
			chat_id    bigint NOT NULL,
			phone      text NOT NULL,
			linked_at  timestamptz NOT NULL DEFAULT now()
		)`,
		`CREATE TABLE IF NOT EXISTS telegram_audit (
			id         bigserial PRIMARY KEY,
			at         timestamptz NOT NULL DEFAULT now(),
			kind       text NOT NULL,
			user_id    bigint,
			tg_user_id bigint,
			detail     text NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX IF NOT EXISTS telegram_audit_user ON telegram_audit (user_id, kind, at)`,
		`CREATE INDEX IF NOT EXISTS telegram_audit_tg_user ON telegram_audit (tg_user_id, kind, at)`,
	}
	for _, s := range stmts {
		if _, err := pool.Exec(ctx, s); err != nil {
			return fmt.Errorf("storage: exec telegram schema: %w", err)
		}
	}
	return nil
}

// TelegramSettings is the bot's switch, kept in telegram_settings. The
// bot token is not here: it lives in the TELEGRAM_BOT_TOKEN environment
// variable of the telegram-bot service only.
type TelegramSettings struct {
	// Enabled: the bot answers. Off until an administrator turns it on.
	Enabled bool `json:"enabled"`
	// AllowUserIDs, when not empty, limits the bot to these users.id —
	// a pilot before everyone with a phone number is let in.
	AllowUserIDs []int64 `json:"allow_user_ids"`
}

// GetTelegramSettings returns the stored settings; the zero value (off)
// when none were ever saved.
func GetTelegramSettings(ctx context.Context, pool *pgxpool.Pool) (TelegramSettings, error) {
	var out TelegramSettings
	if pool == nil {
		return out, fmt.Errorf("storage: nil pool")
	}
	var raw []byte
	err := pool.QueryRow(ctx, `SELECT settings FROM telegram_settings WHERE id = 1`).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, fmt.Errorf("storage: query telegram settings: %w", err)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return TelegramSettings{}, fmt.Errorf("storage: decode telegram settings: %w", err)
	}
	return out, nil
}

// PutTelegramSettings stores the settings.
func PutTelegramSettings(ctx context.Context, pool *pgxpool.Pool, s TelegramSettings) error {
	if pool == nil {
		return fmt.Errorf("storage: nil pool")
	}
	if s.AllowUserIDs == nil {
		s.AllowUserIDs = []int64{}
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return fmt.Errorf("storage: encode telegram settings: %w", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO telegram_settings (id, settings) VALUES (1, $1)
		ON CONFLICT (id) DO UPDATE SET settings = EXCLUDED.settings, updated_at = now()
	`, raw); err != nil {
		return fmt.Errorf("storage: upsert telegram settings: %w", err)
	}
	return nil
}

// SetUserPhone sets (or, with an empty phone, clears) the user's number.
// phone is already normalised. A change drops the user's Telegram link in
// the same transaction — the link was proven for the old number — and is
// written to the journal with by, the users.id that made it. changed is
// false when the number is the same as before; found is false when no
// user has the id.
func SetUserPhone(ctx context.Context, pool *pgxpool.Pool, userID int64, phone string, by int64) (changed, found bool, err error) {
	if pool == nil {
		return false, false, fmt.Errorf("storage: nil pool")
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return false, false, fmt.Errorf("storage: begin set phone: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var old string
	err = tx.QueryRow(ctx, `SELECT phone FROM users WHERE id = $1 FOR UPDATE`, userID).Scan(&old)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, fmt.Errorf("storage: lock user for phone: %w", err)
	}
	if old == phone {
		return false, true, nil
	}
	if _, err := tx.Exec(ctx, `UPDATE users SET phone = $2, updated_at = now() WHERE id = $1`, userID, phone); err != nil {
		if isUniqueViolation(err) {
			return false, true, ErrPhoneTaken
		}
		return false, true, fmt.Errorf("storage: set phone: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM telegram_links WHERE user_id = $1`, userID); err != nil {
		return false, true, fmt.Errorf("storage: drop telegram link: %w", err)
	}
	kind := TelegramAuditPhoneSet
	if phone == "" {
		kind = TelegramAuditPhoneCleared
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO telegram_audit (kind, user_id, detail) VALUES ($1, $2, $3)
	`, kind, userID, fmt.Sprintf("by user %d", by)); err != nil {
		return false, true, fmt.Errorf("storage: audit phone: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, true, fmt.Errorf("storage: commit set phone: %w", err)
	}
	return true, true, nil
}

// GetUserByPhone looks an account up by its normalised number.
func GetUserByPhone(ctx context.Context, pool *pgxpool.Pool, phone string) (UserRow, bool, error) {
	if pool == nil {
		return UserRow{}, false, fmt.Errorf("storage: nil pool")
	}
	if phone == "" {
		return UserRow{}, false, nil
	}
	u, err := scanUser(pool.QueryRow(ctx, `SELECT `+userColumns+` FROM users WHERE phone = $1`, phone))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return UserRow{}, false, nil
		}
		return UserRow{}, false, fmt.Errorf("storage: query user by phone: %w", err)
	}
	return u, true, nil
}

// TelegramLink ties one Telegram account to one user. Phone is the
// number the link was proven with.
type TelegramLink struct {
	UserID   int64
	TgUserID int64
	ChatID   int64
	Phone    string
	LinkedAt time.Time
}

// PutTelegramLink links the Telegram account to the user, replacing any
// link either of them had: a user has one Telegram account and a Telegram
// account one user.
func PutTelegramLink(ctx context.Context, pool *pgxpool.Pool, l TelegramLink) error {
	if pool == nil {
		return fmt.Errorf("storage: nil pool")
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin telegram link: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `DELETE FROM telegram_links WHERE user_id = $1 OR tg_user_id = $2`, l.UserID, l.TgUserID); err != nil {
		return fmt.Errorf("storage: clear telegram link: %w", err)
	}
	// The number is checked again inside the transaction: it may have
	// changed between the bot's lookup and this insert.
	tag, err := tx.Exec(ctx, `
		INSERT INTO telegram_links (user_id, tg_user_id, chat_id, phone)
		SELECT id, $2, $3, phone FROM users WHERE id = $1 AND phone = $4 AND phone <> '' AND NOT disabled
	`, l.UserID, l.TgUserID, l.ChatID, l.Phone)
	if err != nil {
		return fmt.Errorf("storage: insert telegram link: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrTelegramLinkStale
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO telegram_audit (kind, user_id, tg_user_id) VALUES ($1, $2, $3)
	`, TelegramAuditLinked, l.UserID, l.TgUserID); err != nil {
		return fmt.Errorf("storage: audit telegram link: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit telegram link: %w", err)
	}
	return nil
}

// TelegramLinkedUser is a link together with the account it leads to.
type TelegramLinkedUser struct {
	Link TelegramLink
	User UserRow
}

// GetTelegramLinkByTgUser returns the link of a Telegram account and its
// user. A link whose number no longer matches the user's is not returned.
func GetTelegramLinkByTgUser(ctx context.Context, pool *pgxpool.Pool, tgUserID int64) (TelegramLinkedUser, bool, error) {
	var out TelegramLinkedUser
	if pool == nil {
		return out, false, fmt.Errorf("storage: nil pool")
	}
	err := pool.QueryRow(ctx, `
		SELECT user_id, tg_user_id, chat_id, l.phone, linked_at
		FROM telegram_links l JOIN users u ON u.id = l.user_id AND u.phone = l.phone
		WHERE l.tg_user_id = $1
	`, tgUserID).Scan(&out.Link.UserID, &out.Link.TgUserID, &out.Link.ChatID, &out.Link.Phone, &out.Link.LinkedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, false, nil
	}
	if err != nil {
		return out, false, fmt.Errorf("storage: query telegram link: %w", err)
	}
	user, ok, err := GetUser(ctx, pool, out.Link.UserID)
	if err != nil || !ok {
		return TelegramLinkedUser{}, false, err
	}
	out.User = user
	return out, true, nil
}

// DeleteTelegramLink removes the link of a Telegram account. The bool is
// false when it had none.
func DeleteTelegramLink(ctx context.Context, pool *pgxpool.Pool, tgUserID int64) (bool, error) {
	if pool == nil {
		return false, fmt.Errorf("storage: nil pool")
	}
	var userID int64
	err := pool.QueryRow(ctx, `DELETE FROM telegram_links WHERE tg_user_id = $1 RETURNING user_id`, tgUserID).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("storage: delete telegram link: %w", err)
	}
	if err := InsertTelegramAudit(ctx, pool, TelegramAuditUnlinked, userID, tgUserID, ""); err != nil {
		return true, err
	}
	return true, nil
}

// TelegramLinkedUserIDs is the set of users.id that have a Telegram link.
func TelegramLinkedUserIDs(ctx context.Context, pool *pgxpool.Pool) (map[int64]bool, error) {
	if pool == nil {
		return nil, fmt.Errorf("storage: nil pool")
	}
	rows, err := pool.Query(ctx, `SELECT user_id FROM telegram_links`)
	if err != nil {
		return nil, fmt.Errorf("storage: query telegram links: %w", err)
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("storage: scan telegram link: %w", err)
		}
		out[id] = true
	}
	return out, rows.Err()
}

// InsertTelegramAudit writes one journal row; a zero id is stored as NULL.
func InsertTelegramAudit(ctx context.Context, pool *pgxpool.Pool, kind string, userID, tgUserID int64, detail string) error {
	if pool == nil {
		return fmt.Errorf("storage: nil pool")
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO telegram_audit (kind, user_id, tg_user_id, detail)
		VALUES ($1, NULLIF($2, 0), NULLIF($3, 0), $4)
	`, kind, userID, tgUserID, detail); err != nil {
		return fmt.Errorf("storage: insert telegram audit: %w", err)
	}
	return nil
}

// CountTelegramAudit counts the journal rows of the kinds since the time,
// for the user (userID > 0) or the Telegram account (tgUserID > 0).
func CountTelegramAudit(ctx context.Context, pool *pgxpool.Pool, kinds []string, userID, tgUserID int64, since time.Time) (int, error) {
	if pool == nil {
		return 0, fmt.Errorf("storage: nil pool")
	}
	var n int
	err := pool.QueryRow(ctx, `
		SELECT count(*) FROM telegram_audit
		WHERE kind = ANY($1) AND at >= $4
		  AND ($2 = 0 OR user_id = $2) AND ($3 = 0 OR tg_user_id = $3)
	`, kinds, userID, tgUserID, since).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("storage: count telegram audit: %w", err)
	}
	return n, nil
}
