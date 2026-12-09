package edge

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"time"
)

// SupplyMode is the site's power mode.
type SupplyMode string

// Power modes of the site (ems_offgrid_island_generator.md §4.2).
const (
	SupplyGrid       SupplyMode = "grid"
	SupplyGenerator  SupplyMode = "generator"
	SupplyIsland     SupplyMode = "island"
	SupplyBlackout   SupplyMode = "blackout"
	SupplyTransition SupplyMode = "transition"
	SupplyUnknown    SupplyMode = "unknown"
)

// SwitchPos is the position of the cabinet switch.
type SwitchPos string

// Positions of the PQ / OFF / VSG switch on the Encombi cabinet.
const (
	SwitchPQ      SwitchPos = "pq"
	SwitchOff     SwitchPos = "off"
	SwitchVSG     SwitchPos = "vsg"
	SwitchUnknown SwitchPos = "unknown"
)

// Who drives the SmartLoggers, for the status line.
const (
	ControllerEMS     = "ems"
	ControllerEncombi = "encombi"
	ControllerNone    = "none"
)

// Inputs of 20500 (§4.1): bit N is input N, bit 0 is not used.
const (
	diT1      = 1
	diSection = 2
	diESS     = 3
	diT2      = 4
	diGen     = 5
	diRN1     = 6
	diRN2     = 7
	diPQ      = 8
	diVSG     = 9
	diRN3     = 10
)

// Tick keys of the Encombi reading; present only while it is fresh.
const (
	keyEncombiDI   = "encombi_di_bits"
	keyGenPowerKw  = "gen_meter_power_kw"
	keyGenAlive    = "gen_meter_alive"
	keyBusVoltageA = "gen_bus_voltage_a_v"
	keyBusVoltageB = "gen_bus_voltage_b_v"
	keyBusVoltageC = "gen_bus_voltage_c_v"
	// keyGenFreqHz is the bus frequency (§4.6 п. 1); only for the journal.
	keyGenFreqHz = "gen_meter_freq_hz"
)

var busVoltageKeys = [3]string{keyBusVoltageA, keyBusVoltageB, keyBusVoltageC}

var supplyModeLabels = map[SupplyMode]string{
	SupplyGrid:       "Мережа",
	SupplyGenerator:  "Генератор",
	SupplyIsland:     "Острів",
	SupplyBlackout:   "Знеструмлено",
	SupplyTransition: "Перехід",
	SupplyUnknown:    "Невідомо",
}

var switchLabels = map[SwitchPos]string{
	SwitchPQ:      "PQ",
	SwitchOff:     "OFF",
	SwitchVSG:     "VSG",
	SwitchUnknown: "не читається",
}

var essModeLabels = map[string]string{
	"pq":      "PQ",
	"vsg":     "VSG",
	"mixed":   "частина PCS у VSG",
	"stopped": "зупинена",
	"unknown": "невідомо",
}

var controllerLabels = map[string]string{
	ControllerEMS:     "IoT2050, запис увімкнено",
	ControllerEncombi: "Encombi",
	ControllerNone:    "ніхто",
}

// supplyInputs is what the power mode is decided from, read off a tick.
type supplyInputs struct {
	fresh      bool
	bits       uint16
	alive      bool
	genPowerKw *float64
	busV       *float64 // highest phase read
	essStopped bool     // 40540: the battery cannot hold the bus
}

func supplyInputsOf(t Tick) supplyInputs {
	v, ok := t.Values[keyEncombiDI]
	if !ok {
		return supplyInputs{}
	}
	in := supplyInputs{fresh: true, bits: uint16(v), alive: t.Values[keyGenAlive] == 1, essStopped: essStoppedOn(t)}
	if p, ok := t.Values[keyGenPowerKw]; ok {
		in.genPowerKw = f64ptr(p)
	}
	for _, k := range busVoltageKeys {
		if u, ok := t.Values[k]; ok && (in.busV == nil || u > *in.busV) {
			in.busV = f64ptr(u)
		}
	}
	return in
}

func diOn(bits uint16, n int) bool { return bits>>n&1 == 1 }

