package edge

// The write side's rules each pinned by its own case: turning writing
// on, the buttons and their registers, the writers
// (docs/reports/edge_refactoring_plan_2026-11.md, stage 0). Every case
// here fails on a deliberate defect of scripts/edge_mutation that the
// tests let through before.

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
)

// handOverReady is a service on the grid with every precondition of
// turning writing on met, as at the approved hand-over.
func handOverReady(t *testing.T) (*Service, time.Time) {
	t.Helper()
	s := writeService(t, zeCfg(t))
	now := time.Now().UTC()
	tick := tickAt(now, map[string]float64{"pcs_shutdown": 1})
	s.lastTick.Store(&tick)
	for _, d := range s.cfg.SmartLogger.Devices {
		s.devPollOK.Store(d.Host, now.Unix())
	}
	s.manifest.Store(zeManifest(now, 850))
	if err := SetWritePin(s.cfg.Control.Write.PinPath, "246813", now); err != nil {
		t.Fatal(err)
	}
	for _, p := range s.writePreconditions(now) {
		if !p.OK {
			t.Fatalf("setup: %s not met (%s)", p.ID, p.Actual)
		}
	}
	return s, now
}

func preconditionOK(t *testing.T, s *Service, now time.Time, id string) bool {
	t.Helper()
	for _, p := range s.writePreconditions(now) {
		if p.ID == id || (strings.HasSuffix(id, "*") && strings.HasPrefix(p.ID, strings.TrimSuffix(id, "*"))) && !p.OK {
			return p.OK
		}
	}
	if !strings.HasSuffix(id, "*") {
		t.Fatalf("no precondition %s", id)
	}
	return true
}

// ems_sl_write_cutover.md §6, §12.6: each start condition alone keeps
// writing off.
func TestEachPreconditionAloneKeepsWritingOff(t *testing.T) {
	for _, tc := range []struct {
		name, id string
		breakIt  func(s *Service, now time.Time)
	}{
		{"40737 not 4", "control_mode_*", func(s *Service, now time.Time) {
			tk := tickAt(now, map[string]float64{"pcs_shutdown": 1, "ess_active_power_control_mode": 1})
			s.lastTick.Store(&tk)
		}},
		{"a local override", "override", func(s *Service, now time.Time) {
			s.override.Store(&overrideState{Mode: "monitor", Until: now.Add(time.Hour)})
		}},
		{"stale telemetry", "telemetry", func(s *Service, now time.Time) {
			tk := tickAt(now, map[string]float64{"pcs_shutdown": 1})
			tk.DataQuality = QualityStale
			s.lastTick.Store(&tk)
		}},
		{"a tick older than 5 s", "telemetry", func(s *Service, now time.Time) {
			tk := tickAt(now.Add(-6*time.Second), map[string]float64{"pcs_shutdown": 1})
			s.lastTick.Store(&tk)
		}},
		{"a logger alarm", "alarms", func(s *Service, now time.Time) {
			tk := tickAt(now, map[string]float64{"pcs_shutdown": 1, "sl_alarm_2": 0x10})
			s.lastTick.Store(&tk)
		}},
		{"the battery running", "ess_stopped", func(s *Service, now time.Time) {
			tk := tickAt(now, nil)
			s.lastTick.Store(&tk)
		}},
		{"no export ceiling", "export_cap", func(s *Service, now time.Time) {
			s.manifest.Store(zeManifest(now, 0))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, now := handOverReady(t)
			tc.breakIt(s, now)
			if preconditionOK(t, s, now, tc.id) {
				t.Fatalf("%s: still met", tc.id)
			}
			r := s.onWriteRequest(context.Background(), now, writeRequest{action: "enable", by: "t", confirm: "ze", pinOK: true})
			if r.OK || s.gate.Enabled() {
				t.Fatalf("enabled: %+v", r)
			}
		})
	}
}

