package api

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/nesh/sestelemetry/internal/dispatch"
	"github.com/nesh/sestelemetry/internal/economics"
	"github.com/nesh/sestelemetry/internal/offgrid"
	"github.com/nesh/sestelemetry/internal/storage"
)

func dispatchTestEnv(t *testing.T) *dispatchEnv {
	t.Helper()
	loc, _ := time.LoadLocation("Europe/Kyiv")
	start := time.Date(2026, 10, 7, 18, 0, 0, 0, time.UTC)
	ceiling := 850.0
	env := &dispatchEnv{
		siteID: "ze", loc: loc, tz: "Europe/Kyiv", now: start.Add(17 * time.Minute), start: start,
		site: dispatch.Site{
			CapacityKwh: 1720, ChargeKw: 864, DischargeKw: 864, ImportKw: 1700, SocMinPct: 20, SocMaxPct: 90,
			Tariffs: economics.Tariffs{DistributionUahPerKwh: 2.75218, TransmissionUahPerKwh: 0.74291, ExportDiscount: 0.05, DegradationUahPerKwh: 0.6, RoundtripEfficiency: 0.913},
		},
		importSet: true, exportRegime: exportRegimeSelfProduction, exportCeiling: &ceiling,
	}
	env.params.PvRatedKw = 600
	env.defaults = dispatch.Constraints{ReservePct: 20, GridCharge: true, EssSale: true, ImportCapKw: 1700, ExportCapKw: copyKw(&ceiling)}
	env.inputs = dispatch.Inputs{Site: env.site, StartKwh: 860, PV: make([]float64, dispatchFutureHours), Rdn: make([]*float64, dispatchFutureHours)}
	for i := range env.inputs.Rdn {
		p := 5.0 + float64(i%6)
		env.inputs.Rdn[i] = &p
	}
	return env
}

func kwp(v float64) *float64 { return &v }

// ems_planner_offgrid.md §2.8 п. 3, «Як перевірити»: a command over the
// limit on a later hour greys «Підтвердити»; the current hour alone goes
// over the applied plan, and nothing of the later hour with it.
func TestCurrentHourOnly(t *testing.T) {
	env := dispatchTestEnv(t)
	cfg := env.defaults
	cfg.ImportCapKw = 500
	draft := dispatch.Model{Loads: make([]*float64, dispatchFutureHours), Commands: make([]*dispatch.Command, dispatchFutureHours), Cfg: cfg}
	for i := range draft.Loads {
		draft.Loads[i] = kwp(100)
	}
	draft.Commands[0] = &dispatch.Command{Type: dispatch.CmdFixed, Value: 300, Direction: "discharge", ID: "now"}
	draft.Commands[2] = &dispatch.Command{Type: dispatch.CmdFixed, Value: 864, Direction: "charge", ID: "later"}
	if msg := validateModel(env, draft); msg != "" {
		t.Fatal(msg)
	}
	res, err := simulateEnv(env, draft)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := splitIssues(res.Issues); len(b) != 1 || b[0].Hour != 2 {
		t.Fatalf("draft blockers %+v", b)
	}

	applied := dispatch.Model{Loads: make([]*float64, dispatchFutureHours), Commands: make([]*dispatch.Command, dispatchFutureHours), Cfg: env.defaults}
	for i := range applied.Loads {
		applied.Loads[i] = kwp(90)
	}
	m := currentHourOnly(applied, draft)
	// ems_plan_block_client.md §5: the load is the saved one, the draft's
	// hour gives its command only.
	if m.Commands[0].ID != "now" || *m.Loads[0] != 90 || m.Commands[2] != nil || *m.Loads[2] != 90 || m.Cfg.ImportCapKw != 1700 {
		t.Fatalf("current hour only: %+v", m)
	}
	if applied.Commands[0] != nil || *applied.Loads[0] != 90 {
		t.Fatal("the applied plan changed")
	}
	res, err = simulateEnv(env, m)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := splitIssues(res.Issues); len(b) != 0 || math.Abs(*res.Hours[0].P-300) > .05 {
		t.Fatalf("blockers %+v, hour 0 %+v", b, res.Hours[0])
	}
}