// classifySupply is §4.2. The grid is on the bus only through a closed
// incomer whose relay sees voltage: the relays sit before 1QF and 2QF.
// The generator meter reads the bus, not the generator, so «the
// generator feeds the bus» is its breaker closed and the bus live.
func classifySupply(in supplyInputs, busLiveMinV float64) SupplyMode {
	if !in.fresh {
		return SupplyUnknown
	}
	grid := (diOn(in.bits, diT1) && diOn(in.bits, diRN1)) || (diOn(in.bits, diT2) && diOn(in.bits, diRN2))
	if !in.alive {
		// The meter is powered from the bus: at ze it falls silent half a
		// minute into every blackout (27–28.11). With no grid on the
		// inputs, the generator's breaker open and the battery stopped,
		// nothing can hold the bus; otherwise the mode is not known.
		if !grid && !diOn(in.bits, diGen) && in.essStopped {
			return SupplyBlackout
		}
		return SupplyUnknown
	}
	busLive := in.busV != nil && *in.busV >= busLiveMinV
	gen := diOn(in.bits, diGen) && busLive
	switch {
	case grid && gen:
		return SupplyTransition
	case grid:
		return SupplyGrid
	case gen:
		return SupplyGenerator
	case busLive:
		return SupplyIsland
	default:
		return SupplyBlackout
	}
}

// switchPosition reads the cabinet switch off inputs 8 (PQ) and 9 (VSG).
func switchPosition(in supplyInputs) SwitchPos {
	if !in.fresh {
		return SwitchUnknown
	}
	pq, vsg := diOn(in.bits, diPQ), diOn(in.bits, diVSG)
	switch {
	case pq && vsg:
		return SwitchUnknown
	case pq:
		return SwitchPQ
	case vsg:
		return SwitchVSG
	default:
		return SwitchOff
	}
}

// supplyTracker takes a new power mode once it has held for the
// debounce, and remembers since when the cabinet switch is where it is.
// Core loop only.
type supplyTracker struct {
	debounce time.Duration

	mode      SupplyMode
	modeSince time.Time
	// prevMode: the mode taken before this one, as this edge saw it.
	prevMode  SupplyMode
	cand      SupplyMode
	candSince time.Time
	// pendSince: since when the raw mode differs from the taken one.
	pendSince time.Time
	settling  bool

	sw      SwitchPos
	swSince time.Time

	// deadSince: when the bus went dead as this edge saw it happen, from
	// a mode it knew; zero when it came up on a dead bus (§5.1, order Б).
	deadSince time.Time
	// incomerSince: since when an incomer relay has had voltage without a
	// break (§5.2).
	incomerSince time.Time
	// offSince: when the grid went, as this edge saw it (from the grid or
	// a passing mode into one without it); zero on the grid and when it
	// came up without the grid.
	offSince time.Time
}

// trackIncomer takes whether an incomer relay has voltage now and
// returns since when it has held, zero while none has.
func (tr *supplyTracker) trackIncomer(now time.Time, live bool) time.Time {
	switch {
	case !live:
		tr.incomerSince = time.Time{}
	case tr.incomerSince.IsZero():
		tr.incomerSince = now
	}
	return tr.incomerSince
}

// supplySettleExtra bounds how long a mode without the grid may stay
// pending past the debounce before the checks run again: a reading that
// flickers must not hold them off for good.
const supplySettleExtra = 3 * time.Second

// supplySeedMaxAge: a mode older than this before a start says nothing of
// what the bus did since.
const supplySeedMaxAge = 15 * time.Minute

// seedSupply gives the tracker the last mode this edge knew before the
// start, from the blackbox's SUPPLY_MODE_CHANGED within supplySeedMaxAge.
func (s *Service) seedSupply(ctx context.Context) {
	if s.supply == nil || s.bb == nil {
		return
	}
	evs, err := s.bb.RecentEvents(ctx, 200)
	if err != nil {
		return
	}
	for _, raw := range evs {
		var e struct {
			TS      string `json:"ts"`
			Code    string `json:"code"`
			Context struct {
				To SupplyMode `json:"to"`
			} `json:"context"`
		}
		if json.Unmarshal(raw, &e) != nil || e.Code != EvSupplyMode {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, e.TS)
		if err != nil || s.now().Sub(at) > supplySeedMaxAge {
			return
		}
		if e.Context.To != SupplyUnknown && e.Context.To != "" {
			s.supply.seedPrev(e.Context.To)
			return
		}
	}
}

