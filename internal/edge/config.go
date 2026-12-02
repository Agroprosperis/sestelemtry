// Package edge implements the EMS edge controller that runs on the
// on-site Siemens IOT2050: SmartLogger polling, tick normalization,
// the SQLite black box, shadow control and the uplink to the central
// sestelemetry API.
//
// Spec: ems-spec docs/specs/ems_mvp_edge_shadow_spec.md (MVP-0..2).
package edge

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Topology mirrors the site topologies from the energy-flow spec: one
// SmartLogger covering PV+ESS, or two boxes split by role (ze).
type Topology string

const (
	TopologySingle Topology = "single_smartlogger"
	TopologyDual   Topology = "dual_smartlogger"
)

// DeviceRole tells the poller which default register set a SmartLogger
// is responsible for.
type DeviceRole string

const (
	RoleAll DeviceRole = "all" // single topology: PV + ESS on one box
	RolePV  DeviceRole = "pv"
	RoleESS DeviceRole = "ess"
)

// Mode is the control mode: monitor (telemetry only) or shadow (the
// engine decides every second). Whether its decisions reach the
// SmartLogger is not a mode at all but the device's own write flag
// (WriteGate), off unless a person turns it on.
type Mode string

const (
	ModeMonitor Mode = "monitor"
	ModeShadow  Mode = "shadow"
)

// Device is one SmartLogger endpoint.
type Device struct {
	Role           DeviceRole    `yaml:"role"`
	Host           string        `yaml:"host"`
	Port           int           `yaml:"port"`
	UnitID         *int          `yaml:"unit_id"` // pointer: explicit 0 is a valid unit id
	ConnectTimeout time.Duration `yaml:"connect_timeout"`
	RequestTimeout time.Duration `yaml:"request_timeout"`
	// MetricKeys overrides the role's default register whitelist.
	MetricKeys []string `yaml:"metric_keys"`
	// Meter is the grid meter read through this SmartLogger under its
	// own unit id (ze: DTSU666-HW, RS485 address 11, on the PV logger).
	// Nil = no meter behind this box.
	Meter *MeterConfig `yaml:"meter"`
}

// MeterConfig addresses a meter on the SmartLogger's RS485 bus. The
// unit id is the meter's RS485 address, configured per site.
type MeterConfig struct {
	UnitID   int           `yaml:"unit_id"`
	Interval time.Duration `yaml:"interval"`
}

// EffectiveUnitID resolves the pointer with the repo-wide default of 99
// (the unit id observed on the field per PCAP; the vendor doc says 0,
// so sites that need it set `unit_id: 0` explicitly).
func (d Device) EffectiveUnitID() int {
	if d.UnitID == nil {
		return 99
	}
	return *d.UnitID
}

type SmartLogger struct {
	Topology     Topology      `yaml:"topology"`
	PollInterval time.Duration `yaml:"poll_interval"`
	Devices      []Device      `yaml:"devices"`
	// AlarmWords is how many alarm words to read, chosen before the test
	// from the loggers' firmware (cutover §6): 6 = the older map
	// (50000…50005); 0 or 8 = Issue 52 (…50007), falling back to six if
	// the logger refuses the last two.
	AlarmWords int `yaml:"alarm_words"`
}

type EdgeIdentity struct {
	EdgeID   string `yaml:"edge_id"`
	Platform string `yaml:"platform"`
}

type BlackboxConfig struct {
	Enabled         bool   `yaml:"enabled"`
	DBPath          string `yaml:"db_path"`
	RetentionDays   int    `yaml:"retention_days"`
	DiskCriticalPct int    `yaml:"disk_critical_pct"`
}

type UplinkConfig struct {
	Enabled           bool          `yaml:"enabled"`
	BaseURL           string        `yaml:"base_url"`
	BatchPath         string        `yaml:"batch_path"`
	HeartbeatPath     string        `yaml:"heartbeat_path"`
	ManifestPath      string        `yaml:"manifest_path"`
	BatchInterval     time.Duration `yaml:"batch_interval"`
	BatchMaxRecords   int           `yaml:"batch_max_records"`
	HeartbeatInterval time.Duration `yaml:"heartbeat_interval"`
	HTTPTimeout       time.Duration `yaml:"http_timeout"`
	// SiteTokenEnv names the environment variable holding the Bearer
	// token for this site. The token itself never appears in YAML.
	SiteTokenEnv string `yaml:"site_token_env"`
}

// Token reads the per-site Bearer token from the configured env var.
func (u UplinkConfig) Token() string {
	if u.SiteTokenEnv == "" {
		return ""
	}
	return strings.TrimSpace(os.Getenv(u.SiteTokenEnv))
}

type ManifestConfig struct {
	PollInterval time.Duration `yaml:"poll_interval"`
	CachePath    string        `yaml:"cache_path"`
}

type ControlConfig struct {
	Mode     Mode          `yaml:"mode"`
	Preset   string        `yaml:"preset"`
	Interval time.Duration `yaml:"interval"`
	Write    WriteConfig   `yaml:"write"`
	// LoadSmoothing is the window of the controller's load on two loggers,
	// the node balance's mean (ems_mvp_edge_shadow_spec.md §5.4: 5 s);
	// negative = the raw balance.
	LoadSmoothing time.Duration `yaml:"load_smoothing"`
	// The regulator of «Покривати споживання» and «Заряд надлишком СЕС»
	// on the PCC (40505, ems_mvp_edge_shadow_spec.md §5.4.1): the mean
	// over PCCWindow, held at PCCTargetKw ± PCCDeadbandKw import; a step
	// of PCCGain × the deviation, the whole of it past PCCJumpKw; then
	// PCCSettle without steps or readings. Two readings below
	// −PCCExportFastKw take the export off at once.
	PCCWindow       time.Duration `yaml:"pcc_window"`
	PCCTargetKw     float64       `yaml:"pcc_target_kw"`
	PCCDeadbandKw   float64       `yaml:"pcc_deadband_kw"`
	PCCGain         float64       `yaml:"pcc_gain"`
	PCCSettle       time.Duration `yaml:"pcc_settle"`
	PCCJumpKw       float64       `yaml:"pcc_jump_kw"`
	PCCExportFastKw float64       `yaml:"pcc_export_fast_kw"`
	// PlanFallback is ems_planner_offgrid.md §2.10 rule 5: on a site in
	// «Auto з відключеннями» (the manifest says so) with no plan to go
	// by — the manifest expired, no word from the cloud for
	// PlanFallbackAfter, no plan for the hour — the battery charges on
	// the grid to PlanFallbackTargetPct and holds. Off until checked on
	// the site.
	PlanFallbackEnabled   bool          `yaml:"plan_fallback_enabled"`
	PlanFallbackAfter     time.Duration `yaml:"plan_fallback_after"`
	PlanFallbackTargetPct float64       `yaml:"plan_fallback_target_pct"`
}

