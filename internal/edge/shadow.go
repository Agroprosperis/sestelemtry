package edge

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// deadbandKw absorbs SmartLogger power noise so the virtual command
// does not chatter around zero.
const deadbandKw = 2.0

// Decision is one shadow-engine verdict for one tick: what the EMS
// would have written to the SmartLogger, plus why. Nothing is ever
// written in this build — the outputs are logged and uplinked only.
type Decision struct {
	TS           time.Time
	Mode         Mode
	Preset       string
	StateMachine string
	PlanSource   string // manifest | fallback | config | fallback_reserve
	DataQuality  string
	// FallbackWhy is why the reserve is kept without a plan
	// (ems_planner_offgrid.md §2.10 rule 5); "" otherwise.
	FallbackWhy string

	// Inputs snapshot.
	SocPercent  *float64
	PVPowerKw   *float64
	ESSPowerKw  *float64
	GridPowerKw *float64
	LoadPowerKw *float64
	PBessPlanKw *float64
	// PBessPlanLoadKw/PBessPlanExportKw: a plan discharge's parts, for the
	// load and for sale (ems_planner_offgrid.md §2.9).
	PBessPlanLoadKw   *float64
	PBessPlanExportKw *float64

	// Outputs (virtual commands).
	PBessVirtualKw    float64 // + discharge / − charge, kW
	PPVLimitVirtualKw float64 // PV active power limit, kW
	// The PCC regulator's mean of 40505 and its step reason (§5.4.1).
	PCCAvgKw *float64
	PCCStep  string

	// Journal (ems_sl_write_cutover.md §8): write_enabled is the device
	// flag. While it is off the readback is whatever else writes the
	// logger (Encombi); while it is on the service fills the write
	// fields with what actually went out and what the logger accepted.
	WriteEnabled  bool
	Readback40381 *float64
	Readback40378 *float64
	MeterPowerKw  *float64

	ManualCommandID  string
	ManualType       string
	ManualTargetPct  float64 // the level of a «target» block
	WriteState       WriteState
	WriteReason      string
	CommandESSKw     *float64 // 40381 after the write-side clamps
	CommandPVLimitKw *float64 // 40378 after the write-side clamps
	Written40381     *float64
	Written40378     *float64
	WriteClamps      []string

	ReasonCode string
	Rationale  string
	// Clamps lists every safety clamp applied to the desired power, in
	// application order (diagnostics spec §3.2 outputs.clamps[]).
	Clamps []string

	Degraded bool
	Anomaly  bool

	// Supply is the status line at this tick; nil while encombi is off.
	Supply *SupplyStatus
}

