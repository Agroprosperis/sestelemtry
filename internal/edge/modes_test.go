package edge

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

const (
	bitsGridPQ     = 0x01CE // T1, section, ESS, RN1, RN2, PQ
	bitsGridVSG    = 0x02CE // the same with the switch in VSG
	bitsBlackoutPQ = 0x010C // section, ESS, PQ: no incomer, no generator
	bitsBlackoutVS = 0x020C // section, ESS, VSG
	bitsGenPQ      = 0x052C // section, ESS, generator breaker, PQ, RN3
)

func offgridService(t *testing.T) *Service {
	t.Helper()
	cfg := zeCfg(t)
	cfg.Encombi.Enabled, cfg.Encombi.Host = true, "10.28.40.103"
	s := writeService(t, cfg)
	s.supply = newSupplyTracker(cfg.Encombi.Debounce)
	return s
}

// supplyTick is one second of the core loop's input side: a fresh
// Encombi reading, the tick, the power mode taken.
func supplyTick(s *Service, at time.Time, bits uint16, busV float64, values map[string]float64) Tick {
	r := encombiReading{At: at, DIBits: bits, Alive: true, BusV: [3]float64{busV, busV, busV}}
	s.lastEncombi.Store(&r)
	tk := tickAt(at, values)
	s.observeSupply(context.Background(), at, &tk)
	s.lastTick.Store(&tk)
	s.norm.Observe(reading{role: RoleESS, at: at, values: values})
	return tk
}

// drainJobs takes every queued one-shot of both loggers.
func drainJobs(s *Service) []oneShotJob {
	var out []oneShotJob
	for _, role := range []DeviceRole{RolePV, RoleESS} {
		for {
			j, ok := job(s, role)
			if !ok {
				break
			}
			out = append(out, j)
		}
	}
	return out
}

func TestAvailabilityTable(t *testing.T) {
	cases := []struct {
		mode       SupplyMode
		sw         SwitchPos
		power      bool
		reason     string
		essStart   bool
		pvStart    bool
		manualOpen []string
	}{
		{SupplyGrid, SwitchPQ, true, "", true, true, manualTypes},
		{SupplyGrid, SwitchVSG, false, "перемикач у VSG", false, false, nil},
		{SupplyGrid, SwitchOff, false, "перемикач в OFF", false, true, nil},
		{SupplyGrid, SwitchUnknown, false, "не читається", false, false, nil},
		{SupplyBlackout, SwitchPQ, false, "немає живлення", false, false, nil},
		{SupplyBlackout, SwitchVSG, false, "з локальної консолі", false, false, nil},
		{SupplyIsland, SwitchVSG, false, "не задається", false, false, nil},
		{SupplyIsland, SwitchPQ, false, "острів зупиняється", false, false, nil},
		{SupplyGenerator, SwitchPQ, false, "робота від генератора", false, false, []string{ManualHold, ManualTarget}},
		{SupplyGenerator, SwitchVSG, false, "переведіть у PQ", false, false, nil},
		{SupplyTransition, SwitchPQ, false, "перехід", false, false, nil},
		{SupplyUnknown, SwitchUnknown, false, "Encombi", false, false, nil},
	}
	for _, c := range cases {
		a := availabilityFor(SupplyState{Mode: c.mode, Switch: c.sw})
		name := string(c.mode) + "/" + string(c.sw)
		if a.Power.OK != c.power || a.Plan.OK != c.power || !strings.Contains(a.Restriction, c.reason) {
			t.Errorf("%s: power %v plan %v restriction %q", name, a.Power.OK, a.Plan.OK, a.Restriction)
		}
		if a.Button(CmdESSStart).OK != c.essStart || a.Button(CmdArrayStartESS).OK != c.essStart || a.Button(CmdPVStart).OK != c.pvStart {
			t.Errorf("%s: ess start %v, pv start %v", name, a.Button(CmdESSStart), a.Button(CmdPVStart))
		}
		for id, cmd := range oneShots {
			if !cmd.Start && !a.Button(id).OK {
				t.Errorf("%s: stop %s closed", name, id)
			}
		}
		// §4.3 (29.11): from the grid with PQ, a dead bus with any switch,
		// the generator with PQ.
		want := (c.mode == SupplyGrid && c.sw == SwitchPQ) || c.mode == SupplyBlackout || (c.mode == SupplyGenerator && c.sw == SwitchPQ)
		if got := a.Button(ActWriteEnable).OK; got != want {
			t.Errorf("%s: write enable %v", name, got)
		}
		openSet := map[string]bool{}
		for _, m := range c.manualOpen {
			openSet[m] = true
		}
		for _, m := range manualTypes {
			if a.ManualOK(m).OK != openSet[m] {
				t.Errorf("%s: manual %s open=%v", name, m, a.ManualOK(m).OK)
			}
		}
	}
	var none *Availability
	if !none.Button(CmdESSStart).OK || !none.ManualOK(ManualFixed).OK {
		t.Fatal("encombi off must not close anything")
	}
}

