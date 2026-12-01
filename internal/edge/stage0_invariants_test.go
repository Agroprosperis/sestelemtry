package edge

// The rules that hold whatever the readings, checked on random ones
// with a fixed seed (docs/reports/edge_refactoring_plan_2026-11.md,
// stage 0.4): they do not depend on how the code is built, so they
// stand through the refactoring as they are.
//
//   - the flag off, nothing is written;
//   - stopped, the battery gets 0;
//   - in the island the battery's setpoints are not written;
//   - a command is never over 40490 / 40492;
//   - no discharge at or under the floor, no charge at or over the top.

import (
	"context"
	"fmt"
	"math/rand"
	"testing"
	"time"
)

const invariantSteps = 3000

// randomTick is any second of the site; the battery's power is ess give
// or take a little, so a walk that follows its own commands goes on
// running between the faults it meets.
func randomTick(rng *rand.Rand, at time.Time, ess float64) Tick {
	f := func(lo, hi float64) float64 { return lo + rng.Float64()*(hi-lo) }
	vals := map[string]float64{
		"active_pv_power_kw": f(0, 700), "grid_connected_active_power_kw": f(-900, 1700),
		"active_ess_power_kw": ess + f(-5, 5), "soc_percent": f(0, 100),
		"ess_charge_max_kw": f(0, 1200), "ess_discharge_max_kw": f(0, 1200),
		"pv_rated_kw": float64(rng.Intn(4) * 220),
	}
	switch rng.Intn(400) {
	case 0:
		vals["sl_alarm_2"] = 0x10
	case 1:
		vals["pcs_shutdown"] = 1
	case 2:
		vals["meter_phase_a_voltage_v"] = f(0, 250)
	}
	return tickAt(at, vals)
}

// checkCommand holds every rule on one command.
func checkCommand(t *testing.T, i int, tk Tick, cmd WriteCommand, cfg WriteConfig) {
	t.Helper()
	where := fmt.Sprintf("step %d, %s: %+v", i, cmd.State, cmd)
	switch cmd.State {
	case WriteStopped, WriteStopping, WriteAwaitStart, WriteHold, WriteModeStop, WriteOff:
		if cmd.ESSKw != 0 {
			t.Fatalf("battery not at 0: %s", where)
		}
	}
	if islandState(cmd.State) && !cmd.ESSHold {
		t.Fatalf("battery setpoints written in the island: %s", where)
	}
	soc := tk.SocPercent
	switch {
	case cmd.ESSKw > 0:
		if tk.ESSDischargeMaxKw == nil || cmd.ESSKw > *tk.ESSDischargeMaxKw+0.05 {
			t.Fatalf("discharge over 40492 %v: %s", tk.ESSDischargeMaxKw, where)
		}
		if soc == nil || *soc <= cfg.SocMinPct {
			t.Fatalf("discharge at SOC %v: %s", soc, where)
		}
	case cmd.ESSKw < 0:
		if tk.ESSChargeMaxKw == nil || -cmd.ESSKw > *tk.ESSChargeMaxKw+0.05 {
			t.Fatalf("charge over 40490 %v: %s", tk.ESSChargeMaxKw, where)
		}
		if soc == nil || *soc >= cfg.SocMaxPct {
			t.Fatalf("charge at SOC %v: %s", soc, where)
		}
	}
}

