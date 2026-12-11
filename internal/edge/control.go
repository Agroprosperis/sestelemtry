package edge

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// WriteState is the controller's write state.
type WriteState string

// Write states of the controller.
const (
	WriteOff        WriteState = "off"         // flag off: nothing is written
	WriteAwaitStart WriteState = "await_start" // flag on, the battery not started yet: 0 kW
	WriteHold       WriteState = "hold"        // battery start confirmed: 0 kW for the hold
	WriteRun        WriteState = "run"         // the engine's commands go out
	WriteStopped    WriteState = "stopped"     // a stop latched: battery 0, PV at its rating
	WriteStopping   WriteState = "stopping"    // turning off: safe values, then the flag drops
	// The grid went (offgrid §2): battery 0 and a stop of what the test
	// started, like a latched stop, but the session goes on. The new
	// mode's actions are buttons; the grid's return waits for «Пуск УЗЕ».
	WriteModeStop WriteState = "mode_stop"
	// The battery runs with the generator (offgrid §6), started by
	// «Пуск УЗЕ з генератором».
	WriteGenRun WriteState = "gen_run"
	// The island (offgrid §5): its entry sequence, the battery holding
	// the bus, the exit sequence. No setpoint goes into 40381 in any of
	// them; the island repeats the battery's own power there (§5.2).
	WriteIslandStart WriteState = "island_start"
	WriteIsland      WriteState = "island"
	WriteIslandStop  WriteState = "island_stop"
)

// islandState: the battery is (being) put in VSG; its power is its own.
func islandState(s WriteState) bool {
	return s == WriteIslandStart || s == WriteIsland || s == WriteIslandStop
}

// EvWriteModeStop journals the stop on the grid's loss.
const EvWriteModeStop = "WRITE_MODE_STOP"

// Thresholds of the stops (ems_sl_write_cutover.md §9, §12.3, §12.4).
const (
	stopVoltageAfter  = 10 * time.Second // phase < 200 V or line < 350 V
	stopPollLossAfter = 10 * time.Second // telemetry stale or faulted
	stopExportAfter   = time.Minute      // PCC export above the ceiling
	stopImportAfter   = 5 * time.Second  // PCC import at 95 % of the limit
	stopPCSModeAfter  = 10 * time.Second // 44364 not PQ after the start (§12.7)
	importStopShare   = 0.95
	factWindow        = 10 * time.Second // commands the fact is compared with
	factStopAfter     = 30 * time.Second // outside the tolerance this long
	factConfirmAfter  = 10 * time.Second // a non-zero command followed this long
	factZeroTolKw     = 2.0
	factMinTolKw      = 10.0
	// Right after the confirmed battery start, at command 0: ze 18.11
	// 12:19 and 12:37, SOC 95 %, the battery wandered −34…+20 kW for half
	// a minute while its cabinets came up one by one (owner's decision).
	startGrace     = 2 * time.Minute
	startZeroTolKw = 50.0
	// Above the SOC window the battery balances its cabinets on its own:
	// ze 18.11, SOC 94.6 %, about −20 kW at command 0 and 25 kW for 45 kW
	// (owner's decision).
	highSocTolKw       = 50.0
	factTolShare       = 0.05
	stoppingTimeout    = 15 * time.Second
	commandStaleAfter  = 5 * time.Second // writers fall back to safe values
	firstCommandEpsKw  = deadbandKw
	inverterFaultClass = InvFault
)

// WriteCommand is what the writers put into the SmartLoggers.
type WriteCommand struct {
	At        time.Time  `json:"at"`
	State     WriteState `json:"state"`
	ESSKw     float64    `json:"ess_kw"`      // 40381: + discharge / − charge
	PVLimitKw float64    `json:"pv_limit_kw"` // 40378: PV ceiling
	PVKnown   bool       `json:"pv_known"`    // false: 40396 never read, PV is not written
	// ESSHold: the battery logger's setpoints are not written at all
	// (offgrid §5.2: in the island the battery's power is its own).
	ESSHold bool `json:"ess_hold,omitempty"`
	// ESSRefKw: in the island 40381 repeats the battery's own power, its
	// reference for 50 Hz, not a setpoint (§5.2); 0 on the way out of an
	// island that was up. nil = nothing goes into 40381.
	ESSRefKw *float64 `json:"ess_ref_kw,omitempty"`
	Reason   string   `json:"reason"`
	Clamps   []string `json:"clamps,omitempty"`
	// Since: the state since then — a latched stop's time for the card
	// «УЗЕ зупинена захистом о 13:10» (answer of 03.12.2026).
	Since time.Time `json:"since"`
}

// ControlInputs is one tick's view for the controller.
type ControlInputs struct {
	Now      time.Time
	Tick     Tick
	Decision Decision
	// ExportCapKw/ImportLimitKw are the PCC limits in force (manifest,
	// else device config). 0 = unknown.
	ExportCapKw   float64
	ImportLimitKw float64
	// InverterCount/InverterFaults size the PV ceiling (1/N per fault).
	InverterCount  int
	InverterFaults int
	// Supply/Avail are the power mode and what it allows; nil while
	// encombi is off, and then nothing depends on them.
	Supply *SupplyState
	Avail  *Availability
	// ChargeMaxKw is the battery's largest charge power, the passport
	// capping 40490; 0 = unknown.
	ChargeMaxKw float64
	// IslandRefKw is 40392 for the island's reference (§5.2); nil when
	// not fresh enough to repeat.
	IslandRefKw *float64
	// PVWrittenKw/PVWrittenAt: the last 40378 the PV logger took; nil
	// before any (offgrid §6 rule 9).
	PVWrittenKw *float64
	PVWrittenAt time.Time
}

// offGridMode: a power mode in which the grid is not on the bus, taken
// on fresh data.
func offGridMode(mode SupplyMode) bool {
	return mode == SupplyBlackout || mode == SupplyIsland || mode == SupplyGenerator
}

type cmdSample struct {
	at time.Time
	kw float64
}