// The plan's rule of rules (offgrid §2, «нічого не запускається само»):
// the grid goes and comes back with no button pressed — the battery is
// stopped, the session goes on, and not one start or 44365 goes out.
func TestGridLossKeepsTheSessionAndStartsNothing(t *testing.T) {
	s := offgridService(t)
	enableForTest(t, s)
	ctx := context.Background()
	d := func() *Decision { return &Decision{PBessVirtualKw: 300, ReasonCode: "test"} }
	at := testTS
	for i := 0; i < 3; i++ {
		at = testTS.Add(time.Duration(i) * time.Second)
		s.stepWrite(ctx, at, supplyTick(s, at, bitsGridPQ, 228, essStopped()), d())
	}
	if j := drainJobs(s); len(j) != 1 || j[0].id != CmdPCSPQ {
		t.Fatalf("enabling queued %+v, want 44365 = 0 once", j)
	}
	s.onCommandResult(ctx, cmdResult{id: CmdPCSPQ, at: at})
	press(t, s, at, CmdESSStart)
	at = at.Add(10 * time.Second)
	s.stepWrite(ctx, at, supplyTick(s, at, bitsGridPQ, 228, essRunning()), d())
	if s.ctl.State() != WriteHold {
		t.Fatalf("after the start: %s", s.ctl.State())
	}
	run := at.Add(s.cfg.Control.Write.InitialHold + time.Second)
	s.stepWrite(ctx, run, supplyTick(s, run, bitsGridPQ, 228, essRunning()), d())
	if c := s.writeCmd.Load(); c.State != WriteRun || c.ESSKw == 0 {
		t.Fatalf("run: %+v", c)
	}

	// The grid goes: the PCS trips, the bus is dead.
	var seen []oneShotJob
	for i := 1; i <= 5; i++ {
		at = run.Add(time.Duration(i) * time.Second)
		s.stepWrite(ctx, at, supplyTick(s, at, bitsBlackoutPQ, 0, essStopped()), d())
		seen = append(seen, drainJobs(s)...)
	}
	if s.ctl.State() != WriteModeStop || !s.gate.Enabled() {
		t.Fatalf("after the grid went: state %s, gate %v", s.ctl.State(), s.gate.Enabled())
	}
	if c := s.writeCmd.Load(); c.ESSKw != 0 {
		t.Fatalf("battery command with the grid gone: %+v", c)
	}
	if len(seen) != 1 || seen[0].addr != 40198 {
		t.Fatalf("one-shots on the grid's loss: %+v, want the battery stop only", seen)
	}
	s.onCommandResult(ctx, cmdResult{id: CmdESSStop, at: at})

	// The grid comes back and stays: still nothing starts.
	back := at
	for i := 1; i <= 15*60; i += 5 {
		at = back.Add(time.Duration(i) * time.Second)
		s.stepWrite(ctx, at, supplyTick(s, at, bitsGridPQ, 228, essStopped()), d())
		seen = append(seen, drainJobs(s)...)
	}
	if len(seen) != 1 {
		t.Fatalf("one-shots after the grid came back: %+v", seen[1:])
	}
	if c := s.writeCmd.Load(); c.State != WriteAwaitStart || c.ESSKw != 0 {
		t.Fatalf("after the grid came back: %+v", c)
	}
	// A person starts it again: the start goes out, then the hold.
	press(t, s, at, CmdESSStart)
	at = at.Add(10 * time.Second)
	s.stepWrite(ctx, at, supplyTick(s, at, bitsGridPQ, 228, essRunning()), d())
	if s.ctl.State() != WriteHold {
		t.Fatalf("restart by the button: %s", s.ctl.State())
	}
}

func TestStartsClosedByThePowerMode(t *testing.T) {
	s := offgridService(t)
	enableForTest(t, s)
	ctx := context.Background()
	at := testTS
	for i := 0; i < 3; i++ {
		at = testTS.Add(time.Duration(i) * time.Second)
		supplyTick(s, at, bitsBlackoutPQ, 0, essStopped())
	}
	if r := s.onCommandRequest(ctx, at, cmdRequest{id: CmdESSStart, by: "t"}); r.OK || !strings.Contains(r.Error, "немає живлення") {
		t.Fatalf("start in a blackout: %+v", r)
	}
	if r := s.onCommandRequest(ctx, at, cmdRequest{id: CmdESSStop, by: "t"}); !r.OK {
		t.Fatalf("a stop is always open: %+v", r)
	}
	for i := 3; i < 6; i++ {
		at = testTS.Add(time.Duration(i) * time.Second)
		supplyTick(s, at, bitsGridVSG, 228, essStopped())
	}
	for _, id := range []string{CmdESSStart, CmdPVStart, CmdArrayStartESS} {
		if r := s.onCommandRequest(ctx, at, cmdRequest{id: id, by: "t"}); r.OK || !strings.Contains(r.Error, "VSG") {
			t.Fatalf("%s with the switch in VSG: %+v", id, r)
		}
	}
	if r := s.onCommandRequest(ctx, at, cmdRequest{id: CmdPVStop, by: "t"}); !r.OK {
		t.Fatalf("PV stop: %+v", r)
	}
}

