package edge

import (
	"fmt"
	"time"
)

// ManifestSchemaLite identifies the simplified pre-v1 manifest the MVP
// exchanges. The full signed v1 bundle (ems_manifest_schema.md) arrives
// with MVP-3.
const ManifestSchemaLite = "lite-1"

// FallbackPreset is what the engine runs when no valid manifest is
// available (never received one, or valid_until passed): max own
// consumption, no arbitrage, no grid charge (spec: self_consumption_safe).
const FallbackPreset = "self_consumption_safe"

const (
	PresetSelfConsumption     = "self_consumption"
	PresetSelfConsumptionSafe = "self_consumption_safe"
	PresetEconomicArbitrage   = "economic_arbitrage"
)

// Manifest is the cloud→edge control contract ("manifest-lite"): mode,
// preset, limits, SOC policy and an optional dispatch plan. Served by
// GET /api/v1/edge/manifest and cached on disk by the edge.
type Manifest struct {
	SchemaVersion string    `json:"schema_version"`
	ManifestID    string    `json:"manifest_id"`
	SiteID        string    `json:"site_id"`
	IssuedAt      time.Time `json:"issued_at"`
	ValidFrom     time.Time `json:"valid_from"`
	ValidUntil    time.Time `json:"valid_until"`
	// ManifestSeq grows strictly with every published document of the
	// site (ems_sl_write_cutover.md §4); the edge rejects one that is not
	// newer than the applied. 0 = an older cloud that does not number.
	ManifestSeq int64 `json:"manifest_seq,omitempty"`

	Mode Mode `json:"mode"`
	// WriteEnabled is informational: writing is the device's own flag,
	// so a manifest asking for it is rejected.
	WriteEnabled bool   `json:"write_enabled"`
	Preset       string `json:"preset"`
	// ExportAllowed lets the plan discharge past the local deficit
	// (BESS arbitrage sells at the export tariff). Absent/false in old
	// manifests → the legacy no-export clamp stays in force.
	ExportAllowed bool `json:"export_allowed,omitempty"`

	Limits     ManifestLimits     `json:"limits"`
	GridLimits ManifestGridLimits `json:"grid_limits"`
	SocPolicy  SocPolicy          `json:"soc_policy"`

	Plan *Plan `json:"plan,omitempty"`
	// ManualCommands are the operator's confirmed desk blocks; while one
	// is in force the plan is not used.
	ManualCommands []ManualCommand `json:"manual_commands,omitempty"`
	// Offgrid carries the outages the plan allows down to the deep floor
	// (ems_offgrid_island_generator.md §5.2).
	Offgrid *ManifestOffgrid `json:"offgrid,omitempty"`
	// PCC is «Регулятор обміну з мережею» of the site's settings
	// (ems_mvp_edge_shadow_spec.md §5.4.1): over the config, no restart.
	PCC *ManifestPCC `json:"pcc_regulator,omitempty"`
}

// ManifestPCC is the PCC regulator's figures; 0 in the optional ones
// leaves the config's.
type ManifestPCC struct {
	TargetKw     float64 `json:"target_kw"`
	DeadbandKw   float64 `json:"deadband_kw"`
	WindowS      float64 `json:"window_s,omitempty"`
	SettleS      float64 `json:"settle_s,omitempty"`
	Gain         float64 `json:"gain,omitempty"`
	JumpKw       float64 `json:"jump_kw,omitempty"`
	ExportFastKw float64 `json:"export_fast_kw,omitempty"`
}

// pccConfig is the regulator's figures in force: the manifest's over the
// config's.
func pccConfig(ctl ControlConfig, m *Manifest) ControlConfig {
	if m == nil || m.PCC == nil {
		return ctl
	}
	p := m.PCC
	ctl.PCCTargetKw, ctl.PCCDeadbandKw = p.TargetKw, p.DeadbandKw
	sec := func(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }
	if p.WindowS > 0 {
		ctl.PCCWindow = sec(p.WindowS)
	}
	if p.SettleS > 0 {
		ctl.PCCSettle = sec(p.SettleS)
	}
	if p.Gain > 0 {
		ctl.PCCGain = p.Gain
	}
	if p.JumpKw > 0 {
		ctl.PCCJumpKw = p.JumpKw
	}
	if p.ExportFastKw > 0 {
		ctl.PCCExportFastKw = p.ExportFastKw
	}
	return ctl
}