// The edge's hard export ceiling is the site's «Налаштування» whatever
// the stored desk version says; only a lower desk cap lowers it.
func TestManifestExportCeilingFromSettings(t *testing.T) {
	env := dispatchTestEnv(t)
	for _, tc := range []struct {
		name string
		cfg  dispatch.Constraints
		want float64
	}{
		{"desk cap cleared", dispatch.Constraints{ReservePct: 20, ImportCapKw: 1700}, 850},
		{"export blocked", dispatch.Constraints{ReservePct: 20, ImportCapKw: 1700, BlockExport: true, ExportCapKw: kwp(500)}, 850},
		{"lower desk cap", dispatch.Constraints{ReservePct: 20, ImportCapKw: 1700, EssSale: true, ExportCapKw: kwp(500)}, 500},
		{"desk cap at the ceiling", dispatch.Constraints{ReservePct: 20, ImportCapKw: 1700, EssSale: true, ExportCapKw: kwp(850)}, 850},
	} {
		m := dispatch.Model{Loads: make([]*float64, 24), Commands: make([]*dispatch.Command, 24), Cfg: sanitizeConstraints(env, tc.cfg)}
		res, err := dispatch.Simulate(env.inputs, m)
		if err != nil {
			t.Fatal(err)
		}
		doc, _ := buildDispatchManifest(env, m, res, storage.DispatchVersion{Version: 5})
		if doc.GridLimits.ExportCapKw != tc.want {
			t.Fatalf("%s: export_cap_kw = %v, want %v", tc.name, doc.GridLimits.ExportCapKw, tc.want)
		}
	}
	env.exportCeiling = nil
	m := dispatch.Model{Loads: make([]*float64, 24), Commands: make([]*dispatch.Command, 24), Cfg: sanitizeConstraints(env, env.defaults)}
	res, _ := dispatch.Simulate(env.inputs, m)
	if doc, _ := buildDispatchManifest(env, m, res, storage.DispatchVersion{}); doc.GridLimits.ExportCapKw != 0 {
		t.Fatalf("no export regime: export_cap_kw = %v, want none", doc.GridLimits.ExportCapKw)
	}
}

func TestDispatchStoredModelRoundTrip(t *testing.T) {
	start := time.Date(2026, 10, 7, 18, 0, 0, 0, time.UTC)
	m := dispatch.Model{Loads: make([]*float64, 24), Commands: make([]*dispatch.Command, 24), Cfg: dispatch.Constraints{ReservePct: 25}}
	m.Loads[0], m.Loads[1], m.Loads[2] = kwp(200), kwp(0), kwp(150)
	cover := dispatch.Command{Type: dispatch.CmdCover, Value: 300, ID: "b-cover"}
	for i := 0; i < 3; i++ {
		c := cover
		m.Commands[i] = &c
	}
	target := dispatch.Command{Type: dispatch.CmdTarget, Value: 80, ID: "b-target"}
	m.Commands[5] = &target

	sm := storedFromModel(m, start)
	if len(sm.Loads) != 3 || len(sm.Blocks) != 2 {
		t.Fatalf("stored = %+v, want 3 loads (0 kept) and 2 blocks", sm)
	}
	if !sm.Blocks[0].Until.Equal(start.Add(3 * time.Hour)) {
		t.Fatalf("cover block until = %v, want +3h", sm.Blocks[0].Until)
	}
	raw, _ := json.Marshal(sm)
	var back dispatchStoredModel
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	// Two hours later: the first two hours are gone, the cover block
	// keeps its last hour, the target sits at index 3.
	later := modelFromStored(back, start.Add(2*time.Hour), 24)
	if later.Loads[0] == nil || *later.Loads[0] != 150 || later.Loads[1] != nil {
		t.Fatalf("loads after 2 h = %v", later.Loads[:3])
	}
	if later.Commands[0] == nil || later.Commands[0].Type != dispatch.CmdCover || later.Commands[1] != nil {
		t.Fatalf("cover remainder = %+v %+v", later.Commands[0], later.Commands[1])
	}
	if later.Commands[3] == nil || later.Commands[3].Type != dispatch.CmdTarget {
		t.Fatalf("target = %+v, want at index 3", later.Commands[3])
	}
}