// §4.3: switch away from PQ, unknown data: the battery at 0, no stop.
func TestRunHoldsZeroWhenThePowerModeClosesIt(t *testing.T) {
	cfg := zeCfg(t).Control.Write
	c := NewController(cfg)
	c.Start(testTS)
	c.ESSStarted(testTS)
	at := testTS.Add(cfg.InitialHold + time.Second)
	in := func(at time.Time, st SupplyState, a *Availability, dec Decision) ControlInputs {
		tk := controlTick(nil)
		tk.TS = at
		return ControlInputs{Now: at, Tick: tk, Decision: dec, ExportCapKw: 850, ImportLimitKw: 1700, Supply: &st, Avail: a}
	}
	grid := SupplyState{Mode: SupplyGrid, Switch: SwitchPQ}
	cmd, _ := c.Step(in(at, grid, availabilityFor(grid), Decision{PBessVirtualKw: 50}))
	if cmd.State != WriteRun || cmd.ESSKw != 50 {
		t.Fatalf("grid/PQ: %+v", cmd)
	}
	vsg := SupplyState{Mode: SupplyGrid, Switch: SwitchVSG}
	cmd, evs := c.Step(in(at.Add(time.Second), vsg, availabilityFor(vsg), Decision{PBessVirtualKw: 50}))
	if cmd.State != WriteRun || cmd.ESSKw != 0 || len(evs) != 0 || !strings.Contains(strings.Join(cmd.Clamps, ";"), "VSG") {
		t.Fatalf("grid/VSG: %+v %v", cmd, evs)
	}
	unknown := SupplyState{Mode: SupplyUnknown, Switch: SwitchUnknown}
	cmd, _ = c.Step(in(at.Add(2*time.Second), unknown, availabilityFor(unknown), Decision{PBessVirtualKw: 50}))
	if cmd.State != WriteRun || cmd.ESSKw != 0 {
		t.Fatalf("unknown: %+v", cmd)
	}
	closedCover := allOpen()
	closedCover.Manual[ManualCover] = Avail{Reason: "тест"}
	cmd, _ = c.Step(in(at.Add(3*time.Second), grid, closedCover, Decision{PBessVirtualKw: 50, ManualType: ManualCover}))
	if cmd.ESSKw != 0 || !strings.Contains(strings.Join(cmd.Clamps, ";"), "«cover» недоступна") {
		t.Fatalf("closed manual: %+v", cmd)
	}
}

// §4.3 (ems-spec 5c955be): Encombi's data gone while the grid feeds the
// bus — the last setpoint holds up to 30 s, then 0 with an alarm and no
// stop; the data back with the grid, the plan goes on.
func TestRunKeepsTheSetpointWhenEncombiGoesOnTheGrid(t *testing.T) {
	cfg := zeCfg(t).Control.Write
	c := NewController(cfg).WithGridHold(30 * time.Second)
	c.Start(testTS)
	c.ESSStarted(testTS)
	at := testTS.Add(cfg.InitialHold + time.Second)
	in := func(at time.Time, st SupplyState, kw float64) ControlInputs {
		tk := controlTick(nil)
		tk.TS = at
		return ControlInputs{Now: at, Tick: tk, Decision: Decision{PBessVirtualKw: kw}, ExportCapKw: 850, ImportLimitKw: 1700,
			Supply: &st, Avail: availabilityFor(st)}
	}
	grid := SupplyState{Mode: SupplyGrid, Switch: SwitchPQ, Fresh: true}
	gone := func(age time.Duration) SupplyState {
		return SupplyState{Mode: SupplyUnknown, Switch: SwitchUnknown, DataAge: age}
	}
	if cmd, _ := c.Step(in(at, grid, 50)); cmd.ESSKw != 50 {
		t.Fatalf("grid: %+v", cmd)
	}
	cmd, evs := c.Step(in(at.Add(time.Second), gone(10*time.Second), 90))
	if cmd.State != WriteRun || cmd.ESSKw != 50 || len(evs) != 0 || !strings.Contains(strings.Join(cmd.Clamps, ";"), "остання уставка 50") {
		t.Fatalf("10 s without the data: %+v %v", cmd, evs)
	}
	cmd, evs = c.Step(in(at.Add(2*time.Second), gone(31*time.Second), 90))
	if cmd.State != WriteRun || cmd.ESSKw != 0 || len(evs) != 1 || evs[0].Code != EvEncombiDataStale || evs[0].Severity != SevAlarm {
		t.Fatalf("31 s without the data: %+v %v", cmd, evs)
	}
	if cmd, _ = c.Step(in(at.Add(3*time.Second), grid, 80)); cmd.State != WriteRun || cmd.ESSKw != 80 {
		t.Fatalf("the data back: %+v", cmd)
	}
}

