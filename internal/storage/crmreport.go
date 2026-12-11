package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nesh/sestelemetry/internal/crmreport"
)

// InitCrmOutageSchema creates the tables of the daily outage reports to
// the CRM (idempotent) and gives a fresh database the passports of the
// known elevators. The API process owns them: it runs the sync and serves
// the settings page and the station passports. Mirrored by
// migrations/030_crm_outage_reports.sql, 031_crm_outage_origin.sql and
// 033_crm_outage_voltage.sql.
func InitCrmOutageSchema(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return fmt.Errorf("storage: nil pool")
	}
	stmts := []string{
		// The integration's switch and address, edited on the «Звіти
		// відключень у CRM» page: one row. Off until an administrator
		// switches it on.
		`CREATE TABLE IF NOT EXISTS crm_outage_settings (
			id         smallint PRIMARY KEY DEFAULT 1 CHECK (id = 1),
			enabled    boolean NOT NULL DEFAULT false,
			url        text NOT NULL DEFAULT '',
			updated_at timestamptz NOT NULL DEFAULT now()
		)`,
		// The Origin header the CRM's gateway wants; empty sends none.
		`ALTER TABLE crm_outage_settings ADD COLUMN IF NOT EXISTS origin text NOT NULL DEFAULT ''`,
		// A site's CRM passport: the legal entity it reports for and its
		// sender id. A cleared field stays as an empty string, so the
		// seed below never brings an edited value back.
		`CREATE TABLE IF NOT EXISTS crm_outage_sites (
			organization_id text PRIMARY KEY,
			edrpou          text NOT NULL DEFAULT '',
			sender_id       text NOT NULL DEFAULT '',
			updated_at      timestamptz NOT NULL DEFAULT now()
		)`,
		// One report per site and Kyiv civil day, with the exact body that
		// went out. attempted_at is the last POST, checked_at the last
		// time the day was computed, sent_at the last time the CRM took it.
		`CREATE TABLE IF NOT EXISTS crm_outage_reports (
			organization_id text NOT NULL,
			report_date     date NOT NULL,
			status          text NOT NULL,
			event_count     integer NOT NULL DEFAULT 0,
			coverage_pct    double precision NOT NULL DEFAULT 0,
			http_status     integer NOT NULL DEFAULT 0,
			error_code      text NOT NULL DEFAULT '',
			error_message   text NOT NULL DEFAULT '',
			payload         jsonb,
			checked_at      timestamptz NOT NULL DEFAULT now(),
			attempted_at    timestamptz,
			sent_at         timestamptz,
			PRIMARY KEY (organization_id, report_date)
		)`,
	}
	for _, stmt := range stmts {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("storage: init crm outage schema: %w", err)
		}
	}
	// The incomers' voltage relays (encombi_di_bits) a site's grid is read
	// from; 0 reads the breakers. Added once: the sites that had passports
	// before take the seed's mask then, an edited one is never overwritten.
	var hadMask bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns
		WHERE table_name = 'crm_outage_sites' AND column_name = 'grid_voltage_mask')`).Scan(&hadMask); err != nil {
		return fmt.Errorf("storage: init crm outage schema: %w", err)
	}
	for _, stmt := range []string{
		`ALTER TABLE crm_outage_sites ADD COLUMN IF NOT EXISTS grid_voltage_mask integer NOT NULL DEFAULT 0`,
		`ALTER TABLE crm_outage_reports ADD COLUMN IF NOT EXISTS signal text NOT NULL DEFAULT ''`,
	} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("storage: init crm outage schema: %w", err)
		}
	}
	for _, s := range crmreport.SeedSites {
		if _, err := pool.Exec(ctx, `
			INSERT INTO crm_outage_sites (organization_id, edrpou, sender_id, grid_voltage_mask)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (organization_id) DO NOTHING`,
			s.OrganizationID, s.EDRPOU, s.SenderID, s.GridVoltageMask); err != nil {
			return fmt.Errorf("storage: seed crm outage site %s: %w", s.OrganizationID, err)
		}
		if !hadMask && s.GridVoltageMask > 0 {
			if _, err := pool.Exec(ctx, `UPDATE crm_outage_sites SET grid_voltage_mask = $2
				WHERE organization_id = $1 AND grid_voltage_mask = 0`, s.OrganizationID, s.GridVoltageMask); err != nil {
				return fmt.Errorf("storage: seed crm outage mask %s: %w", s.OrganizationID, err)
			}
		}
	}
	return nil
}

// CrmOutageStore keeps the CRM reports' settings, passports and ledger and
// reads the grid from the telemetry. It implements crmreport.Store.
type CrmOutageStore struct {
	pool *pgxpool.Pool
}

var _ crmreport.Store = (*CrmOutageStore)(nil)

// NewCrmOutageStore wraps pool.
func NewCrmOutageStore(pool *pgxpool.Pool) *CrmOutageStore {
	return &CrmOutageStore{pool: pool}
}

// Settings returns the integration's settings and whether anything was
// saved.
func (s *CrmOutageStore) Settings(ctx context.Context) (crmreport.Settings, bool, error) {
	var out crmreport.Settings
	err := s.pool.QueryRow(ctx, `SELECT enabled, url, origin FROM crm_outage_settings WHERE id = 1`).Scan(&out.Enabled, &out.URL, &out.Origin)
	if errors.Is(err, pgx.ErrNoRows) {
		return crmreport.Settings{}, false, nil
	}
	if err != nil {
		return crmreport.Settings{}, false, fmt.Errorf("storage: crm outage settings: %w", err)
	}
	return out, true, nil
}

// SaveSettings stores the integration's settings.
func (s *CrmOutageStore) SaveSettings(ctx context.Context, settings crmreport.Settings) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO crm_outage_settings (id, enabled, url, origin, updated_at)
		VALUES (1, $1, $2, $3, now())
		ON CONFLICT (id) DO UPDATE SET
			enabled    = EXCLUDED.enabled,
			url        = EXCLUDED.url,
			origin     = EXCLUDED.origin,
			updated_at = now()`, settings.Enabled, settings.URL, settings.Origin)
	if err != nil {
		return fmt.Errorf("storage: save crm outage settings: %w", err)
	}
	return nil
}