// Controller turns the engine's verdict into what goes into the
// SmartLoggers while the write flag is on, and decides when to stop.
// It lives in the core loop only (no locks).
type Controller struct {
	cfg WriteConfig
	og  OffgridConfig
	gen genState
	// islandPV: the island's PV start went out; essHold: the battery's
	// setpoints stay unwritten, also while turning off from the island.
	islandPV bool
	essHold  bool
	// extIsland: the battery holds the bus in VSG, but «Пуск острова»
	// did not start it (another controller, a hand on the logger).
	extIsland bool
	// genBus: the generator fed the bus when the mode was last known;
	// stale data keep it.
	genBus bool
	// priorStop: the check that latched a stop before the grid went; it
	// stays by the mode's buttons until the grid is back (offgrid §4.5).
	// priorStopAt is when it latched.
	priorStop   string
	priorStopAt time.Time
	// lastMode is the power mode last known; gridHold how long the run
	// keeps lastRunESS, its last setpoint on fresh data, once Encombi's
	// data go while the grid feeds the bus (§4.3, 29.11).
	lastMode   SupplyMode
	gridHold   time.Duration
	lastRunESS float64

	state      WriteState
	since      time.Time
	reason     string
	stoppingAt time.Time
	// essStarted: a battery start was confirmed in this write session
	// (cutover 04.11.2026 §4). stopAuto: the latched stop came from a
	// check, not from the operator's «0 кВт».
	essStarted   bool
	essStartedAt time.Time
	stopAuto     bool
	// holdFor: the hold entered with, counted out by it though the setting
	// changes meanwhile.
	holdFor time.Duration

	// takeoverKw: writing went on over a running battery; its own power
	// is the first setpoint (offgrid §4.3, 09.12.2026 п.1). firstMaxKw
	// lifts the first-command cap to that power, so the plan after it
	// does not drop below what the battery already gave.
	takeoverKw *float64
	firstMaxKw float64

	firstConfirmed bool
	followSince    time.Time
	lowVoltSince   time.Time
	pollLossSince  time.Time
	pccLossSince   time.Time
	essLossSince   time.Time
	pcsModeSince   time.Time
	exportSince    time.Time
	importSince    time.Time
	deviationSince time.Time
	history        []cmdSample
	lastPVRatedKw  float64
	// islandPVCeil is the island's PV ceiling of the last step, for its ramp.
	islandPVCeil float64
}

func NewController(cfg WriteConfig) *Controller {
	return &Controller{cfg: cfg, state: WriteOff}
}

// WithOffgrid gives the controller the site figures without the grid.
func (c *Controller) WithOffgrid(og OffgridConfig) *Controller {
	c.og = og
	return c
}

// WithGridHold sets how long a run on the grid keeps its setpoint
// without Encombi's data (encombi.grid_hold).
func (c *Controller) WithGridHold(d time.Duration) *Controller {
	c.gridHold = d
	return c
}

// State and Reason describe the controller for the journal and consoles.
func (c *Controller) State() WriteState { return c.state }
func (c *Controller) Reason() string    { return c.reason }

// reset forgets the write session: what stays is the config and what
// the edge knows of the site — the PV rating, the power mode, whether
// the generator feeds the bus.
func (c *Controller) reset() {
	*c = Controller{cfg: c.cfg, og: c.og, lastPVRatedKw: c.lastPVRatedKw, genBus: c.genBus, lastMode: c.lastMode, gridHold: c.gridHold}
}

// Start waits for the battery start after the flag went on: the
// battery was stopped before the hand-over, so only 0 kW goes out.
func (c *Controller) Start(now time.Time) {
	c.reset()
	c.state, c.since, c.reason = WriteAwaitStart, now, "запис увімкнено — УЗЕ не запущена, уставка 0"
}

// StartOffgrid: writing went on without the grid (§4.3, 29.11). The
// battery is stopped and stays so; only the mode's own start button is
// open, and the grid's return waits for «Пуск УЗЕ» as always.
func (c *Controller) StartOffgrid(now time.Time, mode SupplyMode) {
	if c.state != WriteAwaitStart {
		return
	}
	button := "«Пуск острова»"
	if mode == SupplyGenerator {
		button = "«Пуск УЗЕ з генератором»"
	}
	c.state, c.since = WriteModeStop, now
	c.reason = "запис увімкнено без мережі (" + supplyModeLabels[mode] + "): УЗЕ зупинена, далі лише " + button
}

// ESSStarted enters the hold once the battery start is confirmed; the
// hold is counted from here, not from turning writing on.
func (c *Controller) ESSStarted(now time.Time) {
	if c.state != WriteAwaitStart {
		return
	}
	c.essStarted, c.essStartedAt = true, now
	c.state, c.since, c.reason = WriteHold, now, "пуск УЗЕ підтверджено — утримання на 0"
	c.holdFor = c.cfg.InitialHold
}

// SetInitialHold is «Утримання після пуску УЗЕ» set on the console: from
// the next start, a hold under way is counted out by its own.
func (c *Controller) SetInitialHold(d time.Duration) { c.cfg.InitialHold = d }

// InitialHold is the hold the next start takes.
func (c *Controller) InitialHold() time.Duration { return c.cfg.InitialHold }

// TakeOver: writing went on over a battery running in PQ (offgrid §4.3,
// 09.12.2026 п.1). Nothing goes to the logger to start it; the control
// is the IoT2050's at once, without the hold: the first setpoint is the
// battery's own power essKw (40392), the plan from the next tick.
func (c *Controller) TakeOver(now time.Time, essKw float64) {
	if c.state != WriteAwaitStart {
		return
	}
	kw := round1(essKw)
	c.essStarted, c.essStartedAt = true, now
	c.state, c.since, c.reason = WriteRun, now, "робота"
	c.takeoverKw, c.firstMaxKw = &kw, math.Abs(kw)
}

// firstCapKw caps the first non-zero command until the battery follows
// it: the config's, or the power of a battery taken over if larger.
func (c *Controller) firstCapKw() float64 {
	return math.Max(c.cfg.FirstCommandMaxKw, c.firstMaxKw)
}

// PrepareUpdate holds the running battery at 0 kW for a planned restart
// of the service: it stays running, no stop goes out (update, 09.12.2026).
func (c *Controller) PrepareUpdate(now time.Time) {
	if c.state != WriteHold && c.state != WriteRun {
		return
	}
	c.state, c.since, c.reason = WriteHold, now, "оновлення IoT2050 — УЗЕ 0 кВт у роботі, далі перезапуск"
	c.holdFor = c.cfg.InitialHold
}

// ESSStartedInSession reports a confirmed battery start since writing
// went on.
func (c *Controller) ESSStartedInSession() bool { return c.essStarted }

// StopAuto reports a stop that also stops what the test started: a
// latched stop from a check, or the grid's loss.
func (c *Controller) StopAuto() bool {
	return (c.state == WriteStopped || c.state == WriteModeStop) && c.stopAuto
}

