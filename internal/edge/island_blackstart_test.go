package edge

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// ems_offgrid_island_generator.md §5.1, order Б: the table «Як перевірити
// без об'єкта», with the battery logger answered at once.

// bsRun is one press of «Пуск острова» on a dead bus; the logger takes
// every write at once unless refuse names it.
type bsRun struct {
	t      *testing.T
	s      *Service
	at     int
	jobs   []oneShotJob
	refuse map[string]error
}

func startBS(t *testing.T, s *Service, at int) *bsRun {
	t.Helper()
	s.cfg.Offgrid.IslandVSGAllowed = true
	s.cfg.Offgrid.IslandBlackStartMode = BlackStartStepwise
	if r := s.onCommandRequest(context.Background(), sec(at), cmdRequest{id: ActIslandStart, by: "t"}); !r.OK {
		t.Fatalf("press: %+v", r)
	}
	return &bsRun{t: t, s: s, at: at, refuse: map[string]error{}}
}

// busReading is one second of the bus and the battery logger.
type busReading struct {
	bits uint16
	busV float64
	vals map[string]float64
}

// dead is the bus without voltage: the battery stopped, 44364 as vsg,
// 44361 when bs ≥ 0.
func dead(vsg bool, bs int) busReading {
	v := stopped60()
	if vsg {
		v["pcs_working_mode"] = 1
	}
	if bs >= 0 {
		v[keyBlackStartStatus] = float64(bs)
	}
	return busReading{bitsIsland, 0, v}
}

// live is the battery holding the bus after the black start.
func live(bs int) busReading {
	return busReading{bitsIsland, 230, map[string]float64{"pcs_shutdown": 0, "pcs_in_operation": 8, "pcs_working_mode": 1,
		"soc_percent": 60, keyBlackStartStatus: float64(bs), "active_pv_power_kw": 0, "active_ess_power_kw": 40}}
}

func (r *bsRun) step(rd busReading) {
	r.at++
	ctx := context.Background()
	r.s.stepWrite(ctx, sec(r.at), supplyTick(r.s, sec(r.at), rd.bits, rd.busV, rd.vals), nil)
	for _, j := range drainJobs(r.s) {
		r.jobs = append(r.jobs, j)
		r.s.onCommandResult(ctx, cmdResult{id: j.id, at: sec(r.at), err: r.refuse[j.id]})
	}
}

// until steps with the same readings until the write addr = value goes
// out, at most max seconds.
func (r *bsRun) until(addr, value uint16, max int, rd busReading) {
	r.t.Helper()
	for i := 0; i < max; i++ {
		if r.wrote(addr, value) {
			return
		}
		r.step(rd)
	}
	if !r.wrote(addr, value) {
		r.t.Fatalf("no %d = %d within %d s; writes %v, state %s", addr, value, max, r.writes(), r.s.ctl.State())
	}
}

func (r *bsRun) run(n int, rd busReading) {
	for i := 0; i < n; i++ {
		r.step(rd)
	}
}

func (r *bsRun) wrote(addr, value uint16) bool {
	for _, j := range r.jobs {
		if j.addr == addr && j.value == value {
			return true
		}
	}
	return false
}

func (r *bsRun) writes() []string {
	out := make([]string, 0, len(r.jobs))
	for _, j := range r.jobs {
		out = append(out, fmt.Sprintf("%d=%d", j.addr, j.value))
	}
	return out
}

// toVSG takes the entry through 44365 = 1 and 44364 = 1 to step 4а.
func (r *bsRun) toVSG() {
	r.t.Helper()
	r.until(44365, 1, 20, dead(false, -1))
	r.run(1, dead(true, 0))
}

