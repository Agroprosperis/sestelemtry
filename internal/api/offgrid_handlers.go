package api

import (
	"context"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/nesh/sestelemetry/internal/dispatch"
	"github.com/nesh/sestelemetry/internal/offgrid"
	"github.com/nesh/sestelemetry/internal/storage"
)

// Work without the grid in the cloud (ems-spec ems_offgrid_advice.md):
// arithmetic and hints only, nothing is written to the loggers.

// offgridHistoryDays is the window of the measured-load average (§4).
const offgridHistoryDays = 7

// offgridData is what the desk needs for the outages of its horizon.
type offgridData struct {
	settings offgridSettings
	params   offgrid.Params
	outages  []offgrid.Outage
	// avg is the mean measured load of each local hour, kW.
	avg map[int]float64
	// sun is PV_обер of the desk hours without the grid (§2.7).
	sun map[int]sunHour
}

func (h *Handlers) loadOffgrid(ctx context.Context, env *dispatchEnv, settings *EdgeSiteSettings) (*offgridData, error) {
	o := settings.offgrid()
	islandKw := env.site.DischargeKw
	if o.IslandPowerMaxKw > 0 && (islandKw <= 0 || o.IslandPowerMaxKw < islandKw) {
		islandKw = o.IslandPowerMaxKw
	}
	d := &offgridData{
		settings: o,
		params: offgrid.Params{CapacityKwh: env.site.CapacityKwh, FloorPct: o.FloorPct, MaxPct: o.MaxPct, ErrorMarginPct: o.ErrorMarginPct,
			Eta: env.site.Eta(), IslandMaxKw: islandKw},
	}
	for _, o := range env.outages {
		if o.End.After(env.now) {
			d.outages = append(d.outages, o)
		}
	}
	if h.edge.Pool != nil {
		rows, err := storage.GetEconomicsHourly(ctx, h.edge.Pool, env.siteID, env.start.AddDate(0, 0, -offgridHistoryDays), env.start)
		if err != nil {
			return nil, err
		}
		samples := make(map[time.Time]float64, len(rows))
		for _, r := range rows {
			samples[r.HourStart] = r.LoadTotal
		}
		d.avg = offgrid.HourlyAverage(samples, env.loc)
		d.sun = h.cautiousSun(ctx, env, o, rows)
	}
	return d, nil
}

// hourOf is the desk hour of ts; false outside the desk's horizon.
func hourOf(env *dispatchEnv, ts time.Time) (int, bool) {
	i := int(math.Floor(ts.Sub(env.start).Hours()))
	return i, i >= 0 && i < dispatchFutureHours
}

// sunAt is the sun an hour without the grid is counted with: PV_обер
// where there is one, else the forecast.
func (d *offgridData) sunAt(env *dispatchEnv, hour time.Time) float64 {
	if i, ok := hourOf(env, hour); ok {
		if s, ok := d.sun[i]; ok {
			return s.Kw
		}
	}
	return env.pv[hour]
}

// islandPV is PV_обер by desk hour, for the plan (§2.7 п. 3).
func (d *offgridData) islandPV() map[int]float64 {
	if len(d.sun) == 0 {
		return nil
	}
	out := make(map[int]float64, len(d.sun))
	for i, s := range d.sun {
		out[i] = s.Kw
	}
	return out
}

// sunBasis is where an outage's sun came from: the panels cleaned or no
// day to go by for any of its hours wins over the fact.
func (d *offgridData) sunBasis(env *dispatchEnv, start, end time.Time) string {
	basis := ""
	for t := start.Truncate(time.Hour); t.Before(end); t = t.Add(time.Hour) {
		i, ok := hourOf(env, t)
		if !ok {
			continue
		}
		switch s, ok := d.sun[i]; {
		case !ok:
		case s.Basis == offgrid.SunAfterClean:
			return s.Basis
		case s.Basis == offgrid.SunNoFact || basis == "":
			basis = s.Basis
		}
	}
	return basis
}

// loads is §4: the energy manager's plan for the hour, else the 7-day
// average of the same hour, else nothing.
func (d *offgridData) loads(env *dispatchEnv, m dispatch.Model) offgrid.Loads {
	return func(hour time.Time) (float64, string, bool) {
		if i := int(hour.Sub(env.start) / time.Hour); hour.Sub(env.start) >= 0 && i < len(m.Loads) && m.Loads[i] != nil {
			return *m.Loads[i], offgrid.SourcePlan, true
		}
		if v, ok := d.avg[hour.In(env.loc).Hour()]; ok {
			return v, offgrid.SourceAvg7d, true
		}
		return 0, "", false
	}
}