// Record renders the canonical MVP §9.3 control record — the exact
// document persisted in the black box and shipped as control_records[].
func (d Decision) Record(siteID string) map[string]any {
	inputs := map[string]any{"data_quality": d.DataQuality}
	putF := func(m map[string]any, k string, v *float64) {
		if v != nil {
			m[k] = round1(*v)
		}
	}
	putF(inputs, "soc_percent", d.SocPercent)
	putF(inputs, "pv_power_kw", d.PVPowerKw)
	putF(inputs, "ess_power_kw", d.ESSPowerKw)
	putF(inputs, "grid_power_kw", d.GridPowerKw)
	putF(inputs, "load_power_kw", d.LoadPowerKw)
	putF(inputs, "p_bess_plan_kw", d.PBessPlanKw)
	putF(inputs, "p_bess_plan_load_kw", d.PBessPlanLoadKw)
	putF(inputs, "p_bess_plan_export_kw", d.PBessPlanExportKw)
	putF(inputs, "meter_active_power_kw", d.MeterPowerKw)
	if d.ManualCommandID != "" {
		inputs["manual_command_id"] = d.ManualCommandID
	}
	if d.Supply != nil {
		inputs["supply_mode"] = d.Supply.Mode
		inputs["cabinet_switch"] = d.Supply.Switch
		if d.Supply.DIBits != nil {
			inputs["encombi_di_bits"] = *d.Supply.DIBits
		}
		putF(inputs, "gen_power_kw", d.Supply.GenPowerKw)
	}

	clamps := d.Clamps
	if clamps == nil {
		clamps = []string{}
	}
	outputs := map[string]any{
		"p_bess_virtual_kw":     round1(d.PBessVirtualKw),
		"p_pv_limit_virtual_kw": round1(d.PPVLimitVirtualKw),
		"would_write_40381":     round1(d.PBessVirtualKw),
		"would_write_40378":     round1(d.PPVLimitVirtualKw),
		"written_40381":         nil,
		"written_40378":         nil,
		"clamps":                clamps,
	}
	putF(outputs, "written_40381", d.Written40381)
	putF(outputs, "written_40378", d.Written40378)
	putF(outputs, "command_40381", d.CommandESSKw)
	putF(outputs, "command_40378", d.CommandPVLimitKw)
	if d.WriteState != "" {
		outputs["write_state"] = d.WriteState
		outputs["write_reason"] = d.WriteReason
		wc := d.WriteClamps
		if wc == nil {
			wc = []string{}
		}
		outputs["write_clamps"] = wc
	}
	putF(outputs, "pcc_avg_kw", d.PCCAvgKw)
	if d.PCCStep != "" {
		outputs["pcc_step"] = d.PCCStep
	}
	putF(outputs, "readback_40381", d.Readback40381)
	putF(outputs, "readback_40378", d.Readback40378)
	return map[string]any{
		"site_id":       siteID,
		"ts":            d.TS.UTC().Format(time.RFC3339),
		"mode":          string(d.Mode),
		"preset":        d.Preset,
		"state_machine": d.StateMachine,
		"plan_source":   d.PlanSource,
		"write_enabled": d.WriteEnabled,
		"inputs":        inputs,
		"outputs":       outputs,
		"reason_code":   d.ReasonCode,
		"rationale":     d.Rationale,
	}
}

// engineParams are the effective control parameters after merging the
// site config with the active manifest (manifest wins where set).
type engineParams struct {
	preset     string
	planSource string
	plan       *Plan
	socMinPct  float64
	socMaxPct  float64
	// Policy power limits (diagnostics spec §4.1): the manifest carries
	// the passport / admin «Обмеження» ladder resolved by the cloud.
	// 0 = no policy known (no manifest yet) — then only the dynamic SL
	// registers 40490/40492 cap the power and SHADOW_ANOMALY is muted.
	// Never sourced from the device YAML (the «324» incident).
	chargeMaxKw    float64
	dischargeMaxKw float64
	pvRatedKw      float64
	targetImportKw float64
	exportAllowed  bool

	// manual is the operator block in force; importCapKw is set by a
	// «cap» block.
	manual      *ManualCommand
	importCapKw float64
	capacityKwh float64
	// pcc regulates «cover» and «solar» on the PCC (§5.4.1); nil = the
	// formula alone (replay). regulated: it set this second's command,
	// so the PCC itself keeps off export and grid charge, not the node
	// balance the regulator replaces.
	pcc       *pccRegulator
	regulated bool

	// §2.10 rule 5: fallbackOn — the site is in «Auto з відключеннями»
	// and the edge's parameter is on; fallback — why there is no plan to
	// go by this second, "" while there is one.
	fallbackOn        bool
	fallback          string
	fallbackTargetPct float64
	importLimitKw     float64
}

// PlanSourceFallbackReserve: no plan to go by, the reserve is kept
// (ems_planner_offgrid.md §2.10 rule 5).
const PlanSourceFallbackReserve = "fallback_reserve"

// fallbackTaperPct: the charge slows over the last points to the
// reserve, so it does not flap at the edge.
const fallbackTaperPct = 2.0

