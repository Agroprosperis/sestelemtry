package edge

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// The shortcomings of the day 09–10.12.2026 under the IoT2050 (offgrid
// island generator §8.3).

// п.1: right after ISLAND_UP the logger drops its link and the first
// 40381 fails. One failed write is info and goes again in 2 s; the alarm
// is three in a row; the return after the alarm is said once.
func TestIslandReferenceRetriesBeforeTheAlarm(t *testing.T) {
	s := &Service{events: make(chan Event, 16)}
	drain := func() []Event {
		var out []Event
		for {
			select {
			case ev := <-s.events:
				out = append(out, ev)
			default:
				return out
			}
		}
	}
	failed := WriteFeedback{Register: "40381", Host: "10.28.40.102", At: testTS, Kw: -12, Err: "modbus: read response: EOF"}
	s.noteRefFault(failed)
	s.noteRefFault(WriteFeedback{OK: true, At: testTS.Add(2 * time.Second)})
	if evs := drain(); len(evs) != 1 || evs[0].Severity != SevInfo || evs[0].Code != EvIslandStep || !strings.Contains(evs[0].Message, "повтор через 2 с") {
		t.Fatalf("one failure: %+v", evs)
	}
	for range refAlarmAfter {
		s.noteRefFault(failed)
	}
	evs := drain()
	if len(evs) != refAlarmAfter || evs[0].Severity != SevInfo || evs[1].Severity != SevInfo ||
		evs[2].Severity != SevAlarm || evs[2].Code != EvIslandAlarm || !strings.Contains(evs[2].Message, "3 спроби поспіль") {
		t.Fatalf("three in a row: %+v", evs)
	}
	s.noteRefFault(failed)
	s.noteRefFault(WriteFeedback{OK: true, At: testTS.Add(time.Minute)})
	if evs := drain(); len(evs) != 1 || evs[0].Code != EvIslandStep || !strings.Contains(evs[0].Message, "знову записується") {
		t.Fatalf("after the alarm: %+v", evs)
	}
}

// п.1: the writer tries a failed reference again after 2 s, not after
// its 3 s period.
func TestIslandReferenceWrittenAgainSoon(t *testing.T) {
	r := startOneClick(t, 60)
	r.toOneClick(0)
	r.until(40197, 0, 8, live(4))
	r.step(live(4))
	r.s.cfg.Offgrid.IslandPowerRefPeriod = 3 * time.Second
	cur := *r.s.writeCmd.Load()
	cur.At = time.Now().UTC()
	r.s.writeCmd.Store(&cur)
	f := newFakeLogger()
	f.addrErr[40381] = io.EOF
	ctx, cancel := context.WithTimeout(context.Background(), 2300*time.Millisecond)
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			c := *r.s.writeCmd.Load()
			c.At = time.Now().UTC()
			r.s.writeCmd.Store(&c)
			time.Sleep(100 * time.Millisecond)
		}
	}()
	r.s.runWriter(ctx, r.s.cfg.SmartLogger.Devices[1], regsFor(RoleESS), 50*time.Millisecond,
		func(context.Context, Device) (registerSession, error) { return f, nil }, nil)
	n := 0
	for _, a := range f.written() {
		if a == 40381 {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("40381 written %d times in 2.3 s, want 2 (the retry at 2 s, not the period's 3)", n)
	}
}