func TestDispatchDraftAlignsToServerHour(t *testing.T) {
	start := time.Date(2026, 10, 7, 18, 0, 0, 0, time.UTC)
	req := dispatchDraftRequest{StartHour: start.Add(-time.Hour), Loads: []*float64{kwp(1), kwp(2), kwp(3)}}
	m, err := req.model(start)
	if err != nil {
		t.Fatal(err)
	}
	if *m.Loads[0] != 2 || *m.Loads[1] != 3 || m.Loads[2] != nil {
		t.Fatalf("aligned loads = %v, want the elapsed hour dropped", m.Loads[:3])
	}
	if _, err := (dispatchDraftRequest{StartHour: start.Add(time.Hour)}).model(start); err == nil {
		t.Fatal("a draft from the future must be rejected")
	}
}

func TestSanitizeConstraintsFollowsEnvelope(t *testing.T) {
	env := dispatchTestEnv(t)
	cfg := sanitizeConstraints(env, dispatch.Constraints{ReservePct: 5, ImportCapKw: 5000, EssSale: true, ExportCapKw: kwp(1700)})
	if cfg.ReservePct != 20 || cfg.ImportCapKw != 1700 || *cfg.ExportCapKw != 850 {
		t.Fatalf("sanitized = %+v, want reserve 20, import 1700, export 850", cfg)
	}
	// A cap the operator cleared stays cleared: export off, not the ceiling.
	cfg = sanitizeConstraints(env, dispatch.Constraints{ReservePct: 30, ImportCapKw: 900, EssSale: true})
	if cfg.ExportCapKw != nil || cfg.EssSale {
		t.Fatalf("cleared cap: %+v, want no cap and ESS sale off", cfg)
	}
	env.exportCeiling = nil
	cfg = sanitizeConstraints(env, dispatch.Constraints{ReservePct: 30, ImportCapKw: 900, EssSale: true, ExportCapKw: kwp(400)})
	if cfg.ExportCapKw != nil || cfg.EssSale {
		t.Fatalf("no regime: %+v, want export cap cleared and ESS sale off", cfg)
	}
}

func TestExportCeilingByRegime(t *testing.T) {
	s := &EdgeSiteSettings{GridImportKw: 1700}
	if s.exportCeilingKw() != nil {
		t.Fatal("no regime must give no ceiling")
	}
	s.ExportRegime = exportRegimeSelfProduction
	if v := s.exportCeilingKw(); v == nil || *v != 850 {
		t.Fatalf("self production = %v, want 850", v)
	}
	s.ExportRegime = exportRegimeStorage
	s.ExportPccKw = 1200
	if v := s.exportCeilingKw(); v == nil || *v != 1200 {
		t.Fatalf("storage capped by PCC = %v, want 1200", v)
	}
	if err := (&EdgeSiteSettings{ExportRegime: "half"}).validate(); err == nil {
		t.Fatal("unknown regime must be rejected")
	}
}

