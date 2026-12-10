package dispatch

import (
	"math"
	"strings"
	"testing"
)

// autoOutages is «Auto з відключеннями» with the spec's figures: the
// minimum 50 % on every hour, 90 % before an outage, a wait of 2 h for
// a charge 10 % cheaper.
func autoOutages(n int) func(*Inputs, *Model) {
	return func(in *Inputs, _ *Model) {
		islandRules(20)(in, nil)
		minPct := make([]float64, n)
		for i := range minPct {
			minPct[i] = 50
		}
		in.AutoOutages = &AutoOutages{MinPct: minPct, TargetPct: 90, WaitHours: 2, MinGainPct: 10}
	}
}

// nightDay is 22:00 to 12:00 with 100 kW of load, no sun, the outage at
// 08:00–10:00 (hours 10 and 11) and RDN 10 but where set.
func nightDay(prices map[int]float64) (loads, rdn []float64, outage map[int]float64) {
	loads, rdn = make([]float64, 14), make([]float64, 14)
	for i := range loads {
		loads[i], rdn[i] = 100, 10
	}
	for h, p := range prices {
		rdn[h] = p
	}
	return loads, rdn, map[int]float64{10: 1, 11: 1}
}

func cheaper(t *testing.T, rdn, than float64) float64 {
	t.Helper()
	a, _ := zeSite().Prices(rdn)
	b, _ := zeSite().Prices(than)
	return 1 - a/b
}

// §2.10 «Як перевірити», row 1: the grid back at 22:00 with 25 %, the
// outage at 08:00, 03:00 far cheaper — charged at once to 50 % and on
// to 90 %: no cheaper hour within 2 h. Plain AUTO waits for 03:00.
func TestAutoOutagesChargeAtOnce(t *testing.T) {
	loads, rdn, outage := nightDay(map[int]float64{5: 1})
	if g := cheaper(t, 1, 10); g < 0.4 {
		t.Fatalf("setup: 03:00 only %.0f %% cheaper", g*100)
	}
	res := outageRun(t, loads, nil, rdn, 25, outage, nil, autoOutages(14))
	if p := *res.Hours[0].P; p > -863.9 {
		t.Fatalf("22:00 charges %.1f kW, want the most, 864", p)
	}
	if soc := *res.Hours[1].Soc; soc < 89.9 {
		t.Fatalf("SOC at midnight %.1f %%, want 90", soc)
	}
	if soc := *res.Hours[9].Soc; soc < 89.9 {
		t.Fatalf("SOC at 08:00 %.1f %%, want 90", soc)
	}
	plain := outageRun(t, loads, nil, rdn, 25, outage, nil, islandRules(20))
	if p := *plain.Hours[0].P; p < -863.9 {
		t.Fatalf("setup: plain AUTO charges at 22:00 too (%.1f kW)", p)
	}
}

// Row 2: an hour cheaper enough comes in an hour — 50 % at once, the
// rest from 23:00.
func TestAutoOutagesRestWaitsForACheaperHourSoon(t *testing.T) {
	prices := map[int]float64{0: 10, 5: 1}
	for h := 1; h < 10; h++ {
		if h != 5 {
			prices[h] = 7
		}
	}
	loads, rdn, outage := nightDay(prices)
	if g := cheaper(t, 7, 10); g < 0.1 {
		t.Fatalf("setup: 23:00 only %.0f %% cheaper", g*100)
	}
	res := outageRun(t, loads, nil, rdn, 25, outage, nil, autoOutages(14))
	if soc := *res.Hours[0].Soc; math.Abs(soc-50) > 0.1 {
		t.Fatalf("SOC at 23:00 %.2f %%, want 50 (the minimum at once, the rest waits)", soc)
	}
	if p := *res.Hours[1].P; p > -700 {
		t.Fatalf("23:00 charges %.1f kW, want the rest at once", p)
	}
	if soc := *res.Hours[1].Soc; soc < 89.9 {
		t.Fatalf("SOC at midnight %.1f %%, want 90", soc)
	}
}