// п.2: the inverters off for a dead bus are one info line, not 21 alarms
// a day; at the bus's voltage, or long after the mode changed, they are
// faults as before.
func TestInvertersOffForADeadBusAreOneInfoLine(t *testing.T) {
	gridLoss := func(addr int) InverterSnapshot {
		return InverterSnapshot{DeviceAddress: addr, Class: InvFault, StatusRaw: "0x0300",
			MajorFault: "0x7f00001", MinorFault: "0x0", TS: testTS}
	}
	other := InverterSnapshot{DeviceAddress: 9, Class: InvFault, StatusRaw: "0x0300", MajorFault: "0x7dc0003", TS: testTS}
	run := func(st *SupplyStatus, rows ...InverterSnapshot) []Event {
		s := &Service{log: slog.Default(), clock: func() time.Time { return testTS }}
		if st != nil {
			s.supplyView.Store(st)
		}
		events := make(chan Event, 16)
		s.emitInverterTransitions(context.Background(), rows, map[int]string{}, events)
		close(events)
		var out []Event
		for ev := range events {
			out = append(out, ev)
		}
		return out
	}

	evs := run(&SupplyStatus{Mode: SupplyBlackout, ModeSince: testTS.Add(-time.Hour)}, gridLoss(12), gridLoss(13), other)
	if len(evs) != 2 || evs[0].Code != EvInverterFault || evs[0].Severity != SevAlarm ||
		evs[1].Code != EvInvertersBusOff || evs[1].Severity != SevInfo || evs[1].Message != "інвертори вимкнулись: шина без напруги (2)" {
		t.Fatalf("dead bus: %+v", evs)
	}
	if evs := run(&SupplyStatus{Mode: SupplyGrid, ModeSince: testTS.Add(-4 * time.Minute)}, gridLoss(12)); len(evs) != 1 || evs[0].Code != EvInvertersBusOff {
		t.Fatalf("grid back 4 min ago: %+v", evs)
	}
	for name, st := range map[string]*SupplyStatus{
		"grid for an hour": {Mode: SupplyGrid, ModeSince: testTS.Add(-time.Hour)},
		"no Encombi":       nil,
	} {
		if evs := run(st, gridLoss(12)); len(evs) != 1 || evs[0].Code != EvInverterFault || evs[0].Severity != SevAlarm {
			t.Fatalf("%s: %+v", name, evs)
		}
	}
}

// п.4: all night in the island the reason of a plan row without the
// grid said «на мережі не виконується»; it says the island's words, and
// those only off the grid.
func TestOffgridHoldInTheModesWords(t *testing.T) {
	hold := func(mode SupplyMode) string {
		d := Decision{ReasonCode: "plan_offgrid_hold", Rationale: offgridHoldRationale + "; обмежено: x", Supply: &SupplyStatus{Mode: mode}}
		offgridHoldWords(&d)
		return d.Rationale
	}
	if got := hold(SupplyIsland); got != "острів: УЗЕ тримає шину, потужність не задається; обмежено: x" {
		t.Fatalf("island: %q", got)
	}
	if got := hold(SupplyGrid); !strings.HasPrefix(got, offgridHoldRationale) {
		t.Fatalf("grid: %q", got)
	}
	if got := hold(SupplyGenerator); strings.Contains(got, "на мережі") || !strings.Contains(got, "Генератор") {
		t.Fatalf("generator: %q", got)
	}
	d := Decision{ReasonCode: "plan_hold", Rationale: "план: утримання", Supply: &SupplyStatus{Mode: SupplyIsland}}
	if offgridHoldWords(&d); d.Rationale != "план: утримання" {
		t.Fatalf("another reason changed: %q", d.Rationale)
	}

	// The core loop's decision record says it so.
	sc := newScenario(t)
	m := zeManifest(testTS, 850)
	m.ValidUntil, m.Preset = testTS.Add(24*time.Hour), PresetEconomicArbitrage
	m.Plan = &Plan{Granularity: "1h", Intervals: []PlanInterval{{TS: testTS.Truncate(time.Hour), EssKw: 40, Offgrid: true}}}
	sc.s.manifest.Store(m)
	sc.run(3, islandHolds)
	if d := sc.s.lastDecision.Load(); d.ReasonCode != "plan_offgrid_hold" || !strings.HasPrefix(d.Rationale, "острів: УЗЕ тримає шину") {
		t.Fatalf("the island's decision: %s, %q", d.ReasonCode, d.Rationale)
	}
}