// seedPrev takes the mode this edge last knew before a start (from its
// blackbox) as the one before: a restart does not hide the island either.
func (tr *supplyTracker) seedPrev(m SupplyMode) {
	if tr.prevMode == "" || tr.prevMode == SupplyUnknown {
		tr.prevMode = m
	}
}

func newSupplyTracker(debounce time.Duration) *supplyTracker {
	return &supplyTracker{debounce: debounce, mode: SupplyUnknown, sw: SwitchUnknown}
}

// observe feeds one tick's raw classification. changed reports a newly
// taken mode; swChanged a new switch position.
func (tr *supplyTracker) observe(now time.Time, raw SupplyMode, sw SwitchPos) (changed, swChanged bool, prevMode SupplyMode, prevSw SwitchPos) {
	if raw != tr.cand {
		tr.cand, tr.candSince = raw, now
	}
	prevMode = tr.mode
	if tr.cand != tr.mode && now.Sub(tr.candSince) >= tr.debounce {
		// The mode before is the last one known: «Невідомо» between an
		// island and a dead bus does not hide the island (block_ui §13 п.17,
		// §14.10 п.53).
		if tr.mode != SupplyUnknown {
			tr.prevMode = tr.mode
		}
		tr.mode, tr.modeSince, changed = tr.cand, tr.candSince, true
		switch {
		case tr.mode != SupplyBlackout:
			tr.deadSince = time.Time{}
		case prevMode != SupplyUnknown:
			tr.deadSince = tr.modeSince
		}
		switch {
		case tr.mode == SupplyGrid:
			tr.offSince = time.Time{}
		case offGridMode(tr.mode) && !offGridMode(prevMode) && prevMode != SupplyUnknown:
			tr.offSince = tr.modeSince
		}
	}
	if tr.modeSince.IsZero() {
		tr.modeSince = now
	}
	switch {
	case raw == tr.mode:
		tr.pendSince = time.Time{}
	case tr.pendSince.IsZero():
		tr.pendSince = now
	}
	tr.settling = offGridMode(raw) && raw != tr.mode && now.Sub(tr.pendSince) < tr.debounce+supplySettleExtra
	prevSw = tr.sw
	if sw != tr.sw {
		tr.sw, tr.swSince, swChanged = sw, now, true
	}
	if tr.swSince.IsZero() {
		tr.swSince = now
	}
	return changed, swChanged, prevMode, prevSw
}

// SupplyState is the taken power mode for the controller and consoles.
type SupplyState struct {
	Mode      SupplyMode
	ModeSince time.Time
	// PrevMode: the mode before, as this edge saw it; unknown after a start.
	PrevMode    SupplyMode
	Switch      SwitchPos
	SwitchSince time.Time
	// Settling: the readings show a mode without the grid that is not
	// taken yet. The PCS trips the moment the grid goes, well inside
	// the debounce.
	Settling bool
	// DataAge is how old the last Encombi reading is.
	DataAge     time.Duration
	Bits        uint16
	Fresh       bool
	GenPowerKw  *float64
	BusVoltageV *float64
	// DeadSince: the bus dead since then, as this edge saw it go; zero
	// when it did not see that. IncomerSince: an incomer relay with
	// voltage without a break since then; zero while none has it.
	DeadSince    time.Time
	IncomerSince time.Time
	// OffSince: the grid gone since then, as this edge saw it go.
	OffSince time.Time
}

func (tr *supplyTracker) state(in supplyInputs) SupplyState {
	return SupplyState{
		Mode: tr.mode, ModeSince: tr.modeSince, PrevMode: tr.prevMode, Switch: tr.sw, SwitchSince: tr.swSince, Settling: tr.settling,
		Bits: in.bits, Fresh: in.fresh, GenPowerKw: in.genPowerKw, BusVoltageV: in.busV,
		DeadSince: tr.deadSince, IncomerSince: tr.incomerSince, OffSince: tr.offSince,
	}
}

