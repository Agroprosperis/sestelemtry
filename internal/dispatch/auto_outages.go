package dispatch

import "math"

// AutoOutages are the charge rules of «Auto з відключеннями»
// (ems_planner_offgrid.md §2.10) for the AUTO hours; they act with the
// island rules only.
type AutoOutages struct {
	// MinPct is rule 1 by hour: the charge at the end of hour i the plan
	// reaches at once and keeps with the grid — the more of the next
	// outage's need (§2.7, the advice's number) and the standing reserve.
	MinPct []float64
	// TargetPct is rule 3: the charge at the start of each outage;
	// TargetAt, by hour, the next outage's own (09.12.2026) where set.
	TargetPct float64
	TargetAt  []float64
	// WaitHours and MinGainPct are rule 2: the charge above the minimum
	// waits only for an hour at most WaitHours ahead and MinGainPct %
	// cheaper than the current one.
	WaitHours  int
	MinGainPct float64
	// Asap is planner.auto_charge_mode «asap»: no rule 2 — at once at full
	// power to the next outage's target, or to the ceiling with none ahead.
	Asap bool
	// DeadbandPct is planner.target_deadband_pct: a charge this close to a
	// target or the minimum counts as there (10.12.2026).
	DeadbandPct float64
}

// IssueAutoTarget marks rule 3's warning: the charge the plan comes to
// an outage with is short of the target (§2.10, §2.2).
const IssueAutoTarget = "auto_target"

func autoOn(in Inputs) bool { return in.AutoOutages != nil && in.IslandRules }

func (a *AutoOutages) minKwh(in Inputs, i int, ceiling float64) float64 {
	if i >= len(a.MinPct) {
		return 0
	}
	return math.Min(ceiling, in.Site.CapacityKwh*a.MinPct[i]/100)
}

func (a *AutoOutages) targetPctAt(i int) float64 {
	if i >= 0 && i < len(a.TargetAt) && a.TargetAt[i] > 0 {
		return a.TargetAt[i]
	}
	return a.TargetPct
}

func (a *AutoOutages) targetKwh(in Inputs, i int, ceiling float64) float64 {
	return math.Min(ceiling, in.Site.CapacityKwh*a.targetPctAt(i)/100)
}

func (a *AutoOutages) deadbandKwh(in Inputs) float64 {
	return in.Site.CapacityKwh * math.Max(0, a.DeadbandPct) / 100
}

// held is the zone round a level (10.12.2026): the charge now within it,
// before any outage, keeps the level where it is — no top-up for it.
func (a *AutoOutages) held(in Inputs, i int, level float64) float64 {
	if in.StartKwh >= level || in.StartKwh < level-a.deadbandKwh(in) {
		return level
	}
	for j := 0; j <= i; j++ {
		if OffGridHour(in, j) {
			return level
		}
	}
	return in.StartKwh
}

// mayWait is rule 2: an hour with the grid within WaitHours of hour i,
// before any outage, is MinGainPct cheaper to charge in.
func (a *AutoOutages) mayWait(in Inputs, i, count int) bool {
	if a.Asap || a.WaitHours <= 0 || in.Rdn[i] == nil {
		return false
	}
	now, _ := in.Site.Prices(*in.Rdn[i])
	if now <= 0 {
		return false
	}
	for j := i + 1; j <= i+a.WaitHours && j < count; j++ {
		if OffGridHour(in, j) {
			return false
		}
		if in.Rdn[j] == nil {
			continue
		}
		if buy, _ := in.Site.Prices(*in.Rdn[j]); buy <= now*(1-a.MinGainPct/100) {
			return true
		}
	}
	return false
}

// outageAhead: an outage starts after hour i within the solved hours.
func outageAhead(in Inputs, i, count int) bool {
	for j := i + 1; j < count; j++ {
		if OffGridHour(in, j) {
			return true
		}
	}
	return false
}

// outageNext: hour i has the grid and hour i + 1 starts an outage.
func outageNext(in Inputs, i, count int) bool {
	return i+1 < count && !OffGridHour(in, i) && OffGridHour(in, i+1)
}

