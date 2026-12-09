package edge

import (
	"context"
	"testing"
	"time"
)

// encombiTick is a fresh Encombi reading on top of the usual tick.
func encombiTick(bits uint16, busV, genKw float64) Tick {
	return controlTick(map[string]float64{
		keyEncombiDI: float64(bits), keyGenAlive: 1, keyGenPowerKw: genKw,
		keyBusVoltageA: busV, keyBusVoltageB: busV, keyBusVoltageC: busV,
	})
}

func TestClassifySupply(t *testing.T) {
	cases := []struct {
		name  string
		bits  uint16
		busV  float64
		alive float64
		want  SupplyMode
	}{
		// 26.11.2026 13:15, from the IoT2050: T1, section, ESS, RN1, RN2, PQ.
		{"grid via T1", 0x01CE, 228, 1, SupplyGrid},
		// 15.11.2026 20:05:22: the grid back on T1.
		{"grid back", 0x014E, 228, 1, SupplyGrid},
		{"grid via T2", 1<<diT2 | 1<<diRN2 | 1<<diPQ, 228, 1, SupplyGrid},
		// 15.11.2026 19:55–20:00: island → no voltage → generator.
		{"island", 0x020C, 229, 1, SupplyIsland},
		{"island stopped, PQ", 0x010C, 0, 1, SupplyBlackout},
		{"RN3 up, breaker open", 0x050C, 0, 1, SupplyBlackout},
		{"generator on the bus", 0x052C, 231, 1, SupplyGenerator},
		{"generator breaker on a dead bus", 0x052C, 0, 1, SupplyBlackout},
		// Relays before the incomers: live grid behind open 1QF/2QF.
		{"relays without incomers", 1<<diRN1 | 1<<diRN2 | 1<<diVSG | 1<<diESS, 0, 1, SupplyBlackout},
		{"relays without incomers, live bus", 1<<diRN1 | 1<<diRN2 | 1<<diVSG | 1<<diESS, 230, 1, SupplyIsland},
		{"grid and generator", 0x01CE | 1<<diGen, 228, 1, SupplyTransition},
		{"meter offline", 0x01CE, 228, 0, SupplyUnknown},
	}
	for _, c := range cases {
		tk := encombiTick(c.bits, c.busV, 0)
		tk.Values[keyGenAlive] = c.alive
		if got := classifySupply(supplyInputsOf(tk), 180); got != c.want {
			t.Errorf("%s (0x%04X, %g V): %s, want %s", c.name, c.bits, c.busV, got, c.want)
		}
	}
	if got := classifySupply(supplyInputsOf(controlTick(nil)), 180); got != SupplyUnknown {
		t.Errorf("no Encombi reading: %s", got)
	}
}

// ze 27–28.11: in all four blackouts the generator meter (199) fell
// silent 29 s after the bus went dead, the inputs still fresh. A dead
// bus is a blackout only when nothing can hold it: no grid on the
// inputs, the generator's breaker open, the battery stopped (40540).
func TestSilentMeterOnADeadBus(t *testing.T) {
	cases := []struct {
		name    string
		bits    uint16
		stopped bool
		want    SupplyMode
	}{
		{"switch in VSG, incomers open, battery stopped", 0x020C, true, SupplyBlackout},
		{"relays live, incomers open, battery stopped (ze 716)", 0x02CC, true, SupplyBlackout},
		{"battery running: an island may hold the bus", 0x020C, false, SupplyUnknown},
		{"generator breaker closed", 0x020C | 1<<diGen, true, SupplyUnknown},
		{"grid on T1", 0x01CE, true, SupplyUnknown},
	}
	for _, c := range cases {
		tk := encombiTick(c.bits, 0, 0)
		tk.Values[keyGenAlive] = 0
		tk.PCSShutdown = &c.stopped
		if got := classifySupply(supplyInputsOf(tk), 180); got != c.want {
			t.Errorf("%s (0x%04X): %s, want %s", c.name, c.bits, got, c.want)
		}
	}
}

func TestSwitchPosition(t *testing.T) {
	for bits, want := range map[uint16]SwitchPos{
		0x01CE:                 SwitchPQ,
		0x020C:                 SwitchVSG,
		0x000C:                 SwitchOff,
		1<<diPQ | 1<<diVSG | 2: SwitchUnknown,
	} {
		if got := switchPosition(supplyInputsOf(encombiTick(bits, 230, 0))); got != want {
			t.Errorf("0x%04X: %s, want %s", bits, got, want)
		}
	}
	if got := switchPosition(supplyInputsOf(controlTick(nil))); got != SwitchUnknown {
		t.Errorf("no reading: %s", got)
	}
}

