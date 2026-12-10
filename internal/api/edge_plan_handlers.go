package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nesh/sestelemetry/internal/auth"
	"github.com/nesh/sestelemetry/internal/storage"
)

// Control-mode endpoints (operator-facing, same trust level as the other
// dashboard APIs — no edge Bearer token):
//
//	GET     /api/v1/edge/sites      — edge-enabled sites for the picker
//	GET|PUT /api/v1/edge/settings   — «Обмеження» (SOC policy, limits, export regime)
//	GET     /api/v1/edge/manifests  — manifest versions + delivery status

// requireEdge resolves the shared preconditions of every control-mode
// endpoint; it writes the error response itself and returns ok=false.
func (h *Handlers) requireEdge(w http.ResponseWriter, r *http.Request, methods ...string) (siteID string, ok bool) {
	if h.edge == nil {
		http.Error(w, "edge ingest not configured", http.StatusServiceUnavailable)
		return "", false
	}
	allowed := false
	for _, m := range methods {
		if r.Method == m {
			allowed = true
			break
		}
	}
	if !allowed {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return "", false
	}
	siteID = strings.TrimSpace(r.URL.Query().Get("site_id"))
	if siteID == "" {
		http.Error(w, "site_id is required", http.StatusBadRequest)
		return "", false
	}
	if _, known := h.edge.Tokens[siteID]; !known {
		http.Error(w, "unknown edge site", http.StatusNotFound)
		return "", false
	}
	return siteID, true
}

