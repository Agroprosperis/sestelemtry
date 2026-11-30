package api

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/nesh/sestelemetry/internal/dispatch"
	"github.com/nesh/sestelemetry/internal/offgrid"
)

// ems_planner_offgrid.md §4: the 7-day average stands in for the hours
// without the plan's load up to the end of the last outage, so the plan
// sees every outage it is to charge for; the reserve shown takes it too.
func TestOffgridFill(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Kyiv")
	start := time.Date(2026, 11, 27, 8, 0, 0, 0, time.UTC) // 10:00 in Kyiv
	env := &dispatchEnv{siteID: "ze", start: start, loc: loc}
	d := &offgridData{
		params:  offgrid.Params{CapacityKwh: 1720, FloorPct: 20, MaxPct: 90, ErrorMarginPct: 20},
		outages: []offgrid.Outage{{Start: start.Add(3 * time.Hour), End: start.Add(4*time.Hour + 30*time.Minute)}},
		avg:     map[int]float64{10: 90, 11: 90, 12: 90, 13: 100, 14: 100, 15: 100},
	}
	m := dispatch.Model{Loads: make([]*float64, dispatchFutureHours)}
	plan := 300.0
	m.Loads[1] = &plan
	fill := d.fill(env, m)
	if len(fill) != 4 || fill[0] != 90 || fill[2] != 90 || fill[3] != 100 || fill[4] != 100 {
		t.Fatalf("fill %v, want 0 and 2–4 from the average", fill)
	}
	r := d.reserves(env, dispatch.Model{Loads: make([]*float64, dispatchFutureHours)})[0]
	if r.Source != offgrid.SourceAvg7d || r.NeedKwh == nil || *r.NeedKwh != 180 {
		t.Fatalf("reserve from the average: %+v", r)
	}
}

// §2.1: with the site's switch on, the desk's run plans the outage by
// the island rules — the load there with the margin, the hours without
// the plan's load from the average; with it off, by the prices.
func TestSimulateEnvIslandRules(t *testing.T) {
	env := dispatchTestEnv(t)
	env.inputs.OutageHours = map[int]float64{2: 1, 3: 1}
	env.inputs.IslandMaxKw = 576
	m := dispatch.Model{Loads: make([]*float64, dispatchFutureHours), Commands: make([]*dispatch.Command, dispatchFutureHours), Cfg: env.defaults}
	for i := 0; i < 3; i++ {
		m.Loads[i] = kwp(100)
	}
	res, err := simulateEnv(env, m)
	if err != nil {
		t.Fatal(err)
	}
	if res.KnownHours != 3 || *res.Hours[2].P != 100 {
		t.Fatalf("by the prices: known %d, hour 2 %+v", res.KnownHours, res.Hours[2])
	}
	env.offgrid = &offgridData{
		settings: offgridSettings{Apply: true, FloorPct: 20, ErrorMarginPct: 20},
		outages:  []offgrid.Outage{{Start: env.start.Add(2 * time.Hour), End: env.start.Add(4 * time.Hour)}},
		avg:      map[int]float64{0: 80, 1: 80, 2: 80, 3: 80, 4: 80, 5: 80, 6: 80, 7: 80, 8: 80, 9: 80, 10: 80, 11: 80, 12: 80, 13: 80, 14: 80, 15: 80, 16: 80, 17: 80, 18: 80, 19: 80, 20: 80, 21: 80, 22: 80, 23: 80},
	}
	res, err = simulateEnv(env, m)
	if err != nil {
		t.Fatal(err)
	}
	if res.KnownHours != 4 || math.Abs(*res.Hours[2].P-120) > .05 || math.Abs(*res.Hours[3].P-96) > .05 || !res.Hours[3].LoadEstimated {
		t.Fatalf("island rules: known %d, hours %+v %+v", res.KnownHours, res.Hours[2], res.Hours[3])
	}
}

// §10.4: the block says what the chart shows — the plan's own charge at
// each outage's start and end, and the load the plan leaves uncovered.
func TestPlanSocs(t *testing.T) {
	start := time.Date(2026, 11, 30, 4, 0, 0, 0, time.UTC)
	env := &dispatchEnv{start: start}
	hours := make([]dispatch.HourResult, 6)
	for i := range hours {
		before, soc := 80-float64(i)*10, 70-float64(i)*10
		hours[i] = dispatch.HourResult{Before: &before, Soc: &soc}
	}
	u := 30.0
	hours[3].Unserved = &u
	rs := []offgrid.Reserve{
		{Start: start.Add(2 * time.Hour), End: start.Add(4 * time.Hour)},
		{Start: start.Add(-time.Hour), End: start.Add(time.Hour)},          // under way
		{Start: start.Add(10 * time.Hour), End: start.Add(12 * time.Hour)}, // past the plan
	}
	planSocs(rs, env, dispatch.Result{Hours: hours})
	r := rs[0]
	if r.PlanSocStartPct == nil || *r.PlanSocStartPct != 60 || r.PlanSocEndPct == nil || *r.PlanSocEndPct != 40 ||
		r.PlanUnservedKwh == nil || *r.PlanUnservedKwh != 30 {
		t.Fatalf("08:00–10:00: %+v", r)
	}
	if rs[1].PlanSocStartPct != nil || rs[1].PlanSocEndPct == nil || *rs[1].PlanSocEndPct != 70 {
		t.Fatalf("under way: start %v, end %v", rs[1].PlanSocStartPct, rs[1].PlanSocEndPct)
	}
	if rs[2].PlanSocStartPct != nil || rs[2].PlanSocEndPct != nil {
		t.Fatalf("past the plan: %+v", rs[2])
	}
}