// ManifestOffgrid is the plan's work without the grid for the edge.
type ManifestOffgrid struct {
	DeepDischarge []DeepWindow `json:"deep_discharge"`
	// Auto: the site plans in «Auto з відключеннями»
	// (ems_planner_offgrid.md §2.10), so without a plan the battery keeps
	// the reserve (rule 5).
	Auto bool `json:"auto,omitempty"`
}

// DeepWindow is one outage of the schedule allowed down to FloorPct.
type DeepWindow struct {
	From     time.Time `json:"from"`
	Until    time.Time `json:"until"`
	FloorPct float64   `json:"floor_pct"`
	By       string    `json:"by,omitempty"`
}

type ManifestLimits struct {
	EssChargeMaxKw    float64 `json:"ess_charge_max_kw,omitempty"`
	EssDischargeMaxKw float64 `json:"ess_discharge_max_kw,omitempty"`
	// EssDischargeEta: what of the battery's energy reaches the bus, the
	// cloud's √roundtrip; 0 = none (ems_offgrid_block_ui.md §13.1 п.39).
	EssDischargeEta float64 `json:"ess_discharge_eta,omitempty"`
}

type ManifestGridLimits struct {
	ImportLimitKw  float64 `json:"import_limit_kw,omitempty"`
	TargetImportKw float64 `json:"target_import_kw,omitempty"`
	PvRatedKw      float64 `json:"pv_rated_kw,omitempty"`
	// ExportCapKw is the site's PCC export ceiling
	// (active_consumer_export_power_cap.md; ЖЕ 850). 0 = not set; the
	// device config does not fill it in.
	ExportCapKw float64 `json:"export_cap_kw,omitempty"`
}

type SocPolicy struct {
	MinEconomicPct float64 `json:"min_economic_pct,omitempty"`
	MaxEconomicPct float64 `json:"max_economic_pct,omitempty"`
	ReservePeakPct float64 `json:"reserve_peak_pct,omitempty"`
}

// Plan is the level-A dispatch trajectory from the cloud planner.
type Plan struct {
	Granularity string         `json:"granularity"` // e.g. "1h", "5m"
	LoadSource  string         `json:"load_source,omitempty"`
	Intervals   []PlanInterval `json:"intervals"`
}

type PlanInterval struct {
	TS           time.Time `json:"ts"`
	EssKw        float64   `json:"ess_kw"` // + discharge / − charge
	SocTargetPct float64   `json:"soc_target_pct,omitempty"`
	Action       string    `json:"action,omitempty"`
	PriceUah     float64   `json:"rdn_uah_per_kwh,omitempty"`
	// DischargeLoadKw/DischargeExportKw split a discharge
	// (ems_planner_offgrid.md §2.9): the part for the site's load, run
	// against the actual deficit, and the part sold, run as planned.
	// Absent (an older cloud): the whole discharge is for the load.
	DischargeLoadKw   *float64 `json:"discharge_load_kw,omitempty"`
	DischargeExportKw *float64 `json:"discharge_export_kw,omitempty"`
	// Offgrid: the cloud planned the hour without the grid. The plan
	// runs only on the grid, so such a row is not run
	// (ems_planner_offgrid.md §2.5).
	Offgrid bool `json:"offgrid,omitempty"`
}

// IntervalDuration parses the plan granularity, defaulting to 1h.
func (p *Plan) IntervalDuration() time.Duration {
	if p == nil || p.Granularity == "" {
		return time.Hour
	}
	d, err := time.ParseDuration(p.Granularity)
	if err != nil || d <= 0 {
		return time.Hour
	}
	return d
}

// IntervalAt returns the plan interval containing t, or nil.
func (p *Plan) IntervalAt(t time.Time) *PlanInterval {
	if p == nil || len(p.Intervals) == 0 {
		return nil
	}
	d := p.IntervalDuration()
	for i := range p.Intervals {
		iv := &p.Intervals[i]
		if !t.Before(iv.TS) && t.Before(iv.TS.Add(d)) {
			return iv
		}
	}
	return nil
}