// The site code is asked even when everything else holds.
func TestEnableNeedsTheSiteCode(t *testing.T) {
	s, now := handOverReady(t)
	ctx := context.Background()
	r := s.onWriteRequest(ctx, now, writeRequest{action: "enable", by: "t", confirm: "ab", pinOK: true})
	if r.OK || s.gate.Enabled() || !strings.Contains(r.Error, "код об'єкта (ze)") {
		t.Fatalf("wrong code: %+v", r)
	}
	r = s.onWriteRequest(ctx, now, writeRequest{action: "enable", by: "t", confirm: " ze ", pinOK: true})
	if !r.OK || !s.gate.Enabled() {
		t.Fatalf("the code with spaces: %+v", r)
	}
}

// §4.3 (29.11): writing goes on from the generator only with the switch
// in PQ.
func TestWritingFromTheGeneratorNeedsThePQSwitch(t *testing.T) {
	const bitsGenOff = bitsGenPQ &^ (1 << diPQ)
	for _, tc := range []struct {
		bits uint16
		ok   bool
	}{{bitsGenPQ, true}, {bitsGenOff, false}} {
		s := offgridService(t)
		var tk Tick
		for i := 0; i < 4; i++ {
			tk = supplyTick(s, sec(i), tc.bits, 231, essStopped())
		}
		s.publishSupply(tk)
		p, onGrid := s.writeSupply()
		if s.supplyNow.Mode != SupplyGenerator || onGrid || p == nil || p.OK != tc.ok {
			t.Fatalf("bits %#x: mode %s, precondition %+v, onGrid %v", tc.bits, s.supplyNow.Mode, p, onGrid)
		}
	}
}

// A second «Вимкнути запис» while turning off is refused, and a write
// fault then does not start turning off over again.
func TestTurningOffIsNotRestarted(t *testing.T) {
	s := writeService(t, zeCfg(t))
	enableForTest(t, s)
	ctx := context.Background()
	if r := s.onWriteRequest(ctx, testTS, writeRequest{action: "disable", by: "t"}); !r.OK {
		t.Fatalf("disable: %+v", r)
	}
	r := s.onWriteRequest(ctx, testTS.Add(time.Second), writeRequest{action: "disable", by: "t"})
	if r.OK || !strings.Contains(r.Error, "уже вимикається") {
		t.Fatalf("second disable: %+v", r)
	}
	s.onWriteFault(ctx, writeFault{at: testTS.Add(2 * time.Second), msg: "40381 на 10.28.40.102: exception 4"})
	if !s.sess.disableByOperator || s.ctl.State() != WriteStopping || !s.ctl.StoppingSince().Equal(testTS) {
		t.Fatalf("after a fault while turning off: operator %v, %s since %s", s.sess.disableByOperator, s.ctl.State(), s.ctl.StoppingSince())
	}
	if msg, ok := eventCodes(t, s)[EvWriteFault]; ok {
		t.Fatalf("a fault journaled while turning off: %s", msg)
	}
}

// A stale sweep counts no inverter in fault; a fresh one does.
func TestInverterFaultsOnlyFromAFreshSweep(t *testing.T) {
	cfg := zeCfg(t)
	cfg.Diagnostics.Inverters.DeviceAddresses = []int{12, 13, 14}
	s := writeService(t, cfg)
	now := testTS
	fault := []InverterSnapshot{{PollOK: true, Class: InvFault}, {PollOK: true, Class: InvOnGrid}}
	s.lastInverters.Store(&inverterFleet{TS: now, Inverters: fault})
	if n, f := s.inverterCounts(now); n != 3 || f != 1 {
		t.Fatalf("fresh: %d/%d", f, n)
	}
	s.lastInverters.Store(&inverterFleet{TS: now.Add(-3*cfg.Diagnostics.Inverters.PollInterval - time.Second), Inverters: fault})
	if n, f := s.inverterCounts(now); n != 3 || f != 0 {
		t.Fatalf("stale: %d/%d", f, n)
	}
}