// Sites returns every passport.
func (s *CrmOutageStore) Sites(ctx context.Context) ([]crmreport.Site, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT organization_id, edrpou, sender_id, grid_voltage_mask, updated_at
		FROM crm_outage_sites
		ORDER BY organization_id`)
	if err != nil {
		return nil, fmt.Errorf("storage: query crm outage sites: %w", err)
	}
	defer rows.Close()
	var out []crmreport.Site
	for rows.Next() {
		var site crmreport.Site
		if err := rows.Scan(&site.OrganizationID, &site.EDRPOU, &site.SenderID, &site.GridVoltageMask, &site.UpdatedAt); err != nil {
			return nil, fmt.Errorf("storage: scan crm outage site: %w", err)
		}
		out = append(out, site)
	}
	return out, rows.Err()
}

// Site returns one passport and whether it was ever saved.
func (s *CrmOutageStore) Site(ctx context.Context, organizationID string) (crmreport.Site, bool, error) {
	var site crmreport.Site
	err := s.pool.QueryRow(ctx, `
		SELECT organization_id, edrpou, sender_id, grid_voltage_mask, updated_at
		FROM crm_outage_sites WHERE organization_id = $1`, organizationID).
		Scan(&site.OrganizationID, &site.EDRPOU, &site.SenderID, &site.GridVoltageMask, &site.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return crmreport.Site{OrganizationID: organizationID}, false, nil
	}
	if err != nil {
		return crmreport.Site{}, false, fmt.Errorf("storage: crm outage site: %w", err)
	}
	return site, true, nil
}

// SaveSite stores a passport; empty fields stay as empty strings.
func (s *CrmOutageStore) SaveSite(ctx context.Context, site crmreport.Site) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO crm_outage_sites (organization_id, edrpou, sender_id, grid_voltage_mask, updated_at)
		VALUES ($1, $2, $3, $4, now())
		ON CONFLICT (organization_id) DO UPDATE SET
			edrpou            = EXCLUDED.edrpou,
			sender_id         = EXCLUDED.sender_id,
			grid_voltage_mask = EXCLUDED.grid_voltage_mask,
			updated_at        = now()`, site.OrganizationID, site.EDRPOU, site.SenderID, site.GridVoltageMask)
	if err != nil {
		return fmt.Errorf("storage: save crm outage site: %w", err)
	}
	return nil
}