// Row 3: 90 %, the outage in 3 h, the dearest hour now — the sale goes
// down to the minimum and comes back to 90 % by the outage; with the
// outage in an hour there is no time to come back: the battery holds.
func TestAutoOutagesSaleOnlyAboveTheNeed(t *testing.T) {
	loads := []float64{100, 100, 100, 100, 100, 100}
	rdn := []float64{15, 3, 3, 5, 5, 5}
	res := outageRun(t, loads, nil, rdn, 90, map[int]float64{3: 1, 4: 1}, nil, autoOutages(6))
	if p := *res.Hours[0].P; p < 100 {
		t.Fatalf("the dearest hour discharges %.1f kW, want a sale", p)
	}
	if soc := *res.Hours[0].Soc; soc < 49.9 {
		t.Fatalf("SOC after the sale %.1f %%, under the minimum 50", soc)
	}
	if soc := *res.Hours[2].Soc; soc < 89.9 {
		t.Fatalf("SOC at the outage %.1f %%, want 90", soc)
	}

	res = outageRun(t, loads, nil, rdn, 90, map[int]float64{1: 1, 2: 1}, nil, autoOutages(6))
	if p := *res.Hours[0].P; math.Abs(p) > 0.5 {
		t.Fatalf("no time to come back, yet %.1f kW", p)
	}
}

// Rule 3: an outage too soon to charge for — a warning with the charge
// the plan comes to it with; the plan still goes out.
func TestAutoOutagesTargetShortWarns(t *testing.T) {
	loads := []float64{100, 100, 100, 100}
	rdn := []float64{10, 10, 10, 10}
	res := outageRun(t, loads, nil, rdn, 25, map[int]float64{1: 1, 2: 1}, nil, autoOutages(4))
	var got *Issue
	for k := range res.Issues {
		if res.Issues[k].Kind == IssueAutoTarget {
			got = &res.Issues[k]
		}
	}
	if got == nil || got.Hour != 0 || got.Blocking || !strings.Contains(got.Text, "замість 90 %") {
		t.Fatalf("issues %+v", res.Issues)
	}
	if p := *res.Hours[0].P; p > -863.9 {
		t.Fatalf("the hour before the outage charges %.1f kW, want the most", p)
	}
}

// No outage ahead: only the minimum at once; above it the prices decide.
func TestAutoOutagesWithoutAnOutageOnlyTheMinimum(t *testing.T) {
	loads := []float64{100, 100, 100, 100, 100, 100, 100, 100}
	rdn := []float64{10, 10, 10, 10, 10, 1, 10, 10}
	res := outageRun(t, loads, nil, rdn, 25, nil, nil, autoOutages(8))
	if soc := *res.Hours[0].Soc; soc < 49.9 {
		t.Fatalf("SOC after the first hour %.1f %%, want the minimum 50 at once", soc)
	}
	for i := range res.Hours {
		if soc := *res.Hours[i].Soc; soc < 49.9 {
			t.Fatalf("hour %d at %.1f %%, under the minimum", i, soc)
		}
	}
	if p := *res.Hours[1].P; p < -0.5 {
		t.Fatalf("charged %.1f kW above the minimum though 03:00 is cheaper", p)
	}
}

// Without the island rules (the «Без мережі» switch off) the rules do
// nothing: the mode is that switch's.
func TestAutoOutagesNeedTheIslandRules(t *testing.T) {
	loads, rdn, outage := nightDay(map[int]float64{5: 1})
	off := func(in *Inputs, m *Model) {
		autoOutages(14)(in, m)
		in.IslandRules = false
	}
	res := outageRun(t, loads, nil, rdn, 25, outage, nil, off)
	plain := outageRun(t, loads, nil, rdn, 25, outage, nil)
	for i := range res.Hours {
		if a, b := deref(res.Hours[i].P), deref(plain.Hours[i].P); a != b {
			t.Fatalf("hour %d: %v, plain %v", i, a, b)
		}
	}
}

// After an outage the charge-up starts again (rule 1: «після
// відключення»): the next outage's 90 % comes at once, not at the
// cheap hour later.
func TestAutoOutagesChargeUpAfterAnOutage(t *testing.T) {
	loads := make([]float64, 12)
	rdn := make([]float64, 12)
	for i := range loads {
		loads[i], rdn[i] = 300, 10
	}
	rdn[8] = 1
	outage := map[int]float64{2: 1, 3: 1, 10: 1, 11: 1}
	res := outageRun(t, loads, nil, rdn, 90, outage, nil, autoOutages(12))
	if soc := *res.Hours[3].Soc; soc > 60 {
		t.Fatalf("setup: the first outage left %.1f %%", soc)
	}
	if soc := *res.Hours[4].Soc; soc < 89.9 {
		t.Fatalf("SOC an hour after the outage %.1f %%, want 90 at once", soc)
	}
}

