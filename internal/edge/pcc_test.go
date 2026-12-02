package edge

import (
	"math"
	"strings"
	"testing"
	"time"
)

func pccTestCfg() *Config {
	cfg := testCfg()
	c := &cfg.Control
	c.PCCWindow, c.PCCTargetKw, c.PCCDeadbandKw, c.PCCGain = 3*time.Second, 10, 10, 0.5
	c.PCCSettle, c.PCCJumpKw, c.PCCExportFastKw = 6*time.Second, 50, 5
	return cfg
}

func coverManifest(kw float64) *Manifest {
	m := arbitrageManifest(0)
	m.Plan = nil
	m.ManualCommands = []ManualCommand{{ID: "c1", Type: ManualCover, Value: kw, From: testTS.Add(-time.Hour), Until: testTS.Add(time.Hour)}}
	return m
}

// pccPlant is §5.4.1's imitation: the sun 100 kW, the meter 3 s late,
// the battery starting 3 s after a setpoint and moving 15 kW/s, the
// meter's readings ±2 kW.
type pccPlant struct {
	pv       float64
	load     func(sec int) float64
	ess      float64
	set, pcc []float64 // by second: the setpoint, the true PCC
}

const (
	plantDelay = 3
	plantRamp  = 15.0
)

var plantNoise = []float64{2, -1, 1, -2, 0, 1, -1}

// run takes n seconds through decide; it returns the setpoints and the
// true PCC, second by second.
func (p *pccPlant) run(t *testing.T, n int, m *Manifest, cfg *Config, reg *pccRegulator) {
	t.Helper()
	for i := len(p.set); i < n; i++ {
		meter := 0.0
		if k := i - plantDelay; k >= 0 && k < len(p.pcc) {
			meter = p.pcc[k]
		} else if len(p.pcc) > 0 {
			meter = p.pcc[0]
		}
		meter += plantNoise[i%len(plantNoise)]
		tk := buildTickFromValues("ab", TopologySingle, 1, 1, testTS.Add(time.Duration(i)*time.Second), map[string]float64{
			"active_pv_power_kw": p.pv, "load_power_kw": p.load(i), "active_ess_power_kw": p.ess,
			"grid_connected_active_power_kw": meter, "soc_percent": 60, "ess_charge_max_kw": 864, "ess_discharge_max_kw": 864,
		}, QualityOK)
		d, _ := decide(tk, m, cfg, reg)
		p.set = append(p.set, d.PBessVirtualKw)
		want := 0.0
		if k := i - plantDelay; k >= 0 {
			want = p.set[k]
		}
		p.ess += math.Max(-plantRamp, math.Min(plantRamp, want-p.ess))
		p.pcc = append(p.pcc, p.load(i)-p.pv-p.ess)
	}
}