const crmReportColumns = `organization_id, to_char(report_date, 'YYYY-MM-DD'), status, event_count, coverage_pct,
	http_status, error_code, error_message, payload, checked_at, attempted_at, sent_at, signal`

func scanCrmReport(row pgx.Row) (crmreport.Report, error) {
	var (
		r         crmreport.Report
		status    string
		payload   []byte
		attempted *time.Time
	)
	if err := row.Scan(&r.OrganizationID, &r.Date, &status, &r.EventCount, &r.CoveragePct,
		&r.HTTPStatus, &r.ErrorCode, &r.ErrorMessage, &payload, &r.CheckedAt, &attempted, &r.SentAt, &r.Signal); err != nil {
		return crmreport.Report{}, err
	}
	r.Status = crmreport.ReportStatus(status)
	if attempted != nil {
		r.AttemptedAt = *attempted
	}
	if len(payload) > 0 {
		var b crmreport.Body
		if err := json.Unmarshal(payload, &b); err != nil {
			return crmreport.Report{}, fmt.Errorf("decode payload: %w", err)
		}
		r.Payload = &b
	}
	return r, nil
}

// Report returns one site's day from the ledger.
func (s *CrmOutageStore) Report(ctx context.Context, organizationID, date string) (crmreport.Report, bool, error) {
	r, err := scanCrmReport(s.pool.QueryRow(ctx,
		`SELECT `+crmReportColumns+` FROM crm_outage_reports WHERE organization_id = $1 AND report_date = $2::date`,
		organizationID, date))
	if errors.Is(err, pgx.ErrNoRows) {
		return crmreport.Report{}, false, nil
	}
	if err != nil {
		return crmreport.Report{}, false, fmt.Errorf("storage: crm outage report: %w", err)
	}
	return r, true, nil
}

// SaveReport upserts a day of the ledger. A report that was not taken by
// the CRM keeps the time an earlier one was, and a day computed without a
// POST keeps the time of the last one.
func (s *CrmOutageStore) SaveReport(ctx context.Context, r crmreport.Report) error {
	var payload []byte
	if r.Payload != nil {
		var err error
		if payload, err = json.Marshal(r.Payload); err != nil {
			return fmt.Errorf("storage: encode crm outage payload: %w", err)
		}
	}
	var attempted *time.Time
	if !r.AttemptedAt.IsZero() {
		attempted = &r.AttemptedAt
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO crm_outage_reports (organization_id, report_date, status, event_count, coverage_pct,
			http_status, error_code, error_message, payload, checked_at, attempted_at, sent_at, signal)
		VALUES ($1, $2::date, $3, $4, $5, $6, $7, $8, $9::jsonb, $10, $11, $12, $13)
		ON CONFLICT (organization_id, report_date) DO UPDATE SET
			status        = EXCLUDED.status,
			event_count   = EXCLUDED.event_count,
			coverage_pct  = EXCLUDED.coverage_pct,
			http_status   = EXCLUDED.http_status,
			error_code    = EXCLUDED.error_code,
			error_message = EXCLUDED.error_message,
			payload       = EXCLUDED.payload,
			checked_at    = EXCLUDED.checked_at,
			signal        = EXCLUDED.signal,
			attempted_at  = COALESCE(EXCLUDED.attempted_at, crm_outage_reports.attempted_at),
			sent_at       = COALESCE(EXCLUDED.sent_at, crm_outage_reports.sent_at)`,
		r.OrganizationID, r.Date, string(r.Status), r.EventCount, r.CoveragePct,
		r.HTTPStatus, r.ErrorCode, r.ErrorMessage, payload, r.CheckedAt, attempted, r.SentAt, r.Signal)
	if err != nil {
		return fmt.Errorf("storage: save crm outage report: %w", err)
	}
	return nil
}

// RecentReports returns a site's latest days, newest first.
func (s *CrmOutageStore) RecentReports(ctx context.Context, organizationID string, limit int) ([]crmreport.Report, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+crmReportColumns+` FROM crm_outage_reports
		 WHERE organization_id = $1 ORDER BY report_date DESC LIMIT $2`, organizationID, limit)
	if err != nil {
		return nil, fmt.Errorf("storage: query crm outage reports: %w", err)
	}
	defer rows.Close()
	var out []crmreport.Report
	for rows.Next() {
		r, err := scanCrmReport(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan crm outage report: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// LatestReports returns each site's newest day, keyed by site.
func (s *CrmOutageStore) LatestReports(ctx context.Context) (map[string]crmreport.Report, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT DISTINCT ON (organization_id) `+crmReportColumns+`
		 FROM crm_outage_reports ORDER BY organization_id, report_date DESC`)
	if err != nil {
		return nil, fmt.Errorf("storage: query latest crm outage reports: %w", err)
	}
	defer rows.Close()
	out := map[string]crmreport.Report{}
	for rows.Next() {
		r, err := scanCrmReport(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan latest crm outage report: %w", err)
		}
		out[r.OrganizationID] = r
	}
	return out, rows.Err()
}

