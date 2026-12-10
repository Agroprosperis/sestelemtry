package api

// Manual-control desk API (ems-spec docs/specs/ems_manual_control_mvp.md):
//
//	GET  /api/v1/dispatch/state?site_id=    now, envelope, 8 h fact + 24 h forecast, applied plan
//	POST /api/v1/dispatch/preview?site_id=  LP on a draft, nothing stored
//	POST /api/v1/dispatch/confirm?site_id=  store a new version and publish its plan
//
// The desk works on arrays aligned to start_hour (index 0 = the current
// hour); stored versions are keyed by UTC hour so they survive time
// moving on.

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/nesh/sestelemetry/internal/dispatch"
	"github.com/nesh/sestelemetry/internal/economics"
	"github.com/nesh/sestelemetry/internal/storage"
)

type dispatchSiteInfo struct {
	CapacityKwh     float64  `json:"capacity_kwh"`
	ChargeKw        float64  `json:"charge_kw"`
	DischargeKw     float64  `json:"discharge_kw"`
	ImportKw        float64  `json:"import_kw"`
	ImportSet       bool     `json:"import_set"`
	SocMinPct       float64  `json:"soc_min_pct"`
	SocMaxPct       float64  `json:"soc_max_pct"`
	Eta             float64  `json:"eta"`
	PvRatedKw       float64  `json:"pv_rated_kw"`
	ExportRegime    string   `json:"export_regime"`
	ExportCeilingKw *float64 `json:"export_ceiling_kw"`
	// LoadMax7dKw: the most the site took in one hour over the past 7
	// days, measured (ems_plan_block_client.md §5 «М'яка межа»); nil
	// without data.
	LoadMax7dKw *float64 `json:"load_max_7d_kw"`
}

type dispatchTariffs struct {
	DistributionUahPerKwh float64 `json:"distribution_uah_per_kwh"`
	TransmissionUahPerKwh float64 `json:"transmission_uah_per_kwh"`
	SupplierMarginUah     float64 `json:"supplier_margin_uah_per_kwh"`
	SupplierMarginMode    string  `json:"supplier_margin_mode"`
	SupplierMarginPct     float64 `json:"supplier_margin_pct"`
	OtherFeesUahPerKwh    float64 `json:"other_fees_uah_per_kwh"`
	ExportDiscount        float64 `json:"export_discount"`
	DegradationUahPerKwh  float64 `json:"degradation_uah_per_kwh"`
	IncludeVat            bool    `json:"include_vat"`
	VatRate               float64 `json:"vat_rate"`
	RoundtripEfficiency   float64 `json:"roundtrip_efficiency"`
}

// dispatchFact is one measured hour (history): hourly means, SOC at the
// end of the hour, load from the node balance (grid + PV + BESS).
type dispatchFact struct {
	PvKw   *float64 `json:"pv_kw"`
	LoadKw *float64 `json:"load_kw"`
	GridKw *float64 `json:"grid_kw"` // + import / − export
	EssKw  *float64 `json:"ess_kw"`  // + discharge / − charge
	SocPct *float64 `json:"soc_pct"`
}

type dispatchHour struct {
	TS      time.Time        `json:"ts"`
	Offset  int              `json:"offset"` // hours from start_hour (history < 0)
	Rdn     *float64         `json:"rdn_uah_per_kwh"`
	Buy     *float64         `json:"buy_uah_per_kwh"`
	Sell    *float64         `json:"sell_uah_per_kwh"`
	PvKw    float64          `json:"pv_kw"` // forecast (future)
	Weather *edgeHourWeather `json:"weather,omitempty"`
	Fact    *dispatchFact    `json:"fact,omitempty"`
	// Plan is what the edge was following in a history hour, and what it
	// holds for the current and coming hours (the published plan).
	Plan *dispatchRunHour `json:"plan,omitempty"`
	// The coming hours' load (ems_plan_block_client.md §5): the most the
	// site can take and why (grid, island, usual), and the 7-day estimate
	// the plan takes when nothing is entered (nil where it takes none).
	LoadMaxKw      *float64 `json:"load_max_kw,omitempty"`
	LoadMaxKind    string   `json:"load_max_kind,omitempty"`
	LoadEstimateKw *float64 `json:"load_estimate_kw"`
}

type dispatchModelDTO struct {
	Loads    []*float64            `json:"loads"`
	Commands []*dispatch.Command   `json:"commands"`
	Cfg      dispatch.Constraints  `json:"cfg"`
	Deep     []dispatch.DeepWindow `json:"deep_discharge,omitempty"`
}