// edgeSites handles GET /api/v1/edge/sites.
func (h *Handlers) edgeSites(w http.ResponseWriter, r *http.Request) {
	if h.edge == nil {
		http.Error(w, "edge ingest not configured", http.StatusServiceUnavailable)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sites := make([]string, 0, len(h.edge.Tokens))
	for s := range h.edge.Tokens {
		if h.visibleTo(r, s, auth.PermControlMonitor) {
			sites = append(sites, s)
		}
	}
	sort.Strings(sites)
	writeJSON(w, http.StatusOK, map[string]any{"sites": sites})
}

// EdgeSiteSettings mirrors the console's settings panel (mockup
// panel-settings): SOC policy, per-mode power limits and grid limits.
// Zero values mean "not set" — the planner falls back to inventory /
// tariffs / built-in defaults.
type EdgeSiteSettings struct {
	SocTargetPct         float64 `json:"soc_target_pct,omitempty"`
	SocReservePct        float64 `json:"soc_reserve_pct,omitempty"`
	AutoChargeMaxKw      float64 `json:"auto_charge_max_kw,omitempty"`
	AutoDischargeMaxKw   float64 `json:"auto_discharge_max_kw,omitempty"`
	IslandChargeMaxKw    float64 `json:"island_charge_max_kw,omitempty"`
	IslandDischargeMaxKw float64 `json:"island_discharge_max_kw,omitempty"`
	GridImportKw         float64 `json:"grid_import_kw,omitempty"`
	GridTargetKw         float64 `json:"grid_target_kw,omitempty"`
	PvRatedKw            float64 `json:"pv_rated_kw,omitempty"`
	// ExportRegime is the passport paragraph of the export cap
	// (active_consumer_export_power_cap.md): self_production = 50 % of
	// the contracted power (GridImportKw), storage = 100 %. Empty = not
	// chosen yet: no export limit can be agreed, export stays off.
	ExportRegime string `json:"export_regime,omitempty"`
	// ExportPccKw is the site's technical PCC export limit; 0 = none.
	ExportPccKw float64 `json:"export_pcc_kw,omitempty"`

	// Work without the grid (ems_offgrid_advice.md §12); 0 = the spec's
	// default. OutageReserveApply puts the charge for each scheduled
	// outage into the plan; off, the desk only shows it.
	OutageReserveApply    bool    `json:"outage_reserve_apply,omitempty"`
	IslandSocFloorPct     float64 `json:"island_soc_floor_pct,omitempty"`
	OutageReserveMaxPct   float64 `json:"outage_reserve_max_pct,omitempty"`
	OutageErrorMarginPct  float64 `json:"outage_error_margin_pct,omitempty"`
	ExtraStopThresholdUah float64 `json:"extra_stop_threshold_uah,omitempty"`
	GeneratorMinKw        float64 `json:"generator_min_kw,omitempty"`
	GeneratorTargetKw     float64 `json:"generator_target_kw,omitempty"`
	GeneratorRatedKw      float64 `json:"generator_rated_kw,omitempty"`
	IslandPowerMaxKw      float64 `json:"island_power_max_kw,omitempty"`
	GeneratorSwitchSocPct float64 `json:"generator_switch_soc_pct,omitempty"`
	// IslandSocFloorAllowedPct is how deep an outage may be allowed to go
	// (ems_offgrid_island_generator.md §5.2: 10 %).
	IslandSocFloorAllowedPct float64 `json:"island_soc_floor_allowed_pct,omitempty"`
	// «Auto з відключеннями» (ems_planner_offgrid.md §2.10): AUTO with
	// «Без мережі» on and its charge rules; 0 = the spec's default: the
	// standing reserve 50 %, a wait of up to 2 h for a charge 10 %
	// cheaper, 90 % at an outage's start.
	// Incomers is how many grid incomers the site has, 1 or 2
	// (ems_offgrid_block_ui.md §6); 0 = as Encombi's inputs show.
	Incomers int `json:"incomers,omitempty"`
	// GenBreakerByPower: Encombi does not see the generator's breaker on
	// this site (ems_offgrid_block_ui.md §13.1 п.29).
	GenBreakerByPower     bool    `json:"gen_breaker_by_power,omitempty"`
	OffgridAuto           bool    `json:"offgrid_auto,omitempty"`
	OffgridAutoReservePct float64 `json:"offgrid_auto_standing_reserve_pct,omitempty"`
	OffgridAutoWaitHours  float64 `json:"offgrid_auto_wait_cheaper_max_h,omitempty"`
	OffgridAutoMinGainPct float64 `json:"offgrid_auto_wait_cheaper_min_gain_pct,omitempty"`
	OffgridAutoTargetPct  float64 `json:"offgrid_auto_pre_outage_target_pct,omitempty"`
	// PlannerLoadEstimate is planner.load_estimate (ems_plan_block_client.md
	// §6, §12 п.4): the 7-day mean on every hour without an entered load,
	// not only up to the last outage. Off by default; on site by site after
	// a run on the history.
	PlannerLoadEstimate bool `json:"planner_load_estimate,omitempty"`
	// AUTO's charge with «Без мережі» (ems_planner_offgrid.md §2.10):
	// planner.auto_charge_mode — "cheaper_hours" (default) or "asap";
	// planner.outage_extend_hours — the hours added to each outage for its
	// target, 0 by default; planner.target_deadband_pct — the zone round a
	// target no top-up is planned in, 2 % when unset.
	PlannerAutoChargeMode    string   `json:"planner_auto_charge_mode,omitempty"`
	PlannerOutageExtendHours float64  `json:"planner_outage_extend_hours,omitempty"`
	PlannerTargetDeadbandPct *float64 `json:"planner_target_deadband_pct,omitempty"`
	// The sun of an outage (ems_planner_offgrid.md §2.7); 0 = the spec's
	// default: the last 3 days, half the forecast with no day to go by,
	// 0,7 of it from «Панелі почищено» (PvCleanedAt) to a day of fact.
	PvOutageLookbackDays float64    `json:"pv_outage_lookback_days,omitempty"`
	PvOutageNoFactShare  float64    `json:"pv_outage_no_fact_share,omitempty"`
	PvAfterCleaningShare float64    `json:"pv_after_cleaning_share,omitempty"`
	PvCleanedAt          *time.Time `json:"pv_cleaned_at,omitempty"`

	// The alarm «СЕС дає значно менше прогнозу»
	// (ems_pv_underperformance_alarm.md §5); 0 = the spec's default:
	// checked from 10 % of the rating, raised under 30 % of the forecast,
	// cleared from 60 %, for 30 min in a row, again no sooner than 2 h.
	PvAlarmMinForecastPct float64 `json:"pv_alarm_min_forecast_pct,omitempty"`
	PvAlarmLowPct         float64 `json:"pv_alarm_low_pct,omitempty"`
	PvAlarmClearPct       float64 `json:"pv_alarm_clear_pct,omitempty"`
	PvAlarmHoldMin        float64 `json:"pv_alarm_hold_min,omitempty"`
	PvAlarmRearmMin       float64 `json:"pv_alarm_rearm_min,omitempty"`

	// The PCC regulator of «cover» and «solar» (ems_mvp_edge_shadow_spec
	// .md §5.4.1), «Регулятор обміну з мережею». The target may be 0, so
	// nil is the default: 3 kW and ± 5 kW where the export is allowed,
	// 10 and ± 10 where it is not. The rest, 0 = the IoT2050's own.
	PccTargetKw     *float64 `json:"pcc_target_kw,omitempty"`
	PccDeadbandKw   *float64 `json:"pcc_deadband_kw,omitempty"`
	PccWindowS      float64  `json:"pcc_window_s,omitempty"`
	PccSettleS      float64  `json:"pcc_settle_s,omitempty"`
	PccGain         float64  `json:"pcc_gain,omitempty"`
	PccJumpKw       float64  `json:"pcc_jump_kw,omitempty"`
	PccExportFastKw float64  `json:"pcc_export_fast_kw,omitempty"`
}

// edgePCCDoc is the regulator's figures the manifest carries; mirrors
// internal/edge.ManifestPCC.
type edgePCCDoc struct {
	TargetKw     float64 `json:"target_kw"`
	DeadbandKw   float64 `json:"deadband_kw"`
	WindowS      float64 `json:"window_s,omitempty"`
	SettleS      float64 `json:"settle_s,omitempty"`
	Gain         float64 `json:"gain,omitempty"`
	JumpKw       float64 `json:"jump_kw,omitempty"`
	ExportFastKw float64 `json:"export_fast_kw,omitempty"`
}

// pcc is §5.4.1 for the manifest: the saved figures over the defaults
// of the site's export — allowed by its regime, or not.
func (s *EdgeSiteSettings) pcc() edgePCCDoc {
	d := edgePCCDoc{TargetKw: 10, DeadbandKw: 10}
	if c := s.exportCeilingKw(); c != nil && *c > 0 {
		d.TargetKw, d.DeadbandKw = 3, 5
	}
	if s == nil {
		return d
	}
	if s.PccTargetKw != nil {
		d.TargetKw = *s.PccTargetKw
	}
	if s.PccDeadbandKw != nil {
		d.DeadbandKw = *s.PccDeadbandKw
	}
	d.WindowS, d.SettleS, d.Gain, d.JumpKw, d.ExportFastKw = s.PccWindowS, s.PccSettleS, s.PccGain, s.PccJumpKw, s.PccExportFastKw
	return d
}

// pccText is the regulator's figures for the journal.
func (d edgePCCDoc) text() string {
	opt := func(v float64, unit string) string {
		if v == 0 {
			return "типово"
		}
		return strconv.FormatFloat(v, 'f', -1, 64) + unit
	}
	return "ціль " + strconv.FormatFloat(d.TargetKw, 'f', -1, 64) + " кВт, зона ± " + strconv.FormatFloat(d.DeadbandKw, 'f', -1, 64) +
		" кВт, вікно " + opt(d.WindowS, " с") + ", пауза " + opt(d.SettleS, " с") + ", підсилення " + opt(d.Gain, "") +
		", стрибок " + opt(d.JumpKw, " кВт") + ", швидке зняття експорту " + opt(d.ExportFastKw, " кВт")
}

// offgridSettings are the §12 figures with the spec's defaults.
type offgridSettings struct {
	Apply                 bool    `json:"apply"`
	FloorPct              float64 `json:"island_soc_floor_pct"`
	MaxPct                float64 `json:"outage_reserve_max_pct"`
	ErrorMarginPct        float64 `json:"outage_error_margin_pct"`
	ExtraStopThresholdUah float64 `json:"extra_stop_threshold_uah"`
	GeneratorMinKw        float64 `json:"generator_min_kw"`
	GeneratorTargetKw     float64 `json:"generator_target_kw"`
	GeneratorRatedKw      float64 `json:"generator_rated_kw"`
	IslandPowerMaxKw      float64 `json:"island_power_max_kw"`
	GeneratorSwitchSocPct float64 `json:"generator_switch_soc_pct"`
	FloorAllowedPct       float64 `json:"island_soc_floor_allowed_pct"`
	SunLookbackDays       int     `json:"pv_outage_lookback_days"`
	SunNoFactShare        float64 `json:"pv_outage_no_fact_share"`
	SunCleanedShare       float64 `json:"pv_after_cleaning_share"`
	// CleanedAt is «Панелі почищено» while some day of the window is
	// still before it; nil once every one is after.
	CleanedAt *time.Time `json:"pv_cleaned_at,omitempty"`
	// Incomers: the site's grid incomers for the energy panel; 0 = by
	// Encombi's inputs.
	Incomers int `json:"incomers,omitempty"`
	// GenBreakerByPower: Encombi does not see the generator's breaker here;
	// the panel's knife follows the power (ems_offgrid_block_ui.md §13.1 п.29).
	GenBreakerByPower bool `json:"gen_breaker_by_power,omitempty"`
	// Auto was «Auto з відключеннями» (§2.10), on with Apply only; now AUTO's
	// outage rules act wherever Apply is, and Auto with its two numbers only
	// gives a plan from before ems_plan_block_client.md §12 п.9 its own.
	Auto           bool    `json:"auto"`
	AutoReservePct float64 `json:"auto_standing_reserve_pct"`
	AutoWaitHours  int     `json:"auto_wait_cheaper_max_h"`
	AutoMinGainPct float64 `json:"auto_wait_cheaper_min_gain_pct"`
	AutoTargetPct  float64 `json:"auto_pre_outage_target_pct"`
	// AutoAsap, ExtendHours, DeadbandPct: planner.auto_charge_mode «asap»,
	// planner.outage_extend_hours, planner.target_deadband_pct.
	AutoAsap    bool    `json:"auto_charge_asap,omitempty"`
	ExtendHours float64 `json:"outage_extend_hours,omitempty"`
	DeadbandPct float64 `json:"target_deadband_pct"`
}

// maxOutageExtendHours bounds planner.outage_extend_hours.
const maxOutageExtendHours = 12

// maxAutoWaitHours bounds rule 2's wait for a cheaper charge.
const maxAutoWaitHours = 12

// minFloorAllowedPct is the vendor's lowest charge in an island (slide 35).
const minFloorAllowedPct = 5

// maxSunLookbackDays: the desk loads 7 days of the economics' hours.
const maxSunLookbackDays = offgridHistoryDays

func (s *EdgeSiteSettings) offgrid() offgridSettings {
	o := offgridSettings{
		FloorPct: 20, MaxPct: 90, ErrorMarginPct: 20, ExtraStopThresholdUah: 1000,
		GeneratorMinKw: 220, GeneratorTargetKw: 480, GeneratorRatedKw: 734, IslandPowerMaxKw: 576, GeneratorSwitchSocPct: 30,
		FloorAllowedPct: 10, SunLookbackDays: 3, SunNoFactShare: 0.5, SunCleanedShare: 0.7,
		AutoReservePct: 50, AutoWaitHours: 2, AutoMinGainPct: 10, AutoTargetPct: 90, DeadbandPct: 2,
	}
	if s == nil {
		return o
	}
	o.AutoAsap = s.PlannerAutoChargeMode == "asap"
	o.ExtendHours = s.PlannerOutageExtendHours
	if s.PlannerTargetDeadbandPct != nil {
		o.DeadbandPct = *s.PlannerTargetDeadbandPct
	}
	if s.PvOutageLookbackDays > 0 {
		o.SunLookbackDays = min(maxSunLookbackDays, int(math.Round(s.PvOutageLookbackDays)))
	}
	if s.PvOutageNoFactShare > 0 {
		o.SunNoFactShare = s.PvOutageNoFactShare
	}
	if s.PvAfterCleaningShare > 0 {
		o.SunCleanedShare = s.PvAfterCleaningShare
	}
	if c := s.PvCleanedAt; c != nil && time.Since(*c) < time.Duration(o.SunLookbackDays+1)*24*time.Hour {
		o.CleanedAt = c
	}
	o.Apply = s.OutageReserveApply
	o.Incomers = s.Incomers
	o.GenBreakerByPower = s.GenBreakerByPower
	o.Auto = s.OffgridAuto && s.OutageReserveApply
	if s.OffgridAutoWaitHours > 0 {
		o.AutoWaitHours = min(maxAutoWaitHours, int(math.Round(s.OffgridAutoWaitHours)))
	}
	set := func(dst *float64, v float64) {
		if v > 0 {
			*dst = v
		}
	}
	set(&o.FloorPct, s.IslandSocFloorPct)
	set(&o.MaxPct, s.OutageReserveMaxPct)
	set(&o.ErrorMarginPct, s.OutageErrorMarginPct)
	set(&o.ExtraStopThresholdUah, s.ExtraStopThresholdUah)
	set(&o.GeneratorMinKw, s.GeneratorMinKw)
	set(&o.GeneratorTargetKw, s.GeneratorTargetKw)
	set(&o.GeneratorRatedKw, s.GeneratorRatedKw)
	set(&o.IslandPowerMaxKw, s.IslandPowerMaxKw)
	set(&o.GeneratorSwitchSocPct, s.GeneratorSwitchSocPct)
	set(&o.FloorAllowedPct, s.IslandSocFloorAllowedPct)
	set(&o.AutoReservePct, s.OffgridAutoReservePct)
	set(&o.AutoMinGainPct, s.OffgridAutoMinGainPct)
	set(&o.AutoTargetPct, s.OffgridAutoTargetPct)
	return o
}

const (
	exportRegimeSelfProduction = "self_production"
	exportRegimeStorage        = "storage"
)

// exportCeilingKw is min(passport ceiling, technical PCC limit); nil
// until the regime is chosen and the contracted power is known.
func (s *EdgeSiteSettings) exportCeilingKw() *float64 {
	if s == nil || s.GridImportKw <= 0 {
		return nil
	}
	var c float64
	switch s.ExportRegime {
	case exportRegimeSelfProduction:
		c = math.Floor(0.5 * s.GridImportKw)
	case exportRegimeStorage:
		c = s.GridImportKw
	default:
		return nil
	}
	if s.ExportPccKw > 0 && s.ExportPccKw < c {
		c = s.ExportPccKw
	}
	return &c
}

func (s *EdgeSiteSettings) validate() error {
	switch s.ExportRegime {
	case "", exportRegimeSelfProduction, exportRegimeStorage:
	default:
		return fmt.Errorf("невідомий режим відпуску %q", s.ExportRegime)
	}
	if s.ExportPccKw < 0 || math.IsNaN(s.ExportPccKw) || math.IsInf(s.ExportPccKw, 0) {
		return fmt.Errorf("технічний ліміт експорту має бути невід'ємним числом")
	}
	if s.SocTargetPct < 0 || s.SocTargetPct > 100 || s.SocReservePct < 0 || s.SocReservePct > 100 {
		return fmt.Errorf("SOC відсотки мають бути в межах 0..100")
	}
	if s.SocTargetPct > 0 && s.SocReservePct > 0 && s.SocReservePct >= s.SocTargetPct {
		return fmt.Errorf("резерв SOC має бути нижчим за цільовий SOC")
	}
	for _, v := range []float64{
		s.AutoChargeMaxKw, s.AutoDischargeMaxKw, s.IslandChargeMaxKw,
		s.IslandDischargeMaxKw, s.GridImportKw, s.GridTargetKw, s.PvRatedKw,
		s.ExtraStopThresholdUah, s.GeneratorMinKw, s.GeneratorTargetKw, s.GeneratorRatedKw, s.IslandPowerMaxKw,
	} {
		if v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
			return fmt.Errorf("потужності й ліміти мають бути невід'ємними числами")
		}
	}
	for _, v := range []float64{s.IslandSocFloorPct, s.OutageReserveMaxPct, s.OutageErrorMarginPct, s.GeneratorSwitchSocPct, s.IslandSocFloorAllowedPct} {
		if v < 0 || v > 100 || math.IsNaN(v) {
			return fmt.Errorf("відсотки роботи без мережі мають бути в межах 0..100")
		}
	}
	if a := s.offgrid(); a.FloorAllowedPct < minFloorAllowedPct || a.FloorAllowedPct >= a.FloorPct {
		return fmt.Errorf("розряд з дозволом: від %d %% і нижче нижньої межі острова %.0f %%", minFloorAllowedPct, a.FloorPct)
	}
	for _, v := range []float64{s.OffgridAutoReservePct, s.OffgridAutoMinGainPct, s.OffgridAutoTargetPct} {
		if v < 0 || v > 100 || math.IsNaN(v) {
			return fmt.Errorf("«Auto з відключеннями»: відсотки мають бути в межах 0..100")
		}
	}
	if s.Incomers < 0 || s.Incomers > 2 {
		return fmt.Errorf("кількість вводів — 1 або 2")
	}
	if h := s.OffgridAutoWaitHours; h < 0 || h > maxAutoWaitHours || math.IsNaN(h) {
		return fmt.Errorf("«Auto з відключеннями»: чекати дешевшої години — до %d год", maxAutoWaitHours)
	}
	if a := s.offgrid(); a.AutoReservePct >= a.AutoTargetPct || a.AutoTargetPct <= a.FloorPct {
		return fmt.Errorf("«Auto з відключеннями»: сталий резерв нижчий за ціль перед відключенням, ціль вища за нижню межу острова %.0f %%", a.FloorPct)
	}
	if m := s.PlannerAutoChargeMode; m != "" && m != "cheaper_hours" && m != "asap" {
		return fmt.Errorf("заряд у AUTO: «cheaper_hours» або «asap»")
	}
	if h := s.PlannerOutageExtendHours; h < 0 || h > maxOutageExtendHours || math.IsNaN(h) {
		return fmt.Errorf("подовження графіка — від 0 до %d год", maxOutageExtendHours)
	}
	if d := s.PlannerTargetDeadbandPct; d != nil && (*d < 0 || *d > 10 || math.IsNaN(*d)) {
		return fmt.Errorf("зона цілі — від 0 до 10 %%")
	}
	if d := s.PvOutageLookbackDays; d < 0 || d > maxSunLookbackDays || math.IsNaN(d) {
		return fmt.Errorf("сонце без мережі: днів для порівняння — від 1 до %d", maxSunLookbackDays)
	}
	for _, v := range []float64{s.PvOutageNoFactShare, s.PvAfterCleaningShare} {
		if v < 0 || v > 1 || math.IsNaN(v) {
			return fmt.Errorf("сонце без мережі: частка прогнозу — від 0 до 1")
		}
	}
	for _, v := range []float64{s.PvAlarmMinForecastPct, s.PvAlarmLowPct, s.PvAlarmClearPct} {
		if v < 0 || v > 100 || math.IsNaN(v) {
			return fmt.Errorf("пороги тривоги СЕС мають бути в межах 0..100 %%")
		}
	}
	if s.PvAlarmHoldMin < 0 || s.PvAlarmRearmMin < 0 || math.IsNaN(s.PvAlarmHoldMin) || math.IsNaN(s.PvAlarmRearmMin) {
		return fmt.Errorf("тривалості тривоги СЕС мають бути невід'ємними")
	}
	if a := s.pvAlarm(1); a.LowPct >= a.ClearPct {
		return fmt.Errorf("тривога СЕС: поріг зняття має бути вищим за поріг тривоги")
	}
	if err := s.validatePCC(); err != nil {
		return err
	}
	o := s.offgrid()
	if o.FloorPct >= o.MaxPct {
		return fmt.Errorf("нижня межа заряду без мережі має бути нижчою за верхню межу запасу")
	}
	if !(o.GeneratorMinKw < o.GeneratorTargetKw && o.GeneratorTargetKw <= o.GeneratorRatedKw) {
		return fmt.Errorf("генератор: має бути мінімум < ціль ≤ номінал")
	}
	return nil
}

