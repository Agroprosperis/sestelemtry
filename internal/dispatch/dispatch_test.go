package dispatch

import (
	"math"
	"strings"
	"testing"
)

// Scenarios from the demo guide (ems-demo-guide.md §4, §7).

func kw(v float64) *float64 { return &v }

type scenario struct {
	loads    []float64
	pv       []float64
	rdn      []float64
	startPct float64
	cfg      Constraints
	commands map[int]Command // hour → command (ID = type, one block per type)
}

func (s scenario) run(t *testing.T) Result {
	t.Helper()
	site := zeSite()
	n := len(s.loads)
	m := Model{Loads: make([]*float64, n), Commands: make([]*Command, n), Cfg: s.cfg}
	in := Inputs{Site: site, StartKwh: site.CapacityKwh * s.startPct / 100, PV: make([]float64, n), Rdn: make([]*float64, n)}
	for i := 0; i < n; i++ {
		m.Loads[i] = kw(s.loads[i])
		if s.pv != nil {
			in.PV[i] = s.pv[i]
		}
		price := 5.0
		if s.rdn != nil {
			price = s.rdn[i]
		}
		in.Rdn[i] = kw(price)
	}
	for h, c := range s.commands {
		c := c
		if c.ID == "" {
			c.ID = string(c.Type)
		}
		m.Commands[h] = &c
	}
	res, err := Simulate(in, m)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func defaultCfg() Constraints {
	return Constraints{ReservePct: 20, GridCharge: true, EssSale: true, ImportCapKw: 1700, ExportCapKw: kw(800)}
}

func approx(t *testing.T, what string, got *float64, want float64) {
	t.Helper()
	if got == nil || math.Abs(*got-want) > 0.05 {
		t.Fatalf("%s = %v, want %v", what, deref(got), want)
	}
}

func deref(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

// §4 table: load 200 kW, no PV, enough energy.
func TestGuideCoverVsFixedVsExport(t *testing.T) {
	cases := []struct {
		name            string
		cmd             Command
		discharge, expo float64
	}{
		{"cover 300", Command{Type: CmdCover, Value: 300}, 200, 0},
		{"fixed discharge 300", Command{Type: CmdFixed, Value: 300, Direction: "discharge"}, 300, 100},
		{"export 300", Command{Type: CmdExport, Value: 300}, 500, 300},
	}
	for _, c := range cases {
		res := scenario{loads: []float64{200}, startPct: 90, cfg: defaultCfg(), commands: map[int]Command{0: c.cmd}}.run(t)
		approx(t, c.name+" discharge", res.Hours[0].P, c.discharge)
		approx(t, c.name+" export", res.Hours[0].Export, c.expo)
		if len(res.Issues) != 0 {
			t.Fatalf("%s: unexpected issues %+v", c.name, res.Issues)
		}
	}
	// Load grows to 250: fixed 300 exports 50; export 300 needs 550.
	res := scenario{loads: []float64{250}, startPct: 90, cfg: defaultCfg(), commands: map[int]Command{0: {Type: CmdFixed, Value: 300, Direction: "discharge"}}}.run(t)
	approx(t, "fixed at 250 export", res.Hours[0].Export, 50)
	res = scenario{loads: []float64{250}, startPct: 90, cfg: defaultCfg(), commands: map[int]Command{0: {Type: CmdExport, Value: 300}}}.run(t)
	approx(t, "export 300 at 250 discharge", res.Hours[0].P, 550)
	// 100 kW PV at 200 kW load: export 300 needs 400 from the battery.
	res = scenario{loads: []float64{200}, pv: []float64{100}, startPct: 90, cfg: defaultCfg(), commands: map[int]Command{0: {Type: CmdExport, Value: 300}}}.run(t)
	approx(t, "export 300 with PV discharge", res.Hours[0].P, 400)
	// §2.10, відповідь автора 03.12.2026: N caps the battery's sale, not
	// the sun's — with the battery full the sun over N still goes out.
	res = scenario{loads: []float64{100}, pv: []float64{600}, startPct: 90, cfg: defaultCfg(), commands: map[int]Command{0: {Type: CmdExport, Value: 300}}}.run(t)
	approx(t, "export 300, battery full, 500 kW of sun over the load", res.Hours[0].Export, 500)
	approx(t, "no sun cut", res.Hours[0].Curtailed, 0)
}

// §7: AUTO with an import cap of 150 kW at 400 kW load needs ≥ 250 kW.
func TestGuideImportCap(t *testing.T) {
	res := scenario{loads: []float64{400}, startPct: 80, cfg: defaultCfg(), commands: map[int]Command{0: {Type: CmdCap, Value: 150}}}.run(t)
	if *res.Hours[0].Import > 150.05 {
		t.Fatalf("import = %v, want ≤ 150", *res.Hours[0].Import)
	}
	if *res.Hours[0].P < 249.95 {
		t.Fatalf("discharge = %v, want ≥ 250", *res.Hours[0].P)
	}
}

// §7: charge to 80 % by 06:00 from 20 % needs ~1080 kWh at the input —
// more than 864 kW in one hour, so AUTO starts earlier.
func TestGuideTargetPrechargesEarlier(t *testing.T) {
	loads := []float64{100, 100, 100, 100, 100, 100}
	res := scenario{loads: loads, startPct: 20, cfg: defaultCfg(),
		commands: map[int]Command{5: {Type: CmdTarget, Value: 80}}}.run(t)
	if soc := *res.Hours[5].Soc; soc < 79.95 {
		t.Fatalf("SOC at 06:00 = %.2f, want 80", soc)
	}
	early := 0.0
	for i := 0; i < 5; i++ {
		early += math.Max(0, -*res.Hours[i].P)
	}
	if early < 100 {
		t.Fatalf("charge before 05:00 = %.1f kWh, want a pre-charge", early)
	}
	if len(res.Issues) != 0 {
		t.Fatalf("unexpected issues %+v", res.Issues)
	}
}

// outageRun is a desk day with scheduled outages; opts set the island
// rules or change the model.
func outageRun(t *testing.T, loads, pv, rdn []float64, startPct float64, outage map[int]float64, cmds map[int]Command, opts ...func(*Inputs, *Model)) Result {
	t.Helper()
	site := zeSite()
	n := len(loads)
	m := Model{Loads: make([]*float64, n), Commands: make([]*Command, n), Cfg: defaultCfg()}
	in := Inputs{Site: site, StartKwh: site.CapacityKwh * startPct / 100, PV: make([]float64, n), Rdn: make([]*float64, n),
		OutageHours: outage, IslandMaxKw: 576}
	for i := 0; i < n; i++ {
		m.Loads[i], in.Rdn[i] = kw(loads[i]), kw(rdn[i])
		if pv != nil {
			in.PV[i] = pv[i]
		}
	}
	for h, c := range cmds {
		c := c
		c.ID = string(c.Type)
		m.Commands[h] = &c
	}
	for _, o := range opts {
		o(&in, &m)
	}
	res, err := Simulate(in, m)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func islandRules(margin float64) func(*Inputs, *Model) {
	return func(in *Inputs, _ *Model) {
		in.IslandRules, in.IslandFloorPct, in.LoadMarginPct = true, 20, margin
	}
}

// ems_planner_offgrid.md §4: with the island rules the load of an outage
// comes before money, so the plan charges for it by itself, cheapest
// hour first — no separate charge target.
func TestIslandRulesChargeForTheOutage(t *testing.T) {
	loads := []float64{100, 100, 100, 100, 100, 100}
	rdn := []float64{9, 2, 9, 9, 9, 9}
	outage := map[int]float64{4: 1, 5: 1}
	res := outageRun(t, loads, nil, rdn, 30, outage, nil, islandRules(20))
	for _, i := range []int{4, 5} {
		if h := res.Hours[i]; math.Abs(*h.P-120) > .05 || *h.Unserved > .05 || *h.Import != 0 {
			t.Fatalf("hour %d: %+v", i, h)
		}
	}
	if p := *res.Hours[1].P; p > -100 {
		t.Fatalf("the cheap hour charged %.1f kW, want the charge there", p)
	}
	if len(res.Issues) != 0 {
		t.Fatalf("issues %+v", res.Issues)
	}
	// The same day by the prices alone leaves part of the outage uncovered.
	free := outageRun(t, loads, nil, rdn, 30, outage, nil)
	if *free.Hours[4].Unserved+*free.Hours[5].Unserved < 1 {
		t.Fatalf("without the rules: %+v %+v", free.Hours[4], free.Hours[5])
	}
}

// §3.2: in an island hour the charge may go to its own floor, under the
// site's reserve. The reserve after the outage is charged for ahead when
// it can be; when it cannot, the outage is still covered and the plan
// stands.
func TestIslandFloorUnderTheReserve(t *testing.T) {
	loads := []float64{100, 100, 100, 100, 100, 100}
	rdn := []float64{5, 5, 5, 5, 5, 5}
	outage := map[int]float64{1: 1, 2: 1, 3: 1}
	reserve35 := func(_ *Inputs, m *Model) { m.Cfg.ReservePct = 35 }
	res := outageRun(t, loads, nil, rdn, 45, outage, nil, islandRules(20), reserve35)
	for _, i := range []int{1, 2, 3} {
		if h := res.Hours[i]; math.Abs(*h.P-120) > .05 || *h.Unserved > .05 {
			t.Fatalf("hour %d: %+v", i, h)
		}
	}
	if soc := *res.Hours[3].Soc; soc < 34.95 {
		t.Fatalf("SOC after the outage = %.2f, want the reserve charged for ahead", soc)
	}
	noGridCharge := func(_ *Inputs, m *Model) { m.Cfg.GridCharge = false }
	res = outageRun(t, loads, nil, rdn, 45, outage, nil, islandRules(20), reserve35, noGridCharge)
	if soc := *res.Hours[3].Soc; soc > 30 || soc < 19.95 {
		t.Fatalf("SOC after the outage = %.2f, want under the reserve, over 20 %%", soc)
	}
	for _, i := range []int{1, 2, 3} {
		if *res.Hours[i].Unserved > .05 {
			t.Fatalf("hour %d uncovered without the grid charge: %+v", i, res.Hours[i])
		}
	}
}

// ems_planner_offgrid.md §2.1 (ems-spec 75f5019), the author's check: the
// switch off, a 2-hour outage at 350 kW from 90 %, no sun, a dear hour
// after it. In the island the battery carries the load — it does not
// keep the energy for the dear hour.
func TestIslandDischargeIsNotThePlansChoice(t *testing.T) {
	res := outageRun(t, []float64{350, 350, 350, 350}, nil, []float64{5, 5, 15, 15}, 90, map[int]float64{0: 1, 1: 1}, nil)
	for _, i := range []int{0, 1} {
		if h := res.Hours[i]; math.Abs(*h.P-350) > .05 || *h.Unserved > .05 {
			t.Fatalf("hour %d: %+v", i, h)
		}
	}
	eta := zeSite().Eta()
	if drop := (90 - *res.Hours[1].Soc) / 100 * zeSite().CapacityKwh; math.Abs(drop-700/eta) > 1 {
		t.Fatalf("the charge fell %.0f kWh, want %.0f", drop, 700/eta)
	}
}

// §2.1: what the battery cannot carry to the outage's end goes from its
// first hour — the early hours covered, the late ones not.
func TestIslandDrainsFromTheFirstHour(t *testing.T) {
	res := outageRun(t, []float64{100, 100, 100, 100}, nil, []float64{5, 5, 5, 15}, 30, map[int]float64{0: 1, 1: 1, 2: 1}, nil)
	site := zeSite()
	avail := (0.30 - 0.20) * site.CapacityKwh * site.Eta()
	if h := res.Hours[0]; math.Abs(*h.P-100) > .05 || *h.Unserved > .05 {
		t.Fatalf("hour 0: %+v", h)
	}
	if h := res.Hours[1]; math.Abs(*h.P-(avail-100)) > .1 || math.Abs(*h.Unserved-(200-avail)) > .1 {
		t.Fatalf("hour 1: %+v, want %.1f kW", h, avail-100)
	}
	if h := res.Hours[2]; *h.P > .05 || math.Abs(*h.Unserved-100) > .05 || math.Abs(*h.Soc-20) > .05 {
		t.Fatalf("hour 2: %+v", h)
	}
}

// §2.3, the spec's check: 18:00–22:00, 300 kW (360 with the margin), from
// 90 % with the floor at 20 %. The hours fill from the first; the charge
// runs short in the last one — one shortfall for the outage, no per-hour
// warning.
func TestShortfallAtTheEndOfTheOutage(t *testing.T) {
	loads := []float64{300, 300, 300, 300, 300, 300}
	outage := map[int]float64{1: 1, 2: 1, 3: 1, 4: 1}
	res := outageRun(t, loads, nil, []float64{5, 5, 5, 5, 5, 5}, 90, outage, nil, islandRules(20))
	for _, i := range []int{1, 2, 3} {
		if h := res.Hours[i]; math.Abs(*h.P-360) > .05 || *h.Unserved > .05 || math.Abs(*h.MarginKw-60) > .05 {
			t.Fatalf("hour %d: %+v", i, h)
		}
	}
	if len(res.Issues) != 0 || len(res.Shortfalls) != 1 {
		t.Fatalf("issues %+v, shortfalls %+v", res.Issues, res.Shortfalls)
	}
	site := zeSite()
	avail := (0.90 - 0.20) * site.CapacityKwh * site.Eta()
	sf := res.Shortfalls[0]
	if sf.From != 1 || sf.To != 5 || sf.First != 4 || math.Abs(sf.UnservedKwh-(1440-avail)) > .1 {
		t.Fatalf("shortfall %+v, want %.1f kWh", sf, 1440-avail)
	}
	if sf.RunsOut == nil || math.Abs(*sf.RunsOut-(4+(avail-1080)/360)) > .001 {
		t.Fatalf("runs out at %v, want %.3f", sf.RunsOut, 4+(avail-1080)/360)
	}
	if sf.AvgLoadKw == nil || math.Abs(*sf.AvgLoadKw-avail/4/1.2) > .01 || len(sf.OverPower) != 0 {
		t.Fatalf("mean load %v, want %.1f", sf.AvgLoadKw, avail/4/1.2)
	}
}

// ems_offgrid_advice.md §10.5 п. 6: the same outage allowed down to 10 %:
// the charge goes deeper there and covers more; another outage of the
// day keeps 20 %.
func TestDeepFloorForOneOutage(t *testing.T) {
	loads := []float64{300, 300, 300, 300, 300, 300, 300, 300}
	outage := map[int]float64{1: 1, 2: 1, 3: 1, 4: 1, 6: 1, 7: 1}
	deep := func(in *Inputs, _ *Model) { in.IslandFloorAt = map[int]float64{1: 10, 2: 10, 3: 10, 4: 10} }
	res := outageRun(t, loads, nil, []float64{5, 5, 5, 5, 5, 5, 5, 5}, 90, outage, nil, islandRules(20), deep)
	site := zeSite()
	avail := (0.90 - 0.10) * site.CapacityKwh * site.Eta()
	if h := res.Hours[4]; math.Abs(*h.P-(avail-1080)) > .1 || math.Abs(*h.Soc-10) > .05 {
		t.Fatalf("the allowed outage's last hour: %+v, want %.1f kW to 10 %%", h, avail-1080)
	}
	for _, i := range []int{6, 7} {
		if *res.Hours[i].Soc < 19.95 {
			t.Fatalf("the evening outage at hour %d below 20 %%: %+v", i, res.Hours[i])
		}
	}
	if r := strings.Join(res.Hours[7].Reasons, "; "); !strings.Contains(r, "заряд на нижній межі 20 %") {
		t.Fatalf("the evening outage's note: %q", r)
	}
	// Without the permission the first outage stops at 20 %.
	plain := outageRun(t, loads, nil, []float64{5, 5, 5, 5, 5, 5, 5, 5}, 90, outage, nil, islandRules(20))
	if math.Abs(*plain.Hours[4].Soc-20) > .05 {
		t.Fatalf("without it: %+v", plain.Hours[4])
	}
}

// ems_planner_offgrid.md §2.7, the spec's check: 06:00 at 42 %, the
// outage 08:00–10:00, 122 kW (146,4 with the margin), the forecast 95 kW
// every hour, 07:00 dearer than 11:00. With the sun of the last days at
// 20 kW the plan comes to 08:00 at 35,4 % and sells nothing under it;
// with 95 kW of fact it may sell down to 26,25 %. An operator's discharge
// over 06:00–08:00, with no hour left to charge, is carried out, and the
// outage's shortfall is put on it.
func TestCautiousSunHoldsTheChargeForTheOutage(t *testing.T) {
	loads := []float64{122, 122, 122, 122, 122, 122}
	pv := []float64{95, 95, 95, 95, 95, 95}
	rdn := []float64{9, 12, 5, 5, 6, 3}
	outage := map[int]float64{2: 1, 3: 1}
	sun := func(kw float64) func(*Inputs, *Model) {
		return func(in *Inputs, _ *Model) { in.IslandPV = map[int]float64{2: kw, 3: kw} }
	}
	site := zeSite()
	need := func(sunKw float64) float64 { return 20 + (146.4-sunKw)*2/site.Eta()/site.CapacityKwh*100 }
	for _, c := range []struct{ sun, want float64 }{{20, need(20)}, {95, need(95)}} {
		res := outageRun(t, loads, pv, rdn, 42, outage, nil, islandRules(20), sun(c.sun))
		if at := *res.Hours[2].Before; math.Abs(at-c.want) > .05 {
			t.Fatalf("sun %.0f kW: %.2f %% at 08:00, want %.2f", c.sun, at, c.want)
		}
		for _, i := range []int{2, 3} {
			if h := res.Hours[i]; *h.Unserved > .05 || h.PVPlan == nil || *h.PVPlan != c.sun {
				t.Fatalf("sun %.0f kW, hour %d: %+v", c.sun, i, h)
			}
		}
		if len(res.Shortfalls) != 0 {
			t.Fatalf("sun %.0f kW: shortfalls %+v", c.sun, res.Shortfalls)
		}
	}
	if math.Abs(need(20)-35.4) > .05 || math.Abs(need(95)-26.25) > .05 {
		t.Fatalf("the need: %.2f and %.2f %%", need(20), need(95))
	}

	cmd := Command{Type: CmdFixed, Value: 300, Direction: "discharge"}
	res := outageRun(t, loads, pv, rdn, 42, outage, map[int]Command{0: cmd, 1: cmd}, islandRules(20), sun(20))
	if p := *res.Hours[0].P; math.Abs(p-300) > .05 {
		t.Fatalf("the operator's discharge at 06:00 = %.1f kW, want it carried out", p)
	}
	if len(res.Shortfalls) != 1 {
		t.Fatalf("shortfalls %+v", res.Shortfalls)
	}
	sf := res.Shortfalls[0]
	if sf.CommandHour == nil || *sf.CommandHour != 0 || math.Abs(sf.ByCommandsKwh-sf.UnservedKwh) > .1 || math.Abs(sf.UnservedKwh-252.8) > .1 {
		t.Fatalf("shortfall %+v, want 252,8 kWh, all of it on the 06:00 command", sf)
	}
}

// §2.1: two outages and too little charge for both — the first drains
// first, it does not save the energy for the second.
func TestTheFirstOutageDrainsFirst(t *testing.T) {
	noGridCharge := func(_ *Inputs, m *Model) { m.Cfg.GridCharge = false }
	res := outageRun(t, []float64{100, 100, 100, 100}, nil, []float64{5, 5, 5, 15}, 25, map[int]float64{0: 1, 2: 1}, nil, noGridCharge)
	site := zeSite()
	avail := (0.25 - 0.20) * site.CapacityKwh * site.Eta()
	if h := res.Hours[0]; math.Abs(*h.P-avail) > .1 {
		t.Fatalf("the first outage: %+v, want %.1f kW", h, avail)
	}
	if h := res.Hours[2]; *h.P > .05 || math.Abs(*h.Unserved-100) > .05 {
		t.Fatalf("the second outage: %+v", h)
	}
}

// §2.1: without the switch the plan does not charge for an outage ahead,
// even in a cheap hour, when the energy has no use after it: what it
// would charge the island would drain. With the switch it does. (A use
// after the outage is the prices' to weigh, the island's drain counted.)
func TestNoChargeAheadWithoutTheSwitch(t *testing.T) {
	loads := []float64{70, 200, 200, 0, 0, 0}
	rdn := []float64{2, 5, 5, 5, 5, 5}
	outage := map[int]float64{1: 1, 2: 1}
	noSale := func(_ *Inputs, m *Model) { m.Cfg.EssSale = false }
	res := outageRun(t, loads, nil, rdn, 20, outage, nil, noSale)
	if p := *res.Hours[0].P; p < -.05 {
		t.Fatalf("charged %.1f kW ahead of the outage without the switch", -p)
	}
	for _, i := range []int{1, 2} {
		if h := res.Hours[i]; math.Abs(*h.Unserved-200) > .05 {
			t.Fatalf("hour %d: %+v", i, h)
		}
	}
	res = outageRun(t, loads, nil, rdn, 20, outage, nil, noSale, islandRules(0))
	if p := *res.Hours[0].P; p > -100 {
		t.Fatalf("with the switch the cheap hour charged %.1f kW, want the charge for the outage", -p)
	}
	for _, i := range []int{1, 2} {
		if h := res.Hours[i]; *h.Unserved > .05 {
			t.Fatalf("with the switch, hour %d: %+v", i, h)
		}
	}
}

// §2.1: without the switch an hour half inside an outage has the grid
// for its other half; with it the whole hour has none.
func TestPartialOutageHour(t *testing.T) {
	loads := []float64{100, 300, 100}
	rdn := []float64{5, 5, 5}
	outage := map[int]float64{1: 0.5}
	hold := map[int]Command{1: {Type: CmdFixed, Value: 500, Direction: "discharge"}}
	res := outageRun(t, loads, nil, rdn, 60, outage, hold)
	if h := res.Hours[1]; !h.OffGrid || math.Abs(*h.Import-150) > .05 || math.Abs(*h.P-150) > .05 || *h.Export != 0 {
		t.Fatalf("half an hour without the grid: %+v", h)
	}
	res = outageRun(t, loads, nil, rdn, 60, outage, hold, islandRules(0))
	if h := res.Hours[1]; *h.Import != 0 || math.Abs(*h.P-300) > .05 {
		t.Fatalf("with the switch: %+v", h)
	}
}

// An hour without the grid needs no RDN price: nothing is bought or
// sold in it, and the horizon goes on through it.
func TestOutageHourNeedsNoPrice(t *testing.T) {
	res := outageRun(t, []float64{70, 70, 70, 70}, nil, []float64{5, 5, 5, 5}, 60, map[int]float64{2: 1}, nil,
		func(in *Inputs, _ *Model) { in.Rdn[2] = nil })
	if res.KnownHours != 4 || math.Abs(*res.Hours[2].P-70) > .05 {
		t.Fatalf("known %d, hour 2 %+v", res.KnownHours, res.Hours[2])
	}
	res = outageRun(t, []float64{70, 70, 70, 70}, nil, []float64{5, 5, 5, 5}, 60, map[int]float64{2: 0.5}, nil,
		func(in *Inputs, _ *Model) { in.Rdn[2] = nil })
	if res.KnownHours != 2 {
		t.Fatalf("half an hour with the grid needs its price: known %d", res.KnownHours)
	}
}

// §4: where the plan has no load, the 7-day average stands in up to the
// end of the last outage, and says so.
func TestLoadFillReachesTheOutage(t *testing.T) {
	res := outageRun(t, []float64{70, 70, 70, 70, 70, 70}, nil, []float64{5, 5, 5, 5, 5, 5}, 60, map[int]float64{4: 1}, nil,
		islandRules(20), func(in *Inputs, m *Model) {
			m.Loads[3], m.Loads[4], m.Loads[5] = nil, nil, nil
			in.LoadFill = map[int]float64{3: 80, 4: 80}
		})
	if res.KnownHours != 5 {
		t.Fatalf("known %d, want through the outage", res.KnownHours)
	}
	h := res.Hours[3]
	if !h.LoadEstimated || *h.Load != 80 || !strings.Contains(strings.Join(h.Reasons, ";"), "оцінка") || res.Hours[2].LoadEstimated {
		t.Fatalf("estimated hour: %+v", h)
	}
	if math.Abs(*res.Hours[4].P-96) > .05 {
		t.Fatalf("outage on the estimate with the margin: %+v", res.Hours[4])
	}
}

// ems_offgrid_advice.md §10.4 п. 2 (ze 29.11: 426 kW «to export» at
// 08:00 inside the outage 08:00–10:00): no grid in an outage hour, the
// battery covers the load whatever the price of a sale.
func TestOutageHoursHaveNoGrid(t *testing.T) {
	loads := []float64{70, 70, 70, 70, 70, 70}
	rdn := []float64{5, 5, 14, 14, 5, 5}
	outage := map[int]float64{2: 1, 3: 1}
	free := outageRun(t, loads, nil, rdn, 60, nil, nil)
	if *free.Hours[2].Export < 100 {
		t.Fatalf("the scenario must sell at 14 without the outage: %+v", free.Hours[2])
	}
	res := outageRun(t, loads, nil, rdn, 60, outage, nil)
	for _, i := range []int{2, 3} {
		h := res.Hours[i]
		if !h.OffGrid || *h.Import != 0 || *h.Export != 0 || math.Abs(*h.P-70) > .05 || *h.Unserved != 0 {
			t.Fatalf("hour %d: %+v", i, h)
		}
	}
	if len(res.Issues) != 0 {
		t.Fatalf("issues %+v", res.Issues)
	}
	// A command does not act without the grid.
	res = outageRun(t, loads, nil, rdn, 60, outage, map[int]Command{2: {Type: CmdFixed, Value: 500, Direction: "discharge"}})
	if h := res.Hours[2]; math.Abs(*h.P-70) > .05 || *h.Export != 0 {
		t.Fatalf("a command in an outage hour: %+v", h)
	}
}

func TestOutageHoursLimits(t *testing.T) {
	rdn := []float64{5, 5, 5, 5, 5, 5}
	outage := map[int]float64{2: 1, 3: 1}
	// Over the island's 576 kW: the rest is not covered, and says why;
	// the plan still goes out.
	res := outageRun(t, []float64{70, 70, 700, 70, 70, 70}, nil, rdn, 60, outage, nil)
	if h := res.Hours[2]; math.Abs(*h.P-576) > .05 || math.Abs(*h.Unserved-124) > .05 || *h.Import != 0 {
		t.Fatalf("over the island: %+v", h)
	}
	if len(res.Issues) != 0 || !strings.Contains(strings.Join(res.Hours[2].Reasons, "; "), "в острові не покрито 124 кВт (межа потужності острова 576 кВт)") {
		t.Fatalf("issues %+v, hour reasons %q", res.Issues, res.Hours[2].Reasons)
	}
	if len(res.Shortfalls) != 1 {
		t.Fatalf("shortfalls %+v", res.Shortfalls)
	}
	if sf := res.Shortfalls[0]; sf.From != 2 || sf.To != 4 || math.Abs(sf.UnservedKwh-124) > .05 || sf.RunsOut != nil || len(sf.OverPower) != 1 || sf.OverPower[0] != 2 {
		t.Fatalf("over the island's power: %+v", sf)
	}
	// The sun's surplus charges the battery; past its 864 kW the rest is
	// curtailed, never exported.
	pv := []float64{0, 0, 0, 400, 0, 0}
	res = outageRun(t, []float64{70, 70, 70, 70, 70, 70}, pv, rdn, 50, outage, nil)
	if h := res.Hours[3]; math.Abs(*h.P+330) > .05 || *h.Export != 0 {
		t.Fatalf("surplus into the battery: %+v", h)
	}
	pv[3] = 1500
	res = outageRun(t, []float64{70, 70, 70, 70, 70, 70}, pv, rdn, 50, outage, nil)
	if h := res.Hours[3]; *h.Export != 0 || math.Abs(*h.P+864) > .05 || math.Abs(*h.Curtailed-566) > .05 {
		t.Fatalf("surplus over the charge power: %+v, curtailed %v", h, deref(h.Curtailed))
	}
	// At the reserve already: nothing to cover the outage with, and by
	// the prices alone nothing is bought ahead for it (§2.1).
	for _, prices := range [][]float64{{9, 9, 5, 5, 5, 5}, rdn} {
		res = outageRun(t, []float64{70, 70, 70, 70, 70, 70}, nil, prices, 20, outage, nil)
		if *res.Hours[0].P < 0 || *res.Hours[1].P < 0 {
			t.Fatalf("charged ahead of the outage at %v: %v, %v", prices, *res.Hours[0].P, *res.Hours[1].P)
		}
		if h := res.Hours[2]; math.Abs(*h.Unserved-70) > .05 || !strings.Contains(strings.Join(h.Reasons, ";"), "заряд на нижній межі 20 %") {
			t.Fatalf("an empty battery: %+v", h)
		}
	}
}

// §7: a full export ban keeps PCC export at zero even with PV surplus.
func TestGuideFullExportBan(t *testing.T) {
	cfg := defaultCfg()
	cfg.BlockExport = true
	res := scenario{loads: []float64{100, 100, 100}, pv: []float64{600, 600, 600}, rdn: []float64{10, 10, 10}, startPct: 85, cfg: cfg}.run(t)
	for i, h := range res.Hours {
		if *h.Export > 0.05 {
			t.Fatalf("hour %d exports %v with a full ban", i, *h.Export)
		}
	}
	if *res.Hours[2].Curtailed <= 0 {
		t.Fatal("a full battery must curtail PV under the ban")
	}
}

func TestGuideEssSaleOffLimitsFixedDischarge(t *testing.T) {
	cfg := defaultCfg()
	cfg.EssSale = false
	res := scenario{loads: []float64{200}, startPct: 90, cfg: cfg,
		commands: map[int]Command{0: {Type: CmdFixed, Value: 300, Direction: "discharge"}}}.run(t)
	approx(t, "discharge", res.Hours[0].P, 200)
	if len(res.Issues) != 1 || !strings.Contains(res.Issues[0].Text, "продаж енергії УЗЕ вимкнено") {
		t.Fatalf("issues = %+v, want the ESS-sale reason", res.Issues)
	}
}

func TestGuideGridChargeOffNeedsPV(t *testing.T) {
	cfg := defaultCfg()
	cfg.GridCharge = false
	res := scenario{loads: []float64{100}, startPct: 30, cfg: cfg,
		commands: map[int]Command{0: {Type: CmdFixed, Value: 300, Direction: "charge"}}}.run(t)
	approx(t, "charge", res.Hours[0].P, 0)
	if len(res.Issues) != 1 || !strings.Contains(res.Issues[0].Text, "заряд із мережі вимкнено") {
		t.Fatalf("issues = %+v, want the grid-charge reason", res.Issues)
	}
}

// §9: an earlier manual goal is not traded away for a later, pricier
// export — the earlier cover runs in full, the later export falls short.
func TestGuideEarlierCommandWins(t *testing.T) {
	cfg := defaultCfg()
	// 700 kWh above the 20 % reserve: the cover needs 600 kWh AC
	// (≈ 628 DC), the exports another 800 — enough for the cover only.
	start := 20 + 700.0/1720*100
	res := scenario{loads: []float64{300, 300, 0, 0}, rdn: []float64{5, 5, 15, 15}, startPct: start, cfg: cfg,
		commands: map[int]Command{
			0: {Type: CmdCover, Value: 300, ID: "cover"}, 1: {Type: CmdCover, Value: 300, ID: "cover"},
			2: {Type: CmdExport, Value: 400, ID: "export"}, 3: {Type: CmdExport, Value: 400, ID: "export"},
		}}.run(t)
	for i := 0; i < 2; i++ {
		if *res.Hours[i].P < 299.95 {
			t.Fatalf("hour %d cover = %v, want 300 (earlier goal first)", i, *res.Hours[i].P)
		}
	}
	short := false
	for _, is := range res.Issues {
		if is.Hour >= 2 && strings.Contains(is.Text, "експорт PCC") {
			short = true
		}
		if is.Hour < 2 {
			t.Fatalf("earlier hour %d has an issue: %s", is.Hour, is.Text)
		}
	}
	if !short {
		t.Fatalf("later export should fall short, issues %+v", res.Issues)
	}
}

func TestKnownHoursStopsAtLoadGapAndMissingPrice(t *testing.T) {
	site := zeSite()
	m := Model{Loads: []*float64{kw(100), kw(100), nil, kw(100)}, Commands: make([]*Command, 4), Cfg: defaultCfg()}
	in := Inputs{Site: site, StartKwh: 800, PV: make([]float64, 4), Rdn: []*float64{kw(5), kw(5), kw(5), kw(5)}}
	if got := KnownHours(in, m); got != 2 {
		t.Fatalf("known = %d, want 2 (gap at hour 2)", got)
	}
	m.Loads[2] = kw(100)
	in.Rdn[3] = nil
	if got := KnownHours(in, m); got != 3 {
		t.Fatalf("known = %d, want 3 (no RDN price at hour 3)", got)
	}
	res, err := Simulate(in, m)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Hours[3].Unknown || res.Hours[3].Before == nil || res.Hours[2].Unknown {
		t.Fatalf("hours = %+v, want hour 3 unknown with the SOC hand-off", res.Hours)
	}
}

func TestSplitFlow(t *testing.T) {
	parts := SplitFlow(-300, 500, 300, 0)
	if len(parts) != 2 || parts[0].Key != "solar" || parts[0].Power != -200 || parts[1].Key != "grid" || parts[1].Power != -100 {
		t.Fatalf("charge split = %+v", parts)
	}
	parts = SplitFlow(500, 0, 200, 0)
	if len(parts) != 2 || parts[0] != (FlowPart{"load", 200}) || parts[1] != (FlowPart{"export", 300}) {
		t.Fatalf("discharge split = %+v", parts)
	}
	if parts := SplitFlow(0, 100, 100, 0); len(parts) != 0 {
		t.Fatalf("idle split = %+v", parts)
	}
	// §2.3 п. 4: in an island hour the margin is no export.
	parts = SplitFlow(360, 0, 300, 60)
	if len(parts) != 2 || parts[0] != (FlowPart{"load", 300}) || parts[1] != (FlowPart{"margin", 60}) {
		t.Fatalf("island split = %+v", parts)
	}
}

func TestFmtMatchesUkLocale(t *testing.T) {
	for in, want := range map[float64]string{1700: "1\u00a0700", 864.25: "864,3", 12.04: "12", 0.05: "0,1", 1234567.89: "1\u00a0234\u00a0567,9", -3.5: "-3,5", 0: "0"} {
		if got := Fmt(in); got != want {
			t.Errorf("Fmt(%v) = %q, want %q", in, got, want)
		}
	}
}

func TestValidate(t *testing.T) {
	site := zeSite()
	cfg := defaultCfg()
	ceiling := 850.0
	if msg := ValidateConstraints(site, cfg, &ceiling); msg != "" {
		t.Fatalf("default constraints: %s", msg)
	}
	bad := cfg
	bad.ExportCapKw = kw(900)
	if msg := ValidateConstraints(site, bad, &ceiling); !strings.Contains(msg, "850") {
		t.Fatalf("over-ceiling export cap: %q", msg)
	}
	noRegime := cfg
	noRegime.ExportCapKw = nil
	if msg := ValidateConstraints(site, noRegime, nil); !strings.Contains(msg, "ліміт експорту") {
		t.Fatalf("ESS sale without an export cap: %q", msg)
	}
	noRegime.EssSale = false
	if msg := ValidateConstraints(site, noRegime, nil); msg != "" {
		t.Fatalf("no regime, no sale: %q", msg)
	}
	if msg := ValidateCommand(site, cfg, Command{Type: CmdCover, Value: 900}); !strings.Contains(msg, "864") {
		t.Fatalf("cover above passport: %q", msg)
	}
	if msg := ValidateCommand(site, cfg, Command{Type: CmdTarget, Value: 15}); !strings.Contains(msg, "резервом") {
		t.Fatalf("target below reserve: %q", msg)
	}
	if msg := ValidateCommand(site, noRegime, Command{Type: CmdExport, Value: 100}); msg == "" {
		t.Fatal("export without an export cap must be rejected")
	}
	if msg := ValidateCommand(site, cfg, Command{Type: CmdFixed, Value: 100}); !strings.Contains(msg, "напрямок") {
		t.Fatalf("fixed without direction: %q", msg)
	}
}

// ems_planner_offgrid.md §2.6, «Як перевірити»: at XX:45, 84 %, the
// plan wants 90 % by the hour's end, the limits allow 300 kW: 300 kW for
// the quarter left and about 88 % at its end, the rest in the next hour.
// The same at XX:00: about 108 kW (103 kWh in, the losses on top) and 90 %.
func TestCurrentHourFromTheTimeLeft(t *testing.T) {
	run := func(share float64) Result {
		site := zeSite()
		n := 6
		m := Model{Loads: make([]*float64, n), Commands: make([]*Command, n),
			Cfg: Constraints{ReservePct: 20, GridCharge: true, EssSale: false, ImportCapKw: 300}}
		in := Inputs{Site: site, StartKwh: site.CapacityKwh * 0.84, PV: make([]float64, n), Rdn: make([]*float64, n), FirstHourShare: share}
		for i := 0; i < n; i++ {
			load, price := 0.0, 12.0
			switch i {
			case 0:
				price = 2
			case 1:
				price = 2.2
			default:
				load = 450 // more than the battery holds: every cheap kWh pays
			}
			m.Loads[i], in.Rdn[i] = kw(load), kw(price)
		}
		res, err := Simulate(in, m)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	eta := zeSite().Eta()
	q := run(0.25)
	approx(t, "P at XX:45", q.Hours[0].P, -300)
	approx(t, "SOC at the hour's end", q.Hours[0].Soc, 84+300*0.25*eta/1720*100)
	if q.Hours[0].Hours != 0.25 {
		t.Fatalf("hours %v", q.Hours[0].Hours)
	}
	approx(t, "SOC after the next hour", q.Hours[1].Soc, 90)

	h := run(1)
	approx(t, "P at XX:00", h.Hours[0].P, -0.06*1720/eta)
	approx(t, "SOC at XX:00's end", h.Hours[0].Soc, 90)
	if h.Hours[0].Hours != 0 {
		t.Fatalf("a whole hour reads as %v", h.Hours[0].Hours)
	}
}

// ems_planner_offgrid.md §2.4, «Як перевірити»: 88 %, the maximum 90 %,
// charge 400 kW for an hour — a warning with the stop, about 5 min in, and
// 90 % at the end; the same charge at 90 % — a blocker. A discharge to the
// reserve the same way.
func TestFixedCommandToTheChargeLimit(t *testing.T) {
	eta := zeSite().Eta()
	charge := func(startPct float64) Result {
		return scenario{loads: []float64{0, 0, 0}, startPct: startPct, cfg: defaultCfg(),
			commands: map[int]Command{0: {Type: CmdFixed, Value: 400, Direction: "charge"}}}.run(t)
	}
	r := charge(88)
	if len(r.Issues) != 1 || r.Issues[0].Blocking || r.Issues[0].Until == nil || *r.Issues[0].LimitPct != 90 {
		t.Fatalf("issues %+v", r.Issues)
	}
	approx(t, "stop", r.Issues[0].Until, 0.02*1720/eta/400)
	approx(t, "SOC at the end", r.Hours[0].Soc, 90)
	approx(t, "the hour's mean", r.Hours[0].P, -0.02*1720/eta)

	r = charge(90)
	if len(r.Issues) != 1 || !r.Issues[0].Blocking || !strings.Contains(r.Issues[0].Text, "не може початись: заряд уже на максимумі 90 %") {
		t.Fatalf("at 90 %%: %+v", r.Issues)
	}

	d := scenario{loads: []float64{300, 300}, startPct: 22, cfg: defaultCfg(),
		commands: map[int]Command{0: {Type: CmdFixed, Value: 300, Direction: "discharge"}}}.run(t)
	if len(d.Issues) != 1 || d.Issues[0].Blocking || *d.Issues[0].LimitPct != 20 {
		t.Fatalf("discharge: %+v", d.Issues)
	}
	approx(t, "discharge stop", d.Issues[0].Until, 0.02*1720*eta/300)

	// Over the battery's power it blocks, as before.
	over := scenario{loads: []float64{0}, startPct: 88, cfg: defaultCfg(),
		commands: map[int]Command{0: {Type: CmdFixed, Value: 900, Direction: "charge"}}}.run(t)
	if len(over.Issues) == 0 || !over.Issues[0].Blocking {
		t.Fatalf("over the power: %+v", over.Issues)
	}
}

// ems_planner_offgrid.md §2.8 п. 4: a goal the charge or the energy does
// not reach is a warning — the command starts and runs as far as it can;
// only a limit of the battery, the import or the export blocks.
func TestShortfallWarnsLimitBlocks(t *testing.T) {
	soft := func(what string, r Result, part string) {
		t.Helper()
		if len(r.Issues) != 1 || r.Issues[0].Blocking || !strings.Contains(r.Issues[0].Text, part) {
			t.Fatalf("%s: %+v", what, r.Issues)
		}
	}
	soft("target", scenario{loads: []float64{100}, startPct: 20, cfg: defaultCfg(),
		commands: map[int]Command{0: {Type: CmdTarget, Value: 90}}}.run(t), "недосяжна")
	soft("cap at the reserve", scenario{loads: []float64{400}, startPct: 21, cfg: defaultCfg(),
		commands: map[int]Command{0: {Type: CmdCap, Value: 150}}}.run(t), "перевищує задані")

	cfg := defaultCfg()
	cfg.ImportCapKw = 100
	r := scenario{loads: []float64{400}, startPct: 20, cfg: cfg}.run(t)
	if len(r.Issues) != 1 || !r.Issues[0].Blocking || !strings.Contains(r.Issues[0].Text, "перевищує ліміт") {
		t.Fatalf("import over the limit: %+v", r.Issues)
	}
}

// ems_manual_control_mvp.md §2.4, «Як перевірити»: 80 % → 90 % over two
// hours at up to 864 kW. asap: the goal in about 12 minutes, then 0;
// spread: 90 % at the end of the second hour.
func TestTargetChargePace(t *testing.T) {
	eta := zeSite().Eta()
	run := func(pace string) Result {
		c := Command{Type: CmdTarget, Value: 90, ID: "t", Pace: pace}
		return scenario{loads: []float64{0, 0, 0}, startPct: 80, cfg: defaultCfg(),
			commands: map[int]Command{0: c, 1: c}}.run(t)
	}
	a := run(PaceASAP)
	approx(t, "asap: 90 % within the first hour", a.Hours[0].Soc, 90)
	approx(t, "asap: the second hour holds", a.Hours[1].P, 0)
	approx(t, "asap: the goal at", a.Hours[0].TargetAt, 0.1*1720/eta/864)
	if a.Hours[1].TargetAt != nil {
		t.Fatalf("the goal twice: %v", *a.Hours[1].TargetAt)
	}
	if len(a.Issues) != 0 {
		t.Fatalf("asap issues %+v", a.Issues)
	}

	s := run(PaceSpread)
	approx(t, "spread: 90 % at the block's end", s.Hours[1].Soc, 90)
	if s.Hours[0].TargetAt != nil || s.Hours[1].TargetAt != nil {
		t.Fatal("spread has no goal time")
	}
}

// ems_planner_offgrid.md §2.9 п. 6: no sale from the battery in an hour
// priced under the horizon's cheapest charge with the round trip's
// losses. A guard: in the cases tried the LP does not sell there anyway.
// A manual command still sells.
func TestNoSaleUnderTheCheapestCharge(t *testing.T) {
	site := zeSite()
	in := Inputs{Site: site, Rdn: []*float64{f64(4.82), f64(6), f64(9)}, PV: make([]float64, 3)}
	buy, _ := site.Prices(4.82)
	eta := site.Eta()
	approx(t, "sale floor", f64(saleFloorPrice(in, 3, eta)), buy/(eta*eta))
	if _, sell := site.Prices(4.82); sell >= saleFloorPrice(in, 3, eta) {
		t.Fatalf("the cheapest hour's sale %.2f is not under the floor", sell)
	}
	approx(t, "no priced hour", f64(saleFloorPrice(Inputs{Site: site, Rdn: []*float64{nil}, PV: []float64{0}}, 1, eta)), 0)

	res := scenario{loads: []float64{0, 0, 0}, rdn: []float64{2, 2, 9}, startPct: 90, cfg: defaultCfg(),
		commands: map[int]Command{0: {Type: CmdExport, Value: 300}}}.run(t)
	if *res.Hours[0].Export < 299.9 {
		t.Fatalf("the operator's export at the cheapest hour: %+v", res.Hours[0])
	}
}
