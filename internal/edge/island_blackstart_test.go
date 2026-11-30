package edge

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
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
// 44360 = 2 in that order, no 40199, the island, 44376 = 1.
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
	r.until(44376, 1, 5, live(bsVoltageSet))
	got := strings.Join(r.writes(), " ")
	if !strings.HasPrefix(got, "44365=1 44360=3 44360=2") || r.wrote(40199, 0) || !r.wrote(40197, 0) {
		t.Fatalf("writes %s", got)
	}
	if r.s.ctl.State() != WriteIsland || r.s.bsReads.Load() {
		t.Fatalf("state %s, 44361 still read %v", r.s.ctl.State(), r.s.bsReads.Load())
	}
	codes := eventCodes(t, r.s)
	if !strings.Contains(codes[EvIslandUp], "острів зібрано") {
		t.Fatalf("events %v", codes)
	}
	// The exit (§5.3) writes no 44360, and 44376 = 0 after it.
	n := len(r.jobs)
	r.s.islandExit(context.Background(), sec(r.at), tickAt(sec(r.at), live(bsVoltageSet).vals), "тест")
	for _, j := range drainJobs(r.s) {
		r.jobs = append(r.jobs, j)
		r.s.onCommandResult(context.Background(), cmdResult{id: j.id, at: sec(r.at)})
	}
	r.run(1, dead(true, 0))
	r.run(2, dead(false, 0))
	exit := strings.Join(r.writes()[n:], " ")
	if exit != "40198=0 44365=0 44376=0" {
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
// from 50005; not the island, no 44376.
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
	if r.wrote(44376, 1) || r.s.ctl.State() == WriteIsland {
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

// offgrid.island_black_start: false — order А: no 44360, 44361 not read.
func TestBlackStartOff(t *testing.T) {
	s := islandService(t, true)
	orderA := false
	s.cfg.Offgrid.IslandBlackStart = &orderA
	r := startBS(t, s, 60)
	r.toVSG()
	r.until(40199, 0, 10, dead(true, -1))
	if r.wrote(44360, 3) || r.wrote(44360, 1) || r.s.bsReads.Load() {
		t.Fatalf("order А: writes %v, 44361 read %v", r.writes(), r.s.bsReads.Load())
	}
}

// The writer takes order Б's writes only from the entry's own commands,
// only their values, only with the island's registers allowed.
func TestOrderBWritesGuarded(t *testing.T) {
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
	}{{CmdBSQuick, 44360, 3}, {CmdBSNormal, 44360, 1}, {CmdBSVoltage, 44360, 2}, {CmdBSOff, 44360, 0}, {CmdOffgridOn, 44376, 1}, {CmdOffgridOff, 44376, 0}} {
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
		{CmdOffgridOn, RolePV, 44376, 1}, {CmdOffgridOn, RoleESS, 44376, 3}, {CmdESSStart, RoleESS, 44376, 0},
	} {
		if err := s.guardedWriteSingle(ctx, f, c.role, c.id, c.addr, c.value); !errors.Is(err, errNotWritable) {
			t.Fatalf("%s %s %d = %d: %v", c.id, c.role, c.addr, c.value, err)
		}
	}
	orderA := false
	s.cfg.Offgrid.IslandBlackStart = &orderA
	if err := s.guardedWriteSingle(ctx, f, RoleESS, CmdBSQuick, 44360, 3); !errors.Is(err, errNotWritable) {
		t.Fatalf("44360 with order А: %v", err)
	}
	for _, id := range []string{CmdBSQuick, CmdBSNormal, CmdBSVoltage, CmdBSOff, CmdOffgridOn, CmdOffgridOff} {
		if r := s.onCommandRequest(ctx, testTS, cmdRequest{id: id, by: "t"}); r.OK {
			t.Fatalf("%s pressed directly", id)
		}
	}
}

// §5.1 after 30.11: the black start by one command. The table «Як
// перевірити на імітації логера УЗЕ (one_click)».
func startOneClick(t *testing.T, at int) *bsRun {
	t.Helper()
	r := startBS(t, islandService(t, true), at)
	r.s.cfg.Offgrid.IslandBlackStartMode = BlackStartOneClick
	return r
}

// toOneClick: 44365 = 1, then — with 44364 still 0 — 44362 = 0 after the
// pause; bs is 44361 as the logger shows it before.
func (r *bsRun) toOneClick(bs int) {
	r.t.Helper()
	r.until(44365, 1, 20, dead(false, bs))
	r.until(44362, 0, 8, dead(false, bs))
}

func TestOneClickUp(t *testing.T) {
	r := startOneClick(t, 60)
	r.toOneClick(0)
	for _, v := range []int{1, 2, 3, 4} {
		r.run(2, dead(false, v))
	}
	r.until(44376, 1, 6, live(4))
	if got := strings.Join(r.writes(), " "); !strings.HasPrefix(got, "44365=1 44362=0") || r.wrote(40199, 0) || r.wrote(44360, 3) || r.wrote(44360, 1) {
		t.Fatalf("writes %s", got)
	}
	if r.s.ctl.State() != WriteIsland {
		t.Fatalf("state %s", r.s.ctl.State())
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
		r.until(44376, 1, 6, live(before))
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

// Nothing moves: the failure at the fifth minute, not sooner; VSG and
// running converters without the bus voltage are no island either.
func TestOneClickTimesOut(t *testing.T) {
	for name, rd := range map[string]busReading{
		"nothing":    dead(false, 0),
		"no voltage": func() busReading { x := live(4); x.busV = 0; return x }(),
	} {
		r := startOneClick(t, 60)
		r.toOneClick(0)
		r.run(4*60+50, rd)
		if r.s.ctl.State() != WriteIslandStart || r.wrote(44360, 0) {
			t.Fatalf("%s: gave up before 5 min: %s", name, r.s.ctl.State())
		}
		r.run(15, rd)
		if !r.wrote(44360, 0) || !strings.Contains(eventCodes(t, r.s)[EvIslandFailed], "за 5 хв після 44362") {
			t.Fatalf("%s: no failure at 5 min: %v", name, r.writes())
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
