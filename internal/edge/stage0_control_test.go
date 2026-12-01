package edge

// The controller's stops and resets, the engine's clamps, the ticks and
// the config's defaults, each by its own case
// (docs/reports/edge_refactoring_plan_2026-11.md, stage 0). Every case
// here fails on a deliberate defect of scripts/edge_mutation that the
// tests let through before.

import (
	"context"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

var updateGolden = flag.Bool("update-golden", false, "rewrite the golden files of internal/edge/testdata")

// golden compares got with testdata/name, or rewrites it with
// -update-golden.
func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *updateGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update-golden to create it)", err)
	}
	if string(want) != string(got) {
		t.Fatalf("%s differs; a deliberate change is recorded with -update-golden.\n%s", path, lineDiff(string(want), string(got)))
	}
}

// goldenDir lists the files of testdata/dir.
func goldenDir(dir string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join("testdata", dir))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

// lineDiff lists the lines that differ, for a golden's failure.
func lineDiff(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	var out []string
	for i := 0; i < max(len(w), len(g)); i++ {
		var a, b string
		if i < len(w) {
			a = w[i]
		}
		if i < len(g) {
			b = g[i]
		}
		if a != b {
			out = append(out, "- "+a, "+ "+b)
		}
		if len(out) > 40 {
			out = append(out, "…")
			break
		}
	}
	return strings.Join(out, "\n")
}

// Discharge stops at the floor itself, not under it (cutover §4).
func TestControllerNoDischargeAtTheFloor(t *testing.T) {
	c, at := runController(t)
	cmd, _ := step(c, at.Add(time.Second), controlTick(map[string]float64{"soc_percent": 20}), 50)
	if cmd.ESSKw != 0 {
		t.Fatalf("discharge at SOC 20 %%: %+v", cmd)
	}
	cmd, _ = step(c, at.Add(2*time.Second), controlTick(map[string]float64{"soc_percent": 90}), -50)
	if cmd.ESSKw != 0 {
		t.Fatalf("charge at SOC 90 %%: %+v", cmd)
	}
}

// The first non-zero command is capped either way, keeping its sign.
func TestControllerFirstCommandCapKeepsTheSign(t *testing.T) {
	c, at := runController(t)
	cmd, _ := step(c, at.Add(time.Second), controlTick(nil), -200)
	if cmd.ESSKw != -100 {
		t.Fatalf("first charge: %+v, want −100 kW", cmd)
	}
}

// §12.3 п. 3: export over the ceiling stops writing after a minute, not
// sooner.
func TestControllerExportStopAfterAMinute(t *testing.T) {
	c, at := runController(t)
	tick := controlTick(map[string]float64{"active_pv_power_kw": 1200, "load_power_kw": 300, "grid_connected_active_power_kw": -900})
	var cmd WriteCommand
	var events []Event
	for d := time.Second; d <= 59*time.Second; d += time.Second {
		cmd, _ = step(c, at.Add(d), tick, 0)
	}
	if cmd.State != WriteRun {
		t.Fatalf("stopped before the minute: %+v", cmd)
	}
	for d := 60 * time.Second; d <= 62*time.Second; d += time.Second {
		var evs []Event
		cmd, evs = step(c, at.Add(d), tick, 0)
		events = append(events, evs...)
	}
	if cmd.State != WriteStopped || !strings.Contains(c.Reason(), "понад стелю 850") || len(events) == 0 {
		t.Fatalf("after the minute: %+v, reason %q", cmd, c.Reason())
	}
}

// §12.3 п. 6: a non-zero command is followed within 5 % (at least
// 10 kW).
func TestControllerFactToleranceShare(t *testing.T) {
	c, at := runController(t)
	c.firstConfirmed = true
	var cmd WriteCommand
	// Well past factWindow and factStopAfter.
	for d := time.Second; d <= 60*time.Second; d += time.Second {
		cmd, _ = step(c, at.Add(d), controlTick(map[string]float64{"active_ess_power_kw": 385}), 400)
	}
	if cmd.State != WriteRun || cmd.ESSKw != 400 {
		t.Fatalf("15 kW under 400 kW: %+v, %q", cmd, c.Reason())
	}
	for d := 61 * time.Second; d <= 100*time.Second; d += time.Second {
		cmd, _ = step(c, at.Add(d), controlTick(map[string]float64{"active_ess_power_kw": 375}), 400)
	}
	if cmd.State != WriteStopped {
		t.Fatalf("25 kW under 400 kW: %+v", cmd)
	}
}