// SwitchHeld reports the switch at pos for at least d.
func (st SupplyState) SwitchHeld(now time.Time, pos SwitchPos, d time.Duration) bool {
	return st.Switch == pos && now.Sub(st.SwitchSince) >= d
}

// Breaker reports one input of 20500 on fresh data.
func (st SupplyState) Breaker(n int) bool { return st.Fresh && diOn(st.Bits, n) }

// SupplyStatus is the status line of both consoles (§4.3).
type SupplyStatus struct {
	Mode            SupplyMode      `json:"mode"`
	ModeLabel       string          `json:"mode_label"`
	ModeSince       time.Time       `json:"mode_since"`
	Switch          SwitchPos       `json:"switch"`
	SwitchLabel     string          `json:"switch_label"`
	ESSMode         string          `json:"ess_mode"`
	ESSModeLabel    string          `json:"ess_mode_label"`
	Controller      string          `json:"controller"`
	ControllerLabel string          `json:"controller_label"`
	Restriction     string          `json:"restriction,omitempty"`
	DIBits          *int            `json:"di_bits,omitempty"`
	Inputs          map[string]bool `json:"inputs,omitempty"`
	GenPowerKw      *float64        `json:"gen_power_kw,omitempty"`
	GenLoadPct      *float64        `json:"gen_load_pct,omitempty"`
	GenMinPct       float64         `json:"gen_min_pct"`
	GenBestPct      [2]float64      `json:"gen_best_pct"`
	BusVoltageV     *float64        `json:"bus_voltage_v,omitempty"`
	SocPercent      *float64        `json:"soc_percent,omitempty"`
	SocFloorPct     float64         `json:"soc_floor_pct"`
	LoadKw          *float64        `json:"load_kw,omitempty"`
	// AutonomyMin: minutes to the floor at the current load less the sun.
	AutonomyMin *float64 `json:"autonomy_min,omitempty"`
	// Actions is what the cloud's commands and the buttons may do now.
	Actions *Availability `json:"actions,omitempty"`
	// IslandPowerMaxKw is the island's load limit (§3, Huawei 2/3).
	IslandPowerMaxKw float64 `json:"island_power_max_kw"`
	// GenPowerMaxKw is «із генератором до …» (offgrid advice §8): the
	// generator's rating and the battery's discharge.
	GenPowerMaxKw *float64 `json:"gen_power_max_kw,omitempty"`
	// StopWarning is §4.5 п. 2: the check that stopped writing before
	// the grid went, shown by the mode's buttons.
	StopWarning string `json:"stop_warning,omitempty"`
	// PrevMode: the mode before this one — «Острів зупинено», not «Шина без
	// живлення», on a dead bus after an island (block_ui §13 п.17).
	PrevMode SupplyMode `json:"prev_mode,omitempty"`
	// IncomerSince: since when an incomer relay has had voltage without a
	// break — the console counts the seconds on from it (block_ui §7.5).
	IncomerSince *time.Time `json:"incomer_since,omitempty"`
	// OffSince: when the grid went, as this edge saw it — the cloud tells
	// an outage on the schedule from one before it by this, not by the
	// mode's start (block_ui §13 п.41, §14.10 п.58).
	OffSince *time.Time `json:"off_since,omitempty"`
	// SwitchAuto: the cabinet switch's transitions are on with writing
	// (§4.3 rule 8); the console's steps back to the grid differ by it
	// (block_ui §13 п.17, §14.10 п.52).
	SwitchAuto bool `json:"switch_auto,omitempty"`
	// Warning is §5.2: the grid is back on an incomer while the island
	// holds the bus; the incomers close by hand with no interlock.
	Warning string `json:"warning,omitempty"`
	// IslandEntry is «Пуск острова» or its exit under way (§5.1).
	IslandEntry *IslandEntryStatus `json:"island_entry,omitempty"`
	// DeepDischarge is a permission to go below the island floor in
	// force now (§5.2); SocFloorPct is then its floor.
	DeepDischarge *DeepStatus `json:"deep_discharge,omitempty"`
}

