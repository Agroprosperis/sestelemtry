// plan_replay runs the cloud planner over a site's history hour by hour,
// as if the IoT2050 wrote each plan's first hour, to see what the load
// estimate on every hour gives before it is switched on
// (ems_plan_block_client.md §6, §12 п.4): the money at the hours' prices
// and the charge at each outage's start, against the prod behaviour (the
// estimate up to the last outage, then self-consumption) and the fact.
//
// The data come from the cloud database, read only:
//
//	economics_hourly (load, PV, grid, prices, minutes off the grid, generator),
//	telemetry_samples soc_percent (the charge at each hour's end),
//	outage_intervals (the schedule the plan saw).
//
// The PV forecast as issued is not kept, so both variants plan with the PV
// measured. The prices of a day are taken known from 14:00 of the day
// before. No load is entered: AUTO plans alone.
//
//	go run ./scripts/plan_replay -data replay.json -from 2026-11-10 -to 2026-12-09
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/nesh/sestelemetry/internal/dispatch"
	"github.com/nesh/sestelemetry/internal/economics"
	"github.com/nesh/sestelemetry/internal/offgrid"
)

type hourRow struct {
	TS   time.Time `json:"ts"`
	Rdn  *float64  `json:"rdn"`
	Buy  *float64  `json:"buy"`
	Sell *float64  `json:"sell"`
	PV   float64   `json:"pv"`
	Imp  float64   `json:"imp"`
	Exp  float64   `json:"exp"`
	Load float64   `json:"load"`
	Gen  *float64  `json:"gen"`
	Off  float64   `json:"off"` // minutes without the grid in the hour
}

type data struct {
	Hours []hourRow `json:"hours"`
	Soc   []struct {
		TS  time.Time `json:"ts"`
		Soc float64   `json:"soc"`
	} `json:"soc"`
	Outages []struct {
		Start time.Time `json:"start"`
		End   time.Time `json:"end"`
		Kind  string    `json:"kind"`
	} `json:"outages"`
}

// ЖЕ: the passport, the settings and the tariffs of the cloud.
var (
	site = dispatch.Site{
		CapacityKwh: 1720, ChargeKw: 864, DischargeKw: 864, ImportKw: 1700, SocMinPct: 20, SocMaxPct: 90,
		Tariffs: economics.Tariffs{
			DistributionUahPerKwh: 2.96634, TransmissionUahPerKwh: 0.92845, SupplierMarginMode: "pct", SupplierMarginPct: -1.2,
			ExportDiscount: 0.05, DegradationUahPerKwh: 0.31, RoundtripEfficiency: 0.913,
		},
	}
	exportCap   = 850.0
	islandMaxKw = 576.0
	floorPct    = 20.0
	marginPct   = 20.0
	fuelUah     = 0.3 * 82.5 // per kWh the generator gives
	deadbandKw  = 2.0
)

const horizon = 24

type variant struct {
	name string
	all  bool // the estimate on every hour, else up to the last outage
	// rules: AUTO's outage rules (ems_planner_offgrid.md §2.10) at the
	// author's numbers — the reserve kept, the charge at each outage's
	// start; rule 2 at its defaults.
	rules bool
	// rule 3 as in prod till 10.12.2026 when perOutage is false: rule 1's
	// minimum the more of standing and the next outage's need, the target
	// targetPct for every outage. perOutage: each outage's own target, the
	// more of its need, standing and targetPct (0 = none); deadband the zone.
	standing, targetPct, deadband float64
	perOutage                     bool
}

type state struct {
	e        float64 // kWh in the battery
	gridUah  float64
	genKwh   float64
	impKwh   float64
	expKwh   float64
	unplan   int // hours run by self-consumption: no plan
	atOutage map[time.Time]float64
}