func TestModeStopAndGridBack(t *testing.T) {
	cfg := zeCfg(t).Control.Write
	c := NewController(cfg)
	c.Start(testTS)
	c.ESSStarted(testTS)
	step := func(at time.Time, mode SupplyMode, vals map[string]float64) (WriteCommand, []Event) {
		tk := tickAt(at, vals)
		st := SupplyState{Mode: mode, Switch: SwitchPQ}
		return c.Step(ControlInputs{Now: at, Tick: tk, Decision: Decision{PBessVirtualKw: 80}, ExportCapKw: 850, ImportLimitKw: 1700,
			Supply: &st, Avail: availabilityFor(st)})
	}
	cmd, evs := step(testTS.Add(time.Minute), SupplyGenerator, essStopped())
	if cmd.State != WriteModeStop || cmd.ESSKw != 0 || len(evs) != 1 || evs[0].Code != EvWriteModeStop || !c.StopAuto() {
		t.Fatalf("generator: %+v %v", cmd, evs)
	}
	if c.ESSStartedInSession() {
		t.Fatal("the confirmed start survived the mode stop: «УЗЕ знову зупинилась» would fire")
	}
	cmd, _ = step(testTS.Add(2*time.Minute), SupplyGrid, essStopped())
	if cmd.State != WriteAwaitStart || cmd.ESSKw != 0 || c.StopAuto() {
		t.Fatalf("grid back: %+v", cmd)
	}
	c.ESSStarted(testTS.Add(3 * time.Minute))
	if c.State() != WriteHold {
		t.Fatalf("start after the grid came back: %s", c.State())
	}
}

// readyToEnable meets the conditions that do not depend on the power
// mode: the PIN, both loggers polled, the manifest's export ceiling.
func readyToEnable(t *testing.T, s *Service, at time.Time) {
	t.Helper()
	if err := SetWritePin(s.cfg.Control.Write.PinPath, "246813", at); err != nil {
		t.Fatal(err)
	}
	s.manifest.Store(zeManifest(at, 850))
	for _, d := range s.cfg.SmartLogger.Devices {
		s.devPollOK.Store(d.Host, at.Unix())
	}
}

func enableAt(s *Service, at time.Time) writeReply {
	return s.onWriteRequest(context.Background(), at, writeRequest{action: "enable", by: "t", confirm: "ze", pinOK: true})
}

// §4.3 (29.11): the test may begin during an outage. The energetic took
// the switch out of VSG, the Encombi island stopped, the bus is dead:
// writing goes on with only «Пуск острова» open — no PQ, no stop, no
// alarm of a lost grid, and the grid's own conditions are not asked.
func TestEnableOnADeadBus(t *testing.T) {
	s := offgridService(t)
	s.cfg.Offgrid.IslandActionsEnabled = true
	ctx := context.Background()
	stopped := merge(essStopped(), map[string]float64{"soc_percent": 60})
	var at time.Time
	for i := 0; i < 8; i++ {
		at = sec(i)
		s.publishSupply(supplyTick(s, at, bitsIsland, 0, stopped))
	}
	readyToEnable(t, s, at)
	r := enableAt(s, at)
	if !r.OK {
		t.Fatalf("enable on a dead bus: %+v", r)
	}
	for _, p := range r.Preconditions {
		switch p.ID {
		case "voltage", "import_now", "pv_rated", "pcc_sign":
			t.Errorf("a grid condition asked off the grid: %+v", p)
		}
	}
	if s.ctl.State() != WriteModeStop || !strings.Contains(s.ctl.Reason(), "«Пуск острова»") {
		t.Fatalf("after enabling: %s, %q", s.ctl.State(), s.ctl.Reason())
	}
	// Half a minute later the generator meter falls silent (ze 27–28.11):
	// still a dead bus, and the island's button opens.
	silent := func(at time.Time) {
		r := encombiReading{At: at, DIBits: bitsIsland}
		s.lastEncombi.Store(&r)
		tk := tickAt(at, stopped)
		s.observeSupply(ctx, at, &tk)
		s.lastTick.Store(&tk)
		s.stepWrite(ctx, at, tk, nil)
	}
	for i := 8; i < 40; i++ {
		at = sec(i)
		if i < 30 {
			s.stepWrite(ctx, at, supplyTick(s, at, bitsIsland, 0, stopped), nil)
		} else {
			silent(at)
		}
		if j := drainJobs(s); len(j) != 0 {
			t.Fatalf("one-shots at %d s after enabling: %+v", i, j)
		}
	}
	if s.supplyNow.Mode != SupplyBlackout {
		t.Fatalf("mode with the meter silent: %s", s.supplyNow.Mode)
	}
	if _, ok := eventCodes(t, s)[EvWriteModeStop]; ok {
		t.Fatal("a lost-grid alarm on enabling without the grid")
	}
	if g := s.islandStartGate(at, *s.lastTick.Load()); !g.OK {
		t.Fatalf("«Пуск острова» closed: %q", g.Reason)
	}
}

