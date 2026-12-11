package edge

import (
	"context"
	"strings"
	"testing"
	"time"
)

// offgrid island generator, «Утримання після пуску УЗЕ» п.2–5: whole
// minutes 1–15 with the PIN, kept on the device, from the next start — a
// hold under way is counted out by its own; journaled with old and new.
func TestInitialHoldFromTheConsole(t *testing.T) {
	ctx := context.Background()
	s, at := writingOn(t)
	set := func(v string, pin bool) writeReply {
		return s.onWriteRequest(ctx, at, writeRequest{action: "initial_hold", by: "t", confirm: v, pinOK: pin})
	}
	if r := set("1", false); r.OK || r.Error != "потрібен PIN" {
		t.Fatalf("without the PIN: %+v", r)
	}
	if r := set("0", true); r.OK || !strings.Contains(r.Error, "не менше 1 хв") {
		t.Fatalf("0 min: %+v", r)
	}
	if r := set("16", true); r.OK {
		t.Fatalf("16 min: %+v", r)
	}
	was := s.ctl.InitialHold()
	if r := set("1", true); !r.OK {
		t.Fatalf("1 min: %+v", r)
	}
	if s.ctl.InitialHold() != time.Minute || s.writeHealth().InitialHoldMin != 1 {
		t.Fatalf("in force: %s, health %d", s.ctl.InitialHold(), s.writeHealth().InitialHoldMin)
	}
	if got := eventsOf(t, s, EvConsoleSetting); len(got) != 1 || !strings.Contains(got[0], holdWords(was)+" → 1 хв") {
		t.Fatalf("journal: %v", got)
	}

	// The hold under way keeps its own length.
	d := func() *Decision { return &Decision{PBessVirtualKw: 300, ReasonCode: "test"} }
	two := at.Add(2 * time.Minute)
	s.stepWrite(ctx, two, supplyTick(s, two, bitsGridPQ, 228, essRunning()), d())
	if s.ctl.State() != WriteHold {
		t.Fatalf("the hold under way was cut short: %s", s.ctl.State())
	}

	// Kept over a restart.
	cs, err := loadConsoleSettings(consoleSettingsPath(s.cfg))
	if err != nil || cs.InitialHoldMin != 1 || cs.By != "t" {
		t.Fatalf("on the device: %+v %v", cs, err)
	}
	s2 := newService(s.cfg, nil, "x", s.bb, s.gate)
	if s2.ctl.InitialHold() != time.Minute {
		t.Fatalf("after a restart: %s", s2.ctl.InitialHold())
	}
}

// The next start takes the new length: 1 min, then the plan.
func TestInitialHoldNextStart(t *testing.T) {
	ctx := context.Background()
	s, at := writingOn(t)
	if r := s.onWriteRequest(ctx, at, writeRequest{action: "initial_hold", by: "t", confirm: "1", pinOK: true}); !r.OK {
		t.Fatalf("set: %+v", r)
	}
	s.ctl.reset()
	s.ctl.Start(at)
	s.ctl.ESSStarted(at)
	d := func() *Decision { return &Decision{PBessVirtualKw: 300, ReasonCode: "test"} }
	half := at.Add(50 * time.Second)
	s.stepWrite(ctx, half, supplyTick(s, half, bitsGridPQ, 228, essRunning()), d())
	if s.ctl.State() != WriteHold {
		t.Fatalf("at 50 s: %s", s.ctl.State())
	}
	run := at.Add(61 * time.Second)
	s.stepWrite(ctx, run, supplyTick(s, run, bitsGridPQ, 228, essRunning()), d())
	if s.ctl.State() != WriteRun {
		t.Fatalf("at 61 s: %s, %s", s.ctl.State(), s.ctl.Reason())
	}
}
