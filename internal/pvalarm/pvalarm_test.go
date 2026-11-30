package pvalarm

import (
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 11, 30, 8, 30, 0, 0, time.UTC) // 10:30 in Kyiv

func f(v float64) *float64 { return &v }

// points are seven checks over 30 minutes ending at now.
func points(now time.Time, fact, forecast float64, ceiling *float64) []Point {
	var out []Point
	for k := 6; k >= 0; k-- {
		out = append(out, Point{At: now.Add(-time.Duration(k) * 5 * time.Minute), FactKw: fact, ForecastKw: forecast, CeilingKw: ceiling, Fresh: true})
	}
	return out
}

func fleet(n int, kw float64) []Inverter {
	out := make([]Inverter, n)
	for i := range out {
		out[i] = Inverter{ID: string(rune('0'+i/10)) + string(rune('0'+i%10)), Class: "on_grid", StatusRaw: "0x0200", PKw: kw, PollOK: true}
	}
	return out
}

func in(now time.Time, pts []Point, inv []Inverter) Inputs {
	return Inputs{Now: now, Points: pts, Inverters: inv, Mode: "grid", ModeSince: now.Add(-3 * time.Hour)}
}

var prm = DefaultParams(600)

// §6 of the spec, row by row.
func TestEvaluateSpecTable(t *testing.T) {
	rated := f(600)
	// Forecast 250, fact 8 for 30 minutes, the ceiling at the rating,
	// the inverters fine: the alarm about the panels.
	d := Evaluate(in(t0, points(t0, 8, 250, rated), fleet(12, 0.7)), State{}, prm)
	if !d.Raise || !strings.Contains(d.Text, "СЕС дає 8 кВт при прогнозі 250 кВт уже 30 хвилин") || !strings.Contains(d.Text, "Перевірте панелі: сніг, іній, бруд або затінення") {
		t.Fatalf("panels: %+v", d)
	}
	// The same, the ceiling 0 (the generator without the battery).
	if d := Evaluate(in(t0, points(t0, 8, 250, f(0)), fleet(12, 0.7)), State{}, prm); d.Raise || d.Skip == "" {
		t.Fatalf("ceiling 0: %+v", d)
	}
	// The same, 10 minutes after the grid came back.
	x := in(t0, points(t0, 8, 250, rated), fleet(12, 0.7))
	x.ModeSince = t0.Add(-10 * time.Minute)
	if d := Evaluate(x, State{}, prm); d.Raise || !strings.Contains(d.Skip, "режим живлення") {
		t.Fatalf("after the grid came back: %+v", d)
	}
	// Dawn: forecast 40 kW, fact 2.
	if d := Evaluate(in(t0, points(t0, 2, 40, rated), fleet(12, 0.2)), State{}, prm); d.Raise {
		t.Fatalf("dawn: %+v", d)
	}
	// Three inverters of twelve give 20 % of the rest.
	inv := fleet(12, 12)
	for _, i := range []int{3, 8, 10} {
		inv[i].PKw = 2.4
	}
	d = Evaluate(in(t0, points(t0, 70, 250, rated), inv), State{}, prm)
	if !d.Raise || !strings.Contains(d.Text, "Відстають інвертори 03, 08, 10: перевірте їх і їхні стрінги") {
		t.Fatalf("laggards: %+v", d)
	}
	// ЖЕ 30.11 10:01: all twelve low, one lower still — the panels, not
	// a laggard.
	inv = fleet(12, 4)
	inv[1].PKw = 0.9
	d = Evaluate(in(t0, points(t0, 46, 233, f(660)), inv), State{}, prm)
	if !d.Raise || strings.Contains(d.Text, "Відстають") || !strings.Contains(d.Text, "Перевірте панелі") {
		t.Fatalf("all low: %+v", d)
	}
	// After the alarm, the fact at 60 % of the forecast for 30 minutes.
	active := State{Active: true, Since: t0.Add(-time.Hour)}
	if d := Evaluate(in(t0, points(t0, 160, 250, rated), fleet(12, 13)), active, prm); !d.Clear {
		t.Fatalf("clear: %+v", d)
	}
}