func main() {
	file := flag.String("data", "replay.json", "the exported history")
	fromS := flag.String("from", "2026-11-10", "first local day")
	toS := flag.String("to", "2026-12-09", "day after the last")
	flag.Parse()
	loc, err := time.LoadLocation("Europe/Kyiv")
	must(err)
	raw, err := os.ReadFile(*file)
	must(err)
	var d data
	must(json.Unmarshal(raw, &d))
	day := func(s string) time.Time {
		t, err := time.ParseInLocation("2006-01-02", s, loc)
		must(err)
		return t.UTC()
	}
	from, to := day(*fromS), day(*toS)

	hours := map[time.Time]hourRow{}
	for _, h := range d.Hours {
		hours[h.TS.UTC()] = h
	}
	soc := map[time.Time]float64{}
	for _, s := range d.Soc {
		soc[s.TS.UTC()] = s.Soc
	}
	var outages []offgrid.Outage
	for _, o := range d.Outages {
		outages = append(outages, offgrid.Outage{Start: o.Start.UTC(), End: o.End.UTC(), Kind: o.Kind})
	}
	outages = offgrid.MergeOutages(outages)
	starts := map[time.Time]bool{}
	for _, o := range outages {
		if o.Kind == offgrid.KindSchedule && !o.Start.Before(from) && o.Start.Before(to) {
			starts[o.Start.Truncate(time.Hour)] = true
		}
	}

	startSoc := soc[from.Add(-time.Hour)]
	vs := []variant{
		{name: "зараз на ЖЕ: 30 % і сталі 80 %", all: true, rules: true, standing: 30, targetPct: 80},
		{name: "нове: ціль за потребою, мінімум 80 %, зона 2 %", all: true, rules: true, standing: 30, targetPct: 80, perOutage: true, deadband: 2},
		{name: "нове: ціль за потребою без мінімуму, зона 2 %", all: true, rules: true, standing: 30, perOutage: true, deadband: 2},
	}
	if os.Getenv("REPLAY_OLD") != "" {
		vs = []variant{
			{name: "prod: оцінка до останнього відключення"},
			{name: "оцінка на всю добу", all: true},
			{name: "оцінка на всю добу і правила 50/90", all: true, rules: true, standing: 50, targetPct: 90},
		}
	}
	results := make([]*state, len(vs))
	for k, v := range vs {
		st := &state{e: math.Max(startSoc, site.SocMinPct) / 100 * site.CapacityKwh, atOutage: map[time.Time]float64{}}
		for t := from; t.Before(to); t = t.Add(time.Hour) {
			if starts[t] {
				st.atOutage[t] = st.e / site.CapacityKwh * 100
			}
			step(st, v, t, hours, outages, loc)
		}
		results[k] = st
	}

	// The fact: the grid at the hours' prices, the generator by the same
	// fuel, the charge at the outages' starts from the hour before.
	fact := &state{atOutage: map[time.Time]float64{}}
	for t := from; t.Before(to); t = t.Add(time.Hour) {
		h := hours[t]
		if h.Buy != nil && h.Sell != nil {
			fact.gridUah += h.Imp**h.Buy - h.Exp**h.Sell
		}
		fact.impKwh += h.Imp
		fact.expKwh += h.Exp
		if h.Gen != nil {
			fact.genKwh += *h.Gen
		}
		if starts[t] {
			fact.atOutage[t] = soc[t.Add(-time.Hour)]
		}
	}
	fact.e = soc[to.Add(-time.Hour)] / 100 * site.CapacityKwh

	report(vs, results, fact, starts, from, to, loc, startSoc)
}