// ems_planner_offgrid.md §2.10 «Сонце від мережі не обмежується»: export
// allowed, the sale at a loss, the battery full — the sun is not cut for
// the price, the surplus goes out; with the owner's ban on export it has
// nowhere to go and is cut.
func TestSunNotCutWithTheGrid(t *testing.T) {
	run := func(block bool) Result {
		cfg := defaultCfg()
		cfg.BlockExport = block
		return scenario{loads: []float64{100}, pv: []float64{500}, rdn: []float64{-3}, startPct: 90, cfg: cfg}.run(t)
	}
	if _, sell := zeSite().Prices(-3); sell >= 0 {
		t.Fatalf("setup: the sale pays %.2f", sell)
	}
	res := run(false)
	if c, e := *res.Hours[0].Curtailed, *res.Hours[0].Export; c > 0.05 || e < 399.9 {
		t.Fatalf("export allowed: curtailed %.1f, export %.1f", c, e)
	}
	res = run(true)
	if c, e := *res.Hours[0].Curtailed, *res.Hours[0].Export; c < 399.9 || e > 0.05 {
		t.Fatalf("export banned: curtailed %.1f, export %.1f", c, e)
	}
}

// autoWith is autoOutages with its numbers changed.
func autoWith(n int, f func(*AutoOutages)) func(*Inputs, *Model) {
	return func(in *Inputs, m *Model) {
		autoOutages(n)(in, m)
		f(in.AutoOutages)
	}
}

// §2.10 rule 3 (09.12.2026): each outage's own target — 41 % for its
// need, not the 90 % that stood for every one.
func TestAutoOutagesTargetPerOutage(t *testing.T) {
	loads, rdn, outage := nightDay(nil)
	res := outageRun(t, loads, nil, rdn, 25, outage, nil, autoWith(14, func(a *AutoOutages) {
		for i := range a.MinPct {
			a.MinPct[i] = 30
		}
		a.TargetAt = make([]float64, 14)
		for i := range a.TargetAt {
			a.TargetAt[i] = 41
		}
	}))
	if soc := *res.Hours[9].Soc; soc < 40.9 || soc > 45 {
		t.Fatalf("SOC at 08:00 %.1f %%, want 41", soc)
	}
}

// §2.10 «Заряд одразу на повну»: asap charges at once at full power to
// the ceiling with no outage ahead, the cheaper hour at 03:00 or not.
func TestAutoOutagesAsapChargesAtOnce(t *testing.T) {
	loads, rdn, _ := nightDay(map[int]float64{5: 1})
	asap := func(on bool) func(*Inputs, *Model) {
		return autoWith(14, func(a *AutoOutages) {
			for i := range a.MinPct {
				a.MinPct[i] = 30
			}
			a.Asap = on
		})
	}
	res := outageRun(t, loads, nil, rdn, 40, map[int]float64{}, nil, asap(true))
	if p := *res.Hours[0].P; p > -863.9 {
		t.Fatalf("asap: 22:00 charges %.1f kW, want the most, 864", p)
	}
	res = outageRun(t, loads, nil, rdn, 40, map[int]float64{}, nil, asap(false))
	if p := *res.Hours[0].P; p < -1 {
		t.Fatalf("cheaper hours: 22:00 charges %.1f kW, want none", p)
	}
}

// §2.10 «Зона цілі» (10.12.2026): 89 % against 90 % is there — no top-up
// before the outage; without the zone the plan buys the last 1 %.
func TestAutoOutagesDeadband(t *testing.T) {
	loads, rdn, outage := nightDay(nil)
	zone := func(pct float64) func(*Inputs, *Model) {
		return autoWith(14, func(a *AutoOutages) { a.DeadbandPct = pct })
	}
	res := outageRun(t, loads, nil, rdn, 89, outage, nil, zone(2))
	for i := 0; i < 10; i++ {
		if p := *res.Hours[i].P; p < -0.5 {
			t.Fatalf("zone 2 %%: hour %d charges %.1f kW", i, p)
		}
	}
	if soc := *res.Hours[9].Soc; soc < 88.9 {
		t.Fatalf("zone 2 %%: SOC at 08:00 %.1f %%, want 89 held", soc)
	}
	res = outageRun(t, loads, nil, rdn, 89, outage, nil, zone(0))
	if soc := *res.Hours[9].Soc; soc < 89.9 {
		t.Fatalf("no zone: SOC at 08:00 %.1f %%, want 90", soc)
	}
}
