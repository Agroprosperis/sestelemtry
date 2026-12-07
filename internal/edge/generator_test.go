package edge

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// genController is a controller already running with the generator.
func genController(t *testing.T) *Controller {
	t.Helper()
	cfg := zeCfg(t)
	c := NewController(cfg.Control.Write).WithOffgrid(cfg.Offgrid)
	c.Start(testTS)
	c.modeStop(testTS, SupplyBlackout)
	c.GenStarted(testTS)
	c.firstConfirmed = true
	if c.State() != WriteGenRun {
		t.Fatalf("state %s", c.State())
	}
	return c
}

type genIn struct {
	at       time.Time
	p        float64 // generator meter
	ess      float64 // battery fact, + discharge
	soc      float64
	pv       float64
	fresh    bool
	age      time.Duration
	mode     SupplyMode
	settling bool
	stopped  bool // the battery reads stopped (40540)
	dec      Decision
	// pvTaken: the PV logger took this ceiling at `at` (rule 9).
	pvTaken   *float64
	chargeMax *float64 // 40490
}

func genStep(c *Controller, g genIn) (WriteCommand, []Event) {
	if g.mode == "" {
		g.mode = SupplyGenerator
	}
	pcs := essRunning()
	if g.stopped {
		pcs = essStopped()
	}
	tk := tickAt(g.at, merge(map[string]float64{
		"active_ess_power_kw": g.ess, "soc_percent": g.soc, "active_pv_power_kw": g.pv,
	}, pcs))
	// With the generator the PCC meter drops out of the logger.
	delete(tk.Values, "grid_connected_active_power_kw")
	tk.GridPowerKw = nil
	for _, k := range meterPhaseKeys {
		tk.Values[k] = 0
	}
	st := SupplyState{Mode: g.mode, Switch: SwitchPQ, Fresh: g.fresh, DataAge: g.age, Settling: g.settling}
	if g.fresh {
		p := g.p
		st.GenPowerKw = &p
	}
	if g.chargeMax != nil {
		tk.ESSChargeMaxKw = g.chargeMax
	}
	in := ControlInputs{Now: g.at, Tick: tk, Decision: g.dec, Supply: &st, Avail: availabilityFor(st)}
	if g.pvTaken != nil {
		in.PVWrittenKw, in.PVWrittenAt = g.pvTaken, g.at
	}
	return c.Step(in)
}

func sec(s int) time.Time { return testTS.Add(time.Duration(s) * time.Second) }

// §6 п. 5 (ems-spec 68bc5d8): without fresh data the sun stops at once
// with the discharge; a battery that stopped by itself latches a stop,
// and the PV ceiling goes on guarding the generator.
func TestGeneratorPVCeilingZero(t *testing.T) {
	c := genController(t)
	cmd, _ := genStep(c, genIn{at: sec(1), p: 300, soc: 50, pv: 100, fresh: true})
	if cmd.PVLimitKw == 0 {
		t.Fatalf("the sun with the battery on fresh data: %+v", cmd)
	}
	cmd, _ = genStep(c, genIn{at: sec(2), soc: 50, pv: 100, age: 6 * time.Second})
	if cmd.PVLimitKw != 0 || !cmd.PVKnown || !strings.Contains(strings.Join(cmd.Clamps, ";"), "стеля СЕС 0") {
		t.Fatalf("stale data: %+v", cmd)
	}
	cmd, _ = genStep(c, genIn{at: sec(3), p: 300, soc: 50, pv: 100, fresh: true, stopped: true})
	if cmd.State != WriteStopped || cmd.PVLimitKw == 0 || cmd.ESSKw != 0 || !strings.Contains(strings.Join(cmd.Clamps, ";"), "генератор тримає стеля СЕС") {
		t.Fatalf("the battery stopped by itself: %+v", cmd)
	}
}