// The controller on the grid, any readings, any engine verdict, the
// operator stopping and starting over now and then.
func TestInvariantsControllerOnTheGrid(t *testing.T) {
	cfg := zeCfg(t).Control.Write
	rng := rand.New(rand.NewSource(20261201))
	c := NewController(cfg)
	c.Start(testTS)
	at := testTS
	charged, discharged, stopped := 0, 0, 0
	last := 0.0
	defer func() {
		// The walk must reach what the rules are about.
		if charged < 100 || discharged < 100 || stopped < 100 {
			t.Errorf("walk too narrow: %d charging, %d discharging, %d stopped", charged, discharged, stopped)
		}
	}()
	for i := 0; i < invariantSteps; i++ {
		at = at.Add(time.Second)
		switch rng.Intn(60) {
		case 0:
			c.ESSStarted(at)
		case 1:
			c.Stop(at, "оператор", false)
		case 2:
			c.Start(at)
			c.ESSStarted(at.Add(-cfg.InitialHold))
		}
		if rng.Intn(3) == 0 {
			c.firstConfirmed = true
		}
		tk := randomTick(rng, at, last)
		cmd, _ := c.Step(ControlInputs{
			Now: at, Tick: tk, Decision: Decision{PBessVirtualKw: rng.Float64()*4000 - 2000, ReasonCode: "random"},
			ExportCapKw: 850, ImportLimitKw: 1700,
		})
		checkCommand(t, i, tk, cmd, cfg)
		last = cmd.ESSKw
		switch {
		case cmd.ESSKw < 0:
			charged++
		case cmd.ESSKw > 0:
			discharged++
		case cmd.State == WriteStopped:
			stopped++
		}
	}
}

// The controller in the island: whatever the readings, the battery's
// setpoints stay unwritten; 40381 gets only the reference.
func TestInvariantsControllerInTheIsland(t *testing.T) {
	cfg := zeCfg(t).Control.Write
	rng := rand.New(rand.NewSource(7))
	c := NewController(cfg).WithOffgrid(zeCfg(t).Offgrid)
	c.Start(testTS)
	c.StartOffgrid(testTS, SupplyBlackout)
	if !c.IslandBegin(testTS, "t") {
		t.Fatalf("no island from %s", c.State())
	}
	at := testTS
	refs := 0
	defer func() {
		if refs < 100 {
			t.Errorf("walk too narrow: %d seconds with a reference", refs)
		}
	}()
	for i := 0; i < invariantSteps; i++ {
		at = at.Add(time.Second)
		switch i {
		case 100:
			c.IslandUp(at)
			c.IslandPVOn()
		case invariantSteps - 300:
			c.IslandExit(at, "тест")
		}
		tk := randomTick(rng, at, rng.Float64()*800-400)
		var ref *float64
		if rng.Intn(2) == 0 {
			v := round1(rng.Float64()*800 - 400)
			ref = &v
		}
		mode := []SupplyMode{SupplyIsland, SupplyBlackout, SupplyUnknown}[rng.Intn(3)]
		cmd, _ := c.Step(ControlInputs{
			Now: at, Tick: tk, Decision: Decision{PBessVirtualKw: rng.Float64()*4000 - 2000},
			Supply: &SupplyState{Mode: mode, Fresh: mode != SupplyUnknown}, IslandRefKw: ref, ChargeMaxKw: 864,
		})
		if !islandState(cmd.State) {
			t.Fatalf("step %d left the island: %s", i, cmd.State)
		}
		if cmd.ESSRefKw != nil {
			refs++
		}
		checkCommand(t, i, tk, cmd, cfg)
		for _, reg := range []writeReg{regESSPower, regESSQ} {
			kw, ok := cmd.valueFor(reg)
			switch {
			case reg == regESSQ && ok:
				t.Fatalf("step %d: 40386 written in the island: %+v", i, cmd)
			case reg == regESSPower && ok && (cmd.ESSRefKw == nil || kw != *cmd.ESSRefKw):
				t.Fatalf("step %d: 40381 = %v in the island, not the reference: %+v", i, kw, cmd)
			}
		}
	}
}

