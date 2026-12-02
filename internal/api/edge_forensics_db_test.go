package api

import (
	"bufio"
	"context"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// The export's SQL against a throwaway database named by
// FORENSICS_TEST_DATABASE_URL (plain tables shaped like the cloud's);
// without it the test is skipped.
func TestEdgeForensicsFromTheDatabase(t *testing.T) {
	dsn := os.Getenv("FORENSICS_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("FORENSICS_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS telemetry_samples (time timestamptz NOT NULL, organization_id text NOT NULL, metric_key text NOT NULL, value double precision, labels jsonb)`,
		`CREATE TABLE IF NOT EXISTS control_decisions (time timestamptz NOT NULL, site_id text NOT NULL, mode text, preset text, state_machine text, plan_source text, reason_code text, rationale text, p_bess_virtual_kw double precision, p_pv_limit_virtual_kw double precision, record jsonb NOT NULL, batch_id text)`,
		`CREATE TABLE IF NOT EXISTS edge_events (time timestamptz NOT NULL, site_id text NOT NULL, severity text, code text, message text, context jsonb, batch_id text)`,
		`DELETE FROM telemetry_samples WHERE organization_id = 'zt-edge'`,
		`DELETE FROM control_decisions WHERE site_id = 'zt'`,
		`DELETE FROM edge_events WHERE site_id = 'zt'`,
	} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	t0 := time.Date(2026, 12, 1, 11, 56, 0, 0, time.UTC) // 13:56 local
	// 12 minutes of readings — two query windows — and decisions up to
	// 14:04:59: the cloud has the data until then, not to 14:06.
	for i := 0; i < 12*60; i++ {
		at := t0.Add(time.Duration(i) * time.Second)
		if _, err := pool.Exec(ctx, `INSERT INTO telemetry_samples VALUES ($1,'zt-edge','gen_meter_freq_hz',50.0,NULL),($1,'zt-edge','pv_active_power_adjustment_kw',84,NULL)`, at); err != nil {
			t.Fatal(err)
		}
		if i < 9*60 {
			if _, err := pool.Exec(ctx, `INSERT INTO control_decisions (time, site_id, record) VALUES ($1,'zt','{"rationale":"r"}')`, at); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO edge_events (time, site_id, severity, code, message) VALUES ($1,'zt','warning','GEN_BELOW_MIN','m')`, t0.Add(90*time.Second)); err != nil {
		t.Fatal(err)
	}
	h := &Handlers{edge: &EdgeIngest{Pool: pool, Tokens: map[string]string{"zt": "x"}, OrgSuffix: "-edge", Log: slog.Default()}}
	rec := httptest.NewRecorder()
	h.edgeForensics(rec, httptest.NewRequest("GET", "/api/v1/edge/forensics?site_id=zt&from=2026-12-01T13:56&to=2026-12-01T14:06", nil))
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Disposition"), "forensics_zt_20261201T1356_20261201T1406.jsonl") {
		t.Fatalf("code %d, %v: %s", rec.Code, rec.Header(), rec.Body.String())
	}
	sc := bufio.NewScanner(rec.Body)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	var meta struct {
		Meta forensicsMeta `json:"meta"`
	}
	sc.Scan()
	if err := json.Unmarshal(sc.Bytes(), &meta); err != nil || meta.Meta.Complete || !strings.Contains(meta.Meta.DataUntil, "14:04:59") {
		t.Fatalf("meta %s", sc.Text())
	}
	n, events := 0, 0
	for sc.Scan() {
		var l forensicsLine
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			t.Fatal(err)
		}
		if len(l.Readings) != 2 {
			t.Fatalf("line %d: %s", n, sc.Text())
		}
		events += len(l.Events)
		n++
	}
	if n != 10*60 || events != 1 {
		t.Fatalf("seconds %d, events %d", n, events)
	}
}