// reserves is §5 with the plan's own figures (§2.7 п. 4): PV_обер, the
// discharge's losses, the island's power, and the deep floor of an
// outage allowed down to it.
func (d *offgridData) reserves(env *dispatchEnv, m dispatch.Model) []offgrid.Reserve {
	sun := func(hour time.Time) float64 { return d.sunAt(env, hour) }
	rs := make([]offgrid.Reserve, 0, len(d.outages))
	for _, o := range d.outages {
		p := d.params
		if env.deepReady && deepAt(m.Deep, o.Start, o.End) {
			p.FloorPct = d.settings.FloorAllowedPct
		}
		rs = append(rs, offgrid.Reserves([]offgrid.Outage{o}, d.loads(env, m), sun, p)...)
	}
	if o := env.notCome; o != nil {
		for i := range rs {
			if rs[i].Start.Equal(o.Start) {
				rs[i].NotCome = notComeText(env)
				rs[i].GridBack = env.gridBack
			}
		}
	}
	return rs
}

// marginLoads is L_розр for the advice: each hour's expected load with
// the margin on plan errors (§4), and the sun the plan counts — PV_обер
// in an hour without the grid (ems_planner_offgrid.md §2.7), the
// forecast elsewhere; while the forecast is not coming true, no more
// than the last 15 minutes gave (ems_pv_underperformance_alarm.md §5).
func (d *offgridData) marginLoads(env *dispatchEnv, m dispatch.Model) func(hour time.Time) (float64, float64) {
	return d.loadsWith(env, m, func(hour time.Time) float64 {
		pv := d.sunAt(env, hour)
		if a := env.pvAlarm; a != nil && a.FactKw != nil {
			pv = math.Min(pv, *a.FactKw)
		}
		return pv
	})
}

// forecastLoads is L_розр with the sun's forecast as it stands: the
// outage's second time, «із сонцем за прогнозом» (§2.7).
func (d *offgridData) forecastLoads(env *dispatchEnv, m dispatch.Model) func(hour time.Time) (float64, float64) {
	return d.loadsWith(env, m, func(hour time.Time) float64 { return env.pv[hour] })
}

func (d *offgridData) loadsWith(env *dispatchEnv, m dispatch.Model, sun func(time.Time) float64) func(hour time.Time) (float64, float64) {
	k := 1 + d.params.ErrorMarginPct/100
	loads := d.loads(env, m)
	return func(hour time.Time) (float64, float64) {
		load, _, ok := loads(hour)
		if !ok {
			load = 0
		}
		return load * k, sun(hour)
	}
}

// estimateAt is the 7-day average the plan takes for hour i when nothing
// is entered there (ems_planner_offgrid.md §4): with «Без мережі» up to the
// end of the horizon's last outage — the plan sees every outage it is to
// charge for; with planner.load_estimate, every hour (ems_plan_block_client.md
// §6). nil where it takes none.
func (env *dispatchEnv) estimateAt(i int) *float64 {
	end := 0
	switch {
	case env.loadEstimateAll:
		end = dispatchFutureHours
	case env.offgrid != nil && env.offgrid.settings.Apply:
		for _, o := range env.offgrid.outages {
			end = max(end, int(math.Ceil(o.End.Sub(env.start).Hours())))
		}
	}
	if i < 0 || i >= end {
		return nil
	}
	avg := env.loadAvg
	if avg == nil && env.offgrid != nil {
		avg = env.offgrid.avg
	}
	if v, ok := avg[env.start.Add(time.Duration(i)*time.Hour).In(env.loc).Hour()]; ok {
		return &v
	}
	return nil
}

// fill is the estimate for the hours the plan has no load for.
func (env *dispatchEnv) fill(m dispatch.Model) map[int]float64 {
	out := map[int]float64{}
	for i := range m.Loads {
		if m.Loads[i] != nil {
			continue
		}
		if v := env.estimateAt(i); v != nil {
			out[i] = *v
		}
	}
	return out
}

