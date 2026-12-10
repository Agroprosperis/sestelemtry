package api

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/nesh/sestelemetry/internal/dispatch"
	"github.com/nesh/sestelemetry/internal/economics"
	"github.com/nesh/sestelemetry/internal/offgrid"
	"github.com/nesh/sestelemetry/internal/storage"
)

// Advice, the power at hand and plan against fact (ems_offgrid_advice.md
// §6–§9). Hints only: nothing here goes to the IoT2050.

// offgridDefaultExtraLPerKwh is the generator's extra fuel per kWh of
// charge when the tariff counts fuel by the hour (§7: the passport's
// 0,26 л/кВт·год).
const offgridDefaultExtraLPerKwh = 0.26

// offgridLive is what the IoT2050 last reported, for the advice.
type offgridLive struct {
	Online         bool     `json:"online"`
	Mode           string   `json:"mode,omitempty"`
	SocPct         *float64 `json:"soc_pct,omitempty"`
	DischargeMaxKw *float64 `json:"discharge_max_kw,omitempty"`
	PVKw           *float64 `json:"pv_kw,omitempty"`
	LoadKw         *float64 `json:"load_kw,omitempty"`
	GenKw          *float64 `json:"gen_kw,omitempty"`
	// ModeSince: since when the IoT2050 has had this power mode; OffSince:
	// when the grid went, as it saw it (zero when it did not).
	ModeSince time.Time `json:"mode_since,omitempty"`
	OffSince  time.Time `json:"off_since,omitempty"`
	// GridOnInput: the island or the generator goes on with the grid's
	// voltage on an open incomer (ems_offgrid_block_ui.md §7.5, §14.13).
	GridOnInput bool `json:"grid_on_input,omitempty"`
}

// unscheduledFor says the outage under way is off the schedule against
// reserve r (ems_offgrid_block_ui.md §13 п.41): the grid went more than
// 30 minutes before r's start — as the IoT2050 counts a deep floor's
// window (ems_offgrid_island_generator.md §5.2).
// The grid's going counts, not the mode's start: a generator started after
// hours of an island is no outage on the schedule (§14.10 п.58).
func unscheduledFor(r offgrid.Reserve, live offgridLive) bool {
	since := live.OffSince
	if since.IsZero() {
		since = live.ModeSince
	}
	return !since.IsZero() && since.Before(r.Start.Add(-unscheduledLead))
}

const (
	unscheduledLead = 30 * time.Minute
	// unscheduledCard: the advice off the schedule is counted for this
	// long (§13 п.18); a scheduled outage starting inside it is part of it.
	unscheduledCard = 2 * time.Hour
)

func (h *Handlers) offgridLiveState(ctx context.Context, siteID string, now time.Time) offgridLive {
	st, err := storage.GetEdgeSiteStatus(ctx, h.edge.Pool, siteID, false)
	if err != nil {
		h.edge.Log.Warn("offgrid_live", "site_id", siteID, "err", err)
		return offgridLive{}
	}
	live := offgridLive{Online: !st.HeartbeatAt.IsZero() && now.Sub(st.HeartbeatAt) <= edgeOnlineThreshold}
	var health struct {
		Bess *struct {
			Soc       *float64 `json:"soc_percent"`
			Discharge *float64 `json:"discharge_max_kw"`
		} `json:"bess"`
		Supply *struct {
			Mode      string    `json:"mode"`
			ModeSince time.Time `json:"mode_since"`
			OffSince  time.Time `json:"off_since"`
			GenKw     *float64  `json:"gen_power_kw"`
			LoadKw    *float64  `json:"load_kw"`
			Warning   string    `json:"warning"`
			Inputs    *struct {
				T1, T2   bool
				RN1, RN2 *bool
			} `json:"inputs"`
		} `json:"supply"`
	}
	if len(st.Health) > 0 && json.Unmarshal(st.Health, &health) == nil {
		if b := health.Bess; b != nil {
			live.SocPct, live.DischargeMaxKw = b.Soc, b.Discharge
		}
		if s := health.Supply; s != nil {
			live.Mode, live.ModeSince, live.OffSince, live.GenKw, live.LoadKw = s.Mode, s.ModeSince, s.OffSince, s.GenKw, s.LoadKw
			if i := s.Inputs; i != nil && (s.Mode == "island" || s.Mode == "generator") && !i.T1 && !i.T2 {
				on := func(b *bool) bool { return b != nil && *b }
				live.GridOnInput = on(i.RN1) || on(i.RN2) || (i.RN1 == nil && i.RN2 == nil && strings.HasPrefix(s.Warning, "Мережа на вводі є"))
			}
		}
	}
	var rec struct {
		Inputs struct {
			PV   *float64 `json:"pv_power_kw"`
			Load *float64 `json:"load_power_kw"`
			Soc  *float64 `json:"soc_percent"`
		} `json:"inputs"`
	}
	if len(st.DecisionRecord) > 0 && json.Unmarshal(st.DecisionRecord, &rec) == nil {
		live.PVKw = rec.Inputs.PV
		if live.LoadKw == nil {
			live.LoadKw = rec.Inputs.Load
		}
		if live.SocPct == nil {
			live.SocPct = rec.Inputs.Soc
		}
	}
	return live
}