func resolveParams(now time.Time, m *Manifest, cfg *Config) engineParams {
	p := engineParams{
		preset:         cfg.Control.Preset,
		planSource:     "config",
		socMinPct:      cfg.Limits.Bess.SocMinEconomicPct,
		socMaxPct:      cfg.Limits.Bess.SocMaxEconomicPct,
		pvRatedKw:      cfg.Limits.PV.RatedKw,
		targetImportKw: cfg.Limits.Grid.TargetImportKw,
		importLimitKw:  cfg.Limits.Grid.ImportLimitKw,

		fallbackTargetPct: cfg.Control.PlanFallbackTargetPct,
	}
	if m == nil {
		return p
	}
	p.fallbackOn = cfg.Control.PlanFallbackEnabled && m.Offgrid != nil && m.Offgrid.Auto
	if m.GridLimits.ImportLimitKw > 0 {
		p.importLimitKw = m.GridLimits.ImportLimitKw
	}
	// Policy power limits come only from the manifest (§4.1) and stay
	// in force even when it expires: the passport ladder does not
	// become invalid with the plan window, and a stale cap is safer
	// than none.
	if m.Limits.EssChargeMaxKw > 0 {
		p.chargeMaxKw = m.Limits.EssChargeMaxKw
	}
	if m.Limits.EssDischargeMaxKw > 0 {
		p.dischargeMaxKw = m.Limits.EssDischargeMaxKw
	}
	if !m.ActiveAt(now) {
		// Expired manifest → safe fallback (spec: self_consumption_safe,
		// no arbitrage, no grid charge). Site limits stay in force.
		p.preset = FallbackPreset
		p.planSource = "fallback"
		if p.fallbackOn {
			p.fallback = "manifest не чинний"
		}
		return p
	}
	p.planSource = "manifest"
	if m.Preset != "" {
		p.preset = m.Preset
	}
	p.plan = m.Plan
	p.exportAllowed = m.ExportAllowed
	if m.SocPolicy.MinEconomicPct > 0 {
		p.socMinPct = m.SocPolicy.MinEconomicPct
	}
	if m.SocPolicy.MaxEconomicPct > 0 {
		p.socMaxPct = m.SocPolicy.MaxEconomicPct
	}
	if m.GridLimits.PvRatedKw > 0 {
		p.pvRatedKw = m.GridLimits.PvRatedKw
	}
	if m.GridLimits.TargetImportKw > 0 {
		p.targetImportKw = m.GridLimits.TargetImportKw
	}
	if c := m.ManualAt(now); c != nil {
		p.manual = c
		switch c.Type {
		case ManualExport:
			// Selling through the PCC is the block's very purpose; the
			// export ceiling still applies on the write side.
			p.exportAllowed = true
		case ManualCap:
			p.importCapKw = c.Value
		}
	}
	return p
}

// Decide computes the virtual dispatch for one tick. Pure function of
// (tick, manifest, config): replay and live shadow share it verbatim.
// Returned events (anomaly/degradation) still need service-side
// deduplication before hitting the black box.
func Decide(t Tick, m *Manifest, cfg *Config) (Decision, []Event) {
	return decide(t, m, cfg, nil)
}

// decide is Decide with the live loop's PCC regulator (§5.4.1).
func decide(t Tick, m *Manifest, cfg *Config, pcc *pccRegulator) (Decision, []Event) {
	return decideLive(t, m, cfg, pcc, 0)
}

