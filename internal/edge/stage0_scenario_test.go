package edge

// Golden scenarios second by second through the core loop's onTick
// (docs/reports/edge_refactoring_plan_2026-11.md, stage 0.3): writing
// turned on, the start, the hold, the run; the grid's loss, the island,
// its exit and the grid back; the generator; a write fault; writing
// turned off. Each second the loggers' and Encombi's readings go in as
// the pollers would give them, the loggers take every write at once,
// and what the edge decided and sent is set against
// testdata/scenarios/*.golden. A deliberate change of behaviour is
// recorded with -update-golden; any other shows as a diff.

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"
)

// world is one second of the site as the pollers and Encombi see it.
type world struct {
	bits uint16
	busV float64
	vals map[string]float64
}

// The site's pictures. The loggers' base readings are controlTick's.
var (
	gridStopped  = world{bitsGridPQ, 228, map[string]float64{"pcs_shutdown": 1, "pcs_in_operation": 0}}
	gridRunning  = world{bitsGridPQ, 228, map[string]float64{"pcs_shutdown": 0, "pcs_in_operation": 8}}
	deadStopped  = world{bitsBlackoutVS, 0, map[string]float64{"pcs_shutdown": 1, "pcs_in_operation": 0, "soc_percent": 60}}
	genStopped   = world{bitsGenPQ, 231, map[string]float64{"pcs_shutdown": 1, "pcs_in_operation": 0, "gen_rated_online_kw": 734}}
	islandHolds  = world{bitsIsland, 230, map[string]float64{"pcs_shutdown": 0, "pcs_in_operation": 8, "pcs_working_mode": 1, "soc_percent": 60, "black_start_status": 4, "active_pv_power_kw": 0, "active_ess_power_kw": 40}}
	islandVSGOff = world{bitsIsland, 0, map[string]float64{"pcs_shutdown": 1, "pcs_in_operation": 0, "pcs_working_mode": 1, "soc_percent": 58, "black_start_status": 0}}
)

func (w world) with(vals map[string]float64) world {
	w.vals = merge(w.vals, vals)
	return w
}

// scenario drives one Service through onTick and records each second.
type scenario struct {
	t     *testing.T
	s     *Service
	at    time.Time
	start time.Time
	lines []string
	last  string
	seen  int // events already recorded
	// the generator's meter when the world shows the generator's breaker
	genKw float64
}

func newScenario(t *testing.T) *scenario {
	t.Helper()
	s := offgridService(t)
	s.cfg.Offgrid.GeneratorEnabled = true
	s.cfg.Offgrid.IslandActionsEnabled, s.cfg.Offgrid.IslandVSGAllowed = true, true
	if err := SetWritePin(s.cfg.Control.Write.PinPath, "246813", testTS); err != nil {
		t.Fatal(err)
	}
	s.manifest.Store(zeManifest(testTS, 850))
	s.manifest.Load().ValidUntil = testTS.Add(24 * time.Hour)
	return &scenario{t: t, s: s, at: testTS, start: testTS, genKw: 300}
}