// §4.2: a new mode is taken once it holds 2 s; a shorter blink is not.
func TestSupplyTrackerDebounce(t *testing.T) {
	tr := newSupplyTracker(2 * time.Second)
	at := func(s float64) time.Time { return testTS.Add(time.Duration(s * float64(time.Second))) }
	if ch, _, _, _ := tr.observe(at(0), SupplyGrid, SwitchPQ); ch || tr.mode != SupplyUnknown {
		t.Fatalf("taken at once: %s", tr.mode)
	}
	if ch, _, prev, _ := tr.observe(at(2), SupplyGrid, SwitchPQ); !ch || tr.mode != SupplyGrid || prev != SupplyUnknown {
		t.Fatalf("after 2 s: %v %s %s", ch, tr.mode, prev)
	}
	tr.observe(at(3), SupplyBlackout, SwitchPQ)
	tr.observe(at(4.5), SupplyBlackout, SwitchPQ)
	if ch, _, _, _ := tr.observe(at(4.9), SupplyGrid, SwitchPQ); ch || tr.mode != SupplyGrid {
		t.Fatalf("a 1.9 s blink changed the mode: %s", tr.mode)
	}
	tr.observe(at(10), SupplyBlackout, SwitchVSG)
	ch, sw, _, prevSw := tr.observe(at(12), SupplyBlackout, SwitchVSG)
	if !ch || sw || tr.mode != SupplyBlackout || !tr.modeSince.Equal(at(10)) || prevSw != SwitchVSG {
		t.Fatalf("blackout: %v %v %s since %v", ch, sw, tr.mode, tr.modeSince)
	}
	st := tr.state(supplyInputs{})
	if !st.SwitchHeld(at(15), SwitchVSG, 5*time.Second) || st.SwitchHeld(at(14), SwitchVSG, 5*time.Second) {
		t.Fatal("switch held is counted from its change")
	}
}

// The checks wait for a mode without the grid at most debounce + 3 s,
// however the readings flicker.
func TestSupplySettlingIsBounded(t *testing.T) {
	tr := newSupplyTracker(2 * time.Second)
	tr.observe(testTS, SupplyGrid, SwitchPQ)
	tr.observe(testTS.Add(2*time.Second), SupplyGrid, SwitchPQ)
	raws := []SupplyMode{SupplyBlackout, SupplyUnknown}
	for i := 3; i <= 12; i++ {
		tr.observe(testTS.Add(time.Duration(i)*time.Second), raws[i%2], SwitchPQ)
		want := raws[i%2] == SupplyBlackout && i < 3+5
		if got := tr.state(supplyInputs{}).Settling; got != want {
			t.Fatalf("at %d s (%s): settling %v, want %v", i, raws[i%2], got, want)
		}
	}
	if tr.mode != SupplyGrid {
		t.Fatalf("a flicker took the mode: %s", tr.mode)
	}
}

func TestSupplyStatusOffGrid(t *testing.T) {
	cfg := zeCfg(t)
	tk := encombiTick(0x052C, 231, 300)
	tk.PVPowerKw, tk.ESSPowerKw = f64ptr(50), f64ptr(-100)
	st := SupplyState{Mode: SupplyGenerator, Switch: SwitchPQ, Fresh: true, Bits: 0x052C, GenPowerKw: f64ptr(300), BusVoltageV: f64ptr(231)}
	out := buildSupplyStatus(st, tk, ControllerEMS, cfg, 1720)
	if out.ModeLabel != "Генератор" || out.SwitchLabel != "PQ" || out.ControllerLabel != "IoT2050, запис увімкнено" {
		t.Fatalf("labels: %+v", out)
	}
	if out.LoadKw == nil || *out.LoadKw != 250 || out.GenLoadPct == nil || *out.GenLoadPct != 41 || out.GenMinPct != 30 {
		t.Fatalf("load %v, generator %v %%", out.LoadKw, out.GenLoadPct)
	}
	// 50 % → 20 % of 1720 kWh at 200 kW net: 154.8 min, down to the
	// minute (ems_offgrid_block_ui.md §14.10 п.109).
	if out.AutonomyMin == nil || *out.AutonomyMin != 154 {
		t.Fatalf("autonomy %v", out.AutonomyMin)
	}
	if !out.Inputs["gen"] || !out.Inputs["rn3"] || out.Inputs["t1"] || out.DIBits == nil || *out.DIBits != 0x052C {
		t.Fatalf("inputs %+v", out.Inputs)
	}
	unknown := buildSupplyStatus(SupplyState{Mode: SupplyUnknown, Switch: SwitchUnknown}, controlTick(nil), ControllerEncombi, cfg, 1720)
	if unknown.Restriction == "" || unknown.DIBits != nil || unknown.SwitchLabel != "не читається" {
		t.Fatalf("unknown: %+v", unknown)
	}
}