// In an island another system holds (Encombi at ze) writing does not go
// on: first the switch comes out of VSG and the island stops.
func TestEnableRefusedInAnIslandOfAnotherSystem(t *testing.T) {
	s := offgridService(t)
	held := map[string]float64{"pcs_shutdown": 0, "pcs_in_operation": 8, "pcs_working_mode": 1, "soc_percent": 76}
	var at time.Time
	for i := 0; i < 4; i++ {
		at = sec(i)
		s.publishSupply(supplyTick(s, at, 0x02CC, 230, held))
	}
	readyToEnable(t, s, at)
	r := enableAt(s, at)
	if r.OK || s.gate.Enabled() || !failed(r, "supply") {
		t.Fatalf("enabled in an Encombi island: %+v", r)
	}
	for _, p := range r.Preconditions {
		if p.ID == "supply" && !strings.Contains(p.Actual, "острів тримає інша система") {
			t.Fatalf("supply: %+v", p)
		}
	}
}

// From the generator: only «Пуск УЗЕ з генератором» after enabling.
func TestEnableFromTheGenerator(t *testing.T) {
	s := offgridService(t)
	s.cfg.Offgrid.GeneratorEnabled = true
	stopped := merge(essStopped(), map[string]float64{"soc_percent": 60})
	var at time.Time
	for i := 0; i < 4; i++ {
		at = sec(i)
		s.publishSupply(supplyTick(s, at, bitsGenPQ, 231, stopped))
	}
	readyToEnable(t, s, at)
	if r := enableAt(s, at); !r.OK {
		t.Fatalf("enable from the generator: %+v", r)
	}
	if s.ctl.State() != WriteModeStop || !strings.Contains(s.ctl.Reason(), "«Пуск УЗЕ з генератором»") {
		t.Fatalf("after enabling: %s, %q", s.ctl.State(), s.ctl.Reason())
	}
	if g := s.genStartGate(*s.lastTick.Load()); !g.OK {
		t.Fatalf("«Пуск УЗЕ з генератором» closed: %q", g.Reason)
	}
}

// runOnGrid enables writing on the grid and brings a started battery to
// «робота»; it returns the time of the last tick.
func runOnGrid(t *testing.T, s *Service) time.Time {
	t.Helper()
	ctx := context.Background()
	enableForTest(t, s)
	d := &Decision{PBessVirtualKw: 300, ReasonCode: "test"}
	at := testTS
	for i := 0; i < 3; i++ {
		at = testTS.Add(time.Duration(i) * time.Second)
		s.stepWrite(ctx, at, supplyTick(s, at, bitsGridPQ, 228, essStopped()), d)
	}
	drainJobs(s)
	s.onCommandResult(ctx, cmdResult{id: CmdPCSPQ, at: at})
	press(t, s, at, CmdESSStart)
	at = at.Add(10 * time.Second)
	s.stepWrite(ctx, at, supplyTick(s, at, bitsGridPQ, 228, essRunning()), d)
	at = at.Add(s.cfg.Control.Write.InitialHold + time.Second)
	s.stepWrite(ctx, at, supplyTick(s, at, bitsGridPQ, 228, essRunning()), d)
	if c := s.writeCmd.Load(); c == nil || c.State != WriteRun {
		t.Fatalf("run on the grid: %+v", c)
	}
	return at
}

// steps feeds n seconds of one power picture after from.
func steps(s *Service, from time.Time, n int, bits uint16, busV float64, values map[string]float64) time.Time {
	at := from
	for i := 1; i <= n; i++ {
		at = from.Add(time.Duration(i) * time.Second)
		s.stepWrite(context.Background(), at, supplyTick(s, at, bits, busV, values), &Decision{PBessVirtualKw: 300, ReasonCode: "test"})
	}
	return at
}