func offgridModeOff(mode string) bool {
	return mode == "blackout" || mode == "island" || mode == "generator"
}

func fuelOf(t economics.Tariffs) offgrid.Fuel {
	return offgrid.Fuel{
		Set: t.FuelSet(), Method: t.FuelMethod(),
		UahPerKwh: t.FuelCostPerKwh(), UahPerHour: t.FuelCostPerHour(),
		LPerKwh: t.GenFuelConsumptionLPerKwh, LPerHour: t.GenFuelConsumptionLPerH,
	}
}

func adviceParams(env *dispatchEnv, o offgridSettings) offgrid.AdviceParams {
	return offgrid.AdviceParams{
		CapacityKwh: env.site.CapacityKwh, FloorPct: o.FloorPct, SwitchSocPct: o.GeneratorSwitchSocPct,
		ChargeKw: env.site.ChargeKw, DischargeKw: env.site.DischargeKw, IslandMaxKw: o.IslandPowerMaxKw, GenRatedKw: o.GeneratorRatedKw,
		GenMinKw: o.GeneratorMinKw, ExtraStopThresholdUah: o.ExtraStopThresholdUah,
		Fuel: fuelOf(env.site.Tariffs), Eta: env.site.Eta(), ErrorMarginPct: o.ErrorMarginPct,
		GenChargeMaxPct: env.site.SocMaxPct,
	}
}

// recharge is §6.3 for an outage ending at end: the published prices of
// the hours after it, else the same hours of the last 7 days (an
// estimate).
func (h *Handlers) recharge(ctx context.Context, env *dispatchEnv, end time.Time, needKwh float64) (float64, bool) {
	var buys []float64
	for ts := end.Truncate(time.Hour); ts.Before(end.Add(24 * time.Hour)); ts = ts.Add(time.Hour) {
		if p, ok := env.rdn[ts]; ok {
			buy, _ := env.site.Prices(p)
			buys = append(buys, buy)
		}
	}
	t := env.site.Tariffs
	if len(buys) > 0 {
		return offgrid.RechargePrice(buys, needKwh, env.site.ChargeKw, t.RoundtripEfficiency, t.DegradationUahPerKwh), false
	}
	rows, err := storage.GetEconomicsHourly(ctx, h.edge.Pool, env.siteID, env.start.AddDate(0, 0, -offgridHistoryDays), env.start)
	if err == nil {
		for _, r := range rows {
			if r.ImportPrice > 0 {
				buys = append(buys, r.ImportPrice)
			}
		}
	}
	return offgrid.RechargePrice(buys, needKwh, env.site.ChargeKw, t.RoundtripEfficiency, t.DegradationUahPerKwh), true
}