// decideLive is decide with the cloud silent this long (§2.10 rule 5).
func decideLive(t Tick, m *Manifest, cfg *Config, pcc *pccRegulator, silent time.Duration) (Decision, []Event) {
	params := resolveParams(t.TS, m, cfg)
	params.fallback = planFallback(t, params, cfg, silent)
	if pcc != nil {
		pcc.cfg = pccConfig(cfg.Control, m)
	}
	params.pcc = pcc
	params.capacityKwh = cfg.Limits.Bess.PassportKwh
	if v, ok := t.Values["ess_rated_kwh"]; ok && v > 0 {
		params.capacityKwh = v
	}

	d := Decision{
		TS:           t.TS,
		Mode:         cfg.Control.Mode,
		Preset:       params.preset,
		StateMachine: "ADVISOR",
		PlanSource:   params.planSource,
		DataQuality:  t.DataQuality,
		SocPercent:   t.SocPercent,
		PVPowerKw:    t.PVPowerKw,
		ESSPowerKw:   t.ESSPowerKw,
		GridPowerKw:  t.GridPowerKw,
		LoadPowerKw:  t.LoadPowerKw,
		WriteEnabled: false,
	}
	if params.manual != nil {
		d.ManualCommandID, d.ManualType = params.manual.ID, params.manual.Type
		if params.manual.Type == ManualTarget {
			d.ManualTargetPct = params.manual.Value
		}
	}
	if v, ok := t.Values["ess_active_power_adjustment_kw"]; ok {
		d.Readback40381 = f64ptr(v)
	}
	if v, ok := t.Values["pv_active_power_adjustment_kw"]; ok {
		d.Readback40378 = f64ptr(v)
	}
	if v, ok := t.Values["meter_active_power_kw"]; ok {
		d.MeterPowerKw = f64ptr(v)
	}
	var events []Event

	// Desired power before safety clamps. Blocking checks in spec
	// order (§4): data_fault → sl_alarm → pcs_shutdown.
	desired := 0.0
	switch {
	case t.DataQuality == QualityFault:
		d.ReasonCode = "data_fault"
		d.Rationale = "телеметрія несвіжа або відсутня — утримання 0"
		d.Degraded = true
	case t.SLAlarmActive():
		words, _ := t.SLAlarmWords()
		hex := slAlarmHex(words)
		d.ReasonCode = "sl_alarm"
		d.Rationale = "аларм SmartLogger [" + strings.Join(hex, " ") + "] — команда УЗЕ заблокована"
		d.Degraded = true
		// The message carries the word set, so the service dedup
		// (code+message, 5 min) re-fires when the set changes.
		events = append(events, Event{
			TS: t.TS, Severity: SevAlarm, Code: EvSLAlarm,
			Message: "SmartLogger alarm words: " + strings.Join(hex, " "),
			Context: map[string]any{"words": hex},
		})
	case t.PCSShutdown != nil && *t.PCSShutdown:
		d.ReasonCode = "pcs_shutdown"
		d.Rationale = "PCS вимкнено (40540) — команда УЗЕ заблокована"
		d.Degraded = true
	default:
		desired = desiredPower(t, params, &d)
	}
	if params.pcc != nil && d.PCCStep == "" {
		// Not regulated this second: the next block starts afresh.
		params.pcc.reset()
	}
	params.regulated = d.PCCStep != ""

	// SHADOW_ANOMALY versus the POLICY limit (§4.1) — never the device
	// YAML. No known policy (no manifest yet) → do not raise at all.
	if policyKw := math.Max(params.chargeMaxKw, params.dischargeMaxKw); policyKw > 0 && math.Abs(desired) > policyKw*1.5 {
		d.Anomaly = true
		events = append(events, Event{
			TS: t.TS, Severity: SevWarning, Code: EvShadowAnomaly,
			Message: fmt.Sprintf("virtual command %.1f kW exceeds 1.5x policy limit %.1f kW", desired, policyKw),
			Context: map[string]any{"reason_code": d.ReasonCode},
		})
	}

	// Safety clamps; each applied clamp is recorded.
	var clamps []string
	desired = clampBess(t, params, desired, &clamps)
	d.Clamps = clamps

	d.PBessVirtualKw = round1(desired)
	d.PPVLimitVirtualKw = round1(params.pvRatedKw)
	if params.pcc != nil && d.PCCStep != "" {
		params.pcc.commit(d.PBessVirtualKw)
	}

	if len(clamps) > 0 {
		d.Degraded = true
		d.Rationale = d.Rationale + "; обмежено: " + strings.Join(clamps, ", ")
	}
	if d.Degraded && d.ReasonCode != "data_fault" && d.ReasonCode != "sl_alarm" && d.ReasonCode != "pcs_shutdown" {
		events = append(events, Event{
			TS: t.TS, Severity: SevWarning, Code: EvDispatchDegrade,
			Message: "virtual dispatch clamped: " + strings.Join(clamps, ", "),
			Context: map[string]any{"reason_code": d.ReasonCode},
		})
	}
	if params.manual != nil && len(clamps) > 0 {
		events = append(events, Event{
			TS: t.TS, Severity: SevWarning, Code: EvManualClamped,
			Message: fmt.Sprintf("ручну команду %s обрізано: %s", params.manual.ID, strings.Join(clamps, ", ")),
			Context: map[string]any{"command_id": params.manual.ID, "type": params.manual.Type},
		})
	}
	return d, events
}