// §4.5 (ems-spec 2fddf35): a stop latched before the grid went no longer
// keeps the mode's buttons shut. Whatever latched it — the operator, the
// logger seeing the PCS trip before Encombi sees the grid go, a logger
// alarm — the grid's loss brings mode_stop with writing on; a check's
// reason stays by the buttons; the grid's return gives «await_start».
func TestStopBeforeTheGridWent(t *testing.T) {
	dead := merge(essStopped(), map[string]float64{"soc_percent": 60})
	for _, tc := range []struct {
		name, warn string
		gen        bool
		stop       func(t *testing.T, s *Service, at time.Time) time.Time
	}{
		{name: "the operator's «Зупинка УЗЕ», then VSG", stop: func(t *testing.T, s *Service, at time.Time) time.Time {
			press(t, s, at, CmdESSStop)
			return steps(s, at, 2, bitsGridPQ, 228, dead)
		}},
		{name: "the operator's stop, then the generator", gen: true, stop: func(t *testing.T, s *Service, at time.Time) time.Time {
			press(t, s, at, CmdESSStop)
			return steps(s, at, 2, bitsGridPQ, 228, dead)
		}},
		{name: "the logger sees the trip 3 s before Encombi", warn: "40540", stop: func(t *testing.T, s *Service, at time.Time) time.Time {
			return steps(s, at, 3, bitsGridPQ, 228, dead)
		}},
		{name: "a logger alarm, then the grid goes", warn: "аварія SmartLogger", stop: func(t *testing.T, s *Service, at time.Time) time.Time {
			return steps(s, at, 2, bitsGridPQ, 228, merge(essRunning(), map[string]float64{"soc_percent": 60, "sl_alarm_1": 4}))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := offgridService(t)
			s.cfg.Offgrid.IslandActionsEnabled, s.cfg.Offgrid.GeneratorEnabled = true, true
			at := tc.stop(t, s, runOnGrid(t, s))
			if s.ctl.State() != WriteStopped {
				t.Fatalf("before the grid went: %s", s.ctl.State())
			}
			drainJobs(s)
			if tc.gen {
				at = steps(s, at, 6, bitsGenPQ, 231, dead)
				if g := s.genStartGate(*s.lastTick.Load()); !g.OK {
					t.Fatalf("«Пуск УЗЕ з генератором» closed: %q", g.Reason)
				}
			} else {
				at = steps(s, at, 8, bitsBlackoutVS, 0, dead)
				if g := s.islandStartGate(at, *s.lastTick.Load()); !g.OK {
					t.Fatalf("«Пуск острова» closed: %q", g.Reason)
				}
			}
			if s.ctl.State() != WriteModeStop || !s.gate.Enabled() {
				t.Fatalf("after the grid went: %s, gate %v", s.ctl.State(), s.gate.Enabled())
			}
			st := s.publishSupply(*s.lastTick.Load())
			if tc.warn == "" && st.StopWarning != "" || tc.warn != "" && !strings.Contains(st.StopWarning, " УЗЕ зупинена захистом: ") || tc.warn != "" && !strings.HasSuffix(st.StopWarning, ". Запис увімкнено; пуск — кнопкою") ||
				!strings.Contains(st.StopWarning, tc.warn) {
				t.Fatalf("stop warning %q, want %q", st.StopWarning, tc.warn)
			}
			at = steps(s, at, 4, bitsGridPQ, 228, dead)
			if s.ctl.State() != WriteAwaitStart || !s.gate.Enabled() || s.ctl.PriorStop() != "" {
				t.Fatalf("the grid back: %s, gate %v, prior %q", s.ctl.State(), s.gate.Enabled(), s.ctl.PriorStop())
			}
		})
	}
}

// §4.5 п. 4: a closed start says what to do about the write state.
func TestOffgridStartWaitSaysWhatToDo(t *testing.T) {
	s := offgridService(t)
	s.cfg.Offgrid.IslandActionsEnabled = true
	dead := merge(essStopped(), map[string]float64{"soc_percent": 60})
	var at time.Time
	var tk Tick
	for i := 0; i < 8; i++ {
		at = sec(i)
		tk = supplyTick(s, at, bitsBlackoutVS, 0, dead)
	}
	if g := s.islandStartGate(at, tk); g.OK || g.Reason != "спершу ввімкніть запис" {
		t.Fatalf("writing off: %+v", g)
	}
	enableForTest(t, s)
	s.ctl.BeginStopping(at, "тест")
	if g := s.islandStartGate(at, tk); g.OK || g.Reason != "запис вимикається, зачекайте" {
		t.Fatalf("turning off: %+v", g)
	}
}