// The spec's table: a level load of 265 kW, then 365, then 165, then 500.
func TestPCCRegulatorImitation(t *testing.T) {
	cfg := pccTestCfg()
	m := coverManifest(300)
	reg := newPCCRegulator(cfg.Control)
	level := 265.0
	p := &pccPlant{pv: 100, load: func(int) float64 { return level }}

	// Level 265 kW: about 155 kW, not changed once in the zone; import 0–20.
	p.run(t, 60, m, cfg, reg)
	sp := p.set[59]
	if sp < 145 || sp > 166 {
		t.Fatalf("setpoint at 265 kW: %.1f", sp)
	}
	for i := 40; i < 60; i++ {
		if p.set[i] != sp {
			t.Fatalf("the setpoint moved in the zone at %d s: %v", i, p.set[40:60])
		}
		if p.pcc[i] < -2 || p.pcc[i] > 22 {
			t.Fatalf("import at %d s: %.1f", i, p.pcc[i])
		}
	}

	// 265 → 365: one big step; the import back in the zone within 15 s.
	level = 365
	p.run(t, 100, m, cfg, reg)
	steps := 0
	for i := 61; i < 100; i++ {
		if p.set[i] != p.set[i-1] {
			steps++
		}
	}
	if steps != 1 {
		t.Fatalf("365 kW: %d steps %v", steps, p.set[60:100])
	}
	back := -1
	for i := 60; i < 100; i++ {
		if p.pcc[i] >= 0 && p.pcc[i] <= 20 {
			back = i
			break
		}
	}
	if back < 0 || back-60 > 15 {
		t.Fatalf("365 kW: the import in the zone at +%d s: %v", back-60, p.pcc[60:100])
	}

	// 265 → 165 (from 365: down 200 at once): the export taken off at
	// once, then the import in the zone.
	level = 165
	p.run(t, 160, m, cfg, reg)
	first, last := -1, -1
	for i := 100; i < 160; i++ {
		if p.pcc[i] < 0 {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	// The meter sees it 3 s on, two readings take the export off, the
	// battery answers 3 s after that at 15 kW/s.
	if first != 100 || last-first+1 > plantDelay+2+plantDelay+int(math.Ceil(200/plantRamp)) {
		t.Fatalf("export from %d to %d: %v", first, last, p.pcc[100:130])
	}
	for i := 140; i < 160; i++ {
		if p.pcc[i] < -2 || p.pcc[i] > 22 {
			t.Fatalf("after the drop, import at %d s: %.1f (%v)", i, p.pcc[i], p.pcc[130:160])
		}
	}

	// 500 kW: the limit, about 100 kW import, no swing.
	level = 500
	p.run(t, 220, m, cfg, reg)
	for i := 200; i < 220; i++ {
		if p.set[i] != 300 {
			t.Fatalf("500 kW: setpoint %v", p.set[195:220])
		}
		if math.Abs(p.pcc[i]-100) > 3 {
			t.Fatalf("500 kW: import %.1f", p.pcc[i])
		}
	}
}

// The table's 265 → 165: the export starts shrinking once the battery
// answers, 8 s on — 3 s of the meter, two readings, 3 s of the battery —
// and is gone when it has travelled 100 kW at 15 kW/s, about 7 s more.
func TestPCCRegulatorLoadDrop(t *testing.T) {
	cfg := pccTestCfg()
	m := coverManifest(300)
	reg := newPCCRegulator(cfg.Control)
	level := 265.0
	p := &pccPlant{pv: 100, load: func(int) float64 { return level }}
	p.run(t, 60, m, cfg, reg)
	level = 165
	p.run(t, 120, m, cfg, reg)
	last := -1
	for i := 60; i < 120; i++ {
		if p.pcc[i] < 0 {
			last = i
		}
	}
	if p.pcc[60] >= 0 || p.pcc[68] <= p.pcc[66] || last-60 > 15 {
		t.Fatalf("export: %v", p.pcc[60:80])
	}
	for i := 90; i < 120; i++ {
		if p.pcc[i] < -2 || p.pcc[i] > 22 {
			t.Fatalf("import at %d s: %.1f", i, p.pcc[i])
		}
	}
}

// «Заряд надлишком СЕС»: the same PCC and target, so the surplus plus the
// target's 10 kW; an import above it takes charge off, an export adds
// it; never a discharge.
func TestPCCRegulatorSolarCharge(t *testing.T) {
	cfg := pccTestCfg()
	m := coverManifest(400)
	m.ManualCommands[0].Type = ManualSolar
	reg := newPCCRegulator(cfg.Control)
	level := 100.0
	p := &pccPlant{pv: 300, load: func(int) float64 { return level }}
	p.run(t, 60, m, cfg, reg)
	for i := 40; i < 60; i++ {
		if p.set[i] > -198 || p.set[i] < -222 || p.pcc[i] < -2 || p.pcc[i] > 22 {
			t.Fatalf("surplus 200 kW at %d s: setpoint %.1f, import %.1f", i, p.set[i], p.pcc[i])
		}
	}
	// The load falls by 50: the export is charged away.
	level = 50
	p.run(t, 120, m, cfg, reg)
	for i := 100; i < 120; i++ {
		if p.set[i] > -248 || p.set[i] < -272 || p.pcc[i] < -2 || p.pcc[i] > 22 {
			t.Fatalf("surplus 250 kW at %d s: setpoint %.1f, import %.1f", i, p.set[i], p.pcc[i])
		}
	}
	// The sun gone: the charge to 0, no discharge.
	p.pv = 0
	p.run(t, 180, m, cfg, reg)
	for i := 160; i < 180; i++ {
		if p.set[i] != 0 {
			t.Fatalf("no sun at %d s: setpoint %.1f", i, p.set[i])
		}
	}
}

// The battery that does not follow its setpoint: the steps start from
// what it gives, so the setpoint does not run away.
func TestPCCRegulatorFollowsTheBattery(t *testing.T) {
	cfg := pccTestCfg()
	reg := newPCCRegulator(cfg.Control)
	m := coverManifest(300)
	// The battery stuck at 50 kW; the PCC at 200 kW import all along.
	for i := 0; i < 120; i++ {
		tk := buildTickFromValues("ab", TopologySingle, 1, 1, testTS.Add(time.Duration(i)*time.Second), map[string]float64{
			"active_pv_power_kw": 0, "load_power_kw": 250, "active_ess_power_kw": 50,
			"grid_connected_active_power_kw": 200, "soc_percent": 60,
		}, QualityOK)
		d, _ := decide(tk, m, cfg, reg)
		if d.PBessVirtualKw > 300 || (i > 60 && d.PBessVirtualKw < 200) {
			t.Fatalf("at %d s: %.1f (%s)", i, d.PBessVirtualKw, d.PCCStep)
		}
	}
}

// No fresh 40505: no steps, the setpoint held; another mode: the
// formula again when «cover» comes back.
func TestPCCRegulatorHoldsWithoutTheMeter(t *testing.T) {
	cfg := pccTestCfg()
	reg := newPCCRegulator(cfg.Control)
	m := coverManifest(300)
	tick := func(i int, meter *float64, q string) Tick {
		v := map[string]float64{"active_pv_power_kw": 100, "load_power_kw": 265, "active_ess_power_kw": 165, "soc_percent": 60}
		if meter != nil {
			v["grid_connected_active_power_kw"] = *meter
		}
		return buildTickFromValues("ab", TopologySingle, 1, 1, testTS.Add(time.Duration(i)*time.Second), v, q)
	}
	high := 120.0
	d, _ := decide(tick(0, &high, QualityOK), m, cfg, reg)
	if d.PCCStep != pccFormula || d.PBessVirtualKw != 165 {
		t.Fatalf("first: %+v", d)
	}
	for i := 1; i < 20; i++ {
		d, _ = decide(tick(i, nil, QualityOK), m, cfg, reg)
		if d.PCCStep != pccHold && d.PCCStep != pccSettle || d.PBessVirtualKw != 165 {
			t.Fatalf("no 40505 at %d s: %s %.1f", i, d.PCCStep, d.PBessVirtualKw)
		}
	}
	for i := 20; i < 30; i++ {
		d, _ = decide(tick(i, &high, QualityStale), m, cfg, reg)
		if d.PCCStep != pccHold || d.PBessVirtualKw != 165 {
			t.Fatalf("stale at %d s: %s %.1f", i, d.PCCStep, d.PBessVirtualKw)
		}
	}
	// Replay has no regulator: the formula, as before.
	if d, _ := Decide(tick(30, &high, QualityOK), m, cfg); d.PCCStep != "" || d.PBessVirtualKw != 165 {
		t.Fatalf("replay: %+v", d)
	}
}

// ems_planner_offgrid.md §2.9 п. 2: the plan's discharge for the load,
// nothing sold, is run by the PCC regulator like «Покривати споживання»
// up to the plan's number — the same setpoint and import as a cover.
func TestPlanDischargeForTheLoadIsRegulated(t *testing.T) {
	cfg := pccTestCfg()
	m := arbitrageManifest(300)
	load, sold := 300.0, 0.0
	m.Plan.Intervals[0].DischargeLoadKw, m.Plan.Intervals[0].DischargeExportKw = &load, &sold
	reg := newPCCRegulator(cfg.Control)
	p := &pccPlant{pv: 100, load: func(int) float64 { return 265 }}
	p.run(t, 60, m, cfg, reg)
	if sp := p.set[59]; sp < 145 || sp > 166 {
		t.Fatalf("setpoint at 265 kW: %.1f", sp)
	}
	for i := 40; i < 60; i++ {
		if p.pcc[i] < -2 || p.pcc[i] > 22 {
			t.Fatalf("import at %d s: %.1f", i, p.pcc[i])
		}
	}
	tk := buildTickFromValues("ab", TopologySingle, 1, 1, testTS.Add(60*time.Second), map[string]float64{
		"active_pv_power_kw": 100, "load_power_kw": 265, "active_ess_power_kw": p.ess,
		"grid_connected_active_power_kw": p.pcc[57], "soc_percent": 60, "ess_charge_max_kw": 864, "ess_discharge_max_kw": 864,
	}, QualityOK)
	if d, _ := decide(tk, m, cfg, reg); d.PCCStep == "" || !strings.Contains(d.Rationale, "розряд на споживання") {
		t.Fatalf("not run by the regulator: step %q, %s", d.PCCStep, d.Rationale)
	}
}