// modeStop: the power mode changed under a battery that was waiting,
// holding or running: the grid went, or the generator left the bus.
func (c *Controller) modeStop(now time.Time, mode SupplyMode) Event {
	label := supplyModeLabels[mode]
	what := "мережа зникла (" + label + ")"
	if c.state == WriteGenRun {
		what = "генератор більше не живить шину (" + label + ")"
	}
	c.state, c.since, c.stopAuto = WriteModeStop, now, true
	c.reason = "живлення: " + label + " — УЗЕ 0, дії режиму лише кнопками"
	c.essStarted, c.essStartedAt, c.firstConfirmed = false, time.Time{}, false
	c.gen = genState{pvCeil: c.gen.pvCeil, pvZeroSince: c.gen.pvZeroSince}
	c.resetChecks()
	return Event{
		TS: now, Severity: SevAlarm, Code: EvWriteModeStop,
		Message: what + ": УЗЕ 0 кВт, зупинка того, що запускав тест; запис лишається, далі — кнопками",
		Context: map[string]any{"mode": string(mode)},
	}
}

// gridBack: the grid is on the bus again; the battery stays at 0 until
// «Пуск УЗЕ» is pressed and confirmed, then the hold, then the plan.
func (c *Controller) gridBack(now time.Time) {
	c.state, c.since, c.stopAuto = WriteAwaitStart, now, false
	c.reason = "мережа повернулась — УЗЕ 0 до «Пуск УЗЕ»"
	c.priorStop = ""
	c.resetChecks()
}

// SwitchOffStop: the cabinet switch in OFF on the grid stops the battery
// (offgrid §4.3 rule 7). Not a latched stop: writing and the plan stay,
// and the battery waits for «Пуск УЗЕ» once the switch is back in PQ.
func (c *Controller) SwitchOffStop(now time.Time) {
	if c.state != WriteHold && c.state != WriteRun {
		return
	}
	c.state, c.since, c.stopAuto = WriteAwaitStart, now, false
	c.reason = "перемикач в OFF — УЗЕ зупинена, пуск кнопкою «Пуск УЗЕ» після повернення в PQ"
	if c.og.SwitchTransitionsEnabled {
		c.reason = "перемикач не в PQ — УЗЕ зупинена, після повернення в PQ запуститься сама"
	}
	c.essStarted, c.essStartedAt, c.firstConfirmed = false, time.Time{}, false
	c.resetChecks()
}

// PriorStop is the check that stopped writing before the grid went; ""
// when none did or the operator stopped it.
func (c *Controller) PriorStop() string { return c.priorStop }

// PriorStopAt is when that check latched its stop.
func (c *Controller) PriorStopAt() time.Time { return c.priorStopAt }

func (c *Controller) resetChecks() {
	c.followSince, c.lowVoltSince, c.pollLossSince, c.pccLossSince = time.Time{}, time.Time{}, time.Time{}, time.Time{}
	c.essLossSince, c.pcsModeSince, c.exportSince, c.importSince = time.Time{}, time.Time{}, time.Time{}, time.Time{}
	c.deviationSince = time.Time{}
}

// Off forgets everything once the flag is off.
func (c *Controller) Off() {
	c.reset()
	c.state = WriteOff
}

// gridDataHold: Encombi's data went while the grid fed the bus (§4.3,
// 29.11). Up to grid_hold the battery keeps its last setpoint and the
// grid's own checks still run; after it, 0 with an alarm — never a stop.
// Data back with the grid, the run goes on by itself.
func (c *Controller) gridDataHold(in ControlInputs, cmd *WriteCommand) (bool, []Event) {
	st := in.Supply
	if st == nil || st.Mode != SupplyUnknown || c.lastMode != SupplyGrid || c.gridHold <= 0 {
		return false, nil
	}
	if st.DataAge <= c.gridHold {
		cmd.ESSKw = c.lastRunESS
		cmd.Clamps = append(cmd.Clamps, fmt.Sprintf("дані Encombi застаріли — остання уставка %.0f кВт до %.0f с", c.lastRunESS, c.gridHold.Seconds()))
		return true, nil
	}
	msg := fmt.Sprintf("дані Encombi старші за %.0f с при живленні від мережі — УЗЕ 0 кВт, без зупинки", c.gridHold.Seconds())
	cmd.ESSKw = 0
	cmd.Clamps = append(cmd.Clamps, msg)
	return true, []Event{{TS: in.Now, Severity: SevAlarm, Code: EvEncombiDataStale, Message: msg}}
}

// GeneratorBus: the generator feeds the bus, as last known.
func (c *Controller) GeneratorBus() bool { return c.genBus }

func (c *Controller) observeGenBus(mode SupplyMode) {
	switch mode {
	case SupplyGenerator:
		c.genBus = true
	case SupplyGrid, SupplyIsland, SupplyBlackout:
		// Off the generator the sun's ceiling there starts again at 0.
		c.genBus, c.gen.pvCeil, c.gen.pvZeroSince = false, 0, time.Time{}
	case SupplyTransition:
		c.genBus = false
	}
}

// GenStarted: «Пуск УЗЕ з генератором» is confirmed; the generator
// control takes over.
func (c *Controller) GenStarted(now time.Time) {
	if c.state != WriteModeStop {
		return
	}
	c.essStarted, c.essStartedAt = true, now
	c.state, c.since, c.stopAuto = WriteGenRun, now, false
	c.reason = fmt.Sprintf("УЗЕ з генератором: дозавантаження до %.0f кВт", c.og.GeneratorTargetKw)
	c.gen = genState{pvCeil: c.gen.pvCeil, pvZeroSince: c.gen.pvZeroSince}
	c.resetChecks()
}

// IslandBegin: «Пуск острова» pressed on the dead bus after the grid's
// loss; the entry sequence runs.
func (c *Controller) IslandBegin(now time.Time, by string) bool {
	if c.state != WriteModeStop {
		return false
	}
	c.state, c.since, c.stopAuto = WriteIslandStart, now, false
	c.reason = "«Пуск острова» (" + by + "): вхід в острів"
	c.islandPV, c.essHold = false, true
	c.resetChecks()
	return true
}

// TurningOffFromIsland: writing is being turned off while the battery
// may still be in VSG; turning off puts it back in PQ after its stop.
func (c *Controller) TurningOffFromIsland() bool { return c.state == WriteStopping && c.essHold }

// ExternalIsland: the battery holds the bus in VSG and «Пуск острова»
// did not start it. Nothing is stopped for it automatically: the stop
// would black the site out (§5.2).
func (c *Controller) ExternalIsland() bool { return c.extIsland }

