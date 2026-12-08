package storage

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The expected load on its own (ems_plan_block_client.md §5): every
// «Зберегти», «Очистити» or «Повернути як було» is a new version, apart
// from the versions of the plan's actions. Hours: every hour entered, by
// UTC; changed: what this save set, null for an hour cleared. The first
// version takes the loads of the plan in force. Mirrored by
// migrations/029_dispatch_load_versions.sql.
var dispatchLoadSchema = []string{
	`CREATE TABLE IF NOT EXISTS dispatch_load_versions (
		site_id text NOT NULL,
		version integer NOT NULL,
		created_at timestamptz NOT NULL DEFAULT now(),
		created_by text NOT NULL DEFAULT '',
		hours jsonb NOT NULL,
		changed jsonb NOT NULL DEFAULT '[]',
		PRIMARY KEY (site_id, version)
	)`,
	`INSERT INTO dispatch_load_versions (site_id, version, created_at, created_by, hours, changed)
	SELECT DISTINCT ON (v.site_id) v.site_id, 1, v.confirmed_at, v.confirmed_by,
		COALESCE(v.model->'loads', '[]'::jsonb), COALESCE(v.model->'loads', '[]'::jsonb)
	FROM dispatch_versions v
	WHERE NOT EXISTS (SELECT 1 FROM dispatch_load_versions l WHERE l.site_id = v.site_id)
	ORDER BY v.site_id, v.version DESC`,
}

// DispatchLoadHour is an entered hour's load.
type DispatchLoadHour struct {
	TS time.Time `json:"ts"`
	Kw float64   `json:"kw"`
}

// DispatchLoadChange is one hour a save sets; Kw nil clears it.
type DispatchLoadChange struct {
	TS time.Time `json:"ts"`
	Kw *float64  `json:"kw"`
}

// DispatchLoadVersion is one saved state of the expected load.
type DispatchLoadVersion struct {
	SiteID    string
	Version   int
	CreatedAt time.Time
	CreatedBy string
	Hours     []DispatchLoadHour
	Changed   []DispatchLoadChange
}

// DispatchLoadOverwrite is an hour someone else changed after the version
// the saver knew: what it held, who set it and when.
type DispatchLoadOverwrite struct {
	TS time.Time `json:"ts"`
	Kw *float64  `json:"kw"`
	By string    `json:"by"`
	At time.Time `json:"at"`
}

// DispatchLoadSave is what one save did. Saved is false when every hour
// already held its value: no version is added.
type DispatchLoadSave struct {
	Version     DispatchLoadVersion
	Saved       bool
	Previous    []DispatchLoadChange
	Overwritten []DispatchLoadOverwrite
}

const dispatchLoadColumns = `version, created_at, created_by, hours, changed`

func scanDispatchLoad(row pgx.Row, siteID string) (DispatchLoadVersion, error) {
	v := DispatchLoadVersion{SiteID: siteID}
	var hours, changed []byte
	if err := row.Scan(&v.Version, &v.CreatedAt, &v.CreatedBy, &hours, &changed); err != nil {
		return v, err
	}
	if err := json.Unmarshal(hours, &v.Hours); err != nil {
		return v, err
	}
	if err := json.Unmarshal(changed, &v.Changed); err != nil {
		return v, err
	}
	return v, nil
}

// LatestDispatchLoads returns the expected load in force; ok=false when
// the site has none yet.
func LatestDispatchLoads(ctx context.Context, db DBTX, siteID string) (DispatchLoadVersion, bool, error) {
	v, err := scanDispatchLoad(db.QueryRow(ctx, `
		SELECT `+dispatchLoadColumns+` FROM dispatch_load_versions
		WHERE site_id = $1 ORDER BY version DESC LIMIT 1`, siteID), siteID)
	if errors.Is(err, pgx.ErrNoRows) {
		return DispatchLoadVersion{SiteID: siteID}, false, nil
	}
	if err != nil {
		return DispatchLoadVersion{}, false, err
	}
	return v, true, nil
}