func TestBuildDispatchManifest(t *testing.T) {
	env := dispatchTestEnv(t)
	m := dispatch.Model{Loads: make([]*float64, 24), Commands: make([]*dispatch.Command, 24), Cfg: env.defaults}
	for i := 0; i < 4; i++ {
		m.Loads[i] = kwp(250)
	}
	exp := dispatch.Command{Type: dispatch.CmdExport, Value: 300, ID: "b-exp"}
	m.Commands[1] = &exp
	res, err := dispatch.Simulate(env.inputs, m)
	if err != nil {
		t.Fatal(err)
	}
	doc, run := buildDispatchManifest(env, m, res, storage.DispatchVersion{Version: 3, ConfirmedBy: "op@x"})
	if doc.Plan == nil || len(doc.Plan.Intervals) != 4 || len(run) != 4 {
		t.Fatalf("plan = %+v, want 4 known hours", doc.Plan)
	}
	if doc.Plan.Intervals[1].Action != "export" || doc.Plan.Intervals[1].EssKw < 549.9 {
		t.Fatalf("export hour = %+v, want ~550 kW export", doc.Plan.Intervals[1])
	}
	// ems_planner_offgrid.md §2.9: the discharge in its two parts — the
	// load's 250 kW and the sold 300 kW; no parts on other hours.
	if iv := doc.Plan.Intervals[1]; iv.DischargeLoadKw == nil || iv.DischargeExportKw == nil ||
		*iv.DischargeLoadKw+*iv.DischargeExportKw != iv.EssKw || *iv.DischargeExportKw < 299.9 || *iv.DischargeLoadKw < 249.9 {
		t.Fatalf("export hour parts = %v / %v of %v", iv.DischargeLoadKw, iv.DischargeExportKw, iv.EssKw)
	}
	for i, iv := range doc.Plan.Intervals {
		if iv.EssKw <= 0.5 && (iv.DischargeLoadKw != nil || iv.DischargeExportKw != nil) {
			t.Fatalf("hour %d without a discharge has parts: %+v", i, iv)
		}
	}
	if !doc.ExportAllowed || doc.Source != "dispatch" || doc.SocPolicy.MinEconomicPct != 20 {
		t.Fatalf("manifest header = %+v", doc)
	}
	again, _ := buildDispatchManifest(env, m, res, storage.DispatchVersion{Version: 3, ConfirmedBy: "op@x"})
	if again.ManifestID != doc.ManifestID {
		t.Fatal("same plan must hash to the same manifest id")
	}
	if run[1].Command == nil || run[1].ExportKw < 299.9 {
		t.Fatalf("run hour 1 = %+v", run[1])
	}
	// The block itself reaches the edge too, to be carried out live.
	if len(doc.ManualCommands) != 1 {
		t.Fatalf("manual_commands = %+v", doc.ManualCommands)
	}
	if b := doc.ManualCommands[0]; b.ID != "b-exp" || b.Type != "export" || b.Value != 300 ||
		!b.From.Equal(env.start.Add(time.Hour)) || !b.Until.Equal(env.start.Add(2*time.Hour)) || b.ConfirmedBy != "op@x" {
		t.Fatalf("block = %+v", b)
	}

	// No known load → empty plan: the edge runs self-consumption.
	empty := dispatch.Model{Loads: make([]*float64, 24), Commands: make([]*dispatch.Command, 24), Cfg: env.defaults}
	res, _ = dispatch.Simulate(env.inputs, empty)
	doc, run = buildDispatchManifest(env, empty, res, storage.DispatchVersion{})
	if doc.Plan != nil || len(run) != 0 || len(doc.ManualCommands) != 0 {
		t.Fatalf("empty model published a plan: %+v / %+v", doc.Plan, doc.ManualCommands)
	}

	// Without a load the commands still go out: two hours of one fixed
	// block merge, a later hold is its own block.
	fixed := dispatch.Command{Type: dispatch.CmdFixed, Value: 100, Direction: "charge"}
	hold := dispatch.Command{Type: dispatch.CmdHold}
	empty.Commands[2], empty.Commands[3], empty.Commands[5] = &fixed, &fixed, &hold
	res, _ = dispatch.Simulate(env.inputs, empty)
	doc, _ = buildDispatchManifest(env, empty, res, storage.DispatchVersion{Version: 7})
	if doc.Plan != nil || len(doc.ManualCommands) != 2 {
		t.Fatalf("no-load commands: plan %+v, blocks %+v", doc.Plan, doc.ManualCommands)
	}
	if b := doc.ManualCommands[0]; b.Type != "fixed" || b.Direction != "charge" ||
		!b.From.Equal(env.start.Add(2*time.Hour)) || !b.Until.Equal(env.start.Add(4*time.Hour)) {
		t.Fatalf("fixed block = %+v", b)
	}
	if doc.ManualCommands[1].Type != "hold" {
		t.Fatalf("hold block = %+v", doc.ManualCommands[1])
	}
}

func TestNextManifestSeqGrows(t *testing.T) {
	now := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)
	if got := nextManifestSeq(nil, now); got != now.UnixMilli() {
		t.Fatalf("first seq = %d", got)
	}
	ahead, _ := json.Marshal(map[string]any{"manifest_seq": now.UnixMilli() + 500})
	if got := nextManifestSeq(ahead, now); got != now.UnixMilli()+501 {
		t.Fatalf("seq after a later one = %d", got)
	}
	behind, _ := json.Marshal(map[string]any{"manifest_seq": 5})
	if got := nextManifestSeq(behind, now); got != now.UnixMilli() {
		t.Fatalf("seq after an older one = %d", got)
	}
}