// simulateEnv is a desk run; with the site's «Без мережі» switch on, the
// outage hours are planned by the island rules (§2.1).
func simulateEnv(env *dispatchEnv, m dispatch.Model) (dispatch.Result, error) {
	in := env.inputsFor(m)
	in.LoadFill = env.fill(m)
	if d := env.offgrid; d != nil && d.settings.Apply {
		in.IslandRules = true
		in.IslandFloorPct = d.settings.FloorPct
		in.LoadMarginPct = d.settings.ErrorMarginPct
		in.IslandPV = d.islandPV()
		if env.deepReady {
			in.IslandFloorAt = deepFloors(env, m.Deep, d.settings.FloorAllowedPct)
		}
		// §12 п.9 of ems_plan_block_client.md: one AUTO, its outage rules
		// wherever «Без мережі» is on and their numbers are set.
		if env.outageRulesOn(m.Cfg) {
			in.AutoOutages = d.autoOutages(env, m)
		}
	}
	res, err := dispatch.Simulate(in, m)
	if err != nil {
		return res, err
	}
	res.Issues = append(res.Issues, shortfallIssues(env, in, res.Shortfalls)...)
	res.Issues = append(res.Issues, notComeIssues(env, m)...)
	if x, ok := loadEstimateIssue(env, res); ok {
		res.Issues = append(res.Issues, x)
	}
	for k := range res.Issues {
		if x := &res.Issues[k]; x.Until != nil && x.LimitPct != nil && x.Wanted != nil {
			x.Text = limitIssueText(env, *x)
		}
	}
	sort.SliceStable(res.Issues, func(a, b int) bool { return res.Issues[a].Hour < res.Issues[b].Hour })
	return res, nil
}

// autoOutages is «Auto з відключеннями» for the plan (§2.10): rule 1's
// minimum by hour is the more of the standing reserve and the need at
// the next outage's start — the advice's own number (§2.7 п. 4); rule 3's
// target, by hour, the next outage's: the less of the ceiling and the more
// of the floor with its need (its hours plus planner.outage_extend_hours at
// its last hour's load, no sun), the standing reserve and the operator's
// minimum at an outage's start where he set one (09.12.2026).
func (d *offgridData) autoOutages(env *dispatchEnv, m dispatch.Model) *dispatch.AutoOutages {
	o := d.settings
	standing, target := env.outageRules(m.Cfg)
	a := &dispatch.AutoOutages{TargetPct: target, WaitHours: o.AutoWaitHours, MinGainPct: o.AutoMinGainPct,
		MinPct: make([]float64, len(m.Loads)), TargetAt: make([]float64, len(m.Loads)), Asap: o.AutoAsap, DeadbandPct: o.DeadbandPct}
	rs := d.reserves(env, m)
	extend := func(r *offgrid.Reserve) float64 {
		if o.ExtendHours <= 0 || len(r.Hours) == 0 || env.site.CapacityKwh <= 0 || r.Source == offgrid.SourceNone {
			return 0
		}
		last := r.Hours[len(r.Hours)-1]
		if last.LoadKw == nil {
			return 0
		}
		return *last.LoadKw * (1 + r.ErrorMarginPct/100) * o.ExtendHours / env.site.Eta() / env.site.CapacityKwh * 100
	}
	for i := range a.MinPct {
		end := env.start.Add(time.Duration(i+1) * time.Hour)
		a.MinPct[i] = standing
		var next *offgrid.Reserve
		for k := range rs {
			if r := &rs[k]; r.GridBack == nil && !r.Start.Before(end) && (next == nil || r.Start.Before(next.Start)) {
				next = r
			}
		}
		if next != nil {
			a.MinPct[i] = math.Max(a.MinPct[i], next.TargetPct)
			a.TargetAt[i] = math.Min(env.site.SocMaxPct, math.Max(next.TargetPct+extend(next), math.Max(standing, target)))
		}
	}
	return a
}