// §4.3, §6 пп. 5–6 (ems-spec af2084f, b2cafa1): «Пуск СЕС» on the
// generator opens only with the battery working with it on fresh data;
// turning writing off there writes the ceiling 0 and stops the sun
// before the flag drops, though the test never started it.
func TestPVOnTheGenerator(t *testing.T) {
	s := offgridService(t)
	s.cfg.Offgrid.GeneratorEnabled = true
	ctx := context.Background()
	stopped := merge(essStopped(), map[string]float64{"soc_percent": 60})
	running := merge(essRunning(), map[string]float64{"soc_percent": 60})
	var at time.Time
	for i := 0; i < 4; i++ {
		at = sec(i)
		s.publishSupply(supplyTick(s, at, bitsGenPQ, 231, stopped))
	}
	readyToEnable(t, s, at)
	if r := enableAt(s, at); !r.OK {
		t.Fatalf("enable from the generator: %+v", r)
	}
	sunDown(s)
	pvGate := func() Avail { return s.availabilityNow(at, *s.lastTick.Load()).Buttons[CmdPVStart] }
	// §6 п. 5 (ems-spec 68bc5d8): the sun runs with the generator
	// whatever the battery does.
	if g := pvGate(); !g.OK {
		t.Fatalf("before the battery: %+v", g)
	}
	s.ctl.GenStarted(at)
	at = sec(5)
	s.publishSupply(supplyTick(s, at, bitsGenPQ, 231, running))
	sunDown(s)
	if g := pvGate(); !g.OK {
		t.Fatalf("with the battery working with the generator: %q", g.Reason)
	}
	s.supplyNow.Fresh = false
	if g := pvGate(); g.OK || !strings.Contains(g.Reason, "немає свіжих даних Encombi") {
		t.Fatalf("stale data: %+v", g)
	}

	now := sec(20)
	if r := s.onWriteRequest(ctx, now, writeRequest{action: "disable", by: "t"}); !r.OK {
		t.Fatal(r.Error)
	}
	if g := pvGate(); g.OK || g.Reason != "запис вимикається, зачекайте" {
		t.Fatalf("turning writing off: %+v", g)
	}
	at = now.Add(time.Second)
	s.stepWrite(ctx, at, supplyTick(s, at, bitsGenPQ, 231, running), nil)
	if c := s.writeCmd.Load(); c == nil || c.PVLimitKw != 0 || !c.PVKnown {
		t.Fatalf("turning off on the generator: %+v", c)
	}
	safeFeedback(s, now.Add(2*time.Second))
	at = now.Add(3 * time.Second)
	s.stepWrite(ctx, at, supplyTick(s, at, bitsGenPQ, 231, running), nil)
	if j, ok := job(s, RoleESS); !ok || j.addr != 40198 {
		t.Fatalf("battery stop = %+v queued=%v", j, ok)
	}
	s.onCommandResult(ctx, cmdResult{id: CmdESSStop, at: now.Add(4 * time.Second)})
	dark := merge(stopped, map[string]float64{"active_pv_power_kw": 0})
	at = now.Add(5 * time.Second)
	s.stepWrite(ctx, at, supplyTick(s, at, bitsGenPQ, 231, dark), nil)
	if j, ok := job(s, RolePV); !ok || j.addr != 40196 || !s.gate.Enabled() {
		t.Fatalf("the sun's stop before the flag drops: %+v queued=%v flag %v", j, ok, s.gate.Enabled())
	}
	s.onCommandResult(ctx, cmdResult{id: CmdPVStop, at: now.Add(6 * time.Second)})
	at = now.Add(7 * time.Second)
	s.stepWrite(ctx, at, supplyTick(s, at, bitsGenPQ, 231, dark), nil)
	if s.gate.Enabled() {
		t.Fatalf("flag still on: %s", s.ctl.State())
	}
}