func TestBuildDispatchManifestGridLimits(t *testing.T) {
	env := dispatchTestEnv(t)
	env.params.GridTargetKw = 480
	m := dispatch.Model{Loads: make([]*float64, 24), Commands: make([]*dispatch.Command, 24), Cfg: env.defaults}
	res, err := dispatch.Simulate(env.inputs, m)
	if err != nil {
		t.Fatal(err)
	}

	doc, _ := buildDispatchManifest(env, m, res, storage.DispatchVersion{Version: 0})
	if doc.GridLimits.ImportLimitKw != 1700 {
		t.Fatalf("default import_limit_kw = %v, want contract 1700", doc.GridLimits.ImportLimitKw)
	}
	if doc.GridLimits.TargetImportKw != 480 {
		t.Fatalf("default target_import_kw = %v, want «Обмеження» 480", doc.GridLimits.TargetImportKw)
	}

	m.Cfg.ImportCapKw = 900
	doc, _ = buildDispatchManifest(env, m, res, storage.DispatchVersion{Version: 0})
	if doc.GridLimits.ImportLimitKw != 1700 || doc.GridLimits.TargetImportKw != 480 {
		t.Fatalf("desk 900 vs target 480: limit=%v target=%v, want 1700 / 480",
			doc.GridLimits.ImportLimitKw, doc.GridLimits.TargetImportKw)
	}

	env.params.GridTargetKw = 1600
	doc, _ = buildDispatchManifest(env, m, res, storage.DispatchVersion{Version: 0})
	if doc.GridLimits.ImportLimitKw != 1700 || doc.GridLimits.TargetImportKw != 900 {
		t.Fatalf("desk 900 vs target 1600: limit=%v target=%v, want 1700 / 900",
			doc.GridLimits.ImportLimitKw, doc.GridLimits.TargetImportKw)
	}

	env.importSet = false
	env.site.ImportKw = dispatchUncappedImportKw
	m.Cfg.ImportCapKw = dispatchUncappedImportKw
	env.params.GridTargetKw = 480
	doc, _ = buildDispatchManifest(env, m, res, storage.DispatchVersion{Version: 0})
	if doc.GridLimits.ImportLimitKw != 0 {
		t.Fatalf("import unset: import_limit_kw = %v, want omitted (0)", doc.GridLimits.ImportLimitKw)
	}
	if doc.GridLimits.TargetImportKw != 480 {
		t.Fatalf("import unset: target_import_kw = %v, want 480", doc.GridLimits.TargetImportKw)
	}
}

func TestDispatchManifestOutlivesHorizonRollover(t *testing.T) {
	env := dispatchTestEnv(t)
	m := dispatch.Model{Loads: make([]*float64, 24), Commands: make([]*dispatch.Command, 24), Cfg: env.defaults}
	res, err := dispatch.Simulate(env.inputs, m)
	if err != nil {
		t.Fatal(err)
	}
	// An unchanged plan gets a new id only when the horizon date rolls
	// over; the next loop run (≤ 15 min) plus the edge poll (1 min)
	// must still find the live manifest valid.
	const worstRunDelay = 16 * time.Minute
	first := time.Date(2026, 10, 8, 5, 0, 0, 0, time.UTC)
	var live edgeManifestDoc
	published := 0
	for h := 0; h < 72; h++ {
		env.start = first.Add(time.Duration(h) * time.Hour)
		env.now = env.start.Add(worstRunDelay)
		if published > 0 && !live.ValidUntil.After(env.now) {
			t.Fatalf("manifest %s expired at %v before the %v run republished it", live.ManifestID, live.ValidUntil, env.now)
		}
		if doc, _ := buildDispatchManifest(env, m, res, storage.DispatchVersion{Version: 1}); doc.ManifestID != live.ManifestID {
			live = doc
			published++
		}
	}
	if published < 3 {
		t.Fatalf("published %d manifests over 72 h, want the initial one plus daily rollovers", published)
	}
}

