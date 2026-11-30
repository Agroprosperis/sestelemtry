package edge

import (
	"math"
	"testing"
	"time"
)

func dualCfg() *Config {
	cfg := testCfg()
	cfg.SmartLogger.Topology = TopologyDual
	cfg.SmartLogger.Devices = []Device{
		{Role: RolePV, Host: "mock"},
		{Role: RoleESS, Host: "mock"},
	}
	return cfg
}

func TestNormalizerMergesDualRoles(t *testing.T) {
	n := NewNormalizer(dualCfg())
	now := testTS
	n.Observe(reading{role: RolePV, at: now, values: map[string]float64{
		"active_pv_power_kw": 120, "load_power_kw": 80, "grid_connected_active_power_kw": -35,
	}})
	n.Observe(reading{role: RoleESS, at: now, values: map[string]float64{
		"active_ess_power_kw": -5, "soc_percent": 55,
	}})
	tick := n.BuildTick(now)
	if tick.DataQuality != QualityOK {
		t.Fatalf("quality = %s, want ok", tick.DataQuality)
	}
	if tick.PVPowerKw == nil || *tick.PVPowerKw != 120 {
		t.Fatalf("pv = %v", tick.PVPowerKw)
	}
	if tick.SocPercent == nil || *tick.SocPercent != 55 {
		t.Fatalf("soc = %v", tick.SocPercent)
	}
}

// The logger reads SOC 0 for a second or two while the PCS stops (ze
// 17.11 15:25:37): no reading. A 0 that lasts, or a battery that really
// runs down to it, is taken.
func TestNormalizerDropsASocBlinkToZero(t *testing.T) {
	n := NewNormalizer(testCfg())
	soc := func(at time.Time, v float64) *float64 {
		n.Observe(reading{role: RoleAll, at: at, values: map[string]float64{"soc_percent": v}})
		return n.BuildTick(at).SocPercent
	}
	at := testTS
	for i, tc := range []struct {
		after time.Duration
		in    float64
		want  *float64
	}{
		{0, 87.4, f64ptr(87.4)},
		{time.Second, 0, nil},
		{2 * time.Second, 87.4, f64ptr(87.4)},
		{3 * time.Second, 0, nil},
		{6 * time.Minute, 0, f64ptr(0)},
	} {
		got := soc(at.Add(tc.after), tc.in)
		if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
			t.Fatalf("step %d (%v, SOC %v): got %v, want %v", i, tc.after, tc.in, got, tc.want)
		}
	}

	n = NewNormalizer(testCfg())
	for i, v := range []float64{3, 2, 1, 0} {
		if got := soc(at.Add(time.Duration(i)*time.Minute), v); got == nil || *got != v {
			t.Fatalf("running down, SOC %v: got %v", v, got)
		}
	}
}

func TestNormalizerFaultWhenRoleNeverReported(t *testing.T) {
	n := NewNormalizer(dualCfg())
	now := testTS
	n.Observe(reading{role: RolePV, at: now, values: map[string]float64{"active_pv_power_kw": 100}})
	tick := n.BuildTick(now)
	if tick.DataQuality != QualityFault {
		t.Fatalf("quality = %s, want fault (ESS never reported)", tick.DataQuality)
	}
}

func TestNormalizerStaleAfterSilence(t *testing.T) {
	cfg := testCfg()
	n := NewNormalizer(cfg)
	start := testTS
	n.Observe(reading{role: RoleAll, at: start, values: map[string]float64{"active_pv_power_kw": 100}})
	tick := n.BuildTick(start.Add(10 * time.Second)) // > staleAfter (5s), < faultAfter (30s)
	if tick.DataQuality != QualityStale {
		t.Fatalf("quality = %s, want stale", tick.DataQuality)
	}
	tick = n.BuildTick(start.Add(40 * time.Second))
	if tick.DataQuality != QualityFault {
		t.Fatalf("quality = %s, want fault", tick.DataQuality)
	}
}

func TestLoadBalanceFallbackMarksEstimated(t *testing.T) {
	values := map[string]float64{
		"active_pv_power_kw":             100,
		"active_ess_power_kw":            50, // discharging
		"grid_connected_active_power_kw": 30, // importing
	}
	tick := buildTickFromValues("ab", TopologySingle, 1, 1, testTS, values, QualityOK)
	if tick.LoadPowerKw == nil || *tick.LoadPowerKw != 180 {
		t.Fatalf("load = %v, want 180", tick.LoadPowerKw)
	}
	if tick.DataQuality != QualityEstimated {
		t.Fatalf("quality = %s, want estimated", tick.DataQuality)
	}
}