// Знеструмлення 1 хв тому, логер приймає 3: 44365 = 1, 44360 = 3,
// 44360 = 2 in that order, no 40199, the island; no 44376 (§7).
func TestBlackStartQuick(t *testing.T) {
	r := startBS(t, islandService(t, true), 60)
	r.toVSG()
	r.until(44360, 3, 10, dead(true, 0))
	if !r.s.bsReads.Load() {
		t.Fatal("44361 is not read during the preparation")
	}
	r.run(2, dead(true, bsPreparing))
	if e := r.s.islandEntryView(tickAt(sec(r.at+40), dead(true, bsPreparing).vals)); e == nil || e.Label != "Підготовка до чорного старту (швидка)" || e.Seconds < 40 ||
		!e.BlackStart || e.StatusLabel != "іде підготовка" {
		t.Fatalf("the consoles' step: %+v", e)
	}
	r.until(44360, 2, 5, dead(true, bsPrepared))
	r.run(2, dead(true, 3))
	r.until(40197, 0, 5, live(bsVoltageSet))
	got := strings.Join(r.writes(), " ")
	if !strings.HasPrefix(got, "44365=1 44360=3 44360=2") || r.wrote(40199, 0) || r.wrote(44376, 1) {
		t.Fatalf("writes %s", got)
	}
	if r.s.ctl.State() != WriteIsland {
		t.Fatalf("state %s", r.s.ctl.State())
	}
	codes := eventCodes(t, r.s)
	if !strings.Contains(codes[EvIslandUp], "острів зібрано") {
		t.Fatalf("events %v", codes)
	}
	// The exit (§5.3) writes no 44360 and no 44376; an island that was
	// up gets 40381 = 0 before the stop (§5.2).
	n := len(r.jobs)
	r.s.islandExit(context.Background(), sec(r.at), tickAt(sec(r.at), live(bsVoltageSet).vals), "тест")
	r.step(live(bsVoltageSet))
	if c := r.s.writeCmd.Load(); c.ESSRefKw == nil || *c.ESSRefKw != 0 || len(r.jobs) != n {
		t.Fatalf("before the stop: %+v, writes %v", c, r.writes()[n:])
	}
	r.s.storeFeedback(WriteFeedback{Register: "40381", At: sec(r.at), Kw: 0, OK: true})
	r.run(1, live(bsVoltageSet))
	r.run(1, dead(true, 0))
	r.run(2, dead(false, 0))
	exit := strings.Join(r.writes()[n:], " ")
	if exit != "40198=0 44365=0" {
		t.Fatalf("the exit wrote %s", exit)
	}
}

// Логер відхиляє запис 3: 44360 = 1, the entry goes on, the event says so.
func TestBlackStartQuickRefused(t *testing.T) {
	r := startBS(t, islandService(t, true), 60)
	r.refuse[CmdBSQuick] = errors.New("modbus: exception 3")
	r.toVSG()
	r.until(44360, 1, 12, dead(true, 0))
	if r.s.ctl.State() != WriteIslandStart || r.s.isl.phase != islPrep || r.s.isl.quick {
		t.Fatalf("after the refusal: %s / %s quick %v", r.s.ctl.State(), r.s.isl.phase, r.s.isl.quick)
	}
	if msg := eventMessages(t, r.s, EvIslandStep); !strings.Contains(msg, "швидку підготовку логер не прийняв, іде звичайна") {
		t.Fatalf("events %s", msg)
	}
}

// Логер прийняв 3, 44361 10 с лишається 0: the same.
func TestBlackStartQuickNotTaken(t *testing.T) {
	r := startBS(t, islandService(t, true), 60)
	r.toVSG()
	r.until(44360, 3, 10, dead(true, 0))
	r.run(9, dead(true, 0))
	if r.wrote(44360, 1) {
		t.Fatal("the normal preparation before 10 s")
	}
	r.until(44360, 1, 3, dead(true, 0))
	if msg := eventMessages(t, r.s, EvIslandStep); !strings.Contains(msg, "швидку підготовку логер не прийняв, іде звичайна") {
		t.Fatalf("events %s", msg)
	}
	// The normal preparation is not hurried: 44361 = 1 for minutes.
	r.run(60, dead(true, bsPreparing))
	if r.s.ctl.State() != WriteIslandStart || r.s.isl.phase != islPrep {
		t.Fatalf("normal preparation: %s / %s", r.s.ctl.State(), r.s.isl.phase)
	}
}