func TestDispatchAction(t *testing.T) {
	cases := []struct {
		p, export, load, pv float64
		want                string
	}{
		{300, 100, 200, 0, "export"},
		{200, 0, 200, 0, "discharge"},
		{-150, 0, 100, 0, "charge"},
		{0.2, 0, 100, 0, "hold"},
	}
	for _, c := range cases {
		if got := dispatchAction(c.p, c.export, c.load, c.pv); got != c.want {
			t.Errorf("dispatchAction(%v) = %s, want %s", c, got, c.want)
		}
	}
}

func TestPlansInForcePicksTheRunBeforeEachHour(t *testing.T) {
	h0 := time.Date(2026, 10, 7, 10, 0, 0, 0, time.UTC)
	mk := func(start time.Time, runAt time.Time, ess ...float64) storage.DispatchRun {
		var hours []dispatchRunHour
		for i, v := range ess {
			hours = append(hours, dispatchRunHour{TS: start.Add(time.Duration(i) * time.Hour), EssKw: v})
		}
		raw, _ := json.Marshal(hours)
		return storage.DispatchRun{StartHour: start, RunAt: runAt, Hours: raw}
	}
	runs := []storage.DispatchRun{
		mk(h0, h0.Add(5*time.Minute), 100, 200, 300),                // 10:05 plan for 10..12
		mk(h0.Add(time.Hour), h0.Add(70*time.Minute), 222),          // 11:10 re-plan, covers 11 only
		mk(h0.Add(2*time.Hour), h0.Add(2*time.Hour-time.Minute), 9), // 11:59 plan from 12
	}
	got := plansInForce(runs, []time.Time{h0, h0.Add(time.Hour), h0.Add(2 * time.Hour), h0.Add(3 * time.Hour)})
	if _, ok := got[h0]; ok {
		t.Fatal("10:00 had no plan published before it started")
	}
	if got[h0.Add(time.Hour)].EssKw != 200 {
		t.Fatalf("11:00 = %v, want 200 (the 11:10 re-plan came after the hour started)", got[h0.Add(time.Hour)].EssKw)
	}
	if got[h0.Add(2*time.Hour)].EssKw != 9 {
		t.Fatalf("12:00 = %v, want 9 from the 11:59 run", got[h0.Add(2*time.Hour)].EssKw)
	}
	if _, ok := got[h0.Add(3*time.Hour)]; ok {
		t.Fatal("13:00 is past the newest run's horizon: no plan")
	}
}

func versionRun(version int, start, runAt time.Time, ess ...float64) storage.DispatchRun {
	var hours []dispatchRunHour
	for i, v := range ess {
		hours = append(hours, dispatchRunHour{TS: start.Add(time.Duration(i) * time.Hour), EssKw: v})
	}
	raw, _ := json.Marshal(hours)
	return storage.DispatchRun{StartHour: start, RunAt: runAt, Version: version, Hours: raw}
}

// A version the operator confirmed inside an hour holds for that hour
// (17.11 on ze: v6 at 12:23); re-runs of one version inside the hour do
// not replace the plan the hour started with.
func TestPlansInForceTakesTheVersionConfirmedInsideTheHour(t *testing.T) {
	h0 := time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC)
	v5 := versionRun(5, h0.Add(-time.Hour), h0.Add(-45*time.Minute), 100, 200, 300) // 09:15, covers 09..11
	v5again := versionRun(5, h0, h0.Add(14*time.Minute), 210, 310)                  // 10:14 re-run
	v6 := versionRun(6, h0, h0.Add(23*time.Minute), 0, 50)                          // 10:23 confirm
	v6again := versionRun(6, h0, h0.Add(38*time.Minute), 7, 8)                      // 10:38 re-run
	hours := []time.Time{h0, h0.Add(time.Hour)}

	got := plansInForce([]storage.DispatchRun{v5, v5again}, hours)
	if got[h0].EssKw != 200 {
		t.Fatalf("10:00 with only v5 = %v, want 200 (a re-run inside the hour does not count)", got[h0].EssKw)
	}
	got = plansInForce([]storage.DispatchRun{v5, v5again, v6, v6again}, hours)
	if got[h0].EssKw != 0 {
		t.Fatalf("10:00 = %v, want 0 from the v6 confirmed at 10:23", got[h0].EssKw)
	}
	if got[h0.Add(time.Hour)].EssKw != 8 {
		t.Fatalf("11:00 = %v, want 8 from the newest run before it", got[h0.Add(time.Hour)].EssKw)
	}
}

