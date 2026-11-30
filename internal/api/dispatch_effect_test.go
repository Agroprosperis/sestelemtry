package api

import (
	"math"
	"testing"

	"github.com/nesh/sestelemetry/internal/dispatch"
)

func effectModel(env *dispatchEnv, load float64) dispatch.Model {
	m := dispatch.Model{Loads: make([]*float64, dispatchFutureHours), Commands: make([]*dispatch.Command, dispatchFutureHours), Cfg: env.defaults}
	for i := range m.Loads {
		m.Loads[i] = kwp(load)
	}
	return m
}

func near(a, b float64) bool { return math.Abs(a-b) <= 0.2 }

func TestDispatchDayEffectsAccounting(t *testing.T) {
	env := dispatchTestEnv(t)
	m := effectModel(env, 300)
	res, err := dispatch.Simulate(env.inputs, m)
	if err != nil {
		t.Fatal(err)
	}
	days := dispatchDayEffects(env, m, res)
	// 18:00 UTC = 21:00 Kyiv: three hours left today, 21 tomorrow.
	if len(days) != 2 || days[0].Date != "2026-10-07" || days[0].Hours != 3 || days[1].Hours != 21 {
		t.Fatalf("days = %+v", days)
	}
	for _, d := range days {
		if !near(d.NetEffectUah, d.FlowsUah+d.SocCarryUah) {
			t.Errorf("%s: net %.1f != flows %.1f + carry %.1f", d.Date, d.NetEffectUah, d.FlowsUah, d.SocCarryUah)
		}
		dec := d.EssToLoadUah + d.EssToGridUah - d.GridChargeCostUah - d.PvChargeCostUah - d.DegradationUah
		if !near(dec, d.FlowsUah) {
			t.Errorf("%s: flows %.1f != decomposition %.1f", d.Date, d.FlowsUah, dec)
		}
		if !near(d.BaselineCostUah-d.PlanCostUah, d.FlowsUah) {
			t.Errorf("%s: baseline %.1f − plan %.1f != flows %.1f", d.Date, d.BaselineCostUah, d.PlanCostUah, d.FlowsUah)
		}
		if !near(d.DegradationUah, (d.EssToLoadKwh+d.EssToGridKwh)*env.site.Tariffs.DegradationUahPerKwh) {
			t.Errorf("%s: degradation %.1f for %.1f kWh discharged", d.Date, d.DegradationUah, d.EssToLoadKwh+d.EssToGridKwh)
		}
	}
	if days[0].SocClosePct != days[1].SocOpenPct {
		t.Errorf("SOC not continuous across midnight: %v → %v", days[0].SocClosePct, days[1].SocOpenPct)
	}
	if days[1].EssToLoadKwh <= 0 || days[1].FlowsUah <= 0 {
		t.Errorf("tomorrow should discharge into load profitably: %+v", days[1])
	}
}

func TestDispatchDayEffectsStopAtUnknownLoad(t *testing.T) {
	env := dispatchTestEnv(t)
	m := effectModel(env, 300)
	for i := 2; i < len(m.Loads); i++ {
		m.Loads[i] = nil
	}
	res, err := dispatch.Simulate(env.inputs, m)
	if err != nil {
		t.Fatal(err)
	}
	days := dispatchDayEffects(env, m, res)
	if len(days) != 1 || days[0].Hours != 2 {
		t.Fatalf("days = %+v, want today with the two known hours only", days)
	}
}

// ems_planner_offgrid.md §2.7: an island hour's discharge stands on the
// cautious sun; what the forecast would add is no export.
func TestDispatchDayEffectsIslandNoExport(t *testing.T) {
	env := dispatchTestEnv(t)
	env.inputs.OutageHours = map[int]float64{}
	for _, i := range []int{2, 3} {
		env.inputs.OutageHours[i] = 1
		env.inputs.PV[i] = 136
	}
	env.inputs.IslandRules, env.inputs.IslandFloorPct, env.inputs.LoadMarginPct = true, 20, 20
	env.inputs.IslandPV = map[int]float64{2: 2, 3: 2}
	m := effectModel(env, 146)
	m.Cfg.BlockExport = true
	res, err := dispatch.Simulate(env.inputs, m)
	if err != nil {
		t.Fatal(err)
	}
	if h := res.Hours[2]; math.Abs(*h.P-(146*1.2-2)) > .05 || h.PVPlan == nil || *h.PVPlan != 2 {
		t.Fatalf("island hour %+v", h)
	}
	for _, d := range dispatchDayEffects(env, m, res) {
		if d.EssToGridKwh > .05 {
			t.Errorf("%s: %.1f kWh to the grid with no grid", d.Date, d.EssToGridKwh)
		}
	}
}

func TestDispatchDayEffectsPvChargeFreeWithoutExport(t *testing.T) {
	env := dispatchTestEnv(t)
	for i := range env.inputs.PV {
		env.inputs.PV[i] = 500
	}
	m := effectModel(env, 100)
	m.Cfg.BlockExport = true
	res, err := dispatch.Simulate(env.inputs, m)
	if err != nil {
		t.Fatal(err)
	}
	days := dispatchDayEffects(env, m, res)
	charged := 0.0
	for _, d := range days {
		charged += d.ChargePvKwh
		if d.PvChargeCostUah != 0 {
			t.Errorf("%s: PV charge priced at %.1f with export blocked", d.Date, d.PvChargeCostUah)
		}
	}
	if charged <= 0 {
		t.Fatal("fixture should charge from PV surplus")
	}
}