// A stop already latched is not latched again: its reason stays.
func TestControllerStopLatchesOnce(t *testing.T) {
	c, at := runController(t)
	if _, ok := c.Stop(at, "перша", false); !ok {
		t.Fatal("no stop")
	}
	if _, ok := c.Stop(at.Add(time.Second), "друга", true); ok || c.Reason() != "перша" || c.StopAuto() {
		t.Fatalf("second stop: reason %q auto %v", c.Reason(), c.StopAuto())
	}
}

// What the controller keeps across writing off and on: the PV rating
// read and the generator on the bus; and what the grid's loss forgets.
func TestControllerResets(t *testing.T) {
	cfg := zeCfg(t).Control.Write
	c := NewController(cfg)
	c.Start(testTS)
	step(c, testTS.Add(time.Second), controlTick(nil), 0)
	c.observeGenBus(SupplyGenerator)
	c.Off()
	if !c.GeneratorBus() {
		t.Fatal("Off forgot the generator on the bus")
	}
	c.Start(testTS.Add(time.Minute))
	tk := controlTick(nil)
	delete(tk.Values, "pv_rated_kw")
	cmd, _ := step(c, testTS.Add(time.Minute+time.Second), tk, 0)
	if !cmd.PVKnown || cmd.PVLimitKw != 600 {
		t.Fatalf("after Off and Start the PV rating is lost: %+v", cmd)
	}

	r, at := runController(t)
	r.firstConfirmed = true
	tk = tickAt(at.Add(time.Second), nil)
	r.Step(ControlInputs{Now: at.Add(time.Second), Tick: tk, Supply: &SupplyState{Mode: SupplyBlackout, Fresh: true}})
	if r.State() != WriteModeStop || r.firstConfirmed {
		t.Fatalf("after the grid's loss: %s, first confirmed %v", r.State(), r.firstConfirmed)
	}
}

// The island done, its «setpoints not written» is over: turning off
// afterwards is no turning off from the island.
func TestControllerIslandDoneEndsTheHold(t *testing.T) {
	c := NewController(zeCfg(t).Control.Write)
	c.Start(testTS)
	c.StartOffgrid(testTS, SupplyBlackout)
	if !c.IslandBegin(testTS, "t") {
		t.Fatalf("no island from %s", c.State())
	}
	c.IslandDone(testTS.Add(time.Minute), "тест")
	c.BeginStopping(testTS.Add(2*time.Minute), "тест")
	if c.TurningOffFromIsland() {
		t.Fatal("turning off after the island counts as from the island")
	}
}

// The exit of an island that never came up writes nothing into 40381
// (§5.2: the 0 is for an island that was up).
func TestExitOfAnIslandNeverUpWritesNoReference(t *testing.T) {
	r := startOneClick(t, 60)
	r.toOneClick(0)
	if res := r.s.onCommandRequest(context.Background(), sec(r.at), cmdRequest{id: ActIslandStop, by: "t"}); !res.OK {
		t.Fatal(res.Error)
	}
	r.step(dead(false, 1))
	if c := r.s.writeCmd.Load(); c == nil || c.State != WriteIslandStop || c.ESSRefKw != nil {
		t.Fatalf("exit: %+v", c)
	}
}

// §6: the grid back while the battery works with the generator stops
// that work; the battery waits for «Пуск УЗЕ».
func TestGeneratorRunEndsWhenTheGridIsBack(t *testing.T) {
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
	for i := 21; i < 26; i++ {
		s.stepWrite(ctx, sec(i), supplyTick(s, sec(i), bitsGridPQ, 228, gen), nil)
	}
	if s.ctl.State() != WriteAwaitStart || !strings.Contains(eventCodes(t, s)[EvWriteModeStop], "генератор більше не живить шину") {
		t.Fatalf("grid back: %s, %q", s.ctl.State(), eventCodes(t, s)[EvWriteModeStop])
	}
}