// step plans from t with the charge the variant has and runs the plan's
// first hour against what the site measured.
func step(st *state, v variant, t time.Time, hours map[time.Time]hourRow, outages []offgrid.Outage, loc *time.Location) {
	h := hours[t]
	load, pv := h.Load, h.PV
	eta := site.Eta()
	eMin, eMax := site.SocMinPct/100*site.CapacityKwh, site.SocMaxPct/100*site.CapacityKwh

	// Without the grid most of the hour in fact: the island, then the generator.
	if h.Off >= 30 {
		deficit := load - pv
		if deficit < 0 {
			charge := math.Min(math.Min(-deficit, site.ChargeKw), math.Max(0, eMax-st.e)/eta)
			st.e += charge * eta
			return
		}
		floor := floorPct / 100 * site.CapacityKwh
		dis := math.Min(math.Min(deficit, islandMaxKw), math.Max(0, st.e-floor)*eta)
		st.e -= dis / eta
		gen := deficit - dis
		st.genKwh += gen
		st.gridUah += gen * fuelUah
		return
	}

	in, m := plannerInputs(st, v, t, hours, outages, loc)
	res, err := dispatch.Simulate(in, m)
	var p *float64
	var planLoad float64
	var margin float64
	if err == nil && res.KnownHours > 0 && res.Hours[0].P != nil {
		p = res.Hours[0].P
		if res.Hours[0].Load != nil {
			planLoad = *res.Hours[0].Load
		}
		if res.Hours[0].MarginKw != nil {
			margin = *res.Hours[0].MarginKw
		}
	}
	deficit := math.Max(0, load-pv)
	var charge, dis float64
	switch {
	case p == nil:
		// No plan: the IoT2050 covers the load and takes the PV surplus.
		st.unplan++
		if s := pv - load; s > deadbandKw {
			charge = s
		} else if s < -deadbandKw {
			dis = -s
		}
	case *p > deadbandKw:
		// The load part follows the deficit measured, never made up; the
		// sold part runs as planned (shadow.go planDischarge).
		forLoad, sold := 0.0, 0.0
		for _, part := range dispatch.SplitFlow(*p, pv, planLoad, margin) {
			if part.Key == "export" {
				sold += part.Power
			} else {
				forLoad += part.Power
			}
		}
		dis = math.Min(forLoad, deficit) + sold
	case *p < -deadbandKw:
		charge = -*p
	}
	dis = math.Min(math.Min(dis, site.DischargeKw), math.Max(0, st.e-eMin)*eta)
	charge = math.Min(math.Min(charge, site.ChargeKw), math.Max(0, eMax-st.e)/eta)
	st.e += charge*eta - dis/eta
	grid := load - pv - dis + charge
	imp, exp := math.Max(0, grid), math.Min(math.Max(0, -grid), exportCap)
	st.impKwh += imp
	st.expKwh += exp
	if h.Buy != nil && h.Sell != nil {
		st.gridUah += imp**h.Buy - exp**h.Sell
	}
}

// plannerInputs is simulateEnv's run at t: the PV measured, the prices
// known by then, the schedule of outages with the island rules, the 7-day
// mean before t on the hours the variant fills, no load entered.
func plannerInputs(st *state, v variant, t time.Time, hours map[time.Time]hourRow, outages []offgrid.Outage, loc *time.Location) (dispatch.Inputs, dispatch.Model) {
	in := dispatch.Inputs{
		Site: site, StartKwh: st.e, FirstHourShare: 1,
		PV: make([]float64, horizon), Rdn: make([]*float64, horizon),
		IslandMaxKw: islandMaxKw, IslandRules: true, IslandFloorPct: floorPct, LoadMarginPct: marginPct,
		IslandPV: map[int]float64{}, LoadFill: map[int]float64{},
	}
	known := t.In(loc)
	lastDay := time.Date(known.Year(), known.Month(), known.Day(), 0, 0, 0, 0, loc)
	if known.Hour() >= 14 {
		lastDay = lastDay.AddDate(0, 0, 1)
	}
	var window []offgrid.Outage
	for _, o := range outages {
		if o.Start.Before(t.Add(horizon*time.Hour)) && o.End.After(t) {
			window = append(window, o)
		}
	}
	in.OutageHours = offgrid.OutageShares(window, t, horizon)
	end := 0
	for _, o := range window {
		end = max(end, int(math.Ceil(o.End.Sub(t).Hours())))
	}
	if v.all {
		end = horizon
	}
	samples := map[time.Time]float64{}
	for ts := t.AddDate(0, 0, -7); ts.Before(t); ts = ts.Add(time.Hour) {
		if h, ok := hours[ts]; ok {
			samples[ts] = h.Load
		}
	}
	avg := offgrid.HourlyAverage(samples, loc)
	for i := 0; i < horizon; i++ {
		ts := t.Add(time.Duration(i) * time.Hour)
		h := hours[ts]
		in.PV[i] = h.PV
		if _, off := in.OutageHours[i]; off {
			in.IslandPV[i] = h.PV
		}
		local := ts.In(loc)
		if d := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc); !d.After(lastDay) && h.Rdn != nil {
			r := *h.Rdn
			in.Rdn[i] = &r
		}
		if i < end {
			if a, ok := avg[local.Hour()]; ok {
				in.LoadFill[i] = a
			}
		}
	}
	if v.rules {
		a := &dispatch.AutoOutages{MinPct: make([]float64, horizon), TargetPct: math.Max(v.targetPct, site.SocMinPct), WaitHours: 2, MinGainPct: 10,
			DeadbandPct: v.deadband}
		// The advice's need at each outage's start, from the same mean and sun.
		loads := func(h time.Time) (float64, string, bool) {
			a, ok := avg[h.In(loc).Hour()]
			return a, offgrid.SourceAvg7d, ok
		}
		sun := func(h time.Time) float64 { return hours[h].PV }
		rs := offgrid.Reserves(window, loads, sun, offgrid.Params{CapacityKwh: site.CapacityKwh, FloorPct: floorPct, MaxPct: site.SocMaxPct,
			ErrorMarginPct: marginPct, Eta: site.Eta(), IslandMaxKw: islandMaxKw})
		if v.perOutage {
			a.TargetAt = make([]float64, horizon)
		}
		for i := range a.MinPct {
			end := t.Add(time.Duration(i+1) * time.Hour)
			a.MinPct[i] = v.standing
			var next *offgrid.Reserve
			for k := range rs {
				if r := &rs[k]; r.Kind == offgrid.KindSchedule && !r.Start.Before(end) && (next == nil || r.Start.Before(next.Start)) {
					next = r
				}
			}
			if next != nil {
				a.MinPct[i] = math.Max(a.MinPct[i], next.TargetPct)
				if v.perOutage {
					a.TargetAt[i] = math.Min(site.SocMaxPct, math.Max(next.TargetPct, math.Max(v.standing, v.targetPct)))
				}
			}
		}
		in.AutoOutages = a
	}
	m := dispatch.Model{
		Loads: make([]*float64, horizon), Commands: make([]*dispatch.Command, horizon),
		Cfg: dispatch.Constraints{ReservePct: site.SocMinPct, GridCharge: true, EssSale: true, ImportCapKw: site.ImportKw, ExportCapKw: &exportCap},
	}
	return in, m
}

