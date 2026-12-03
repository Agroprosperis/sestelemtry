package edge

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// autoService is a session on the grid with offgrid §4.3 rule 8 on.
func autoService(t *testing.T, on bool) *Service {
	t.Helper()
	s := offgridService(t)
	s.cfg.Offgrid.SwitchTransitionsEnabled = on
	enableForTest(t, s)
	return s
}

// autoRun feeds seconds [from, to) of one picture; the edge's PQ is
// answered, every other one-shot is returned with its second.
func autoRun(t *testing.T, s *Service, from, to int, bits uint16, busV float64, vals map[string]float64) (jobs []oneShotJob, at []int) {
	t.Helper()
	ctx := context.Background()
	for i := from; i < to; i++ {
		s.stepWrite(ctx, sec(i), supplyTick(s, sec(i), bits, busV, vals), &Decision{PBessVirtualKw: 150, ReasonCode: "test"})
		for _, j := range drainJobs(s) {
			if j.id == CmdPCSPQ {
				s.onCommandResult(ctx, cmdResult{id: j.id, at: sec(i)})
				continue
			}
			jobs, at = append(jobs, j), append(at, i)
		}
	}
	return jobs, at
}

// §4.3 rule 8, «Мережа, PQ»: the grid stable 60 s and the battery
// stopped — «Пуск УЗЕ» by itself, once, with the reason in the journal;
// with the parameter off nothing starts.
func TestSwitchStartsTheBatteryOnTheGrid(t *testing.T) {
	off := autoService(t, false)
	if jobs, _ := autoRun(t, off, 0, 90, bitsGridPQ, 228, essStopped()); len(jobs) != 0 {
		t.Fatalf("parameter off: %+v", jobs)
	}

	s := autoService(t, true)
	jobs, at := autoRun(t, s, 0, 63, bitsGridPQ, 228, essStopped())
	if len(jobs) != 1 || jobs[0].addr != 40199 || at[0] < 60 {
		t.Fatalf("start: %+v at %v", jobs, at)
	}
	if again, _ := autoRun(t, s, 63, 66, bitsGridPQ, 228, essStopped()); len(again) != 0 {
		t.Fatalf("a second start: %+v", again)
	}
	if ev := strings.Join(eventsOf(t, s, EvSwitchAuto), "; "); !strings.Contains(ev, "пуск УЗЕ: перемикач у PQ, напруга на вводі 60 с") {
		t.Fatalf("journal: %q", ev)
	}
	if !strings.Contains(eventCodes(t, s)[EvCmdSent], autoBy) {
		t.Fatalf("the command is not the switch's: %q", eventCodes(t, s)[EvCmdSent])
	}
	s.onCommandResult(context.Background(), cmdResult{id: CmdESSStart, at: sec(66)})
	autoRun(t, s, 66, 76, bitsGridPQ, 228, essRunning())
	if st := s.ctl.State(); st != WriteHold && st != WriteRun {
		t.Fatalf("after the start: %s (%s)", st, s.ctl.Reason())
	}
}

// While the grid has been back less than 60 s the console says how long.
func TestSwitchStartWaitsForAStableGrid(t *testing.T) {
	s := autoService(t, true)
	autoRun(t, s, 0, 20, bitsGridPQ, 228, essStopped())
	if !strings.Contains(s.sess.autoNote, "напруга на вводі") || !strings.Contains(s.sess.autoNote, "із 60") {
		t.Fatalf("note: %q", s.sess.autoNote)
	}
	// A flicker of the grid starts the minute anew.
	autoRun(t, s, 20, 24, bitsBlackoutPQ, 0, essStopped())
	if jobs, at := autoRun(t, s, 24, 70, bitsGridPQ, 228, essStopped()); len(jobs) != 0 {
		t.Fatalf("started before the grid held 60 s again: %+v at %v", jobs, at)
	}
}

// Answer of 03.12.2026: the minute counts from the voltage on the
// incomer relay, as «Мережа на вводі є» does — held before the incomer
// is closed, the battery starts as soon as the grid is on the bus.
func TestSwitchStartCountsFromTheIncomerVoltage(t *testing.T) {
	const bitsVoltageOnly = bitsGridPQ &^ (1 << diT1) // РН1, РН2 live, 1QF open
	s := autoService(t, true)
	if jobs, _ := autoRun(t, s, 0, 70, bitsVoltageOnly, 0, essStopped()); len(jobs) != 0 {
		t.Fatalf("before the incomer: %+v", jobs)
	}
	jobs, at := autoRun(t, s, 70, 85, bitsGridPQ, 228, essStopped())
	if len(jobs) != 1 || jobs[0].addr != 40199 || at[0] >= 80 {
		t.Fatalf("start: %+v at %v, want soon after the incomer closed at 70", jobs, at)
	}
}