// loadEstimateIssue is ems_planner_offgrid.md §2.8 п. 1: the hours whose
// load is the 7-day average, with the grid and without, as one warning on
// the site's clock, adjacent hours together — «12:00–13:00, 16:00–20:00:
// споживання — оцінка, середнє за 7 днів».
func loadEstimateIssue(env *dispatchEnv, res dispatch.Result) (dispatch.Issue, bool) {
	var spans []string
	first := -1
	for i := 0; i < res.KnownHours && i < len(res.Hours); i++ {
		if !res.Hours[i].LoadEstimated {
			continue
		}
		if first < 0 {
			first = i
		}
		j := i
		for j+1 < res.KnownHours && j+1 < len(res.Hours) && res.Hours[j+1].LoadEstimated {
			j++
		}
		spans = append(spans, spanLabel(env, i, j+1))
		i = j
	}
	if first < 0 {
		return dispatch.Issue{}, false
	}
	return dispatch.Issue{Hour: first, Source: "network", Outage: true, Kind: dispatch.IssueLoadEstimate,
		Text: strings.Join(spans, ", ") + ": " + dispatch.LoadEstimateNote}, true
}

// deepFloors is the floor of the island hours of each outage allowed to
// go deeper (ems_offgrid_advice.md §10.5 п. 6), by desk hour.
func deepFloors(env *dispatchEnv, ws []dispatch.DeepWindow, pct float64) map[int]float64 {
	if len(ws) == 0 {
		return nil
	}
	out := map[int]float64{}
	for i := 0; i < dispatchFutureHours; i++ {
		from := env.start.Add(time.Duration(i) * time.Hour)
		if dispatch.OffGridHour(env.inputs, i) && deepAt(ws, from, from.Add(time.Hour)) {
			out[i] = pct
		}
	}
	return out
}

// deepAt: some permission covers part of [from, to).
func deepAt(ws []dispatch.DeepWindow, from, to time.Time) bool {
	for _, w := range ws {
		if w.Start.Before(to) && w.End.After(from) {
			return true
		}
	}
	return false
}

// limitIssueText is ems_planner_offgrid.md §2.4 on the site's clock:
// «400 кВт до 13:55, далі 0 кВт: заряд дійде до 90 %». The time is
// rounded down to the minute.
func limitIssueText(env *dispatchEnv, x dispatch.Issue) string {
	at := env.start.Add(time.Duration(*x.Until * float64(time.Hour))).Truncate(time.Minute)
	what := dispatch.Fmt(*x.LimitPct) + " %"
	if *x.Wanted > 0 {
		what = "резерву " + what
	}
	return dispatch.Fmt(math.Abs(*x.Wanted)) + " кВт до " + at.In(env.loc).Format("15:04") + ", далі 0 кВт: заряд дійде до " + what
}

// shortfallIssues are the outages' warnings (ems_planner_offgrid.md §2.3),
// one an outage, on the site's clock: «Відключення 18:00–22:00: батареї
// вистачить до 21:10, не покрито 290 кВт·год. Тримайте навантаження в
// середньому до 240 кВт або запустіть генератор о 21:10».
func shortfallIssues(env *dispatchEnv, in dispatch.Inputs, sfs []dispatch.Shortfall) []dispatch.Issue {
	at := func(h float64) time.Time { return env.start.Add(time.Duration(h * float64(time.Hour))) }
	clock := func(t time.Time) string { return t.In(env.loc).Format("15:04") }
	var out []dispatch.Issue
	for _, sf := range sfs {
		var spans []string
		for _, o := range env.outages {
			if o.End.After(at(float64(sf.From))) && o.Start.Before(at(float64(sf.To))) {
				spans = append(spans, clock(o.Start)+"–"+clock(o.End))
			}
		}
		if len(spans) == 0 {
			spans = []string{clock(at(float64(sf.From))) + "–" + clock(at(float64(sf.To)))}
		}
		if sf.CommandHour != nil {
			// §2.7 п. 5: the command goes, with what it costs the outage.
			sun := 0.0
			for i := sf.From; i < sf.To; i++ {
				if v, ok := in.IslandPV[i]; ok {
					sun += v
				} else if i < len(in.PV) {
					sun += in.PV[i]
				}
			}
			how := "без сонця"
			if sun >= 0.5 {
				how = "з обережним сонцем"
			}
			out = append(out, dispatch.Issue{Hour: *sf.CommandHour, Source: "manual", Outage: true,
				Text: "Після цього на відключення " + strings.Join(spans, ", ") + " не вистачить " +
					dispatch.Fmt(math.Round(sf.ByCommandsKwh)) + " кВт·год " + how})
		}
		text := "Відключення " + strings.Join(spans, ", ") + ": "
		var over string
		if len(sf.OverPower) > 0 {
			var hours []string
			for k := 0; k < len(sf.OverPower); {
				j := k
				for j+1 < len(sf.OverPower) && sf.OverPower[j+1] == sf.OverPower[j]+1 {
					j++
				}
				hours = append(hours, clock(at(float64(sf.OverPower[k])))+"–"+clock(at(float64(sf.OverPower[j]+1))))
				k = j + 1
			}
			over = "споживання о " + strings.Join(hours, ", ") + " вище межі потужності острова " + dispatch.Fmt(in.IslandMaxKw) + " кВт"
		}
		lost := "не покрито " + dispatch.Fmt(math.Round(sf.UnservedKwh)) + " кВт·год"
		switch {
		case sf.RunsOut != nil:
			// The floor is reached no later than said: rounded down.
			end := clock(at(*sf.RunsOut).Truncate(5 * time.Minute))
			text += "батареї вистачить до " + end + ", " + lost
			if over != "" {
				text += "; " + over
			}
			text += ". Тримайте навантаження в середньому до " + dispatch.Fmt(math.Round(*sf.AvgLoadKw)) + " кВт"
			if over != "" {
				text += " і не вище " + dispatch.Fmt(in.IslandMaxKw) + " кВт"
			}
			text += " або запустіть генератор о " + end
		case over != "":
			text += over + ", " + lost + ". Тримайте навантаження до " + dispatch.Fmt(in.IslandMaxKw) + " кВт або запустіть генератор"
		default:
			text += lost + ". Обмежте навантаження або запустіть генератор"
		}
		out = append(out, dispatch.Issue{Hour: sf.First, Text: text, Source: "network", Outage: true})
	}
	return out
}

