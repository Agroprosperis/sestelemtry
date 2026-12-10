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

// InitDispatchDefaultsSchema creates a site's plan limits in force by
// default — «Обмеження на всі години плану» as a setting of the site
// (ems_plan_block_client.md §15.2), one row per site (idempotent).
// Mirrored by migrations/032_dispatch_plan_defaults.sql.
func InitDispatchDefaultsSchema(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return fmt.Errorf("storage: nil pool")
	}
	if _, err := pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS dispatch_plan_defaults (
		site_id    text PRIMARY KEY,
		cfg        jsonb NOT NULL,
		updated_by text NOT NULL DEFAULT '',
		updated_at timestamptz NOT NULL DEFAULT now()
	)`); err != nil {
		return fmt.Errorf("storage: init dispatch defaults schema: %w", err)
	}
	return nil
}

// DispatchDefaults is a site's saved plan limits.
type DispatchDefaults struct {
	Cfg       json.RawMessage
	UpdatedBy string
	UpdatedAt time.Time
}

// GetDispatchDefaults is the site's saved plan limits; ok false when none.
func GetDispatchDefaults(ctx context.Context, pool *pgxpool.Pool, siteID string) (DispatchDefaults, bool, error) {
	var d DispatchDefaults
	err := pool.QueryRow(ctx, `SELECT cfg, updated_by, updated_at FROM dispatch_plan_defaults WHERE site_id = $1`, siteID).Scan(&d.Cfg, &d.UpdatedBy, &d.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, false, nil
	}
	return d, err == nil, err
}

// PutDispatchDefaults keeps the site's plan limits.
func PutDispatchDefaults(ctx context.Context, pool *pgxpool.Pool, siteID string, cfg json.RawMessage, by string) error {
	_, err := pool.Exec(ctx, `INSERT INTO dispatch_plan_defaults (site_id, cfg, updated_by) VALUES ($1, $2, $3)
		ON CONFLICT (site_id) DO UPDATE SET cfg = EXCLUDED.cfg, updated_by = EXCLUDED.updated_by, updated_at = now()`, siteID, cfg, by)
	return err
}