// offgrid §5.2: the island's reference repeats 40392 within 40490 and
// 40492, and only while 40392 is fresh.
func TestIslandReferenceWithinTheBatteryLimits(t *testing.T) {
	s := writeService(t, zeCfg(t))
	now := testTS
	s.norm.Observe(reading{role: RoleESS, at: now, values: map[string]float64{}})
	for _, tc := range []struct{ ess, want float64 }{{900, 800}, {-900, -700}, {123.44, 123.4}} {
		tk := tickAt(now, map[string]float64{"active_ess_power_kw": tc.ess, "ess_discharge_max_kw": 800, "ess_charge_max_kw": 700})
		if got := s.islandRefKw(now, tk); got == nil || *got != tc.want {
			t.Fatalf("40392 %v: reference %v, want %v", tc.ess, got, tc.want)
		}
	}
	tk := tickAt(now, nil)
	if got := s.islandRefKw(now.Add(islandRefFresh+time.Second), tk); got != nil {
		t.Fatalf("a stale 40392 repeated: %v", *got)
	}
}

// The buttons' registers (cutover §3, §12.1; offgrid §5.1, §7): what each
// writes, to which logger, and whether it is a start.
func TestOneShotRegisterMap(t *testing.T) {
	want := map[string]struct {
		addr  uint16
		value uint16
		role  DeviceRole
		start bool
	}{
		CmdPVStart:       {40197, 0, RolePV, true},
		CmdPVStop:        {40196, 0, RolePV, false},
		CmdESSStart:      {40199, 0, RoleESS, true},
		CmdESSStop:       {40198, 0, RoleESS, false},
		CmdArrayStartPV:  {40200, 0, RolePV, true},
		CmdArrayStopPV:   {40201, 0, RolePV, false},
		CmdArrayStartESS: {40200, 0, RoleESS, true},
		CmdArrayStopESS:  {40201, 0, RoleESS, false},
		CmdPCSPQ:         {44365, 0, RoleESS, false},
		CmdGenESSStart:   {40199, 0, RoleESS, true},
		CmdPCSVSG:        {44365, 1, RoleESS, false},
		CmdIslandESSStop: {40198, 0, RoleESS, false},
		CmdIslandPVStart: {40197, 0, RolePV, true},
		CmdBSQuick:       {44360, 3, RoleESS, false},
		CmdBSNormal:      {44360, 1, RoleESS, false},
		CmdBSVoltage:     {44360, 2, RoleESS, false},
		CmdBSOff:         {44360, 0, RoleESS, false},
		CmdBSOneClick:    {44362, 0, RoleESS, false},
	}
	if len(oneShots) != len(want) {
		t.Fatalf("%d one-shots, %d expected", len(oneShots), len(want))
	}
	for id, w := range want {
		c, ok := oneShots[id]
		if !ok || c.ID != id || c.Addr != w.addr || oneShotValue[id] != w.value || c.Role != w.role || c.Start != w.start {
			t.Errorf("%s: %+v value %d, want %+v", id, c, oneShotValue[id], w)
		}
	}
	// 40202/40203 are never a start/stop register.
	for addr, ok := range map[uint16]bool{40195: false, 40196: true, 40201: true, 40202: false, 40203: false} {
		if oneShotAddr(addr) != ok {
			t.Errorf("oneShotAddr(%d) = %v", addr, !ok)
		}
	}
}

// How long a command's confirmation is waited for (cutover §3, §12.7).
func TestCommandConfirmWindows(t *testing.T) {
	for id, want := range map[string]time.Duration{
		CmdESSStart: 3 * time.Minute, CmdPVStop: 3 * time.Minute, CmdPCSPQ: 30 * time.Second, CmdPCSVSG: 30 * time.Second,
	} {
		if got := oneShots[id].window(); got != want {
			t.Errorf("%s: %s, want %s", id, got, want)
		}
	}
}