// The current and coming hours show the newest run: what went into the
// manifest the controller holds.
func TestLatestPlanIsTheNewestRun(t *testing.T) {
	h0 := time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC)
	got := latestPlan([]storage.DispatchRun{
		versionRun(5, h0, h0.Add(14*time.Minute), 210, 310),
		versionRun(6, h0, h0.Add(23*time.Minute), 0, 50),
	})
	if len(got) != 2 || got[h0].EssKw != 0 || got[h0.Add(time.Hour)].EssKw != 50 {
		t.Fatalf("latest plan = %+v, want v6's 0, 50", got)
	}
	if len(latestPlan(nil)) != 0 {
		t.Fatal("no runs, a plan")
	}
}

func TestValidateModelNamesTheHour(t *testing.T) {
	env := dispatchTestEnv(t)
	m := dispatch.Model{Loads: make([]*float64, 24), Commands: make([]*dispatch.Command, 24), Cfg: env.defaults}
	bad := dispatch.Command{Type: dispatch.CmdCover, Value: 900, ID: "x"}
	m.Commands[2] = &bad
	msg := validateModel(env, m)
	if msg == "" || msg[:5] != "23:00" {
		t.Fatalf("message = %q, want it to start with the local hour 23:00", msg)
	}
}

// The manifest carries no block over an outage hour: the plan takes no
// command there, so neither does the controller.
func TestManualBlocksSkipOutageHours(t *testing.T) {
	start := time.Date(2026, 11, 30, 6, 0, 0, 0, time.UTC)
	m := dispatch.Model{Commands: make([]*dispatch.Command, 8)}
	for i := 2; i <= 5; i++ {
		m.Commands[i] = &dispatch.Command{Type: dispatch.CmdCover, Value: 100, ID: "b1"}
	}
	got := manualBlocks(m, start, storage.DispatchVersion{Version: 3}, dispatch.Inputs{OutageHours: map[int]float64{3: 1, 4: 1}})
	if len(got) != 2 || !got[0].From.Equal(start.Add(2*time.Hour)) || !got[0].Until.Equal(start.Add(3*time.Hour)) ||
		!got[1].From.Equal(start.Add(5*time.Hour)) || !got[1].Until.Equal(start.Add(6*time.Hour)) {
		t.Fatalf("blocks %+v", got)
	}
}

// ems_planner_offgrid.md §3.2: no command for an hour an outage touches,
// even a quarter of it; AUTO there is fine.
func TestValidateModelRefusesCommandsInOutageHours(t *testing.T) {
	env := dispatchTestEnv(t)
	env.inputs.OutageHours = map[int]float64{3: 1, 4: 0.25}
	m := dispatch.Model{Loads: make([]*float64, 24), Commands: make([]*dispatch.Command, 24), Cfg: env.defaults}
	cover := dispatch.Command{Type: dispatch.CmdCover, Value: 100, ID: "x"}
	m.Commands[5] = &cover
	if msg := validateModel(env, m); msg != "" {
		t.Fatalf("an hour after the outage: %q", msg)
	}
	auto := dispatch.Command{Type: dispatch.CmdAuto, ID: "a"}
	m.Commands[3] = &auto
	if msg := validateModel(env, m); msg != "" {
		t.Fatalf("AUTO in an outage hour: %q", msg)
	}
	m.Commands[4] = &cover
	if msg := validateModel(env, m); !strings.Contains(msg, "відключення за графіком — команди на ці години не приймаються") {
		t.Fatalf("message = %q", msg)
	}
}

