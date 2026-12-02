package dispatch

import (
	"fmt"
	"testing"
)

// Worst case for the desk preview: 24 known hours, a manual goal on
// every one of them (24 lexicographic stages + overflow + economics).
func BenchmarkSimulateAllHoursManual(b *testing.B) {
	site := zeSite()
	n := 24
	m := Model{Loads: make([]*float64, n), Commands: make([]*Command, n), Cfg: defaultCfg()}
	in := Inputs{Site: site, StartKwh: 900, PV: make([]float64, n), Rdn: make([]*float64, n)}
	types := []CommandType{CmdCover, CmdSolar, CmdTarget, CmdCap, CmdExport, CmdFixed}
	for i := 0; i < n; i++ {
		m.Loads[i] = kw(150 + float64(i%5)*60)
		if i >= 8 && i <= 17 {
			in.PV[i] = 450
		}
		in.Rdn[i] = kw(2 + float64(i%7))
		t := types[i%len(types)]
		c := Command{Type: t, Value: 200, ID: fmt.Sprintf("b%d", i)}
		if t == CmdTarget {
			c.Value = 60
		}
		if t == CmdFixed {
			c.Direction = "discharge"
		}
		m.Commands[i] = &c
	}
	for i := 0; i < b.N; i++ {
		if _, err := Simulate(in, m); err != nil {
			b.Fatal(err)
		}
	}
}

// ze 30.11 with the switch off: three outages (08–10, 14–16, 18–22), the
// rest of the hours under manual goals, a dear evening — every outage
// tempts the plan to keep the energy, so each is fixed and tried both
// ways (ems_planner_offgrid.md §2.1).
func BenchmarkSimulateThreeOutages(b *testing.B) {
	site := zeSite()
	n := 24
	m := Model{Loads: make([]*float64, n), Commands: make([]*Command, n), Cfg: defaultCfg()}
	in := Inputs{Site: site, StartKwh: site.CapacityKwh * 0.6, PV: make([]float64, n), Rdn: make([]*float64, n),
		OutageHours: map[int]float64{}, IslandMaxKw: 576}
	types := []CommandType{CmdCover, CmdSolar, CmdTarget, CmdCap, CmdExport, CmdFixed}
	for i := 0; i < n; i++ {
		m.Loads[i] = kw(300)
		in.Rdn[i] = kw(2 + float64(i%7))
		if i >= 19 {
			in.Rdn[i] = kw(15)
		}
		switch {
		case i == 8 || i == 9 || i == 14 || i == 15 || (i >= 18 && i <= 21):
			in.OutageHours[i] = 1
		default:
			t := types[i%len(types)]
			c := Command{Type: t, Value: 200, ID: fmt.Sprintf("b%d", i)}
			if t == CmdTarget {
				c.Value = 60
			}
			if t == CmdFixed {
				c.Direction = "discharge"
			}
			m.Commands[i] = &c
		}
	}
	for i := 0; i < b.N; i++ {
		if _, err := Simulate(in, m); err != nil {
			b.Fatal(err)
		}
	}
}

// The same day in «Auto з відключеннями» (ems_planner_offgrid.md §2.10):
// no manual goals, the island rules, the minimum, the target and the
// charge-up as three more stages.
func BenchmarkSimulateAutoOutages(b *testing.B) {
	site := zeSite()
	n := 24
	m := Model{Loads: make([]*float64, n), Commands: make([]*Command, n), Cfg: defaultCfg()}
	in := Inputs{Site: site, StartKwh: site.CapacityKwh * 0.25, PV: make([]float64, n), Rdn: make([]*float64, n),
		OutageHours: map[int]float64{}, IslandMaxKw: 576, IslandRules: true, IslandFloorPct: 20, LoadMarginPct: 20}
	minPct := make([]float64, n)
	for i := 0; i < n; i++ {
		m.Loads[i] = kw(300)
		in.Rdn[i] = kw(2 + float64(i%7))
		if i >= 19 {
			in.Rdn[i] = kw(15)
		}
		if i == 8 || i == 9 || i == 14 || i == 15 || (i >= 18 && i <= 21) {
			in.OutageHours[i] = 1
		}
		minPct[i] = 50
	}
	in.AutoOutages = &AutoOutages{MinPct: minPct, TargetPct: 90, WaitHours: 2, MinGainPct: 10}
	for i := 0; i < b.N; i++ {
		if _, err := Simulate(in, m); err != nil {
			b.Fatal(err)
		}
	}
}