// ems_mvp_edge_shadow_spec.md §5.4: on two loggers the load is the node
// balance alone; 40503 of the PV logger (the sun plus the import) goes to
// the telemetry as sl_load_power_kw, and the data stay ok.
func TestDualLoadIsTheBalance(t *testing.T) {
	values := map[string]float64{
		"active_pv_power_kw": 103, "active_ess_power_kw": 83, "grid_connected_active_power_kw": 82,
		"load_power_kw": 185, // 40503: 103 + 82, no battery
	}
	tick := buildTickFromValues("ze", TopologyDual, 1, 1, testTS, values, QualityOK)
	if tick.LoadPowerKw == nil || *tick.LoadPowerKw != 268 || tick.DataQuality != QualityOK {
		t.Fatalf("load %v, quality %s", tick.LoadPowerKw, tick.DataQuality)
	}
	if tick.Values[KeySLLoadPower] != 185 || tick.Values["load_power_kw"] != 268 {
		t.Fatalf("telemetry %v", tick.Values)
	}
	// Without a term of the balance there is no load: 40503 is not used.
	partial := buildTickFromValues("ze", TopologyDual, 1, 1, testTS, map[string]float64{"active_pv_power_kw": 103, "load_power_kw": 185}, QualityOK)
	if partial.LoadPowerKw != nil {
		t.Fatalf("load from 40503: %v", *partial.LoadPowerKw)
	}
	// One logger keeps its own 40503.
	single := buildTickFromValues("ab", TopologySingle, 1, 1, testTS, map[string]float64{"load_power_kw": 185, "active_pv_power_kw": 103}, QualityOK)
	if single.LoadPowerKw == nil || *single.LoadPowerKw != 185 {
		t.Fatalf("single logger %v", single.LoadPowerKw)
	}
}

// The spec's check (§5.4): two loggers, the sun 100 kW, the load really
// 265 kW, 40503 the sun plus the import, the PCC meter 2 s late. «Покривати
// споживання, до 300 кВт» comes to 165 kW and the import to 0 ± 10; to
// 100 kW — 100 and 65. «Заряд надлишком СЕС» at the sun 300 and the load
// 100 charges 200 kW, the import about 0.
func TestCoverOnTwoLoggersReachesTheLoad(t *testing.T) {
	run := func(cmd ManualCommand, pv, load float64) (setpoint, importKw float64) {
		sm := &loadSmoother{window: 5 * time.Second}
		var ess []float64 // the battery's actual power by second: it follows the setpoint
		kw := 0.0
		for i := 0; i < 60; i++ {
			ess = append(ess, kw)
			lagged := ess[max(0, len(ess)-3)] // the meter sees the battery 2 s late
			grid := load - pv - lagged
			tick := buildTickFromValues("ze", TopologyDual, 1, 1, testTS.Add(time.Duration(i)*time.Second), map[string]float64{
				"active_pv_power_kw": pv, "active_ess_power_kw": kw, "grid_connected_active_power_kw": grid,
				"load_power_kw": pv + grid, "soc_percent": 60,
			}, QualityOK)
			sm.smooth(&tick)
			s, _ := manualSetpoint(tick, cmd, 1720, 0)
			kw = s.kw
			importKw = load - pv - kw
		}
		return kw, importKw
	}
	if kw, imp := run(ManualCommand{Type: ManualCover, Value: 300}, 100, 265); math.Abs(kw-165) > 5 || math.Abs(imp) > 10 {
		t.Fatalf("cover to 300: setpoint %.1f, import %.1f", kw, imp)
	}
	if kw, imp := run(ManualCommand{Type: ManualCover, Value: 100}, 100, 265); kw != 100 || math.Abs(imp-65) > .5 {
		t.Fatalf("cover to 100: setpoint %.1f, import %.1f", kw, imp)
	}
	if kw, imp := run(ManualCommand{Type: ManualSolar, Value: 864}, 300, 100); math.Abs(kw+200) > 5 || math.Abs(imp) > 10 {
		t.Fatalf("solar charge: setpoint %.1f, import %.1f", kw, imp)
	}
}

func TestEssSignFlip(t *testing.T) {
	values := map[string]float64{"active_ess_power_kw": 75}
	tick := buildTickFromValues("ze", TopologyDual, -1, 1, testTS, values, QualityOK)
	if tick.ESSPowerKw == nil || *tick.ESSPowerKw != -75 {
		t.Fatalf("ess = %v, want -75 after sign flip", tick.ESSPowerKw)
	}
	// Raw value in Values stays unflipped for cloud ingest parity.
	if tick.Values["active_ess_power_kw"] != 75 {
		t.Fatalf("raw value must stay 75, got %v", tick.Values["active_ess_power_kw"])
	}
}

func TestSLAlarmWordsSixOrEight(t *testing.T) {
	six := testTick(map[string]float64{
		"sl_alarm_1": 0, "sl_alarm_2": 16, "sl_alarm_3": 0,
		"sl_alarm_4": 0, "sl_alarm_5": 0, "sl_alarm_6": 0,
	}, QualityOK)
	words, ok := six.SLAlarmWords()
	if !ok || len(words) != 6 || words[1] != 16 {
		t.Fatalf("six = %v ok=%v", words, ok)
	}
	if !six.SLAlarmActive() {
		t.Fatal("word 2 = 16 must be active")
	}

	eight := testTick(map[string]float64{
		"sl_alarm_1": 0, "sl_alarm_2": 0, "sl_alarm_3": 0,
		"sl_alarm_4": 0, "sl_alarm_5": 0, "sl_alarm_6": 0,
		"sl_alarm_7": 0, "sl_alarm_8": 1,
	}, QualityOK)
	words, ok = eight.SLAlarmWords()
	if !ok || len(words) != 8 || words[7] != 1 {
		t.Fatalf("eight = %v ok=%v", words, ok)
	}
	if !eight.SLAlarmActive() {
		t.Fatal("word 8 must be active")
	}
	hex := slAlarmHex(words)
	if len(hex) != 8 || hex[7] != "0x0001" {
		t.Fatalf("hex = %v", hex)
	}
}