type offgridAdviceOutage struct {
	Start     time.Time        `json:"start"`
	End       time.Time        `json:"end"`
	Kind      string           `json:"kind"`
	Final     bool             `json:"final"` // the grid is already gone: the advice is from the live charge
	SocPct    float64          `json:"soc_pct"`
	Recharge  float64          `json:"recharge_uah_per_kwh"`
	Estimated bool             `json:"recharge_estimated"`
	Advice    offgrid.Advice   `json:"advice"`
	Reserve   *offgrid.Reserve `json:"reserve,omitempty"`
	// LastsUntil is when the island reaches the floor, the margin in;
	// PlainUntil the same by the load as planned (§10.5 п. 3); nil when
	// the charge lasts. StartGeneratorBy is LastsUntil less the
	// generator's start and margin (§6.4).
	LastsUntil       *time.Time `json:"lasts_until,omitempty"`
	PlainUntil       *time.Time `json:"plain_until,omitempty"`
	StartGeneratorBy *time.Time `json:"start_generator_by,omitempty"`
	// SunLabel names the sun LastsUntil is counted with, PV_обер
	// (ems_planner_offgrid.md §2.7); ForecastUntil is the same with the
	// sun's forecast, nil when that lasts. The block shows both when
	// they are more than 10 minutes apart.
	SunLabel      string     `json:"sun_label,omitempty"`
	ForecastUntil *time.Time `json:"forecast_until,omitempty"`
	// SunKwh is what the counted sun covers of the load from the start,
	// ForecastSunKwh what the forecast's would.
	SunKwh         float64 `json:"sun_kwh"`
	ForecastSunKwh float64 `json:"forecast_sun_kwh"`
	// EndSocPct is the charge after the outage on the island alone, the
	// margin in: the block's one figure for it (§10.5 п. 5).
	EndSocPct float64 `json:"end_soc_pct"`
	// Deep: the outage is allowed down to DeepFloorPct, and the advice
	// counts so (§10.5 п. 6). Short at the usual floor without it:
	// DeepLasts says the deep floor would see it through, DeepUntil until
	// when it would not. RestartMinPct is the charge a new island needs
	// (offgrid §4.4). DeepAvailable: the IoT2050 can hold the deep floor;
	// without it none of this is offered.
	DeepAvailable bool `json:"deep_available,omitempty"`
	Deep          bool `json:"deep,omitempty"`
	// DeepPending: the applied plan allows it, the IoT2050 has not taken
	// it yet — the advice counts without it (ems_offgrid_block_ui.md §8.6
	// п. 3: the desk promises no more than the equipment does).
	DeepPending  bool       `json:"deep_pending,omitempty"`
	DeepFloorPct float64    `json:"deep_floor_pct"`
	DeepLasts    bool       `json:"deep_lasts,omitempty"`
	DeepUntil    *time.Time `json:"deep_until,omitempty"`
	// With the deep floor held: FloorUntil is when the charge reaches the
	// usual floor, ChargeUntil when the deep one at the same load past the
	// outage's end while it lasts (ems_offgrid_block_ui.md §7.2, 03.12.2026).
	FloorUntil    *time.Time `json:"floor_until,omitempty"`
	ChargeUntil   *time.Time `json:"charge_until,omitempty"`
	RestartMinPct float64    `json:"restart_min_pct"`
	// Merged: the island is off the schedule and this scheduled outage
	// begins within its 2 hours — the advice runs to this one's end and it
	// has no row of its own. FromNow: it begins later, and is counted from
	// the charge now as if the grid did not come back before its end
	// (ems_offgrid_block_ui.md §13 п.41).
	Merged  bool `json:"merged,omitempty"`
	FromNow bool `json:"from_now,omitempty"`
	// StartSocPct: FromNow, the charge at its start without the grid, the
	// margin in; nil when it runs out before (ems_offgrid_block_ui.md §13.1
	// п.21). PlanGridFrom: counted by the plan while an island off the
	// schedule goes on — the hour the plan waits for the grid from (п.19–20).
	StartSocPct  *float64   `json:"start_soc_pct,omitempty"`
	PlanGridFrom *time.Time `json:"plan_grid_from,omitempty"`
	// IfBack: the grid's voltage on an incomer — the row is counted by the
	// plan on condition of going back by PlanGridFrom; StayUntil is what
	// the battery lasts from the charge now if the island goes on, the
	// margin in; nil when it lasts (ems_offgrid_block_ui.md §14.13).
	IfBack    bool       `json:"if_back,omitempty"`
	StayUntil *time.Time `json:"stay_until,omitempty"`
	// NoSunUntil: until when without any sun, when the plan's sun moves
	// LastsUntil (§13 п.36); the row shows it as a field.
	NoSunUntil *time.Time `json:"nosun_until,omitempty"`
	// inIsland: the island holds the bus now.
	inIsland bool
}

// islandStartMinSocPct is the charge «Пуск острова» needs (offgrid §4.4).
const islandStartMinSocPct = 25

type offgridUnscheduled struct {
	Hours  int            `json:"hours"`
	Advice offgrid.Advice `json:"advice"`
	// The recharge after it, as under every table (ems_offgrid_block_ui.md
	// §14.10 п.40).
	RechargeUahPerKwh float64 `json:"recharge_uah_per_kwh"`
	RechargeEstimated bool    `json:"recharge_estimated"`
}

// hoursSource says what the load of the hours from..to is counted from:
// the plan, the 7-day mean, or both (ems_offgrid_block_ui.md §13.1 п.6, п.35).
func hoursSource(env *dispatchEnv, d *offgridData, m dispatch.Model, from, to time.Time) string {
	loads := d.loads(env, m)
	seen := map[string]bool{}
	for h := from.Truncate(time.Hour); h.Before(to); h = h.Add(time.Hour) {
		if _, src, ok := loads(h); ok {
			seen[src] = true
		}
	}
	switch {
	case seen[offgrid.SourcePlan] && seen[offgrid.SourceAvg7d]:
		return offgrid.SourceMixed
	case seen[offgrid.SourcePlan]:
		return offgrid.SourcePlan
	case seen[offgrid.SourceAvg7d]:
		return offgrid.SourceAvg7d
	}
	return ""
}

