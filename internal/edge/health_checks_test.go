package edge

import (
	"testing"
	"time"
)

// Each health check's verdict, OK and severity both: the consoles read
// the severity, the root OK reads the pair.
func TestHealthCheckVerdicts(t *testing.T) {
	base := map[string]float64{
		"active_pv_power_kw": 0, "load_power_kw": 300, "soc_percent": 60,
		"active_ess_power_kw": 0, "pcs_shutdown": 0, "pcs_in_operation": 1,
		"grid_connected_active_power_kw": 300,
	}
	with := func(kv map[string]float64) map[string]float64 {
		out := map[string]float64{}
		for k, v := range base {
			out[k] = v
		}
		for k, v := range kv {
			out[k] = v
		}
		return out
	}
	for _, c := range []struct {
		name, id string
		values   map[string]float64
		quality  string
		ok       bool
		sev      string
	}{
		{"data fresh", "data_quality", base, QualityOK, true, CheckOK},
		{"data stale", "data_quality", base, QualityStale, false, CheckWarning},
		{"SOC in the window", "soc_band", base, QualityOK, true, CheckOK},
		{"SOC over the window", "soc_band", with(map[string]float64{"soc_percent": 95}), QualityOK, false, CheckWarning},
		{"SOC under the window", "soc_band", with(map[string]float64{"soc_percent": 10}), QualityOK, false, CheckWarning},
		{"PCS shut down", "pcs", with(map[string]float64{"pcs_shutdown": 1, "pcs_in_operation": 0}), QualityOK, false, CheckAlarm},
		{"PCS running", "pcs", base, QualityOK, true, CheckOK},
		{"import under the limit", "grid_limit", base, QualityOK, true, CheckOK},
		{"import over the limit", "grid_limit", with(map[string]float64{"grid_connected_active_power_kw": 960}), QualityOK, false, CheckAlarm},
	} {
		t.Run(c.name, func(t *testing.T) {
			tick := testTick(c.values, c.quality)
			h := healthTestService(testCfg(), &tick, nil).buildHealth(testTS)
			got := findCheck(t, h, c.id)
			if got == nil || got.OK != c.ok || got.Severity != c.sev {
				t.Fatalf("%s = %+v, want ok=%v %s", c.id, got, c.ok, c.sev)
			}
			if !c.ok && h.OK {
				t.Fatal("the root OK stays true")
			}
		})
	}
}

// A logger that answered once and went silent is an alarm, not OK.
func TestHealthLoggerSilent(t *testing.T) {
	tick := testTick(map[string]float64{"soc_percent": 60}, QualityOK)
	s := healthTestService(testCfg(), &tick, nil)
	s.devPollOK.Store("mock", testTS.Add(-time.Hour).Unix())
	if c := findCheck(t, s.buildHealth(testTS), "sl_all"); c == nil || c.OK || c.Severity != CheckAlarm || c.Actual != "останній poll застарів" {
		t.Fatalf("sl_all = %+v", c)
	}
}

// One inverter in fault reddens the fleet; all on the grid is OK.
func TestHealthInverterFault(t *testing.T) {
	cfg := testCfg()
	cfg.Diagnostics.Inverters.DeviceAddresses = []int{12, 13}
	cfg.Diagnostics.Inverters.PollInterval = 30 * time.Second
	tick := testTick(map[string]float64{"soc_percent": 60}, QualityOK)
	s := healthTestService(cfg, &tick, nil)
	s.lastInverters.Store(&inverterFleet{TS: testTS, Inverters: []InverterSnapshot{{Class: InvOnGrid}, {Class: InvFault}}})
	if c := findCheck(t, s.buildHealth(testTS), "inverters"); c == nil || c.OK || c.Severity != CheckAlarm {
		t.Fatalf("one in fault: %+v", c)
	}
	s.lastInverters.Store(&inverterFleet{TS: testTS, Inverters: []InverterSnapshot{{Class: InvOnGrid}, {Class: InvOnGrid}}})
	h := s.buildHealth(testTS)
	if c := findCheck(t, h, "inverters"); c == nil || !c.OK || c.Severity != CheckOK || len(h.Inverters) != 2 {
		t.Fatalf("all on the grid: %+v, fleet %d", c, len(h.Inverters))
	}
}