// Знеструмлення 7 хв тому: 44360 = 1 at once, no 3.
func TestBlackStartLongDead(t *testing.T) {
	r := startBS(t, islandService(t, true), 7*60+12)
	r.toVSG()
	r.until(44360, 1, 10, dead(true, 0))
	if r.wrote(44360, 3) {
		t.Fatalf("writes %v", r.writes())
	}
}

// Служба стартувала вже без мережі: 44360 = 1 at once.
func TestBlackStartUnseenLoss(t *testing.T) {
	s := offgridService(t)
	s.cfg.Offgrid.IslandActionsEnabled = true
	enableForTest(t, s)
	ctx := context.Background()
	for i := 0; i < 12; i++ {
		s.stepWrite(ctx, sec(i), supplyTick(s, sec(i), bitsBlackoutVS, 0, stopped60()), nil)
		for _, j := range drainJobs(s) {
			s.onCommandResult(ctx, cmdResult{id: j.id, at: sec(i)})
		}
	}
	if s.supplyNow.Mode != SupplyBlackout || !s.supplyNow.DeadSince.IsZero() {
		t.Fatalf("setup: %s, dead since %v", s.supplyNow.Mode, s.supplyNow.DeadSince)
	}
	r := startBS(t, s, 12)
	r.toVSG()
	r.until(44360, 1, 10, dead(true, 0))
	if r.wrote(44360, 3) {
		t.Fatalf("writes %v", r.writes())
	}
}

// 44361 = 5 after 44360 = 2: 44360 = 0, 40198, 44365 = 0; the reason
// from 50005; not the island.
func TestBlackStartFails(t *testing.T) {
	r := startBS(t, islandService(t, true), 60)
	r.toVSG()
	r.until(44360, 3, 10, dead(true, 0))
	r.until(44360, 2, 5, dead(true, bsPrepared))
	n := len(r.jobs)
	failed := dead(true, bsFailed)
	failed.vals["sl_alarm_6"] = 0x0005
	failed.vals["pcs_shutdown"], failed.vals["pcs_in_operation"] = 0, 8 // a converter came up
	r.run(2, failed)
	r.run(1, dead(true, bsFailed))
	r.run(2, dead(false, bsFailed))
	if exit := strings.Join(r.writes()[n:], " "); exit != "44360=0 40198=0 44365=0" {
		t.Fatalf("after the failure: %s", exit)
	}
	if r.s.ctl.State() == WriteIsland {
		t.Fatalf("writes %v, state %s", r.writes(), r.s.ctl.State())
	}
	if msg := eventCodes(t, r.s)[EvIslandFailed]; !strings.Contains(msg, "44361 = 5") || !strings.Contains(msg, "50005 = 0x0005, розряди 0, 2") {
		t.Fatalf("failure %q", msg)
	}
}

// 44361 = 4, the converters stopped longer than 3 min: a failure the same
// way; no 40199.
func TestBlackStartNoConverters(t *testing.T) {
	r := startBS(t, islandService(t, true), 60)
	r.toVSG()
	r.until(44360, 3, 10, dead(true, 0))
	r.until(44360, 2, 5, dead(true, bsPrepared))
	n := len(r.jobs)
	r.run(3*60, dead(true, bsVoltageSet))
	r.until(44365, 0, 6, dead(true, bsVoltageSet))
	r.run(1, dead(false, bsVoltageSet))
	if exit := strings.Join(r.writes()[n:], " "); exit != "44360=0 40198=0 44365=0" || r.wrote(40199, 0) {
		t.Fatalf("after 3 min: %s (all %v)", exit, r.writes())
	}
	if msg := eventCodes(t, r.s)[EvIslandFailed]; !strings.Contains(msg, "40199 після чорного старту не пишеться") {
		t.Fatalf("failure %q", msg)
	}
}