// setpoint is one source's proposed command before the clamp chain.
// After PR #5 a live manual command becomes the first source.
type setpoint struct {
	kw        float64
	planKw    *float64
	reason    string
	rationale string
}

func applySetpoint(d *Decision, s setpoint) {
	d.ReasonCode = s.reason
	d.Rationale = s.rationale
	if s.planKw != nil {
		d.PBessPlanKw = s.planKw
	}
}

// planFallback is why §2.10 rule 5 keeps the reserve this second: the
// manifest not in force, the cloud silent too long, no plan for the
// hour; "" while there is a plan or the operator's block to go by.
func planFallback(t Tick, params engineParams, cfg *Config, silent time.Duration) string {
	switch {
	case !params.fallbackOn || params.manual != nil:
		return ""
	case params.fallback != "":
		return params.fallback
	case silent >= cfg.Control.PlanFallbackAfter:
		return fmt.Sprintf("немає зв'язку з хмарою %.0f хв", silent.Minutes())
	case params.preset == PresetEconomicArbitrage && params.plan.IntervalAt(t.TS) == nil:
		return "плану на цю годину немає"
	}
	return ""
}

// fallbackSetpoint is §2.10 rule 5: on the grid the battery charges at
// the most allowed, within the import limit, to the reserve, then holds;
// it never discharges, to the grid or to the load.
func fallbackSetpoint(t Tick, params engineParams) setpoint {
	why, target := params.fallback, params.fallbackTargetPct
	s := setpoint{reason: "plan_fallback_reserve"}
	if t.SocPercent == nil || t.PVPowerKw == nil || t.LoadPowerKw == nil {
		s.rationale = "плану немає (" + why + ") — немає даних: утримання 0"
		return s
	}
	soc := *t.SocPercent
	if soc >= target {
		s.rationale = fmt.Sprintf("плану немає (%s) — тримаю резерв %.0f %%: заряд %.1f %%, утримання", why, target, soc)
		return s
	}
	kw := params.chargeMaxKw
	if t.ESSChargeMaxKw != nil && *t.ESSChargeMaxKw > 0 && (kw <= 0 || *t.ESSChargeMaxKw < kw) {
		kw = *t.ESSChargeMaxKw
	}
	kw *= math.Min(1, (target-soc)/fallbackTaperPct)
	s.kw = -kw
	s.rationale = fmt.Sprintf("плану немає (%s) — заряд до резерву %.0f %%: %.1f кВт", why, target, kw)
	return s
}