// §6 п. 5: on the generator without the battery working with it — not
// started yet, a latched stop — the PV ceiling alone keeps the generator
// at its minimum: up a step a second over the band, down at once below
// the minimum; data gone stale puts it to 0; the grid back lifts it.
func TestGeneratorBusWithoutTheBattery(t *testing.T) {
	cfg := zeCfg(t)
	c := NewController(cfg.Control.Write).WithOffgrid(cfg.Offgrid)
	c.Start(testTS)
	c.StartOffgrid(testTS, SupplyGenerator)
	cmd, _ := genStep(c, genIn{at: sec(1), p: 250, soc: 50, pv: 100, fresh: true, stopped: true})
	if c.State() != WriteModeStop || cmd.PVLimitKw != 5 || !cmd.PVKnown {
		t.Fatalf("not started yet: %s %+v", c.State(), cmd)
	}
	c.gen.pvCeil = 300
	cmd, evs := genStep(c, genIn{at: sec(2), p: 150, soc: 50, pv: 100, fresh: true, stopped: true})
	if cmd.PVLimitKw != 30 || len(evs) != 0 {
		t.Fatalf("below the minimum: the ceiling = 100 + (150 − 220): %+v %+v", cmd, evs)
	}
	cmd, _ = genStep(c, genIn{at: sec(3), soc: 50, pv: 100, mode: SupplyUnknown, stopped: true})
	if cmd.PVLimitKw != 0 {
		t.Fatalf("data gone stale since: %+v", cmd)
	}
	ev, ok := c.Stop(sec(4), "тест", true)
	if !ok || !strings.Contains(ev.Message, "генератор тримає стеля СЕС") {
		t.Fatalf("latched stop: %+v", ev)
	}
	if cmd, _ = genStep(c, genIn{at: sec(5), p: 250, soc: 50, pv: 100, fresh: true, stopped: true}); cmd.PVLimitKw != 5 {
		t.Fatalf("stopped on the generator: %+v", cmd)
	}
	for i := 6; i < 9; i++ {
		_, _ = genStep(c, genIn{at: sec(i), p: -10, soc: 50, pv: 100, fresh: true, stopped: true})
	}
	if _, evs = genStep(c, genIn{at: sec(9), p: -10, soc: 50, pv: 100, fresh: true, stopped: true}); len(evs) == 0 || evs[0].Code != EvGenReversePower {
		t.Fatalf("reverse power without the battery: %+v", evs)
	}
	// Rule 9: after «Пуск СЕС» 0 until the logger takes it, then the ramp.
	c.GenPVStart(sec(9))
	if cmd, _ = genStep(c, genIn{at: sec(10), p: 300, soc: 50, pv: 0, fresh: true, stopped: true}); cmd.PVLimitKw != 0 {
		t.Fatalf("«Пуск СЕС», not taken yet: %+v", cmd)
	}
	zero := 0.0
	if cmd, _ = genStep(c, genIn{at: sec(11), p: 300, soc: 50, pv: 0, fresh: true, stopped: true, pvTaken: &zero}); cmd.PVLimitKw != 5 {
		t.Fatalf("«Пуск СЕС»: the ceiling from 0 by the ramp: %+v", cmd)
	}
	if cmd, _ = genStep(c, genIn{at: sec(12), soc: 50, pv: 100, fresh: true, mode: SupplyGrid, stopped: true}); cmd.PVLimitKw == 0 {
		t.Fatalf("the grid back: %+v", cmd)
	}
}

// ze 01.12.2026 13:10:43: the battery took 218 kW of the 230 asked and
// the fact check stopped it. With the generator a charge short of the
// command is no stop; a discharge instead of it still is.
func TestGeneratorChargeShortOfTheCommand(t *testing.T) {
	c := genController(t)
	for i := 1; i <= 120; i++ {
		cmd, _ := genStep(c, genIn{at: sec(i), p: 250, ess: -218.1, soc: 89, fresh: true})
		if cmd.State != WriteGenRun {
			t.Fatalf("second %d: %s %s", i, cmd.State, cmd.Reason)
		}
	}
	for i := 121; i <= 240; i++ {
		if cmd, _ := genStep(c, genIn{at: sec(i), p: 250, ess: 50, soc: 89, fresh: true}); cmd.State != WriteGenRun {
			// block_ui §7.3, §14.10 п.85: the block's words, whole kW, «−».
			if !strings.HasPrefix(cmd.Reason, "не виконувала команду (факт 50 кВт, команда −") || strings.Contains(cmd.Reason, ".") {
				t.Fatalf("stopped for %q", cmd.Reason)
			}
			return
		}
	}
	t.Fatal("a discharge instead of the charge did not stop the battery")
}