// DeepStatus is the permission for the consoles: «Розряд до 10 %
// дозволено на 18:00–22:00».
type DeepStatus struct {
	FloorPct float64 `json:"floor_pct"`
	Source   string  `json:"source"` // plan | console
	// Window is the plan's outage on the site's clock, «18:00–22:00».
	Window string `json:"window,omitempty"`
	By     string `json:"by,omitempty"`
	Label  string `json:"label"`
}

// IslandEntryStatus is the step for the consoles: «Чорний старт, 42 с
// (зазвичай 2–3 хв)», and 44361 in words.
type IslandEntryStatus struct {
	Step       string `json:"step"`
	Label      string `json:"label"`
	Seconds    int    `json:"seconds"`
	BlackStart bool   `json:"black_start"`
	// Typical is how long the step usually takes, after the seconds.
	Typical     string `json:"typical,omitempty"`
	Status      *int   `json:"black_start_status,omitempty"`
	StatusLabel string `json:"black_start_label,omitempty"`
	// The facts the entry waits for, all shown all along (§5.1): the PCS
	// mode (44364), the converters (40540) and the bus voltage.
	PCSMode    string   `json:"pcs_mode,omitempty"`
	ESSRunning *bool    `json:"ess_running,omitempty"`
	BusV       *float64 `json:"bus_voltage_v,omitempty"`
}

const gridOnIncomerWarning = "Мережа на вводі є. Спершу зупиніть острів, потім вмикайте ввід"

// gridOnIncomer: an island (any, whoever started it), an incomer relay
// with voltage and both incomers still open.
func gridOnIncomer(st SupplyState) bool {
	return st.Mode == SupplyIsland && st.Fresh &&
		(diOn(st.Bits, diRN1) || diOn(st.Bits, diRN2)) && !diOn(st.Bits, diT1) && !diOn(st.Bits, diT2)
}

var inputNames = map[int]string{
	diT1: "t1", diSection: "section", diESS: "ess", diT2: "t2", diGen: "gen",
	diRN1: "rn1", diRN2: "rn2", diPQ: "pq", diVSG: "vsg", diRN3: "rn3",
}

// essModeOf is the battery for the status line: stopped (40540), else
// 44364.
func essModeOf(t Tick) string {
	if essStoppedOn(t) {
		return "stopped"
	}
	return pcsModeName(t)
}

// offgridLoadKw is the site load without the grid meter: the generator,
// the sun and the battery's discharge feed it. On the grid it is the
// tick's own load.
func offgridLoadKw(mode SupplyMode, t Tick, genKw *float64) *float64 {
	switch mode {
	case SupplyGenerator, SupplyIsland:
		if t.PVPowerKw == nil || t.ESSPowerKw == nil {
			return nil
		}
		load := *t.PVPowerKw + *t.ESSPowerKw
		if mode == SupplyGenerator {
			if genKw == nil {
				return nil
			}
			load += *genKw
		}
		return f64ptr(round1(math.Max(0, load)))
	}
	return t.LoadPowerKw
}

// autonomyMin is how long the battery lasts down to the floor at the
// given net load, whole minutes down — the desk takes them down to 5 min
// (ems_offgrid_block_ui.md §14.10 п.109); nil when it is not draining.
func autonomyMin(socPct *float64, floorPct, capacityKwh float64, netKw float64) *float64 {
	if socPct == nil || capacityKwh <= 0 || netKw <= 0 || *socPct <= floorPct {
		return nil
	}
	return f64ptr(math.Floor((*socPct - floorPct) / 100 * capacityKwh / netKw * 60))
}