// WriteConfig tunes the SmartLogger write path (ems_sl_write_cutover.md
// §4, §12). Nothing here turns writing on: that is the device flag.
type WriteConfig struct {
	// StatePath is the write flag file; default next to the manifest cache.
	StatePath string `yaml:"state_path"`
	// PinPath is the hash of the PIN that turns writing on (ems-edge
	// -set-write-pin); default next to the write flag. No file, no
	// writing.
	PinPath string `yaml:"pin_path"`
	// InitialHold keeps the battery at 0 kW after writing is turned on
	// (cutover §3: щонайменше 15 хвилин на нулі).
	InitialHold time.Duration `yaml:"initial_hold"`
	// FirstCommandMaxKw caps every non-zero command until the battery has
	// followed one (cutover §4: перша ненульова ≤ 100 кВт).
	FirstCommandMaxKw float64 `yaml:"first_command_max_kw"`
	// SocMinPct/SocMaxPct are the hard SOC window of every written
	// command, whatever the manifest says (cutover §4: 20–90 %).
	SocMinPct float64 `yaml:"soc_min_pct"`
	SocMaxPct float64 `yaml:"soc_max_pct"`
	// PVInterval/ESSInterval are how often each logger's setpoints are
	// rewritten (cutover §12.1: СЕС ~2 с, УЗЕ ~3 с).
	PVInterval  time.Duration `yaml:"pv_interval"`
	ESSInterval time.Duration `yaml:"ess_interval"`
	// TolerateStoppedESSRefusal treats the battery logger like the PV
	// logger: refusing 40381/40386 with exception 4 is expected while the
	// battery is stopped (40540 ≠ 0). Off by default: the developer brief
	// (§9.1 п. 2) makes every battery logger refusal a WRITE_FAULT. It is
	// the owner's switch for a logger that turns out to refuse setpoints
	// for a stopped battery at the hand-over.
	TolerateStoppedESSRefusal bool `yaml:"tolerate_stopped_ess_refusal"`
}

// LocalUIConfig is the on-device web console (spec ems_ui_edge_vs_cloud
// §2: стан + діагностика + emergency override; не повний планувальник).
// Enabled by default on :8081, LAN-only by network design. Every request
// needs the console login (HTTP Basic, set with ems-edge
// -set-console-password); turning SmartLogger writing on also takes the
// device PIN.
type LocalUIConfig struct {
	Enabled *bool  `yaml:"enabled"`
	Listen  string `yaml:"listen"`
	// PasswordPath is the hash of the console login; default next to
	// the write PIN. No file, no console (503).
	PasswordPath string `yaml:"password_path"`
}

// On reports whether the console should run (default true when the
// config omits the section).
func (l LocalUIConfig) On() bool { return l.Enabled == nil || *l.Enabled }

type GridLimits struct {
	ImportLimitKw  float64 `yaml:"import_limit_kw"`
	TargetImportKw float64 `yaml:"target_import_kw"`
	// ExportCapKw is the PCC export ceiling while no manifest is active.
	// An active manifest's ceiling (the site's «Налаштування») always
	// wins, even when it has none.
	ExportCapKw float64 `yaml:"export_cap_kw"`
}

type PVLimits struct {
	RatedKw float64 `yaml:"rated_kw"`
}

type BessLimits struct {
	// RatedPowerKw/RatedCapacityKwh are ILLUSTRATIVE FORM ONLY
	// (diagnostics spec §4.1): the shadow engine takes power policy
	// exclusively from manifest limits (паспорт/«Обмеження» ladder in
	// the cloud) and the dynamic SL registers 40490/40492. Neither the
	// engine nor the local console reads them (the ze «324» incident).
	RatedPowerKw      float64 `yaml:"rated_power_kw"`
	RatedCapacityKwh  float64 `yaml:"rated_capacity_kwh"`
	SocMinEconomicPct float64 `yaml:"soc_min_economic_pct"`
	SocMaxEconomicPct float64 `yaml:"soc_max_economic_pct"`
	// Site passport for the bess_inventory health check (diagnostics
	// spec §7.3): compared against SL 40398/40484/40488. Mismatch is a
	// warning, never a dispatch block. Zero = not configured, check
	// skipped. ze: 864 / 1720 / 8.
	PassportKw       float64 `yaml:"passport_kw"`
	PassportKwh      float64 `yaml:"passport_kwh"`
	PassportEssCount int     `yaml:"passport_ess_count"`
}

type Limits struct {
	Grid GridLimits `yaml:"grid"`
	PV   PVLimits   `yaml:"pv"`
	Bess BessLimits `yaml:"bess"`
}

// InverterDiagnostics configures the slow remapped-51xxx poll of the
// PV SmartLogger (diagnostics spec §6). DeviceAddresses are RS-485
// addresses on the PV SL (ze: 12…23, confirmed by Encombi PCAP) — NOT
// FusionSolar SNs and NOT "1..N because N inverters". An empty list
// disables the poll entirely (the fleet panel is then hidden; alarm
// words 50000…50005 are still read in the 1s ESS poll).
type InverterDiagnostics struct {
	DeviceAddresses []int          `yaml:"device_addresses"`
	PollInterval    time.Duration  `yaml:"poll_interval"`
	Labels          map[int]string `yaml:"labels"`
}

type DiagnosticsConfig struct {
	Inverters InverterDiagnostics `yaml:"inverters"`
}

// EncombiConfig is the IoT2050's own read of the Encombi controller
// (ems_offgrid_island_generator.md §4.1): discrete inputs 20500, the
// generator meter and the bus voltage, FC04, unit 1. Read only, never
// written. Off by default: without it the edge knows no power mode and
// behaves exactly as before.
type EncombiConfig struct {
	Enabled        bool          `yaml:"enabled"`
	Host           string        `yaml:"host"`
	Port           int           `yaml:"port"`
	UnitID         int           `yaml:"unit_id"`
	PollInterval   time.Duration `yaml:"poll_interval"`
	ConnectTimeout time.Duration `yaml:"connect_timeout"`
	RequestTimeout time.Duration `yaml:"request_timeout"`
	// StaleAfter: older data makes the power mode unknown (§4.2: 5 s).
	StaleAfter time.Duration `yaml:"stale_after"`
	// Debounce: a new power mode is taken once it holds this long
	// (§4.2: 2 s).
	Debounce time.Duration `yaml:"debounce"`
	// BusLiveMinV is the bus phase voltage from which the bus counts as
	// live.
	BusLiveMinV float64 `yaml:"bus_live_min_v"`
	// GridHold: Encombi's data gone while the grid fed the bus, the run
	// keeps its last setpoint this long, then 0 (§4.3, 29.11: 30 s).
	GridHold time.Duration `yaml:"grid_hold"`
}