// «Зупинка острова» during step 4а: 44360 = 0, 40198, 44365 = 0.
func TestBlackStartCancelled(t *testing.T) {
	r := startBS(t, islandService(t, true), 60)
	r.toVSG()
	r.until(44360, 3, 10, dead(true, 0))
	running := live(bsPreparing)
	running.busV = 0
	r.run(1, running)
	n := len(r.jobs)
	if res := r.s.onCommandRequest(context.Background(), sec(r.at), cmdRequest{id: ActIslandStop, by: "t"}); !res.OK {
		t.Fatal(res.Error)
	}
	r.run(1, running)
	r.until(44365, 0, 6, dead(true, 0))
	r.run(1, dead(false, 0))
	if exit := strings.Join(r.writes()[n:], " "); exit != "44360=0 40198=0 44365=0" || r.s.ctl.State() != WriteModeStop {
		t.Fatalf("cancelled: %s, state %s", exit, r.s.ctl.State())
	}
}

// offgrid.island_black_start: false bars «Пуск острова» with its reason;
// 40199 in VSG is not written by any config (§5.1).
func TestBlackStartOff(t *testing.T) {
	s := islandService(t, true)
	off := false
	s.cfg.Offgrid.IslandBlackStart, s.cfg.Offgrid.IslandVSGAllowed = &off, true
	ctx := context.Background()
	r := s.onCommandRequest(ctx, sec(60), cmdRequest{id: ActIslandStart, by: "t"})
	if r.OK || !strings.Contains(r.Error, "вхід без чорного старту заборонений") {
		t.Fatalf("press: %+v", r)
	}
	for i := 61; i < 90; i++ {
		s.stepWrite(ctx, sec(i), supplyTick(s, sec(i), bitsIsland, 0, stopped60()), nil)
		if j := drainJobs(s); len(j) != 0 {
			t.Fatalf("at %d s: %+v", i, j)
		}
	}
}

// The battery start never goes out with the PCS out of PQ or onto a dead
// bus, whoever asks (§5.1 «Заборонено»).
func TestESSStartBarredOffPQ(t *testing.T) {
	s := islandService(t, true)
	f := newFakeLogger()
	ctx := context.Background()
	supplyTick(s, sec(12), bitsIsland, 0, stopped60())
	s.publishSupply(*s.lastTick.Load())
	if err := s.guardedWriteSingle(ctx, f, RoleESS, CmdESSStart, 40199, 0); !errors.Is(err, errStartOffPQ) {
		t.Fatalf("onto a dead bus: %v", err)
	}
	g := writeService(t, zeCfg(t))
	enableForTest(t, g)
	g.lastTick.Store(&Tick{Values: map[string]float64{"pcs_working_mode": 1}})
	if err := g.guardedWriteSingle(ctx, f, RoleESS, CmdESSStart, 40199, 0); !errors.Is(err, errStartOffPQ) {
		t.Fatalf("in VSG: %v", err)
	}
	g.lastTick.Store(&Tick{Values: map[string]float64{"pcs_working_mode": 0}})
	if err := g.guardedWriteSingle(ctx, f, RoleESS, CmdESSStart, 40199, 0); err != nil || len(f.written()) != 1 {
		t.Fatalf("in PQ on the grid: %v, writes %v", err, f.written())
	}
}

// 44361 is read while the bus is dead or in the island, not only in the
// entry (§7); on the grid it is not.
func TestBlackStartStatusReadWhileOffGrid(t *testing.T) {
	s := islandService(t, true)
	if !s.bsReads.Load() {
		t.Fatal("not read on the dead bus")
	}
	ctx := context.Background()
	for i := 12; i < 20; i++ {
		s.stepWrite(ctx, sec(i), supplyTick(s, sec(i), bitsGridPQ, 228, essStopped()), nil)
	}
	if s.supplyNow.Mode != SupplyGrid || s.bsReads.Load() {
		t.Fatalf("on the grid: %s, read %v", s.supplyNow.Mode, s.bsReads.Load())
	}
}