func TestGeneratorLiftsToTheTarget(t *testing.T) {
	c := genController(t)
	// 150 kW: below the minimum; charge so the generator rises to 480,
	// 50 kW more per second.
	cmd, _ := genStep(c, genIn{at: sec(1), p: 150, soc: 50, fresh: true})
	if cmd.ESSKw != -50 {
		t.Fatalf("first second: %+v", cmd)
	}
	cmd, _ = genStep(c, genIn{at: sec(2), p: 200, ess: -50, soc: 50, fresh: true})
	if cmd.ESSKw != -100 {
		t.Fatalf("second second: %+v", cmd)
	}
	// The battery charges 300, the generator reads 470: inside the band.
	c.gen.last = -300
	cmd, _ = genStep(c, genIn{at: sec(3), p: 470, ess: -300, soc: 50, fresh: true})
	if cmd.ESSKw != -300 {
		t.Fatalf("deadband: %+v", cmd)
	}
	// The load fell: 600 kW of generator with 300 of charge → charge 180.
	cmd, _ = genStep(c, genIn{at: sec(4), p: 600, ess: -300, soc: 50, fresh: true})
	if cmd.ESSKw != -180 {
		t.Fatalf("less charge: %+v", cmd)
	}
	// §6 п. 7: the sun's ceiling starts at the 0 of rule 5 and rises 5 kW
	// a second while the generator is over its band (470 and 600 here).
	if cmd.State != WriteGenRun || cmd.PVLimitKw != 10 {
		t.Fatalf("state/PV: %+v", cmd)
	}
}

func TestGeneratorDischargesOnlyOverTheRating(t *testing.T) {
	c := genController(t)
	cmd, _ := genStep(c, genIn{at: sec(1), p: 800, soc: 50, fresh: true})
	if cmd.ESSKw != 50 {
		t.Fatalf("over the rating: %+v", cmd)
	}
	cmd, _ = genStep(c, genIn{at: sec(2), p: 760, ess: 50, soc: 50, fresh: true})
	if cmd.ESSKw != 76 {
		t.Fatalf("over the rating, second: %+v", cmd)
	}
	cmd, _ = genStep(c, genIn{at: sec(3), p: 900, ess: 76, soc: 19, fresh: true})
	if cmd.ESSKw != 0 || !strings.Contains(strings.Join(cmd.Clamps, ";"), "розряд заборонено") {
		t.Fatalf("at the SOC floor: %+v", cmd)
	}
}

func TestGeneratorFullBatteryLowersThePV(t *testing.T) {
	c := genController(t)
	c.gen.pvCeil = 600 // risen to the rating already
	cmd, evs := genStep(c, genIn{at: sec(1), p: 150, soc: 90, pv: 100, fresh: true})
	if cmd.ESSKw != 0 || cmd.PVLimitKw != 30 || len(evs) != 0 {
		t.Fatalf("full, sun up: %+v %v", cmd, evs)
	}
	_, evs = genStep(c, genIn{at: sec(2), p: 150, soc: 90, pv: 0, fresh: true})
	if len(evs) != 1 || evs[0].Code != EvGenBelowMin {
		t.Fatalf("full, no sun: %v", evs)
	}
}

// §6 п. 7: the ceiling rises 5 kW a second while the generator is over
// its band, holds in the band, and stops at the PV rating.
func TestGeneratorPVCeilingRises(t *testing.T) {
	c := genController(t)
	for s, want := range []float64{5, 10, 15} {
		if cmd, _ := genStep(c, genIn{at: sec(s + 1), p: 300, soc: 50, fresh: true}); cmd.PVLimitKw != want {
			t.Fatalf("second %d: ceiling %v, want %v", s+1, cmd.PVLimitKw, want)
		}
	}
	if cmd, _ := genStep(c, genIn{at: sec(4), p: 230, soc: 50, fresh: true}); cmd.PVLimitKw != 15 {
		t.Fatalf("inside the band 220–240: %+v", cmd)
	}
	c.gen.pvCeil = 597
	for s, want := range []float64{600, 600} {
		if cmd, _ := genStep(c, genIn{at: sec(s + 5), p: 300, soc: 50, fresh: true}); cmd.PVLimitKw != want {
			t.Fatalf("at the rating: %v, want %v", cmd.PVLimitKw, want)
		}
	}
}

