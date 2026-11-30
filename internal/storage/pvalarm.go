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

// InitPvAlarmSchema creates the state of the alarm «СЕС дає значно менше
// прогнозу» (ems_pv_underperformance_alarm.md), one row per edge site
// (idempotent). Mirrored by migrations/028_pv_alarm.sql.
func InitPvAlarmSchema(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return fmt.Errorf("storage: nil pool")
	}
	if _, err := pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS pv_alarm_state (
		site_id     text PRIMARY KEY,
		active      boolean NOT NULL DEFAULT false,
		since       timestamptz,
		cleared_at  timestamptz,
		message     text NOT NULL DEFAULT '',
		fact_kw     double precision,
		forecast_kw double precision,
		context     jsonb,
		notified_at timestamptz,
		updated_at  timestamptz NOT NULL DEFAULT now()
	)`); err != nil {
		return fmt.Errorf("storage: init pv alarm schema: %w", err)
	}
	return nil
}

// PvAlarmState is one site's alarm.
type PvAlarmState struct {
	SiteID     string
	Active     bool
	Since      *time.Time
	ClearedAt  *time.Time
	Message    string
	FactKw     *float64
	ForecastKw *float64
	Context    json.RawMessage
	NotifiedAt *time.Time
	UpdatedAt  time.Time
}

// GetPvAlarmState reads a site's alarm; ok is false before its first.
func GetPvAlarmState(ctx context.Context, db DBTX, siteID string) (PvAlarmState, bool, error) {
	s := PvAlarmState{SiteID: siteID}
	err := db.QueryRow(ctx, `
		SELECT active, since, cleared_at, message, fact_kw, forecast_kw, context, notified_at, updated_at
		FROM pv_alarm_state WHERE site_id = $1`, siteID).
		Scan(&s.Active, &s.Since, &s.ClearedAt, &s.Message, &s.FactKw, &s.ForecastKw, &s.Context, &s.NotifiedAt, &s.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, false, nil
	}
	if err != nil {
		return s, false, err
	}
	return s, true, nil
}

// UpsertPvAlarmState stores a site's alarm; notified_at is reset when a
// new alarm goes up (since changes) and kept otherwise.
func UpsertPvAlarmState(ctx context.Context, db DBTX, s PvAlarmState) error {
	var ctxJSON any
	if len(s.Context) > 0 {
		ctxJSON = []byte(s.Context)
	}
	_, err := db.Exec(ctx, `
		INSERT INTO pv_alarm_state (site_id, active, since, cleared_at, message, fact_kw, forecast_kw, context, notified_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NULL, now())
		ON CONFLICT (site_id) DO UPDATE SET
			active = EXCLUDED.active,
			notified_at = CASE WHEN pv_alarm_state.since IS DISTINCT FROM EXCLUDED.since THEN NULL ELSE pv_alarm_state.notified_at END,
			since = EXCLUDED.since,
			cleared_at = EXCLUDED.cleared_at,
			message = EXCLUDED.message,
			fact_kw = EXCLUDED.fact_kw,
			forecast_kw = EXCLUDED.forecast_kw,
			context = EXCLUDED.context,
			updated_at = now()`,
		s.SiteID, s.Active, s.Since, s.ClearedAt, s.Message, s.FactKw, s.ForecastKw, ctxJSON)
	return err
}

// PvAlarmsToNotify are the raised alarms nobody was told about yet.
func PvAlarmsToNotify(ctx context.Context, db *pgxpool.Pool) ([]PvAlarmState, error) {
	rows, err := db.Query(ctx, `
		SELECT site_id, active, since, cleared_at, message, fact_kw, forecast_kw, context, notified_at, updated_at
		FROM pv_alarm_state WHERE active AND notified_at IS NULL ORDER BY site_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PvAlarmState
	for rows.Next() {
		var s PvAlarmState
		if err := rows.Scan(&s.SiteID, &s.Active, &s.Since, &s.ClearedAt, &s.Message, &s.FactKw, &s.ForecastKw, &s.Context, &s.NotifiedAt, &s.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// MarkPvAlarmNotified records the email for the alarm raised at since.
func MarkPvAlarmNotified(ctx context.Context, db DBTX, siteID string, since, at time.Time) error {
	_, err := db.Exec(ctx, `UPDATE pv_alarm_state SET notified_at = $3 WHERE site_id = $1 AND since = $2`, siteID, since, at)
	return err
}
