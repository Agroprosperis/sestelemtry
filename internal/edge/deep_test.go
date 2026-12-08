package edge

import (
	"context"
	"math"
	"slices"
	"strings"
	"testing"
	"time"
)

// upAt brings a one-command island up and keeps it there at soc.
func upAt(t *testing.T, plan *ManifestOffgrid) *bsRun {
	t.Helper()
	r := startOneClick(t, 60)
	if plan != nil {
		r.s.manifest.Store(&Manifest{ManifestID: "deep", SiteID: r.s.cfg.SiteID, Offgrid: plan})
	}
	r.toOneClick(0)
	r.until(40197, 0, 8, live(4))
	if r.s.ctl.State() != WriteIsland {
		t.Fatalf("state %s", r.s.ctl.State())
	}
	return r
}

func liveAt(soc float64) busReading {
	x := live(4)
	x.vals["soc_percent"] = soc
	return x
}

// The plan's window around this outage (the grid went at about 3 s).
func planAround(by string) *ManifestOffgrid {
	return &ManifestOffgrid{DeepDischarge: []DeepWindow{{From: sec(0).Add(-10 * time.Minute), Until: sec(0).Add(2 * time.Hour), FloorPct: 10, By: by}}}
}

// §5.2 «Як перевірити»: with the plan's permission — the alarm at 20 %,
// the stop at 10 %.
func TestDeepDischargeFromThePlan(t *testing.T) {
	r := upAt(t, planAround("energy@ze"))
	r.run(2, liveAt(40))
	st := r.s.publishSupply(*r.s.lastTick.Load())
	if st.DeepDischarge == nil || st.DeepDischarge.Source != "plan" || st.SocFloorPct != 10 ||
		!strings.HasPrefix(st.DeepDischarge.Label, "Розряд до 10 % дозволено на ") {
		t.Fatalf("status %+v / %+v", st.DeepDischarge, st)
	}
	codes := eventCodes(t, r.s)
	if !strings.Contains(codes[EvDeepAllowed], "energy@ze") || !strings.Contains(codes[EvDeepPlan], "у плані дозвіл") {
		t.Fatalf("journal %v", codes)
	}
	n := len(r.jobs)
	r.run(3, liveAt(20))
	if r.s.ctl.State() != WriteIsland || len(r.jobs) != n {
		t.Fatalf("20 %% with the permission: %s, %v", r.s.ctl.State(), r.writes()[n:])
	}
	if msg := eventMessages(t, r.s, EvIslandSocWarn); !strings.Contains(msg, "заряд 20 %, дозволено до 10 %") {
		t.Fatalf("warning %q", msg)
	}
	r.run(1, liveAt(10))
	if r.s.ctl.State() != WriteIslandStop {
		t.Fatalf("10 %%: %s", r.s.ctl.State())
	}
	if msg := eventCodes(t, r.s)[EvIslandSocLow]; !strings.Contains(msg, "дійшов до 10 %") {
		t.Fatalf("stop %q", msg)
	}
}

// Without a permission the island stops at 20 %; a window of another
// outage gives none.
func TestDeepDischargeNotForAnotherOutage(t *testing.T) {
	for name, plan := range map[string]*ManifestOffgrid{
		"none":         nil,
		"later outage": {DeepDischarge: []DeepWindow{{From: sec(0).Add(4 * time.Hour), Until: sec(0).Add(8 * time.Hour), FloorPct: 10}}},
		"over":         {DeepDischarge: []DeepWindow{{From: sec(0).Add(-4 * time.Hour), Until: sec(0).Add(-2 * time.Hour), FloorPct: 10}}},
	} {
		r := upAt(t, plan)
		r.run(1, liveAt(20))
		if r.s.ctl.State() != WriteIslandStop || r.s.deep.status != nil {
			t.Fatalf("%s: 20 %% → %s, permission %+v", name, r.s.ctl.State(), r.s.deep.status)
		}
	}
}