// After a latched stop no start goes out until writing starts over.
func TestNoStartAfterALatchedStop(t *testing.T) {
	s := writeService(t, zeCfg(t))
	enableForTest(t, s)
	tk := tickAt(testTS, essStopped())
	s.lastTick.Store(&tk)
	drainJobs(s)
	if _, ok := s.ctl.Stop(testTS, "оператор: УЗЕ 0 кВт (t)", false); !ok {
		t.Fatal("no stop")
	}
	for _, id := range []string{CmdESSStart, CmdPVStart} {
		r := s.onCommandRequest(context.Background(), testTS, cmdRequest{id: id, by: "t"})
		if r.OK || !strings.Contains(r.Error, "після зупинки") {
			t.Fatalf("%s after the stop: %+v", id, r)
		}
	}
	if j := drainJobs(s); len(j) != 0 {
		t.Fatalf("jobs %+v", j)
	}
}

// offgrid §6: «Зупинка УЗЕ» while the battery works with the generator
// leaves the session on and opens the mode's start again.
func TestOperatorStopWithTheGenerator(t *testing.T) {
	s := genService(t)
	ctx := context.Background()
	if r := s.onCommandRequest(ctx, sec(9), cmdRequest{id: CmdGenESSStart, by: "t"}); !r.OK {
		t.Fatalf("gen start: %+v", r)
	}
	drainJobs(s)
	s.onCommandResult(ctx, cmdResult{id: CmdGenESSStart, at: sec(9)})
	gen := merge(essRunning(), map[string]float64{"active_ess_power_kw": 0})
	s.stepWrite(ctx, sec(20), supplyTick(s, sec(20), bitsGenPQ, 231, gen), nil)
	if s.ctl.State() != WriteGenRun {
		t.Fatalf("setup: %s", s.ctl.State())
	}
	press(t, s, sec(21), CmdESSStop)
	if s.ctl.State() != WriteModeStop || !s.gate.Enabled() || s.ctl.ESSStartedInSession() {
		t.Fatalf("after «Зупинка УЗЕ»: %s, gate %v", s.ctl.State(), s.gate.Enabled())
	}
}

// «Пуск УЗЕ з генератором» waits for PQ; if the generator left the bus
// meanwhile, the start does not follow the PQ.
func TestGeneratorStartAfterPQRechecksTheGate(t *testing.T) {
	s := genService(t)
	ctx := context.Background()
	vsg := merge(essStopped(), map[string]float64{"pcs_working_mode": 1})
	s.stepWrite(ctx, sec(9), supplyTick(s, sec(9), bitsGenPQ, 231, vsg), nil)
	if r := s.onCommandRequest(ctx, sec(9), cmdRequest{id: CmdGenESSStart, by: "t"}); !r.OK {
		t.Fatalf("gen start: %+v", r)
	}
	drainJobs(s)
	s.onCommandResult(ctx, cmdResult{id: CmdPCSPQ, at: sec(9)})
	for i := 10; i < 14; i++ {
		s.stepWrite(ctx, sec(i), supplyTick(s, sec(i), bitsBlackoutPQ, 0, vsg), nil)
	}
	if s.supplyNow.Mode != SupplyBlackout {
		t.Fatalf("setup: %s", s.supplyNow.Mode)
	}
	s.stepWrite(ctx, sec(14), supplyTick(s, sec(14), bitsBlackoutPQ, 0, essStopped()), nil)
	if st, _ := s.commandStatus(CmdPCSPQ); st.State != CmdConfirmed {
		t.Fatalf("PQ: %+v", st)
	}
	for _, j := range drainJobs(s) {
		if j.addr == 40199 {
			t.Fatalf("a start onto the dead bus after PQ: %+v", j)
		}
	}
}

// genStartGate: only with the switch in PQ.
func TestGeneratorStartNeedsThePQSwitch(t *testing.T) {
	s := genService(t)
	ctx := context.Background()
	const bitsGenOff = bitsGenPQ &^ (1 << diPQ)
	var tk Tick
	for i := 9; i < 13; i++ {
		tk = supplyTick(s, sec(i), bitsGenOff, 231, essStopped())
		s.stepWrite(ctx, sec(i), tk, nil)
	}
	if s.supplyNow.Mode != SupplyGenerator || s.supplyNow.Switch != SwitchOff {
		t.Fatalf("setup: %s / %s", s.supplyNow.Mode, s.supplyNow.Switch)
	}
	if g := s.genStartGate(tk); g.OK || !strings.Contains(g.Reason, "не в PQ") {
		t.Fatalf("gate with the switch in OFF: %+v", g)
	}
}

