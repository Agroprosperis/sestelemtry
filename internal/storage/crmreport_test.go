package storage

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nesh/sestelemetry/internal/crmreport"
)

const crmTestOrg = "crm-test"

// crmTestPool connects to a throwaway database named by
// CRM_OUTAGE_TEST_DATABASE_URL; without it the test is skipped. It creates
// the tables and clears what the test organization left.
func crmTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("CRM_OUTAGE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("CRM_OUTAGE_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := InitSchema(ctx, pool); err != nil {
		t.Fatalf("telemetry schema: %v", err)
	}
	if err := InitCrmOutageSchema(ctx, pool); err != nil {
		t.Fatalf("schema: %v", err)
	}
	for _, stmt := range []string{
		`DELETE FROM crm_outage_sites WHERE organization_id = $1`,
		`DELETE FROM crm_outage_reports WHERE organization_id = $1`,
		`DELETE FROM telemetry_samples WHERE organization_id = $1`,
	} {
		if _, err := pool.Exec(ctx, stmt, crmTestOrg); err != nil {
			t.Fatalf("reset: %v", err)
		}
	}
	return pool
}

func TestCrmOutageSeedKeepsAnEditedPassport(t *testing.T) {
	ctx := context.Background()
	pool := crmTestPool(t)
	store := NewCrmOutageStore(pool)

	seeded, ok, err := store.Site(ctx, "ab")
	if err != nil || !ok || seeded.EDRPOU == "" || seeded.SenderID == "" {
		t.Fatalf("ab was not seeded: %+v ok=%v err=%v", seeded, ok, err)
	}
	// An edit, a clear and a restart (the schema runs again) leave it so.
	edited := crmreport.Site{OrganizationID: "ab", EDRPOU: seeded.EDRPOU, SenderID: ""}
	if err := store.SaveSite(ctx, edited); err != nil {
		t.Fatal(err)
	}
	if err := InitCrmOutageSchema(ctx, pool); err != nil {
		t.Fatal(err)
	}
	got, _, err := store.Site(ctx, "ab")
	if err != nil || got.SenderID != "" {
		t.Fatalf("the seed brought the cleared sender id back: %+v err=%v", got, err)
	}
	// Put it back for the other tests.
	if err := store.SaveSite(ctx, seeded); err != nil {
		t.Fatal(err)
	}
}

func TestCrmOutageSettingsRoundTrip(t *testing.T) {
	ctx := context.Background()
	store := NewCrmOutageStore(crmTestPool(t))
	if err := store.SaveSettings(ctx, crmreport.Settings{Enabled: true, URL: "https://crm.example/x", Origin: "https://ses.example"}); err != nil {
		t.Fatal(err)
	}
	got, saved, err := store.Settings(ctx)
	if err != nil || !saved || !got.Enabled || got.URL != "https://crm.example/x" || got.Origin != "https://ses.example" {
		t.Fatalf("settings = %+v saved=%v err=%v", got, saved, err)
	}
	if err := store.SaveSettings(ctx, crmreport.Settings{}); err != nil {
		t.Fatal(err)
	}
}

