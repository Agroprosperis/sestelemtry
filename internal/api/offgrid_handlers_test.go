package api

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/nesh/sestelemetry/internal/dispatch"
	"github.com/nesh/sestelemetry/internal/offgrid"
	"github.com/nesh/sestelemetry/internal/storage"
)

// ems_planner_offgrid.md §4: the 7-day average stands in for the hours
// without the plan's load up to the end of the last outage, so the plan
// sees every outage it is to charge for; the reserve shown takes it too.
func TestOffgridFill(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Kyiv")
	start := time.Date(2026, 11, 27, 8, 0, 0, 0, time.UTC) // 10:00 in Kyiv
	env := &dispatchEnv{siteID: "ze", start: start, loc: loc}
	d := &offgridData{
		settings: offgridSettings{Apply: true},
		params:   offgrid.Params{CapacityKwh: 1720, FloorPct: 20, MaxPct: 90, ErrorMarginPct: 20},
		outages:  []offgrid.Outage{{Start: start.Add(3 * time.Hour), End: start.Add(4*time.Hour + 30*time.Minute)}},
		avg:      map[int]float64{10: 90, 11: 90, 12: 90, 13: 100, 14: 100, 15: 100},
	}
	env.offgrid = d
	m := dispatch.Model{Loads: make([]*float64, dispatchFutureHours)}
	plan := 300.0
	m.Loads[1] = &plan
	fill := env.fill(m)
	if len(fill) != 4 || fill[0] != 90 || fill[2] != 90 || fill[3] != 100 || fill[4] != 100 {
		t.Fatalf("fill %v, want 0 and 2–4 from the average", fill)
	}
	// ems_plan_block_client.md §6: planner.load_estimate — every hour the
	// average has, past the last outage too.
	env.loadEstimateAll = true
	if fill := env.fill(m); len(fill) != 5 || fill[5] != 100 {
		t.Fatalf("on the whole horizon %v", fill)
	}
	env.loadEstimateAll = false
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
	// ems_planner_offgrid.md §2.8 п. 1: the estimate is one warning for
	// its hours, no blocker of any.
	clock := func(i int) string { return env.start.Add(time.Duration(i) * time.Hour).In(env.loc).Format("15:04") }
	var est []dispatch.Issue
	for _, x := range res.Issues {
		if x.Blocking {
			t.Fatalf("blocker %+v", x)
		}
		if strings.Contains(x.Text, "оцінка") {
			est = append(est, x)
		}
	}
	if len(est) != 1 || est[0].Kind != dispatch.IssueLoadEstimate || est[0].Hour != 3 ||
		est[0].Text != "завтра "+clock(3)+"–"+clock(4)+": "+dispatch.LoadEstimateNote {
		t.Fatalf("estimate warning %+v", est)
	}
	// ems_plan_block_client.md §15.5: the day once; a whole day is no
	// «23:00–23:00».
	if got := spanLabel(env, 2, 4); got != clock(2)+" – завтра "+clock(4) {
		t.Fatalf("across midnight: %q", got)
	}
	if got := spanLabel(env, 0, 24); got != clock(0)+" – завтра "+clock(24) {
		t.Fatalf("a whole day: %q", got)
	}
	if got := spanLabel(env, 26, 28); got != "завтра "+clock(26)+" – післязавтра "+clock(28) {
		t.Fatalf("two days on: %q", got)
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
	plan := (&Handlers{}).offgridPlanOf(context.Background(), env, env.offgrid, m, res, offgridLive{}, nil)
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

// ems_offgrid_block_ui.md §13 п.41, §14.9 п.31, ze 06.12 16:42: an island
// off the schedule since long before a scheduled outage is no part of it.
// Starting within the island's 2 hours, the advice runs to its end and it
// has no row; starting later, it is its own row counted from the charge
// now; an island that began within 30 minutes of its start is that outage.
func TestIslandOffTheSchedule(t *testing.T) {
	env := dispatchTestEnv(t) // 21:00 in Kyiv
	env.now = env.start
	env.inputs.StartKwh = 1720 * 0.8
	env.rdn = map[time.Time]float64{}
	for i := 0; i < 24; i++ {
		env.rdn[env.start.Add(time.Duration(i)*time.Hour)] = 5
	}
	settings := offgridSettings{Apply: true, FloorPct: 20, MaxPct: 90, ErrorMarginPct: 20, IslandPowerMaxKw: 576, GeneratorRatedKw: 734,
		GeneratorMinKw: 220, GeneratorTargetKw: 480, GeneratorSwitchSocPct: 30}
	m := dispatch.Model{Loads: make([]*float64, dispatchFutureHours), Commands: make([]*dispatch.Command, dispatchFutureHours), Cfg: env.defaults}
	for i := range m.Loads {
		m.Loads[i] = kwp(40)
	}
	soc := 80.0
	gridIn := false
	plan := func(in time.Duration, since time.Duration) offgridPlan {
		o := offgrid.Outage{Start: env.start.Add(in), End: env.start.Add(in + 2*time.Hour), Kind: offgrid.KindSchedule}
		env.outages = []offgrid.Outage{o}
		env.inputs.OutageHours = offgrid.OutageShares(env.outages, env.start, dispatchFutureHours)
		env.offgrid = &offgridData{settings: settings, outages: env.outages, params: offgrid.Params{CapacityKwh: 1720, FloorPct: 20, MaxPct: 90, ErrorMarginPct: 20}}
		res, err := simulateEnv(env, m)
		if err != nil {
			t.Fatal(err)
		}
		live := offgridLive{Online: true, Mode: "island", SocPct: &soc, ModeSince: env.now.Add(-since), GridOnInput: gridIn}
		return (&Handlers{}).offgridPlanOf(context.Background(), env, env.offgrid, m, res, live, nil)
	}
	// 2½ h ahead today, the island 4 h old: its own row, from the charge now.
	p := plan(150*time.Minute, 4*time.Hour)
	if o := p.Outage; o == nil || o.Final || o.Merged || !o.FromNow || o.SocPct != 80 || o.StartSocPct == nil || o.PlanGridFrom != nil || o.IfBack {
		t.Fatalf("2½ h ahead: %+v", p.Outage)
	}
	// §14.13: the grid's voltage on an incomer — the same row by the plan,
	// on condition of going back by the next hour.
	gridIn = true
	p = plan(150*time.Minute, 4*time.Hour)
	if o := p.Outage; o == nil || o.FromNow || !o.IfBack || o.PlanGridFrom == nil || !o.PlanGridFrom.Equal(env.start.Add(time.Hour)) ||
		o.Reserve.PlanSocStartPct == nil || o.SocPct != *o.Reserve.PlanSocStartPct || o.StayUntil != nil {
		t.Fatalf("grid on an incomer: %+v", p.Outage)
	}
	soc = 24
	if o := plan(150*time.Minute, 4*time.Hour).Outage; o == nil || !o.IfBack || o.StayUntil == nil || !o.StayUntil.Before(o.Start) {
		t.Fatalf("grid on an incomer, little charge: %+v", o)
	}
	soc, gridIn = 80, false
	// §13.1 п.18–20: 3 h ahead is tomorrow — by the plan, which waits for
	// the grid from the next hour.
	p = plan(3*time.Hour, 4*time.Hour)
	if o := p.Outage; o == nil || o.FromNow || o.PlanGridFrom == nil || !o.PlanGridFrom.Equal(env.start.Add(time.Hour)) {
		t.Fatalf("tomorrow: %+v", p.Outage)
	}
	// 1 h ahead: inside the 2 hours — the advice to its end, no row.
	p = plan(time.Hour, 4*time.Hour)
	if o := p.Outage; o == nil || !o.Final || !o.Merged || o.FromNow {
		t.Fatalf("1 h ahead: %+v", p.Outage)
	}
	// The island began 20 minutes before the schedule's start: that outage.
	p = plan(20*time.Minute, 0)
	if o := p.Outage; o == nil || !o.Final || o.Merged || o.FromNow {
		t.Fatalf("came early: %+v", p.Outage)
	}
	// §14.10 п.58: a generator started 20 minutes before the schedule's
	// start after 4 hours without the grid is no outage on the schedule.
	{
		o := offgrid.Outage{Start: env.start.Add(20 * time.Minute), End: env.start.Add(140 * time.Minute), Kind: offgrid.KindSchedule}
		env.outages = []offgrid.Outage{o}
		env.inputs.OutageHours = offgrid.OutageShares(env.outages, env.start, dispatchFutureHours)
		env.offgrid = &offgridData{settings: settings, outages: env.outages, params: offgrid.Params{CapacityKwh: 1720, FloorPct: 20, MaxPct: 90, ErrorMarginPct: 20}}
		res, err := simulateEnv(env, m)
		if err != nil {
			t.Fatal(err)
		}
		live := offgridLive{Online: true, Mode: "generator", SocPct: &soc, ModeSince: env.now, OffSince: env.now.Add(-4 * time.Hour)}
		if o := (&Handlers{}).offgridPlanOf(context.Background(), env, env.offgrid, m, res, live, nil).Outage; o == nil || !o.Merged {
			t.Fatalf("generator after the island: %+v", o)
		}
	}
	// §14.10 п.63: the plan's permission below 20 % is no island's off the
	// schedule; the one that came early takes it.
	env.deepFloorPct, env.deepReady = 10, true
	m.Deep = []dispatch.DeepWindow{{Start: env.start.Add(time.Hour), End: env.start.Add(3 * time.Hour)}}
	if o := plan(time.Hour, 4*time.Hour).Outage; o == nil || !o.Merged || o.Deep || o.DeepAvailable {
		t.Fatalf("merged, with the plan's permission: %+v", o)
	}
	m.Deep = []dispatch.DeepWindow{{Start: env.start.Add(20 * time.Minute), End: env.start.Add(140 * time.Minute)}}
	if o := plan(20*time.Minute, 0).Outage; o == nil || !o.Deep {
		t.Fatalf("came early, with the plan's permission: %+v", o)
	}
}

// §10.5 п. 6: the evening outage short at 20 % says whether 10 % sees it
// through; allowed, the plan and the advice go down to 10 % there, and
// the plan carries the permission to the IoT2050.
func TestDeepDischargeForOneOutage(t *testing.T) {
	env := dispatchTestEnv(t) // 21:00 in Kyiv
	env.now = env.start
	env.inputs.StartKwh = 1720 * 0.9
	env.rdn = map[time.Time]float64{}
	for i := 0; i < 24; i++ {
		env.rdn[env.start.Add(time.Duration(i)*time.Hour)] = 5
	}
	o := offgrid.Outage{Start: env.start.Add(time.Hour), End: env.start.Add(5 * time.Hour), Kind: offgrid.KindSchedule}
	env.outages = []offgrid.Outage{o}
	env.inputs.OutageHours = offgrid.OutageShares(env.outages, env.start, dispatchFutureHours)
	env.inputs.IslandMaxKw = 576
	env.deepFloorPct, env.deepReady = 10, true
	env.site.SocMinPct = passportSocMinPct // the desk's window is the passport's 10–90 %
	env.inputs.Site = env.site
	settings := offgridSettings{Apply: true, FloorPct: 20, MaxPct: 90, ErrorMarginPct: 20, IslandPowerMaxKw: 576, GeneratorRatedKw: 734,
		GeneratorMinKw: 220, GeneratorTargetKw: 480, GeneratorSwitchSocPct: 30, FloorAllowedPct: 10}
	env.offgrid = &offgridData{settings: settings, outages: env.outages,
		params: offgrid.Params{CapacityKwh: 1720, FloorPct: 20, MaxPct: 90, ErrorMarginPct: 20}}
	m := dispatch.Model{Loads: make([]*float64, dispatchFutureHours), Commands: make([]*dispatch.Command, dispatchFutureHours), Cfg: env.defaults}
	for i := range m.Loads {
		m.Loads[i] = kwp(250)
	}
	run := func(m dispatch.Model) (dispatch.Result, offgridAdviceOutage) {
		res, err := simulateEnv(env, m)
		if err != nil {
			t.Fatal(err)
		}
		plan := (&Handlers{}).offgridPlanOf(context.Background(), env, env.offgrid, m, res, offgridLive{}, nil)
		return res, plan.Outages[0]
	}
	// 4 h × 300 kW from 90 %: short at 20 %, enough at 10 %.
	_, plain := run(m)
	if plain.Deep || plain.LastsUntil == nil || !plain.DeepLasts || plain.DeepFloorPct != 10 {
		t.Fatalf("not allowed: %+v", plain)
	}
	m.Deep = []dispatch.DeepWindow{{Start: o.Start, End: o.End}}
	res, deep := run(m)
	if !deep.Deep || deep.LastsUntil != nil || deep.EndSocPct >= 20 || deep.EndSocPct < 10 {
		t.Fatalf("allowed: %+v", deep)
	}
	if soc := *res.Hours[4].Soc; soc >= 19.9 {
		t.Fatalf("the plan stayed at 20 %%: %.1f", soc)
	}
	// ems_offgrid_block_ui.md §8.6 п. 3: applied, but the IoT2050 has not
	// taken it yet — the advice as without it, what 10 % would give
	// alongside; once it holds it, counted.
	adv := func(held bool) offgridAdviceOutage {
		return (&Handlers{}).offgridPlanOf(context.Background(), env, env.offgrid, m, res, offgridLive{},
			func(from, to time.Time) bool { return held }).Outages[0]
	}
	if wait := adv(false); !wait.Deep || !wait.DeepPending || wait.LastsUntil == nil || !wait.DeepLasts {
		t.Fatalf("not taken yet: %+v", wait)
	}
	if held := adv(true); !held.Deep || held.DeepPending || held.LastsUntil != nil {
		t.Fatalf("held: %+v", held)
	}
	doc, _ := buildDispatchManifest(env, m, res, storage.DispatchVersion{Version: 3, ConfirmedBy: "energy@ze"})
	if doc.Offgrid == nil || len(doc.Offgrid.DeepDischarge) != 1 {
		t.Fatalf("manifest offgrid %+v", doc.Offgrid)
	}
	if w := doc.Offgrid.DeepDischarge[0]; !w.From.Equal(o.Start) || !w.Until.Equal(o.End) || w.FloorPct != 10 || w.By != "energy@ze" {
		t.Fatalf("the permission sent %+v", w)
	}
	without, _ := buildDispatchManifest(env, dispatch.Model{Loads: m.Loads, Commands: m.Commands, Cfg: m.Cfg}, res, storage.DispatchVersion{Version: 3})
	if without.Offgrid != nil || without.ManifestID == doc.ManifestID {
		t.Fatal("the permission must change what the edge gets")
	}
	// It is kept with the version and dropped once its outage is over.
	sm := storedFromModel(m, env.start)
	if back := modelFromStored(sm, env.start, dispatchFutureHours); len(back.Deep) != 1 {
		t.Fatalf("stored: %+v", back.Deep)
	}
	if later := modelFromStored(sm, o.End.Add(time.Hour), dispatchFutureHours); len(later.Deep) != 0 {
		t.Fatalf("after the outage: %+v", later.Deep)
	}

	// An IoT2050 that has not said it holds 10 %: nothing offered, the
	// plan stays at 20 %, nothing goes out.
	env.deepReady = false
	res, off := run(m)
	if off.DeepAvailable || off.Deep || off.DeepLasts || off.DeepUntil != nil || off.LastsUntil == nil {
		t.Fatalf("not ready: %+v", off)
	}
	if soc := *res.Hours[4].Soc; soc < 19.9 {
		t.Fatalf("not ready, the plan went below 20 %%: %.1f", soc)
	}
	if doc, _ := buildDispatchManifest(env, m, res, storage.DispatchVersion{Version: 3}); doc.Offgrid != nil {
		t.Fatalf("not ready, sent %+v", doc.Offgrid)
	}
}

// ems_planner_offgrid.md §2.7, the spec's check, and ems_offgrid_advice.md
// §10.6 п. 1: 06:00 at 42 %, the outage 08:00–10:00 at 122 kW, the
// forecast 95 kW, 07:00 dearer than 11:00. The plan holds at 08:00 the
// very charge the block says is needed — 35,4 % with the last days' sun
// at 20 kW, 26,3 % with 95 — and the advice counts the same sun. With no
// sun to go by and the charge short, the block has both times: without
// the sun and with the forecast's.
func TestCautiousSunOneNumber(t *testing.T) {
	env := dispatchTestEnv(t)
	env.start = time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC) // 06:00 in Kyiv
	env.now = env.start
	env.pv, env.rdn = map[time.Time]float64{}, map[time.Time]float64{}
	prices := []float64{9, 12, 5, 5, 6, 3}
	for i := 0; i < dispatchFutureHours; i++ {
		ts := env.start.Add(time.Duration(i) * time.Hour)
		p := 3.0
		if i < len(prices) {
			p = prices[i]
		}
		env.inputs.Rdn[i], env.rdn[ts] = &p, p
		if i < 6 {
			env.inputs.PV[i], env.pv[ts] = 95, 95
		}
	}
	o := offgrid.Outage{Start: env.start.Add(2 * time.Hour), End: env.start.Add(4 * time.Hour), Kind: offgrid.KindSchedule}
	env.outages = []offgrid.Outage{o}
	env.inputs.OutageHours = offgrid.OutageShares(env.outages, env.start, dispatchFutureHours)
	env.inputs.IslandMaxKw = 576
	settings := offgridSettings{Apply: true, FloorPct: 20, MaxPct: 90, ErrorMarginPct: 20, IslandPowerMaxKw: 576, GeneratorRatedKw: 734,
		GeneratorMinKw: 220, GeneratorTargetKw: 480, GeneratorSwitchSocPct: 30, SunLookbackDays: 3, SunNoFactShare: 0.5, SunCleanedShare: 0.7}
	m := dispatch.Model{Loads: make([]*float64, dispatchFutureHours), Commands: make([]*dispatch.Command, dispatchFutureHours), Cfg: env.defaults}
	for i := 0; i < 6; i++ {
		m.Loads[i] = kwp(122)
	}
	run := func(startPct float64, sun sunHour) (dispatch.Result, offgridPlan) {
		env.inputs.StartKwh = 1720 * startPct / 100
		env.offgrid = &offgridData{settings: settings, outages: env.outages, sun: map[int]sunHour{2: sun, 3: sun},
			params: offgrid.Params{CapacityKwh: 1720, FloorPct: 20, MaxPct: 90, ErrorMarginPct: 20, Eta: env.site.Eta(), IslandMaxKw: 576}}
		res, err := simulateEnv(env, m)
		if err != nil {
			t.Fatal(err)
		}
		return res, (&Handlers{}).offgridPlanOf(context.Background(), env, env.offgrid, m, res, offgridLive{}, nil)
	}
	for _, c := range []struct{ sun, need float64 }{{20, 35.4}, {95, 26.3}} {
		res, plan := run(42, sunHour{Kw: c.sun, Basis: offgrid.SunFromFact})
		r, a := plan.Reserves[0], plan.Outages[0]
		if r.TargetPct != c.need || math.Abs(*res.Hours[2].Before-c.need) > .1 || r.PlanSocStartPct == nil || *r.PlanSocStartPct != c.need {
			t.Fatalf("sun %.0f kW: needed %.1f %%, the plan at 08:00 %.2f %%, want %.1f", c.sun, r.TargetPct, *res.Hours[2].Before, c.need)
		}
		if a.LastsUntil != nil || a.ForecastUntil != nil || a.SunLabel != "із сонцем за фактом 3 днів" || !a.Advice.Variants[0].Feasible {
			t.Fatalf("sun %.0f kW, the advice: %+v", c.sun, a)
		}
	}

	// §2.7 п. 5: the operator's sale over 06:00–08:00 goes, with the
	// warning on its first hour.
	sell := &dispatch.Command{ID: "sell", Type: dispatch.CmdFixed, Value: 300, Direction: "discharge"}
	m.Commands[0], m.Commands[1] = sell, sell
	res, _ := run(42, sunHour{Kw: 20, Basis: offgrid.SunFromFact})
	want := "Після цього на відключення 08:00–10:00 не вистачить 253 кВт·год з обережним сонцем"
	found := false
	for _, x := range res.Issues {
		if x.Text == want {
			found = x.Hour == 0 && !x.Blocking && x.Outage
		}
	}
	if !found || math.Abs(*res.Hours[0].P-300) > .05 {
		t.Fatalf("issues %+v, 06:00 %+v", res.Issues, res.Hours[0])
	}
	m.Commands[0], m.Commands[1] = nil, nil

	m.Cfg.GridCharge = false
	_, plan := run(30, sunHour{Kw: 0, Basis: offgrid.SunFromFact})
	a := plan.Outages[0]
	if a.SunLabel != "без сонця" || a.LastsUntil == nil || a.ForecastUntil != nil {
		t.Fatalf("no sun, short: %+v", a)
	}
	// 10 % of 1 720 kWh, the losses in, at 146,4 kW: 1 h 07 min.
	if want := o.Start.Add(67 * time.Minute); !a.LastsUntil.Equal(want) {
		t.Fatalf("lasts until %v, want %v", a.LastsUntil, want)
	}
}

// §2.7 п. 1, 2, 6: PV_обер of 08:00 is the most of the last 3 days' 08:00
// not held back (the island's day out), no more than the forecast; 09:00
// with no day to go by is half the forecast; with the panels cleaned
// since, 0,7 of it until a day of fact.
func TestCautiousSunFromFacts(t *testing.T) {
	env := dispatchTestEnv(t)
	env.start = time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC) // 06:00 in Kyiv
	env.inputs.OutageHours = map[int]float64{2: 1, 3: 1}
	env.inputs.PV[2], env.inputs.PV[3] = 95, 95
	day := func(d, h int) time.Time { return time.Date(2026, 11, d, h, 0, 0, 0, env.loc).UTC() }
	rows := []storage.EconomicsHourlyRow{
		{HourStart: day(30, 8), PVGeneration: 12},
		{HourStart: day(29, 8), PVGeneration: 20},
		{HourStart: day(28, 8), PVGeneration: 300, Gen: storage.EconomicsGenHour{MinutesIsland: 10}},
		{HourStart: day(27, 8), PVGeneration: 90}, // past the 3 days
	}
	o := (&EdgeSiteSettings{}).offgrid()
	sun := (&Handlers{}).cautiousSun(context.Background(), env, o, rows)
	if s := sun[2]; s.Kw != 20 || s.Basis != offgrid.SunFromFact {
		t.Fatalf("08:00: %+v", s)
	}
	if s := sun[3]; s.Kw != 47.5 || s.Basis != offgrid.SunNoFact {
		t.Fatalf("09:00: %+v", s)
	}
	cleaned := time.Date(2026, 11, 30, 12, 0, 0, 0, env.loc).UTC()
	o.CleanedAt = &cleaned
	sun = (&Handlers{}).cautiousSun(context.Background(), env, o, rows)
	if s := sun[2]; s.Kw != 66.5 || s.Basis != offgrid.SunAfterClean {
		t.Fatalf("08:00 after the cleaning: %+v", s)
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

// ems_planner_offgrid.md §2.10: «Auto з відключеннями» needs «Без
// мережі»; the spec's figures by default; the reserve under the target.
func TestOffgridAutoSettings(t *testing.T) {
	if o := (&EdgeSiteSettings{Incomers: 1}).offgrid(); o.Incomers != 1 {
		t.Fatalf("incomers %d", o.Incomers)
	}
	o := (&EdgeSiteSettings{OffgridAuto: true}).offgrid()
	if o.Auto {
		t.Fatal("on without «Без мережі»")
	}
	o = (&EdgeSiteSettings{OffgridAuto: true, OutageReserveApply: true, OffgridAutoWaitHours: 1.4}).offgrid()
	if !o.Auto || o.AutoReservePct != 50 || o.AutoWaitHours != 1 || o.AutoMinGainPct != 10 || o.AutoTargetPct != 90 {
		t.Fatalf("defaults %+v", o)
	}
	for name, s := range map[string]EdgeSiteSettings{
		"reserve at the target":  {OffgridAutoReservePct: 90},
		"target under the floor": {OffgridAutoTargetPct: 15, OffgridAutoReservePct: 10},
		"percent out of range":   {OffgridAutoMinGainPct: 120},
		"a wait of a day":        {OffgridAutoWaitHours: 24},
		"three incomers":         {Incomers: 3},
	} {
		if err := s.validate(); err == nil {
			t.Errorf("%s passed", name)
		}
	}
}

// Rule 1's minimum is the more of the standing reserve and the need at
// the next outage's start — the advice's number; the plan charges to it
// at once.
func TestSimulateEnvAutoOutages(t *testing.T) {
	env := dispatchTestEnv(t)
	env.inputs.OutageHours = map[int]float64{4: 1, 5: 1}
	env.inputs.IslandMaxKw = 576
	env.inputs.StartKwh = 0.25 * env.site.CapacityKwh
	m := dispatch.Model{Loads: make([]*float64, dispatchFutureHours), Commands: make([]*dispatch.Command, dispatchFutureHours), Cfg: env.defaults}
	for i := 0; i < 8; i++ {
		m.Loads[i] = kwp(300)
	}
	for i, p := range []float64{10, 10, 10, 2} {
		env.inputs.Rdn[i] = kwp(p)
	}
	settings := (&EdgeSiteSettings{OutageReserveApply: true, OffgridAuto: true}).offgrid()
	env.offgrid = &offgridData{
		settings: settings,
		params:   offgrid.Params{CapacityKwh: env.site.CapacityKwh, FloorPct: 20, MaxPct: 90, ErrorMarginPct: 20, Eta: env.site.Eta()},
		outages:  []offgrid.Outage{{Start: env.start.Add(4 * time.Hour), End: env.start.Add(6 * time.Hour)}},
	}
	a := env.offgrid.autoOutages(env, m)
	need := env.offgrid.reserves(env, m)[0].TargetPct
	if need <= 50 {
		t.Fatalf("setup: the outage needs only %.1f %%", need)
	}
	if a.MinPct[0] != need || a.MinPct[2] != need || a.MinPct[3] != need || a.MinPct[4] != 50 || a.MinPct[7] != 50 {
		t.Fatalf("minimum by hour %v, need %.1f", a.MinPct[:8], need)
	}
	if a.TargetPct != 90 || a.WaitHours != 2 || a.MinGainPct != 10 || a.DeadbandPct != 2 || a.Asap {
		t.Fatalf("rules %+v", a)
	}
	// Rule 3 (09.12.2026): the target is the outage's own — here the
	// operator's 90 % is the more; past the outage none.
	if a.TargetAt[0] != 90 || a.TargetAt[3] != 90 || a.TargetAt[4] != 0 {
		t.Fatalf("target by hour %v", a.TargetAt[:8])
	}
	m.Cfg.PreOutageTargetPct, m.Cfg.StandingReservePct = kwp(30), kwp(30)
	if a := env.offgrid.autoOutages(env, m); a.TargetAt[0] != need {
		t.Fatalf("its need %.1f %%: target %v", need, a.TargetAt[:4])
	}
	env.offgrid.settings.ExtendHours = 1
	extra := 300 * 1.2 / env.site.Eta() / env.site.CapacityKwh * 100
	if a := env.offgrid.autoOutages(env, m); math.Abs(a.TargetAt[0]-math.Min(env.site.SocMaxPct, need+extra)) > 1e-9 {
		t.Fatalf("extended by an hour of 300 kW: target %.2f, want %.2f", a.TargetAt[0], math.Min(env.site.SocMaxPct, need+extra))
	}
	env.offgrid.settings.ExtendHours = 0
	m.Cfg.PreOutageTargetPct, m.Cfg.StandingReservePct = nil, nil
	res, err := simulateEnv(env, m)
	if err != nil {
		t.Fatal(err)
	}
	if p := *res.Hours[0].P; p > -863.9 {
		t.Fatalf("the first hour charges %.1f kW, want the most", p)
	}
	env.offgrid.settings.Auto = false
	plain, err := simulateEnv(env, m)
	if err != nil {
		t.Fatal(err)
	}
	if p := *plain.Hours[0].P; p < -863.9 {
		t.Fatalf("setup: the plain plan charges the most too (%.1f kW)", p)
	}
}
