package edge

// The island, the permission to go below its floor and the power mode,
// each rule by its own case (docs/reports/edge_refactoring_plan_2026-11.md,
// stage 0). Every case here fails on a deliberate defect of
// scripts/edge_mutation that the tests let through before.

import (
	"context"
	"strings"
	"testing"
	"time"
)

// Readings with a breaker closed onto the island's bus.
func withBits(rd busReading, bits uint16) busReading {
	rd.bits |= bits
	return rd
}

// islandUp brings a one-command island up.
func islandUp(t *testing.T) *bsRun {
	t.Helper()
	r := startOneClick(t, 60)
	r.toOneClick(0)
	r.until(40197, 0, 8, live(4))
	if r.s.ctl.State() != WriteIsland {
		t.Fatalf("setup: %s", r.s.ctl.State())
	}
	return r
}

// §4.4: «Пуск острова» only with both incomers open.
func TestIslandStartNeedsBothIncomersOpen(t *testing.T) {
	for _, in := range []int{diT1, diT2} {
		s := islandService(t, true)
		for i := 12; i < 15; i++ {
			s.stepWrite(context.Background(), sec(i), supplyTick(s, sec(i), bitsBlackoutVS|1<<in, 0, stopped60()), nil)
		}
		r := s.onCommandRequest(context.Background(), sec(15), cmdRequest{id: ActIslandStart, by: "t"})
		if r.OK || !strings.Contains(r.Error, "вимикачі вводів") {
			t.Fatalf("input %d closed: %+v", in, r)
		}
	}
}

// §5.3: the island stops when either incomer closes, while it runs and
// while it comes up.
func TestIslandStopsWhenAnIncomerCloses(t *testing.T) {
	for _, in := range []int{diT1, diT2} {
		r := islandUp(t)
		r.step(withBits(live(4), 1<<in))
		if r.s.ctl.State() != WriteIslandStop || !strings.Contains(r.s.isl.exitWhy, "вимикач вводу") {
			t.Fatalf("input %d closed in the island: %s (%s)", in, r.s.ctl.State(), r.s.isl.exitWhy)
		}

		e := startOneClick(t, 60)
		e.toOneClick(0)
		e.step(withBits(dead(false, 1), 1<<in))
		if e.s.ctl.State() != WriteIslandStop || !strings.Contains(eventCodes(t, e.s)[EvIslandFailed], "вимикач вводу") {
			t.Fatalf("input %d closed while coming up: %s", in, e.s.ctl.State())
		}
	}
}

// §5.3: the battery stopped, or the switch out of VSG for the hold, ends
// the island.
func TestIslandStopsOnTheBatteryAndTheSwitch(t *testing.T) {
	r := islandUp(t)
	stopped := live(4)
	stopped.vals = merge(stopped.vals, essStopped())
	r.step(stopped)
	if r.s.ctl.State() != WriteIslandStop || r.s.isl.exitWhy != "УЗЕ зупинилась (40540)" {
		t.Fatalf("battery stopped: %s (%s)", r.s.ctl.State(), r.s.isl.exitWhy)
	}

	r = islandUp(t)
	off := live(4)
	off.bits &^= 1 << diVSG
	r.run(int(r.s.cfg.Offgrid.IslandSwitchHold/time.Second)-1, off)
	if r.s.ctl.State() != WriteIsland {
		t.Fatalf("switch out of VSG before the hold: %s", r.s.ctl.State())
	}
	r.run(3, off)
	if r.s.ctl.State() != WriteIslandStop || r.s.isl.exitWhy != "перемикач на шафі не у VSG" {
		t.Fatalf("switch out of VSG: %s (%s)", r.s.ctl.State(), r.s.isl.exitWhy)
	}
}

// §5.1 п. 5: one command is up only with VSG, the converters and the bus
// together for islandHoldOK.
func TestOneClickUpNeedsAllThreeForTheHold(t *testing.T) {
	r := startOneClick(t, 60)
	r.toOneClick(0)
	r.step(live(4))
	if r.s.ctl.State() != WriteIslandStart {
		t.Fatalf("up at the first second: %s", r.s.ctl.State())
	}
	r = startOneClick(t, 60)
	r.toOneClick(0)
	pq := live(4)
	pq.vals = merge(pq.vals, map[string]float64{"pcs_working_mode": 0})
	r.run(10, pq)
	if r.s.ctl.State() != WriteIslandStart {
		t.Fatalf("up without VSG: %s", r.s.ctl.State())
	}
}

