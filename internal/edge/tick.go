package edge

import (
	"fmt"
	"math"
	"time"
)

// Data quality per the MVP spec §6.
const (
	QualityOK        = "ok"
	QualityStale     = "stale"
	QualityEstimated = "estimated"
	QualityFault     = "fault"
)

// Tick is one normalized telemetry snapshot (spec §6). Pointer fields
// are nil when the backing register was not read this tick (e.g. the
// ESS SmartLogger of a dual site is down). Values carries every decoded
// metric_key with its raw catalog-scaled value so the cloud ingest can
// store the exact same rows the VM collector would have written.
type Tick struct {
	SiteID          string    `json:"site_id"`
	TS              time.Time `json:"ts"`
	SourceTimestamp time.Time `json:"source_timestamp"`
	EdgeReceivedAt  time.Time `json:"edge_received_at"`
	Topology        string    `json:"topology"`

	PVPowerKw         *float64 `json:"pv_power_kw,omitempty"`
	ESSPowerKw        *float64 `json:"ess_power_kw,omitempty"` // + discharge / − charge
	GridPowerKw       *float64 `json:"grid_power_kw,omitempty"`
	LoadPowerKw       *float64 `json:"load_power_kw,omitempty"`
	SocPercent        *float64 `json:"soc_percent,omitempty"`
	ESSChargeMaxKw    *float64 `json:"ess_charge_max_kw,omitempty"`
	ESSDischargeMaxKw *float64 `json:"ess_discharge_max_kw,omitempty"`
	PCSShutdown       *bool    `json:"pcs_shutdown,omitempty"`

	DataQuality string             `json:"data_quality"`
	Values      map[string]float64 `json:"values,omitempty"`
}

// reading is one successful (or failed) poll of a single SmartLogger.
type reading struct {
	role   DeviceRole
	host   string
	at     time.Time
	values map[string]float64
	err    error
}

// Normalizer merges per-device readings into 1-second ticks and
// classifies data quality:
//
//	ok        - every expected role reported within staleAfter
//	stale     - some role's last data is older than staleAfter
//	estimated - ok, but load_power_kw was derived from the node balance
//	            (one logger; on two the balance is the way, still ok)
//	fault     - a role has never reported or is older than faultAfter
type Normalizer struct {
	siteID     string
	topology   Topology
	essSign    float64
	gridSign   float64
	expected   []DeviceRole
	staleAfter time.Duration
	faultAfter time.Duration

	last map[DeviceRole]reading

	lastSoc   float64
	lastSocAt time.Time

	load *loadSmoother
}

// A logger reads SOC 0 for a second or two while the PCS stops or comes
// up (ze 17.11 15:25:37 and 15:35:57: 87.4 %, 0, 87.4 %). A battery does
// not lose its charge in a second, so such a 0 is no reading; one that
// lasts past socBlinkWindow, or follows a SOC already near 0, is taken.
const (
	socBlinkFloorPct = 5.0
	socBlinkWindow   = 5 * time.Minute
)

func (n *Normalizer) dropSocBlink(now time.Time, values map[string]float64) {
	v, ok := values["soc_percent"]
	if !ok {
		return
	}
	if v > 0 {
		n.lastSoc, n.lastSocAt = v, now
		return
	}
	if n.lastSoc >= socBlinkFloorPct && now.Sub(n.lastSocAt) <= socBlinkWindow {
		delete(values, "soc_percent")
	}
}

func NewNormalizer(cfg *Config) *Normalizer {
	expected := make([]DeviceRole, 0, len(cfg.SmartLogger.Devices))
	for _, d := range cfg.SmartLogger.Devices {
		expected = append(expected, d.Role)
	}
	poll := cfg.SmartLogger.PollInterval
	stale := 3 * poll
	if stale < 5*time.Second {
		stale = 5 * time.Second
	}
	return &Normalizer{
		siteID:     cfg.SiteID,
		topology:   cfg.SmartLogger.Topology,
		essSign:    cfg.EffectiveEssSign(),
		gridSign:   cfg.EffectiveGridSign(),
		expected:   expected,
		staleAfter: stale,
		faultAfter: 30 * time.Second,
		last:       map[DeviceRole]reading{},
		load:       &loadSmoother{window: cfg.Control.LoadSmoothing},
	}
}

