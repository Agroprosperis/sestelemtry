package api

import (
	"testing"
	"time"

	"github.com/nesh/sestelemetry/internal/dispatch"
	"github.com/nesh/sestelemetry/internal/offgrid"
	"github.com/nesh/sestelemetry/internal/storage"
)

// factEnv: 21:17 in Kyiv, the schedule's outage 21:00–23:00.
func factEnv(t *testing.T) *dispatchEnv {
	t.Helper()
	env := dispatchTestEnv(t)
	env.outages = []offgrid.Outage{{Start: env.start, End: env.start.Add(2 * time.Hour), Kind: "schedule"}}
	env.inputs.OutageHours = offgrid.OutageShares(env.outages, env.start, dispatchFutureHours)
	return env
}

func factModel(env *dispatchEnv) dispatch.Model {
	m := dispatch.Model{Loads: make([]*float64, 24), Commands: make([]*dispatch.Command, 24), Cfg: env.defaults}
	for i := range m.Loads {
		m.Loads[i] = kwp(300)
	}
	return m
}

// ems_planner_offgrid.md §2.5, «Як перевірити»: the schedule says an
// outage now, the IoT2050 says «Мережа». «Заряд 100 кВт» on this hour is
// applied with a warning and runs; the rest of the outage stays possible.
func TestOutageNotComeTakesCommands(t *testing.T) {
	env := factEnv(t)
	applySupplyFact(env, supplyFact{Mode: "grid", Since: env.start.Add(-3 * time.Hour)})
	if env.notCome == nil {
		t.Fatal("the outage under way with the grid there has not come")
	}
	if dispatch.OffGridHour(env.inputs, 0) || !dispatch.OffGridHour(env.inputs, 1) {
		t.Fatalf("outage hours %v: the current one is the grid's, the rest stays", env.inputs.OutageHours)
	}
	if got := notComeText(env); got != "відключення 21:00–23:00 за графіком не настало, мережа є" {
		t.Fatalf("line %q", got)
	}

	m := factModel(env)
	m.Commands[0] = &dispatch.Command{Type: dispatch.CmdFixed, Value: 100, Direction: "charge", ID: "c"}
	if msg := validateModel(env, m); msg != "" {
		t.Fatalf("refused: %q", msg)
	}
	if notes := dropOutageCommands(env, &m); len(notes) != 0 || m.Commands[0] == nil {
		t.Fatalf("dropped %v", notes)
	}
	res, err := simulateEnv(env, m)
	if err != nil {
		t.Fatal(err)
	}
	if p := *res.Hours[0].P; p > -99 || p < -101 {
		t.Fatalf("hour 0 P = %.1f, want the charge of 100", p)
	}
	blockers, warnings := splitIssues(res.Issues)
	want := "21:00–22:00: за графіком тут відключення; якщо мережа зникне, команда не виконається."
	if len(blockers) != 0 || !hasIssue(warnings, want) {
		t.Fatalf("blockers %+v, warnings %+v", blockers, warnings)
	}
	doc, _ := buildDispatchManifest(env, m, res, storage.DispatchVersion{Version: 7})
	if len(doc.ManualCommands) != 1 || !doc.ManualCommands[0].From.Equal(env.start) {
		t.Fatalf("manual %+v", doc.ManualCommands)
	}
	if iv := doc.Plan.Intervals; iv[0].Offgrid || !iv[1].Offgrid || iv[2].Offgrid {
		t.Fatalf("offgrid rows %v %v %v", iv[0].Offgrid, iv[1].Offgrid, iv[2].Offgrid)
	}

	// A command on the rest of it: taken with the warning, the hour
	// planned for the grid it would run on.
	m.Commands[1] = &dispatch.Command{Type: dispatch.CmdFixed, Value: 100, Direction: "charge", ID: "c"}
	if msg := validateModel(env, m); msg != "" {
		t.Fatalf("refused on the rest: %q", msg)
	}
	res, err = simulateEnv(env, m)
	if err != nil {
		t.Fatal(err)
	}
	if _, warnings = splitIssues(res.Issues); !hasIssue(warnings, "21:00–23:00: за графіком тут відключення; якщо мережа зникне, команда не виконається.") {
		t.Fatalf("warnings %+v", warnings)
	}
	doc, _ = buildDispatchManifest(env, m, res, storage.DispatchVersion{Version: 8})
	if len(doc.ManualCommands) != 1 || !doc.ManualCommands[0].Until.Equal(env.start.Add(2*time.Hour)) || doc.Plan.Intervals[1].Offgrid {
		t.Fatalf("manual %+v, row 1 offgrid %v", doc.ManualCommands, doc.Plan.Intervals[1].Offgrid)
	}
}

func hasIssue(xs []dispatch.Issue, text string) bool {
	for _, x := range xs {
		if x.Text == text {
			return true
		}
	}
	return false
}