// desiredPower picks the first applicable setpoint source, then
// returns its kW: the operator's block, the plan, self-consumption.
func desiredPower(t Tick, params engineParams, d *Decision) float64 {
	if params.manual != nil {
		if s, ok := manualSetpoint(t, *params.manual, params.capacityKwh, params.chargeMaxKw); ok {
			if c := *params.manual; params.pcc != nil && (c.Type == ManualCover || c.Type == ManualSolar) && t.PVPowerKw != nil && t.LoadPowerKw != nil {
				s = regulatedSetpoint(t, params, c, s, d)
			}
			applySetpoint(d, s)
			return s.kw
		}
	}
	if params.fallback != "" {
		s := fallbackSetpoint(t, params)
		d.PlanSource, d.FallbackWhy = PlanSourceFallbackReserve, params.fallback
		applySetpoint(d, s)
		return s.kw
	}
	if params.preset == PresetEconomicArbitrage {
		if s, ok := planSetpoint(t, params, d); ok {
			applySetpoint(d, s)
			return s.kw
		}
		s := selfConsumptionSetpoint(t)
		s.reason = "no_plan_" + s.reason
		s.rationale = "план відсутній — " + s.rationale
		applySetpoint(d, s)
		return s.kw
	}
	s := selfConsumptionSetpoint(t)
	applySetpoint(d, s)
	return s.kw
}

const offgridHoldRationale = "рядок плану для години без мережі — на мережі не виконується: утримання 0"

// offgridHoldWords says the hold of a plan row without the grid in the
// power mode's words (offgrid §8.3 п.4): «на мережі не виконується» only
// on the grid; in the island the battery holds the bus.
func offgridHoldWords(d *Decision) {
	if d.ReasonCode != "plan_offgrid_hold" || d.Supply == nil || d.Supply.Mode == SupplyGrid {
		return
	}
	words := "живлення: " + supplyModeLabels[d.Supply.Mode] + " — план за цінами на паузі, утримання 0"
	if d.Supply.Mode == SupplyIsland {
		words = "острів: УЗЕ тримає шину, потужність не задається"
	}
	d.Rationale = strings.Replace(d.Rationale, offgridHoldRationale, words, 1)
}

func planSetpoint(t Tick, params engineParams, d *Decision) (setpoint, bool) {
	iv := params.plan.IntervalAt(t.TS)
	if iv == nil {
		return setpoint{}, false
	}
	if iv.Offgrid {
		// The island's discharge is not given on the grid; the reserve
		// for the outage stays until the cloud re-plans the hour.
		zero := 0.0
		return setpoint{kw: 0, planKw: &zero, reason: "plan_offgrid_hold", rationale: offgridHoldRationale}, true
	}
	v := iv.EssKw
	s := setpoint{kw: v, planKw: &v}
	switch {
	case v > deadbandKw:
		return planDischarge(t, params, iv, s, d), true
	case v < -deadbandKw:
		s.reason = "plan_charge"
		s.rationale = planRationale("заряд за планом", iv)
	default:
		s.reason = "plan_hold"
		s.rationale = "план: утримання"
	}
	return s, true
}

