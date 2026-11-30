package edge

import (
	"context"
	"strings"
	"testing"
)

const bitsGridOff = bitsGridPQ &^ (1 << diPQ) // the switch in OFF

// offgrid §4.3 rule 7, «Як перевірити»: the grid, PQ, the battery
// running → the switch in OFF → after 5 s 40198, 40540 = 1, the sun left
// running; → PQ → the battery stays stopped, «Пуск УЗЕ» open.
func TestSwitchOffStopsTheBattery(t *testing.T) {
	s := offgridService(t)
	enableForTest(t, s)
	ctx := context.Background()
	run := merge(essRunning(), map[string]float64{"active_pv_power_kw": 40})
	stopped := merge(essStopped(), map[string]float64{"active_pv_power_kw": 40})
	d := func() *Decision { return &Decision{PBessVirtualKw: 150, ReasonCode: "test"} }
	for i := 0; i < 3; i++ {
		s.stepWrite(ctx, sec(i), supplyTick(s, sec(i), bitsGridPQ, 228, essStopped()), d())
		drainJobs(s)
	}
	s.onCommandResult(ctx, cmdResult{id: CmdPCSPQ, at: sec(2)})
	press(t, s, sec(2), CmdESSStart)
	for i := 3; i < 13; i++ {
		s.stepWrite(ctx, sec(i), supplyTick(s, sec(i), bitsGridPQ, 228, run), d())
	}
	if st := s.ctl.State(); st != WriteRun && st != WriteHold {
		t.Fatalf("running: %s", st)
	}

	var jobs []oneShotJob
	for i := 13; i < 17; i++ {
		s.stepWrite(ctx, sec(i), supplyTick(s, sec(i), bitsGridOff, 228, run), d())
		jobs = append(jobs, drainJobs(s)...)
		if c := s.writeCmd.Load(); c.ESSKw != 0 {
			t.Fatalf("OFF, %d s: 40381 = %v", i-13, c.ESSKw)
		}
	}
	if len(jobs) != 0 {
		t.Fatalf("stopped before 5 s: %+v", jobs)
	}
	for i := 17; i < 20; i++ {
		s.stepWrite(ctx, sec(i), supplyTick(s, sec(i), bitsGridOff, 228, run), d())
		jobs = append(jobs, drainJobs(s)...)
	}
	if len(jobs) != 1 || jobs[0].addr != 40198 {
		t.Fatalf("after 5 s in OFF: %+v", jobs)
	}
	s.onCommandResult(ctx, cmdResult{id: jobs[0].id, at: sec(19)})
	for i := 20; i < 24; i++ {
		s.stepWrite(ctx, sec(i), supplyTick(s, sec(i), bitsGridOff, 228, stopped), d())
		if j := drainJobs(s); len(j) != 0 {
			t.Fatalf("in OFF, stopped: %+v", j)
		}
	}
	if !s.gate.Enabled() {
		t.Fatal("writing went off")
	}
	if s.ctl.State() != WriteAwaitStart {
		t.Fatalf("after the stop: %s (%s) — no latched stop", s.ctl.State(), s.ctl.Reason())
	}
	if msg := eventCodes(t, s)[EvSwitchOffStop]; !strings.Contains(msg, "УЗЕ зупинена: перемикач в OFF") {
		t.Fatalf("journal %q", msg)
	}
	if b := s.avail.Button(CmdESSStart); b.OK || b.Reason != "перемикач в OFF" {
		t.Fatalf("«Пуск УЗЕ» in OFF: %+v", b)
	}
	if !s.avail.Button(CmdPVStop).OK {
		t.Fatal("the sun's buttons closed in OFF")
	}

	// Back in PQ: nothing starts by itself, «Пуск УЗЕ» opens.
	for i := 24; i < 40; i++ {
		s.stepWrite(ctx, sec(i), supplyTick(s, sec(i), bitsGridPQ, 228, stopped), d())
		if j := drainJobs(s); len(j) != 0 {
			t.Fatalf("back in PQ: %+v", j)
		}
	}
	if !s.avail.Button(CmdESSStart).OK || !s.gate.Enabled() {
		t.Fatalf("«Пуск УЗЕ» in PQ: %+v", s.avail.Button(CmdESSStart))
	}
	// A person starts it: taken, and the plan goes on.
	press(t, s, sec(40), CmdESSStart)
	for i := 41; i < 50; i++ {
		s.stepWrite(ctx, sec(i), supplyTick(s, sec(i), bitsGridPQ, 228, run), d())
	}
	if st := s.ctl.State(); st != WriteHold && st != WriteRun {
		t.Fatalf("after the new start: %s (%s)", st, s.ctl.Reason())
	}
}

// OFF for less than the hold, or in another power mode: no stop.
func TestSwitchOffNeedsTheGridAndTheHold(t *testing.T) {
	s := offgridService(t)
	enableForTest(t, s)
	ctx := context.Background()
	run := essRunning()
	for i := 0; i < 3; i++ {
		s.stepWrite(ctx, sec(i), supplyTick(s, sec(i), bitsGridPQ, 228, essStopped()), nil)
		drainJobs(s)
	}
	s.onCommandResult(ctx, cmdResult{id: CmdPCSPQ, at: sec(2)})
	press(t, s, sec(2), CmdESSStart)
	at := 3
	step := func(bits uint16) []oneShotJob {
		s.stepWrite(ctx, sec(at), supplyTick(s, sec(at), bits, 228, run), nil)
		at++
		return drainJobs(s)
	}
	for i := 0; i < 10; i++ {
		step(bitsGridPQ)
	}
	for k := 0; k < 3; k++ {
		for i := 0; i < 3; i++ {
			if j := step(bitsGridOff); len(j) != 0 {
				t.Fatalf("OFF for 3 s: %+v", j)
			}
		}
		step(bitsGridPQ)
	}
}