// observeExtIsland latches an island the console did not start: the bus
// live without the grid and the generator, 44364 = 1. The grid, the
// generator or a dead bus end it; data gone stale does not.
func (c *Controller) observeExtIsland(in ControlInputs) []Event {
	switch in.Supply.Mode {
	case SupplyIsland:
		if c.extIsland || islandState(c.state) || !pcsModeVSG(in.Tick) {
			return nil
		}
		c.extIsland = true
		return []Event{{
			TS: in.Now, Severity: SevAlarm, Code: EvIslandExternal,
			Message: "острів тримає УЗЕ у VSG, але не «Пуск острова»: уставки УЗЕ не пишуться, стеля СЕС за зарядом, сама система нічого не зупиняє",
		}}
	case SupplyGrid, SupplyBlackout, SupplyGenerator:
		c.extIsland = false
	}
	return nil
}

// IslandPVOn: the island's PV start went out; its ceiling follows §5.2.
func (c *Controller) IslandPVOn() { c.islandPV = true }

// IslandUp: the battery holds the bus.
func (c *Controller) IslandUp(now time.Time) {
	if c.state != WriteIslandStart {
		return
	}
	c.state, c.since, c.reason = WriteIsland, now, "острів: УЗЕ тримає шину"
	c.essStarted, c.essStartedAt = true, now
}

// IslandExit starts the exit sequence (§5.3).
func (c *Controller) IslandExit(now time.Time, why string) {
	if c.state != WriteIslandStart && c.state != WriteIsland {
		return
	}
	c.state, c.since, c.reason = WriteIslandStop, now, "вихід з острова: "+why
	c.islandPV = false
}

// IslandDone: the battery is stopped and back in PQ; the session goes
// on, the power mode decides what is next.
func (c *Controller) IslandDone(now time.Time, reason string) {
	if !islandState(c.state) {
		return
	}
	c.state, c.since, c.stopAuto, c.reason = WriteModeStop, now, false, reason
	c.essStarted, c.essStartedAt, c.islandPV, c.essHold = false, time.Time{}, false, false
	c.resetChecks()
}

// islandPVCeiling is 40378 in the island (§5.2): 0 until the island's
// PV start, then islandPVRule.
func (c *Controller) islandPVCeiling(in ControlInputs, clamps *[]string) (float64, bool) {
	if c.state != WriteIsland || !c.islandPV {
		c.islandPVCeil = 0
		return 0, true
	}
	ceiling, known := c.islandPVRule(in, clamps)
	if !known {
		return ceiling, known
	}
	// Down at once, up a step a second (§5.2).
	if up := c.islandPVCeil + c.og.IslandPVRampKw; ceiling > up {
		*clamps = append(*clamps, fmt.Sprintf("стеля СЕС %.0f кВт: вгору по %.0f кВт/с", up, c.og.IslandPVRampKw))
		ceiling = up
	}
	c.islandPVCeil = ceiling
	return ceiling, true
}

// islandPVRule is the sun in an island (§5.2): the rating while the
// charge is below 88 %, above it no more than the load, so the sun does
// not overcharge the battery; and never more than the load plus 70 % of
// the battery's largest charge power (the vendor's slide 38).
func (c *Controller) islandPVRule(in ControlInputs, clamps *[]string) (float64, bool) {
	ceiling, known := c.pvCeiling(in, clamps)
	t := in.Tick
	if !known || t.SocPercent == nil || t.PVPowerKw == nil || t.ESSPowerKw == nil {
		return ceiling, known
	}
	load := math.Max(0, *t.PVPowerKw+*t.ESSPowerKw)
	if *t.SocPercent >= c.og.IslandPVFullSocPct {
		if load < ceiling {
			*clamps = append(*clamps, fmt.Sprintf("заряд %.1f%% ≥ %.0f%% — стеля СЕС до споживання %.0f кВт", *t.SocPercent, c.og.IslandPVFullSocPct, load))
			ceiling = load
		}
		return ceiling, true
	}
	if in.ChargeMaxKw > 0 {
		charge := in.ChargeMaxKw * c.og.IslandPVChargeMaxPct / 100
		if limit := load + charge; limit < ceiling {
			*clamps = append(*clamps, fmt.Sprintf("в острові заряд від сонця до %.0f %% (%.0f кВт) — стеля СЕС %.0f кВт", c.og.IslandPVChargeMaxPct, charge, limit))
			ceiling = limit
		}
	}
	return ceiling, true
}

// OperatorStopOffgrid: the operator stopped the battery that runs
// without the grid. The session goes on; the mode's start button is
// open again, nothing else is stopped for it.
func (c *Controller) OperatorStopOffgrid(now time.Time, reason string) {
	if c.state != WriteGenRun {
		return
	}
	c.state, c.since, c.stopAuto, c.reason = WriteModeStop, now, false, reason+" — УЗЕ зупинено, запис лишається"
	c.essStarted, c.essStartedAt = false, time.Time{}
	c.resetChecks()
}

// ClearStop lifts a latched stop (§4.3 rule 8: the switch passed OFF,
// or «Пуск» pressed): on the grid the battery waits for its start, off
// it for the mode's own; the checks start afresh.
func (c *Controller) ClearStop(now time.Time, mode SupplyMode, why string) bool {
	if c.state != WriteStopped {
		return false
	}
	c.state, c.since, c.stopAuto = WriteAwaitStart, now, false
	c.reason = why + " — зупинку знято, УЗЕ 0 до пуску"
	if offGridMode(mode) {
		c.state = WriteModeStop
		c.reason = why + " — зупинку знято, далі пуск режиму"
	}
	c.essStarted, c.essStartedAt, c.firstConfirmed = false, time.Time{}, false
	c.resetChecks()
	c.priorStop = ""
	return true
}

// Stop latches a stop: from now on only safe values go out. auto marks
// a stop from a check (it also stops what the test started).
func (c *Controller) Stop(now time.Time, reason string, auto bool) (Event, bool) {
	if c.state == WriteOff || c.state == WriteStopped || c.state == WriteStopping {
		return Event{}, false
	}
	c.state, c.since, c.reason, c.stopAuto = WriteStopped, now, reason, auto
	pv := "СЕС на номіналі"
	if c.genBus {
		pv = "генератор тримає стеля СЕС"
	}
	return Event{
		TS: now, Severity: SevAlarm, Code: EvWriteStop,
		Message: "зупинка запису: " + reason + " — УЗЕ 0 кВт, " + pv,
		Context: map[string]any{"reason": reason},
	}, true
}