func report(vs []variant, rs []*state, fact *state, starts map[time.Time]bool, from, to time.Time, loc *time.Location, startSoc float64) {
	f := func(v float64) string { return strings.ReplaceAll(fmt.Sprintf("%.0f", v), "-", "−") }
	fmt.Printf("Період: %s — %s (%d год), заряд на початку %.1f %%\n\n", from.In(loc).Format("02.01.2006"), to.In(loc).Add(-time.Hour).Format("02.01.2006"), int(to.Sub(from).Hours()), startSoc)
	fmt.Println("| Варіант | Мережа, грн | Генератор, кВт·год | Разом, грн | Імпорт, кВт·год | Експорт, кВт·год | Годин без плану | Заряд наприкінці |")
	fmt.Println("| --- | --- | --- | --- | --- | --- | --- | --- |")
	row := func(name string, s *state, gen float64) {
		fmt.Printf("| %s | %s | %s | %s | %s | %s | %d | %.0f %% |\n", name, f(s.gridUah-gen*fuelUah), f(gen), f(s.gridUah), f(s.impKwh), f(s.expKwh), s.unplan, s.e/site.CapacityKwh*100)
	}
	for k, v := range vs {
		row(v.name, rs[k], rs[k].genKwh)
	}
	factTotal := *fact
	factTotal.gridUah += fact.genKwh * fuelUah
	row("факт", &factTotal, fact.genKwh)

	var ts []time.Time
	for t := range starts {
		ts = append(ts, t)
	}
	sort.Slice(ts, func(i, j int) bool { return ts[i].Before(ts[j]) })
	fmt.Println("\nЗаряд на початку відключень за графіком, %:")
	head := "| Початок"
	for _, v := range vs {
		head += " | " + v.name
	}
	fmt.Println("\n" + head + " | факт |")
	fmt.Println("|" + strings.Repeat(" --- |", len(vs)+2))
	sum := make([]float64, len(vs)+1)
	low := make([]int, len(vs)+1)
	for _, t := range ts {
		line := "| " + t.In(loc).Format("02.01 15:04")
		for k := range vs {
			line += fmt.Sprintf(" | %.0f", rs[k].atOutage[t])
			sum[k] += rs[k].atOutage[t]
			if rs[k].atOutage[t] < 50 {
				low[k]++
			}
		}
		line += fmt.Sprintf(" | %.0f |", fact.atOutage[t])
		sum[len(vs)] += fact.atOutage[t]
		if fact.atOutage[t] < 50 {
			low[len(vs)]++
		}
		fmt.Println(line)
	}
	line := "| середнє / нижче 50 %"
	for k := range sum {
		line += fmt.Sprintf(" | %.0f / %d", sum[k]/float64(len(ts)), low[k])
	}
	fmt.Println(line + " |")
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