// Observe records the latest reading of a device role. Failed polls
// (r.err != nil) do not overwrite the last good values; freshness decay
// alone downgrades quality.
func (n *Normalizer) Observe(r reading) {
	if r.err != nil {
		return
	}
	n.last[r.role] = r
}

// ESSReadAt is when the battery's logger last answered; zero = never.
func (n *Normalizer) ESSReadAt() time.Time {
	if n == nil {
		return time.Time{}
	}
	if r, ok := n.last[RoleESS]; ok {
		return r.at
	}
	return n.last[RoleAll].at
}

// BuildTick merges the freshest values per role into one Tick at `now`.
func (n *Normalizer) BuildTick(now time.Time) Tick {
	values := map[string]float64{}
	quality := QualityOK
	for _, role := range n.expected {
		r, ok := n.last[role]
		if !ok || now.Sub(r.at) > n.faultAfter {
			quality = QualityFault
			continue
		}
		if now.Sub(r.at) > n.staleAfter && quality != QualityFault {
			quality = QualityStale
		}
		for k, v := range r.values {
			values[k] = v
		}
	}
	n.dropSocBlink(now, values)
	t := buildTickFromValues(n.siteID, n.topology, n.essSign, n.gridSign, now, values, quality)
	n.load.smooth(&t)
	return t
}

// buildTickFromValues maps raw metric_key values into the normalized
// tick fields. Shared by the live normalizer and the replay harness so
// both paths produce byte-identical decisions for the same inputs.
func buildTickFromValues(
	siteID string,
	topology Topology,
	essSign, gridSign float64,
	ts time.Time,
	values map[string]float64,
	quality string,
) Tick {
	t := Tick{
		SiteID:          siteID,
		TS:              ts.UTC(),
		SourceTimestamp: ts.UTC(),
		EdgeReceivedAt:  time.Now().UTC(),
		Topology:        string(topology),
		Values:          values,
	}

	if v, ok := values["active_pv_power_kw"]; ok {
		t.PVPowerKw = f64ptr(v)
	}
	if v, ok := values["active_ess_power_kw"]; ok {
		t.ESSPowerKw = f64ptr(v * essSign)
	}
	if v, ok := values["grid_connected_active_power_kw"]; ok {
		t.GridPowerKw = f64ptr(v * gridSign)
	}
	// On two loggers 40503 of the PV logger is the sun plus the import,
	// without the battery on the other one (ems_mvp_edge_shadow_spec.md
	// §5.4, ze 30.11): the load is the node balance alone, and 40503 goes
	// to the telemetry as sl_load_power_kw, for the reconciliation only.
	dual := topology == TopologyDual
	if v, ok := values["load_power_kw"]; ok {
		if dual {
			values[KeySLLoadPower] = v
			delete(values, "load_power_kw")
		} else {
			t.LoadPowerKw = f64ptr(v)
		}
	}
	if v, ok := values["soc_percent"]; ok {
		t.SocPercent = f64ptr(v)
	}
	if v, ok := values["ess_charge_max_kw"]; ok {
		t.ESSChargeMaxKw = f64ptr(v)
	}
	if v, ok := values["ess_discharge_max_kw"]; ok {
		t.ESSDischargeMaxKw = f64ptr(v)
	}
	if v, ok := values["pcs_shutdown"]; ok {
		b := v != 0
		t.PCSShutdown = &b
	}

	// The node balance (spec §5.4): load ≈ pv + ess + grid with ess +
	// discharge and grid + import both feeding the load. A fallback on one
	// logger; on two the way, and the telemetry's load_power_kw.
	if t.LoadPowerKw == nil && t.PVPowerKw != nil && t.ESSPowerKw != nil && t.GridPowerKw != nil {
		load := *t.PVPowerKw + *t.ESSPowerKw + *t.GridPowerKw
		if load < 0 {
			load = 0
		}
		t.LoadPowerKw = f64ptr(round3(load))
		switch {
		case dual:
			values["load_power_kw"] = round3(load)
		case quality == QualityOK:
			quality = QualityEstimated
		}
	}

	t.DataQuality = quality
	return t
}