// BeginStopping starts turning off: safe values until both loggers
// confirm them, then the flag drops.
func (c *Controller) BeginStopping(now time.Time, reason string) {
	if c.state == WriteOff || c.state == WriteStopping {
		return
	}
	c.state, c.since, c.reason, c.stoppingAt = WriteStopping, now, reason, now
}

// StoppingSince is when turning off began; zero otherwise.
func (c *Controller) StoppingSince() time.Time {
	if c.state != WriteStopping {
		return time.Time{}
	}
	return c.stoppingAt
}

// StoppingTimedOut reports that the loggers did not confirm the safe
// values in time; the flag drops anyway.
func (c *Controller) StoppingTimedOut(now time.Time) bool {
	return c.state == WriteStopping && now.Sub(c.stoppingAt) > stoppingTimeout
}

// Step computes this tick's command and any stop. It is called only
// while the flag is on.
func (c *Controller) Step(in ControlInputs) (WriteCommand, []Event) {
	var events []Event
	t := in.Tick
	if v, ok := t.Values["pv_rated_kw"]; ok && v > 0 {
		c.lastPVRatedKw = v
	}
	if c.state == WriteOff {
		c.Start(in.Now)
	}
	if c.state == WriteHold && in.Now.Sub(c.since) >= c.holdFor {
		c.state, c.since, c.reason = WriteRun, in.Now, "робота"
	}
	if in.Supply != nil {
		switch m := in.Supply.Mode; {
		case offGridMode(m) && (c.state == WriteAwaitStart || c.state == WriteHold || c.state == WriteRun || c.state == WriteStopped):
			// §4.5: the grid's loss lifts a latched stop too, whatever
			// latched it; a check's reason stays on screen.
			if c.state == WriteStopped && c.stopAuto {
				c.priorStop, c.priorStopAt = c.reason, c.since
			}
			events = append(events, c.modeStop(in.Now, m))
		case m == SupplyGrid && c.state == WriteModeStop:
			c.gridBack(in.Now)
		case c.state == WriteGenRun && (m == SupplyGrid || m == SupplyBlackout || m == SupplyIsland):
			// §6: the generator's breaker opened or the bus went dead.
			events = append(events, c.modeStop(in.Now, m))
		}
		events = append(events, c.observeExtIsland(in)...)
		c.observeGenBus(in.Supply.Mode)
		if in.Supply.Mode != SupplyUnknown {
			c.lastMode = in.Supply.Mode
		}
	}
	settling := in.Supply != nil && in.Supply.Settling
	gridStates := c.state == WriteAwaitStart || c.state == WriteHold || c.state == WriteRun
	if (gridStates || c.state == WriteGenRun) && !settling {
		if reason := c.checkStops(in, gridStates); reason != "" {
			if ev, ok := c.Stop(in.Now, reason, true); ok {
				events = append(events, ev)
			}
		}
	}

	cmd := WriteCommand{At: in.Now, State: c.state, Reason: c.reason, Since: c.since}
	gridHeld := false
	switch c.state {
	case WriteRun:
		cmd.PVLimitKw, cmd.PVKnown = c.pvCeiling(in, &cmd.Clamps)
		cmd.Reason = in.Decision.ReasonCode
		planned := in
		if kw := c.takeoverKw; kw != nil {
			c.takeoverKw = nil
			planned.Decision.PBessVirtualKw = *kw
			cmd.Clamps = append(cmd.Clamps, "перехоплення працюючої УЗЕ: перша уставка — її потужність "+wholeKw(*kw)+" кВт (40392)")
		}
		cmd.ESSKw = c.essCommand(planned, &cmd.Clamps)
		var evs []Event
		gridHeld, evs = c.gridDataHold(in, &cmd)
		events = append(events, evs...)
	case WriteAwaitStart, WriteHold:
		cmd.PVLimitKw, cmd.PVKnown = c.pvCeiling(in, &cmd.Clamps)
	case WriteGenRun:
		events = append(events, c.genCommand(in, &cmd)...)
		if settling {
			cmd.ESSKw, c.gen.last = 0, 0
			cmd.Clamps = append(cmd.Clamps, "живлення змінюється — УЗЕ 0")
		}
	case WriteIslandStart, WriteIsland, WriteIslandStop:
		cmd.ESSHold = true
		cmd.PVLimitKw, cmd.PVKnown = c.islandPVCeiling(in, &cmd.Clamps)
		switch {
		case c.state == WriteIsland:
			cmd.ESSRefKw = in.IslandRefKw
		case c.state == WriteIslandStop && c.essStarted:
			zero := 0.0
			cmd.ESSRefKw = &zero
		}
	default:
		if c.extIsland {
			cmd.ESSHold = true
			cmd.PVLimitKw, cmd.PVKnown = c.islandPVRule(in, &cmd.Clamps)
			cmd.Clamps = append(cmd.Clamps, "острів не від «Пуск острова» — уставки УЗЕ не пишуться")
			break
		}
		// Stopped, turning off or the grid gone: battery 0, PV on its
		// rating (§12.4) — but on the generator the PV ceiling keeps it
		// off reverse power and over its minimum (offgrid §6 п. 5).
		rated := c.pvRated(t)
		cmd.PVLimitKw, cmd.PVKnown = rated, rated > 0
		if c.genBus {
			events = append(events, c.genBusPV(in, &cmd)...)
		}
		cmd.ESSHold = c.state == WriteStopping && c.essHold
	}
	if c.state == WriteRun && cmd.ESSKw != 0 && settling {
		cmd.ESSKw = 0
		cmd.Clamps = append(cmd.Clamps, "живлення змінюється — УЗЕ 0")
	}
	if c.state == WriteRun && cmd.ESSKw != 0 && in.Avail != nil && !gridHeld {
		if a := in.Avail.Power; !a.OK {
			cmd.ESSKw = 0
			cmd.Clamps = append(cmd.Clamps, a.Reason+" — УЗЕ 0")
		} else if typ := in.Decision.ManualType; typ != "" {
			if a := in.Avail.ManualOK(typ); !a.OK {
				cmd.ESSKw = 0
				cmd.Clamps = append(cmd.Clamps, "ручна команда «"+typ+"» недоступна: "+a.Reason+" — УЗЕ 0")
			}
		}
	}
	if c.state != WriteGenRun && !islandState(c.state) && !c.extIsland {
		// No PCC on the generator or in the island: the ceiling of
		// export does not apply.
		cmd.ESSKw, cmd.PVLimitKw = c.exportCeiling(in, cmd.ESSKw, cmd.PVLimitKw, cmd.PVKnown, &cmd.Clamps)
	}
	cmd.ESSKw = round1(cmd.ESSKw)
	cmd.PVLimitKw = round1(cmd.PVLimitKw)
	switch {
	case c.state != WriteRun:
		c.lastRunESS = 0
	case !gridHeld:
		c.lastRunESS = cmd.ESSKw
	}

	c.track(in, cmd.ESSKw)
	return cmd, events
}