// The writer takes the black start's writes only from the entry's own
// commands, only their values, only with the island's registers allowed;
// 44376 never (§7).
func TestBlackStartWritesGuarded(t *testing.T) {
	s := writeService(t, zeCfg(t))
	enableForTest(t, s)
	f := newFakeLogger()
	ctx := context.Background()
	if err := s.guardedWriteSingle(ctx, f, RoleESS, CmdBSQuick, 44360, 3); !errors.Is(err, errNotWritable) {
		t.Fatalf("44360 = 3 before E5: %v", err)
	}
	s.cfg.Offgrid.IslandVSGAllowed = true
	for _, c := range []struct {
		id          string
		addr, value uint16
	}{{CmdBSQuick, 44360, 3}, {CmdBSNormal, 44360, 1}, {CmdBSVoltage, 44360, 2}, {CmdBSOff, 44360, 0}, {CmdBSOneClick, 44362, 0}} {
		if err := s.guardedWriteSingle(ctx, f, RoleESS, c.id, c.addr, c.value); err != nil {
			t.Fatalf("%s: %v", c.id, err)
		}
		if v, ok := f.oneRegister(c.addr); !ok || v != c.value {
			t.Fatalf("%s: %d = %d (%v), want one FC16 register = %d", c.id, c.addr, v, ok, c.value)
		}
	}
	if got := f.singleWrites(); len(got) != 0 {
		t.Fatalf("FC06 to the island's registers: %v", got)
	}
	// The black start's writes are confirmed with 44361, not the sun.
	if live := liveValues("answer", tickAt(testTS, map[string]float64{keyBlackStartStatus: 1, "active_pv_power_kw": 20}), 3, true); live["44361"] != 1 || len(live) != 1 {
		t.Fatalf("live values of the black start: %v", live)
	}
	// The VSG step not confirmed says what 44364 reads.
	if live := liveValues("pcs_vsg", tickAt(testTS, map[string]float64{"pcs_working_mode": 0}), 0, false); live["44364"] != 0.0 || len(live) != 1 {
		t.Fatalf("live values of the VSG step: %v", live)
	}
	for _, c := range []struct {
		id          string
		role        DeviceRole
		addr, value uint16
	}{
		{CmdBSQuick, RoleESS, 44360, 2}, {CmdBSVoltage, RoleESS, 44360, 3}, {CmdESSStop, RoleESS, 44360, 0},
		{CmdBSOneClick, RoleESS, 44362, 1}, {CmdBSOneClick, RolePV, 44362, 0}, {CmdBSOff, RoleESS, 44362, 0},
		{CmdBSOff, RoleESS, 44376, 0}, {CmdBSOneClick, RoleESS, 44376, 1}, {CmdESSStart, RoleESS, 44376, 0},
	} {
		if err := s.guardedWriteSingle(ctx, f, c.role, c.id, c.addr, c.value); !errors.Is(err, errNotWritable) {
			t.Fatalf("%s %s %d = %d: %v", c.id, c.role, c.addr, c.value, err)
		}
	}
	off := false
	s.cfg.Offgrid.IslandBlackStart = &off
	if err := s.guardedWriteSingle(ctx, f, RoleESS, CmdBSQuick, 44360, 3); !errors.Is(err, errNotWritable) {
		t.Fatalf("44360 with the black start off: %v", err)
	}
	for _, id := range []string{CmdBSQuick, CmdBSNormal, CmdBSVoltage, CmdBSOff, CmdBSOneClick} {
		if r := s.onCommandRequest(ctx, testTS, cmdRequest{id: id, by: "t"}); r.OK {
			t.Fatalf("%s pressed directly", id)
		}
	}
}

// §5.1: the black start by one command. The table «Як перевірити на
// імітації логера УЗЕ».
func startOneClick(t *testing.T, at int) *bsRun {
	t.Helper()
	r := startBS(t, islandService(t, true), at)
	r.s.cfg.Offgrid.IslandBlackStartMode = BlackStartOneClick
	return r
}

// toOneClick: 44362 = 0 after the PV pause, no 44365 = 1 before it; bs
// is 44361 as the logger shows it before.
func (r *bsRun) toOneClick(bs int) {
	r.t.Helper()
	r.until(44362, 0, 20, dead(false, bs))
	if r.wrote(44365, 1) {
		r.t.Fatalf("44365 = 1 before 44362: %v", r.writes())
	}
}