// «Зупинка УЗЕ» from the console on the grid and PQ: the battery stays
// stopped and does not start by itself until the switch has passed OFF;
// then it does, and the journal says so.
func TestSwitchHoldsAConsoleStopUntilOFF(t *testing.T) {
	s := autoService(t, true)
	autoRun(t, s, 0, 62, bitsGridPQ, 228, essStopped())
	s.onCommandResult(context.Background(), cmdResult{id: CmdESSStart, at: sec(62)})
	autoRun(t, s, 62, 75, bitsGridPQ, 228, essRunning())
	press(t, s, sec(75), CmdESSStop)
	s.onCommandResult(context.Background(), cmdResult{id: CmdESSStop, at: sec(75)})
	if jobs, _ := autoRun(t, s, 76, 200, bitsGridPQ, 228, essStopped()); len(jobs) != 0 {
		t.Fatalf("started after the console's stop: %+v", jobs)
	}
	if !strings.Contains(s.sess.autoNote, "автопуск не виконано") || !strings.Contains(s.sess.autoNote, "поставте перемикач в OFF на кілька секунд і поверніть, або натисніть „Пуск“") {
		t.Fatalf("note: %q", s.sess.autoNote)
	}
	if a := s.availabilityNow(sec(200), *s.lastTick.Load()); a.AutoNote != s.sess.autoNote {
		t.Fatalf("console: %q", a.AutoNote)
	}
	if jobs, _ := autoRun(t, s, 200, 208, bitsGridOff, 228, essStopped()); len(jobs) != 0 {
		t.Fatalf("in OFF: %+v", jobs)
	}
	jobs, _ := autoRun(t, s, 208, 215, bitsGridPQ, 228, essStopped())
	if len(jobs) != 1 || jobs[0].addr != 40199 {
		t.Fatalf("back in PQ: %+v", jobs)
	}
	if ev := strings.Join(eventsOf(t, s, EvSwitchAuto), "; "); !strings.Contains(ev, "зупинку знято: перемикач пройшов через OFF") {
		t.Fatalf("journal: %q", ev)
	}
}

// «Мережа, VSG»: a running battery stops as in OFF; with the parameter
// off VSG on the grid stops nothing.
func TestSwitchVSGOnTheGridStopsTheBattery(t *testing.T) {
	for _, on := range []bool{false, true} {
		s := autoService(t, on)
		autoRun(t, s, 0, 62, bitsGridPQ, 228, essStopped())
		if !on {
			press(t, s, sec(62), CmdESSStart)
		}
		s.onCommandResult(context.Background(), cmdResult{id: CmdESSStart, at: sec(62)})
		autoRun(t, s, 62, 75, bitsGridPQ, 228, essRunning())
		jobs, _ := autoRun(t, s, 75, 85, bitsGridVSG, 228, essRunning())
		stopped := len(jobs) == 1 && jobs[0].addr == 40198
		if stopped != on {
			t.Fatalf("parameter %v, VSG on the grid: %+v", on, jobs)
		}
		if on && !strings.Contains(eventCodes(t, s)[EvCmdSent], "перемикач в VSG") {
			t.Fatalf("journal: %q", eventCodes(t, s)[EvCmdSent])
		}
	}
}