// essCommand applies the write-side clamps to the engine's battery
// command: the hard SOC window, the logger's available power and the
// first-command cap. The engine already applied its own chain; these
// hold whatever the manifest said.
func (c *Controller) essCommand(in ControlInputs, clamps *[]string) float64 {
	t := in.Tick
	p := in.Decision.PBessVirtualKw
	note := func(s string) { *clamps = append(*clamps, s) }
	if p == 0 {
		return 0
	}
	if t.SocPercent == nil {
		note("SOC невідомий — 0")
		return 0
	}
	soc := *t.SocPercent
	if p > 0 && soc <= c.cfg.SocMinPct {
		note(fmt.Sprintf("SOC %.1f%% ≤ %.0f%% — розряд заборонено", soc, c.cfg.SocMinPct))
		return 0
	}
	if p < 0 && soc >= c.cfg.SocMaxPct {
		note(fmt.Sprintf("SOC %.1f%% ≥ %.0f%% — заряд заборонено", soc, c.cfg.SocMaxPct))
		return 0
	}
	if p > 0 {
		if t.ESSDischargeMaxKw == nil {
			note("40492 невідомий — розряд 0")
			return 0
		}
		if p > *t.ESSDischargeMaxKw {
			note(fmt.Sprintf("доступний розряд %.0f кВт (40492)", *t.ESSDischargeMaxKw))
			p = *t.ESSDischargeMaxKw
		}
	} else {
		if t.ESSChargeMaxKw == nil {
			note("40490 невідомий — заряд 0")
			return 0
		}
		if -p > *t.ESSChargeMaxKw {
			note(fmt.Sprintf("доступний заряд %.0f кВт (40490)", *t.ESSChargeMaxKw))
			p = -*t.ESSChargeMaxKw
		}
	}
	if capKw := c.firstCapKw(); !c.firstConfirmed && math.Abs(p) > capKw {
		note(fmt.Sprintf("перша ненульова команда ≤ %.0f кВт", capKw))
		p = math.Copysign(capKw, p)
	}
	return p
}

// pvRated is the PV rating to write: the last 40396 read, never above
// the one read now. While PV starts the logger's 40396 grows inverter
// by inverter (ze 17.11: 165, 550, 660 kW); with every inverter off it
// reads 0 and PV is not written.
func (c *Controller) pvRated(t Tick) float64 {
	rated := c.lastPVRatedKw
	if v, ok := t.Values["pv_rated_kw"]; ok && v < rated {
		rated = v
	}
	return rated
}

// pvCeiling is 40378 before the export ceiling: the rating from 40396,
// lowered by the share of the inverters in fault. false when 40396 has
// never been read or reads 0: PV is then not written at all.
func (c *Controller) pvCeiling(in ControlInputs, clamps *[]string) (float64, bool) {
	rated := c.pvRated(in.Tick)
	if rated <= 0 {
		return 0, false
	}
	if n, f := in.InverterCount, in.InverterFaults; n > 0 && f > 0 {
		if f > n {
			f = n
		}
		*clamps = append(*clamps, fmt.Sprintf("стеля СЕС − %d/%d інверторів у несправності", f, n))
		return rated * float64(n-f) / float64(n), true
	}
	return rated, true
}

// exportCeiling keeps the PCC export at or under the ceiling: first less
// discharge, then a lower PV ceiling (cutover §4, §12.3 п. 3).
func (c *Controller) exportCeiling(in ControlInputs, ess, pvLimit float64, pvKnown bool, clamps *[]string) (float64, float64) {
	t := in.Tick
	capKw := in.ExportCapKw
	if capKw <= 0 || t.GridPowerKw == nil || t.ESSPowerKw == nil {
		// Unknown ceiling or PCC: no battery export at all.
		if ess > 0 && t.LoadPowerKw != nil && t.PVPowerKw != nil {
			if deficit := math.Max(0, *t.LoadPowerKw-*t.PVPowerKw); ess > deficit {
				*clamps = append(*clamps, "PCC або стеля експорту невідомі — розряд до дефіциту")
				ess = deficit
			}
		} else if ess > 0 {
			*clamps = append(*clamps, "PCC або стеля експорту невідомі — розряд 0")
			ess = 0
		}
		return ess, pvLimit
	}
	// More discharge by Δ exports Δ more.
	export := -*t.GridPowerKw + (ess - *t.ESSPowerKw)
	if export <= capKw {
		return ess, pvLimit
	}
	excess := export - capKw
	if ess > 0 {
		cut := math.Min(ess, excess)
		ess -= cut
		excess -= cut
		*clamps = append(*clamps, fmt.Sprintf("стеля експорту %.0f кВт — розряд зменшено", capKw))
	}
	if excess > 0 && pvKnown && t.PVPowerKw != nil {
		limit := math.Max(0, *t.PVPowerKw-excess)
		if limit < pvLimit {
			pvLimit = limit
			*clamps = append(*clamps, fmt.Sprintf("стеля експорту %.0f кВт — СЕС обмежено", capKw))
		}
	}
	return ess, pvLimit
}

// checkStops returns why writing must stop now, or "". grid adds the
// checks of the grid (cutover §9): its voltages, the PCC meter, import
// and export. With the generator the PCC meter drops out of the logger
// and the grid thresholds do not apply (offgrid §6 п. 3).
func (c *Controller) checkStops(in ControlInputs, grid bool) string {
	for _, check := range []func(ControlInputs, bool) string{
		c.slAlarmStop, c.pcsShutdownStop, c.pcsModeStop, c.controlModeStop, c.pollLossStop,
		c.lowVoltageStop, c.pccLossStop, c.essLossStop, c.importStop, c.exportStop,
	} {
		if reason := check(in, grid); reason != "" {
			return reason
		}
	}
	return c.factStop(in)
}

// heldFor is the stops' common rule: a condition that has held for d
// since *since stops writing; one that does not hold resets *since.
func heldFor(since *time.Time, now time.Time, cond bool, d time.Duration) bool {
	if !cond {
		*since = time.Time{}
		return false
	}
	if since.IsZero() {
		*since = now
	}
	return now.Sub(*since) >= d
}