// eventsOf are the journal's events with code, in order.
func eventsOf(t *testing.T, s *Service, code string) []string {
	t.Helper()
	evs, err := s.bb.PendingEvents(context.Background(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, d := range evs.Docs {
		var ev struct{ Code, Message string }
		if err := json.Unmarshal(d, &ev); err != nil {
			t.Fatal(err)
		}
		if ev.Code == code {
			out = append(out, ev.Message)
		}
	}
	return out
}

// §4.6 пп. 2–3 (ems-spec 4c99878): a refused action is journaled with
// its reason, at most every 10 s; a person's action and a change of the
// switch are journaled every time.
func TestJournalRefusalsAndRepeats(t *testing.T) {
	s := offgridService(t)
	held := map[string]float64{"pcs_shutdown": 0, "pcs_in_operation": 8, "pcs_working_mode": 1, "soc_percent": 76}
	var at time.Time
	for i := 0; i < 4; i++ {
		at = sec(i)
		s.publishSupply(supplyTick(s, at, 0x02CC, 230, held))
	}
	readyToEnable(t, s, at)
	if r := enableAt(s, at); r.OK {
		t.Fatal("enabled in an Encombi island")
	}
	if evs := eventsOf(t, s, EvWriteEnableRefused); len(evs) != 1 || !strings.Contains(evs[0], "острів тримає інша система") {
		t.Fatalf("refused enable: %q", evs)
	}

	for _, d := range []time.Duration{0, 5 * time.Second, 11 * time.Second} {
		s.onCommandRequest(context.Background(), at.Add(d), cmdRequest{id: ActIslandStart, by: "t"})
	}
	if evs := eventsOf(t, s, EvCommandRefused); len(evs) != 2 || !strings.Contains(evs[0], "«Пуск острова» відхилено (t): ") {
		t.Fatalf("refused button twice in 10 s, then again: %q", evs)
	}

	// From the island's VSG: PQ → VSG → PQ → VSG.
	for i, bits := range []uint16{bitsGridPQ, bitsGridVSG, bitsGridPQ, bitsGridVSG} {
		at = at.Add(10 * time.Second)
		supplyTick(s, at.Add(time.Duration(i)), bits, 228, essStopped())
	}
	if evs := eventsOf(t, s, EvCabinetSwitch); len(evs) != 4 {
		t.Fatalf("four switch changes in a minute: %q", evs)
	}
}

// §4.6 п. 3: the same button twice within a minute — two writes, two
// events.
func TestJournalTheSameButtonTwice(t *testing.T) {
	s := writeService(t, zeCfg(t))
	enableForTest(t, s)
	dark := map[string]float64{"active_pv_power_kw": 0}
	press(t, s, testTS, CmdPVStop)
	s.stepWrite(context.Background(), testTS.Add(5*time.Second), tickAt(testTS.Add(5*time.Second), dark), nil)
	press(t, s, testTS.Add(30*time.Second), CmdPVStop)
	if evs := eventsOf(t, s, EvCmdSent); len(evs) != 2 || !strings.Contains(evs[1], "40196") {
		t.Fatalf("«Зупинка СЕС» twice: %q", evs)
	}
}

func TestEnableNeedsGridAndPQ(t *testing.T) {
	s := offgridService(t)
	for i := 0; i < 3; i++ {
		at := testTS.Add(time.Duration(i) * time.Second)
		s.publishSupply(supplyTick(s, at, bitsGridVSG, 228, essStopped()))
	}
	pre := func() WritePrecondition {
		for _, p := range s.writePreconditions(testTS.Add(3 * time.Second)) {
			if p.ID == "supply" {
				return p
			}
		}
		t.Fatal("no supply precondition")
		return WritePrecondition{}
	}
	if p := pre(); p.OK || !strings.Contains(p.Actual, "VSG") {
		t.Fatalf("VSG: %+v", p)
	}
	for i := 3; i < 6; i++ {
		at := testTS.Add(time.Duration(i) * time.Second)
		s.publishSupply(supplyTick(s, at, bitsGridPQ, 228, essStopped()))
	}
	if p := pre(); !p.OK {
		t.Fatalf("grid/PQ: %+v", p)
	}
}

// §6 rule 9 through the service (ze 01.12 13:40: the logger held 55 kW
// from before): after «Пуск СЕС» on the generator the ceiling is 0 until
// the PV logger has taken 0, then it rises by the ramp. The service
// hands the controller what the logger took.
func TestPVStartOnTheGeneratorWritesZeroFirst(t *testing.T) {
	s := offgridService(t)
	s.cfg.Offgrid.GeneratorEnabled = true
	ctx := context.Background()
	vals := merge(essStopped(), map[string]float64{"soc_percent": 60, "active_pv_power_kw": 0, "pv_rated_kw": 600})
	// supplyTick with the generator meter at 300 kW.
	tick := func(at time.Time) Tick {
		s.lastEncombi.Store(&encombiReading{At: at, DIBits: bitsGenPQ, Alive: true, BusV: [3]float64{231, 231, 231}, GenPowerKw: 300})
		tk := tickAt(at, vals)
		s.observeSupply(ctx, at, &tk)
		s.lastTick.Store(&tk)
		s.norm.Observe(reading{role: RoleESS, at: at, values: vals})
		return tk
	}
	var at time.Time
	for i := 0; i < 4; i++ {
		at = sec(i)
		s.publishSupply(tick(at))
	}
	readyToEnable(t, s, at)
	if r := enableAt(s, at); !r.OK {
		t.Fatalf("enable from the generator: %+v", r)
	}
	at = sec(4)
	s.stepWrite(ctx, at, tick(at), nil)
	press(t, s, at, CmdPVStart)
	for i := 5; i < 8; i++ {
		at = sec(i)
		s.stepWrite(ctx, at, tick(at), nil)
		if c := s.writeCmd.Load(); c == nil || c.PVLimitKw != 0 {
			t.Fatalf("second %d, 0 not taken yet: %+v", i, c)
		}
	}
	s.storeFeedback(WriteFeedback{Register: regPVLimit.Name, Host: s.cfg.SmartLogger.Devices[0].Host, At: at, Kw: 0, OK: true})
	at = sec(8)
	s.stepWrite(ctx, at, tick(at), nil)
	if c := s.writeCmd.Load(); c == nil || c.PVLimitKw != 5 {
		t.Fatalf("after the logger took 0: %+v", c)
	}
}