func TestCrmOutageReportKeepsWhenTheCRMTookIt(t *testing.T) {
	ctx := context.Background()
	store := NewCrmOutageStore(crmTestPool(t))
	body := crmreport.Body{Date: "2026-12-08", EDRPOU: "35599189", SenderID: "x", Events: "[]"}
	sent := time.Date(2026, 12, 9, 0, 20, 0, 0, time.UTC)
	first := crmreport.Report{
		OrganizationID: crmTestOrg, Date: "2026-12-08", Status: crmreport.StatusSent,
		EventCount: 0, CoveragePct: 99.5, HTTPStatus: 200, Payload: &body,
		CheckedAt: sent, AttemptedAt: sent, SentAt: &sent,
	}
	if err := store.SaveReport(ctx, first); err != nil {
		t.Fatal(err)
	}

	// A later check that posted nothing keeps the POST times.
	later := first
	later.CheckedAt = sent.Add(time.Hour)
	later.AttemptedAt = time.Time{}
	later.SentAt = nil
	if err := store.SaveReport(ctx, later); err != nil {
		t.Fatal(err)
	}
	got, ok, err := store.Report(ctx, crmTestOrg, "2026-12-08")
	if err != nil || !ok {
		t.Fatalf("report: ok=%v err=%v", ok, err)
	}
	if got.SentAt == nil || !got.SentAt.Equal(sent) || !got.AttemptedAt.Equal(sent) || !got.CheckedAt.Equal(sent.Add(time.Hour)) {
		t.Fatalf("times = checked %v attempted %v sent %v", got.CheckedAt, got.AttemptedAt, got.SentAt)
	}
	if got.Payload == nil || *got.Payload != body || got.CoveragePct != 99.5 || got.Status != crmreport.StatusSent {
		t.Fatalf("report = %+v", got)
	}

	// A refusal of a changed body is recorded with the CRM's words.
	refused := later
	refused.Status = crmreport.StatusRejected
	refused.HTTPStatus = 400
	refused.ErrorCode = "0x80044331"
	refused.ErrorMessage = "A validation error occurred."
	refused.AttemptedAt = sent.Add(2 * time.Hour)
	if err := store.SaveReport(ctx, refused); err != nil {
		t.Fatal(err)
	}
	got, _, _ = store.Report(ctx, crmTestOrg, "2026-12-08")
	if got.Status != crmreport.StatusRejected || got.ErrorCode != "0x80044331" || got.SentAt == nil {
		t.Fatalf("refused = %+v", got)
	}

	// A day without readings has no payload.
	empty := crmreport.Report{OrganizationID: crmTestOrg, Date: "2026-12-07", Status: crmreport.StatusNoData, CheckedAt: sent}
	if err := store.SaveReport(ctx, empty); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := store.Report(ctx, crmTestOrg, "2026-12-07"); got.Payload != nil || got.Status != crmreport.StatusNoData {
		t.Fatalf("no_data = %+v", got)
	}

	recent, err := store.RecentReports(ctx, crmTestOrg, 5)
	if err != nil || len(recent) != 2 || recent[0].Date != "2026-12-08" {
		t.Fatalf("recent = %+v err=%v", recent, err)
	}
	latest, err := store.LatestReports(ctx)
	if err != nil || latest[crmTestOrg].Date != "2026-12-08" {
		t.Fatalf("latest = %+v err=%v", latest[crmTestOrg], err)
	}
}

func TestCrmOutageGridReadings(t *testing.T) {
	ctx := context.Background()
	pool := crmTestPool(t)
	store := NewCrmOutageStore(pool)
	at := func(m int) time.Time { return time.Date(2026, 12, 8, 10, m, 0, 0, time.UTC) }
	for i, v := range []float64{3, 3, 0, 0, 3} {
		if _, err := pool.Exec(ctx,
			`INSERT INTO telemetry_samples (time, organization_id, metric_key, value) VALUES ($1, $2, $3, $4)`,
			at(i), crmTestOrg, crmreport.GridMetric, v); err != nil {
			t.Fatal(err)
		}
	}
	// Another metric of the same site is not the grid.
	if _, err := pool.Exec(ctx,
		`INSERT INTO telemetry_samples (time, organization_id, metric_key, value) VALUES ($1, $2, 'gen_breakers_on_bits', 1)`,
		at(1), crmTestOrg); err != nil {
		t.Fatal(err)
	}

	got, err := store.GridSamples(ctx, crmTestOrg, crmreport.Signal{Metric: crmreport.GridMetric}, at(1), at(4))
	if err != nil || len(got) != 3 {
		t.Fatalf("samples = %+v err=%v", got, err)
	}
	if !got[0].GridOn || got[1].GridOn || got[2].GridOn || !got[0].Time.Equal(at(1)) {
		t.Fatalf("samples = %+v", got)
	}
	base, ok, err := store.GridBaseline(ctx, crmTestOrg, crmreport.Signal{Metric: crmreport.GridMetric}, at(2), at(0).Add(-time.Hour))
	if err != nil || !ok || !base.Time.Equal(at(1)) {
		t.Fatalf("baseline = %+v ok=%v err=%v", base, ok, err)
	}
	if _, ok, _ := store.GridBaseline(ctx, crmTestOrg, crmreport.Signal{Metric: crmreport.GridMetric}, at(0), at(0).Add(-time.Hour)); ok {
		t.Fatal("baseline before the first reading")
	}
	first, ok, err := store.FirstGridSample(ctx, crmTestOrg, crmreport.Signal{Metric: crmreport.GridMetric})
	if err != nil || !ok || !first.Equal(at(0)) {
		t.Fatalf("first = %v ok=%v err=%v", first, ok, err)
	}
	if _, ok, _ := store.FirstGridSample(ctx, "crm-test-none", crmreport.Signal{Metric: crmreport.GridMetric}); ok {
		t.Fatal("first reading of a site without any")
	}
}