// planDischarge is ems_planner_offgrid.md §2.9: the part for the load
// runs against the actual deficit — load minus sun, never more than the
// plan, nothing when there is none, and what was not run is not made up;
// the part sold runs as planned. An older plan's discharge is all for
// the load. With nothing sold the PCC regulator (§5.4.1) runs the load's
// part, as «Покривати споживання».
func planDischarge(t Tick, params engineParams, iv *PlanInterval, s setpoint, d *Decision) setpoint {
	load, sold := iv.EssKw, 0.0
	if iv.DischargeLoadKw != nil || iv.DischargeExportKw != nil {
		load, sold = 0, 0
		if iv.DischargeLoadKw != nil {
			load = *iv.DischargeLoadKw
		}
		if iv.DischargeExportKw != nil {
			sold = *iv.DischargeExportKw
		}
	}
	if d != nil {
		d.PBessPlanLoadKw, d.PBessPlanExportKw = &load, &sold
	}
	price := ""
	if iv.PriceUah > 0 {
		price = fmt.Sprintf(", РДН %.2f грн/кВт·год", iv.PriceUah)
	}
	if t.PVPowerKw == nil || t.LoadPowerKw == nil {
		s.kw = sold
		s.reason = "plan_discharge"
		s.rationale = fmt.Sprintf("розряд на споживання: план %.1f кВт, немає pv/load — 0; на продаж: %.1f кВт%s", load, sold, price)
		return s
	}
	deficit := math.Max(0, *t.LoadPowerKw-*t.PVPowerKw)
	run := math.Min(load, deficit)
	why := fmt.Sprintf("нестача %.1f кВт — %.1f", deficit, run)
	if deficit <= 0 {
		why = "нестачі немає — 0"
	}
	s.kw = run + sold
	s.reason = "plan_discharge"
	s.rationale = fmt.Sprintf("розряд на споживання: план %.1f кВт, %s; на продаж: %.1f кВт%s", load, why, sold, price)
	if sold == 0 && load > 0 && params.pcc != nil {
		s = regulatedSetpoint(t, params, ManualCommand{ID: "plan|" + iv.TS.UTC().Format(time.RFC3339), Type: ManualCover, Value: load}, s, d)
	}
	return s
}

func planRationale(action string, iv *PlanInterval) string {
	if iv.PriceUah > 0 {
		return fmt.Sprintf("%s (%.1f кВт, РДН %.2f грн/кВт·год)", action, iv.EssKw, iv.PriceUah)
	}
	return fmt.Sprintf("%s (%.1f кВт)", action, iv.EssKw)
}

// selfConsumptionSetpoint implements the self_consumption preset:
// charge from PV surplus, discharge into the local deficit, never trade.
func selfConsumptionSetpoint(t Tick) setpoint {
	if t.PVPowerKw == nil || t.LoadPowerKw == nil {
		return setpoint{reason: "insufficient_data", rationale: "немає pv/load — утримання 0"}
	}
	surplus := *t.PVPowerKw - *t.LoadPowerKw
	switch {
	case surplus > deadbandKw:
		return setpoint{kw: -surplus, reason: "self_charge", rationale: fmt.Sprintf("заряд від надлишку СЕС (%.1f кВт)", surplus)}
	case surplus < -deadbandKw:
		return setpoint{kw: -surplus, reason: "self_discharge", rationale: fmt.Sprintf("розряд на покриття навантаження (%.1f кВт)", -surplus)}
	default:
		return setpoint{reason: "hold", rationale: "баланс у межах deadband — утримання"}
	}
}

type clampStep func(t Tick, params engineParams, p float64, note func(string)) (float64, bool)

// clampSteps is the safety chain in diagnostics spec §4.1 order.
// Each step may note a clamp; a true stop (SOC) ends the chain.
var clampSteps = []clampStep{
	clampSOC,
	clampPolicy,
	clampDynamicSL,
	clampNoExport,
	clampChargeSource,
	clampManualImportCap,
}

func clampManualImportCap(t Tick, params engineParams, p float64, note func(string)) (float64, bool) {
	return clampImportCap(t, p, params.importCapKw, note), false
}

// clampBess applies, in order: SOC policy, SmartLogger dynamic limits
// (40490/40492) or rated power, the no-export rule, the
// no-grid-charge rule for self-consumption presets, and the grid
// import target for plan-driven charging.
func clampBess(t Tick, params engineParams, p float64, clamps *[]string) float64 {
	if p == 0 {
		return 0
	}
	note := func(s string) { *clamps = append(*clamps, s) }
	for _, step := range clampSteps {
		var stop bool
		p, stop = step(t, params, p, note)
		if stop {
			return p
		}
	}
	return p
}