// §6 п. 7, the spec's model: with a full battery or a pause and the sun
// following its ceiling at once, the generator no longer swings round
// its minimum (30 ↔ 220, −50 ↔ 220, 170 ↔ 220 on b705ddd) but rests in
// the band 220–240 kW, and never goes to reverse power.
func TestGeneratorPVCeilingModel(t *testing.T) {
	for _, tc := range []struct {
		name      string
		load, sun float64
		dec       Decision
	}{
		{"full battery, load 280, sun 250", 280, 250, Decision{}},
		{"full battery, load 250, sun 300", 250, 300, Decision{}},
		{"pause, load 250, sun 80", 250, 80, Decision{ManualType: ManualHold}},
	} {
		c := genController(t)
		c.gen.pvCeil = 600
		ceiling, soc := 600.0, 90.0
		if tc.dec.ManualType != "" {
			soc = 50
		}
		for s := 1; s <= 120; s++ {
			pv := math.Min(tc.sun, ceiling)
			p := tc.load - pv
			cmd, _ := genStep(c, genIn{at: sec(s), p: p, soc: soc, pv: pv, fresh: true, dec: tc.dec})
			// Second 1 is where the regulator starts from, the ceiling
			// still at the rating.
			if s > 1 && p <= 0 {
				t.Fatalf("%s: reverse power at %d s: %.0f kW", tc.name, s, p)
			}
			if s > 2 && (p < 220-0.5 || p > 240+5+0.5) {
				t.Fatalf("%s: the generator at %.0f kW at %d s, want 220–245", tc.name, p, s)
			}
			ceiling = cmd.PVLimitKw
		}
	}
}

// §6 п. 7: once the pause is lifted the ceiling comes back up a step a
// second, not at once.
func TestGeneratorPVCeilingAfterThePause(t *testing.T) {
	c := genController(t)
	c.gen.pvCeil = 600
	cmd, _ := genStep(c, genIn{at: sec(1), p: 100, soc: 50, pv: 200, fresh: true, dec: Decision{ManualType: ManualHold}})
	if cmd.PVLimitKw != 80 {
		t.Fatalf("pause: %+v", cmd)
	}
	prev := cmd.PVLimitKw
	for s := 2; s < 10; s++ {
		cmd, _ = genStep(c, genIn{at: sec(s), p: 300, soc: 50, pv: prev, fresh: true})
		if d := cmd.PVLimitKw - prev; d < 0 || d > 5 {
			t.Fatalf("second %d: the ceiling moved %+.0f kW", s, d)
		}
		prev = cmd.PVLimitKw
	}
	if prev != 120 {
		t.Fatalf("after 8 s up: %v, want 120", prev)
	}
}

func TestGeneratorReversePower(t *testing.T) {
	c := genController(t)
	c.gen.last = 40
	genStep(c, genIn{at: sec(1), p: -3, ess: 40, soc: 50, pv: 200, fresh: true})
	cmd, evs := genStep(c, genIn{at: sec(3), p: -5, ess: 40, soc: 50, pv: 200, fresh: true})
	if cmd.ESSKw > 0 || cmd.PVLimitKw >= 200 || len(evs) == 0 || evs[0].Code != EvGenReversePower {
		t.Fatalf("reverse power: %+v %v", cmd, evs)
	}
}