// OffgridConfig holds the site figures of work without the grid
// (ems_offgrid_island_generator.md §3, §6; ems_offgrid_advice.md §12).
type OffgridConfig struct {
	GeneratorRatedKw  float64 `yaml:"generator_rated_kw"`
	GeneratorMinKw    float64 `yaml:"generator_min_kw"`
	GeneratorTargetKw float64 `yaml:"generator_target_kw"`
	// IslandSocFloorPct is the lowest charge without the grid.
	IslandSocFloorPct float64 `yaml:"island_soc_floor_pct"`
	// IslandSocFloorAllowedPct is the lowest an outage may be allowed to
	// go, by the plan or the console's PIN button (§5.2: 10 %); never
	// under the vendor's 5 %.
	IslandSocFloorAllowedPct float64 `yaml:"island_soc_floor_allowed_pct"`
	// IslandPowerMaxKw caps the island load (Huawei: 2/3 of the rating).
	IslandPowerMaxKw float64 `yaml:"island_power_max_kw"`

	// GeneratorEnabled opens «Пуск УЗЕ з генератором» and the generator
	// control (§6). Off by default; needs encombi.
	GeneratorEnabled bool `yaml:"generator_enabled"`
	// GeneratorStepKw caps how much a battery charge grows per second;
	// GeneratorDeadbandKw is the band around the target left alone.
	GeneratorStepKw     float64 `yaml:"generator_step_kw"`
	GeneratorDeadbandKw float64 `yaml:"generator_deadband_kw"`
	// GeneratorReverseAfter: the generator at or below 0 kW this long is
	// reverse power (§6: 2 s).
	GeneratorReverseAfter time.Duration `yaml:"generator_reverse_after"`
	// GeneratorChargeHold: Encombi data older than this takes the charge
	// to 0 as well (§6: 30 s).
	GeneratorChargeHold time.Duration `yaml:"generator_charge_hold"`
	// GeneratorPVRampKw: the PV ceiling on the generator rises by at most
	// this per second (§6 п. 7); measured on the test.
	GeneratorPVRampKw float64 `yaml:"generator_pv_ramp_kw"`
	// GeneratorLoadDropReserveKw is the largest sudden loss of load the
	// generator must ride out above 0 (offgrid §6 rule 11): the PV ceiling
	// keeps it at no less than this. 0 = off.
	GeneratorLoadDropReserveKw float64 `yaml:"generator_load_drop_reserve_kw"`
	// GeneratorPVCutDelay: under the minimum a battery charge that has not
	// risen this long lowers the sun (offgrid §8.2; 3 s — shorter would
	// answer a single reading).
	GeneratorPVCutDelay time.Duration `yaml:"generator_pv_cut_delay"`

	// IslandActionsEnabled lets «Пуск острова» and «Зупинка острова» do
	// anything (§4.4, §5). Off until the vendor answers; even on, the
	// writer refuses 44365 = 1 unless IslandVSGAllowed.
	IslandActionsEnabled bool `yaml:"island_actions_enabled"`
	// IslandVSGAllowed lifts the writer's ban on 44365 = 1 (§7, E5) for
	// the VSG step of «Пуск острова» alone. The owner turns it on once
	// the test order is approved.
	IslandVSGAllowed bool `yaml:"island_vsg_allowed"`
	// IslandStartMinSocPct: «Пуск острова» needs more charge than this.
	IslandStartMinSocPct float64 `yaml:"island_start_min_soc_pct"`
	// IslandSocWarnPct: «запускайте генератор» (§5.2: 30 %).
	IslandSocWarnPct float64 `yaml:"island_soc_warn_pct"`
	// IslandPVFullSocPct: above it the PV ceiling drops to the load.
	IslandPVFullSocPct float64 `yaml:"island_pv_full_soc_pct"`
	// IslandSwitchHold: the switch must sit in VSG this long before the
	// start, and away from VSG this long to stop the island.
	IslandSwitchHold time.Duration `yaml:"island_switch_hold"`
	// SwitchOffHold: the switch in OFF this long on the grid stops the
	// battery (§4.3 rule 7, as Encombi does); unset = IslandSwitchHold.
	SwitchOffHold time.Duration `yaml:"switch_off_hold"`
	// SwitchTransitionsEnabled: with writing on, the cabinet switch and
	// the power mode start and stop the battery, the island and the sun
	// by themselves, through the buttons' own gates (§4.3 rule 8). Off
	// until every row of the rule has been checked on the site.
	SwitchTransitionsEnabled bool `yaml:"switch_transitions_enabled"`
	// AutoStartGridStable: the grid, or the generator, on the bus this
	// long before the switch starts the battery (§4.3 rule 8; Huawei's
	// slide 36).
	AutoStartGridStable time.Duration `yaml:"auto_start_grid_stable"`
	// The sequence's pause between steps and its waits (§5.1: settings,
	// not constants; the order and the pauses wait for the vendor).
	IslandStepPause    time.Duration `yaml:"island_step_pause"`
	IslandVSGTimeout   time.Duration `yaml:"island_vsg_timeout"`
	IslandStartTimeout time.Duration `yaml:"island_start_timeout"`
	IslandStopTimeout  time.Duration `yaml:"island_stop_timeout"`
	// IslandRetryAfter: a failed start may be pressed again only after
	// the device off time set in the logger.
	IslandRetryAfter time.Duration `yaml:"island_retry_after"`

	// IslandBlackStart: the island comes up by a black start (§5.1). Unset
	// = on; false only bars «Пуск острова»: no entry by 40199 in VSG onto
	// a dead bus, whatever the config.
	IslandBlackStart *bool `yaml:"island_black_start"`
	// IslandBlackStartMode is how the island black-starts (§5.1):
	// one_click — 44362 = 0, as Encombi does (default); stepwise —
	// 44360 = 3 or 1, then 2.
	IslandBlackStartMode string `yaml:"island_black_start_mode"`
	// IslandVSGBeforeBlackStart: 44365 = 1 and the pause before 44362
	// (slide 36's order, untried with 44362 on site). Off by default:
	// Encombi writes no 44365 = 1 on its way in.
	IslandVSGBeforeBlackStart bool `yaml:"island_vsg_before_black_start"`
	// IslandOneClickTimeout: no island this long after 44362 is a failure;
	// nothing ends the entry sooner but «Зупинка острова» or 44361 = 5.
	IslandOneClickTimeout time.Duration `yaml:"island_one_click_timeout"`
	// IslandPowerRefPeriod: in the island 40381 repeats 40392 this often,
	// the battery's reference power (§5.2; Huawei slide 29: 2–3 s).
	IslandPowerRefPeriod time.Duration `yaml:"island_power_ref_period"`
	// IslandQuickPrepMaxDead: a bus this edge saw go dead no longer ago
	// takes the quick preparation (44360 = 3), else the normal one (1).
	IslandQuickPrepMaxDead time.Duration `yaml:"island_quick_prep_max_dead"`
	// IslandQuickPrepAck: 44361 shows 1 or 2 this soon after 3, or the
	// normal preparation follows.
	IslandQuickPrepAck time.Duration `yaml:"island_quick_prep_ack"`
	// The black start's waits: the preparation (quick, normal) to
	// 44361 = 2, the voltage to 44361 = 4.
	IslandQuickPrepTimeout time.Duration `yaml:"island_quick_prep_timeout"`
	IslandPrepTimeout      time.Duration `yaml:"island_prep_timeout"`
	IslandVoltageTimeout   time.Duration `yaml:"island_voltage_timeout"`
	// IslandPVChargeMaxPct: in an island the sun charges the battery at
	// no more than this share of its largest charge power (§5.2).
	IslandPVChargeMaxPct float64 `yaml:"island_pv_charge_max_pct"`
	// IslandPVRampKw: in the island the PV ceiling rises by at most this
	// per second, and falls at once (§5.2; Encombi 21.06: 0 → 485 kW in
	// 15 min), so a low load does not get the sun's charge in one jolt.
	IslandPVRampKw float64 `yaml:"island_pv_ramp_kw"`
	// GridStableAfter: voltage back on an incomer this long without a
	// break is the grid back (§5.2, the vendor's 60 s).
	GridStableAfter time.Duration `yaml:"grid_stable_after"`
}