func clampSOC(t Tick, params engineParams, p float64, note func(string)) (float64, bool) {
	if t.SocPercent == nil {
		note("SOC невідомий — команда 0")
		return 0, true
	}
	soc := *t.SocPercent
	if p > 0 && soc <= params.socMinPct {
		note(fmt.Sprintf("SOC %.1f%% ≤ min %.0f%% — розряд заборонено", soc, params.socMinPct))
		return 0, true
	}
	if p < 0 && soc >= params.socMaxPct {
		note(fmt.Sprintf("SOC %.1f%% ≥ max %.0f%% — заряд заборонено", soc, params.socMaxPct))
		return 0, true
	}
	return p, false
}

// §4.1: команда = min(план, ліміт політики, 40490/40492). Policy
// (manifest: паспорт/«Обмеження») and the dynamic SL registers cap
// independently; the device YAML is never a power source.
func clampPolicy(_ Tick, params engineParams, p float64, note func(string)) (float64, bool) {
	if p > 0 && params.dischargeMaxKw > 0 && p > params.dischargeMaxKw {
		note(fmt.Sprintf("ліміт політики розряду %.0f кВт", params.dischargeMaxKw))
		p = params.dischargeMaxKw
	}
	if p < 0 && params.chargeMaxKw > 0 && -p > params.chargeMaxKw {
		note(fmt.Sprintf("ліміт політики заряду %.0f кВт", params.chargeMaxKw))
		p = -params.chargeMaxKw
	}
	return p, false
}

func clampDynamicSL(t Tick, _ engineParams, p float64, note func(string)) (float64, bool) {
	if p > 0 && t.ESSDischargeMaxKw != nil && *t.ESSDischargeMaxKw > 0 && p > *t.ESSDischargeMaxKw {
		note(fmt.Sprintf("ліміт розряду %.0f кВт (40492)", *t.ESSDischargeMaxKw))
		p = *t.ESSDischargeMaxKw
	}
	if p < 0 && t.ESSChargeMaxKw != nil && *t.ESSChargeMaxKw > 0 && -p > *t.ESSChargeMaxKw {
		note(fmt.Sprintf("ліміт заряду %.0f кВт (40490)", *t.ESSChargeMaxKw))
		p = -*t.ESSChargeMaxKw
	}
	return p, false
}

func clampNoExport(t Tick, params engineParams, p float64, note func(string)) (float64, bool) {
	if p <= 0 || t.PVPowerKw == nil || t.LoadPowerKw == nil || params.exportAllowed || params.regulated {
		return p, false
	}
	maxNoExport := *t.LoadPowerKw - *t.PVPowerKw
	if maxNoExport < 0 {
		maxNoExport = 0
	}
	if p > maxNoExport {
		note("без експорту: розряд обрізано до дефіциту")
		p = maxNoExport
	}
	return p, false
}

func clampChargeSource(t Tick, params engineParams, p float64, note func(string)) (float64, bool) {
	if p >= 0 || t.PVPowerKw == nil || t.LoadPowerKw == nil || params.regulated {
		return p, false
	}
	// §2.10 rule 5 charges from the grid, within the site's import limit.
	if limit := params.importLimitKw; params.fallback != "" && limit > 0 {
		headroom := math.Max(0, limit-(*t.LoadPowerKw-*t.PVPowerKw))
		if -p > headroom {
			note(fmt.Sprintf("ліміт імпорту %.0f кВт", limit))
			p = -headroom
		}
		return p, false
	}
	switch params.preset {
	case PresetEconomicArbitrage:
		if params.targetImportKw > 0 {
			headroom := params.targetImportKw - (*t.LoadPowerKw - *t.PVPowerKw)
			if headroom < 0 {
				headroom = 0
			}
			if -p > headroom {
				note(fmt.Sprintf("ліміт імпорту %.0f кВт", params.targetImportKw))
				p = -headroom
			}
		}
	default:
		surplus := *t.PVPowerKw - *t.LoadPowerKw
		if surplus < 0 {
			surplus = 0
		}
		if -p > surplus {
			note("заряд лише від надлишку СЕС")
			p = -surplus
		}
	}
	return p, false
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }
