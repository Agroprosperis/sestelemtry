package offgrid

import (
	"math"
	"strings"
	"testing"
	"time"
)

var zeAdvice = AdviceParams{
	CapacityKwh: 1720, FloorPct: 20, SwitchSocPct: 30, ChargeKw: 864, DischargeKw: 864,
	IslandMaxKw: 576, GenRatedKw: 734, GenMinKw: 220,
	ExtraStopThresholdUah: 1000, RechargeUahPerKwh: 5,
	Fuel: Fuel{Set: true, Method: "per_kwh", LPerKwh: 0.26, UahPerKwh: 14.3},
}

// ems_offgrid_block_ui.md §13 п.11–12, ze 03.12 13:20: on the island
// since 13:03 at 89,3 %, 36 кВт to 16:00. «Генератор одразу» tops the
// battery up to 90 % and no further — about 12 kWh, not the 184 to 100 % —
// and counts 3 short stops: the island's start, the generator, the grid.
func TestGeneratorAtOnceInAnIsland(t *testing.T) {
	p := zeAdvice
	p.GenChargeMaxPct, p.InIsland = 90, true
	from := time.Date(2026, 12, 3, 11, 20, 0, 0, time.UTC)
	hours := []Hour{{From: from, Fraction: 40.0 / 60, LoadKw: 36}, {From: from.Add(40 * time.Minute), Fraction: 1, LoadKw: 36}, {From: from.Add(100 * time.Minute), Fraction: 1, LoadKw: 36}}
	g := variant(Advise(hours, 89.3, p), VariantGenerator)
	if g.Stops != 3 || g.EndSoc > 90 || g.EndSoc < 89.9 {
		t.Fatalf("B %+v", g)
	}
	p.GenChargeMaxPct, p.InIsland = 0, false
	if g := variant(Advise(hours, 89.3, p), VariantGenerator); g.Stops != 2 || g.EndSoc < 99.9 {
		t.Fatalf("without the cap and before the island: %+v", g)
	}
}

// ems_offgrid_block_ui.md §8.2, answer of 03.12.2026: a charge that lasts
// the outage is carried on at its last load: 2 h at 300 kW from 90 % to
// 20 % leave 1 204 kWh less 600 — 2 h more at 300 kW.
func TestBeyondTheOutage(t *testing.T) {
	p := zeAdvice
	from := time.Date(2026, 11, 30, 16, 0, 0, 0, time.UTC)
	end := from.Add(2 * time.Hour)
	hours := flatHours(from, 2, 300)
	if LastsUntil(hours, 90, p) != nil {
		t.Fatal("lasts the outage")
	}
	got := LastsUntil(Beyond(hours, end), 90, p)
	if want := from.Add(4*time.Hour + 0*time.Minute); got == nil || got.Sub(want).Abs() > 2*time.Minute {
		t.Fatalf("beyond: %v, want about %v", got, want)
	}
	if len(Beyond(nil, end)) != 0 {
		t.Fatal("nothing to carry on")
	}
}

// ems_offgrid_advice.md §10.5, the spec's numbers: 18:00–22:00, 300 kW
// (360 with the margin), from 90 %: about 1 150 kWh reach the bus — the
// island lasts 3 h 12 min with the margin, 3 h 50 min without.
func TestLastsUntilWithAndWithoutTheMargin(t *testing.T) {
	p := zeAdvice
	p.Eta, p.ErrorMarginPct = math.Sqrt(0.913), 20
	from := time.Date(2026, 11, 30, 16, 0, 0, 0, time.UTC) // 18:00 in Kyiv
	hours := flatHours(from, 4, 360)
	with := LastsUntil(hours, 90, p)
	if with == nil || !with.Equal(from.Add(3*time.Hour+11*time.Minute)) {
		t.Fatalf("with the margin: %v", with)
	}
	plain := LastsUntil(Plain(hours, p), 90, p)
	if plain == nil || !plain.Equal(from.Add(3*time.Hour+50*time.Minute)) {
		t.Fatalf("without the margin: %v", plain)
	}
	if LastsUntil(flatHours(from, 2, 300), 90, p) != nil {
		t.Fatal("a charge that lasts says no time")
	}
	// The variant A and the block count alike: the losses in.
	if a := variant(Advise(hours, 90, p), VariantIsland); a.Feasible || a.EndSoc > 20 {
		t.Fatalf("variant A: %+v", a)
	}
	// §10.5 п. 7: at 20:00 from 50 %, 2 h to go, no sun: the charge to 20 %
	// that reaches the bus over the time left.
	hold := HoldKw(from.Add(2*time.Hour), from.Add(4*time.Hour), 50, flatHours(from.Add(2*time.Hour), 2, 300), p)
	if want := math.Floor(0.3 * 1720 * math.Sqrt(0.913) / 2); hold == nil || *hold != want {
		t.Fatalf("hold %v, want %.0f", hold, want)
	}
}

// §10.6 п. 4: 2 h at 300 kW (360 with the margin) from 60 %: short with
// the margin, enough without — variant A is tight, not impossible.
func TestIslandTightWithoutTheMargin(t *testing.T) {
	p := zeAdvice
	p.Eta, p.ErrorMarginPct = math.Sqrt(0.913), 20
	a := variant(Advise(flatHours(at(18, 0), 2, 360), 60, p), VariantIsland)
	if a.Feasible || !a.Tight || a.Why != "впритул: без запасу вистачає" {
		t.Fatalf("variant A: %+v", a)
	}
	if a := variant(Advise(flatHours(at(18, 0), 2, 360), 50, p), VariantIsland); a.Tight || a.Feasible {
		t.Fatalf("short either way: %+v", a)
	}
}

func flatHours(from time.Time, h int, load float64) []Hour {
	return HoursOf(from, from.Add(time.Duration(h)*time.Hour), func(time.Time) (float64, float64) { return load, 0 })
}

func variant(a Advice, id string) Variant {
	for _, v := range a.Variants {
		if v.ID == id {
			return v
		}
	}
	return Variant{}
}

// A short outage at a light load: the island is the cheapest.
func TestAdviseIslandForAShortOutage(t *testing.T) {
	a := Advise(flatHours(at(10, 0), 2, 200), 80, zeAdvice)
	// The charge at the end unrounded: the block rounds it once (§1 п.19).
	if va := variant(a, VariantIsland); !va.Feasible || *va.CostUah != 2000 || math.Abs(va.EndSoc-56.744) > 0.001 {
		t.Fatalf("A %+v", va)
	}
	// 200 kW is below the generator's 220: it charges the battery 20 kW.
	vb := variant(a, VariantGenerator)
	if !vb.Feasible || *vb.CostUah != 6092 || vb.FuelL != 114.4 {
		t.Fatalf("B %+v", vb)
	}
	if vc := variant(a, VariantIslandToGen); vc.Feasible || vc.Why != "не потрібен: до мережі заряд не дійде до 30 %" {
		t.Fatalf("C %+v", vc)
	}
	if a.Recommended != VariantIsland {
		t.Fatalf("advice %s: %s", a.Recommended, a.Why)
	}
}

// A long one: the island hands over at 30 %; C beats B by more than the
// threshold, so the extra stop is worth it — not with a higher one.
func TestAdviseIslandThenGenerator(t *testing.T) {
	hours := flatHours(at(8, 0), 8, 300)
	a := Advise(hours, 60, zeAdvice)
	if va := variant(a, VariantIsland); va.Feasible {
		t.Fatalf("A %+v", va)
	}
	vc := variant(a, VariantIslandToGen)
	if !vc.Feasible || vc.SwitchAt == nil || !vc.SwitchAt.Equal(at(9, 43)) || vc.Stops != 3 {
		t.Fatalf("C %+v (switch %v)", vc, vc.SwitchAt)
	}
	vb := variant(a, VariantGenerator)
	if a.Recommended != VariantIslandToGen || *vb.CostUah-*vc.CostUah < 1000 {
		t.Fatalf("advice %s (%v vs %v)", a.Recommended, *vb.CostUah, *vc.CostUah)
	}
	p := zeAdvice
	p.ExtraStopThresholdUah = 10000
	if a := Advise(hours, 60, p); a.Recommended != VariantGenerator {
		t.Fatalf("high threshold: %s", a.Recommended)
	}
}