// «Мережа» longer than 2 minutes, counted inside the outage; unknown or no
// link: the schedule.
func TestOutageNotComeNeedsTheFact(t *testing.T) {
	for _, tc := range []struct {
		name  string
		now   time.Duration // from the outage's start
		fact  supplyFact
		start time.Duration // the outage's start from the hour
		want  bool
	}{
		{"grid all along, a minute in", time.Minute, supplyFact{Mode: "grid", Since: time.Time{}}, 0, false},
		{"grid all along, two minutes in", 2 * time.Minute, supplyFact{Mode: "grid"}, 0, true},
		{"grid back a minute ago", 17 * time.Minute, supplyFact{Mode: "grid", Since: time.Date(2026, 10, 7, 18, 16, 0, 0, time.UTC)}, 0, false},
		{"unknown", 17 * time.Minute, supplyFact{Mode: "unknown"}, 0, false},
		{"no link", 17 * time.Minute, supplyFact{}, 0, false},
		{"the outage later in the hour", 17 * time.Minute, supplyFact{Mode: "grid"}, 30 * time.Minute, false},
	} {
		env := dispatchTestEnv(t)
		env.outages = []offgrid.Outage{{Start: env.start.Add(tc.start), End: env.start.Add(2 * time.Hour)}}
		env.inputs.OutageHours = offgrid.OutageShares(env.outages, env.start, dispatchFutureHours)
		env.now = env.start.Add(tc.now)
		applySupplyFact(env, tc.fact)
		if got := env.notCome != nil; got != tc.want {
			t.Errorf("%s: not come = %v", tc.name, got)
		}
		if env.notCome == nil && !dispatch.OffGridHour(env.inputs, 0) {
			t.Errorf("%s: the current hour left the schedule", tc.name)
		}
	}
}

// The grid gone off the schedule: the current hour is one without the
// grid, its command stops; the coming hours stay the grid's.
func TestGridGoneOffTheSchedule(t *testing.T) {
	env := dispatchTestEnv(t)
	applySupplyFact(env, supplyFact{Mode: "blackout", Since: env.now.Add(-5 * time.Minute)})
	if !dispatch.OffGridHour(env.inputs, 0) || dispatch.OffGridHour(env.inputs, 1) {
		t.Fatalf("outage hours %v", env.inputs.OutageHours)
	}
	m := factModel(env)
	m.Commands[1] = &dispatch.Command{Type: dispatch.CmdHold, ID: "h"}
	if msg := validateModel(env, m); msg != "" {
		t.Fatalf("the next hour: %q", msg)
	}
	m.Commands[0] = &dispatch.Command{Type: dispatch.CmdHold, ID: "h"}
	if msg := validateModel(env, m); msg != "21:00–22:00: мережі немає — команди на цю годину не приймаються." {
		t.Fatalf("message %q", msg)
	}
	notes := dropOutageCommands(env, &m)
	if len(notes) != 1 || notes[0] != "21:00–22:00: команду знято — мережі немає" || m.Commands[0] != nil || m.Commands[1] == nil {
		t.Fatalf("dropped %v", notes)
	}
}

// §2.6: the current hour is re-planned after the battery starts or stops,
// and each 5 minutes while it stands or strays from the plan.
func TestESSFactKey(t *testing.T) {
	at := time.Date(2026, 11, 30, 13, 46, 0, 0, time.UTC)
	later := at.Add(5 * time.Minute)
	if essKey("discharging", kwp(100), kwp(100), at) != essKey("discharging", kwp(104), kwp(100), later) {
		t.Fatal("following the plan: no re-plan")
	}
	if essKey("shutdown", nil, nil, at) == essKey("discharging", kwp(100), kwp(100), at) {
		t.Fatal("a stop: re-plan")
	}
	if essKey("shutdown", nil, nil, at) == essKey("shutdown", nil, nil, later) {
		t.Fatal("standing: each 5 min")
	}
	if essKey("charging", kwp(-60), kwp(-108), at) == essKey("charging", kwp(-60), kwp(-108), later) {
		t.Fatal("astray by over 10 %: each 5 min")
	}
}

// ems_planner_offgrid.md §2.4 on the site's clock: the warning says when
// the battery stops at the limit, and the plan is applied.
func TestFixedCommandStopsAtTheLimitWarns(t *testing.T) {
	env := dispatchTestEnv(t) // 21:00 in Kyiv
	env.inputs.StartKwh = 1720 * 0.88
	m := factModel(env)
	for i := range m.Loads {
		m.Loads[i] = kwp(0)
	}
	m.Commands[0] = &dispatch.Command{Type: dispatch.CmdFixed, Value: 400, Direction: "charge", ID: "c"}
	res, err := simulateEnv(env, m)
	if err != nil {
		t.Fatal(err)
	}
	blockers, warnings := splitIssues(res.Issues)
	if len(blockers) != 0 || !hasIssue(warnings, "400 кВт до 21:05, далі 0 кВт: заряд дійде до 90 %") {
		t.Fatalf("blockers %+v, warnings %+v", blockers, warnings)
	}
}