// «Знеструмлено, VSG»: the bus dead and the switch in VSG for 5 s —
// «Пуск острова» by itself, one attempt per placing in VSG.
func TestSwitchStartsTheIsland(t *testing.T) {
	s := islandService(t, true)
	s.cfg.Offgrid.SwitchTransitionsEnabled = true
	ctx := context.Background()
	s.stepWrite(ctx, sec(12), supplyTick(s, sec(12), bitsIsland, 0, stopped60()), nil)
	if st := s.ctl.State(); st != WriteIslandStart {
		t.Fatalf("after VSG and a dead bus: %s (%s), note %q", st, s.ctl.Reason(), s.sess.autoNote)
	}
	if ev := strings.Join(eventsOf(t, s, EvSwitchAuto), "; "); !strings.Contains(ev, "пуск острова: перемикач у VSG, шина знеструмлена 5 с") {
		t.Fatalf("journal: %q", ev)
	}
	if !s.sess.autoDone[autoIsland] {
		t.Fatal("the attempt is not remembered")
	}
	// The island fails and ends: the switch still in VSG starts no second
	// one, though the retry wait is long over.
	s.cfg.Offgrid.IslandRetryAfter = time.Second
	s.islandFail(ctx, sec(13), *s.lastTick.Load(), "тест")
	s.islandDone(ctx, sec(13), "")
	if st := s.ctl.State(); st != WriteModeStop {
		t.Fatalf("after the island: %s", st)
	}
	for i := 14; i < 60; i++ {
		s.stepWrite(ctx, sec(i), supplyTick(s, sec(i), bitsIsland, 0, stopped60()), nil)
		if st := s.ctl.State(); st == WriteIslandStart {
			t.Fatalf("a second attempt at %d s", i)
		}
		drainJobs(s)
	}
	// Through OFF and back to VSG: armed again.
	for i := 60; i < 66; i++ {
		s.stepWrite(ctx, sec(i), supplyTick(s, sec(i), bitsBlackoutPQ&^(1<<diPQ), 0, stopped60()), nil)
	}
	if s.sess.autoDone[autoIsland] {
		t.Fatal("OFF did not arm the island again")
	}
}

// Without fresh Encombi data nothing starts, and the console says why.
func TestSwitchNeedsFreshData(t *testing.T) {
	s := autoService(t, true)
	autoRun(t, s, 0, 70, bitsGridPQ, 228, essStopped())
	if !s.sess.autoDone[autoGrid] {
		t.Fatal("setup: no start")
	}
	s2 := autoService(t, true)
	autoRun(t, s2, 0, 30, bitsGridPQ, 228, essStopped())
	ctx := context.Background()
	for i := 30; i < 100; i++ {
		tk := tickAt(sec(i), essStopped())
		s2.observeSupply(ctx, sec(i), &tk)
		s2.lastTick.Store(&tk)
		s2.stepWrite(ctx, sec(i), tk, nil)
		for _, j := range drainJobs(s2) {
			if j.id != CmdPCSPQ {
				t.Fatalf("started on stale data: %+v", j)
			}
		}
	}
	if !strings.Contains(s2.sess.autoNote, "дані Encombi старші за 5 с") {
		t.Fatalf("note: %q", s2.sess.autoNote)
	}
}

// «Генератор, PQ»: the generator stable 60 s — «Пуск УЗЕ з генератором»
// and «Пуск СЕС»; «Генератор, OFF» for 5 s stops the battery, writing
// stays on.
func TestSwitchOnTheGenerator(t *testing.T) {
	s := offgridService(t)
	s.cfg.Offgrid.GeneratorEnabled = true
	s.cfg.Offgrid.SwitchTransitionsEnabled = true
	enableForTest(t, s)
	ctx := context.Background()
	stopped := merge(essStopped(), map[string]float64{"soc_percent": 60, "active_pv_power_kw": 0})
	running := merge(essRunning(), map[string]float64{"soc_percent": 60, "active_pv_power_kw": 0})
	vals := stopped
	var ess, pv []int
	for i := 0; i < 90; i++ {
		s.stepWrite(ctx, sec(i), supplyTick(s, sec(i), bitsGenPQ, 231, vals), nil)
		for _, j := range drainJobs(s) {
			s.onCommandResult(ctx, cmdResult{id: j.id, at: sec(i)})
			switch j.id {
			case CmdGenESSStart, CmdESSStart:
				ess, vals = append(ess, i), running
			case CmdPVStart:
				pv = append(pv, i)
			}
		}
	}
	if len(ess) != 1 || ess[0] < 60 || len(pv) != 1 || pv[0] < ess[0] {
		t.Fatalf("generator starts: battery %v, sun %v; note %q, state %s (%s)", ess, pv, s.sess.autoNote, s.ctl.State(), s.ctl.Reason())
	}
	ev := strings.Join(eventsOf(t, s, EvSwitchAuto), "; ")
	if !strings.Contains(ev, "пуск УЗЕ з генератором: перемикач у PQ") || !strings.Contains(ev, "пуск СЕС з генератором") {
		t.Fatalf("journal: %q", ev)
	}

	for i := 90; i < 100; i++ {
		s.stepWrite(ctx, sec(i), supplyTick(s, sec(i), bitsGenPQ, 231, running), nil)
		drainJobs(s)
	}
	if s.ctl.State() != WriteGenRun {
		t.Fatalf("running with the generator: %s (%s)", s.ctl.State(), s.ctl.Reason())
	}
	const bitsGenOff = bitsGenPQ &^ (1 << diPQ)
	var stops []int
	for i := 100; i < 110; i++ {
		s.stepWrite(ctx, sec(i), supplyTick(s, sec(i), bitsGenOff, 231, running), nil)
		for _, j := range drainJobs(s) {
			if j.addr == 40198 {
				stops = append(stops, i)
			}
		}
	}
	if len(stops) != 1 || stops[0] < 104 || s.ctl.State() != WriteModeStop || !s.gate.Enabled() {
		t.Fatalf("OFF on the generator: stops %v, %s (%s)", stops, s.ctl.State(), s.ctl.Reason())
	}
}