// §5.1 4в: the stepwise start is up only with the bus live.
func TestStepwiseUpNeedsTheBus(t *testing.T) {
	r := startBS(t, islandService(t, true), 60)
	r.toVSG()
	r.until(44360, 3, 10, dead(true, 0))
	r.until(44360, 2, 5, dead(true, bsPrepared))
	noBus := live(bsVoltageSet)
	noBus.busV = 0
	r.run(10, noBus)
	if r.s.ctl.State() != WriteIslandStart || r.s.isl.phase != islBSCheck {
		t.Fatalf("without the bus: %s / %s", r.s.ctl.State(), r.s.isl.phase)
	}
	r.until(40197, 0, 5, live(bsVoltageSet))
	if r.s.ctl.State() != WriteIsland {
		t.Fatalf("with the bus: %s", r.s.ctl.State())
	}
}

// The entry waits for the battery's stop IslandStopTimeout at most.
func TestEntryWaitsForTheBatteryStopAtMost(t *testing.T) {
	r := startOneClick(t, 60)
	running := busReading{bitsIsland, 0, merge(essRunning(), map[string]float64{"soc_percent": 60})}
	r.until(40198, 0, 10, running)
	if r.s.isl.phase != islESSStop {
		t.Fatalf("phase %s", r.s.isl.phase)
	}
	r.run(int(r.s.cfg.Offgrid.IslandStopTimeout/time.Second)-2, running)
	if r.s.ctl.State() != WriteIslandStart {
		t.Fatalf("gave up before the timeout: %s", r.s.ctl.State())
	}
	r.run(4, running)
	if msg := eventCodes(t, r.s)[EvIslandFailed]; !strings.Contains(msg, "УЗЕ не зупинилась") {
		t.Fatalf("no failure after the timeout: %q", msg)
	}
}

// §5.2: the exit waits islandRefZeroWait for 40381 = 0 at most, then
// stops the battery; 44364 that never reads PQ ends the exit after
// IslandVSGTimeout with a note.
func TestIslandExitWaitsAtMost(t *testing.T) {
	r := islandUp(t)
	n := len(r.jobs)
	if res := r.s.onCommandRequest(context.Background(), sec(r.at), cmdRequest{id: ActIslandStop, by: "t"}); !res.OK {
		t.Fatal(res.Error)
	}
	r.run(int(islandRefZeroWait/time.Second)-1, live(4))
	if r.wrote(40198, 0) {
		t.Fatalf("40198 before the wait: %v", r.writes()[n:])
	}
	r.run(3, live(4))
	if !r.wrote(40198, 0) {
		t.Fatalf("no 40198 after the wait: %v", r.writes()[n:])
	}
	r.until(44365, 0, 5, dead(true, 0))
	r.run(int(r.s.cfg.Offgrid.IslandVSGTimeout/time.Second)-2, dead(true, 0))
	if r.s.ctl.State() != WriteIslandStop {
		t.Fatalf("done before the PQ wait: %s", r.s.ctl.State())
	}
	r.run(4, dead(true, 0))
	if r.s.ctl.State() != WriteModeStop || !strings.Contains(eventCodes(t, r.s)[EvIslandDone], "44364 не став 0") {
		t.Fatalf("after the PQ wait: %s, %q", r.s.ctl.State(), eventCodes(t, r.s)[EvIslandDone])
	}
}

// §7: 44361 is read on a dead bus and in the island, not on the grid.
func TestBlackStartStatusReadOnTheDeadBus(t *testing.T) {
	s := offgridService(t)
	for i := 0; i < 3; i++ {
		supplyTick(s, sec(i), bitsGridPQ, 228, essStopped())
	}
	if s.bsReadWanted() {
		t.Fatal("44361 read on the grid")
	}
	for i := 3; i < 7; i++ {
		supplyTick(s, sec(i), bitsBlackoutVS, 0, essStopped())
	}
	if !s.bsReadWanted() {
		t.Fatal("44361 not read on the dead bus")
	}
}

