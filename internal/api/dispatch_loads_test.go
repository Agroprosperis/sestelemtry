package api

import (
	"strings"
	"testing"
	"time"

	"github.com/nesh/sestelemetry/internal/dispatch"
	"github.com/nesh/sestelemetry/internal/storage"
)

// ems_plan_block_client.md §5 «Межі»: with the grid — the import limit, the
// battery's discharge and the hour's PV (ЖЕ at 19:00 without PV: 2 564 кВт);
// without it — the generator with the battery and the PV (1 598 кВт); a site
// without a saved import limit — five times the most measured in 7 days.
func TestLoadLimits(t *testing.T) {
	env := dispatchTestEnv(t)
	env.islandMaxKw, env.genRatedKw = 576, 734
	env.inputs.PV[1] = 58
	env.inputs.OutageHours = map[int]float64{3: 1}
	if v, kind := env.loadLimit(0); v == nil || *v != 2564 || kind != "grid" {
		t.Fatalf("grid %v %s", v, kind)
	}
	if v, _ := env.loadLimit(1); *v != 2622 {
		t.Fatalf("with the sun %v", *v)
	}
	if v, kind := env.loadLimit(3); *v != 1598 || kind != "island" {
		t.Fatalf("without the grid %v %s", *v, kind)
	}
	env.importSet = false
	if v, kind := env.loadLimit(0); v != nil || kind != "usual" {
		t.Fatalf("no data %v", v)
	}
	env.loadMax7d = kwp(268)
	if v, _ := env.loadLimit(0); *v != 1340 {
		t.Fatalf("five times %v", *v)
	}

	env.importSet = true
	at := func(i int) time.Time { return env.start.Add(time.Duration(i) * time.Hour) }
	for _, c := range []struct {
		hours []storage.DispatchLoadChange
		want  string
	}{
		{[]storage.DispatchLoadChange{{TS: at(0), Kw: kwp(420)}, {TS: at(1), Kw: nil}}, ""},
		{[]storage.DispatchLoadChange{{TS: at(0), Kw: kwp(3000)}}, "Більше, ніж обʼєкт може взяти в ці години: до 2 564 кВт"},
		{[]storage.DispatchLoadChange{{TS: at(3), Kw: kwp(2000)}}, "Без мережі обʼєкт може взяти до 1 598 кВт"},
		{[]storage.DispatchLoadChange{{TS: at(0), Kw: kwp(-1)}}, "невідʼємне"},
		{[]storage.DispatchLoadChange{{TS: at(-1), Kw: kwp(1)}}, "Година поза планом"},
		{[]storage.DispatchLoadChange{{TS: at(0).Add(30 * time.Minute), Kw: kwp(1)}}, "Година поза планом"},
		{[]storage.DispatchLoadChange{{TS: at(0), Kw: kwp(1)}, {TS: at(0), Kw: kwp(2)}}, "Година поза планом"},
	} {
		if got := checkLoads(env, c.hours); !strings.Contains(strings.ReplaceAll(got, "\u00a0", " "), c.want) || (c.want == "") != (got == "") {
			t.Errorf("%+v: %q, want %q", c.hours, got, c.want)
		}
	}
}

// §5 «Сервер»: what the plan in force has with the same load only warns;
// what the draft brings blocks.
func TestExcuseLoad(t *testing.T) {
	res := dispatch.Result{Issues: []dispatch.Issue{
		{Hour: 2, Text: "імпорт 2 362 кВт перевищує ліміт 1 700 кВт", Blocking: true},
		{Hour: 4, Text: "ціль SOC недосяжна", Blocking: true},
	}}
	excuseLoad(&res, dispatch.Result{Issues: []dispatch.Issue{{Hour: 2, Text: "імпорт 2 362 кВт перевищує ліміт 1 700 кВт", Blocking: true}}})
	if res.Issues[0].Blocking || !res.Issues[1].Blocking {
		t.Fatalf("%+v", res.Issues)
	}
}

// The saved hours by UTC on the desk's hours; the typed ones over them.
func TestLoadsAt(t *testing.T) {
	start := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	v := storage.DispatchLoadVersion{Hours: []storage.DispatchLoadHour{{TS: start.Add(-time.Hour), Kw: 1}, {TS: start.Add(2 * time.Hour), Kw: 300}}}
	loads := loadsAt(v, start, 24)
	if loads[0] != nil || *loads[2] != 300 {
		t.Fatalf("%v", loads)
	}
	tried := withLoads(loads, []storage.DispatchLoadChange{{TS: start.Add(2 * time.Hour), Kw: nil}, {TS: start.Add(3 * time.Hour), Kw: kwp(600)}}, start)
	if tried[2] != nil || *tried[3] != 600 || *loads[2] != 300 {
		t.Fatalf("tried %v, saved %v", tried, loads)
	}
}

// ems_plan_block_client.md §12 п.9: one AUTO; with «Без мережі» on, the
// plan carries the outage rules' two numbers — a plan from before them
// takes the site's «Auto з відключеннями», the SOC minimum (off) where it
// was off; without «Без мережі» they are absent.
func TestOutageRulesInTheLimits(t *testing.T) {
	env := dispatchTestEnv(t)
	if cfg := sanitizeConstraints(env, env.defaults); cfg.StandingReservePct != nil || cfg.PreOutageTargetPct != nil {
		t.Fatalf("without «Без мережі» %+v", cfg)
	}
	env.offgrid = &offgridData{settings: offgridSettings{Apply: true, Auto: true, AutoReservePct: 50, AutoTargetPct: 90}}
	if cfg := sanitizeConstraints(env, env.defaults); *cfg.StandingReservePct != 50 || *cfg.PreOutageTargetPct != 90 {
		t.Fatalf("from the site's auto %+v", cfg)
	}
	env.offgrid.settings.Auto = false
	if cfg := sanitizeConstraints(env, env.defaults); *cfg.StandingReservePct != 20 || *cfg.PreOutageTargetPct != 20 {
		t.Fatalf("off %+v", cfg)
	}
	own := env.defaults
	own.StandingReservePct, own.PreOutageTargetPct = kwp(30), kwp(95)
	if cfg := sanitizeConstraints(env, own); *cfg.StandingReservePct != 30 || *cfg.PreOutageTargetPct != 90 {
		t.Fatalf("its own, clamped %+v", cfg)
	}
	if msg := dispatch.ValidateConstraints(env.site, own, env.exportCeiling); msg != "Заряд на початок відключення має бути від 20% до 90%." {
		t.Fatalf("validation %q", msg)
	}
}

// Both numbers at the SOC minimum are «вимкнено»: AUTO plans as without the
// rules — a site that had «Auto з відключеннями» off keeps its plan.
func TestOutageRulesOff(t *testing.T) {
	env := dispatchTestEnv(t)
	env.offgrid = &offgridData{settings: offgridSettings{Apply: true}}
	cfg := sanitizeConstraints(env, env.defaults)
	if env.outageRulesOn(cfg) {
		t.Fatalf("20/20 on: %+v", cfg)
	}
	cfg.StandingReservePct = kwp(50)
	if !env.outageRulesOn(cfg) {
		t.Fatal("50 % off")
	}
	env.offgrid.settings.Apply = false
	if env.outageRulesOn(cfg) {
		t.Fatal("without «Без мережі»")
	}
}