// second feeds one second of w and runs the core loop's tick, then the
// loggers: they take each one-shot and each setpoint at once.
func (sc *scenario) second(w world) {
	s, now := sc.s, sc.at
	ctx := context.Background()
	vals := controlTick(nil).Values
	for k, v := range w.vals {
		vals[k] = v
	}
	for _, d := range s.cfg.SmartLogger.Devices {
		v := make(map[string]float64, len(vals))
		for k, x := range vals {
			v[k] = x
		}
		s.norm.Observe(reading{role: d.Role, host: d.Host, at: now, values: v})
		s.lastPollOK.Store(now.Unix())
		s.devPollOK.Store(d.Host, now.Unix())
	}
	gen := 0.0
	if w.bits&(1<<diGen) != 0 {
		gen = sc.genKw
	}
	s.lastEncombi.Store(&encombiReading{At: now, DIBits: w.bits, Alive: true, BusV: [3]float64{w.busV, w.busV, w.busV}, GenPowerKw: gen})
	s.onTick(ctx, now)
	sc.loop(ctx)

	var jobs []string
	for _, j := range drainJobs(s) {
		jobs = append(jobs, fmt.Sprintf("%d=%d", j.addr, j.value))
		s.onCommandResult(ctx, cmdResult{id: j.id, at: now})
	}
	var written []string
	if s.gate.Enabled() {
		cmd := s.currentWriteCommand(now)
		for _, reg := range s.configuredWriteRegs() {
			kw, ok := cmd.valueFor(reg)
			if !ok {
				continue
			}
			rb := kw
			s.storeFeedback(WriteFeedback{Register: reg.Name, Host: hostFor(s, reg.Role), At: now, Kw: kw, ReadbackKw: &rb, OK: true})
			if reg.Active {
				written = append(written, fmt.Sprintf("%s=%s", reg.Name, fmtKw1(kw)))
			}
		}
	}
	sc.record(jobs, written)
	sc.at = now.Add(time.Second)
}

// loop serves what Run's select would: events pushed by the consoles,
// write faults.
func (sc *scenario) loop(ctx context.Context) {
	for {
		select {
		case ev := <-sc.s.events:
			sc.s.writeEventDeduped(ctx, ev)
		case f := <-sc.s.writeFaults:
			sc.s.onWriteFault(ctx, f)
		default:
			return
		}
	}
}

func hostFor(s *Service, role DeviceRole) string {
	d, _ := s.deviceFor(role)
	return d.Host
}

func fmtKw1(v float64) string { return fmt.Sprintf("%g", round1(v)) }

func (sc *scenario) run(n int, w world) {
	for i := 0; i < n; i++ {
		sc.second(w)
	}
}

// record keeps a line for a second only when something in it changed.
func (sc *scenario) record(jobs, written []string) {
	s := sc.s
	var parts []string
	state := WriteOff
	if c := s.writeCmd.Load(); c != nil {
		state = c.State
		ref := "-"
		if c.ESSRefKw != nil {
			ref = fmtKw1(*c.ESSRefKw)
		}
		parts = append(parts, fmt.Sprintf("write=%s reason=%q ess=%s pv=%s hold=%v ref=%s", c.State, c.Reason, fmtKw1(c.ESSKw), fmtKw1(c.PVLimitKw), c.ESSHold, ref))
		if len(c.Clamps) > 0 {
			parts = append(parts, "clamps="+strings.Join(c.Clamps, "; "))
		}
	} else {
		parts = append(parts, "write="+string(state))
	}
	if d := s.lastDecision.Load(); d != nil {
		parts = append(parts, fmt.Sprintf("decision=%s %s", d.ReasonCode, fmtKw1(d.PBessVirtualKw)))
	}
	parts = append(parts, "supply="+string(s.supplyNow.Mode)+"/"+string(s.supplyNow.Switch))
	if s.isl.phase != "" {
		parts = append(parts, "island="+string(s.isl.phase))
	}
	if len(written) > 0 {
		parts = append(parts, "loggers "+strings.Join(written, " "))
	}
	body := strings.Join(parts, " | ")
	var extra []string
	if len(jobs) > 0 {
		extra = append(extra, "  one-shots "+strings.Join(jobs, " "))
	}
	for _, ev := range sc.newEvents() {
		extra = append(extra, "  event "+ev)
	}
	if body == sc.last && len(extra) == 0 {
		return
	}
	sc.last = body
	sc.lines = append(sc.lines, fmt.Sprintf("%5d %s", int(sc.at.Sub(sc.start)/time.Second), body))
	sc.lines = append(sc.lines, extra...)
}