// offgrid §4.3 rule 7 is the grid's: the switch in OFF stops the battery
// only on the grid, not while the grid and the generator are on together.
func TestSwitchOffStopOnlyOnTheGrid(t *testing.T) {
	s := offgridService(t)
	at := runOnGrid(t, s)
	drainJobs(s)
	const bitsTransitionOff = (bitsGridPQ | 1<<diGen) &^ (1 << diPQ)
	at = steps(s, at, 10, bitsTransitionOff, 228, essRunning())
	if s.supplyNow.Mode != SupplyTransition || s.supplyNow.Switch != SwitchOff {
		t.Fatalf("setup: %s / %s", s.supplyNow.Mode, s.supplyNow.Switch)
	}
	for _, j := range drainJobs(s) {
		if j.addr == 40198 {
			t.Fatalf("battery stopped in a transition at %s: %+v", at, j)
		}
	}
	if s.ctl.State() != WriteRun {
		t.Fatalf("state %s", s.ctl.State())
	}
}

// Turning writing off forgets the session.
func TestEndWriteSessionForgetsTheSession(t *testing.T) {
	s := writeService(t, zeCfg(t))
	enableForTest(t, s)
	s.sess = writeSession{pvStartedByTest: true, autoStopSent: true, stopPhase: "pv_stop", stopNotes: []string{"x"}, pqSent: true}
	s.essStartSent.Store(true)
	s.endWriteSession(testTS)
	if !reflect.DeepEqual(s.sess, writeSession{}) || s.essStartSent.Load() || s.ctl.State() != WriteOff || s.writeCmd.Load() != nil {
		t.Fatalf("after: %+v, start sent %v, %s", s.sess, s.essStartSent.Load(), s.ctl.State())
	}
}

// A command older than 5 s is replaced by the safe one: the battery 0,
// PV at what last went out.
func TestStaleCommandBecomesSafe(t *testing.T) {
	s := writeService(t, zeCfg(t))
	now := testTS
	s.writeCmd.Store(&WriteCommand{At: now.Add(-5 * time.Second), State: WriteRun, ESSKw: 300, PVLimitKw: 600, PVKnown: true})
	if c := s.currentWriteCommand(now); c.ESSKw != 300 || c.State != WriteRun {
		t.Fatalf("5 s old: %+v", c)
	}
	s.storeFeedback(WriteFeedback{Register: regPVLimit.Name, At: now, Kw: 550, OK: true})
	c := s.currentWriteCommand(now.Add(2 * time.Second))
	if c.ESSKw != 0 || c.State != WriteStopped || c.PVLimitKw != 550 || !c.PVKnown {
		t.Fatalf("stale: %+v", c)
	}
}

// Turning off is confirmed only with the battery's 0 read back after it
// began, on every register the loggers get.
func TestStoppingConfirmedNeedsZero(t *testing.T) {
	s := writeService(t, zeCfg(t))
	since := testTS
	s.writeCmd.Store(&WriteCommand{At: since, State: WriteStopping, PVLimitKw: 600, PVKnown: true})
	put := func(essKw float64, at time.Time) {
		for _, reg := range s.configuredWriteRegs() {
			kw := 0.0
			switch reg.Addr {
			case regESSPower.Addr:
				kw = essKw
			case regPVLimit.Addr:
				kw = 600
			}
			s.storeFeedback(WriteFeedback{Register: reg.Name, At: at, Kw: kw, OK: true})
		}
	}
	put(50, since.Add(time.Second))
	if s.stoppingConfirmed(since) {
		t.Fatal("confirmed with 50 kW in 40381")
	}
	put(0, since.Add(-time.Second))
	if s.stoppingConfirmed(since) {
		t.Fatal("confirmed with readbacks from before turning off began")
	}
	put(0, since.Add(time.Second))
	if !s.stoppingConfirmed(since) {
		t.Fatal("not confirmed with 0 read back")
	}
}