// The engine's verdict, any readings and limits: within the policy,
// within 40490/40492, no discharge at the floor, no charge at the top.
func TestInvariantsEngine(t *testing.T) {
	cfg := zeCfg(t)
	rng := rand.New(rand.NewSource(42))
	moving := 0
	defer func() {
		if moving < 500 {
			t.Errorf("walk too narrow: %d non-zero verdicts", moving)
		}
	}()
	for i := 0; i < invariantSteps; i++ {
		m := zeManifest(testTS, 850)
		m.Preset = []string{PresetSelfConsumption, PresetEconomicArbitrage}[rng.Intn(2)]
		m.Limits = ManifestLimits{EssChargeMaxKw: float64(rng.Intn(1000)), EssDischargeMaxKw: float64(rng.Intn(1000))}
		m.ExportAllowed = rng.Intn(2) == 0
		m.Plan = &Plan{Granularity: "1h", Intervals: []PlanInterval{{TS: testTS.Truncate(time.Hour), EssKw: rng.Float64()*3000 - 1500}}}
		tk := randomTick(rng, testTS, rng.Float64()*1800-900)
		d, _ := Decide(tk, m, cfg)
		p := resolveParams(testTS, m, cfg)
		where := fmt.Sprintf("step %d: %v kW (%s), soc %v, limits %+v", i, d.PBessVirtualKw, d.ReasonCode, tk.SocPercent, m.Limits)
		if d.PBessVirtualKw != 0 {
			moving++
		}
		if d.PBessVirtualKw > 0 {
			if p.dischargeMaxKw > 0 && d.PBessVirtualKw > p.dischargeMaxKw+0.05 {
				t.Fatalf("over the policy: %s", where)
			}
			if max := tk.ESSDischargeMaxKw; max != nil && *max > 0 && d.PBessVirtualKw > *max+0.05 {
				t.Fatalf("over 40492: %s", where)
			}
			if tk.SocPercent == nil || *tk.SocPercent <= p.socMinPct {
				t.Fatalf("discharge at the floor: %s", where)
			}
		}
		if d.PBessVirtualKw < 0 {
			if p.chargeMaxKw > 0 && -d.PBessVirtualKw > p.chargeMaxKw+0.05 {
				t.Fatalf("over the policy: %s", where)
			}
			if max := tk.ESSChargeMaxKw; max != nil && *max > 0 && -d.PBessVirtualKw > *max+0.05 {
				t.Fatalf("over 40490: %s", where)
			}
			if tk.SocPercent == nil || *tk.SocPercent >= p.socMaxPct {
				t.Fatalf("charge at the top: %s", where)
			}
		}
	}
}

// The flag off: no register of any logger is written, whatever is asked
// and whatever the command says.
func TestInvariantsNothingWrittenWithTheFlagOff(t *testing.T) {
	s := writeService(t, zeCfg(t))
	rng := rand.New(rand.NewSource(1))
	f := newFakeLogger()
	ctx := context.Background()
	addrs := []uint16{40196, 40197, 40198, 40199, 40200, 40201, 40202, 40203, 40378, 40381, 40384, 40386, 44360, 44362, 44365, 44376}
	ids := []string{CmdESSStart, CmdPVStart, CmdPCSVSG, CmdBSOneClick, CmdBSNormal, CmdESSStop}
	for i := 0; i < invariantSteps; i++ {
		s.writeCmd.Store(&WriteCommand{At: testTS, State: WriteRun, ESSKw: rng.Float64()*2000 - 1000, PVLimitKw: rng.Float64() * 700, PVKnown: true})
		addr, value := addrs[rng.Intn(len(addrs))], uint16(rng.Intn(4))
		reg := writeReg{Addr: addr, Name: fmt.Sprint(addr), Role: []DeviceRole{RolePV, RoleESS}[rng.Intn(2)], Signed: true, Scale: 10, Active: true}
		payload, _, _ := reg.encode(rng.Float64()*1000 - 500)
		if err := s.guardedWrite(ctx, f, reg, payload); err != errWriteOff {
			t.Fatalf("step %d: write %d: %v", i, addr, err)
		}
		if err := s.guardedWriteSingle(ctx, f, reg.Role, ids[rng.Intn(len(ids))], addr, value); err != errWriteOff {
			t.Fatalf("step %d: one-shot %d = %d: %v", i, addr, value, err)
		}
	}
	if w, sw := f.written(), f.singleWrites(); len(w) != 0 || len(sw) != 0 {
		t.Fatalf("written: %v, one-shots %v", w, sw)
	}
}