func (c *Controller) slAlarmStop(in ControlInputs, _ bool) string {
	if words, ok := in.Tick.SLAlarmWords(); ok {
		for _, w := range words {
			if w != 0 {
				return "аварія SmartLogger [" + strings.Join(slAlarmHex(words), " ") + "]"
			}
		}
	}
	return ""
}

// pcsShutdownStop: before the confirmed start a stopped PCS is the
// expected state.
func (c *Controller) pcsShutdownStop(in ControlInputs, _ bool) string {
	if t := in.Tick; c.essStarted && t.PCSShutdown != nil && *t.PCSShutdown {
		return "УЗЕ знову зупинилась після пуску (40540)"
	}
	return ""
}

// pcsModeStop is cutover §12.7: after the start the PCS stays in PQ
// (44364 = 0).
func (c *Controller) pcsModeStop(in ControlInputs, _ bool) string {
	if t := in.Tick; heldFor(&c.pcsModeSince, in.Now, c.essStarted && !pcsModePQ(t), stopPCSModeAfter) {
		return "режим PCS не PQ (" + pcsModeText(t) + ")"
	}
	return ""
}

func (c *Controller) controlModeStop(in ControlInputs, _ bool) string {
	if mode, bad := controlModeOff(in.Tick); bad {
		return "режим керування 40737 = " + mode + ", має бути 4"
	}
	return ""
}

func (c *Controller) pollLossStop(in ControlInputs, _ bool) string {
	q := in.Tick.DataQuality
	if heldFor(&c.pollLossSince, in.Now, q == QualityStale || q == QualityFault, stopPollLossAfter) {
		return "втрата зв'язку з SmartLogger (" + q + ")"
	}
	return ""
}

func (c *Controller) lowVoltageStop(in ControlInputs, grid bool) string {
	low := lowVoltages(&in.Tick)
	if heldFor(&c.lowVoltSince, in.Now, grid && len(low) > 0, stopVoltageAfter) {
		return "низька напруга мережі: " + strings.Join(low, "; ")
	}
	return ""
}

// pccLossStop: without 40505 neither the import limit nor the export
// ceiling is watched; without the grid, none of the three.
func (c *Controller) pccLossStop(in ControlInputs, grid bool) string {
	t := in.Tick
	if !grid {
		c.pccLossSince, c.importSince, c.exportSince = time.Time{}, time.Time{}, time.Time{}
		return ""
	}
	if t.GridPowerKw != nil {
		c.pccLossSince = time.Time{}
		return ""
	}
	c.importSince, c.exportSince = time.Time{}, time.Time{}
	if heldFor(&c.pccLossSince, in.Now, true, stopPollLossAfter) {
		return "потужність PCC 40505: " + pccMissing(&t)
	}
	return ""
}

// essLossStop: without 40392, the battery's following is not watched.
func (c *Controller) essLossStop(in ControlInputs, _ bool) string {
	if heldFor(&c.essLossSince, in.Now, in.Tick.ESSPowerKw == nil, stopPollLossAfter) {
		return "потужність УЗЕ 40392: немає даних"
	}
	return ""
}

func (c *Controller) importStop(in ControlInputs, grid bool) string {
	if in.Tick.GridPowerKw == nil || !grid {
		return ""
	}
	p, limit := *in.Tick.GridPowerKw, in.ImportLimitKw
	if heldFor(&c.importSince, in.Now, limit > 0 && p >= importStopShare*limit, stopImportAfter) {
		return fmt.Sprintf("імпорт %.0f кВт біля ліміту %.0f кВт", p, limit)
	}
	return ""
}

func (c *Controller) exportStop(in ControlInputs, grid bool) string {
	if in.Tick.GridPowerKw == nil || !grid {
		return ""
	}
	p, capKw := *in.Tick.GridPowerKw, in.ExportCapKw
	if heldFor(&c.exportSince, in.Now, capKw > 0 && -p > capKw, stopExportAfter) {
		return fmt.Sprintf("відпуск %.0f кВт понад стелю %.0f кВт довше хвилини", -p, capKw)
	}
	return ""
}

// factStop compares the battery's actual power with the commands of the
// last factWindow (cutover §12.3 п. 6): zero within 2 kW, otherwise
// within 10 kW or 5 %, against the logger's available power when that
// is lower. For startGrace after the confirmed start zero is within
// startZeroTolKw; above the SOC window any command is within
// highSocTolKw. Out of tolerance for factStopAfter stops writing.
func (c *Controller) factStop(in ControlInputs) string {
	t, now := in.Tick, in.Now
	if t.ESSPowerKw == nil || len(c.history) == 0 {
		return ""
	}
	lo, hi := c.commandRange(now)
	lo, hi = availableRange(t, lo), availableRange(t, hi)
	tol := factZeroTolKw
	switch {
	case math.Max(math.Abs(lo), math.Abs(hi)) > factZeroTolKw:
		tol = math.Max(factMinTolKw, factTolShare*math.Max(math.Abs(lo), math.Abs(hi)))
	case c.essStarted && now.Sub(c.essStartedAt) < startGrace:
		tol = startZeroTolKw
	}
	if t.SocPercent != nil && *t.SocPercent > c.cfg.SocMaxPct && tol < highSocTolKw {
		tol = highSocTolKw
	}
	actual := *t.ESSPowerKw
	inside := actual >= lo-tol && actual <= hi+tol
	if c.state == WriteGenRun && hi <= 0 && actual >= lo-tol && actual <= tol {
		// With the generator a charge short of the command only loads the
		// generator less; the PV ceiling keeps it over its minimum (ze
		// 01.12 13:10: 218 kW taken of 230 asked stopped the battery and
		// dropped the generator to 87 kW).
		inside = true
	}
	if inside {
		c.deviationSince = time.Time{}
		if !c.firstConfirmed && math.Max(math.Abs(lo), math.Abs(hi)) > firstCommandEpsKw {
			if c.followSince.IsZero() {
				c.followSince = now
			}
			if now.Sub(c.followSince) >= factConfirmAfter {
				c.firstConfirmed = true
			}
		}
		return ""
	}
	c.followSince = time.Time{}
	if c.deviationSince.IsZero() {
		c.deviationSince = now
	}
	if now.Sub(c.deviationSince) >= factStopAfter {
		// In the block's words (block_ui §7.3, §1 п.19; §14.10 п.85): whole
		// kW, «−», one command when the range is one.
		cmd := wholeKw(lo)
		if wholeKw(hi) != cmd {
			cmd += "…" + wholeKw(hi)
		}
		return "не виконувала команду (факт " + wholeKw(actual) + " кВт, команда " + cmd + " кВт)"
	}
	return ""
}