func (sc *scenario) newEvents() []string {
	evs, err := sc.s.bb.PendingEvents(context.Background(), 100000)
	if err != nil {
		sc.t.Fatal(err)
	}
	var out []string
	var codes []string
	for _, d := range evs.Docs[sc.seen:] {
		var ev struct{ Severity, Code, Message string }
		if err := json.Unmarshal(d, &ev); err != nil {
			sc.t.Fatal(err)
		}
		out = append(out, ev.Severity+" "+ev.Code+": "+ev.Message)
		codes = append(codes, ev.Code)
	}
	sc.seen = len(evs.Docs)
	// updateCommands walks a map: the answers and confirmations of one
	// second come in no set order. Each run of them is put in order.
	for i := 0; i < len(out); {
		j := i
		for j < len(out) && unorderedCodes[codes[j]] {
			j++
		}
		if j > i {
			sort.Strings(out[i:j])
			i = j
		} else {
			i++
		}
	}
	return out
}

var unorderedCodes = map[string]bool{EvCmdConfirmed: true, EvCmdNotConfirmed: true, EvCmdNoResponse: true, EvArrayStopPVCheck: true}

// note puts the operator's action in the record.
func (sc *scenario) note(what string) {
	sc.lines = append(sc.lines, fmt.Sprintf("%5d >>> %s", int(sc.at.Sub(sc.start)/time.Second), what))
}

func (sc *scenario) enable() {
	sc.t.Helper()
	sc.note("«Увімкнути запис»")
	r := sc.s.onWriteRequest(context.Background(), sc.at, writeRequest{action: "enable", by: "operator", confirm: "ze", pinOK: true})
	if !r.OK {
		var failed []string
		for _, p := range r.Preconditions {
			if !p.OK {
				failed = append(failed, p.ID+": "+p.Actual)
			}
		}
		sc.t.Fatalf("enable: %s %v", r.Error, failed)
	}
}

func (sc *scenario) write(action string) {
	sc.t.Helper()
	sc.note("write " + action)
	if r := sc.s.onWriteRequest(context.Background(), sc.at, writeRequest{action: action, by: "operator"}); !r.OK {
		sc.t.Fatalf("%s: %+v", action, r)
	}
}

func (sc *scenario) press(id string) {
	sc.t.Helper()
	sc.note("button " + id)
	if r := sc.s.onCommandRequest(context.Background(), sc.at, cmdRequest{id: id, by: "operator"}); !r.OK {
		sc.t.Fatalf("%s: %s", id, r.Error)
	}
}

func (sc *scenario) check(name string) {
	sc.t.Helper()
	golden(sc.t, "scenarios/"+name+".golden", []byte(strings.Join(sc.lines, "\n")+"\n"))
}

// Writing on from the grid: PQ, the start, the 15-minute hold, the run
// on the plan; the console's monitor override for a while; the operator
// turns writing off.
func TestScenarioGridRun(t *testing.T) {
	sc := newScenario(t)
	sc.run(3, gridStopped)
	sc.enable()
	sc.run(3, gridStopped.with(map[string]float64{"pcs_working_mode": 0}))
	sc.press(CmdESSStart)
	sc.run(5, gridRunning)
	sc.run(int(sc.s.cfg.Control.Write.InitialHold/time.Second), gridRunning)
	// The battery follows its first command, capped at 100 kW.
	sc.run(15, gridRunning.with(map[string]float64{"active_ess_power_kw": 100}))
	sc.run(10, gridRunning.with(map[string]float64{"active_ess_power_kw": 200}))
	sc.note("local override: monitor")
	sc.s.override.Store(&overrideState{Mode: "monitor", Until: sc.at.Add(10 * time.Second)})
	sc.run(12, gridRunning.with(map[string]float64{"active_ess_power_kw": 0}))
	sc.run(10, gridRunning.with(map[string]float64{"active_ess_power_kw": 200}))
	sc.write("disable")
	sc.run(5, gridRunning.with(map[string]float64{"active_ess_power_kw": 0}))
	sc.run(5, gridStopped)
	if sc.s.gate.Enabled() {
		t.Fatal("writing still on")
	}
	sc.check("grid_run")
}