// validatePCC is §5.4.1's bounds: the target 0–50 kW, the zone 3–50 kW
// (under 3 the regulator answers the meter's noise).
func (s *EdgeSiteSettings) validatePCC() error {
	bad := func(v float64) bool { return math.IsNaN(v) || math.IsInf(v, 0) }
	if v := s.PccTargetKw; v != nil && (bad(*v) || *v < 0 || *v > 50) {
		return fmt.Errorf("регулятор обміну: ціль імпорту — від 0 до 50 кВт")
	}
	if v := s.PccDeadbandKw; v != nil && (bad(*v) || *v < 3 || *v > 50) {
		return fmt.Errorf("регулятор обміну: зона спокою — від 3 до 50 кВт")
	}
	if v := s.PccWindowS; bad(v) || v < 0 || v > 60 {
		return fmt.Errorf("регулятор обміну: вікно усереднення — до 60 с")
	}
	if v := s.PccSettleS; bad(v) || v < 0 || v > 60 {
		return fmt.Errorf("регулятор обміну: пауза після кроку — до 60 с")
	}
	if v := s.PccGain; bad(v) || v < 0 || v > 1 {
		return fmt.Errorf("регулятор обміну: підсилення — від 0 до 1")
	}
	for _, v := range []float64{s.PccJumpKw, s.PccExportFastKw} {
		if bad(v) || v < 0 || v > 500 {
			return fmt.Errorf("регулятор обміну: пороги стрибка й швидкого зняття експорту — до 500 кВт")
		}
	}
	return nil
}