type offgridAdviceResp struct {
	SiteID      string                `json:"site_id"`
	Now         time.Time             `json:"now"`
	Timezone    string                `json:"timezone"`
	Live        offgridLive           `json:"live"`
	Available   *offgrid.Available    `json:"available,omitempty"`
	Outage      *offgridAdviceOutage  `json:"outage,omitempty"`
	Outages     []offgridAdviceOutage `json:"outages,omitempty"`
	Unscheduled []offgridUnscheduled  `json:"unscheduled,omitempty"`
	// UnscheduledSource: the load the tables off the schedule are counted from.
	UnscheduledSource string                 `json:"unscheduled_source,omitempty"`
	GenCharge         *offgrid.GenChargeHint `json:"gen_charge,omitempty"`
	// PvAlarm: the sun gives far less than forecast; the advice counts
	// no more than it gives.
	PvAlarm *pvAlarmView `json:"pv_alarm,omitempty"`
}

// offgridPlan is work without the grid as one plan shows it (§5, §6,
// §10.4): each outage's reserve with the plan's own charge at its start
// and end, and the advice for each outage not over yet (§10.5 п. 2) —
// Outage is the next one's. The desk gets it for the applied plan and,
// while a draft is on the chart, for the draft.
type offgridPlan struct {
	Reserves []offgrid.Reserve     `json:"reserves"`
	Outage   *offgridAdviceOutage  `json:"outage,omitempty"`
	Outages  []offgridAdviceOutage `json:"outages,omitempty"`
}

// device says the outages the IoT2050 holds the deep floor for; nil for
// a draft, which shows what it would do.
func (h *Handlers) offgridPlanOf(ctx context.Context, env *dispatchEnv, d *offgridData, m dispatch.Model, res dispatch.Result, live offgridLive, device func(from, to time.Time) bool) offgridPlan {
	out := offgridPlan{Reserves: d.reserves(env, m)}
	planSocs(out.Reserves, env, res)
	liveSoc := 0.0
	if live.SocPct != nil {
		liveSoc = *live.SocPct
	}
	// §13 п.41, §13.1 п.17–20: while an island off the schedule goes on,
	// one merged within its 2 hours runs from now; the first later one today
	// is counted from the charge now; the rest, today and on, by the plan,
	// which waits for the grid from the next hour.
	next, offSched, firstLater := true, false, true
	off := live.Online && offgridModeOff(live.Mode)
	day := func(t time.Time) string { return t.In(env.loc).Format("2006-01-02") }
	for i := range out.Reserves {
		r := &out.Reserves[i]
		if !r.End.After(env.now) || r.GridBack != nil {
			continue
		}
		o := offgridAdviceOutage{Start: r.Start, End: r.End, Kind: r.Kind, Reserve: r, SocPct: liveSoc, inIsland: live.Online && live.Mode == "island"}
		start := r.Start
		unsched := off && unscheduledFor(*r, live)
		switch {
		case next && unsched && r.Start.Before(env.now.Add(unscheduledCard)):
			o.Final, o.Merged, start = true, true, env.now
			offSched = true
		// §14.13: with the grid on an incomer the row goes by the plan.
		case (next || offSched) && unsched && firstLater && day(r.Start) == day(env.now) && !(live.GridOnInput && r.PlanSocStartPct != nil):
			o.FromNow, start = true, env.now
			offSched, firstLater = true, false
		case next && !unsched && (off || !start.After(env.now)):
			o.Final, start = true, env.now
		case r.PlanSocStartPct != nil:
			o.SocPct = *r.PlanSocStartPct
			first := firstLater && day(r.Start) == day(env.now)
			firstLater = false
			if unsched || offSched {
				offSched = true
				at := env.start.Add(time.Hour)
				o.PlanGridFrom = &at
				if live.GridOnInput && first {
					o.IfBack = true
					o.StayUntil = offgrid.LastsUntil(offgrid.HoursOf(env.now, o.End, d.marginLoads(env, m)), liveSoc, adviceParams(env, d.settings))
				}
			}
		case !next || unsched:
			// Past the plan's reach the charge at its start is unknown.
			continue
		}
		next = false
		h.adviseOutage(ctx, env, d, m, &o, start, device)
		out.Outages = append(out.Outages, o)
	}
	if len(out.Outages) > 0 {
		out.Outage = &out.Outages[0]
	}
	return out
}