func TestOneClickUp(t *testing.T) {
	r := startOneClick(t, 60)
	r.toOneClick(0)
	for _, v := range []int{1, 2, 3, 4} {
		r.run(2, dead(false, v))
	}
	r.until(40197, 0, 6, live(4))
	if got := strings.Join(r.writes(), " "); got != "44362=0 40197=0" {
		t.Fatalf("writes %s", got)
	}
	if r.s.ctl.State() != WriteIsland {
		t.Fatalf("state %s", r.s.ctl.State())
	}
	// From here 40381 repeats 40392 (§5.2).
	r.step(live(4))
	want := tickAt(sec(r.at), live(4).vals).ESSPowerKw
	if c := r.s.writeCmd.Load(); c.ESSRefKw == nil || *c.ESSRefKw != *want || !c.ESSHold {
		t.Fatalf("the reference: %+v, want %v", c, *want)
	}
	msgs := eventMessages(t, r.s, EvIslandStep)
	for _, want := range []string{"перед чорним стартом 44361 = 0", "44361 = 4, напругу встановлено", "режим PCS VSG", "перетворювачі працюють", "на шині напруга 230 В"} {
		if !strings.Contains(msgs, want) {
			t.Errorf("journal misses %q", want)
		}
	}
}

// The value 44361 had before the write means nothing until it moves: an
// old 4 or 5 neither succeeds nor fails; the facts decide.
func TestOneClickOldStatusMeansNothing(t *testing.T) {
	for _, before := range []int{4, 5} {
		r := startOneClick(t, 60)
		r.toOneClick(before)
		r.run(10, dead(false, before))
		if r.s.ctl.State() != WriteIslandStart {
			t.Fatalf("44361 = %d before: %s", before, r.s.ctl.State())
		}
		r.until(40197, 0, 6, live(before))
		if r.s.ctl.State() != WriteIsland {
			t.Fatalf("44361 = %d before, the facts in: %s", before, r.s.ctl.State())
		}
	}
}

func TestOneClickFails(t *testing.T) {
	r := startOneClick(t, 60)
	r.toOneClick(4)
	n := len(r.jobs)
	r.run(2, dead(false, 1))
	r.run(1, dead(false, 5))
	r.until(44365, 0, 6, dead(false, 5))
	if exit := strings.Join(r.writes()[n:], " "); exit != "44360=0 40198=0 44365=0" {
		t.Fatalf("after 4 → 1 → 5: %s", exit)
	}
	if msg := eventCodes(t, r.s)[EvIslandFailed]; !strings.Contains(msg, "44361 = 5") {
		t.Fatalf("failure %q", msg)
	}
}

// Nothing moves: the failure at the twelfth minute, not sooner; VSG and
// running converters without the bus voltage are no island either.
func TestOneClickTimesOut(t *testing.T) {
	for name, rd := range map[string]busReading{
		"nothing":    dead(false, 0),
		"no voltage": func() busReading { x := live(4); x.busV = 0; return x }(),
	} {
		r := startOneClick(t, 60)
		r.toOneClick(0)
		r.run(11*60+50, rd)
		if r.s.ctl.State() != WriteIslandStart || r.wrote(44360, 0) {
			t.Fatalf("%s: gave up before 12 min: %s", name, r.s.ctl.State())
		}
		r.run(15, rd)
		msg := eventCodes(t, r.s)[EvIslandFailed]
		if !r.wrote(44360, 0) || !strings.Contains(msg, "за 12 хв після 44362") || !strings.Contains(msg, "50005") {
			t.Fatalf("%s: no failure at 12 min: %v, %q", name, r.writes(), msg)
		}
	}
}

func TestOneClickCancelled(t *testing.T) {
	r := startOneClick(t, 60)
	r.toOneClick(0)
	r.run(120, dead(false, 1))
	n := len(r.jobs)
	if res := r.s.onCommandRequest(context.Background(), sec(r.at), cmdRequest{id: ActIslandStop, by: "t"}); !res.OK {
		t.Fatal(res.Error)
	}
	r.run(1, dead(false, 1))
	r.until(44365, 0, 6, dead(false, 1))
	if exit := strings.Join(r.writes()[n:], " "); exit != "44360=0 40198=0 44365=0" {
		t.Fatalf("cancelled: %s", exit)
	}
}