// BlackStart: «Пуск острова» black-starts (§5.1); off, it is barred.
func (og OffgridConfig) BlackStart() bool { return og.IslandBlackStart == nil || *og.IslandBlackStart }

// VSGFirst: 44365 = 1 goes before the black start — always by the
// stepwise one, by 44362 only when set.
func (og OffgridConfig) VSGFirst() bool { return !og.OneClick() || og.IslandVSGBeforeBlackStart }

// Black start modes (§5.1).
const (
	BlackStartOneClick = "one_click"
	BlackStartStepwise = "stepwise"
)

// OneClick: order Б by 44362 = 0.
func (og OffgridConfig) OneClick() bool {
	return og.BlackStart() && og.IslandBlackStartMode != BlackStartStepwise
}

// ModbusConfig tunes how the loggers are written.
type ModbusConfig struct {
	// SingleWriteFunction is the Modbus function of the one-shot writes:
	// 16 — one register, as Encombi writes them (default, offgrid §5.1
	// after 30.11) — or 6, to fall back without a new build.
	SingleWriteFunction int `yaml:"single_write_function"`
}

// fc16 is the one-shots' function: anything but 6 is 16.
func (m ModbusConfig) fc16() bool { return m.SingleWriteFunction != 6 }

// Config is the root of the edge YAML (config.edge.yaml).
type Config struct {
	SiteID          string            `yaml:"site_id"`
	Timezone        string            `yaml:"timezone"`
	RegisterCatalog string            `yaml:"register_catalog"`
	SmartLogger     SmartLogger       `yaml:"smartlogger"`
	Edge            EdgeIdentity      `yaml:"edge"`
	Blackbox        BlackboxConfig    `yaml:"blackbox"`
	Uplink          UplinkConfig      `yaml:"uplink"`
	Manifest        ManifestConfig    `yaml:"manifest"`
	Control         ControlConfig     `yaml:"control"`
	Limits          Limits            `yaml:"limits"`
	LocalUI         LocalUIConfig     `yaml:"local_ui"`
	Diagnostics     DiagnosticsConfig `yaml:"diagnostics"`
	Encombi         EncombiConfig     `yaml:"encombi"`
	Offgrid         OffgridConfig     `yaml:"offgrid"`
	Modbus          ModbusConfig      `yaml:"modbus"`

	// EssDischargeSign overrides the convention that raw
	// active_ess_power_kw > 0 means "discharging". Set to -1 only for
	// a firmware proven to report charge as positive (check against the
	// charge/discharge counters; ze is +1). Allowed: 0 (= default 1),
	// 1, -1. The normalizer applies it so the tick's ess_power_kw is
	// always + discharge / − charge per the spec.
	EssDischargeSign int `yaml:"ess_discharge_sign"`
	// GridImportSign fixes the convention of 40505 to "+ import". Set
	// to -1 only when the start-up check against the meter's 32278
	// shows the logger reports export as positive (cutover §12.6 п. 3).
	GridImportSign int `yaml:"grid_import_sign"`
	// MeterImportSign turns the meter's 32278 into "+ import" for the
	// 40505 cross-check. 0 = the Huawei map (-1, "+ export"); 1 where
	// the meter reports import as positive (ze, read 2026-11-16 at
	// night while charging: 40505 +1275, 32278 +1278 kW).
	MeterImportSign int `yaml:"meter_import_sign"`
}

// DefaultMetricKeys returns the per-role register whitelist from the
// MVP spec (§2.1 telemetry + §2.2 shadow reads). Overridable per device
// via `metric_keys`.
func DefaultMetricKeys(role DeviceRole) []string {
	pv := []string{
		"active_pv_power_kw",
		"load_power_kw",
		"grid_connected_active_power_kw",
		"accumulated_pv_energy_yield_kwh",
		"accumulated_electricity_purchased_kwh",
		"accumulated_electricity_sold_kwh",
		"accumulated_power_consumption_kwh",
	}
	ess := []string{
		"active_ess_power_kw",
		"soc_percent",
		"ess_charge_max_kw",
		"ess_discharge_max_kw",
		"pcs_shutdown",
		"total_energy_charged_kwh",
		"total_energy_discharged_kwh",
		// Shadow diagnostics (ems_edge_shadow_diagnostics.md §5/§7):
		// BESS array details + SL alarm words, same 1s FC3 poll.
		"reactive_ess_power_kvar",
		"ess_chargeable_kwh",
		"ess_dischargeable_kwh",
		"ess_soh_pct",
		"ess_soe_pct",
		"ess_rated_kw",
		"ess_rated_kwh",
		"ess_count",
		"pcs_count",
		"pcs_in_operation",
		"sl_alarm_1",
		"sl_alarm_2",
		"sl_alarm_3",
		"sl_alarm_4",
		"sl_alarm_5",
		"sl_alarm_6",
	}
	switch role {
	case RolePV:
		return pv
	case RoleESS:
		return ess
	default:
		return append(append([]string{}, pv...), ess...)
	}
}