// The grid back after the IoT2050 had it gone: the last return after the
// last loss; none while it never went or is gone still.
// ems_planner_offgrid.md §2.5, answer of 03.12.2026: the outage came and
// the grid is back — the rest of the record plans with the grid, a
// command there without the warning.
func TestOutageOverPlansTheGrid(t *testing.T) {
	env := factEnv(t)
	applySupplyFact(env, supplyFact{Mode: "grid", Since: env.start.Add(5 * time.Minute)})
	if env.notCome == nil || !dispatch.OffGridHour(env.inputs, 1) {
		t.Fatalf("before: not come %v, hours %v", env.notCome, env.inputs.OutageHours)
	}
	back := env.start.Add(5 * time.Minute)
	env.gridBack = &back
	gridIsBack(env)
	if dispatch.OffGridHour(env.inputs, 0) || dispatch.OffGridHour(env.inputs, 1) {
		t.Fatalf("outage hours %v: the rest of the record is the grid's", env.inputs.OutageHours)
	}
	m := factModel(env)
	m.Commands[1] = &dispatch.Command{Type: dispatch.CmdFixed, Value: 100, Direction: "charge", ID: "c"}
	res, err := simulateEnv(env, m)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range res.Issues {
		if x.Outage {
			t.Fatalf("an outage warning over the grid's hours: %q", x.Text)
		}
	}
	if p := *res.Hours[1].P; p > -99 || p < -101 {
		t.Fatalf("hour 1 P = %.1f, want the charge of 100", p)
	}
}

func TestGridBackAfter(t *testing.T) {
	at := func(m int) time.Time { return time.Date(2026, 12, 1, 18, m, 0, 0, time.UTC) }
	ch := func(m int, from, to string) storage.SupplyChange {
		return storage.SupplyChange{Time: at(m), From: from, To: to}
	}
	for name, c := range map[string]struct {
		changes []storage.SupplyChange
		want    *time.Time
	}{
		"never went":   {nil, nil},
		"a transition": {[]storage.SupplyChange{ch(1, "grid", "transition"), ch(2, "transition", "grid")}, nil},
		"gone still":   {[]storage.SupplyChange{ch(3, "grid", "blackout"), ch(7, "blackout", "island")}, nil},
		"came and went": {[]storage.SupplyChange{ch(3, "grid", "blackout"), ch(7, "blackout", "island"),
			ch(50, "island", "blackout"), ch(52, "blackout", "grid")}, timePtr(at(52))},
		"ze 01.12, then a restart": {[]storage.SupplyChange{ch(2, "grid", "blackout"), ch(7, "blackout", "island"),
			ch(124, "island", "blackout"), ch(124, "blackout", "grid"), ch(744, "unknown", "grid")}, timePtr(at(124))},
		"twice": {[]storage.SupplyChange{ch(3, "grid", "island"), ch(10, "island", "grid"),
			ch(20, "grid", "generator"), ch(40, "generator", "grid")}, timePtr(at(40))},
	} {
		got := gridBackAfter(c.changes)
		if (got == nil) != (c.want == nil) || got != nil && !got.Equal(*c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

func timePtr(t time.Time) *time.Time { return &t }

// ems_offgrid_block_ui.md §13 п. 8: on 02.12 the desk read «відключення
// 20:02–22:00 за графіком не настало, мережа є» of a record from 01.12,
// 20:02 to 02.12, 22:00 — an outage off the schedule that came at
// 20:02:58 and was over at 22:04:54. The line now has the dates, the
// kind, and says the grid came back.
func TestNotComeTextSaysWhatHappened(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Kyiv")
	kyiv := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, loc) }
	env := &dispatchEnv{loc: loc, now: kyiv(2, 10, 0)}
	env.notCome = &offgrid.Outage{Start: kyiv(1, 20, 2), End: kyiv(2, 22, 0), Kind: "other"}
	back := kyiv(1, 22, 4)
	env.gridBack = &back
	if got := notComeText(env); got != "позапланове відключення 01.12 20:02 – 22:00: мережа повернулась раніше, 01.12 о 22:04" {
		t.Fatalf("came and over: %q", got)
	}
	env.gridBack = nil
	if got := notComeText(env); got != "позапланове відключення 01.12 20:02 – 22:00 не настало, мережа є" {
		t.Fatalf("not come: %q", got)
	}
	// §14.10 п.79: across midnight as the block's row says it.
	env.now = kyiv(1, 21, 0)
	if got := notComeText(env); got != "позапланове відключення 20:02 – завтра 22:00 не настало, мережа є" {
		t.Fatalf("to tomorrow: %q", got)
	}
	env.now = kyiv(1, 20, 30)
	env.notCome = &offgrid.Outage{Start: kyiv(1, 20, 0), End: kyiv(2, 0, 0), Kind: offgrid.KindSchedule}
	if got := notComeText(env); got != "відключення 20:00–00:00 за графіком не настало, мережа є" {
		t.Fatalf("to midnight: %q", got)
	}
	back = kyiv(1, 20, 25)
	env.gridBack = &back
	if got := notComeText(env); got != "відключення 20:00–00:00 за графіком: мережа повернулась раніше, о 20:25" {
		t.Fatalf("back today: %q", got)
	}
}