// GridSamples returns the readings of sig in [from, to), oldest first:
// the incomers' voltage relays or the mains breakers.
func (s *CrmOutageStore) GridSamples(ctx context.Context, organizationID string, sig crmreport.Signal, from, to time.Time) ([]crmreport.Sample, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT time, value FROM telemetry_samples
		WHERE organization_id = $1 AND metric_key = $2 AND time >= $3 AND time < $4
		ORDER BY time`, organizationID, sig.Metric, from, to)
	if err != nil {
		return nil, fmt.Errorf("storage: query grid samples: %w", err)
	}
	defer rows.Close()
	var out []crmreport.Sample
	for rows.Next() {
		var (
			at time.Time
			v  float64
		)
		if err := rows.Scan(&at, &v); err != nil {
			return nil, fmt.Errorf("storage: scan grid sample: %w", err)
		}
		out = append(out, crmreport.Sample{Time: at, GridOn: sig.On(v)})
	}
	return out, rows.Err()
}

// GridBaseline returns the last reading in [notBefore, before).
func (s *CrmOutageStore) GridBaseline(ctx context.Context, organizationID string, sig crmreport.Signal, before, notBefore time.Time) (crmreport.Sample, bool, error) {
	var (
		at time.Time
		v  float64
	)
	err := s.pool.QueryRow(ctx, `
		SELECT time, value FROM telemetry_samples
		WHERE organization_id = $1 AND metric_key = $2 AND time >= $3 AND time < $4
		ORDER BY time DESC
		LIMIT 1`, organizationID, sig.Metric, notBefore, before).Scan(&at, &v)
	if errors.Is(err, pgx.ErrNoRows) {
		return crmreport.Sample{}, false, nil
	}
	if err != nil {
		return crmreport.Sample{}, false, fmt.Errorf("storage: query grid baseline: %w", err)
	}
	return crmreport.Sample{Time: at, GridOn: sig.On(v)}, true, nil
}

// FirstGridSample returns the time of a site's first reading of sig.
func (s *CrmOutageStore) FirstGridSample(ctx context.Context, organizationID string, sig crmreport.Signal) (time.Time, bool, error) {
	var at time.Time
	err := s.pool.QueryRow(ctx, `
		SELECT time FROM telemetry_samples
		WHERE organization_id = $1 AND metric_key = $2
		ORDER BY time ASC
		LIMIT 1`, organizationID, sig.Metric).Scan(&at)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, fmt.Errorf("storage: query first grid sample: %w", err)
	}
	return at, true, nil
}
