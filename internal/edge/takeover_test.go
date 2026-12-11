package edge

import (
	"context"
	"strings"
	"testing"
	"time"
)

// Offgrid §4.3, 09.12.2026 п.1: writing turned on over a battery running
// in PQ takes it over at once — no hold, the first setpoint its own
// power 40392; the plan after it never drops below that power for the
// first-command cap.
func TestTakeOverStartsFromTheBatterysOwnPower(t *testing.T) {
	cfg := zeCfg(t).Control.Write
	for _, tc := range []struct {
		name               string
		fact, plan         float64
		first, second, end float64
	}{
		{"discharge over the cap", 240, 300, 240, 240, 300},
		{"charge over the cap", -500, -600, -500, -500, -600},
		{"to the plan's 0", 240, 0, 240, 0, 0},
		{"below the cap", 30, 300, 30, 100, 300},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewController(cfg)
			c.Start(testTS)
			c.TakeOver(testTS, tc.fact)
			if c.State() != WriteRun || !c.ESSStartedInSession() {
				t.Fatalf("taken over: %s", c.State())
			}
			at := testTS.Add(time.Second)
			running := map[string]float64{"active_ess_power_kw": tc.fact}
			cmd, _ := step(c, at, controlTick(running), tc.plan)
			if cmd.State != WriteRun || cmd.ESSKw != tc.first {
				t.Fatalf("first setpoint: %+v, want %v", cmd, tc.first)
			}
			cmd, _ = step(c, at.Add(time.Second), controlTick(running), tc.plan)
			if cmd.ESSKw != tc.second {
				t.Fatalf("second setpoint: %+v, want %v", cmd, tc.second)
			}
			following := map[string]float64{"active_ess_power_kw": tc.second}
			for i := 2; i <= 2+int(factConfirmAfter/time.Second)+1; i++ {
				cmd, _ = step(c, at.Add(time.Duration(i)*time.Second), controlTick(following), tc.plan)
			}
			if cmd.ESSKw != tc.end {
				t.Fatalf("once followed: %+v, want %v", cmd, tc.end)
			}
		})
	}
}

// Only a battery waiting for its start is taken over.
func TestTakeOverOnlyFromAwaitStart(t *testing.T) {
	c := NewController(zeCfg(t).Control.Write)
	c.Start(testTS)
	c.ESSStarted(testTS)
	c.TakeOver(testTS, 200)
	if c.State() != WriteHold {
		t.Fatalf("a confirmed start taken over again: %s", c.State())
	}
}

// Through the console: after a restart took writing off, «Увімкнути
// запис» over the running battery passes the control without «Пуск УЗЕ»
// and journals it; a battery running in VSG or of unknown power is not
// taken from its own power.
func TestEnableOverARunningBatteryTakesItOver(t *testing.T) {
	enableAfterRestart := func(t *testing.T, values map[string]float64) (*Service, time.Time) {
		t.Helper()
		s, now := handOverReady(t)
		if _, err := s.gate.Enable("t", now.Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
		g, _, err := OpenWriteGate(s.cfg.Control.Write.StatePath, now)
		if err != nil {
			t.Fatal(err)
		}
		s.gate = g
		tk := tickAt(now, merge(essRunning(), values))
		s.lastTick.Store(&tk)
		r := s.onWriteRequest(context.Background(), now, writeRequest{action: "enable", by: "t", confirm: "ze", pinOK: true})
		if !r.OK {
			t.Fatalf("enable: %+v", r)
		}
		return s, now
	}

	s, now := enableAfterRestart(t, map[string]float64{"active_ess_power_kw": 240})
	if s.ctl.State() != WriteRun {
		t.Fatalf("state %s, want run without the hold", s.ctl.State())
	}
	at := now.Add(time.Second)
	s.stepWrite(context.Background(), at, tickAt(at, merge(essRunning(), map[string]float64{"active_ess_power_kw": 240})),
		&Decision{PBessVirtualKw: 300, ReasonCode: "test"})
	if c := s.writeCmd.Load(); c.State != WriteRun || c.ESSKw != 240 {
		t.Fatalf("first setpoint: %+v, want 240", c)
	}
	evs := eventsOf(t, s, EvWriteEnabled)
	if len(evs) != 1 || !strings.Contains(evs[0], "керування працюючою УЗЕ перейшло до IoT2050 при ввімкненні запису: перша уставка 240 кВт") {
		t.Fatalf("journal: %q", evs)
	}

	s, _ = enableAfterRestart(t, map[string]float64{"active_ess_power_kw": 240, "pcs_working_mode": 1})
	if s.ctl.State() != WriteAwaitStart {
		t.Fatalf("VSG taken over: %s", s.ctl.State())
	}
}