type offgridReserveResp struct {
	SiteID   string            `json:"site_id"`
	Now      time.Time         `json:"now"`
	Timezone string            `json:"timezone"`
	Settings offgridSettings   `json:"settings"`
	Reserves []offgrid.Reserve `json:"reserves"`
}

// offgridReserve handles GET /api/v1/offgrid/reserve?site_id=: the
// charge for each outage of the desk's horizon (§5), with where its
// load came from and whether the plan holds it.
func (h *Handlers) offgridReserve(w http.ResponseWriter, r *http.Request) {
	siteID, ok := h.requireEdge(w, r, http.MethodGet)
	if !ok {
		return
	}
	ctx := r.Context()
	env, err := h.loadDispatchEnv(ctx, siteID)
	if err != nil {
		h.edge.Log.Error("offgrid_reserve_env", "site_id", siteID, "err", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	m, _, err := h.appliedModel(ctx, env)
	if err != nil {
		h.edge.Log.Error("offgrid_reserve_model", "site_id", siteID, "err", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	d := env.offgrid
	if d == nil {
		settings, _ := h.loadEdgeSiteSettings(ctx, siteID)
		if d, err = h.loadOffgrid(ctx, env, settings); err != nil {
			h.edge.Log.Error("offgrid_reserve_data", "site_id", siteID, "err", err)
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
	}
	rs := d.reserves(env, m)
	if res, err := simulateEnv(env, m); err == nil {
		planSocs(rs, env, res)
	} else {
		h.edge.Log.Warn("offgrid_reserve_plan", "site_id", siteID, "err", err)
	}
	writeJSON(w, http.StatusOK, offgridReserveResp{
		SiteID: siteID, Now: env.now, Timezone: env.tz, Settings: d.settings, Reserves: rs,
	})
}

// draftOffgrid is the work without the grid for a draft on the desk's
// chart (§10.4 п. 3); nil when the site has no outage in the horizon or
// its data does not load.
func (h *Handlers) draftOffgrid(ctx context.Context, env *dispatchEnv, m dispatch.Model, res dispatch.Result) *offgridPlan {
	if len(env.outages) == 0 {
		return nil
	}
	d := env.offgrid
	if d == nil {
		settings, _ := h.loadEdgeSiteSettings(ctx, env.siteID)
		var err error
		if d, err = h.loadOffgrid(ctx, env, settings); err != nil {
			h.edge.Log.Warn("dispatch_preview_offgrid", "site_id", env.siteID, "err", err)
			return nil
		}
	}
	plan := h.offgridPlanOf(ctx, env, d, m, res, h.offgridLiveState(ctx, env.siteID, env.now), nil)
	return &plan
}