// Optional reads (ems_sl_write_cutover.md §12.2) go in their own
// requests after the whitelist: a refusal or timeout drops only those
// keys, never the poll. Fast ones repeat every optionalReadInterval,
// the static/mode registers every slowReadInterval (40737: "старт і
// раз на годину"; 44364 and 40396 do not change in operation).
const (
	optionalReadInterval = 2 * time.Second
	slowReadInterval     = time.Hour
	meterReadInterval    = 2 * time.Second
)

// DefaultOptionalMetricKeys returns the fast optional reads per role:
// setpoint readback, line voltages, and alarm words 7…8.
func DefaultOptionalMetricKeys(role DeviceRole) []string {
	lineV := []string{"grid_line_voltage_ab_v", "grid_line_voltage_bc_v", "grid_line_voltage_ca_v"}
	pv := append([]string{"pv_active_power_adjustment_kw", "reactive_pv_power_kvar", "pv_rated_kw"}, lineV...)
	ess := append([]string{"ess_active_power_adjustment_kw", "pcs_working_mode", "sl_alarm_7", "sl_alarm_8"}, lineV...)
	switch role {
	case RolePV:
		return pv
	case RoleESS:
		return ess
	default:
		return append([]string{"pv_active_power_adjustment_kw", "reactive_pv_power_kvar", "pv_rated_kw",
			"ess_active_power_adjustment_kw", "pcs_working_mode", "sl_alarm_7", "sl_alarm_8"}, lineV...)
	}
}

// DefaultSlowMetricKeys returns the hourly optional reads per role
// (40737: start and once an hour).
func DefaultSlowMetricKeys(role DeviceRole) []string {
	return []string{"active_power_control_mode"}
}

// MeterMetricKeys are read from the meter unit id (Issue 45 §2.4).
var MeterMetricKeys = []string{
	"meter_phase_a_voltage_v", "meter_phase_b_voltage_v", "meter_phase_c_voltage_v",
	"meter_active_power_kw",
}

// perDeviceMetricKeys exist on both SmartLoggers of a dual site; the
// edge stores them as "<role>_<key>" so the PV and ESS readings do not
// overwrite each other in the merged tick.
var perDeviceMetricKeys = map[string]bool{
	"grid_line_voltage_ab_v":    true,
	"grid_line_voltage_bc_v":    true,
	"grid_line_voltage_ca_v":    true,
	"active_power_control_mode": true,
}

// DeviceMetricKey is the tick key under which `key` read from a device
// of `role` is stored.
func DeviceMetricKey(role DeviceRole, key string) string {
	if role == RoleAll || !perDeviceMetricKeys[key] {
		return key
	}
	return string(role) + "_" + key
}