// ems_planner_offgrid.md §2.2: load an island hour leaves uncovered is a
// warning, not a blocker — the plan is applied and goes out. §2.3: one
// warning for the outage, on the site's clock. Spec check: a 4-hour
// outage at 300 kW (360 with the margin) from 90 %, no sun.
func TestUncoveredIslandHoursOnlyWarn(t *testing.T) {
	env := dispatchTestEnv(t) // 21:00 in Kyiv
	env.inputs.StartKwh = 1720 * 0.9
	env.inputs.OutageHours = map[int]float64{0: 1, 1: 1, 2: 1, 3: 1}
	env.inputs.IslandMaxKw = 576
	env.outages = []offgrid.Outage{{Start: env.start, End: env.start.Add(4 * time.Hour)}}
	env.offgrid = &offgridData{settings: offgridSettings{Apply: true, FloorPct: 20, ErrorMarginPct: 20}}
	m := dispatch.Model{Loads: make([]*float64, 24), Commands: make([]*dispatch.Command, 24), Cfg: env.defaults}
	for i := range m.Loads {
		m.Loads[i] = kwp(300)
	}
	res, err := simulateEnv(env, m)
	if err != nil {
		t.Fatal(err)
	}
	blockers, warnings := splitIssues(res.Issues)
	if len(blockers) != 0 || len(warnings) != 1 {
		t.Fatalf("blockers %+v, warnings %+v", blockers, warnings)
	}
	want := "Відключення 21:00–01:00: батареї вистачить до 00:10, не покрито 290 кВт·год. Тримайте навантаження в середньому до 240 кВт або запустіть генератор о 00:10"
	if w := warnings[0]; w.Hour != 3 || !w.Outage || w.Text != want {
		t.Fatalf("the outage's warning: %+v\nwant %q", w, want)
	}
	doc, _ := buildDispatchManifest(env, m, res, storage.DispatchVersion{Version: 7})
	if doc.Plan == nil || len(doc.Plan.Intervals) == 0 {
		t.Fatal("the plan with uncovered hours did not go out")
	}
}

// §2.3: the island's power limit, not the charge — the warning names the
// hour over it and the limit, with no time the charge lasts to.
func TestOutageWarningOverTheIslandPower(t *testing.T) {
	env := dispatchTestEnv(t) // 21:00 in Kyiv
	env.inputs.StartKwh = 1720 * 0.9
	env.inputs.OutageHours = map[int]float64{0: 1, 1: 1}
	env.inputs.IslandMaxKw = 576
	env.outages = []offgrid.Outage{{Start: env.start, End: env.start.Add(2 * time.Hour)}}
	m := dispatch.Model{Loads: make([]*float64, 24), Commands: make([]*dispatch.Command, 24), Cfg: env.defaults}
	for i := range m.Loads {
		m.Loads[i] = kwp(100)
	}
	m.Loads[0] = kwp(700)
	res, err := simulateEnv(env, m)
	if err != nil {
		t.Fatal(err)
	}
	_, warnings := splitIssues(res.Issues)
	want := "Відключення 21:00–23:00: споживання о 21:00–22:00 вище межі потужності острова 576 кВт, не покрито 124 кВт·год. Тримайте навантаження до 576 кВт або запустіть генератор"
	if len(warnings) != 1 || warnings[0].Text != want {
		t.Fatalf("warnings %+v\nwant %q", warnings, want)
	}
}

// §6: a schedule changed under an applied plan takes its commands off
// the new outage hours, and says which.
func TestDropOutageCommands(t *testing.T) {
	env := dispatchTestEnv(t) // 21:00 in Kyiv
	env.inputs.OutageHours = map[int]float64{1: 1, 2: 1, 4: 0.5}
	m := dispatch.Model{Commands: make([]*dispatch.Command, 6)}
	for i := 0; i < 6; i++ {
		m.Commands[i] = &dispatch.Command{Type: dispatch.CmdHold, ID: "h"}
	}
	notes := dropOutageCommands(env, &m)
	if len(notes) != 2 || notes[0] != "22:00 – завтра 00:00: команду знято — відключення за графіком" || !strings.HasPrefix(notes[1], "завтра 01:00–02:00:") {
		t.Fatalf("notes %q", notes)
	}
	for i, c := range m.Commands {
		if kept := c != nil; kept != (i == 0 || i == 3 || i == 5) {
			t.Fatalf("hour %d kept=%v", i, kept)
		}
	}
	if notes := dropOutageCommands(env, &m); len(notes) != 0 {
		t.Fatalf("nothing left to drop: %q", notes)
	}
}