func TestOneClickRefused(t *testing.T) {
	r := startOneClick(t, 60)
	r.refuse[CmdBSOneClick] = errors.New("modbus: exception '2' (illegal data address)")
	r.toOneClick(0)
	r.run(2, dead(false, 0))
	if msg := eventCodes(t, r.s)[EvIslandFailed]; !strings.Contains(msg, "44362 = 0: логер відповів помилкою") || !strings.Contains(msg, "exception '2'") {
		t.Fatalf("failure %q", msg)
	}
}

// offgrid.island_vsg_before_black_start: 44365 = 1, the pause, 44362 = 0;
// 44364 is not waited for between them.
func TestOneClickVSGFirst(t *testing.T) {
	r := startOneClick(t, 60)
	r.s.cfg.Offgrid.IslandVSGBeforeBlackStart = true
	r.until(44365, 1, 20, dead(false, 0))
	r.run(4, dead(false, 0))
	if r.wrote(44362, 0) {
		t.Fatalf("44362 before the pause: %v", r.writes())
	}
	r.until(44362, 0, 3, dead(false, 0))
	if got := strings.Join(r.writes(), " "); got != "44365=1 44362=0" {
		t.Fatalf("writes %s", got)
	}
}

// §5.2, «Як перевірити»: in the island 40381 gets 40392 — −120, then +80
// — on its period; 40392 stale for 6 s: no reference, an alarm, the
// island goes on.
func TestIslandReferencePower(t *testing.T) {
	r := startOneClick(t, 60)
	r.toOneClick(0)
	r.until(40197, 0, 8, live(4))
	ref := func(kw float64) busReading {
		x := live(4)
		x.vals["active_ess_power_kw"] = kw
		return x
	}
	for _, kw := range []float64{-120, 80} {
		r.step(ref(kw))
		want := *tickAt(testTS, ref(kw).vals).ESSPowerKw
		c := r.s.writeCmd.Load()
		if c.ESSRefKw == nil || *c.ESSRefKw != want {
			t.Fatalf("40392 %v: %+v", kw, c)
		}
		if v, ok := c.valueFor(regESSPower); !ok || v != want {
			t.Fatalf("40381 gets %v (%v), want %v", v, ok, want)
		}
		if _, ok := c.valueFor(regESSQ); ok {
			t.Fatal("40386 written in the island")
		}
	}
	// The writer repeats it no more often than the period.
	r.s.cfg.Offgrid.IslandPowerRefPeriod = time.Hour
	cur := *r.s.writeCmd.Load()
	cur.At = time.Now().UTC()
	r.s.writeCmd.Store(&cur)
	f := newFakeLogger()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	go r.s.runWriter(ctx, r.s.cfg.SmartLogger.Devices[1], regsFor(RoleESS), 20*time.Millisecond,
		func(context.Context, Device) (registerSession, error) { return f, nil }, nil)
	<-ctx.Done()
	cancel()
	time.Sleep(30 * time.Millisecond)
	if w := f.written(); len(w) != 1 || w[0] != 40381 {
		t.Fatalf("the writer wrote %v", w)
	}
	// 40392 not read for 6 s.
	stale := live(4)
	for i := 0; i < 6; i++ {
		r.at++
		r.s.lastEncombi.Store(&encombiReading{At: sec(r.at), DIBits: stale.bits, Alive: true, BusV: [3]float64{230, 230, 230}})
		tk := tickAt(sec(r.at), stale.vals)
		r.s.observeSupply(context.Background(), sec(r.at), &tk)
		r.s.lastTick.Store(&tk)
		r.s.stepWrite(context.Background(), sec(r.at), tk, nil)
	}
	if c := r.s.writeCmd.Load(); c.ESSRefKw != nil || r.s.ctl.State() != WriteIsland {
		t.Fatalf("stale 40392: %+v, %s", c, r.s.ctl.State())
	}
	if msg := eventCodes(t, r.s)[EvIslandAlarm]; !strings.Contains(msg, "40392 не оновлюється") {
		t.Fatalf("alarm %q", msg)
	}
}