// Cutover §9: a line under 350 V is an undervoltage; a phase under 200 V.
func TestUndervoltageThresholds(t *testing.T) {
	line := func(v float64) Tick {
		return controlTick(map[string]float64{"grid_line_voltage_ab_v": v, "grid_line_voltage_bc_v": v, "grid_line_voltage_ca_v": v})
	}
	for v, low := range map[float64]bool{340: true, 360: false} {
		tk := line(v)
		if got := len(lowVoltages(&tk)) > 0; got != low {
			t.Errorf("line %v V: low %v", v, got)
		}
	}
	for v, low := range map[float64]bool{190: true, 210: false} {
		tk := controlTick(map[string]float64{"meter_phase_a_voltage_v": v})
		if got := len(lowVoltages(&tk)) > 0; got != low {
			t.Errorf("phase %v V: low %v", v, got)
		}
	}
}

// The engine's clamps (diagnostics spec §4.1).
func TestEngineClamps(t *testing.T) {
	tk := Tick{TS: testTS, PVPowerKw: f64ptr(50), LoadPowerKw: f64ptr(30), GridPowerKw: f64ptr(900), ESSPowerKw: f64ptr(0)}
	note := func(string) {}
	// The regulator itself keeps the PCC off export: no node balance cut.
	if p, _ := clampNoExport(tk, engineParams{regulated: true}, 300, note); p != 300 {
		t.Errorf("regulated: %v", p)
	}
	if p, _ := clampNoExport(tk, engineParams{}, 300, note); p != 0 {
		t.Errorf("unregulated, PV over the load: %v", p)
	}
	// Self-consumption charges from the sun's surplus only.
	if p, _ := clampChargeSource(tk, engineParams{preset: PresetSelfConsumption}, -100, note); p != -20 {
		t.Errorf("self-consumption charge: %v, want −20", p)
	}
	// The policy's charge limit.
	if p, _ := clampPolicy(tk, engineParams{chargeMaxKw: 800}, -900, note); p != -800 {
		t.Errorf("policy charge: %v, want −800", p)
	}
	// A «cap» block: charging harder may not push the import over it.
	if p := clampImportCap(tk, -300, 1000, note); p != -100 {
		t.Errorf("import cap: %v, want −100", p)
	}
}

// A manual block in force sets the engine's parameters: «відпуск» lifts
// «no export», «ліміт імпорту» sets the cap.
func TestManualBlocksSetTheParameters(t *testing.T) {
	cfg := zeCfg(t)
	for typ, check := range map[string]func(p engineParams) bool{
		ManualExport: func(p engineParams) bool { return p.exportAllowed },
		ManualCap:    func(p engineParams) bool { return p.importCapKw == 900 && !p.exportAllowed },
	} {
		m := zeManifest(testTS, 850)
		m.ManualCommands = []ManualCommand{{ID: "m1", Type: typ, Value: 900, From: testTS.Add(-time.Minute), Until: testTS.Add(time.Hour)}}
		if p := resolveParams(testTS, m, cfg); p.manual == nil || !check(p) {
			t.Errorf("%s: %+v", typ, p)
		}
	}
}

// grid_import_sign turns 40505 to «+ import».
func TestGridSignApplied(t *testing.T) {
	tk := buildTickFromValues("ze", TopologyDual, 1, -1, testTS, map[string]float64{"grid_connected_active_power_kw": 120}, QualityOK)
	if tk.GridPowerKw == nil || *tk.GridPowerKw != -120 {
		t.Fatalf("grid %v", tk.GridPowerKw)
	}
}

// The config's defaults, all of them: a change shows as a diff of
// testdata/config_defaults.golden.
func TestConfigDefaultsGolden(t *testing.T) {
	var cfg Config
	cfg.SiteID = "ze"
	cfg.SmartLogger.Devices = []Device{{Host: "mock"}}
	cfg.applyDefaults()
	raw, err := yaml.Marshal(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "config_defaults.golden", raw)
	if got := (Device{}).EffectiveUnitID(); got != 99 {
		t.Fatalf("unit id default %d", got)
	}
}

// validate refuses a write SOC window turned over and the generator
// without the Encombi read.
func TestConfigValidateRefuses(t *testing.T) {
	for name, breakIt := range map[string]func(c *Config){
		"SOC window": func(c *Config) { c.Control.Write.SocMinPct, c.Control.Write.SocMaxPct = 90, 20 },
		"generator":  func(c *Config) { c.Offgrid.GeneratorEnabled, c.Encombi.Enabled = true, false },
	} {
		c := zeCfg(t)
		breakIt(c)
		if err := c.validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
