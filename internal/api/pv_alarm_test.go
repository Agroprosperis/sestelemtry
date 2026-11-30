package api

import (
	"math"
	"testing"
	"time"

	"github.com/nesh/sestelemetry/internal/dispatch"
	"github.com/nesh/sestelemetry/internal/offgrid"
)

func TestHourlyForecastIsLinearBetweenMidpoints(t *testing.T) {
	h10 := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	pv := map[time.Time]float64{h10: 100, h10.Add(time.Hour): 200}
	for _, c := range []struct {
		at   time.Time
		want float64
	}{
		{h10.Add(30 * time.Minute), 100},
		{h10.Add(60 * time.Minute), 150},
		{h10.Add(75 * time.Minute), 175},
		{h10.Add(90 * time.Minute), 200},
		{h10.Add(105 * time.Minute), 150}, // toward the missing 12:00 hour
		{h10.Add(15 * time.Minute), 75},   // from the missing 09:00 hour
	} {
		if got := hourlyAt(pv, c.at); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("at %s: got %.2f, want %.2f", c.at.Format("15:04"), got, c.want)
		}
	}
}

// §5: while the alarm is up the advice counts the sun as no more than
// the last 15 minutes gave; the hours under that keep their forecast.
func TestAdviceSunUnderThePvAlarm(t *testing.T) {
	start := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	env := &dispatchEnv{start: start, loc: time.UTC, pv: map[time.Time]float64{start: 300, start.Add(time.Hour): 20}}
	d := &offgridData{params: offgrid.Params{ErrorMarginPct: 20}}
	m := dispatch.Model{Loads: make([]*float64, dispatchFutureHours)}
	m.Loads[0], m.Loads[1] = kwp(100), kwp(100)

	at := d.marginLoads(env, m)
	if load, pv := at(start); load != 120 || pv != 300 {
		t.Fatalf("without the alarm: load %.0f, sun %.0f", load, pv)
	}
	fact := 45.0
	env.pvAlarm = &pvAlarmView{Active: true, FactKw: &fact}
	at = d.marginLoads(env, m)
	if _, pv := at(start); pv != 45 {
		t.Fatalf("under the alarm the sun is the fact: %.0f", pv)
	}
	if _, pv := at(start.Add(time.Hour)); pv != 20 {
		t.Fatalf("a forecast under the fact stays: %.0f", pv)
	}
}

func TestPvAlarmThresholdsFromSettings(t *testing.T) {
	var none *EdgeSiteSettings
	p := none.pvAlarm(660)
	if p.MinForecastPct != 10 || p.LowPct != 30 || p.ClearPct != 60 || p.Hold != 30*time.Minute || p.Rearm != 2*time.Hour {
		t.Fatalf("defaults: %+v", p)
	}
	s := &EdgeSiteSettings{PvAlarmLowPct: 25, PvAlarmHoldMin: 45}
	p = s.pvAlarm(660)
	if p.LowPct != 25 || p.Hold != 45*time.Minute || p.ClearPct != 60 {
		t.Fatalf("overrides: %+v", p)
	}
	if err := (&EdgeSiteSettings{PvAlarmLowPct: 70}).validate(); err == nil {
		t.Fatal("a raise threshold over the clear one must be refused")
	}
	if err := (&EdgeSiteSettings{PvAlarmClearPct: 120}).validate(); err == nil {
		t.Fatal("a share over 100 % must be refused")
	}
	if err := s.validate(); err != nil {
		t.Fatalf("valid overrides refused: %v", err)
	}
}