type dispatchApplied struct {
	Version     int              `json:"version"`
	ConfirmedAt *time.Time       `json:"confirmed_at"`
	ConfirmedBy string           `json:"confirmed_by"`
	Model       dispatchModelDTO `json:"model"`
	// CfgOverrides: the limits the version set for itself (§15.2); null
	// for a version from before, all of its limits its own.
	CfgOverrides *[]string `json:"cfg_overrides"`
	// The saved load the plan takes (ems_plan_block_client.md §5); 0 =
	// none saved.
	LoadVersion int        `json:"load_version"`
	LoadSavedAt *time.Time `json:"load_saved_at,omitempty"`
	LoadSavedBy string     `json:"load_saved_by,omitempty"`
}

type dispatchStateResponse struct {
	SiteID        string               `json:"site_id"`
	Timezone      string               `json:"timezone"`
	Now           time.Time            `json:"now"`
	StartHour     time.Time            `json:"start_hour"`
	HistoryHours  int                  `json:"history_hours"`
	FutureHours   int                  `json:"future_hours"`
	Site          dispatchSiteInfo     `json:"site"`
	Tariffs       dispatchTariffs      `json:"tariffs"`
	StartSocPct   float64              `json:"start_soc_pct"`
	StartSocKnown bool                 `json:"start_soc_known"`
	Hours         []dispatchHour       `json:"hours"`
	Defaults      dispatch.Constraints `json:"defaults"`
	// DefaultsSaved: Defaults are the site's own (ems_plan_block_client.md
	// §15.2), set by DefaultsBy at DefaultsAt; else computed.
	DefaultsSaved bool            `json:"defaults_saved"`
	DefaultsBy    string          `json:"defaults_by,omitempty"`
	DefaultsAt    *time.Time      `json:"defaults_at,omitempty"`
	Applied       dispatchApplied `json:"applied"`
	Result        dispatch.Result `json:"result"`
	// Dropped: the applied plan's commands a changed schedule put into
	// an outage, taken off (ems_planner_offgrid.md §6).
	Dropped []string `json:"dropped,omitempty"`
	// PvAlarm: today's PV forecast is not coming true
	// (ems_pv_underperformance_alarm.md §5).
	PvAlarm *pvAlarmView `json:"pv_alarm,omitempty"`
}

type dispatchPreviewResponse struct {
	StartHour time.Time        `json:"start_hour"`
	Invalid   string           `json:"invalid,omitempty"`
	Result    *dispatch.Result `json:"result,omitempty"`
	// Offgrid is the outages' reserve and advice for this draft (§10.4).
	Offgrid *offgridPlan `json:"offgrid,omitempty"`
}

type dispatchConfirmResponse struct {
	Version int               `json:"version"`
	Publish EdgePublishResult `json:"publish"`
	Invalid string            `json:"invalid,omitempty"`
	Issues  []dispatch.Issue  `json:"issues,omitempty"`
	// Warnings went with an applied plan: load an island hour leaves
	// uncovered (ems_planner_offgrid.md §2.2).
	Warnings   []dispatch.Issue `json:"warnings,omitempty"`
	Conflict   bool             `json:"conflict,omitempty"`
	ResultHint string           `json:"message,omitempty"`
}

// --- handlers ------------------------------------------------------------