// ems_offgrid_advice.md §10.5 п. 2–3: two outages in a day — advice for
// each, not only the next; the evening one, short of charge, says until
// when with the margin and without.
func TestAdviceForEveryOutage(t *testing.T) {
	env := dispatchTestEnv(t) // 21:00 in Kyiv
	env.now = env.start
	env.inputs.StartKwh = 1720 * 0.9
	env.rdn = map[time.Time]float64{}
	for i := 0; i < 24; i++ {
		env.rdn[env.start.Add(time.Duration(i)*time.Hour)] = 5
	}
	a := offgrid.Outage{Start: env.start.Add(time.Hour), End: env.start.Add(3 * time.Hour), Kind: offgrid.KindSchedule}
	b := offgrid.Outage{Start: env.start.Add(5 * time.Hour), End: env.start.Add(9 * time.Hour), Kind: offgrid.KindSchedule}
	env.outages = []offgrid.Outage{a, b}
	env.inputs.OutageHours = offgrid.OutageShares(env.outages, env.start, dispatchFutureHours)
	env.inputs.IslandMaxKw = 576
	settings := offgridSettings{Apply: true, FloorPct: 20, MaxPct: 90, ErrorMarginPct: 20, IslandPowerMaxKw: 576, GeneratorRatedKw: 734,
		GeneratorMinKw: 220, GeneratorTargetKw: 480, GeneratorSwitchSocPct: 30}
	env.offgrid = &offgridData{settings: settings, outages: env.outages,
		params: offgrid.Params{CapacityKwh: 1720, FloorPct: 20, MaxPct: 90, ErrorMarginPct: 20}}
	m := dispatch.Model{Loads: make([]*float64, dispatchFutureHours), Commands: make([]*dispatch.Command, dispatchFutureHours), Cfg: env.defaults}
	for i := range m.Loads {
		m.Loads[i] = kwp(300)
	}
	m.Cfg.GridCharge = false // nothing refills the battery between them
	res, err := simulateEnv(env, m)
	if err != nil {
		t.Fatal(err)
	}
	plan := (&Handlers{}).offgridPlanOf(context.Background(), env, env.offgrid, m, res, offgridLive{})
	if len(plan.Outages) != 2 || plan.Outage == nil || !plan.Outage.Start.Equal(a.Start) {
		t.Fatalf("outages %+v", plan.Outages)
	}
	first, second := plan.Outages[0], plan.Outages[1]
	if first.LastsUntil != nil || len(first.Advice.Variants) != 3 {
		t.Fatalf("the first lasts: %+v", first)
	}
	if second.LastsUntil == nil || second.PlainUntil == nil || !second.PlainUntil.After(*second.LastsUntil) ||
		second.StartGeneratorBy == nil || !second.StartGeneratorBy.Equal(second.LastsUntil.Add(-14*time.Minute)) {
		t.Fatalf("the evening one: %+v", second)
	}
	if variant := second.Advice.Variants[0]; variant.Feasible || first.EndSocPct <= 20 {
		t.Fatalf("variant A %+v, the first's end %v", variant, first.EndSocPct)
	}
}

// §7: after the grid comes back, can it fill the battery to the next
// outage's target in time?
func TestGridInTime(t *testing.T) {
	start := time.Date(2026, 11, 27, 8, 0, 0, 0, time.UTC)
	env := &dispatchEnv{start: start, site: dispatch.Site{CapacityKwh: 1720, ChargeKw: 864}}
	next := []offgrid.Reserve{{Start: start.Add(6 * time.Hour), TargetPct: 90}}
	if !gridInTime(env, next, start.Add(4*time.Hour), 30) {
		t.Fatal("two hours at 864 kW fill 60 % of 1 720 kWh")
	}
	if gridInTime(env, next, start.Add(5*time.Hour), 30) {
		t.Fatal("one hour does not")
	}
	if !gridInTime(env, nil, start, 30) {
		t.Fatal("no next outage: no hurry")
	}
}

func TestOffgridSettingsValidate(t *testing.T) {
	if err := (&EdgeSiteSettings{}).validate(); err != nil {
		t.Fatalf("defaults: %v", err)
	}
	for name, s := range map[string]EdgeSiteSettings{
		"floor above the max":     {IslandSocFloorPct: 95},
		"min above the target":    {GeneratorMinKw: 500},
		"target above the rating": {GeneratorTargetKw: 800},
		"percent out of range":    {OutageErrorMarginPct: 120},
		"negative stop threshold": {ExtraStopThresholdUah: -1},
	} {
		if err := s.validate(); err == nil {
			t.Errorf("%s passed", name)
		}
	}
	o := (&EdgeSiteSettings{OutageReserveApply: true, GeneratorTargetKw: 500}).offgrid()
	if !o.Apply || o.GeneratorTargetKw != 500 || o.GeneratorMinKw != 220 || o.MaxPct != 90 {
		t.Fatalf("offgrid settings %+v", o)
	}
}