// chargeRoomKwh is the most hour i can put into the battery, as the LP
// bounds its charge.
func chargeRoomKwh(in Inputs, m Model, i int) float64 {
	load, _, _ := loadAt(in, m, i)
	net := load - pvAt(in, i)
	room := math.Max(0, -net)
	if m.Cfg.GridCharge {
		room = math.Max(0, m.Cfg.ImportCapKw-net)
	}
	return gridShare(in, i) * hourShare(in, i) * math.Min(in.Site.ChargeKw, room) * in.Site.Eta()
}

// autoRest is rule 2 as the charge each hour ends with while the plan
// charges up from now, or from an outage's end: at once to the minimum,
// then on to the outage's target unless an hour soon is cheaper enough;
// once there, nothing more is asked until the next outage. NaN where
// nothing is asked. An hour of the operator's command charges as he
// asked; an outage takes off what its load needs.
func autoRest(in Inputs, m Model, count int, blocks []islandBlock, ceiling float64) []float64 {
	a := in.AutoOutages
	eta := in.Site.Eta()
	need := map[int]float64{}
	for _, bl := range blocks {
		for k, h := range bl.hours {
			need[h] = bl.need[k]
		}
	}
	db := a.deadbandKwh(in)
	out := make([]float64, count)
	e, charging := in.StartKwh, true
	for i := 0; i < count; i++ {
		out[i] = math.NaN()
		if OffGridHour(in, i) {
			e = math.Max(math.Min(e, islandFloorKwh(in, i)), e-need[i]/eta)
			charging = true
			continue
		}
		if i < len(m.Commands) && m.Commands[i] != nil && m.Commands[i].Type != CmdAuto {
			continue
		}
		low := a.minKwh(in, i, ceiling)
		goal := low
		switch {
		case outageAhead(in, i, count):
			goal = math.Max(goal, a.targetKwh(in, i, ceiling))
		case a.Asap:
			goal = ceiling
		}
		if !charging || e >= goal-db-1e-6 {
			charging = false
			continue
		}
		upTo := goal
		if a.mayWait(in, i, count) {
			upTo = low
		}
		e = math.Max(e, math.Min(upTo, e+chargeRoomKwh(in, m, i)))
		out[i] = e
	}
	return out
}

// autoGoals are §2.10's stages, each a list of shortfalls under a
// charge: rule 1's minimum on every hour with the grid (their sum is
// least when the charge comes at once), rule 3's target at each
// outage's start, rule 2's charge-up.
func autoGoals(b *lpBuilder, in Inputs, m Model, count int, blocks []islandBlock, stateAt []map[int]float64, floor, ceiling float64) [][]int {
	if !autoOn(in) {
		return nil
	}
	a := in.AutoOutages
	under := func(i int, level float64) int {
		gap := b.variable(0)
		low := negate(stateAt[i])
		low[gap] = -1
		b.limit(low, in.StartKwh-level)
		return gap
	}
	var minimum, target, rest []int
	for i := 0; i < count; i++ {
		if OffGridHour(in, i) {
			continue
		}
		if v := a.held(in, i, a.minKwh(in, i, ceiling)); v > floor+1e-6 {
			minimum = append(minimum, under(i, v))
		}
		if outageNext(in, i, count) {
			target = append(target, under(i, a.held(in, i, a.targetKwh(in, i, ceiling))))
		}
	}
	for i, v := range autoRest(in, m, count, blocks, ceiling) {
		if !math.IsNaN(v) {
			rest = append(rest, under(i, v))
		}
	}
	return [][]int{minimum, target, rest}
}

// autoTargetIssues is rule 3's warning (§2.2): the plan comes to an
// outage short of the target — the charge it will have.
func autoTargetIssues(in Inputs, hours []HourResult, count int) []Issue {
	if !autoOn(in) {
		return nil
	}
	a := in.AutoOutages
	var out []Issue
	for i := 0; i < count && i < len(hours); i++ {
		target := math.Min(in.Site.SocMaxPct, a.targetPctAt(i))
		if !outageNext(in, i, count) || hours[i].Soc == nil || *hours[i].Soc >= target-math.Max(0.5, a.DeadbandPct) {
			continue
		}
		out = append(out, Issue{Hour: i, Source: "network", Outage: true, Kind: IssueAutoTarget,
			Text: "до відключення заряд буде " + Fmt(*hours[i].Soc) + " % замість " + Fmt(target) + " %: не встигнути зарядити"})
	}
	return out
}