// Writing off: the switch starts nothing.
func TestSwitchNothingWithWritingOff(t *testing.T) {
	s := offgridService(t)
	s.cfg.Offgrid.SwitchTransitionsEnabled = true
	for i := 0; i < 90; i++ {
		tk := supplyTick(s, sec(i), bitsGridPQ, 228, essStopped())
		s.publishSupply(tk)
		s.switchAuto(context.Background(), sec(i), tk)
		if j := drainJobs(s); len(j) != 0 {
			t.Fatalf("writing off: %+v", j)
		}
	}
}

// A start the logger did not take: no second one by itself, and the
// console says so and what to do.
func TestSwitchStartFailedSaysWhatToDo(t *testing.T) {
	s := autoService(t, true)
	autoRun(t, s, 0, 62, bitsGridPQ, 228, essStopped())
	s.onCommandResult(context.Background(), cmdResult{id: CmdESSStart, at: sec(62), err: errors.New("timeout")})
	if jobs, _ := autoRun(t, s, 62, 120, bitsGridPQ, 228, essStopped()); len(jobs) != 0 {
		t.Fatalf("started again: %+v", jobs)
	}
	if !strings.Contains(s.sess.autoNote, "автопуск УЗЕ не виконано") || !strings.Contains(s.sess.autoNote, "натисніть „Пуск“ або поставте перемикач в OFF на кілька секунд і поверніть") {
		t.Fatalf("note: %q", s.sess.autoNote)
	}
}

// «Зупинка УЗЕ» from the console holds through the grid's flicker: the
// latched stop goes with the grid, the hold stays until OFF or a start
// from the console.
func TestSwitchHoldOutlivesTheGridsFlicker(t *testing.T) {
	s := autoService(t, true)
	autoRun(t, s, 0, 62, bitsGridPQ, 228, essStopped())
	s.onCommandResult(context.Background(), cmdResult{id: CmdESSStart, at: sec(62)})
	autoRun(t, s, 62, 75, bitsGridPQ, 228, essRunning())
	press(t, s, sec(75), CmdESSStop)
	s.onCommandResult(context.Background(), cmdResult{id: CmdESSStop, at: sec(75)})
	autoRun(t, s, 76, 80, bitsGridPQ, 228, essStopped())
	autoRun(t, s, 80, 90, bitsBlackoutPQ, 0, essStopped())
	if jobs, _ := autoRun(t, s, 90, 200, bitsGridPQ, 228, essStopped()); len(jobs) != 0 {
		t.Fatalf("started after the console's stop and the grid's return: %+v", jobs)
	}
	if s.ctl.State() != WriteAwaitStart || !strings.Contains(s.sess.autoNote, "зупинено кнопкою «Зупинка УЗЕ» (t)") {
		t.Fatalf("%s, note %q", s.ctl.State(), s.sess.autoNote)
	}
	press(t, s, sec(200), CmdESSStart)
	if s.sess.autoHeld != "" {
		t.Fatalf("a start from the console left the hold: %q", s.sess.autoHeld)
	}
}

