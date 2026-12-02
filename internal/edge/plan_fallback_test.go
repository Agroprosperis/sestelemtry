package edge

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// fallbackCase is ЖЕ in «Auto з відключеннями»: the plan discharges
// 200 kW this hour; the edge's parameter on.
func fallbackCase(t *testing.T) (*Config, *Manifest) {
	t.Helper()
	cfg := zeCfg(t)
	cfg.Control.PlanFallbackEnabled = true
	m := zeManifest(testTS, 850)
	m.Preset = PresetEconomicArbitrage
	m.Limits.EssChargeMaxKw = 864
	m.Offgrid = &ManifestOffgrid{Auto: true}
	m.Plan = &Plan{Granularity: "1h", Intervals: []PlanInterval{{TS: testTS.Truncate(time.Hour), EssKw: 200}}}
	return cfg, m
}

func expired(m *Manifest) *Manifest {
	c := *m
	c.ValidUntil = testTS.Add(-time.Minute)
	return &c
}

// ems_planner_offgrid.md §2.10 rule 5: the manifest out of force — the
// battery charges on the grid at the most allowed (40490 800 kW), to
// the reserve; the consoles see the mode and why.
func TestPlanFallbackManifestExpired(t *testing.T) {
	cfg, m := fallbackCase(t)
	d, _ := decideLive(controlTick(nil), expired(m), cfg, nil, 0)
	if d.ReasonCode != "plan_fallback_reserve" || d.PlanSource != PlanSourceFallbackReserve || d.PBessVirtualKw != -800 {
		t.Fatalf("expired: %s / %s, %.1f kW (%s)", d.ReasonCode, d.PlanSource, d.PBessVirtualKw, d.Rationale)
	}
	if d.FallbackWhy != "manifest не чинний" || !strings.Contains(d.Rationale, "заряд до резерву 90 %") {
		t.Fatalf("why %q, rationale %q", d.FallbackWhy, d.Rationale)
	}
}

// Off by default, and only on a site in «Auto з відключеннями»: the old
// fallback, self-consumption.
func TestPlanFallbackNeedsTheParameterAndTheMode(t *testing.T) {
	cfg, m := fallbackCase(t)
	cfg.Control.PlanFallbackEnabled = false
	if d, _ := decideLive(controlTick(nil), expired(m), cfg, nil, time.Hour); d.ReasonCode == "plan_fallback_reserve" || d.PBessVirtualKw < 0 {
		t.Fatalf("parameter off: %s, %.1f kW", d.ReasonCode, d.PBessVirtualKw)
	}
	cfg.Control.PlanFallbackEnabled = true
	m.Offgrid = nil
	if d, _ := decideLive(controlTick(nil), expired(m), cfg, nil, time.Hour); d.ReasonCode == "plan_fallback_reserve" || d.PBessVirtualKw < 0 {
		t.Fatalf("plain AUTO site: %s, %.1f kW", d.ReasonCode, d.PBessVirtualKw)
	}
}

// The cloud silent for plan_fallback_after: the reserve, though the plan
// is still in force; a minute less, the plan.
func TestPlanFallbackCloudSilent(t *testing.T) {
	cfg, m := fallbackCase(t)
	if d, _ := decideLive(controlTick(nil), m, cfg, nil, 14*time.Minute); d.ReasonCode != "plan_discharge" {
		t.Fatalf("14 min: %s (%s)", d.ReasonCode, d.Rationale)
	}
	d, _ := decideLive(controlTick(nil), m, cfg, nil, 15*time.Minute)
	if d.ReasonCode != "plan_fallback_reserve" || d.FallbackWhy != "немає зв'язку з хмарою 15 хв" || d.PBessVirtualKw != -800 {
		t.Fatalf("15 min: %s %q, %.1f kW", d.ReasonCode, d.FallbackWhy, d.PBessVirtualKw)
	}
	// Replay has no cloud: Decide never counts it silent.
	if d, _ := Decide(controlTick(nil), m, cfg); d.ReasonCode != "plan_discharge" {
		t.Fatalf("replay: %s", d.ReasonCode)
	}
}

// No plan for the hour: the reserve rather than self-consumption.
func TestPlanFallbackNoPlanForTheHour(t *testing.T) {
	cfg, m := fallbackCase(t)
	m.Plan.Intervals[0].TS = testTS.Add(-3 * time.Hour).Truncate(time.Hour)
	d, _ := decideLive(controlTick(nil), m, cfg, nil, 0)
	if d.ReasonCode != "plan_fallback_reserve" || d.FallbackWhy != "плану на цю годину немає" {
		t.Fatalf("no interval: %s %q", d.ReasonCode, d.FallbackWhy)
	}
}