// adviseOutage fills the advice for one outage from start (§6.2–§6.4,
// §10.5): the three variants, until when the island lasts with the
// margin and without, and the charge after it.
func (h *Handlers) adviseOutage(ctx context.Context, env *dispatchEnv, d *offgridData, m dispatch.Model, o *offgridAdviceOutage, start time.Time, device func(from, to time.Time) bool) {
	hours := offgrid.HoursOf(start, o.End, d.marginLoads(env, m))
	sunny := offgrid.HoursOf(start, o.End, d.forecastLoads(env, m))
	need, sun, forecast := 0.0, 0.0, 0.0
	for k, hr := range hours {
		need += math.Max(0, hr.LoadKw-hr.PVKw) * hr.Fraction
		sun += math.Min(hr.LoadKw, hr.PVKw) * hr.Fraction
		forecast += math.Min(sunny[k].LoadKw, sunny[k].PVKw) * sunny[k].Fraction
	}
	o.SunKwh, o.ForecastSunKwh = round1(sun), round1(forecast)
	o.SunLabel = sunLabel(sun, d.sunBasis(env, start, o.End), d.settings)
	p := adviceParams(env, d.settings)
	// §13 п.11, §14.10 п.61: a row from the charge now goes on the island
	// under way too — «Генератор одразу» has its 3 short stops.
	p.InIsland = (o.Final || o.FromNow) && o.inIsland
	o.DeepFloorPct, o.RestartMinPct, o.DeepAvailable = d.settings.FloorAllowedPct, islandStartMinSocPct, env.deepReady
	o.Deep = env.deepReady && deepAt(m.Deep, o.Start, o.End)
	o.DeepPending = o.Deep && device != nil && !device(o.Start, o.End)
	// An island off the schedule takes no permission from the plan: the
	// IoT2050 gives one only to a grid gone within 30 min of its window,
	// else by the PIN on its console (offgrid island spec §5.2;
	// ems_offgrid_block_ui.md §14.10 п.63).
	if o.Merged || o.FromNow {
		o.Deep, o.DeepPending, o.DeepAvailable = false, false, false
	}
	usual := p
	if o.Deep && !o.DeepPending {
		p.FloorPct = d.settings.FloorAllowedPct
		o.FloorUntil = offgrid.LastsUntil(hours, o.SocPct, usual)
	}
	p.RechargeUahPerKwh, o.Estimated = h.recharge(ctx, env, o.End, need)
	o.Recharge = math.Round(p.RechargeUahPerKwh*100) / 100
	// §14.10 п.94: a permission that does not see it to the grid leaves the
	// variants as they are without it.
	adviceP := p
	if o.Deep && !o.DeepPending && offgrid.LastsUntil(hours, o.SocPct, p) != nil {
		adviceP = usual
		adviceP.RechargeUahPerKwh = p.RechargeUahPerKwh
	}
	o.Advice = offgrid.Advise(hours, o.SocPct, adviceP)
	if o.FromNow {
		o.StartSocPct = socAtStart(env, d, m, o.Start, o.SocPct, usual)
	}
	for _, v := range o.Advice.Variants {
		if v.ID == offgrid.VariantIsland {
			o.EndSocPct = v.EndSoc
		}
	}
	if o.LastsUntil = offgrid.LastsUntil(hours, o.SocPct, p); o.LastsUntil != nil {
		by := o.LastsUntil.Add(-14 * time.Minute)
		o.StartGeneratorBy = &by
		o.PlainUntil = offgrid.LastsUntil(offgrid.Plain(hours, p), o.SocPct, p)
		if env.deepReady && (!o.Deep || o.DeepPending) {
			deep := p
			deep.FloorPct = d.settings.FloorAllowedPct
			o.DeepUntil = offgrid.LastsUntil(hours, o.SocPct, deep)
			if o.DeepLasts = o.DeepUntil == nil; o.DeepLasts {
				o.DeepUntil = offgrid.LastsUntil(offgrid.Beyond(hours, o.End), o.SocPct, deep)
			}
		}
		o.ForecastUntil = offgrid.LastsUntil(sunny, o.SocPct, p)
		// §13 п.36: the time without any sun, a field of the row's fold.
		bare := offgrid.HoursOf(start, o.End, d.loadsWith(env, m, func(time.Time) float64 { return 0 }))
		if t := offgrid.LastsUntil(bare, o.SocPct, p); t != nil && t.Sub(*o.LastsUntil).Abs() > 10*time.Minute {
			o.NoSunUntil = t
		}
	} else if o.Deep && !o.DeepPending {
		o.ChargeUntil = offgrid.LastsUntil(offgrid.Beyond(hours, o.End), o.SocPct, p)
	}
}

// socAtStart is the charge at the outage's start with the island going on
// from now, the margin in; nil when it reaches the floor before (§13.1 п.21).
func socAtStart(env *dispatchEnv, d *offgridData, m dispatch.Model, at time.Time, socPct float64, p offgrid.AdviceParams) *float64 {
	if p.CapacityKwh <= 0 || !at.After(env.now) {
		return nil
	}
	if offgrid.LastsUntil(offgrid.HoursOf(env.now, at, d.marginLoads(env, m)), socPct, p) != nil {
		return nil
	}
	eta := p.Eta
	if eta <= 0 || eta > 1 {
		eta = 1
	}
	e := socPct / 100 * p.CapacityKwh
	for _, h := range offgrid.HoursOf(env.now, at, d.marginLoads(env, m)) {
		e -= math.Max(0, h.LoadKw-h.PVKw) * h.Fraction / eta
	}
	v := e / p.CapacityKwh * 100
	return &v
}

// deepDevice says whether the IoT2050 holds the deep floor for an
// outage: a window of the newest manifest it applied
// (ems_offgrid_block_ui.md §8.6 п. 3). nil without the store: nothing to
// ask, nothing held back.
func (h *Handlers) deepDevice(ctx context.Context, siteID string) func(from, to time.Time) bool {
	if h.edge.Pool == nil {
		return nil
	}
	var ws []dispatch.DeepWindow
	st, err := storage.GetEdgeSiteStatus(ctx, h.edge.Pool, siteID, true)
	if err == nil && !st.ManifestAppliedAt.IsZero() {
		var doc struct {
			Offgrid *struct {
				DeepDischarge []struct {
					From  time.Time `json:"from"`
					Until time.Time `json:"until"`
				} `json:"deep_discharge"`
			} `json:"offgrid"`
		}
		if json.Unmarshal(st.ManifestPayload, &doc) == nil && doc.Offgrid != nil {
			for _, w := range doc.Offgrid.DeepDischarge {
				ws = append(ws, dispatch.DeepWindow{Start: w.From, End: w.Until})
			}
		}
	}
	return func(from, to time.Time) bool { return deepAt(ws, from, to) }
}

// nextReserve is the first outage not over yet.
func nextReserve(rs []offgrid.Reserve, now time.Time) *offgrid.Reserve {
	for i := range rs {
		if rs[i].End.After(now) {
			return &rs[i]
		}
	}
	return nil
}

// planSocs puts the plan's own charge at each outage's start and end on
// its reserve, and the load it leaves uncovered there (§10.4): the
// block then says what the chart shows.
func planSocs(rs []offgrid.Reserve, env *dispatchEnv, res dispatch.Result) {
	for k := range rs {
		r := &rs[k]
		first := int(math.Floor(r.Start.Sub(env.start).Hours()))
		last := int(math.Ceil(r.End.Sub(env.start).Hours())) - 1
		if first >= 0 && first < len(res.Hours) && res.Hours[first].Before != nil {
			r.PlanSocStartPct = f64p(round1(*res.Hours[first].Before))
		}
		if last >= 0 && last < len(res.Hours) && res.Hours[last].Soc != nil {
			r.PlanSocEndPct = f64p(round1(*res.Hours[last].Soc))
		}
		unserved, known := 0.0, false
		for i := max(0, first); i <= last && i < len(res.Hours); i++ {
			if u := res.Hours[i].Unserved; u != nil {
				unserved, known = unserved+*u, true
			}
		}
		if known && unserved > 0.05 {
			r.PlanUnservedKwh = f64p(round1(unserved))
		}
	}
}