// KeySLLoadPower is 40503 of the PV logger on two loggers, kept for the
// reconciliation (ems_mvp_edge_shadow_spec.md §5.4).
const KeySLLoadPower = "sl_load_power_kw"

// loadSmoother is the load the controller sees on two loggers: the
// balance's mean over the last window (control.load_smoothing). Its
// terms come from two loggers at different moments and the PCC meter
// lags 2–3 s, so a raw balance swings the setpoint (§5.4).
type loadSmoother struct {
	window  time.Duration
	samples []loadSample
}

type loadSample struct {
	at time.Time
	kw float64
}

// smooth replaces t's load with the window's mean; a tick without the
// balance starts the window over.
func (s *loadSmoother) smooth(t *Tick) {
	if s == nil || s.window <= 0 || t.Topology != string(TopologyDual) {
		return
	}
	if t.LoadPowerKw == nil {
		s.samples = s.samples[:0]
		return
	}
	s.samples = append(s.samples, loadSample{at: t.TS, kw: *t.LoadPowerKw})
	keep := s.samples[:0]
	for _, x := range s.samples {
		if t.TS.Sub(x.at) < s.window && !x.at.After(t.TS) {
			keep = append(keep, x)
		}
	}
	s.samples = keep
	sum := 0.0
	for _, x := range keep {
		sum += x.kw
	}
	t.LoadPowerKw = f64ptr(round3(sum / float64(len(keep))))
}

func f64ptr(v float64) *float64 { return &v }

func round3(v float64) float64 { return math.Round(v*1000) / 1000 }

// slAlarmWordKeys are the metric keys of the SmartLogger alarm words
// (registers 50000…50007, Issue 52 Alarm 1…8), in order. Words 7–8
// are optional: a firmware that refuses them is recorded and the
// poll falls back to six.
var slAlarmWordKeys = []string{
	"sl_alarm_1", "sl_alarm_2", "sl_alarm_3",
	"sl_alarm_4", "sl_alarm_5", "sl_alarm_6",
	"sl_alarm_7", "sl_alarm_8",
}

// SLAlarmWords extracts the polled alarm words from the tick. The
// slice is as long as the highest word that was actually read (6 or
// 8). The second return is false when none of the words were polled
// at all (old catalog, replay CSV without the columns) — absence must
// not be confused with "all clear", but it must not fake an alarm either.
func (t Tick) SLAlarmWords() ([]uint16, bool) {
	n := 0
	for i, k := range slAlarmWordKeys {
		if _, ok := t.Values[k]; ok && i+1 > n {
			n = i + 1
		}
	}
	if n == 0 {
		return nil, false
	}
	words := make([]uint16, n)
	for i := 0; i < n; i++ {
		if v, ok := t.Values[slAlarmWordKeys[i]]; ok {
			words[i] = uint16(v)
		}
	}
	return words, true
}

// SLAlarmActive reports whether any polled alarm word is non-zero.
func (t Tick) SLAlarmActive() bool {
	words, ok := t.SLAlarmWords()
	if !ok {
		return false
	}
	for _, w := range words {
		if w != 0 {
			return true
		}
	}
	return false
}

// slAlarmHex renders the words for events and the health snapshot:
// "0x0" for zero, "0x0010"-style for non-zero (mirrors the spec's UI
// example `A2=0x0010`).
func slAlarmHex(words []uint16) []string {
	out := make([]string, len(words))
	for i, w := range words {
		if w == 0 {
			out[i] = "0x0"
		} else {
			out[i] = fmt.Sprintf("0x%04x", w)
		}
	}
	return out
}
