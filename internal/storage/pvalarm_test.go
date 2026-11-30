package storage

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// pvAlarmTestPool connects to a throwaway database named by
// PV_ALARM_TEST_DATABASE_URL; without it the test is skipped.
func pvAlarmTestPool(t *testing.T, site string) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("PV_ALARM_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("PV_ALARM_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := InitPvAlarmSchema(ctx, pool); err != nil {
		t.Fatalf("schema: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM pv_alarm_state WHERE site_id = $1`, site); err != nil {
		t.Fatalf("reset: %v", err)
	}
	return pool
}

func TestPvAlarmIsNotifiedOncePerRaise(t *testing.T) {
	const site = "pv-alarm-test"
	ctx := context.Background()
	pool := pvAlarmTestPool(t, site)
	since := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)

	raised := PvAlarmState{SiteID: site, Active: true, Since: &since, Message: "СЕС дає 40 кВт"}
	if err := UpsertPvAlarmState(ctx, pool, raised); err != nil {
		t.Fatal(err)
	}
	pending := func() int {
		rows, err := PvAlarmsToNotify(ctx, pool)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, r := range rows {
			if r.SiteID == site {
				n++
			}
		}
		return n
	}
	if pending() != 1 {
		t.Fatal("a raised alarm is to be notified")
	}
	if err := MarkPvAlarmNotified(ctx, pool, site, since, since.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	raised.Message = "СЕС дає 35 кВт"
	if err := UpsertPvAlarmState(ctx, pool, raised); err != nil {
		t.Fatal(err)
	}
	if pending() != 0 {
		t.Fatal("an update of the same alarm must not notify again")
	}

	cleared := since.Add(time.Hour)
	if err := UpsertPvAlarmState(ctx, pool, PvAlarmState{SiteID: site, Since: &since, ClearedAt: &cleared}); err != nil {
		t.Fatal(err)
	}
	again := since.Add(4 * time.Hour)
	if err := UpsertPvAlarmState(ctx, pool, PvAlarmState{SiteID: site, Active: true, Since: &again, ClearedAt: &cleared}); err != nil {
		t.Fatal(err)
	}
	if pending() != 1 {
		t.Fatal("a new raise is to be notified")
	}
	st, ok, err := GetPvAlarmState(ctx, pool, site)
	if err != nil || !ok || !st.Active || st.Since == nil || !st.Since.Equal(again) {
		t.Fatalf("state: %+v ok=%v err=%v", st, ok, err)
	}
}
