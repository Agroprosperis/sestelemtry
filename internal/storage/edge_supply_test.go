package storage

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// The power modes of one site in a window, oldest first: other codes,
// other sites and the window's edges stay out. Needs
// EDGE_SUPPLY_TEST_DATABASE_URL, else skipped.
func TestSupplyChanges(t *testing.T) {
	dsn := os.Getenv("EDGE_SUPPLY_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("EDGE_SUPPLY_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := InitEdgeSchema(ctx, pool); err != nil {
		t.Fatalf("schema: %v", err)
	}
	const site = "supply-test"
	if _, err := pool.Exec(ctx, `DELETE FROM edge_events WHERE site_id = ANY($1)`, []string{site, site + "-other"}); err != nil {
		t.Fatal(err)
	}
	at := func(m int) time.Time { return time.Date(2026, 12, 1, 18, m, 0, 0, time.UTC) }
	for _, e := range []struct {
		site, code, ctx string
		m               int
	}{
		{site, "SUPPLY_MODE_CHANGED", `{"from":"grid","to":"blackout"}`, 2},
		{site, "CABINET_SWITCH_CHANGED", `{}`, 5},
		{site, "SUPPLY_MODE_CHANGED", `{"from":"blackout","to":"island"}`, 7},
		{site + "-other", "SUPPLY_MODE_CHANGED", `{"from":"grid","to":"island"}`, 8},
		{site, "SUPPLY_MODE_CHANGED", `{"from":"island","to":"grid"}`, 30},
	} {
		if _, err := pool.Exec(ctx, `INSERT INTO edge_events (time, site_id, severity, code, message, context) VALUES ($1, $2, 'info', $3, '', $4::jsonb)`,
			at(e.m), e.site, e.code, e.ctx); err != nil {
			t.Fatal(err)
		}
	}
	got, err := SupplyChanges(ctx, pool, site, at(2), at(30), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !got[0].Time.Equal(at(2)) || got[0].To != "blackout" || got[1].From != "blackout" || got[1].To != "island" {
		t.Fatalf("changes %+v", got)
	}
}
