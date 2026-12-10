package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"time"

	"github.com/nesh/sestelemetry/internal/dispatch"
	"github.com/nesh/sestelemetry/internal/offgrid"
	"github.com/nesh/sestelemetry/internal/storage"
)

const (
	dispatchHistoryHours = 8
	dispatchFutureHours  = 24
	// dispatchUncappedImportKw stands in for a site without a saved
	// import limit: the LP needs a number, the UI shows it as not set.
	dispatchUncappedImportKw = 10000
	// The passport capacity is the usable 10–90 % SOC window
	// (resolveEdgeRatings), so it bounds the desk reserve; the
	// «Обмеження» reserve is only the default for a new draft.
	passportSocMinPct = 10
	passportSocMaxPct = 90
)

// dispatchEnv is everything a run needs besides the operator's model.
type dispatchEnv struct {
	siteID        string
	loc           *time.Location
	tz            string
	now           time.Time
	start         time.Time // current hour, UTC
	params        edgeSiteParams
	site          dispatch.Site
	importSet     bool
	exportRegime  string
	exportCeiling *float64
	defaults      dispatch.Constraints
	// defaultsSaved: the site's own plan limits (ems_plan_block_client.md
	// §15.2) are in defaults; nil while the computed ones stand.
	defaultsSaved *storage.DispatchDefaults
	startSoc      *float64 // measured; nil = unknown
	inputs        dispatch.Inputs
	rdn           map[time.Time]float64 // UTC hour → RDN, history + future
	pv            map[time.Time]float64 // forecast
	weather       map[time.Time]edgeHourWeather
	// outages are the schedule's over the desk's horizon, merged; the
	// plan has no grid in their hours (ems_planner_offgrid.md §2.1).
	outages []offgrid.Outage
	// notCome is the outage of the schedule under way while the grid is
	// there in fact; offNow the power mode without the grid off the
	// schedule (ems_planner_offgrid.md §2.5).
	notCome *offgrid.Outage
	offNow  string
	// gridBack: the outage under way did come — the IoT2050 had the grid
	// gone inside it — and the grid came back then (§6 «Мережа
	// повернулась раніше»); nil: it has not come.
	gridBack *time.Time
	// offgrid is loaded only when the site's «Без мережі» switch is on:
	// the plan takes the island rules.
	offgrid *offgridData
	// dropped says which of the applied plan's commands a changed
	// schedule put into an outage and took off (§6).
	dropped []string
	// pvAlarm is the active «СЕС дає значно менше прогнозу»; nil = none.
	pvAlarm *pvAlarmView
	// deepFloorPct is how deep an outage may be allowed to go (§5.2);
	// deepReady: the IoT2050 said it holds that floor (edgeCapDeep).
	deepFloorPct float64
	deepReady    bool
	// loadVersion is the saved load the plan in force takes; nil = none
	// saved, the plan version's own (ems_plan_block_client.md §5).
	loadVersion *storage.DispatchLoadVersion
	// islandMaxKw and genRatedKw bound the load of an hour without the
	// grid; loadAvg is the 7-day mean of each local hour, loadMax7d the
	// most the site took in one hour over them (nil without data);
	// loadEstimateAll: planner.load_estimate — the mean for every hour of
	// the horizon, not only up to the last outage (§6).
	islandMaxKw, genRatedKw float64
	loadAvg                 map[int]float64
	loadMax7d               *float64
	loadEstimateAll         bool
}

