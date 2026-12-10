package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// InitViewPrefsSchema creates a user's choices of how a screen looks, by
// site — the plan chart's hidden lines (ems_plan_block_client.md §15.1
// п.5) — so they follow him from the tablet to the computer (idempotent).
// Mirrored by migrations/031_user_view_prefs.sql.
func InitViewPrefsSchema(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return fmt.Errorf("storage: nil pool")
	}
	if _, err := pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS user_view_prefs (
		user_email text NOT NULL,
		site_id    text NOT NULL,
		view       text NOT NULL,
		value      jsonb NOT NULL,
		updated_at timestamptz NOT NULL DEFAULT now(),
		PRIMARY KEY (user_email, site_id, view)
	)`); err != nil {
		return fmt.Errorf("storage: init view prefs schema: %w", err)
	}
	return nil
}

// GetViewPref is the user's choice for the view on the site; nil when he
// has made none.
func GetViewPref(ctx context.Context, pool *pgxpool.Pool, email, siteID, view string) (json.RawMessage, error) {
	var v json.RawMessage
	err := pool.QueryRow(ctx, `SELECT value FROM user_view_prefs WHERE user_email = $1 AND site_id = $2 AND view = $3`, email, siteID, view).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return v, err
}

// PutViewPref keeps the user's choice for the view on the site.
func PutViewPref(ctx context.Context, pool *pgxpool.Pool, email, siteID, view string, value json.RawMessage) error {
	_, err := pool.Exec(ctx, `INSERT INTO user_view_prefs (user_email, site_id, view, value) VALUES ($1, $2, $3, $4)
		ON CONFLICT (user_email, site_id, view) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, email, siteID, view, value)
	return err
}