// §6: stale data — discharge 0 at once, the charge holds; after 30 s
// the charge too; back — the control goes on, nothing stops.
func TestGeneratorStaleData(t *testing.T) {
	c := genController(t)
	c.gen.last = -200
	cmd, evs := genStep(c, genIn{at: sec(1), soc: 50, fresh: false, age: 8 * time.Second, mode: SupplyUnknown})
	if cmd.ESSKw != -200 || cmd.State != WriteGenRun || len(evs) != 1 || evs[0].Code != EvGenDataStale {
		t.Fatalf("stale: %+v %v", cmd, evs)
	}
	c.gen.last = 60
	cmd, _ = genStep(c, genIn{at: sec(2), soc: 50, fresh: false, age: 9 * time.Second, mode: SupplyUnknown})
	if cmd.ESSKw != 0 {
		t.Fatalf("stale discharge: %+v", cmd)
	}
	c.gen.last = -200
	cmd, _ = genStep(c, genIn{at: sec(30), soc: 50, fresh: false, age: 31 * time.Second, mode: SupplyUnknown})
	if cmd.ESSKw != 0 || cmd.State != WriteGenRun {
		t.Fatalf("stale 31 s: %+v", cmd)
	}
	cmd, _ = genStep(c, genIn{at: sec(31), p: 300, soc: 50, fresh: true})
	if cmd.ESSKw != -50 || cmd.State != WriteGenRun {
		t.Fatalf("data back: %+v", cmd)
	}
}

func TestGeneratorManualPauseAndTarget(t *testing.T) {
	c := genController(t)
	cmd, _ := genStep(c, genIn{at: sec(1), p: 300, soc: 50, fresh: true, dec: Decision{ManualType: ManualHold}})
	if cmd.ESSKw != 0 {
		t.Fatalf("pause: %+v", cmd)
	}
	cmd, _ = genStep(c, genIn{at: sec(2), p: 300, soc: 60, fresh: true, dec: Decision{ManualType: ManualTarget, ManualTargetPct: 60}})
	if cmd.ESSKw != 0 {
		t.Fatalf("target reached: %+v", cmd)
	}
	cmd, _ = genStep(c, genIn{at: sec(3), p: 300, soc: 55, fresh: true, dec: Decision{ManualType: ManualTarget, ManualTargetPct: 60}})
	if cmd.ESSKw != -50 {
		t.Fatalf("target below: %+v", cmd)
	}
}

func TestGeneratorModeChanges(t *testing.T) {
	c := genController(t)
	cmd, _ := genStep(c, genIn{at: sec(1), p: 300, soc: 50, fresh: true, settling: true})
	if cmd.ESSKw != 0 || cmd.State != WriteGenRun {
		t.Fatalf("settling: %+v", cmd)
	}
	cmd, evs := genStep(c, genIn{at: sec(2), p: 300, soc: 50, fresh: true, mode: SupplyTransition})
	if cmd.ESSKw != 0 || cmd.State != WriteGenRun || len(evs) != 0 {
		t.Fatalf("transition: %+v %v", cmd, evs)
	}
	// No PCC meter and dead meter phases for a minute: no grid check
	// stops the battery that runs with the generator.
	for s := 3; s < 70; s++ {
		cmd, evs = genStep(c, genIn{at: sec(s), p: 480, soc: 50, fresh: true})
		if cmd.State != WriteGenRun {
			t.Fatalf("a grid check stopped the generator run at %d s: %+v %v", s, cmd, evs)
		}
	}
	cmd, evs = genStep(c, genIn{at: sec(70), p: 0, soc: 50, fresh: true, mode: SupplyBlackout})
	if cmd.State != WriteModeStop || cmd.ESSKw != 0 || len(evs) != 1 || !strings.Contains(evs[0].Message, "генератор") || !c.StopAuto() {
		t.Fatalf("generator off the bus: %+v %v", cmd, evs)
	}
}

func genService(t *testing.T) *Service {
	t.Helper()
	s := offgridService(t)
	s.cfg.Offgrid.GeneratorEnabled = true
	enableForTest(t, s)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		s.stepWrite(ctx, sec(i), supplyTick(s, sec(i), bitsGridPQ, 228, essStopped()), nil)
		if i == 0 {
			drainJobs(s)
			s.onCommandResult(ctx, cmdResult{id: CmdPCSPQ, at: sec(0)})
		}
	}
	if st, _ := s.commandStatus(CmdPCSPQ); st.State != CmdConfirmed {
		t.Fatalf("PQ at enabling: %+v", st)
	}
	for i := 3; i < 6; i++ {
		s.stepWrite(ctx, sec(i), supplyTick(s, sec(i), bitsBlackoutPQ, 0, essStopped()), nil)
	}
	for i := 6; i < 9; i++ {
		s.stepWrite(ctx, sec(i), supplyTick(s, sec(i), bitsGenPQ, 231, essStopped()), nil)
	}
	if s.ctl.State() != WriteModeStop || s.supplyNow.Mode != SupplyGenerator {
		t.Fatalf("setup: %s / %s", s.ctl.State(), s.supplyNow.Mode)
	}
	if j := drainJobs(s); len(j) != 0 {
		t.Fatalf("one-shots before any button: %+v", j)
	}
	return s
}