// LoadConfig reads the edge YAML, expands ${ENV} in host/base_url
// fields, applies defaults and validates.
func LoadConfig(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Config
	if err := yaml.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	c.applyDefaults()
	if err := c.validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

// WritePinPath is where the service looks for the write PIN, from the
// same config file without the env-dependent validation (the PIN is set
// from a shell that lacks the service's environment).
func WritePinPath(path string) (string, error) {
	c, err := loadConfigUnvalidated(path)
	if err != nil {
		return "", err
	}
	return c.Control.Write.PinPath, nil
}

// ConsolePasswordPath is where the service looks for the console login,
// read the same way as WritePinPath.
func ConsolePasswordPath(path string) (string, error) {
	c, err := loadConfigUnvalidated(path)
	if err != nil {
		return "", err
	}
	return c.LocalUI.PasswordPath, nil
}

func loadConfigUnvalidated(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Config
	if err := yaml.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	c.applyDefaults()
	return &c, nil
}

func (c *Config) applyDefaults() {
	c.defaultsTop()
	c.defaultsSmartLogger()
	c.defaultsEdge()
	c.defaultsBlackbox()
	c.defaultsUplink()
	c.defaultsManifest()
	c.defaultsControl()
	// The write paths sit beside the manifest cache: after its default.
	c.defaultsWrite()
	c.defaultsLimits()
	c.defaultsEncombi()
	c.defaultsOffgrid()
}

func (c *Config) defaultsTop() {
	if strings.TrimSpace(c.Timezone) == "" {
		c.Timezone = "Europe/Kyiv"
	}
	if strings.TrimSpace(c.RegisterCatalog) == "" {
		c.RegisterCatalog = "registers/huawei_smartlogger.yaml"
	}
}

func (c *Config) defaultsSmartLogger() {
	sl := &c.SmartLogger
	if sl.Topology == "" {
		sl.Topology = TopologySingle
	}
	if sl.PollInterval <= 0 {
		sl.PollInterval = time.Second
	}
	for i := range sl.Devices {
		d := &sl.Devices[i]
		d.Host = os.ExpandEnv(strings.TrimSpace(d.Host))
		if d.Role == "" {
			d.Role = RoleAll
		}
		if d.Port == 0 {
			d.Port = 502
		}
		if d.ConnectTimeout <= 0 {
			d.ConnectTimeout = 5 * time.Second
		}
		if d.RequestTimeout <= 0 {
			d.RequestTimeout = 5 * time.Second
		}
		if d.Meter != nil && d.Meter.Interval <= 0 {
			d.Meter.Interval = meterReadInterval
		}
	}
}

func (c *Config) defaultsEdge() {
	if strings.TrimSpace(c.Edge.Platform) == "" {
		c.Edge.Platform = "siemens_iot2050"
	}

	if strings.TrimSpace(c.LocalUI.Listen) == "" {
		c.LocalUI.Listen = ":8081"
	}
}

func (c *Config) defaultsBlackbox() {
	bb := &c.Blackbox
	if strings.TrimSpace(bb.DBPath) == "" {
		bb.DBPath = "/data/blackbox/blackbox.db"
	}
	if bb.RetentionDays <= 0 {
		bb.RetentionDays = 30
	}
	if bb.DiskCriticalPct <= 0 {
		bb.DiskCriticalPct = 95
	}
}

func (c *Config) defaultsUplink() {
	u := &c.Uplink
	u.BaseURL = os.ExpandEnv(strings.TrimSpace(u.BaseURL))
	if u.BatchPath == "" {
		u.BatchPath = "/api/v1/edge/batch"
	}
	if u.HeartbeatPath == "" {
		u.HeartbeatPath = "/api/v1/edge/heartbeat"
	}
	if u.ManifestPath == "" {
		u.ManifestPath = "/api/v1/edge/manifest"
	}
	if u.BatchInterval <= 0 {
		u.BatchInterval = 30 * time.Second
	}
	if u.BatchMaxRecords <= 0 {
		u.BatchMaxRecords = 600
	}
	if u.HeartbeatInterval <= 0 {
		u.HeartbeatInterval = 30 * time.Second
	}
	if u.HTTPTimeout <= 0 {
		u.HTTPTimeout = 20 * time.Second
	}
}

func (c *Config) defaultsManifest() {
	m := &c.Manifest
	if m.PollInterval <= 0 {
		// An operator's command should reach the device in seconds
		// (offgrid §4.3 п. 4); an unchanged manifest is a 304.
		m.PollInterval = 5 * time.Second
	}
	if strings.TrimSpace(m.CachePath) == "" {
		m.CachePath = "/data/manifest/active_manifest.json"
	}
}

func (c *Config) defaultsControl() {
	ctl := &c.Control
	if ctl.Mode == "" {
		ctl.Mode = ModeShadow
	}
	if strings.TrimSpace(ctl.Preset) == "" {
		ctl.Preset = "self_consumption"
	}
	if ctl.LoadSmoothing == 0 {
		ctl.LoadSmoothing = 5 * time.Second
	}
	// §5.4.1, from the per-second record of 30.11: the battery starts to
	// answer about 3 s after a step and needs 2–3 s more.
	if ctl.PCCWindow <= 0 {
		ctl.PCCWindow = 3 * time.Second
	}
	if ctl.PCCTargetKw <= 0 {
		ctl.PCCTargetKw = 10
	}
	if ctl.PCCDeadbandKw <= 0 {
		ctl.PCCDeadbandKw = 10
	}
	if ctl.PCCGain <= 0 {
		ctl.PCCGain = 0.5
	}
	if ctl.PCCSettle <= 0 {
		ctl.PCCSettle = 6 * time.Second
	}
	if ctl.PCCJumpKw <= 0 {
		ctl.PCCJumpKw = 50
	}
	if ctl.PCCExportFastKw <= 0 {
		ctl.PCCExportFastKw = 5
	}
	if ctl.Interval <= 0 {
		ctl.Interval = time.Second
	}
	if ctl.PlanFallbackAfter <= 0 {
		ctl.PlanFallbackAfter = 15 * time.Minute
	}
	if ctl.PlanFallbackTargetPct <= 0 {
		ctl.PlanFallbackTargetPct = 90
	}
}

func (c *Config) defaultsWrite() {
	w := &c.Control.Write
	if strings.TrimSpace(w.StatePath) == "" {
		w.StatePath = filepath.Join(filepath.Dir(c.Manifest.CachePath), "write_gate.json")
	}
	if strings.TrimSpace(w.PinPath) == "" {
		w.PinPath = filepath.Join(filepath.Dir(w.StatePath), "write_pin.json")
	}
	if strings.TrimSpace(c.LocalUI.PasswordPath) == "" {
		c.LocalUI.PasswordPath = filepath.Join(filepath.Dir(w.PinPath), "console_password.json")
	}
	if w.InitialHold <= 0 {
		w.InitialHold = 15 * time.Minute
	}
	if w.FirstCommandMaxKw <= 0 {
		w.FirstCommandMaxKw = 100
	}
	if w.SocMinPct <= 0 {
		w.SocMinPct = 20
	}
	if w.SocMaxPct <= 0 {
		w.SocMaxPct = 90
	}
	if w.PVInterval <= 0 {
		w.PVInterval = 2 * time.Second
	}
	if w.ESSInterval <= 0 {
		w.ESSInterval = 3 * time.Second
	}
}

func (c *Config) defaultsLimits() {
	if c.Limits.Bess.SocMinEconomicPct <= 0 {
		c.Limits.Bess.SocMinEconomicPct = 20
	}
	if c.Limits.Bess.SocMaxEconomicPct <= 0 {
		c.Limits.Bess.SocMaxEconomicPct = 90
	}

	if c.Diagnostics.Inverters.PollInterval <= 0 {
		c.Diagnostics.Inverters.PollInterval = 30 * time.Second
	}
}

func (c *Config) defaultsEncombi() {
	e := &c.Encombi
	e.Host = os.ExpandEnv(strings.TrimSpace(e.Host))
	if e.Port == 0 {
		e.Port = 502
	}
	if e.UnitID == 0 {
		e.UnitID = 1
	}
	if e.PollInterval <= 0 {
		e.PollInterval = time.Second
	}
	if e.ConnectTimeout <= 0 {
		e.ConnectTimeout = 2 * time.Second
	}
	if e.RequestTimeout <= 0 {
		e.RequestTimeout = 2 * time.Second
	}
	if e.StaleAfter <= 0 {
		e.StaleAfter = 5 * time.Second
	}
	if e.Debounce <= 0 {
		e.Debounce = 2 * time.Second
	}
	if e.BusLiveMinV <= 0 {
		e.BusLiveMinV = 180
	}
	if e.GridHold <= 0 {
		e.GridHold = 30 * time.Second
	}
}

func (c *Config) defaultsOffgrid() {
	og := &c.Offgrid
	if og.GeneratorRatedKw <= 0 {
		og.GeneratorRatedKw = 734
	}
	if og.GeneratorMinKw <= 0 {
		og.GeneratorMinKw = 220
	}
	if og.GeneratorTargetKw <= 0 {
		og.GeneratorTargetKw = 480
	}
	if og.IslandSocFloorPct <= 0 {
		og.IslandSocFloorPct = 20
	}
	if og.IslandSocFloorAllowedPct <= 0 {
		og.IslandSocFloorAllowedPct = 10
	}
	if og.IslandPowerMaxKw <= 0 {
		og.IslandPowerMaxKw = 576
	}
	if og.GeneratorStepKw <= 0 {
		og.GeneratorStepKw = 50
	}
	if og.GeneratorDeadbandKw <= 0 {
		og.GeneratorDeadbandKw = 20
	}
	if og.GeneratorReverseAfter <= 0 {
		og.GeneratorReverseAfter = 2 * time.Second
	}
	if og.GeneratorChargeHold <= 0 {
		og.GeneratorChargeHold = 30 * time.Second
	}
	if og.GeneratorPVRampKw <= 0 {
		og.GeneratorPVRampKw = 5
	}
	if og.GeneratorPVCutDelay <= 0 {
		og.GeneratorPVCutDelay = 3 * time.Second
	}
	if og.IslandStartMinSocPct <= 0 {
		og.IslandStartMinSocPct = 25
	}
	if og.IslandSocWarnPct <= 0 {
		og.IslandSocWarnPct = 30
	}
	if og.IslandPVFullSocPct <= 0 {
		og.IslandPVFullSocPct = 88
	}
	if og.IslandSwitchHold <= 0 {
		og.IslandSwitchHold = 5 * time.Second
	}
	if og.SwitchOffHold <= 0 {
		og.SwitchOffHold = og.IslandSwitchHold
	}
	if og.AutoStartGridStable <= 0 {
		og.AutoStartGridStable = time.Minute
	}
	if og.IslandStepPause <= 0 {
		og.IslandStepPause = 5 * time.Second
	}
	if og.IslandVSGTimeout <= 0 {
		// §5.1: under Encombi 26.11 the switch to 44364 = 1 took ≥ 32 s.
		og.IslandVSGTimeout = 90 * time.Second
	}
	if og.IslandStartTimeout <= 0 {
		og.IslandStartTimeout = 3 * time.Minute
	}
	if og.IslandStopTimeout <= 0 {
		og.IslandStopTimeout = 3 * time.Minute
	}
	if og.IslandRetryAfter <= 0 {
		og.IslandRetryAfter = 5 * time.Minute
	}
	if og.IslandBlackStartMode == "" {
		og.IslandBlackStartMode = BlackStartOneClick
	}
	if og.IslandOneClickTimeout <= 0 {
		// §5.1: which preparation 44362 takes after a long dead bus is
		// not known; the normal one takes about 10 min (slide 35).
		og.IslandOneClickTimeout = 12 * time.Minute
	}
	if og.IslandPowerRefPeriod <= 0 {
		og.IslandPowerRefPeriod = 3 * time.Second
	}
	if og.IslandQuickPrepMaxDead <= 0 {
		og.IslandQuickPrepMaxDead = 5 * time.Minute
	}
	if og.IslandQuickPrepAck <= 0 {
		og.IslandQuickPrepAck = 10 * time.Second
	}
	if og.IslandQuickPrepTimeout <= 0 {
		og.IslandQuickPrepTimeout = 2 * time.Minute
	}
	if og.IslandPrepTimeout <= 0 {
		og.IslandPrepTimeout = 12 * time.Minute
	}
	if og.IslandVoltageTimeout <= 0 {
		og.IslandVoltageTimeout = 2 * time.Minute
	}
	if og.IslandPVChargeMaxPct <= 0 {
		og.IslandPVChargeMaxPct = 70
	}
	if og.IslandPVRampKw <= 0 {
		og.IslandPVRampKw = 2
	}
	if og.GridStableAfter <= 0 {
		og.GridStableAfter = time.Minute
	}
}

func (c *Config) validate() error {
	for _, check := range []func() error{
		c.validateIdentity, c.validateControl, c.validateSigns, c.validateSmartLogger, c.validateUplink,
		c.validateBess, c.validateEncombi, c.validateGenerator, c.validatePCC, c.validateIsland,
	} {
		if err := check(); err != nil {
			return err
		}
	}
	return nil
}

func (c *Config) validateIdentity() error {
	if strings.TrimSpace(c.SiteID) == "" {
		return fmt.Errorf("edge config: site_id is required")
	}
	if _, err := time.LoadLocation(c.Timezone); err != nil {
		return fmt.Errorf("edge config: timezone: %w", err)
	}
	if strings.TrimSpace(c.Edge.EdgeID) == "" {
		return fmt.Errorf("edge config: edge.edge_id is required")
	}
	return nil
}

func (c *Config) validateControl() error {
	switch c.Control.Mode {
	case ModeMonitor, ModeShadow:
	default:
		// Writing is the device flag, never a configured mode.
		return fmt.Errorf("edge config: control.mode must be monitor or shadow, got %q", c.Control.Mode)
	}
	w := c.Control.Write
	if w.SocMinPct < 0 || w.SocMaxPct > 100 || w.SocMinPct >= w.SocMaxPct {
		return fmt.Errorf("edge config: control.write SOC window %g…%g%% out of range", w.SocMinPct, w.SocMaxPct)
	}
	if w.PVInterval < 500*time.Millisecond || w.ESSInterval < 500*time.Millisecond {
		return fmt.Errorf("edge config: control.write intervals must be at least 500ms")
	}
	if w.PVInterval > time.Minute || w.ESSInterval > time.Minute {
		// The logger drops to its timeout schedule after ~300 s without a
		// command; rewriting must stay well inside it.
		return fmt.Errorf("edge config: control.write intervals must be at most 1m")
	}
	if a := c.Control.PlanFallbackAfter; a < time.Minute || a > 24*time.Hour {
		return fmt.Errorf("edge config: control.plan_fallback_after %s out of range 1m…24h", a)
	}
	if v := c.Control.PlanFallbackTargetPct; v > 100 {
		return fmt.Errorf("edge config: control.plan_fallback_target_pct %g%% above 100", v)
	}
	return nil
}

func (c *Config) validateSigns() error {
	if c.Limits.Grid.ExportCapKw < 0 {
		return fmt.Errorf("edge config: limits.grid.export_cap_kw must not be negative")
	}
	switch c.GridImportSign {
	case 0, 1, -1:
	default:
		return fmt.Errorf("edge config: grid_import_sign must be 1 or -1, got %d", c.GridImportSign)
	}
	switch c.MeterImportSign {
	case 0, 1, -1:
	default:
		return fmt.Errorf("edge config: meter_import_sign must be 1 or -1, got %d", c.MeterImportSign)
	}
	switch c.SmartLogger.AlarmWords {
	case 0, 6, 8:
	default:
		return fmt.Errorf("edge config: smartlogger.alarm_words must be 6 or 8, got %d", c.SmartLogger.AlarmWords)
	}
	return nil
}

func (c *Config) validateSmartLogger() error {
	sl := c.SmartLogger
	switch sl.Topology {
	case TopologySingle:
		if len(sl.Devices) != 1 {
			return fmt.Errorf("edge config: single_smartlogger requires exactly 1 device, got %d", len(sl.Devices))
		}
		if sl.Devices[0].Role != RoleAll {
			return fmt.Errorf("edge config: single_smartlogger device role must be %q, got %q", RoleAll, sl.Devices[0].Role)
		}
	case TopologyDual:
		if len(sl.Devices) != 2 {
			return fmt.Errorf("edge config: dual_smartlogger requires exactly 2 devices, got %d", len(sl.Devices))
		}
		roles := map[DeviceRole]bool{}
		for _, d := range sl.Devices {
			roles[d.Role] = true
		}
		if !roles[RolePV] || !roles[RoleESS] {
			return fmt.Errorf("edge config: dual_smartlogger requires one pv and one ess device")
		}
	default:
		return fmt.Errorf("edge config: smartlogger.topology must be %q or %q", TopologySingle, TopologyDual)
	}
	for i, d := range sl.Devices {
		if d.Host == "" {
			return fmt.Errorf("edge config: smartlogger.devices[%d].host is required (env vars are expanded)", i)
		}
		uid := d.EffectiveUnitID()
		if uid < 0 || uid > 255 {
			return fmt.Errorf("edge config: smartlogger.devices[%d].unit_id out of range: %d", i, uid)
		}
		if d.Meter != nil && (d.Meter.UnitID < 1 || d.Meter.UnitID > 247) {
			return fmt.Errorf("edge config: smartlogger.devices[%d].meter.unit_id: %d out of RS-485 range 1..247", i, d.Meter.UnitID)
		}
	}
	return nil
}

func (c *Config) validateUplink() error {
	if c.Uplink.Enabled {
		if c.Uplink.BaseURL == "" {
			return fmt.Errorf("edge config: uplink.base_url is required when uplink.enabled")
		}
		if c.Uplink.SiteTokenEnv == "" {
			return fmt.Errorf("edge config: uplink.site_token_env is required when uplink.enabled")
		}
	}
	return nil
}

func (c *Config) validateBess() error {
	b := c.Limits.Bess
	if b.SocMinEconomicPct >= b.SocMaxEconomicPct {
		return fmt.Errorf("edge config: limits.bess soc_min_economic_pct (%g) must be < soc_max_economic_pct (%g)",
			b.SocMinEconomicPct, b.SocMaxEconomicPct)
	}
	switch c.EssDischargeSign {
	case 0, 1, -1:
	default:
		return fmt.Errorf("edge config: ess_discharge_sign must be 1 or -1, got %d", c.EssDischargeSign)
	}
	for _, addr := range c.Diagnostics.Inverters.DeviceAddresses {
		if addr < 1 || addr > 247 {
			return fmt.Errorf("edge config: diagnostics.inverters.device_addresses: %d out of RS-485 range 1..247", addr)
		}
	}
	return nil
}

func (c *Config) validateEncombi() error {
	if e := c.Encombi; e.Enabled {
		if e.Host == "" {
			return fmt.Errorf("edge config: encombi.host is required when encombi.enabled")
		}
		if e.UnitID < 1 || e.UnitID > 247 {
			return fmt.Errorf("edge config: encombi.unit_id out of range 1..247: %d", e.UnitID)
		}
		if e.PollInterval < 200*time.Millisecond || e.PollInterval > 10*time.Second {
			return fmt.Errorf("edge config: encombi.poll_interval must be 200ms…10s")
		}
		if e.StaleAfter <= e.PollInterval {
			return fmt.Errorf("edge config: encombi.stale_after must be longer than poll_interval")
		}
	}
	return nil
}

func (c *Config) validateGenerator() error {
	og := c.Offgrid
	if og.GeneratorMinKw >= og.GeneratorTargetKw || og.GeneratorTargetKw > og.GeneratorRatedKw {
		return fmt.Errorf("edge config: offgrid generator figures must be min < target ≤ rated, got %g / %g / %g",
			og.GeneratorMinKw, og.GeneratorTargetKw, og.GeneratorRatedKw)
	}
	switch og.IslandBlackStartMode {
	case BlackStartOneClick, BlackStartStepwise:
	default:
		return fmt.Errorf("edge config: offgrid.island_black_start_mode %q: one_click | stepwise", og.IslandBlackStartMode)
	}
	if r := og.GeneratorLoadDropReserveKw; r < 0 || r > og.GeneratorRatedKw {
		return fmt.Errorf("edge config: offgrid.generator_load_drop_reserve_kw %g must be 0…%g", r, og.GeneratorRatedKw)
	}
	if d := og.GeneratorPVCutDelay; d < time.Second || d > time.Minute {
		return fmt.Errorf("edge config: offgrid.generator_pv_cut_delay must be 1s…1m, got %s", d)
	}
	return nil
}

func (c *Config) validatePCC() error {
	if ctl := c.Control; ctl.PCCWindow < time.Second || ctl.PCCWindow > 30*time.Second || ctl.PCCGain > 1 ||
		ctl.PCCSettle < time.Second || ctl.PCCSettle > time.Minute {
		return fmt.Errorf("edge config: control.pcc_window 1s…30s, pcc_gain ≤ 1, pcc_settle 1s…1m; got %s, %g, %s",
			ctl.PCCWindow, ctl.PCCGain, ctl.PCCSettle)
	}
	return nil
}

func (c *Config) validateIsland() error {
	og := c.Offgrid
	if p := og.IslandPowerRefPeriod; p < time.Second || p > 10*time.Second {
		return fmt.Errorf("edge config: offgrid.island_power_ref_period must be 1s…10s, got %s", p)
	}
	if f := c.Modbus.SingleWriteFunction; f != 0 && f != 6 && f != 16 {
		return fmt.Errorf("edge config: modbus.single_write_function %d: 6 | 16", f)
	}
	if og.IslandSocFloorPct >= 100 {
		return fmt.Errorf("edge config: offgrid.island_soc_floor_pct out of range: %g", og.IslandSocFloorPct)
	}
	if og.GeneratorEnabled && !c.Encombi.Enabled {
		return fmt.Errorf("edge config: offgrid.generator_enabled needs encombi.enabled")
	}
	if og.IslandActionsEnabled && !c.Encombi.Enabled {
		return fmt.Errorf("edge config: offgrid.island_actions_enabled needs encombi.enabled")
	}
	if og.IslandVSGAllowed && !og.IslandActionsEnabled {
		return fmt.Errorf("edge config: offgrid.island_vsg_allowed needs offgrid.island_actions_enabled")
	}
	if og.IslandSocFloorAllowedPct < minFloorAllowedPct || og.IslandSocFloorAllowedPct >= og.IslandSocFloorPct {
		return fmt.Errorf("edge config: offgrid.island_soc_floor_allowed_pct %g%% must be from %d%% and below the floor %g%%",
			og.IslandSocFloorAllowedPct, minFloorAllowedPct, og.IslandSocFloorPct)
	}
	if !(og.IslandSocFloorPct < og.IslandStartMinSocPct && og.IslandSocFloorPct < og.IslandSocWarnPct) {
		return fmt.Errorf("edge config: offgrid island floor %g%% must be below the start (%g%%) and the warning (%g%%)",
			og.IslandSocFloorPct, og.IslandStartMinSocPct, og.IslandSocWarnPct)
	}
	return nil
}

// minFloorAllowedPct is the vendor's lowest charge in an island (slide 35).
const minFloorAllowedPct = 5

// EffectiveEssSign returns +1 or -1.
func (c *Config) EffectiveEssSign() float64 {
	if c.EssDischargeSign == -1 {
		return -1
	}
	return 1
}

// EffectiveGridSign returns +1 or -1.
func (c *Config) EffectiveGridSign() float64 {
	if c.GridImportSign == -1 {
		return -1
	}
	return 1
}

// EffectiveMeterSign returns +1 or -1 (default -1, the Huawei map).
func (c *Config) EffectiveMeterSign() float64 {
	if c.MeterImportSign == 1 {
		return 1
	}
	return -1
}
