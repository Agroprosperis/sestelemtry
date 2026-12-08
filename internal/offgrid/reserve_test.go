package offgrid

import (
	"math"
	"testing"
	"time"
)

var zeParams = Params{CapacityKwh: 1720, FloorPct: 20, MaxPct: 90, ErrorMarginPct: 20}

func at(h, m int) time.Time { return time.Date(2026, 11, 27, h, m, 0, 0, time.UTC) }

func flat(kw float64, src string) Loads {
	return func(time.Time) (float64, string, bool) { return kw, src, true }
}

// §5: 2 h at 300 kW planned, +20 %: 720 kWh → 20 % + 41.9 % = 61.9 %.
func TestReserveFromThePlan(t *testing.T) {
	r := Reserves([]Outage{{Start: at(10, 0), End: at(12, 0), Kind: "schedule"}}, flat(300, SourcePlan), nil, zeParams)[0]
	if r.Source != SourcePlan || r.NeedKwh == nil || *r.NeedKwh != 720 || r.TargetPct != 61.9 || r.Short {
		t.Fatalf("reserve %+v", r)
	}
	if len(r.Hours) != 2 || r.Hours[0].Fraction != 1 {
		t.Fatalf("hours %+v", r.Hours)
	}
	// With the УЗЕ's losses the block shows the plan's own number, unrounded
	// (ems_offgrid_block_ui.md §13.1 п.39).
	lossy := zeParams
	lossy.Eta = math.Sqrt(0.913)
	r = Reserves([]Outage{{Start: at(10, 0), End: at(12, 0), Kind: "schedule"}}, flat(300, SourcePlan), nil, lossy)[0]
	if math.Abs(r.TargetExactPct-(20+720/math.Sqrt(0.913)/1720*100)) > 0.001 || math.Abs(r.TargetPct-r.TargetExactPct) > 0.05 {
		t.Fatalf("with the losses %+v", r)
	}
}

// ze 29.11: 18:00–20:00 came twice, on the schedule and as other work —
// one outage. Overlapping and touching stretches join; the schedule's
// kind wins; a lone other stays.
func TestMergeOutages(t *testing.T) {
	got := MergeOutages([]Outage{
		{Start: at(18, 0), End: at(20, 0), Kind: "other"},
		{Start: at(8, 0), End: at(10, 0), Kind: KindSchedule},
		{Start: at(18, 0), End: at(20, 0), Kind: KindSchedule},
		{Start: at(9, 0), End: at(11, 0), Kind: "other"},
		{Start: at(13, 0), End: at(14, 0), Kind: "other"},
		{Start: at(12, 0), End: at(13, 0), Kind: KindSchedule},
		{Start: at(22, 0), End: at(23, 0), Kind: "other"},
	})
	want := []Outage{
		{Start: at(8, 0), End: at(11, 0), Kind: KindSchedule},
		{Start: at(12, 0), End: at(14, 0), Kind: KindSchedule},
		{Start: at(18, 0), End: at(20, 0), Kind: KindSchedule},
		{Start: at(22, 0), End: at(23, 0), Kind: "other"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if !got[i].Start.Equal(want[i].Start) || !got[i].End.Equal(want[i].End) || got[i].Kind != want[i].Kind {
			t.Fatalf("%d: got %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestOutageShares(t *testing.T) {
	got := OutageShares([]Outage{
		{Start: at(8, 0), End: at(10, 0)},
		{Start: at(13, 30), End: at(14, 0)},
	}, at(7, 0), 8)
	want := map[int]float64{1: 1, 2: 1, 6: 0.5}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i, v := range want {
		if got[i] != v {
			t.Fatalf("hour %d: %v, want %v (all %v)", i, got[i], v, got)
		}
	}
}

// A half-hour edge counts half; the plan and the average mixed.
func TestReservePartialHoursAndMixedSources(t *testing.T) {
	loads := func(h time.Time) (float64, string, bool) {
		if h.Hour() == 10 {
			return 200, SourcePlan, true
		}
		return 100, SourceAvg7d, true
	}
	r := Reserves([]Outage{{Start: at(10, 30), End: at(11, 30)}}, loads, nil, zeParams)[0]
	// 0.5 h × 200 × 1.2 + 0.5 h × 100 × 1.2 = 180 kWh → 20 + 10.5 = 30.5 %.
	if r.Source != SourceMixed || *r.NeedKwh != 180 || r.TargetPct != 30.5 {
		t.Fatalf("reserve %+v", r)
	}
}

// §4 п. 3: no estimate for an hour — no calculation, the reserve is 90 %.
func TestReserveWithoutAnEstimate(t *testing.T) {
	loads := func(h time.Time) (float64, string, bool) { return 0, "", h.Hour() != 11 }
	r := Reserves([]Outage{{Start: at(10, 0), End: at(12, 0)}}, loads, nil, zeParams)[0]
	if r.Source != SourceNone || r.NeedKwh != nil || r.TargetPct != 90 {
		t.Fatalf("reserve %+v", r)
	}
}

// §5: more than 70 % of the capacity (1 204 kWh) — 90 % and the time the
// battery runs out.
func TestReserveShort(t *testing.T) {
	r := Reserves([]Outage{{Start: at(8, 0), End: at(14, 0)}}, flat(500, SourcePlan), nil, zeParams)[0]
	// 600 kW with the margin; 1 204 kWh last 2 h 0.4 min → 10:00.
	if !r.Short || r.TargetPct != 90 || r.RunsOutAt == nil || !r.RunsOutAt.Equal(at(10, 0)) {
		t.Fatalf("reserve %+v (runs out %v)", r, r.RunsOutAt)
	}
}

// ems_planner_offgrid.md §2.7, the spec's check: 08:00–10:00 at 122 kW
// (146,4 with the margin), the forecast 95 kW. The sun of the last days
// at 20 kW: 35,4 % to have at 08:00 — the plan's own figure, discharge
// efficiency in; with 95 kW of fact, 26,3 %.
func TestReserveWithTheCautiousSun(t *testing.T) {
	p := zeParams
	p.Eta, p.IslandMaxKw = math.Sqrt(0.913), 576
	o := []Outage{{Start: at(8, 0), End: at(10, 0)}}
	for _, c := range []struct {
		fact, want float64
	}{{20, 35.4}, {95, 26.3}} {
		pv, _ := CautiousPV(95, []SunFact{{Kw: c.fact}, {Kw: 300, Limited: true}}, 0.5)
		r := Reserves(o, flat(122, SourcePlan), func(time.Time) float64 { return pv }, p)[0]
		if r.TargetPct != c.want || r.SunKwh == nil || *r.SunKwh != 2*c.fact || *r.NeedKwh != 292.8 {
			t.Fatalf("fact %.0f kW: reserve %+v", c.fact, r)
		}
	}
	if pv, ok := CautiousPV(95, []SunFact{{Kw: 300, Limited: true}}, 0.5); ok || pv != 47.5 {
		t.Fatalf("no day to go by: %.1f kW (%v), want half the forecast", pv, ok)
	}
}

func TestHourlyAverage(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Kyiv")
	samples := map[time.Time]float64{
		time.Date(2026, 11, 20, 8, 0, 0, 0, loc).UTC(): 200,
		time.Date(2026, 11, 21, 8, 0, 0, 0, loc).UTC(): 300,
		time.Date(2026, 11, 21, 9, 0, 0, 0, loc).UTC(): 100,
	}
	avg := HourlyAverage(samples, loc)
	if avg[8] != 250 || avg[9] != 100 || len(avg) != 2 {
		t.Fatalf("average %v", avg)
	}
}