func (h *Handlers) dispatchState(w http.ResponseWriter, r *http.Request) {
	siteID, ok := h.requireEdge(w, r, http.MethodGet)
	if !ok {
		return
	}
	env, err := h.loadDispatchEnv(r.Context(), siteID)
	if err != nil {
		h.edge.Log.Error("dispatch_state", "site_id", siteID, "err", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	m, ver, err := h.appliedModel(r.Context(), env)
	overrides := versionOverrides(ver)
	if err != nil {
		h.edge.Log.Error("dispatch_state_applied", "site_id", siteID, "err", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	res, err := simulateEnv(env, m)
	if err != nil {
		h.edge.Log.Error("dispatch_state_lp", "site_id", siteID, "err", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	histFrom := env.start.Add(-dispatchHistoryHours * time.Hour)
	facts, err := h.dispatchFacts(r.Context(), env, histFrom, env.start)
	if err != nil {
		h.edge.Log.Warn("dispatch_state_facts", "site_id", siteID, "err", err)
	}
	var histHours []time.Time
	for ts := histFrom; ts.Before(env.start); ts = ts.Add(time.Hour) {
		histHours = append(histHours, ts)
	}
	// Runs up to now: the current hour's own publications (a confirm, a
	// re-plan) belong to the plan the controller holds.
	runs, err := storage.DispatchRunsBetween(r.Context(), h.edge.Pool, siteID, histFrom, env.now)
	if err != nil {
		h.edge.Log.Warn("dispatch_state_runs", "site_id", siteID, "err", err)
	}
	plans := plansInForce(runs, histHours)
	current := latestPlan(runs)

	resp := dispatchStateResponse{
		SiteID: siteID, Timezone: env.tz, Now: env.now, StartHour: env.start,
		HistoryHours: dispatchHistoryHours, FutureHours: dispatchFutureHours,
		Site:          env.siteInfo(),
		Tariffs:       tariffsDTO(env.site.Tariffs),
		StartSocPct:   env.inputs.StartKwh / env.site.CapacityKwh * 100,
		StartSocKnown: env.startSoc != nil,
		Defaults:      sanitizeConstraints(env, env.defaults),
		DefaultsSaved: env.defaultsSaved != nil,
		Applied: dispatchApplied{
			Version: ver.Version, ConfirmedBy: ver.ConfirmedBy, CfgOverrides: overrides,
			Model: dispatchModelDTO{Loads: m.Loads, Commands: m.Commands, Cfg: m.Cfg, Deep: m.Deep},
		},
		Result:  res,
		Dropped: env.dropped,
		PvAlarm: env.pvAlarm,
	}
	if ver.Version > 0 {
		t := ver.ConfirmedAt
		resp.Applied.ConfirmedAt = &t
	}
	if d := env.defaultsSaved; d != nil {
		t := d.UpdatedAt
		resp.DefaultsBy, resp.DefaultsAt = d.UpdatedBy, &t
	}
	if lv := env.loadVersion; lv != nil {
		t := lv.CreatedAt
		resp.Applied.LoadVersion, resp.Applied.LoadSavedAt, resp.Applied.LoadSavedBy = lv.Version, &t, lv.CreatedBy
	}
	for off := -dispatchHistoryHours; off < dispatchFutureHours; off++ {
		ts := env.start.Add(time.Duration(off) * time.Hour)
		hr := dispatchHour{TS: ts, Offset: off}
		if p, ok := env.rdn[ts]; ok {
			buy, sell := env.site.Prices(p)
			hr.Rdn, hr.Buy, hr.Sell = f64p(round3(p)), f64p(round3(buy)), f64p(round3(sell))
		}
		if off >= 0 {
			hr.PvKw = round1(env.pv[ts])
			if off < dispatchFutureHours {
				hr.LoadMaxKw, hr.LoadMaxKind = env.loadLimit(off)
				if v := env.estimateAt(off); v != nil {
					hr.LoadEstimateKw = f64p(round1(*v))
				}
			}
			if wx, ok := env.weather[ts]; ok {
				w := wx
				hr.Weather = &w
			}
			if p, ok := current[ts.UTC()]; ok {
				pl := p
				hr.Plan = &pl
			}
		} else {
			hr.Fact = facts[ts]
			if p, ok := plans[ts]; ok {
				pl := p
				hr.Plan = &pl
			}
		}
		resp.Hours = append(resp.Hours, hr)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handlers) dispatchPreview(w http.ResponseWriter, r *http.Request) {
	siteID, ok := h.requireEdge(w, r, http.MethodPost)
	if !ok {
		return
	}
	var req dispatchDraftRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	env, err := h.loadDispatchEnv(r.Context(), siteID)
	if err != nil {
		h.edge.Log.Error("dispatch_preview", "site_id", siteID, "err", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	m, err := req.model(env.start)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// §5 of ems_plan_block_client.md: the draft runs with the saved load and
	// the load typed but not saved; what the plan in force has with that
	// same load only warns.
	applied, _, err := h.appliedModel(r.Context(), env)
	if err != nil {
		h.edge.Log.Error("dispatch_preview_applied", "site_id", siteID, "err", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	m.Loads = withLoads(applied.Loads, req.LoadsTry, env.start)
	applied.Loads = m.Loads
	resp := dispatchPreviewResponse{StartHour: env.start}
	if msg := validateModel(env, m); msg != "" {
		resp.Invalid = msg
		writeJSON(w, http.StatusOK, resp)
		return
	}
	res, err := simulateEnv(env, m)
	if err != nil {
		h.edge.Log.Error("dispatch_preview_lp", "site_id", siteID, "err", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if inForce, err := simulateEnv(env, applied); err == nil {
		excuseLoad(&res, inForce)
	}
	resp.Result = &res
	resp.Offgrid = h.draftOffgrid(r.Context(), env, m, res)
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handlers) dispatchConfirm(w http.ResponseWriter, r *http.Request) {
	siteID, ok := h.requireEdge(w, r, http.MethodPost)
	if !ok {
		return
	}
	var req dispatchDraftRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	env, err := h.loadDispatchEnv(ctx, siteID)
	if err != nil {
		h.edge.Log.Error("dispatch_confirm", "site_id", siteID, "err", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	m, err := req.model(env.start)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	applied, _, err := h.appliedModel(ctx, env)
	if err != nil {
		h.edge.Log.Error("dispatch_confirm_applied", "site_id", siteID, "err", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	// The load is the saved one, not the draft's (ems_plan_block_client.md §5).
	m.Loads = applied.Loads
	if req.CurrentOnly {
		m = currentHourOnly(applied, m)
	}
	if msg := validateModel(env, m); msg != "" {
		writeJSON(w, http.StatusUnprocessableEntity, dispatchConfirmResponse{Invalid: msg})
		return
	}
	res, err := simulateEnv(env, m)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if inForce, err := simulateEnv(env, applied); err == nil {
		excuseLoad(&res, inForce)
	}
	// Known shortfalls the operator can fix must be fixed before the plan
	// is applied (guide §6); load an island hour leaves uncovered is a
	// warning only (ems_planner_offgrid.md §2.2). Hours past the known
	// horizon are saved as intent only. The current hour alone is blocked
	// by its own issue only (§2.8 п. 3).
	blockers, warnings := splitIssues(res.Issues)
	if req.CurrentOnly {
		var own []dispatch.Issue
		for _, x := range blockers {
			if x.Hour == 0 {
				own = append(own, x)
			} else {
				warnings = append(warnings, x)
			}
		}
		blockers = own
	}
	if len(blockers) > 0 {
		writeJSON(w, http.StatusUnprocessableEntity, dispatchConfirmResponse{
			Issues: blockers, ResultHint: "Перед застосуванням виправте позначені інтервали.",
		})
		return
	}
	// The version keeps the actions, limits and permissions; the load
	// lives in its own versions.
	sm := storedFromModel(m, env.start)
	sm.Loads = []dispatchStoredLoad{}
	sm.Overrides = cleanOverrides(req.CfgOverrides)
	payload, err := json.Marshal(sm)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	by := ""
	if p := principalFrom(ctx); p != nil {
		by = p.Email
	}
	ver, err := storage.InsertDispatchVersion(ctx, h.edge.Pool, siteID, req.BaseVersion, by, payload)
	if errors.Is(err, storage.ErrDispatchVersionConflict) {
		writeJSON(w, http.StatusConflict, dispatchConfirmResponse{
			Conflict: true, ResultHint: "План змінив інший користувач. Оновіть сторінку й перенесіть свої зміни.",
		})
		return
	}
	if err != nil {
		h.edge.Log.Error("dispatch_confirm_store", "site_id", siteID, "err", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	pub, err := h.publishDispatch(ctx, siteID)
	if err != nil {
		h.edge.Log.Error("dispatch_confirm_publish", "site_id", siteID, "version", ver.Version, "err", err)
		http.Error(w, "план збережено, але публікація не вдалася: "+err.Error(), http.StatusBadGateway)
		return
	}
	h.edge.Log.Info("dispatch_confirmed", "site_id", siteID, "version", ver.Version, "by", by, "manifest_id", pub.ManifestID)
	writeJSON(w, http.StatusOK, dispatchConfirmResponse{Version: ver.Version, Publish: pub, Warnings: warnings})
}

// splitIssues parts what blocks applying a plan from what only warns.
func splitIssues(issues []dispatch.Issue) (blockers, warnings []dispatch.Issue) {
	for _, x := range issues {
		if x.Blocking {
			blockers = append(blockers, x)
		} else {
			warnings = append(warnings, x)
		}
	}
	return blockers, warnings
}

func (env *dispatchEnv) siteInfo() dispatchSiteInfo {
	return dispatchSiteInfo{
		CapacityKwh: env.site.CapacityKwh, ChargeKw: env.site.ChargeKw, DischargeKw: env.site.DischargeKw,
		ImportKw: env.site.ImportKw, ImportSet: env.importSet,
		SocMinPct: env.site.SocMinPct, SocMaxPct: env.site.SocMaxPct, Eta: env.site.Eta(),
		PvRatedKw: env.params.PvRatedKw, ExportRegime: env.exportRegime, ExportCeilingKw: env.exportCeiling,
		LoadMax7dKw: env.loadMax7d,
	}
}

func tariffsDTO(t economics.Tariffs) dispatchTariffs {
	return dispatchTariffs{
		DistributionUahPerKwh: t.DistributionUahPerKwh, TransmissionUahPerKwh: t.TransmissionUahPerKwh,
		SupplierMarginUah: t.SupplierMarginUahPerKwh, SupplierMarginMode: t.SupplierMarginMode,
		SupplierMarginPct: t.SupplierMarginPct, OtherFeesUahPerKwh: t.OtherFeesUahPerKwh,
		ExportDiscount: t.ExportDiscount, DegradationUahPerKwh: t.DegradationUahPerKwh,
		IncludeVat: t.IncludeVat, VatRate: t.VatRate, RoundtripEfficiency: t.RoundtripEfficiency,
	}
}

func f64p(v float64) *float64 { return &v }