// The island waits for the bus dead 5 s, though the switch sat in VSG
// before the grid went.
func TestSwitchIslandWaitsForTheDeadBus(t *testing.T) {
	s := offgridService(t)
	s.cfg.Offgrid.IslandActionsEnabled = true
	s.cfg.Offgrid.SwitchTransitionsEnabled = true
	enableForTest(t, s)
	ctx := context.Background()
	for i := 0; i < 20; i++ {
		s.stepWrite(ctx, sec(i), supplyTick(s, sec(i), bitsGridVSG, 228, stopped60()), nil)
		drainJobs(s)
		s.onCommandResult(ctx, cmdResult{id: CmdPCSPQ, at: sec(i)})
	}
	started := -1
	for i := 20; i < 40 && started < 0; i++ {
		s.stepWrite(ctx, sec(i), supplyTick(s, sec(i), bitsIsland, 0, stopped60()), nil)
		drainJobs(s)
		if s.ctl.State() == WriteIslandStart {
			started = i
		}
	}
	since := s.supplyNow.ModeSince
	if started < 0 || sec(started).Sub(since) < s.cfg.Offgrid.IslandSwitchHold {
		t.Fatalf("island started at %d s, the bus dead since %s: note %q", started, since.Sub(sec(0)), s.sess.autoNote)
	}
}

// WRITE_STOP: «Пуск УЗЕ» lifts the latched stop only with the switch's
// transitions on; a second latched stop then sends 40198 again.
func TestSwitchStartButtonLiftsAProtectionStop(t *testing.T) {
	ctx := context.Background()
	for _, on := range []bool{false, true} {
		s := autoService(t, on)
		autoRun(t, s, 0, 62, bitsGridPQ, 228, essStopped())
		if !on {
			press(t, s, sec(62), CmdESSStart)
		}
		s.onCommandResult(ctx, cmdResult{id: CmdESSStart, at: sec(62)})
		autoRun(t, s, 62, 75, bitsGridPQ, 228, essRunning())
		latch := func(at int) {
			t.Helper()
			if _, ok := s.ctl.Stop(sec(at), "УЗЕ не виконує команду (тест)", true); !ok {
				t.Fatalf("parameter %v: no latch at %d s: %s", on, at, s.ctl.State())
			}
			jobs, _ := autoRun(t, s, at, at+3, bitsGridPQ, 228, essRunning())
			if len(jobs) != 1 || jobs[0].addr != 40198 {
				t.Fatalf("parameter %v: the latched stop at %d s sent %+v", on, at, jobs)
			}
			s.onCommandResult(ctx, cmdResult{id: CmdESSStop, at: sec(at + 3)})
		}
		latch(75)
		if jobs, _ := autoRun(t, s, 78, 140, bitsGridPQ, 228, essStopped()); len(jobs) != 0 {
			t.Fatalf("parameter %v: started in a latched stop: %+v", on, jobs)
		}
		if got := s.writeHealth().StartLiftsStop; got != on {
			t.Fatalf("parameter %v: start_lifts_stop %v", on, got)
		}
		// Answer of 03.12.2026: the card says when it stopped.
		if at := s.writeHealth().StoppedAt; at == nil || !at.Equal(sec(75)) {
			t.Fatalf("parameter %v: stopped_at %v, want %v", on, at, sec(75))
		}
		r := s.onCommandRequest(ctx, sec(140), cmdRequest{id: CmdESSStart, by: "t"})
		if !on {
			if r.OK || !strings.Contains(r.Error, "повторний пуск не надсилається") {
				t.Fatalf("parameter off: %+v", r)
			}
			continue
		}
		if !r.OK || s.ctl.State() != WriteAwaitStart {
			t.Fatalf("«Пуск УЗЕ» in a latched stop: %+v, %s", r, s.ctl.State())
		}
		if ev := strings.Join(eventsOf(t, s, EvSwitchAuto), "; "); !strings.Contains(ev, "зупинку знято: «Пуск УЗЕ» (t)") {
			t.Fatalf("journal: %q", ev)
		}
		drainJobs(s)
		s.onCommandResult(ctx, cmdResult{id: CmdESSStart, at: sec(140)})
		autoRun(t, s, 141, 150, bitsGridPQ, 228, essRunning())
		if st := s.ctl.State(); st != WriteHold && st != WriteRun {
			t.Fatalf("after the start: %s (%s)", st, s.ctl.Reason())
		}
		latch(150)
	}
}