// MergeDispatchLoads is a save over the load in force, pure: the hours of
// the new version (those before keepFrom dropped), what it changed, what
// each hour of set held before it and which of them a version of since —
// those after the one the saver knew — changed to something else than
// set gives them. No change: changed is empty.
func MergeDispatchLoads(latest DispatchLoadVersion, since []DispatchLoadVersion, set []DispatchLoadChange, keepFrom time.Time) (out DispatchLoadSave, hours []DispatchLoadHour, changed []DispatchLoadChange) {
	cur := map[int64]float64{}
	for _, h := range latest.Hours {
		cur[h.TS.UTC().Unix()] = h.Kw
	}
	type change struct {
		by string
		at time.Time
	}
	last := map[int64]change{}
	for _, v := range since {
		for _, c := range v.Changed {
			last[c.TS.UTC().Unix()] = change{v.CreatedBy, v.CreatedAt}
		}
	}
	out = DispatchLoadSave{Version: latest, Previous: []DispatchLoadChange{}, Overwritten: []DispatchLoadOverwrite{}}
	same := func(a, b *float64) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }
	at := func(k int64) *float64 {
		if v, ok := cur[k]; ok {
			return &v
		}
		return nil
	}
	for _, c := range set {
		k := c.TS.UTC().Unix()
		was := at(k)
		out.Previous = append(out.Previous, DispatchLoadChange{TS: c.TS.UTC(), Kw: was})
		if same(was, c.Kw) {
			continue
		}
		if l, ok := last[k]; ok {
			out.Overwritten = append(out.Overwritten, DispatchLoadOverwrite{TS: c.TS.UTC(), Kw: was, By: l.by, At: l.at})
		}
		changed = append(changed, DispatchLoadChange{TS: c.TS.UTC(), Kw: c.Kw})
		if c.Kw == nil {
			delete(cur, k)
		} else {
			cur[k] = *c.Kw
		}
	}
	for k, kw := range cur {
		if ts := time.Unix(k, 0).UTC(); !ts.Before(keepFrom) {
			hours = append(hours, DispatchLoadHour{TS: ts, Kw: kw})
		}
	}
	sort.Slice(hours, func(i, j int) bool { return hours[i].TS.Before(hours[j].TS) })
	if hours == nil {
		hours = []DispatchLoadHour{}
	}
	return out, hours, changed
}

// SaveDispatchLoads sets the hours of set over the load in force and
// stores the result as the next version; the last save wins. Hours before
// keepFrom are dropped from the new version. Previous: what each hour of
// set held right before; Overwritten: the hours of set that a version after
// known changed to something else than set gives them.
func SaveDispatchLoads(ctx context.Context, pool *pgxpool.Pool, siteID, by string, known int, set []DispatchLoadChange, keepFrom time.Time) (DispatchLoadSave, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return DispatchLoadSave{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('dispatch_loads:' || $1))`, siteID); err != nil {
		return DispatchLoadSave{}, err
	}
	latest, has, err := LatestDispatchLoads(ctx, tx, siteID)
	if err != nil {
		return DispatchLoadSave{}, err
	}
	// The versions after the one the saver knew: who changed each hour.
	rows, err := tx.Query(ctx, `
		SELECT `+dispatchLoadColumns+` FROM dispatch_load_versions
		WHERE site_id = $1 AND version > $2 ORDER BY version ASC`, siteID, known)
	if err != nil {
		return DispatchLoadSave{}, err
	}
	var since []DispatchLoadVersion
	for rows.Next() {
		v, err := scanDispatchLoad(rows, siteID)
		if err != nil {
			rows.Close()
			return DispatchLoadSave{}, err
		}
		since = append(since, v)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return DispatchLoadSave{}, err
	}
	out, hours, changed := MergeDispatchLoads(latest, since, set, keepFrom)
	if len(changed) == 0 {
		return out, nil
	}
	hj, err := json.Marshal(hours)
	if err != nil {
		return DispatchLoadSave{}, err
	}
	cj, err := json.Marshal(changed)
	if err != nil {
		return DispatchLoadSave{}, err
	}
	next := 1
	if has {
		next = latest.Version + 1
	}
	v := DispatchLoadVersion{SiteID: siteID, Version: next, CreatedBy: by, Hours: hours, Changed: changed}
	err = tx.QueryRow(ctx, `
		INSERT INTO dispatch_load_versions (site_id, version, created_by, hours, changed)
		VALUES ($1, $2, $3, $4, $5) RETURNING created_at`,
		siteID, next, by, hj, cj).Scan(&v.CreatedAt)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return DispatchLoadSave{}, ErrDispatchVersionConflict
		}
		return DispatchLoadSave{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return DispatchLoadSave{}, err
	}
	out.Version, out.Saved = v, true
	return out, nil
}