// edgeSettings handles GET/PUT /api/v1/edge/settings?site_id=.
func (h *Handlers) edgeSettings(w http.ResponseWriter, r *http.Request) {
	siteID, ok := h.requireEdge(w, r, http.MethodGet, http.MethodPut)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		s, saved := h.loadEdgeSiteSettings(r.Context(), siteID)
		if s == nil {
			s = &EdgeSiteSettings{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"site_id": siteID, "saved": saved, "settings": s})
	case http.MethodPut:
		var s EdgeSiteSettings
		if err := json.NewDecoder(r.Body).Decode(&s); err != nil {
			http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
			return
		}
		if err := s.validate(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		was, _ := h.loadEdgeSiteSettings(r.Context(), siteID)
		payload, err := json.Marshal(s)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if err := storage.UpsertEdgeSiteSettings(r.Context(), h.edge.Pool, siteID, payload); err != nil {
			h.edge.Log.Error("edge_settings_put", "site_id", siteID, "err", err)
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
		h.journalPCCChange(r.Context(), siteID, was.pcc(), s.pcc())
		writeJSON(w, http.StatusOK, map[string]any{"site_id": siteID, "saved": true, "settings": s})
	}
}

// EvPCCSettingsChanged journals «Регулятор обміну з мережею» changed.
const EvPCCSettingsChanged = "PCC_SETTINGS_CHANGED"

// journalPCCChange is §5.4.1: who, when, what was and what is.
func (h *Handlers) journalPCCChange(ctx context.Context, siteID string, was, now edgePCCDoc) {
	if was == now {
		return
	}
	by := ""
	if p := principalFrom(ctx); p != nil {
		by = p.Email
	}
	doc, _ := json.Marshal(map[string]any{
		"ts": time.Now().UTC(), "severity": "info", "code": EvPCCSettingsChanged,
		"message": "Регулятор обміну з мережею (" + by + "): було " + was.text() + "; стало " + now.text(),
		"context": map[string]any{"by": by, "was": was, "now": now},
	})
	if _, err := storage.InsertEdgeEvents(ctx, h.edge.Pool, siteID, "cloud-settings", []json.RawMessage{doc}); err != nil {
		h.edge.Log.Warn("edge_settings_journal", "site_id", siteID, "err", err)
	}
}

// loadEdgeSiteSettings reads the saved settings; nil when none.
func (h *Handlers) loadEdgeSiteSettings(ctx context.Context, siteID string) (*EdgeSiteSettings, bool) {
	payload, ok, err := storage.GetEdgeSiteSettings(ctx, h.edge.Pool, siteID)
	if err != nil {
		h.edge.Log.Warn("edge_settings_get", "site_id", siteID, "err", err)
		return nil, false
	}
	if !ok {
		return nil, false
	}
	var s EdgeSiteSettings
	if err := json.Unmarshal(payload, &s); err != nil {
		h.edge.Log.Warn("edge_settings_decode", "site_id", siteID, "err", err)
		return nil, false
	}
	return &s, true
}

// --- manifest journal ---

type edgeManifestJournalRow struct {
	ManifestID string     `json:"manifest_id"`
	IssuedAt   time.Time  `json:"issued_at"`
	ValidFrom  *time.Time `json:"valid_from,omitempty"`
	ValidUntil *time.Time `json:"valid_until,omitempty"`
	Preset     string     `json:"preset"`
	LoadSource string     `json:"load_source,omitempty"`
	Intervals  int        `json:"intervals"`
	Status     string     `json:"status"` // applied | rejected | pending
	AppliedAt  *time.Time `json:"applied_at,omitempty"`
	RejectedAt *time.Time `json:"rejected_at,omitempty"`
}

// edgeManifestJournal handles GET /api/v1/edge/manifests?site_id=&limit=.
func (h *Handlers) edgeManifestJournal(w http.ResponseWriter, r *http.Request) {
	siteID, ok := h.requireEdge(w, r, http.MethodGet)
	if !ok {
		return
	}
	limit := 20
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}
	infos, err := storage.ListEdgeManifests(r.Context(), h.edge.Pool, siteID, limit)
	if err != nil {
		h.edge.Log.Error("edge_manifest_journal", "site_id", siteID, "err", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	rows := make([]edgeManifestJournalRow, 0, len(infos))
	for _, mi := range infos {
		row := edgeManifestJournalRow{
			ManifestID: mi.ManifestID,
			IssuedAt:   mi.IssuedAt,
			Preset:     mi.Preset,
			LoadSource: mi.LoadSource,
			Intervals:  mi.Intervals,
			Status:     "pending",
		}
		if !mi.ValidFrom.IsZero() {
			t := mi.ValidFrom
			row.ValidFrom = &t
		}
		if !mi.ValidUntil.IsZero() {
			t := mi.ValidUntil
			row.ValidUntil = &t
		}
		if !mi.AppliedAt.IsZero() {
			t := mi.AppliedAt
			row.AppliedAt = &t
			row.Status = "applied"
		}
		// A rejection recorded after (or instead of) an apply wins.
		if !mi.RejectedAt.IsZero() && (mi.AppliedAt.IsZero() || mi.RejectedAt.After(mi.AppliedAt)) {
			t := mi.RejectedAt
			row.RejectedAt = &t
			row.Status = "rejected"
		}
		rows = append(rows, row)
	}

	// Heartbeat freshness gives "pending" its meaning: a dead uplink
	// means the manifest cannot have been fetched yet.
	var hbAt *time.Time
	var hbStatus string
	err = h.edge.Pool.QueryRow(r.Context(), `
		SELECT updated_at, COALESCE(status, '') FROM edge_heartbeats WHERE site_id = $1`,
		siteID).Scan(&hbAt, &hbStatus)
	if err != nil {
		hbAt = nil // no heartbeat yet — the device never connected
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"site_id":      siteID,
		"manifests":    rows,
		"heartbeat_at": hbAt,
		"heartbeat":    hbStatus,
	})
}