// wholeKw is a power in whole kW with «−» for a minus, never «−0».
func wholeKw(v float64) string {
	r := math.Round(v)
	if r < 0 {
		return "−" + strconv.FormatFloat(-r, 'f', 0, 64)
	}
	return strconv.FormatFloat(math.Abs(r), 'f', 0, 64)
}

// availableRange caps an expected power by what the logger allows now.
func availableRange(t Tick, p float64) float64 {
	if p > 0 && t.ESSDischargeMaxKw != nil && p > *t.ESSDischargeMaxKw {
		return *t.ESSDischargeMaxKw
	}
	if p < 0 && t.ESSChargeMaxKw != nil && -p > *t.ESSChargeMaxKw {
		return -*t.ESSChargeMaxKw
	}
	return p
}

func (c *Controller) commandRange(now time.Time) (lo, hi float64) {
	first := true
	for _, s := range c.history {
		if now.Sub(s.at) > factWindow {
			continue
		}
		if first || s.kw < lo {
			lo = s.kw
		}
		if first || s.kw > hi {
			hi = s.kw
		}
		first = false
	}
	return lo, hi
}

func (c *Controller) track(in ControlInputs, kw float64) {
	c.history = append(c.history, cmdSample{at: in.Now, kw: kw})
	cut := 0
	for cut < len(c.history) && in.Now.Sub(c.history[cut].at) > factWindow {
		cut++
	}
	c.history = c.history[cut:]
}

// controlModeRemote is 40737 = 4, remote communication scheduling: the
// only mode in which the loggers take a third-party EMS's setpoints.
const controlModeRemote = 4

// controlModeReadings are the 40737 readings of every topology, with
// their words for the health check.
var controlModeReadings = [...]struct{ key, label string }{
	{"active_power_control_mode", "40737"},
	{"pv_active_power_control_mode", "СЕС 40737"},
	{"ess_active_power_control_mode", "УЗЕ 40737"},
}

// controlModeOff reports a 40737 reading other than remote on any
// logger.
func controlModeOff(t Tick) (string, bool) {
	for _, r := range controlModeReadings {
		if v, ok := t.Values[r.key]; ok && v != controlModeRemote {
			return fmt.Sprintf("%g", v), true
		}
	}
	return "", false
}

var meterPhaseKeys = [3]string{"meter_phase_a_voltage_v", "meter_phase_b_voltage_v", "meter_phase_c_voltage_v"}

func lineVoltageKeys(prefix string) [3]string {
	return [3]string{prefix + "grid_line_voltage_ab_v", prefix + "grid_line_voltage_bc_v", prefix + "grid_line_voltage_ca_v"}
}

// pccMeterSilent: the loggers answer, but the PV logger has no reading
// of its PCC meter: no 40505, the meter's phases 0 V or no value. On ze
// 17.11.2026 13:48–14:25 the phases read 0 V, then no value, while the
// bus kept 222–226 V.
func pccMeterSilent(t *Tick) bool {
	if t.GridPowerKw != nil || (t.DataQuality != QualityOK && t.DataQuality != QualityEstimated) {
		return false
	}
	zero, missing := 0, 0
	for _, k := range meterPhaseKeys {
		switch v, ok := t.Values[k]; {
		case !ok:
			missing++
		case v == 0:
			zero++
		}
	}
	return zero == len(meterPhaseKeys) || missing == len(meterPhaseKeys)
}

// busLive: a logger's line voltages read the bus. In a blackout they
// read 0 too, and the meter's 0 V phases stay an undervoltage.
func busLive(t *Tick) bool {
	for _, prefix := range []string{"", "pv_", "ess_"} {
		for _, k := range lineVoltageKeys(prefix) {
			if t.Values[k] > 0 {
				return true
			}
		}
	}
	return false
}

func meterPhasesRead(t *Tick) bool {
	for _, k := range meterPhaseKeys {
		if _, ok := t.Values[k]; !ok {
			return false
		}
	}
	return true
}

// pccMissing says why 40505 has no value, for stops and consoles.
func pccMissing(t *Tick) string {
	if pccMeterSilent(t) {
		return "немає даних — лічильник PCC не відповідає"
	}
	return "немає даних"
}

// The grid's undervoltage: a PCC meter phase below 200 V, a logger's
// line voltage below 350 V — for the stop and for the health check.
const (
	phaseMinV = 200
	lineMinV  = 350
)

// voltageGroup is three readings with one threshold. stop and check
// are its words in the stop's reason and in the health check. idle0:
// line voltages come from the inverters/PCS behind a logger, and all
// three read exactly 0 when those are not measuring (ze PV inverters in
// night standby) — no measurement, not an undervoltage.
type voltageGroup struct {
	stop, check string
	keys        [3]string
	min         float64
	idle0       bool
}

// voltageGroups are the meter's phases, then each logger's lines. The
// 0 V phases of a silent PCC meter on a live bus are no reading: with
// silent the phases are left out.
func voltageGroups(silent bool) []voltageGroup {
	groups := []voltageGroup{
		{"лінія", "лінія", lineVoltageKeys(""), lineMinV, true},
		{"лінія СЕС", "СЕС", lineVoltageKeys("pv_"), lineMinV, true},
		{"лінія УЗЕ", "УЗЕ", lineVoltageKeys("ess_"), lineMinV, true},
	}
	if silent {
		return groups
	}
	return append([]voltageGroup{{"фаза", "фази", meterPhaseKeys, phaseMinV, false}}, groups...)
}

// lowVoltages lists the readings below the stop thresholds. Line
// voltages that all read 0 are an idle inverter group, not an
// undervoltage; the missing 40505 of a silent meter stops writing.
func lowVoltages(t *Tick) []string {
	var low []string
	for _, g := range voltageGroups(pccMeterSilent(t) && busLive(t)) {
		var below []string
		zero, seen := true, false
		for _, k := range g.keys {
			v, ok := t.Values[k]
			if !ok {
				continue
			}
			seen = true
			if v != 0 {
				zero = false
			}
			if v < g.min {
				below = append(below, fmt.Sprintf("%s %.0f В", g.stop, v))
			}
		}
		if !seen || (g.idle0 && zero) {
			continue
		}
		low = append(low, below...)
	}
	return low
}