// §5.2 at ze: 716 = 0x02CC is the island under Encombi with the grid back
// on both relays (26.11 19:56 onwards); 0x020C is the island with the
// grid still gone. The warning shows in any island and nothing acts on it.
func TestGridOnIncomerWarning(t *testing.T) {
	cfg := zeCfg(t)
	status := func(bits uint16, mode SupplyMode) *SupplyStatus {
		st := SupplyState{Mode: mode, Switch: SwitchVSG, Fresh: true, Bits: bits, BusVoltageV: f64ptr(230)}
		return buildSupplyStatus(st, encombiTick(bits, 230, 0), ControllerEncombi, cfg, 1720)
	}
	if w := status(0x02CC, SupplyIsland).Warning; w != "Мережа на вводі є. Спершу зупиніть острів, потім вмикайте ввід" {
		t.Fatalf("716: %q", w)
	}
	// The vendor's 60 s (§5.2): how long the voltage has held, and wait
	// before it is the grid back.
	held := func(d time.Duration) string {
		tk := encombiTick(0x02CC, 230, 0)
		st := SupplyState{Mode: SupplyIsland, Switch: SwitchVSG, Fresh: true, Bits: 0x02CC, BusVoltageV: f64ptr(230), IncomerSince: tk.TS.Add(-d)}
		return buildSupplyStatus(st, tk, ControllerEncombi, cfg, 1720).Warning
	}
	if w := held(42 * time.Second); w != "Мережа на вводі є. Спершу зупиніть острів, потім вмикайте ввід. Напруга на вводі тримається 42 с — зачекайте, мережа ще не стабільна" {
		t.Fatalf("42 s: %q", w)
	}
	if w := held(75 * time.Second); w != "Мережа на вводі є. Спершу зупиніть острів, потім вмикайте ввід. Напруга на вводі тримається 75 с" {
		t.Fatalf("75 s: %q", w)
	}
	for _, c := range []struct {
		bits uint16
		mode SupplyMode
	}{
		{0x020C, SupplyIsland},  // no grid on the relays
		{0x02CE, SupplyGrid},    // T1 closed: the grid feeds the bus
		{0x02CC, SupplyUnknown}, // stale data: no claim
	} {
		if w := status(c.bits, c.mode).Warning; w != "" {
			t.Errorf("0x%04X %s: %q", c.bits, c.mode, w)
		}
	}
}

// «із генератором до …»: 734 + 40492 capped by the manifest's passport
// (the cloud said 1 817 for 40492 = 1 083 on 29.11).
func TestGenPowerMax(t *testing.T) {
	s := writeService(t, zeCfg(t))
	tk := controlTick(nil)
	tk.ESSDischargeMaxKw = f64ptr(1083)
	if v := s.genPowerMaxKw(tk); v == nil || *v != 1817 {
		t.Fatalf("without a manifest: %v", v)
	}
	s.manifest.Store(&Manifest{Limits: ManifestLimits{EssDischargeMaxKw: 864}})
	if v := s.genPowerMaxKw(tk); v == nil || *v != 1598 {
		t.Fatalf("with the passport: %v", v)
	}
	tk.ESSDischargeMaxKw = nil
	if v := s.genPowerMaxKw(tk); v != nil {
		t.Fatalf("40492 unread: %v", *v)
	}
}

// With encombi off nothing changes: no keys in the tick, no status line.
func TestObserveSupplyOffIsANoop(t *testing.T) {
	s := writeService(t, zeCfg(t))
	r := encombiReading{At: testTS, DIBits: 0x01CE, Alive: true, BusV: [3]float64{228, 230, 229}}
	s.lastEncombi.Store(&r)
	tk := controlTick(nil)
	s.observeSupply(context.Background(), testTS, &tk)
	if _, ok := tk.Values[keyEncombiDI]; ok || s.publishSupply(tk) != nil || s.buildHealth(testTS).Supply != nil {
		t.Fatal("encombi off still fed the tick or the status line")
	}
}

func TestObserveSupplyTakesTheMode(t *testing.T) {
	cfg := zeCfg(t)
	cfg.Encombi.Enabled, cfg.Encombi.Host = true, "10.28.40.103"
	s := writeService(t, cfg)
	s.supply = newSupplyTracker(cfg.Encombi.Debounce)
	for i := 0; i <= 3; i++ {
		now := testTS.Add(time.Duration(i) * time.Second)
		r := encombiReading{At: now, DIBits: 0x01CE, Alive: true, BusV: [3]float64{228, 230, 229}}
		s.lastEncombi.Store(&r)
		tk := controlTick(nil)
		s.observeSupply(context.Background(), now, &tk)
		if tk.Values[keyEncombiDI] != 0x01CE || tk.Values[keyBusVoltageB] != 230 {
			t.Fatalf("tick values %v", tk.Values)
		}
	}
	st := s.publishSupply(controlTick(nil))
	if st == nil || st.Mode != SupplyGrid || st.Controller != ControllerEncombi || s.buildHealth(testTS).Supply != st {
		t.Fatalf("status %+v", st)
	}
	// A reading older than stale_after is no reading: unknown after 2 s.
	for i := 4; i <= 12; i++ {
		tk := controlTick(nil)
		s.observeSupply(context.Background(), testTS.Add(time.Duration(i)*time.Second), &tk)
		if _, ok := tk.Values[keyEncombiDI]; ok && i > 8 {
			t.Fatalf("stale reading at %d s still in the tick", i)
		}
	}
	if s.supplyNow.Mode != SupplyUnknown {
		t.Fatalf("stale data: %s", s.supplyNow.Mode)
	}
}

