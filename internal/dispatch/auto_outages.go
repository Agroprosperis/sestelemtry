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
	// TargetPct is rule 3: the charge at the start of each outage.
	TargetPct float64
	// WaitHours and MinGainPct are rule 2: the charge above the minimum
	// waits only for an hour at most WaitHours ahead and MinGainPct %
	// cheaper than the current one.
	WaitHours  int
	MinGainPct float64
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

func (a *AutoOutages) targetKwh(in Inputs, ceiling float64) float64 {
	return math.Min(ceiling, in.Site.CapacityKwh*a.TargetPct/100)
}

// mayWait is rule 2: an hour with the grid within WaitHours of hour i,
// before any outage, is MinGainPct cheaper to charge in.
func (a *AutoOutages) mayWait(in Inputs, i, count int) bool {
	if a.WaitHours <= 0 || in.Rdn[i] == nil {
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
	target := a.targetKwh(in, ceiling)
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
		if outageAhead(in, i, count) {
			goal = math.Max(goal, target)
		}
		if !charging || e >= goal-1e-6 {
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
		if v := a.minKwh(in, i, ceiling); v > floor+1e-6 {
			minimum = append(minimum, under(i, v))
		}
		if outageNext(in, i, count) {
			target = append(target, under(i, a.targetKwh(in, ceiling)))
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
	target := math.Min(in.Site.SocMaxPct, in.AutoOutages.TargetPct)
	var out []Issue
	for i := 0; i < count && i < len(hours); i++ {
		if !outageNext(in, i, count) || hours[i].Soc == nil || *hours[i].Soc >= target-0.5 {
			continue
		}
		out = append(out, Issue{Hour: i, Source: "network", Outage: true, Kind: IssueAutoTarget,
			Text: "до відключення заряд буде " + Fmt(*hours[i].Soc) + " % замість " + Fmt(target) + " %: не встигнути зарядити"})
	}
	return out
}