func TestMinutesAgree(t *testing.T) {
	for m, want := range map[int]string{30: "30 хвилин", 31: "31 хвилину", 34: "34 хвилини", 35: "35 хвилин", 111: "111 хвилин", 112: "112 хвилин", 101: "101 хвилину", 150: "2 год 30 хв"} {
		if got := minutes(time.Duration(m) * time.Minute); got != want {
			t.Errorf("%d: %q, want %q", m, got, want)
		}
	}
}

func TestEvaluateRules(t *testing.T) {
	rated := f(600)
	// The low share must hold all 30 minutes.
	pts := points(t0, 8, 250, rated)
	pts[0].FactKw = 200
	if d := Evaluate(in(t0, pts, fleet(12, 0.7)), State{}, prm); d.Raise {
		t.Fatalf("not 30 minutes yet: %+v", d)
	}
	// Not again sooner than 2 hours after a clear.
	cleared := State{ClearedAt: t0.Add(-time.Hour)}
	if d := Evaluate(in(t0, points(t0, 8, 250, rated), fleet(12, 0.7)), cleared, prm); d.Raise {
		t.Fatalf("re-armed too soon: %+v", d)
	}
	cleared.ClearedAt = t0.Add(-3 * time.Hour)
	if d := Evaluate(in(t0, points(t0, 8, 250, rated), fleet(12, 0.7)), cleared, prm); !d.Raise {
		t.Fatalf("re-armed after 2 hours: %+v", d)
	}
	// The forecast falls under the threshold: the alarm goes.
	active := State{Active: true, Since: t0.Add(-time.Hour)}
	if d := Evaluate(in(t0, points(t0, 2, 40, rated), fleet(12, 0.2)), active, prm); !d.Clear {
		t.Fatalf("dusk clears: %+v", d)
	}
	// While active, the text says how long it lasts.
	if d := Evaluate(in(t0, points(t0, 8, 250, rated), fleet(12, 0.7)), active, prm); d.Clear || d.Raise || !strings.Contains(d.Text, "уже 90 хвилин") {
		t.Fatalf("still active: %+v", d)
	}
	// An inverter limiting its power, or shut down: no check.
	inv := fleet(12, 0.7)
	inv[5].StatusRaw = "0x0201"
	if d := Evaluate(in(t0, points(t0, 8, 250, rated), inv), State{}, prm); d.Raise || d.Skip == "" {
		t.Fatalf("power limited: %+v", d)
	}
	// Standby under snow is not a stop: the alarm still comes.
	inv = fleet(12, 0)
	for i := range inv {
		inv[i].Class, inv[i].StatusRaw = "standby", "0x0000"
	}
	if d := Evaluate(in(t0, points(t0, 0, 250, rated), inv), State{}, prm); !d.Raise {
		t.Fatalf("standby under snow: %+v", d)
	}
	// An inverter in fault: the text points at its own alarm.
	inv = fleet(12, 0.7)
	inv[2].Class, inv[2].PollOK = "unreachable", false
	if d := Evaluate(in(t0, points(t0, 8, 250, rated), inv), State{}, prm); !d.Raise || !strings.Contains(d.Text, "INVERTER_FAULT") || !strings.Contains(d.Text, "02") {
		t.Fatalf("fault: %+v", d)
	}
	// Stale data or a dead bus: no check.
	pts = points(t0, 8, 250, rated)
	pts[6].Fresh = false
	if d := Evaluate(in(t0, pts, fleet(12, 0.7)), State{}, prm); d.Raise || d.Skip != "дані СЕС застарілі" {
		t.Fatalf("stale: %+v", d)
	}
	x := in(t0, points(t0, 8, 250, rated), fleet(12, 0.7))
	x.Mode = "blackout"
	if d := Evaluate(x, State{}, prm); d.Raise {
		t.Fatalf("blackout: %+v", d)
	}
}