func (h *Handlers) loadDispatchEnv(ctx context.Context, siteID string) (*dispatchEnv, error) {
	e := h.edge
	tz := e.PlannerTimezone
	if tz == "" {
		tz = "Europe/Kyiv"
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return nil, err
	}
	zone := e.PlannerZone
	if zone == 0 {
		zone = 2
	}
	now := time.Now().In(loc)
	env := &dispatchEnv{siteID: siteID, loc: loc, tz: tz, now: now.UTC(), start: now.Truncate(time.Hour).UTC()}
	env.params = edgeSiteParams{Now: now}
	if err := h.applyEdgeSiteParams(ctx, siteID, &env.params); err != nil {
		return nil, err
	}
	settings, _ := h.loadEdgeSiteSettings(ctx, siteID)
	og := settings.offgrid()
	env.deepFloorPct = og.FloorAllowedPct
	env.islandMaxKw, env.genRatedKw = og.IslandPowerMaxKw, og.GeneratorRatedKw
	env.loadEstimateAll = settings != nil && settings.PlannerLoadEstimate
	importKw := env.params.GridImportKw
	env.importSet = importKw > 0
	if !env.importSet {
		importKw = dispatchUncappedImportKw
	}
	env.site = dispatch.Site{
		CapacityKwh: env.params.CapacityKwh,
		ChargeKw:    env.params.ChargeMaxKw,
		DischargeKw: env.params.DischargeMaxKw,
		ImportKw:    importKw,
		SocMinPct:   passportSocMinPct,
		SocMaxPct:   math.Max(passportSocMinPct, math.Min(passportSocMaxPct, env.params.SocMax)),
		Tariffs:     env.params.Tariffs,
	}
	if settings != nil {
		env.exportRegime = settings.ExportRegime
		env.exportCeiling = settings.exportCeilingKw()
	}
	env.defaults = dispatch.Constraints{
		ReservePct:  math.Min(math.Max(env.params.SocMin, env.site.SocMinPct), env.site.SocMaxPct),
		GridCharge:  true,
		EssSale:     env.exportCeiling != nil,
		ImportCapKw: importKw,
		ExportCapKw: copyKw(env.exportCeiling),
	}
	if h.edge.Pool != nil {
		if d, ok, err := storage.GetDispatchDefaults(ctx, h.edge.Pool, siteID); err != nil {
			return nil, fmt.Errorf("plan defaults: %w", err)
		} else if ok {
			var cfg dispatch.Constraints
			if err := json.Unmarshal(d.Cfg, &cfg); err != nil {
				return nil, fmt.Errorf("plan defaults: %w", err)
			}
			env.defaults, env.defaultsSaved = cfg, &d
		}
	}

	to := env.start.Add(dispatchFutureHours * time.Hour)
	env.rdn, err = h.damPricesBetween(ctx, zone, env.start.Add(-dispatchHistoryHours*time.Hour), to, loc)
	if err != nil {
		return nil, fmt.Errorf("dam prices: %w", err)
	}
	env.pv, env.weather, err = h.edgePvForecast(ctx, siteID, env.start, to, env.params.PvRatedKw)
	if err != nil {
		return nil, fmt.Errorf("pv forecast: %w", err)
	}
	if plan, ok := h.edgePvPlanForecast(ctx, siteID, loc, env.start, to); ok {
		for k, v := range plan {
			env.pv[k] = v
		}
	}
	env.pvAlarm = h.loadPvAlarm(ctx, siteID)
	if soc := h.edgeLatestSoc(ctx, siteID); soc > 0 {
		env.startSoc = &soc
	}
	startPct := (env.site.SocMinPct + env.site.SocMaxPct) / 2
	if env.startSoc != nil {
		startPct = *env.startSoc
	}
	env.inputs = dispatch.Inputs{
		Site:     env.site,
		StartKwh: startPct / 100 * env.site.CapacityKwh,
		PV:       make([]float64, dispatchFutureHours),
		Rdn:      make([]*float64, dispatchFutureHours),
		// §2.6: the current hour from the charge now, for the time left.
		FirstHourShare: firstHourShare(env.start, env.now),
	}
	for i := 0; i < dispatchFutureHours; i++ {
		ts := env.start.Add(time.Duration(i) * time.Hour)
		env.inputs.PV[i] = env.pv[ts]
		if p, ok := env.rdn[ts]; ok {
			v := p
			env.inputs.Rdn[i] = &v
		}
	}
	// Whatever the reserve switch says, an hour of a scheduled outage has
	// no grid in the plan: no sale into it, no charge from it.
	if h.outages != nil {
		ivs, err := h.outages.Intervals(ctx, siteID, env.start, to)
		if err != nil {
			h.edge.Log.Warn("dispatch_outages", "site_id", siteID, "err", err)
		}
		for _, iv := range ivs {
			env.outages = append(env.outages, offgrid.Outage{Start: iv.Start, End: iv.End, Kind: string(iv.Kind)})
		}
		env.outages = offgrid.MergeOutages(env.outages)
		env.inputs.OutageHours = offgrid.OutageShares(env.outages, env.start, dispatchFutureHours)
		env.inputs.IslandMaxKw = settings.offgrid().IslandPowerMaxKw
	}
	applySupplyFact(env, h.loadSupplyFact(ctx, siteID, env.now))
	if o := env.notCome; o != nil && h.edge.Pool != nil {
		changes, err := storage.SupplyChanges(ctx, h.edge.Pool, siteID, o.Start, env.now, 500)
		if err != nil {
			h.edge.Log.Warn("dispatch_supply_changes", "site_id", siteID, "err", err)
		}
		env.gridBack = gridBackAfter(changes)
		gridIsBack(env)
	}
	env.deepReady = h.edgeCapable(ctx, siteID, edgeCapDeep)
	if h.edge.Pool != nil {
		rows, err := storage.GetEconomicsHourly(ctx, h.edge.Pool, siteID, env.start.AddDate(0, 0, -offgridHistoryDays), env.start)
		if err != nil {
			h.edge.Log.Warn("dispatch_load_history", "site_id", siteID, "err", err)
		}
		samples := make(map[time.Time]float64, len(rows))
		for _, r := range rows {
			samples[r.HourStart] = r.LoadTotal
			if env.loadMax7d == nil || r.LoadTotal > *env.loadMax7d {
				v := round1(r.LoadTotal)
				env.loadMax7d = &v
			}
		}
		env.loadAvg = offgrid.HourlyAverage(samples, env.loc)
	}
	if settings != nil && settings.OutageReserveApply {
		if env.offgrid, err = h.loadOffgrid(ctx, env, settings); err != nil {
			// The plan goes on by the prices rather than not at all.
			h.edge.Log.Warn("dispatch_offgrid", "site_id", siteID, "err", err)
			env.offgrid = nil
		}
	}
	return env, nil
}

// firstHourShare is the part of the current hour left (ems_planner_offgrid.md
// §2.6), a minute at least.
func firstHourShare(start, now time.Time) float64 {
	left := start.Add(time.Hour).Sub(now).Hours()
	return math.Min(1, math.Max(1.0/60, left))
}

func copyKw(v *float64) *float64 {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

// damPricesBetween loads hourly RDN (UAH/kWh) for the local days that
// cover [from, to), keyed by UTC hour start.
func (h *Handlers) damPricesBetween(ctx context.Context, zone int, from, to time.Time, loc *time.Location) (map[time.Time]float64, error) {
	var dates []string
	f := from.In(loc)
	for d := time.Date(f.Year(), f.Month(), f.Day(), 0, 0, 0, 0, loc); d.Before(to); d = d.AddDate(0, 0, 1) {
		dates = append(dates, d.Format("2006-01-02"))
	}
	return h.damPricesForDates(ctx, zone, dates, loc)
}