// §5.2: the console takes the plan's permission back for this outage.
func TestDeepDischargeCancelTakesThePlansBack(t *testing.T) {
	r := upAt(t, planAround("energy@ze"))
	r.run(1, liveAt(40))
	if d := r.s.deep.status; d == nil || d.Source != "plan" {
		t.Fatalf("setup: %+v", d)
	}
	if res := r.s.onCommandRequest(context.Background(), sec(r.at), cmdRequest{id: ActDeepCancel, by: "admin"}); !res.OK {
		t.Fatal(res.Error)
	}
	r.run(2, liveAt(40))
	if r.s.deep.status != nil || r.s.islandFloorPct() != r.s.cfg.Offgrid.IslandSocFloorPct {
		t.Fatalf("after the cancel: %+v", r.s.deep.status)
	}
}

// §5.2: the plan's permission holds for its outage up to 30 min past
// its window, never below the device's own deep floor, never on the grid.
func TestDeepDischargeFromThePlanBounds(t *testing.T) {
	r := upAt(t, nil)
	until := sec(r.at)
	r.s.manifest.Store(&Manifest{ManifestID: "deep", SiteID: r.s.cfg.SiteID, Offgrid: &ManifestOffgrid{
		DeepDischarge: []DeepWindow{{From: sec(0).Add(-10 * time.Minute), Until: until, FloorPct: 5}},
	}})
	st, _ := r.s.deepNow(until.Add(deepLate - time.Minute))
	if st == nil || st.FloorPct != r.s.cfg.Offgrid.IslandSocFloorAllowedPct {
		t.Fatalf("inside the 30 min: %+v", st)
	}
	if st, _ := r.s.deepNow(until.Add(deepLate + time.Minute)); st != nil {
		t.Fatalf("past the 30 min: %+v", st)
	}

	g := offgridService(t)
	for i := 0; i < 4; i++ {
		supplyTick(g, sec(i), bitsGridPQ, 228, essStopped())
	}
	g.manifest.Store(&Manifest{ManifestID: "deep", SiteID: g.cfg.SiteID, Offgrid: planAround("x")})
	if st, _ := g.deepNow(sec(4)); st != nil {
		t.Fatalf("on the grid: %+v", st)
	}
}

// The battery's largest charge is 40490 capped by the passport, the
// manifest's before the device config's.
func TestChargeMaxCappedByThePassport(t *testing.T) {
	s := writeService(t, zeCfg(t))
	s.cfg.Limits.Bess.PassportKw = 864
	tk := tickAt(testTS, map[string]float64{"ess_charge_max_kw": 1121})
	if got := s.essChargeMaxKw(tk); got != 864 {
		t.Fatalf("config passport: %v", got)
	}
	s.manifest.Store(&Manifest{ManifestID: "m", SiteID: "ze", Limits: ManifestLimits{EssChargeMaxKw: 800}})
	if got := s.essChargeMaxKw(tk); got != 800 {
		t.Fatalf("manifest passport: %v", got)
	}
	tk = tickAt(testTS, map[string]float64{"ess_charge_max_kw": 500})
	if got := s.essChargeMaxKw(tk); got != 500 {
		t.Fatalf("40490 under the passport: %v", got)
	}
}

// OffSince is when this edge saw the grid go; it came up without the
// grid, it does not know.
func TestOffSinceOnlyWhenTheGridWasSeenToGo(t *testing.T) {
	tr := newSupplyTracker(2 * time.Second)
	for i := 0; i < 4; i++ {
		tr.observe(sec(i), SupplyBlackout, SwitchVSG)
	}
	if st := tr.state(supplyInputs{fresh: true}); st.Mode != SupplyBlackout || !st.OffSince.IsZero() {
		t.Fatalf("came up without the grid: %s, off since %v", st.Mode, st.OffSince)
	}
	tr = newSupplyTracker(2 * time.Second)
	for i := 0; i < 4; i++ {
		tr.observe(sec(i), SupplyGrid, SwitchPQ)
	}
	for i := 4; i < 8; i++ {
		tr.observe(sec(i), SupplyBlackout, SwitchVSG)
	}
	if st := tr.state(supplyInputs{fresh: true}); !st.OffSince.Equal(sec(4)) {
		t.Fatalf("the grid went at 4 s: off since %v", st.OffSince)
	}
}