func TestStartWithGenerator(t *testing.T) {
	s := genService(t)
	ctx := context.Background()
	if r := s.onCommandRequest(ctx, sec(9), cmdRequest{id: CmdESSStart, by: "t"}); r.OK || !strings.Contains(r.Error, "з генератором") {
		t.Fatalf("plain start with the generator: %+v", r)
	}
	if r := s.onCommandRequest(ctx, sec(9), cmdRequest{id: CmdGenESSStart, by: "t"}); !r.OK {
		t.Fatalf("gen start: %+v", r)
	}
	if j := drainJobs(s); len(j) != 1 || j[0].addr != 40199 {
		t.Fatalf("gen start jobs %+v", j)
	}
	s.onCommandResult(ctx, cmdResult{id: CmdGenESSStart, at: sec(9)})
	gen := merge(essRunning(), map[string]float64{"active_ess_power_kw": 0})
	s.stepWrite(ctx, sec(20), supplyTick(s, sec(20), bitsGenPQ, 231, gen), nil)
	if s.ctl.State() != WriteGenRun {
		t.Fatalf("after the confirmed start: %s", s.ctl.State())
	}
	// Data gone 40 s, then back: the control holds and goes on; nothing
	// is started or stopped.
	for i := 21; i < 60; i++ {
		tk := tickAt(sec(i), gen)
		s.observeSupply(ctx, sec(i), &tk)
		s.stepWrite(ctx, sec(i), tk, nil)
	}
	if s.ctl.State() != WriteGenRun {
		t.Fatalf("stale data stopped the run: %s", s.ctl.State())
	}
	for i := 60; i < 64; i++ {
		s.stepWrite(ctx, sec(i), supplyTick(s, sec(i), bitsGenPQ, 231, gen), nil)
	}
	if j := drainJobs(s); len(j) != 0 || s.ctl.State() != WriteGenRun {
		t.Fatalf("after the data came back: %s, jobs %+v", s.ctl.State(), j)
	}
	// The generator's breaker opens: battery stop, the session goes on.
	for i := 64; i < 68; i++ {
		s.stepWrite(ctx, sec(i), supplyTick(s, sec(i), bitsBlackoutPQ, 0, gen), nil)
	}
	if j := drainJobs(s); len(j) != 1 || j[0].addr != 40198 || s.ctl.State() != WriteModeStop || !s.gate.Enabled() {
		t.Fatalf("generator off: %s, jobs %+v", s.ctl.State(), j)
	}
}

// The button's own sequence: PQ first, its confirmation, then the start.
func TestStartWithGeneratorSetsPQFirst(t *testing.T) {
	s := genService(t)
	ctx := context.Background()
	vsg := merge(essStopped(), map[string]float64{"pcs_working_mode": 1})
	s.stepWrite(ctx, sec(9), supplyTick(s, sec(9), bitsGenPQ, 231, vsg), nil)
	if r := s.onCommandRequest(ctx, sec(9), cmdRequest{id: CmdGenESSStart, by: "t"}); !r.OK {
		t.Fatalf("gen start: %+v", r)
	}
	if j := drainJobs(s); len(j) != 1 || j[0].addr != 44365 {
		t.Fatalf("PQ first: %+v", j)
	}
	s.onCommandResult(ctx, cmdResult{id: CmdPCSPQ, at: sec(9)})
	if r := s.onCommandRequest(ctx, sec(10), cmdRequest{id: CmdGenESSStart, by: "t"}); r.OK {
		t.Fatal("a second press while PQ is pending")
	}
	s.stepWrite(ctx, sec(11), supplyTick(s, sec(11), bitsGenPQ, 231, essStopped()), nil)
	if j := drainJobs(s); len(j) != 1 || j[0].addr != 40199 {
		t.Fatalf("start after PQ: %+v", j)
	}
}