// ActiveAt reports whether the manifest's validity window contains t.
func (m *Manifest) ActiveAt(t time.Time) bool {
	if m == nil {
		return false
	}
	if !m.ValidFrom.IsZero() && t.Before(m.ValidFrom) {
		return false
	}
	if !m.ValidUntil.IsZero() && t.After(m.ValidUntil) {
		return false
	}
	return true
}

// ValidateForEdge rejects a manifest outright rather than obeying part
// of it. Writing is the device's own flag, so a manifest asking for it
// is refused, as is any mode beyond monitor|shadow.
func (m *Manifest) ValidateForEdge(siteID string) error {
	if m.SiteID != siteID {
		return fmt.Errorf("manifest: site_id %q does not match this edge (%q)", m.SiteID, siteID)
	}
	if m.WriteEnabled {
		return fmt.Errorf("manifest: write_enabled=true rejected — writing is switched on only on the device")
	}
	switch m.Mode {
	case ModeMonitor, ModeShadow:
	default:
		return fmt.Errorf("manifest: mode %q rejected — supported: monitor|shadow", m.Mode)
	}
	if m.ManifestID == "" {
		return fmt.Errorf("manifest: manifest_id is required")
	}
	if m.ManifestSeq < 0 {
		return fmt.Errorf("manifest: manifest_seq %d is negative", m.ManifestSeq)
	}
	if m.GridLimits.ExportCapKw < 0 || m.Limits.EssChargeMaxKw < 0 || m.Limits.EssDischargeMaxKw < 0 {
		return fmt.Errorf("manifest: negative limit")
	}
	if p := m.SocPolicy; p.MinEconomicPct < 0 || p.MaxEconomicPct > 100 ||
		(p.MaxEconomicPct > 0 && p.MinEconomicPct >= p.MaxEconomicPct) {
		return fmt.Errorf("manifest: SOC policy %v…%v%% out of range", p.MinEconomicPct, p.MaxEconomicPct)
	}
	if p := m.PCC; p != nil && (p.TargetKw < 0 || p.TargetKw > 50 || p.DeadbandKw < 3 || p.DeadbandKw > 50 ||
		p.WindowS < 0 || p.WindowS > 60 || p.SettleS < 0 || p.SettleS > 60 || p.Gain < 0 || p.Gain > 1 ||
		p.JumpKw < 0 || p.JumpKw > 500 || p.ExportFastKw < 0 || p.ExportFastKw > 500) {
		return fmt.Errorf("manifest: PCC regulator %+v out of range", *p)
	}
	if p := m.Plan; p != nil {
		for _, iv := range p.Intervals {
			if (iv.DischargeLoadKw != nil && *iv.DischargeLoadKw < 0) || (iv.DischargeExportKw != nil && *iv.DischargeExportKw < 0) {
				return fmt.Errorf("manifest: plan %v: negative discharge part", iv.TS)
			}
		}
	}
	if o := m.Offgrid; o != nil {
		for _, w := range o.DeepDischarge {
			if !w.Until.After(w.From) || w.FloorPct < 0 || w.FloorPct > 100 {
				return fmt.Errorf("manifest: deep discharge %v…%v to %v%% rejected", w.From, w.Until, w.FloorPct)
			}
		}
	}
	return validateManualCommands(m.ManualCommands)
}

// AcceptAfter checks a validated manifest against the one applied: the
// number must grow, and while writing is on it must be there at all.
func (m *Manifest) AcceptAfter(appliedSeq int64, writing bool) error {
	if writing && m.ManifestSeq == 0 {
		return fmt.Errorf("manifest: unnumbered manifest rejected while writing is on")
	}
	if m.ManifestSeq > 0 && appliedSeq > 0 && m.ManifestSeq <= appliedSeq {
		return fmt.Errorf("manifest: manifest_seq %d is not newer than applied %d", m.ManifestSeq, appliedSeq)
	}
	return nil
}