// §5.2: in the island the PV ceiling rises 2 kW a second and falls at
// once.
func TestIslandPVCeilingRamps(t *testing.T) {
	r := startOneClick(t, 60)
	r.toOneClick(0)
	r.until(40197, 0, 8, live(4))
	sunny := func(soc, pv, ess float64) busReading {
		x := live(4)
		x.vals["soc_percent"], x.vals["active_pv_power_kw"], x.vals["active_ess_power_kw"] = soc, pv, ess
		return x
	}
	var ceilings []float64
	for i := 0; i < 10; i++ {
		r.step(sunny(60, 20, 30))
		ceilings = append(ceilings, r.s.writeCmd.Load().PVLimitKw)
	}
	for i := 1; i < len(ceilings); i++ {
		if ceilings[i]-ceilings[i-1] != 2 {
			t.Fatalf("not 2 kW a second: %v", ceilings)
		}
	}
	// 89 %, the load 5 kW: the ceiling down to the load at once.
	r.step(sunny(89, 20, -15))
	if c := r.s.writeCmd.Load().PVLimitKw; c != 5 {
		t.Fatalf("at 89 %%: %v after %v", c, ceilings[len(ceilings)-1])
	}
}

// A refused reference is no write fault: writing and the island go on
// (§5.2). The first refusal is info; the alarm is three in a row (§8.3
// п.1, TestIslandReferenceRetriesBeforeTheAlarm).
func TestIslandReferenceRefusedIsNoWriteFault(t *testing.T) {
	s := writeService(t, zeCfg(t))
	enableForTest(t, s)
	v := -50.0
	s.writeCmd.Store(&WriteCommand{At: time.Now().UTC(), State: WriteIsland, ESSHold: true, ESSRefKw: &v})
	f := newFakeLogger()
	f.addrErr[40381] = errors.New("modbus: exception '4'")
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	s.runWriter(ctx, s.cfg.SmartLogger.Devices[1], regsFor(RoleESS), 20*time.Millisecond,
		func(context.Context, Device) (registerSession, error) { return f, nil }, nil)
	cancel()
	select {
	case wf := <-s.writeFaults:
		t.Fatalf("write fault %+v", wf)
	default:
	}
	select {
	case ev := <-s.events:
		if ev.Code != EvIslandStep || ev.Severity != SevInfo || !strings.Contains(ev.Message, "40381 = -50.0") {
			t.Fatalf("event %+v", ev)
		}
	default:
		t.Fatal("no event")
	}
}

// Outside the island 40381 is a setpoint: no reference is repeated on the
// grid or with the generator (§5.2).
func TestNoReferenceOutsideTheIsland(t *testing.T) {
	cfg := zeCfg(t)
	c := NewController(cfg.Control.Write).WithOffgrid(cfg.Offgrid)
	c.Start(testTS)
	ref := 77.0
	for i, mode := range []SupplyMode{SupplyGrid, SupplyGrid, SupplyGenerator} {
		st := SupplyState{Mode: mode, Switch: SwitchPQ}
		cmd, _ := c.Step(ControlInputs{Now: sec(i), Tick: tickAt(sec(i), essRunning()), ExportCapKw: 850, ImportLimitKw: 1700,
			Supply: &st, Avail: availabilityFor(st), IslandRefKw: &ref})
		if cmd.ESSRefKw != nil {
			t.Fatalf("%s: %+v", mode, cmd)
		}
	}
}

// eventMessages joins the messages of one event code.
func eventMessages(t *testing.T, s *Service, code string) string {
	t.Helper()
	evs, err := s.bb.PendingEvents(context.Background(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, d := range evs.Docs {
		if strings.Contains(string(d), `"code":"`+code+`"`) {
			out = append(out, string(d))
		}
	}
	return strings.Join(out, "\n")
}