// The off-grid buttons take the device PIN; a wrong one never reaches
// the core loop.
func TestOffgridButtonNeedsThePIN(t *testing.T) {
	s := genService(t)
	if err := SetWritePin(s.cfg.Control.Write.PinPath, "246813", testTS); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{`{"command":"gen_ess_start"}`, `{"command":"gen_ess_start","pin":"111111"}`} {
		rec := httptest.NewRecorder()
		s.uiCommand(rec, httptest.NewRequest(http.MethodPost, "/api/command", strings.NewReader(body)))
		if rec.Code != http.StatusConflict {
			t.Fatalf("%s: status %d %s", body, rec.Code, rec.Body.String())
		}
	}
	if j := drainJobs(s); len(j) != 0 {
		t.Fatalf("jobs %+v", j)
	}
}

func TestStartWithGeneratorNeedsTheOwnersSwitch(t *testing.T) {
	s := genService(t)
	s.cfg.Offgrid.GeneratorEnabled = false
	ctx := context.Background()
	s.stepWrite(ctx, sec(9), supplyTick(s, sec(9), bitsGenPQ, 231, essStopped()), nil)
	if r := s.onCommandRequest(ctx, sec(9), cmdRequest{id: CmdGenESSStart, by: "t"}); r.OK || !strings.Contains(r.Error, "generator_enabled") {
		t.Fatalf("flag off: %+v", r)
	}
	plain := writeService(t, zeCfg(t))
	enableForTest(t, plain)
	if r := plain.onCommandRequest(ctx, testTS, cmdRequest{id: CmdGenESSStart, by: "t"}); r.OK {
		t.Fatalf("encombi off: %+v", r)
	}
	if j := drainJobs(s); len(j) != 0 {
		t.Fatalf("jobs %+v", j)
	}
}

// §8.2 (ze 01.12.2026 14:02:32: 40490 at 116, the charge falling from
// 203 kW, the generator at 107 kW and the sun not lowered for 15 s):
// under the minimum the sun gives way once the battery's charge has not
// risen for 3 s — or at once when it is at 40490.
func TestGeneratorUnderTheMinimumLowersTheSunAnyway(t *testing.T) {
	c := genController(t)
	c.gen.pvCeil = 300
	max := 300.0
	var cmd WriteCommand
	for i := 1; i <= 3; i++ {
		cmd, _ = genStep(c, genIn{at: sec(i), p: 107, ess: -109, soc: 70, pv: 150, fresh: true, chargeMax: &max})
		if cmd.PVLimitKw < 300 {
			t.Fatalf("second %d: the sun lowered before 3 s: %+v", i, cmd)
		}
	}
	cmd, _ = genStep(c, genIn{at: sec(4), p: 107, ess: -109, soc: 70, pv: 150, fresh: true, chargeMax: &max})
	if cmd.PVLimitKw != 37 { // 150 + (107 − 220)
		t.Fatalf("3 s without a rise: ceiling %v, want 37", cmd.PVLimitKw)
	}

	// A charge that keeps rising is the battery lifting the generator.
	c = genController(t)
	c.gen.pvCeil = 300
	wide := 864.0
	for i := 1; i <= 6; i++ {
		cmd, _ = genStep(c, genIn{at: sec(i), p: 150, ess: -50 * float64(i), soc: 70, pv: 150, fresh: true, chargeMax: &wide})
		if cmd.PVLimitKw < 300 {
			t.Fatalf("second %d: the charge rises, the sun lowered: %+v", i, cmd)
		}
	}

	// At 40490 (13:10: 218 of 230 — not at it; here 228 of 230): at once.
	c = genController(t)
	c.gen.pvCeil = 300
	lim := 230.0
	if cmd, _ = genStep(c, genIn{at: sec(1), p: 150, ess: -228.5, soc: 70, pv: 150, fresh: true, chargeMax: &lim}); cmd.PVLimitKw != 80 {
		t.Fatalf("charge at 40490: ceiling %v, want 80", cmd.PVLimitKw) // 150 + (150 − 220)
	}
}