// The console's PIN button in the island: allowed for the outage, taken
// back, each in the journal with who; the grid back ends it.
func TestDeepDischargeFromTheConsole(t *testing.T) {
	r := upAt(t, nil)
	ctx := context.Background()
	if !r.s.avail.Button(ActDeepAllow).OK || r.s.avail.Button(ActDeepCancel).OK {
		t.Fatalf("buttons %+v / %+v", r.s.avail.Button(ActDeepAllow), r.s.avail.Button(ActDeepCancel))
	}
	if res := r.s.onCommandRequest(ctx, sec(r.at), cmdRequest{id: ActDeepAllow, by: "admin"}); !res.OK {
		t.Fatal(res.Error)
	}
	if d := r.s.deep.status; d == nil || d.Source != "console" || r.s.islandFloorPct() != 10 {
		t.Fatalf("allowed: %+v", d)
	}
	if res := r.s.onCommandRequest(ctx, sec(r.at), cmdRequest{id: ActDeepAllow, by: "admin"}); res.OK {
		t.Fatal("allowed twice")
	}
	r.run(2, liveAt(25))
	if res := r.s.onCommandRequest(ctx, sec(r.at), cmdRequest{id: ActDeepCancel, by: "admin"}); !res.OK {
		t.Fatal(res.Error)
	}
	if r.s.deep.status != nil || r.s.islandFloorPct() != 20 {
		t.Fatalf("cancelled: %+v", r.s.deep.status)
	}
	codes := eventCodes(t, r.s)
	if !strings.Contains(codes[EvDeepAllowed], "консоль, admin") || !strings.Contains(codes[EvDeepCancelled], "скасовано на консолі (admin)") {
		t.Fatalf("journal %v", codes)
	}
	// Allowed again, then the grid is back: gone, and the button with it.
	r.s.onCommandRequest(ctx, sec(r.at), cmdRequest{id: ActDeepAllow, by: "admin"})
	for i := 0; i < 5; i++ {
		r.at++
		r.s.stepWrite(ctx, sec(r.at), supplyTick(r.s, sec(r.at), bitsGridPQ, 228, essStopped()), nil)
		drainJobs(r.s)
	}
	if r.s.supplyNow.Mode != SupplyGrid || r.s.deep.status != nil || r.s.deep.console != nil {
		t.Fatalf("grid back: %s, %+v", r.s.supplyNow.Mode, r.s.deep.status)
	}
	if msg := eventCodes(t, r.s)[EvDeepCancelled]; !strings.Contains(msg, "мережа повернулась") {
		t.Fatalf("journal %q", msg)
	}
}

// ems_offgrid_island_generator.md §5.2, author's decision of 04.12.2026:
// the voltage back on an incomer relay while the incomers are open does
// not take the permission back — the island still holds the bus. The
// grid's return is the incomer closed (TestDeepDischargeFromTheConsole).
// Each change of that voltage sends the heartbeat at once (block_ui §7.5),
// and the status names since when it has held.
func TestDeepDischargeHoldsWithVoltageOnAnIncomer(t *testing.T) {
	r := upAt(t, nil)
	ctx := context.Background()
	if res := r.s.onCommandRequest(ctx, sec(r.at), cmdRequest{id: ActDeepAllow, by: "admin"}); !res.OK {
		t.Fatal(res.Error)
	}
	select {
	case <-r.s.heartbeatNow:
	default:
	}
	voltage := live(4)
	voltage.bits |= 1<<diRN1 | 1<<diRN2
	r.run(3, voltage)
	st := r.s.publishSupply(*r.s.lastTick.Load())
	if r.s.supplyNow.Mode != SupplyIsland || r.s.deep.status == nil || r.s.islandFloorPct() != 10 {
		t.Fatalf("voltage on the relays: %s, %+v", r.s.supplyNow.Mode, r.s.deep.status)
	}
	if st.IncomerSince == nil || !st.IncomerSince.Equal(r.s.supplyNow.IncomerSince) || st.Warning == "" {
		t.Fatalf("status %+v", st)
	}
	select {
	case <-r.s.heartbeatNow:
	default:
		t.Fatal("no heartbeat on the voltage's coming")
	}
	r.run(2, voltage)
	r.s.publishSupply(*r.s.lastTick.Load())
	select {
	case <-r.s.heartbeatNow:
		t.Fatal("a heartbeat with nothing changed")
	default:
	}
	r.run(1, live(4))
	gone := r.s.publishSupply(*r.s.lastTick.Load())
	select {
	case <-r.s.heartbeatNow:
	default:
		t.Fatal("no heartbeat on the voltage's going")
	}
	if gone.IncomerSince != nil {
		t.Fatal("the voltage gone, still a time")
	}
}

// ems_offgrid_block_ui.md §13.1 п.9: the status goes at once on each
// change the block shows — here the generator's voltage relay — and, while
// an incomer has the voltage, every 10 s; never with nothing changed.
func TestHeartbeatOnEachChangeAndEvery10sWithVoltage(t *testing.T) {
	r := upAt(t, nil)
	beats := func(n int, rd busReading) (got int) {
		for i := 0; i < n; i++ {
			r.step(rd)
			r.s.publishSupply(*r.s.lastTick.Load())
			select {
			case <-r.s.heartbeatNow:
				got++
			default:
			}
		}
		return got
	}
	quiet := live(4)
	beats(2, quiet)
	if n := beats(15, quiet); n != 0 {
		t.Fatalf("%d heartbeats with nothing changed", n)
	}
	relay := live(4)
	relay.bits |= 1 << diRN3
	if n := beats(1, relay); n != 1 {
		t.Fatalf("%d heartbeats on the relay", n)
	}
	if n := beats(15, relay); n != 0 {
		t.Fatalf("%d heartbeats after the relay", n)
	}
	voltage := relay
	voltage.bits |= 1 << diRN1
	if n := beats(1, voltage); n != 1 {
		t.Fatalf("%d heartbeats on the voltage's coming", n)
	}
	if n := beats(25, voltage); n != 2 {
		t.Fatalf("%d heartbeats in 25 s of the voltage, want 2", n)
	}
}