// handoff §9.1 п. 2: with the sun still reading as running, exception 4
// is let through for refuseGrace from its first occurrence, then it is
// a fault.
func TestPVRefusalGrace(t *testing.T) {
	s := writeService(t, zeCfg(t))
	tk := tickAt(testTS, map[string]float64{"active_pv_power_kw": 300})
	s.lastTick.Store(&tk)
	since := map[uint16]time.Time{}
	at := func(d time.Duration) WriteFeedback {
		return WriteFeedback{Register: regPVLimit.Name, At: testTS.Add(d), exc: 4}
	}
	if ok, _ := s.expectedRefusal(regPVLimit, at(0), since); !ok {
		t.Fatal("first exception 4 not let through")
	}
	if ok, _ := s.expectedRefusal(regPVLimit, at(refuseGrace-time.Second), since); !ok {
		t.Fatal("not let through inside the grace")
	}
	if ok, _ := s.expectedRefusal(regPVLimit, at(refuseGrace+time.Second), since); ok {
		t.Fatal("let through after the grace")
	}
	if refuseGrace != 30*time.Second {
		t.Fatalf("refuseGrace %s", refuseGrace)
	}
}

// kW goes into the registers rounded to the register's step.
func TestRegisterEncodingRounds(t *testing.T) {
	for _, tc := range []struct {
		reg  writeReg
		kw   float64
		want int64
	}{{regESSPower, 10.06, 101}, {regESSPower, -10.06, -101}, {regPVLimit, 599.96, 6000}, {regESSPower, 0.04, 0}} {
		if _, raw, err := tc.reg.encode(tc.kw); err != nil || raw != tc.want {
			t.Errorf("%s %v: raw %d, err %v, want %d", tc.reg.Name, tc.kw, raw, err, tc.want)
		}
	}
}

// Owner's decision of 09.12.2026: a restart took writing off with the
// battery running — its own; for 2 h writing comes back without a stop.
// Past them, or turned off by a person, the stop is asked again.
func TestEnableAfterARestartWithTheBatteryRunning(t *testing.T) {
	s, now := handOverReady(t)
	path := s.cfg.Control.Write.StatePath
	if _, err := s.gate.Enable("t", now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	g, ev, err := OpenWriteGate(path, now)
	if err != nil || ev == nil || g.Enabled() {
		t.Fatalf("restart: %v %v", ev, err)
	}
	s.gate = g
	running := tickAt(now, nil)
	s.lastTick.Store(&running)
	if !preconditionOK(t, s, now, "ess_stopped") {
		t.Fatal("right after the restart the running battery is not taken")
	}
	later := now.Add(2*time.Hour + time.Minute)
	runningLater := tickAt(later, nil)
	s.lastTick.Store(&runningLater)
	if preconditionOK(t, s, later, "ess_stopped") {
		t.Fatal("past 2 h after the restart the stop is not asked")
	}
	s.lastTick.Store(&running)
	r := s.onWriteRequest(context.Background(), now, writeRequest{action: "enable", by: "t", confirm: "ze", pinOK: true})
	if !r.OK || !s.gate.Enabled() {
		t.Fatalf("enable after the restart: %+v", r)
	}
	// It is taken over at once (offgrid §4.3 п.1) — not 0 kW waiting for
	// a start that a running battery never gives.
	if st := s.ctl.State(); st != WriteRun || !s.ctl.ESSStartedInSession() {
		t.Fatalf("after the restart's enable: %s, %s", st, s.ctl.Reason())
	}
	if _, err := s.gate.Disable("t", "вимкнено оператором", now); err != nil {
		t.Fatal(err)
	}
	if preconditionOK(t, s, now, "ess_stopped") {
		t.Fatal("turned off by a person, the running battery is taken")
	}
}