// §6 rule 10 (ze 01.12: 65 events in 7 min): one GEN_BELOW_MIN when the
// case begins, again after 5 min, one GEN_IN_BAND back over 220 kW; the
// reason is true — «УЗЕ запускається» for 30 s after the start.
func TestGeneratorBelowMinOneEventACase(t *testing.T) {
	c := genController(t)
	zero := 0.0
	count := func(evs []Event, code string) int {
		n := 0
		for _, e := range evs {
			if e.Code == code {
				n++
			}
		}
		return n
	}
	var all []Event
	for i := 1; i <= 60; i++ {
		_, evs := genStep(c, genIn{at: sec(i), p: 35, soc: 88.7, fresh: true, chargeMax: &zero})
		all = append(all, evs...)
	}
	if n := count(all, EvGenBelowMin); n != 1 {
		t.Fatalf("GEN_BELOW_MIN %d times in a minute", n)
	}
	for _, e := range all {
		if e.Code == EvGenBelowMin && !strings.Contains(e.Message, "УЗЕ запускається") {
			t.Fatalf("the reason at the start: %q", e.Message)
		}
	}
	_, evs := genStep(c, genIn{at: sec(1 + 5*60), p: 35, soc: 88.7, fresh: true, chargeMax: &zero})
	if count(evs, EvGenBelowMin) != 1 || !strings.Contains(evs[len(evs)-1].Message, "доступний заряд 0") {
		t.Fatalf("after 5 min: %+v", evs)
	}
	_, evs = genStep(c, genIn{at: sec(2 + 5*60), p: 250, soc: 88.7, fresh: true, chargeMax: &zero})
	if count(evs, EvGenInBand) != 1 {
		t.Fatalf("back in the band: %+v", evs)
	}
}

// §6 rule 11: with a reserve for a sudden loss of load the sun keeps the
// generator at no less than the reserve, the battery working or not;
// at 0 (the default) nothing changes.
func TestGeneratorLoadDropReserve(t *testing.T) {
	c := genController(t)
	c.og.GeneratorLoadDropReserveKw = 360
	c.gen.pvCeil = 300
	cmd, _ := genStep(c, genIn{at: sec(1), p: 250, soc: 50, pv: 150, fresh: true})
	if cmd.PVLimitKw != 40 || !strings.Contains(strings.Join(cmd.Clamps, ";"), "запасом на скидання навантаження 360") {
		t.Fatalf("reserve 360 at 250 kW: %+v", cmd) // 150 + (250 − 360)
	}
	c.og.GeneratorLoadDropReserveKw = 0
	c.gen.pvCeil = 300
	if cmd, _ = genStep(c, genIn{at: sec(2), p: 250, soc: 50, pv: 150, fresh: true}); cmd.PVLimitKw != 305 {
		t.Fatalf("reserve off: over the band the ceiling rises by the ramp: %+v", cmd)
	}
}

// offgrid §8.2: the delay is the site's offgrid.generator_pv_cut_delay,
// 3 s unless set.
func TestGeneratorPVCutDelayFromTheConfig(t *testing.T) {
	c := genController(t)
	if c.og.GeneratorPVCutDelay != 3*time.Second {
		t.Fatalf("default delay %v", c.og.GeneratorPVCutDelay)
	}
	c.og.GeneratorPVCutDelay = 5 * time.Second
	c.gen.pvCeil = 300
	max := 600.0
	var cmd WriteCommand
	for i := 1; i <= 6; i++ {
		cmd, _ = genStep(c, genIn{at: sec(i), p: 107, ess: -109, soc: 70, pv: 150, fresh: true, chargeMax: &max})
		if i < 6 && cmd.PVLimitKw < 300 {
			t.Fatalf("second %d: lowered before the 5 s set: %+v", i, cmd)
		}
	}
	if cmd.PVLimitKw != 37 {
		t.Fatalf("after 5 s: ceiling %v, want 37", cmd.PVLimitKw)
	}
}