// buildSupplyStatus fills the status line; restriction comes from the
// availability of actions.
func buildSupplyStatus(st SupplyState, t Tick, controller string, cfg *Config, capacityKwh float64) *SupplyStatus {
	og := cfg.Offgrid
	out := &SupplyStatus{
		Mode: st.Mode, ModeLabel: supplyModeLabels[st.Mode], ModeSince: st.ModeSince, PrevMode: st.PrevMode,
		Switch: st.Switch, SwitchLabel: switchLabels[st.Switch],
		Controller: controller, ControllerLabel: controllerLabels[controller],
		GenMinPct:   math.Round(og.GeneratorMinKw / og.GeneratorRatedKw * 100),
		GenBestPct:  [2]float64{60, 70},
		SocPercent:  t.SocPercent,
		SocFloorPct: og.IslandSocFloorPct,
		BusVoltageV: st.BusVoltageV,
		GenPowerKw:  st.GenPowerKw,

		IslandPowerMaxKw: og.IslandPowerMaxKw,
	}
	out.ESSMode = essModeOf(t)
	out.ESSModeLabel = essModeLabels[out.ESSMode]
	if st.Fresh {
		bits := int(st.Bits)
		out.DIBits = &bits
		out.Inputs = map[string]bool{}
		for n, name := range inputNames {
			out.Inputs[name] = diOn(st.Bits, n)
		}
	}
	if st.GenPowerKw != nil && og.GeneratorRatedKw > 0 {
		out.GenLoadPct = f64ptr(math.Round(*st.GenPowerKw / og.GeneratorRatedKw * 100))
	}
	out.LoadKw = offgridLoadKw(st.Mode, t, st.GenPowerKw)
	if out.LoadKw != nil {
		net := *out.LoadKw
		if t.PVPowerKw != nil {
			net -= *t.PVPowerKw
		}
		out.AutonomyMin = autonomyMin(t.SocPercent, og.IslandSocFloorPct, capacityKwh, net)
	}
	if st.Mode == SupplyUnknown {
		out.Restriction = "немає свіжих даних Encombi"
	}
	if !st.IncomerSince.IsZero() {
		at := st.IncomerSince
		out.IncomerSince = &at
	}
	if !st.OffSince.IsZero() {
		at := st.OffSince
		out.OffSince = &at
	}
	if gridOnIncomer(st) {
		out.Warning = gridOnIncomerWarning
		if !st.IncomerSince.IsZero() {
			held := t.TS.Sub(st.IncomerSince)
			out.Warning += ". Напруга на вводі тримається " + heldText(held)
			if held < og.GridStableAfter {
				out.Warning += " — зачекайте, мережа ще не стабільна"
			}
		}
	}
	return out
}

func heldText(d time.Duration) string {
	if s := int(d.Seconds()); s < 120 {
		return fmt.Sprintf("%d с", max(0, s))
	}
	return fmt.Sprintf("%d хв", int(d.Minutes()))
}

// supplyEvent journals a newly taken power mode.
func supplyEvent(now time.Time, prev, mode SupplyMode, st SupplyState) Event {
	sev := SevWarning
	if mode == SupplyGrid {
		sev = SevInfo
	}
	msg := fmt.Sprintf("режим живлення: %s → %s", supplyModeLabels[prev], supplyModeLabels[mode])
	ctx := map[string]any{"from": string(prev), "to": string(mode)}
	if st.Fresh {
		ctx["di_bits"] = fmt.Sprintf("0x%04X", st.Bits)
	}
	if st.BusVoltageV != nil {
		ctx["bus_voltage_v"] = *st.BusVoltageV
	}
	return Event{TS: now, Severity: sev, Code: EvSupplyMode, Message: msg, Context: ctx}
}

func switchEvent(now time.Time, prev, sw SwitchPos) Event {
	return Event{
		TS: now, Severity: SevInfo, Code: EvCabinetSwitch,
		Message: fmt.Sprintf("перемикач на шафі: %s → %s", switchLabels[prev], switchLabels[sw]),
		Context: map[string]any{"from": string(prev), "to": string(sw)},
	}
}

// Power-mode events.
const (
	EvSupplyMode    = "SUPPLY_MODE_CHANGED"
	EvCabinetSwitch = "CABINET_SWITCH_CHANGED"
	// EvEncombiDataStale: Encombi's data gone while the grid fed the bus
	// longer than encombi.grid_hold (§4.3, 29.11): the battery at 0.
	EvEncombiDataStale = "ENCOMBI_DATA_STALE"
)