// offgridAdvice handles GET /api/v1/offgrid/advice?site_id=.
func (h *Handlers) offgridAdvice(w http.ResponseWriter, r *http.Request) {
	siteID, ok := h.requireEdge(w, r, http.MethodGet)
	if !ok {
		return
	}
	ctx := r.Context()
	env, err := h.loadDispatchEnv(ctx, siteID)
	if err != nil {
		h.edge.Log.Error("offgrid_advice_env", "site_id", siteID, "err", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	m, _, err := h.appliedModel(ctx, env)
	if err != nil {
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	d := env.offgrid
	if d == nil {
		settings, _ := h.loadEdgeSiteSettings(ctx, siteID)
		if d, err = h.loadOffgrid(ctx, env, settings); err != nil {
			h.edge.Log.Error("offgrid_advice_data", "site_id", siteID, "err", err)
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
	}
	res, err := simulateEnv(env, m)
	if err != nil {
		h.edge.Log.Warn("offgrid_advice_plan", "site_id", siteID, "err", err)
	}
	resp := offgridAdviceResp{SiteID: siteID, Now: env.now, Timezone: env.tz, Live: h.offgridLiveState(ctx, siteID, env.now), PvAlarm: env.pvAlarm}
	plan := h.offgridPlanOf(ctx, env, d, m, res, resp.Live, h.deepDevice(ctx, siteID))
	resp.Outage, resp.Outages = plan.Outage, plan.Outages
	p := adviceParams(env, d.settings)
	at := d.marginLoads(env, m)
	off := resp.Live.Online && offgridModeOff(resp.Live.Mode)
	reserves := plan.Reserves
	next := nextReserve(reserves, env.now)
	liveSoc := 0.0
	if resp.Live.SocPct != nil {
		liveSoc = *resp.Live.SocPct
	}
	final := resp.Outage != nil && resp.Outage.Final
	if off && !final {
		// Off the grid with nothing on the schedule: how long is unknown.
		p.InIsland = resp.Live.Mode == "island"
		resp.UnscheduledSource = hoursSource(env, d, m, env.now, env.now.Add(4*time.Hour))
		for _, hrs := range []int{1, 2, 4} {
			end := env.now.Add(time.Duration(hrs) * time.Hour)
			hours := offgrid.HoursOf(env.now, end, at)
			var estimated bool
			p.RechargeUahPerKwh, estimated = h.recharge(ctx, env, end, float64(hrs)*100)
			resp.Unscheduled = append(resp.Unscheduled, offgridUnscheduled{
				Hours: hrs, Advice: offgrid.Advise(hours, liveSoc, p), RechargeUahPerKwh: p.RechargeUahPerKwh, RechargeEstimated: estimated,
			})
		}
	}
	// The desk's line names the island's power even with no outage ahead
	// (§10.1, state 1).
	if resp.Live.Online {
		dis, pv, load := env.site.DischargeKw, 0.0, 0.0
		if v := resp.Live.DischargeMaxKw; v != nil {
			dis = *v
		}
		if v := resp.Live.PVKw; v != nil {
			pv = *v
		}
		if v := resp.Live.LoadKw; v != nil {
			load = *v
		}
		avail := offgrid.AvailableNow(env.now, liveSoc, dis, pv, load, offgrid.HoursOf(env.now, env.start.Add(dispatchFutureHours*time.Hour), at), p)
		// In an outage on the schedule: the load the charge lasts to its
		// end at (§10.5 п. 7).
		if off && final {
			end := resp.Outage.End
			avail.HoldKw = offgrid.HoldKw(env.now, end, liveSoc, offgrid.HoursOf(env.now, end, at), p)
			avail.HoldUntil = &end
		}
		resp.Available = &avail
	}
	if off && resp.Live.Mode == "generator" && resp.Live.GenKw != nil {
		t := env.site.Tariffs
		extra := offgridDefaultExtraLPerKwh
		if t.FuelMethod() == economics.GenFuelPerKwh && t.GenFuelConsumptionLPerKwh > 0 {
			extra = t.GenFuelConsumptionLPerKwh
		}
		vat := 1.0
		if t.IncludeVat {
			vat += t.VatRate
		}
		// §13.1 п.26: off the schedule on 2 hours, as the island's advice;
		// to the end of an outage on the schedule that starts before.
		end := env.now.Add(unscheduledCard)
		if next != nil && next.Start.Before(end) {
			end = next.End
		}
		p.RechargeUahPerKwh, _ = h.recharge(ctx, env, end, 500)
		hint := offgrid.GenCharge(*resp.Live.GenKw, p, d.settings.GeneratorTargetKw, t.GenFuelPriceUahPerL, vat, extra,
			gridInTime(env, reserves, end, liveSoc))
		resp.GenCharge = &hint
	}
	writeJSON(w, http.StatusOK, resp)
}

// gridInTime: after the grid comes back at end, can it fill the battery
// to the next outage's target before that outage starts (§7)?
func gridInTime(env *dispatchEnv, reserves []offgrid.Reserve, end time.Time, socPct float64) bool {
	for _, r := range reserves {
		if !r.Start.After(end) {
			continue
		}
		need := (r.TargetPct - socPct) / 100 * env.site.CapacityKwh
		if need <= 0 {
			return true
		}
		return r.Start.Sub(end).Hours()*env.site.ChargeKw*env.site.Eta() >= need
	}
	return true
}

type offgridOutagesResp struct {
	SiteID         string           `json:"site_id"`
	From           string           `json:"from"`
	To             string           `json:"to"`
	Timezone       string           `json:"timezone"`
	Records        []offgrid.Record `json:"records"`
	Summary        offgrid.Summary  `json:"summary"`
	ErrorMarginPct float64          `json:"error_margin_pct"`
}

// offgridOutages handles GET /api/v1/offgrid/outages?site_id=&from=&to=
// (local dates, to exclusive; the month so far by default): plan against
// fact for each outage (§9).
func (h *Handlers) offgridOutages(w http.ResponseWriter, r *http.Request) {
	siteID, ok := h.requireEdge(w, r, http.MethodGet)
	if !ok {
		return
	}
	ctx := r.Context()
	env, err := h.loadDispatchEnv(ctx, siteID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	now := env.now.In(env.loc)
	from := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, env.loc)
	to := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, env.loc).AddDate(0, 0, 1)
	q := r.URL.Query()
	if v := q.Get("from"); v != "" {
		if from, err = time.ParseInLocation("2006-01-02", v, env.loc); err != nil {
			http.Error(w, "from: YYYY-MM-DD", http.StatusBadRequest)
			return
		}
	}
	if v := q.Get("to"); v != "" {
		if to, err = time.ParseInLocation("2006-01-02", v, env.loc); err != nil {
			http.Error(w, "to: YYYY-MM-DD", http.StatusBadRequest)
			return
		}
	}
	if !to.After(from) || to.Sub(from) > 93*24*time.Hour {
		http.Error(w, "the period must be 1…93 days", http.StatusBadRequest)
		return
	}
	settings, _ := h.loadEdgeSiteSettings(ctx, siteID)
	o := settings.offgrid()
	var scheduled []offgrid.Outage
	if h.outages != nil {
		ivs, err := h.outages.Intervals(ctx, siteID, from.UTC(), to.UTC())
		if err != nil {
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
		for _, iv := range ivs {
			scheduled = append(scheduled, offgrid.Outage{Start: iv.Start, End: iv.End, Kind: string(iv.Kind)})
		}
		scheduled = offgrid.MergeOutages(scheduled)
	}
	rows, err := storage.GetEconomicsHourly(ctx, h.edge.Pool, siteID, from.UTC(), to.UTC())
	if err != nil {
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].HourStart.Before(rows[j].HourStart) })
	hourTS := make([]time.Time, len(rows))
	for i, r := range rows {
		hourTS[i] = r.HourStart.UTC()
	}
	runs, err := storage.DispatchRunsBetween(ctx, h.edge.Pool, siteID, from.UTC(), to.UTC())
	if err != nil {
		h.edge.Log.Warn("offgrid_outages_runs", "site_id", siteID, "err", err)
	}
	plans := plansInForce(runs, hourTS)
	p := adviceParams(env, o)
	buys := make([]float64, 0, len(rows))
	hours := make([]offgrid.FactHour, 0, len(rows))
	for _, r := range rows {
		g := r.Gen
		fh := offgrid.FactHour{
			TS: r.HourStart.UTC(), MinGenerator: g.MinutesGenerator, MinIsland: g.MinutesIsland, MinBlackout: g.MinutesBlackout,
			MinTransition: g.MinutesTransition, GenKwh: g.GenKwh, FuelL: g.FuelL, FuelUah: g.FuelCost,
			LoadKwh: g.LoadOffgrid, EssKwh: g.EssToLoadOffgrid, PVKwh: g.PVToLoadOffgrid + g.PVToEssOffgrid,
			BuyUahPerKwh: r.ImportPrice,
		}
		if pl, ok := plans[fh.TS]; ok {
			v := pl.LoadKw
			fh.PlanLoadKw = &v
		}
		if r.EssRemainingKwhStart != nil && env.site.CapacityKwh > 0 {
			v := *r.EssRemainingKwhStart / env.site.CapacityKwh * 100
			fh.SocStartPct = &v
		}
		if r.ImportPrice > 0 {
			buys = append(buys, r.ImportPrice)
		}
		hours = append(hours, fh)
	}
	p.RechargeUahPerKwh = offgrid.RechargePrice(buys, 500, env.site.ChargeKw, env.site.Tariffs.RoundtripEfficiency, env.site.Tariffs.DegradationUahPerKwh)
	recs, sum := offgrid.Records(scheduled, hours, p, o.ErrorMarginPct)
	if recs == nil {
		recs = []offgrid.Record{}
	}
	writeJSON(w, http.StatusOK, offgridOutagesResp{
		SiteID: siteID, From: from.Format("2006-01-02"), To: to.Format("2006-01-02"), Timezone: env.tz,
		Records: recs, Summary: sum, ErrorMarginPct: offgrid.MarginFromFact(sum, o.ErrorMarginPct),
	})
}