// block_ui §13 п.17: a dead bus after an island is «Острів зупинено»; the
// status names the mode before the one taken.
func TestSupplyTrackerRemembersTheModeBefore(t *testing.T) {
	tr := newSupplyTracker(2 * time.Second)
	at := func(s int) time.Time { return time.Date(2026, 12, 4, 8, 0, s, 0, time.UTC) }
	for s := 0; s < 4; s++ {
		tr.observe(at(s), SupplyIsland, SwitchVSG)
	}
	for s := 4; s < 8; s++ {
		tr.observe(at(s), SupplyBlackout, SwitchOff)
	}
	st := tr.state(supplyInputs{fresh: true})
	if st.Mode != SupplyBlackout || st.PrevMode != SupplyIsland {
		t.Fatalf("mode %s after %s", st.Mode, st.PrevMode)
	}
	if out := buildSupplyStatus(st, encombiTick(0, 0, 0), ControllerEncombi, zeCfg(t), 1720); out.PrevMode != SupplyIsland {
		t.Fatalf("status prev_mode %q", out.PrevMode)
	}
}

// block_ui §14.10 п.53: «Невідомо» between the island and the dead bus,
// or a restart, does not hide the island.
func TestSupplyTrackerModeBeforeThroughUnknownAndRestart(t *testing.T) {
	at := func(s int) time.Time { return time.Date(2026, 12, 4, 8, 0, s, 0, time.UTC) }
	tr := newSupplyTracker(2 * time.Second)
	for s, m := range []SupplyMode{SupplyIsland, SupplyIsland, SupplyIsland, SupplyIsland, SupplyUnknown, SupplyUnknown, SupplyUnknown, SupplyUnknown, SupplyBlackout, SupplyBlackout, SupplyBlackout, SupplyBlackout} {
		tr.observe(at(s), m, SwitchOff)
	}
	if st := tr.state(supplyInputs{fresh: true}); st.Mode != SupplyBlackout || st.PrevMode != SupplyIsland {
		t.Fatalf("through unknown: %s after %s", st.Mode, st.PrevMode)
	}

	ctx := context.Background()
	bb := testBlackbox(t)
	now := at(0)
	for _, ev := range []Event{
		supplyEvent(now.Add(-6*time.Minute), SupplyGrid, SupplyIsland, SupplyState{}),
		supplyEvent(now.Add(-5*time.Minute), SupplyIsland, SupplyUnknown, SupplyState{}),
	} {
		if err := bb.WriteEvent(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	start := func(clock time.Time) SupplyState {
		s := &Service{bb: bb, clock: func() time.Time { return clock }}
		s.supply = newSupplyTracker(2 * time.Second)
		s.seedSupply(ctx)
		for k := 0; k < 4; k++ {
			s.supply.observe(clock.Add(time.Duration(k)*time.Second), SupplyBlackout, SwitchOff)
		}
		return s.supply.state(supplyInputs{fresh: true})
	}
	if st := start(now); st.PrevMode != SupplyIsland {
		t.Fatalf("after a restart: %s after %q", st.Mode, st.PrevMode)
	}
	if st := start(now.Add(time.Hour)); st.PrevMode == SupplyIsland {
		t.Fatal("an island an hour before the start")
	}
}

// block_ui §14.10 п.58, п.52: the status says when the grid went and
// whether the switch's transitions are on.
func TestSupplyStatusOffSince(t *testing.T) {
	off := time.Date(2026, 12, 4, 8, 6, 0, 0, time.UTC)
	st := SupplyState{Mode: SupplyIsland, ModeSince: off.Add(7 * time.Hour), OffSince: off, Fresh: true}
	out := buildSupplyStatus(st, encombiTick(0, 0, 0), ControllerEncombi, zeCfg(t), 1720)
	if out.OffSince == nil || !out.OffSince.Equal(off) {
		t.Fatalf("off_since %v", out.OffSince)
	}
}

func TestWholeKw(t *testing.T) {
	for v, want := range map[float64]string{-218.1: "−218", -0.3: "0", 230.4: "230", 0: "0"} {
		if got := wholeKw(v); got != want {
			t.Fatalf("%v: %q", v, got)
		}
	}
}
