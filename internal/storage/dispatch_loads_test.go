package storage

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func kwp(v float64) *float64 { return &v }

// ems_plan_block_client.md §5: a save over the load in force — what each
// hour held before it, which a colleague changed after the version the page
// knew, the hours the new version keeps.
func TestMergeDispatchLoads(t *testing.T) {
	at := func(h int) time.Time { return time.Date(2026, 12, 6, h, 0, 0, 0, time.UTC) }
	latest := DispatchLoadVersion{Version: 3, Hours: []DispatchLoadHour{{at(1), 50}, {at(13), 380}, {at(14), 380}, {at(15), 420}}}
	since := []DispatchLoadVersion{{Version: 3, CreatedBy: "o.petrenko", CreatedAt: at(12), Changed: []DispatchLoadChange{{at(13), kwp(380)}, {at(14), kwp(380)}}}}
	set := []DispatchLoadChange{{at(13), kwp(300)}, {at(14), kwp(300)}, {at(15), kwp(300)}, {at(16), nil}}
	out, hours, changed := MergeDispatchLoads(latest, since, set, at(2))
	if len(out.Previous) != 4 || *out.Previous[0].Kw != 380 || *out.Previous[2].Kw != 420 || out.Previous[3].Kw != nil {
		t.Fatalf("previous %+v", out.Previous)
	}
	if len(out.Overwritten) != 2 || out.Overwritten[0].By != "o.petrenko" || *out.Overwritten[1].Kw != 380 || !out.Overwritten[0].At.Equal(at(12)) {
		t.Fatalf("overwritten %+v", out.Overwritten)
	}
	if len(changed) != 3 {
		t.Fatalf("changed %+v", changed)
	}
	// 01:00 is before keepFrom; 16:00 was empty and stays so.
	if len(hours) != 3 || hours[0].Kw != 300 || !hours[2].TS.Equal(at(15)) {
		t.Fatalf("hours %+v", hours)
	}
	// The same numbers again: nothing to store.
	if _, _, changed := MergeDispatchLoads(DispatchLoadVersion{Hours: hours}, nil, set[:3], at(2)); len(changed) != 0 {
		t.Fatalf("no change, changed %+v", changed)
	}
	// «Очистити» takes an hour out.
	if _, hours, _ := MergeDispatchLoads(DispatchLoadVersion{Hours: hours}, nil, []DispatchLoadChange{{at(15), nil}}, at(2)); len(hours) != 2 {
		t.Fatalf("cleared %+v", hours)
	}
}

// The first version takes the loads of the plan in force; each save is the
// next. Needs DISPATCH_LOADS_TEST_DATABASE_URL, else skipped.
func TestSaveDispatchLoads(t *testing.T) {
	dsn := os.Getenv("DISPATCH_LOADS_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("DISPATCH_LOADS_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	const site = "loads-test"
	if err := InitEdgeSchema(ctx, pool); err != nil {
		t.Fatalf("schema: %v", err)
	}
	for _, q := range []string{`DELETE FROM dispatch_load_versions WHERE site_id = $1`, `DELETE FROM dispatch_versions WHERE site_id = $1`} {
		if _, err := pool.Exec(ctx, q, site); err != nil {
			t.Fatal(err)
		}
	}
	ts := time.Date(2026, 12, 6, 13, 0, 0, 0, time.UTC)
	if _, err := InsertDispatchVersion(ctx, pool, site, 0, "eng@ze", []byte(`{"loads":[{"ts":"2026-12-06T13:00:00Z","kw":420}],"blocks":[],"cfg":{}}`)); err != nil {
		t.Fatal(err)
	}
	if err := InitEdgeSchema(ctx, pool); err != nil {
		t.Fatalf("schema again: %v", err)
	}
	v, ok, err := LatestDispatchLoads(ctx, pool, site)
	if err != nil || !ok || v.Version != 1 || v.CreatedBy != "eng@ze" || len(v.Hours) != 1 || v.Hours[0].Kw != 420 {
		t.Fatalf("seeded %+v %v %v", v, ok, err)
	}
	save, err := SaveDispatchLoads(ctx, pool, site, "load@ze", 1, []DispatchLoadChange{{ts, kwp(300)}}, ts.Add(-48*time.Hour))
	if err != nil || !save.Saved || save.Version.Version != 2 || *save.Previous[0].Kw != 420 || len(save.Overwritten) != 0 {
		t.Fatalf("saved %+v %v", save, err)
	}
	again, err := SaveDispatchLoads(ctx, pool, site, "load@ze", 2, []DispatchLoadChange{{ts, kwp(300)}}, ts.Add(-48*time.Hour))
	if err != nil || again.Saved || again.Version.Version != 2 {
		t.Fatalf("same again %+v %v", again, err)
	}
	stale, err := SaveDispatchLoads(ctx, pool, site, "eng@ze", 1, []DispatchLoadChange{{ts, kwp(250)}}, ts.Add(-48*time.Hour))
	if err != nil || stale.Version.Version != 3 || len(stale.Overwritten) != 1 || stale.Overwritten[0].By != "load@ze" {
		t.Fatalf("over a colleague %+v %v", stale, err)
	}
}