// At the reserve the battery holds, a deficit or not: it never
// discharges; just under it the charge slows down.
func TestPlanFallbackHoldsAtTheReserve(t *testing.T) {
	cfg, m := fallbackCase(t)
	d, _ := decideLive(controlTick(map[string]float64{"soc_percent": 90, "load_power_kw": 500, "grid_connected_active_power_kw": 400}), expired(m), cfg, nil, 0)
	if d.PBessVirtualKw != 0 || !strings.Contains(d.Rationale, "тримаю резерв 90 %") {
		t.Fatalf("at 90 %%: %.1f kW (%s)", d.PBessVirtualKw, d.Rationale)
	}
	d, _ = decideLive(controlTick(map[string]float64{"soc_percent": 89}), expired(m), cfg, nil, 0)
	if d.PBessVirtualKw != -400 {
		t.Fatalf("at 89 %%: %.1f kW, want half of 800", d.PBessVirtualKw)
	}
	cfg.Limits.Bess.SocMaxEconomicPct = 95
	d, _ = decideLive(controlTick(map[string]float64{"soc_percent": 92}), expired(m), cfg, nil, 0)
	if d.PBessVirtualKw != 0 {
		t.Fatalf("above the reserve, at 92 %%: %.1f kW", d.PBessVirtualKw)
	}
}

// The charge stays within the site's import limit, 1700 kW.
func TestPlanFallbackImportLimit(t *testing.T) {
	cfg, m := fallbackCase(t)
	d, _ := decideLive(controlTick(map[string]float64{"load_power_kw": 1500, "grid_connected_active_power_kw": 1500, "active_pv_power_kw": 0}), expired(m), cfg, nil, 0)
	if d.PBessVirtualKw != -200 || !strings.Contains(strings.Join(d.Clamps, ";"), "ліміт імпорту 1700 кВт") {
		t.Fatalf("1500 kW of load: %.1f kW, clamps %v", d.PBessVirtualKw, d.Clamps)
	}
}

// The operator's block in force wins over the silence, with its own
// limits: a charge keeps to the target import, not the import limit.
func TestPlanFallbackManualFirst(t *testing.T) {
	cfg, m := fallbackCase(t)
	m.ManualCommands = []ManualCommand{{ID: "c1", Type: ManualHold, From: testTS.Add(-time.Hour), Until: testTS.Add(time.Hour)}}
	d, _ := decideLive(controlTick(nil), m, cfg, nil, time.Hour)
	if d.ReasonCode == "plan_fallback_reserve" || d.ManualCommandID != "c1" {
		t.Fatalf("manual block: %s, %s", d.ReasonCode, d.ManualCommandID)
	}
	m.ManualCommands[0] = ManualCommand{ID: "c2", Type: ManualFixed, Value: 800, Direction: "charge", From: testTS.Add(-time.Hour), Until: testTS.Add(time.Hour)}
	busy := controlTick(map[string]float64{"load_power_kw": 1500, "grid_connected_active_power_kw": 1500, "active_pv_power_kw": 0})
	d, _ = decideLive(busy, m, cfg, nil, time.Hour)
	if d.ManualCommandID != "c2" || d.PBessVirtualKw != -100 {
		t.Fatalf("manual charge at 1500 kW of load: %s, %.1f kW, want −100 (target import 1600)", d.ManualCommandID, d.PBessVirtualKw)
	}
}

// The journal: the start once, with why; the end when the plan is back.
// The silence counts from the first tick, then from the cloud's answer.
func TestPlanFallbackJournalAndSilence(t *testing.T) {
	cfg, _ := fallbackCase(t)
	s := writeService(t, cfg)
	ctx := context.Background()
	if d := s.cloudSilent(testTS); d != 0 {
		t.Fatalf("first tick: %s", d)
	}
	if d := s.cloudSilent(testTS.Add(10 * time.Minute)); d != 10*time.Minute {
		t.Fatalf("no answer yet: %s", d)
	}
	s.lastCloudOK.Store(testTS.Add(8 * time.Minute).UnixNano())
	if d := s.cloudSilent(testTS.Add(10 * time.Minute)); d != 2*time.Minute {
		t.Fatalf("after an answer: %s", d)
	}

	fb := Decision{PlanSource: PlanSourceFallbackReserve, FallbackWhy: "немає зв'язку з хмарою 15 хв"}
	s.journalFallback(ctx, testTS, fb)
	s.journalFallback(ctx, testTS.Add(time.Second), fb)
	if evs := eventsOf(t, s, EvPlanFallbackReserve); len(evs) != 1 || evs[0] != "плану немає — тримаю резерв 90 % (немає зв'язку з хмарою 15 хв)" {
		t.Fatalf("start: %q", evs)
	}
	s.journalFallback(ctx, testTS.Add(2*time.Second), Decision{PlanSource: "manifest"})
	if evs := eventsOf(t, s, EvPlanFallbackEnd); len(evs) != 1 {
		t.Fatalf("end: %q", evs)
	}
}

// The cloud counts as answering only when the manifest poll gets an
// answer — «nothing new» (304) too; an error is silence.
func TestCloudAnswerIsTheManifestPoll(t *testing.T) {
	t.Setenv("EMS_TEST_TOKEN", "tok-123")
	for _, c := range []struct {
		status int
		heard  bool
	}{{http.StatusNotModified, true}, {http.StatusInternalServerError, false}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(c.status) }))
		cfg, _ := fallbackCase(t)
		cfg.Manifest.PollInterval = 10 * time.Millisecond
		s := writeService(t, cfg)
		s.client = NewUplinkClient(uplinkCfg(srv.URL))
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		go s.runManifestFetcher(ctx, make(chan Event, 8))
		for ctx.Err() == nil && s.lastCloudOK.Load() == 0 {
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
		srv.Close()
		if heard := s.lastCloudOK.Load() > 0; heard != c.heard {
			t.Fatalf("HTTP %d: heard %v", c.status, heard)
		}
	}
}