// autonomy_min counts what reaches the bus: the manifest's discharge
// efficiency, none without it (ems_offgrid_block_ui.md §13.1 п.39).
func TestAutonomyWithTheManifestsEta(t *testing.T) {
	r := upAt(t, nil)
	r.s.cfg.Limits.Bess.PassportKwh = 1720
	r.run(2, live(4))
	tk := *r.s.lastTick.Load()
	plain, before := r.s.essBusKwh(tk), r.s.publishSupply(tk).AutonomyMin
	r.s.manifest.Store(&Manifest{ManifestID: "eta", SiteID: r.s.cfg.SiteID, Limits: ManifestLimits{EssDischargeEta: 0.9555}})
	if got := r.s.essBusKwh(tk); math.Abs(got-1720*0.9555) > 1e-9 || plain != 1720 {
		t.Fatalf("with η: %v of %v", got, plain)
	}
	if after := r.s.publishSupply(tk).AutonomyMin; before == nil || after == nil || *after >= *before {
		t.Fatalf("autonomy %v → %v", before, after)
	}
	r.s.manifest.Store(&Manifest{ManifestID: "bad", SiteID: r.s.cfg.SiteID, Limits: ManifestLimits{EssDischargeEta: 1.2}})
	if got := r.s.essBusKwh(tk); got != plain {
		t.Fatalf("η over 1 taken: %v", got)
	}
}

// The window is on the site's clock from the start, before writing ever
// went on: after a restart it read 2 hours early, in UTC.
func TestDeepDischargeWindowOnTheSiteClock(t *testing.T) {
	s := offgridService(t)
	for i := 0; i < 5; i++ {
		supplyTick(s, sec(i), bitsGridPQ, 228, essStopped())
	}
	s.manifest.Store(&Manifest{ManifestID: "deep", SiteID: s.cfg.SiteID, Offgrid: &ManifestOffgrid{
		DeepDischarge: []DeepWindow{{From: testTS.Add(-10 * time.Minute), Until: testTS.Add(2 * time.Hour), FloorPct: 10, By: "energy@ze"}},
	}})
	var tk Tick
	for i := 5; i < 12; i++ {
		tk = supplyTick(s, sec(i), bitsBlackoutVS, 0, essStopped())
	}
	// testTS is 12:30 UTC on 4.06, 15:30 in Kyiv.
	const window = "15:20–17:30"
	if s.gate.Enabled() {
		t.Fatal("writing is on")
	}
	if st := s.publishSupply(tk); st.DeepDischarge == nil || st.DeepDischarge.Window != window ||
		st.DeepDischarge.Label != "Розряд до 10 % дозволено на "+window {
		t.Fatalf("status %+v", st.DeepDischarge)
	}
	codes := eventCodes(t, s)
	if !strings.Contains(codes[EvDeepPlan], window) || !strings.Contains(codes[EvDeepAllowed], window) {
		t.Fatalf("journal %v", codes)
	}
}

// The heartbeat says the edge holds the deep floor: the cloud offers it
// only then.
func TestHealthSaysDeepDischarge(t *testing.T) {
	s := islandService(t, true)
	if h := s.buildHealth(sec(20)); !slices.Contains(h.Capabilities, "deep_discharge") {
		t.Fatalf("capabilities %v", h.Capabilities)
	}
}

// block_ui §7.5, §14.10 п.57: the seconds the voltage has held start again
// only on a break of it, not when Encombi's data go stale for a while.
func TestIncomerCountOutlivesStaleData(t *testing.T) {
	r := upAt(t, nil)
	ctx := context.Background()
	voltage := live(4)
	voltage.bits |= 1 << diRN1
	r.run(3, voltage)
	since := r.s.supplyNow.IncomerSince
	if since.IsZero() {
		t.Fatal("no voltage on the incomer")
	}
	for i := 0; i < 8; i++ {
		r.at++
		tk := tickAt(sec(r.at), map[string]float64{})
		r.s.observeSupply(ctx, sec(r.at), &tk)
	}
	r.run(1, voltage)
	if !r.s.supplyNow.IncomerSince.Equal(since) {
		t.Fatalf("counted again from %v, was %v", r.s.supplyNow.IncomerSince, since)
	}
}