func TestAdviseLimits(t *testing.T) {
	a := Advise(flatHours(at(10, 0), 1, 700), 80, zeAdvice)
	if va := variant(a, VariantIsland); va.Feasible || !strings.Contains(va.Why, "острова") {
		t.Fatalf("700 kW island: %+v", va)
	}
	if a.Recommended != VariantGenerator {
		t.Fatalf("700 kW: %s", a.Recommended)
	}
	a = Advise(flatHours(at(10, 0), 1, 900), 80, zeAdvice)
	if a.LimitLoadKw == nil || *a.LimitLoadKw != 734 || variant(a, VariantGenerator).Feasible || a.Recommended != "" {
		t.Fatalf("900 kW: %+v", a)
	}
	p := zeAdvice
	p.Fuel = Fuel{}
	a = Advise(flatHours(at(10, 0), 1, 300), 80, p)
	if vb := variant(a, VariantGenerator); vb.CostUah != nil || !strings.Contains(strings.Join(vb.Notes, ";"), "пального") {
		t.Fatalf("no fuel price: %+v", vb)
	}
}

func TestRechargePrice(t *testing.T) {
	got := RechargePrice([]float64{9, 3, 5, 4}, 1000, 864, 0.9, 0.6)
	if math.Abs(got-(3.5/0.9+0.6)) > 1e-9 {
		t.Fatalf("recharge %v", got)
	}
	if RechargePrice(nil, 100, 864, 0.9, 0.6) != 0 {
		t.Fatal("no prices")
	}
}

func TestGenCharge(t *testing.T) {
	if h := GenCharge(150, zeAdvice, 480, 55, 1.2, 0.26, true); h.TargetKw != 220 || !strings.Contains(h.Why, "обов'язковий") {
		t.Fatalf("below the minimum: %+v", h)
	}
	if h := GenCharge(300, zeAdvice, 480, 55, 1.2, 0.26, true); h.TargetKw != 220 || h.GenChargeUahPerKwh != 17.16 {
		t.Fatalf("dearer than the grid: %+v", h)
	}
	if h := GenCharge(300, zeAdvice, 480, 55, 1.2, 0.26, false); h.TargetKw != 480 {
		t.Fatalf("no time to recharge from the grid: %+v", h)
	}
	cheap := zeAdvice
	cheap.RechargeUahPerKwh = 20
	if h := GenCharge(300, cheap, 480, 55, 1.2, 0.26, true); h.TargetKw != 480 {
		t.Fatalf("cheaper than the grid: %+v", h)
	}
}

func TestAvailableNow(t *testing.T) {
	now := at(10, 0)
	a := AvailableNow(now, 60, 800, 50, 300, flatHours(now, 4, 300), zeAdvice)
	if a.IslandKw != 626 || a.GeneratorKw != 1534 {
		t.Fatalf("power %+v", a)
	}
	// 688 kWh over 250 kW net: 165 min; the generator by 12:31.
	if a.AutonomyNowMin == nil || *a.AutonomyNowMin != 165 || !a.StartGeneratorBy.Equal(at(12, 31)) {
		t.Fatalf("autonomy %+v", a)
	}
	if a.AutonomyPlanMin == nil || *a.AutonomyPlanMin != 138 {
		t.Fatalf("plan autonomy %v", a.AutonomyPlanMin)
	}
	// ze 29.11: 40492 read 1 083 kW; the page said «до 1 817 кВт».
	a = AvailableNow(now, 86, 1083, 0, 27, nil, zeAdvice)
	if a.IslandKw != 576 || a.GeneratorKw != 1598 {
		t.Fatalf("passport cap %+v", a)
	}
}

// ems_offgrid_block_ui.md §14.10 п.107: the island's cost is the energy the
// battery gives the bus at the recharge price — its losses are in the price
// once, not in the charge's drop again. п.93: a tight island has its
// figures; п.95: a short one says it in the block's words.
func TestIslandCostOnceAndFiguresWhenShort(t *testing.T) {
	p := zeAdvice
	p.Eta = 0.955
	a := Advise(flatHours(at(10, 0), 2, 200), 80, p)
	if va := variant(a, VariantIsland); !va.Feasible || *va.CostUah != 2000 {
		t.Fatalf("island %+v", va)
	}
	short := Advise(flatHours(at(10, 0), 4, 300), 60, p)
	va := variant(short, VariantIsland)
	if va.Feasible || va.Why != IslandShortWhy || va.CostUah == nil || *va.CostUah != 6000 || va.EndSoc >= 20 {
		t.Fatalf("short island %+v", va)
	}
	if c := variant(short, VariantIslandToGen); c.CostUah == nil || !c.Feasible {
		t.Fatalf("island, then the generator %+v", c)
	}
}