// The grid goes under a running battery: mode_stop; «Пуск острова» by
// one command; the island holds the bus; «Зупинка острова»; the grid
// back; «Пуск УЗЕ» waits.
func TestScenarioGridLossIsland(t *testing.T) {
	sc := newScenario(t)
	sc.run(3, gridStopped)
	sc.enable()
	sc.run(2, gridStopped)
	sc.press(CmdESSStart)
	sc.run(5, gridRunning)
	sc.run(int(sc.s.cfg.Control.Write.InitialHold/time.Second), gridRunning)
	sc.run(5, gridRunning.with(map[string]float64{"active_ess_power_kw": 100}))
	// The grid goes: the PCS trips, the bus dead, the switch to VSG.
	sc.run(10, deadStopped)
	sc.press(ActIslandStart)
	sc.run(10, deadStopped)
	for _, bs := range []int{1, 2, 3, 4} {
		sc.run(2, deadStopped.with(map[string]float64{"black_start_status": float64(bs)}))
	}
	sc.run(30, islandHolds)
	sc.press(ActIslandStop)
	sc.run(8, islandHolds)
	sc.run(5, islandVSGOff)
	sc.run(5, deadStopped)
	// The grid back on the incomers; the switch in PQ.
	sc.run(10, gridStopped)
	if st := sc.s.ctl.State(); st != WriteAwaitStart {
		t.Fatalf("after the grid's return: %s", st)
	}
	sc.check("grid_loss_island")
}

// The grid gone, the generator on the bus: «Пуск УЗЕ з генератором»,
// the battery charges the generator up to its target; the generator's
// breaker opens.
func TestScenarioGenerator(t *testing.T) {
	sc := newScenario(t)
	sc.run(3, gridStopped)
	sc.enable()
	sc.run(3, gridStopped)
	sc.run(6, deadStopped)
	sc.run(6, genStopped)
	sc.press(CmdGenESSStart)
	sc.run(3, genStopped.with(map[string]float64{"pcs_shutdown": 0, "pcs_in_operation": 8}))
	for _, ess := range []float64{0, -50, -100, -150, -180} {
		sc.run(3, genStopped.with(map[string]float64{"pcs_shutdown": 0, "pcs_in_operation": 8, "active_ess_power_kw": ess}))
	}
	sc.run(6, deadStopped)
	if st := sc.s.ctl.State(); st != WriteModeStop {
		t.Fatalf("after the generator left: %s", st)
	}
	sc.check("generator")
}

// A setpoint the logger refuses in the run: the battery 0, its stop,
// writing off.
func TestScenarioWriteFault(t *testing.T) {
	sc := newScenario(t)
	sc.run(3, gridStopped)
	sc.enable()
	sc.run(2, gridStopped)
	sc.press(CmdESSStart)
	sc.run(5, gridRunning)
	sc.run(int(sc.s.cfg.Control.Write.InitialHold/time.Second), gridRunning)
	sc.run(5, gridRunning.with(map[string]float64{"active_ess_power_kw": 100}))
	sc.note("the ESS logger refuses 40381")
	sc.s.reportWriteFault(writeFault{at: sc.at, msg: "40381 на 10.28.40.102: exception 4"})
	sc.run(5, gridRunning.with(map[string]float64{"active_ess_power_kw": 0}))
	sc.run(5, gridStopped)
	if sc.s.gate.Enabled() {
		t.Fatal("writing still on after the fault")
	}
	sc.check("write_fault")
}

// The golden files are all in use.
func TestScenarioGoldensAreUsed(t *testing.T) {
	want := []string{"generator.golden", "grid_loss_island.golden", "grid_run.golden", "write_fault.golden"}
	entries, err := goldenDir("scenarios")
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(entries)
	if strings.Join(entries, " ") != strings.Join(want, " ") {
		t.Fatalf("testdata/scenarios: %v, want %v", entries, want)
	}
}
