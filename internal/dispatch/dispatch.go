// Package dispatch is the planning core of the manual-control desk
// (ems-spec docs/specs/ems_manual_control_mvp.md): an hourly linear
// program over the known horizon with lexicographic priorities —
// physics and the import limit first, then the operator's manual goals
// in chronological order, then the economics of AUTO. It is a port of
// optimizeDispatch / simulate from the approved desk mockup
// (ems-dispatch-desk-browser-v2.html, ems-spec fffb893); the same code
// prices the desk preview and the rolling plan published to the edge.
package dispatch

import (
	"errors"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nesh/sestelemetry/internal/economics"
)

// CommandType is one of the eight operator intents (demo guide §4).
type CommandType string

const (
	CmdCover  CommandType = "cover"  // покривати споживання: Value = max discharge, kW
	CmdSolar  CommandType = "solar"  // заряд надлишками СЕС: Value = max charge, kW
	CmdTarget CommandType = "target" // зарядити до SOC: Value = SOC %, at the end of the block
	CmdCap    CommandType = "cap"    // AUTO з лімітом імпорту: Value = max net PCC import, kW
	CmdExport CommandType = "export" // експорт через PCC: Value = net PCC export, kW
	CmdFixed  CommandType = "fixed"  // потужність УЗЕ: Value kW, Direction charge|discharge
	CmdHold   CommandType = "hold"   // пауза 0 кВт
	CmdAuto   CommandType = "auto"   // повернути в AUTO (never stored on an hour)
)

// Command is the manual intent on one hour. ID names the block it came
// from: consecutive hours of one "target" block share an ID, and only
// the block's last hour carries the SOC goal.
type Command struct {
	Type      CommandType `json:"type"`
	Value     float64     `json:"value"`
	Direction string      `json:"direction,omitempty"`
	ID        string      `json:"id,omitempty"`
	// Pace is when a «target» block charges (ems_manual_control_mvp.md
	// §2.4): spread — the goal at the block's end (""); asap — at once,
	// at the most power allowed, then 0.
	Pace string `json:"charge_pace,omitempty"`
}

// Charge paces of a «target» block.
const (
	PaceSpread = "spread"
	PaceASAP   = "asap"
)

// Constraints are the horizon-wide limits of a draft («Обмеження на
// весь горизонт»). ExportCapKw nil = no agreed export limit: export is
// impossible until one is set (active_consumer_export_power_cap.md).
type Constraints struct {
	ReservePct  float64  `json:"reserve_pct"`
	GridCharge  bool     `json:"grid_charge"`
	EssSale     bool     `json:"ess_sale"`
	BlockExport bool     `json:"block_export"`
	ImportCapKw float64  `json:"import_cap_kw"`
	ExportCapKw *float64 `json:"export_cap_kw"`
	// StandingReservePct and PreOutageTargetPct are AUTO's outage rules
	// (ems_planner_offgrid.md §2.10) where «Без мережі» is on: the charge
	// kept between outages for one off the schedule (the SOC minimum = off)
	// and the charge each outage on the schedule starts with
	// (ems_plan_block_client.md §12 п.9). nil without «Без мережі».
	StandingReservePct *float64 `json:"standing_reserve_pct,omitempty"`
	PreOutageTargetPct *float64 `json:"pre_outage_target_pct,omitempty"`
}

// EffectiveExportCap is the PCC export ceiling in force.
func (c Constraints) EffectiveExportCap() float64 {
	if c.BlockExport || c.ExportCapKw == nil {
		return 0
	}
	return *c.ExportCapKw
}

// Site is the physical envelope: passport / «Обмеження» ladder.
type Site struct {
	CapacityKwh float64
	ChargeKw    float64
	DischargeKw float64
	ImportKw    float64 // hard PCC import limit
	SocMinPct   float64 // hard SOC window
	SocMaxPct   float64
	Tariffs     economics.Tariffs
}

// Eta is the one-way efficiency: √(round trip), 0.9 when unset.
func (s Site) Eta() float64 {
	rt := s.Tariffs.RoundtripEfficiency
	if rt <= 0 || rt > 1 {
		rt = 0.9
	}
	return math.Sqrt(rt)
}

// Prices returns the all-in buy and net sell price for an RDN price.
func (s Site) Prices(rdn float64) (buy, sell float64) {
	return economics.ImportExportPrices(s.Tariffs, rdn)
}

// Model is one version of the operator's plan over the future hours
// (index 0 = the current hour). Loads nil = unknown; Commands nil = AUTO.
type Model struct {
	Loads    []*float64  `json:"loads"`
	Commands []*Command  `json:"commands"`
	Cfg      Constraints `json:"cfg"`
	// Deep are the outages the island may go down to the deep floor in
	// (ems_offgrid_island_generator.md §5.2): set on the outage, applied
	// with the plan.
	Deep []DeepWindow `json:"deep_discharge,omitempty"`
}

// DeepWindow is one outage allowed down to the deep floor.
type DeepWindow struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// Inputs are the non-editable inputs of a run.
type Inputs struct {
	Site     Site
	StartKwh float64 // energy in the battery now
	// FirstHourShare is the part of hour 0 still to come, (0, 1]; 0 = all
	// of it (ems_planner_offgrid.md §2.6): the plan has that long to act
	// in the current hour, from StartKwh, the charge now.
	FirstHourShare float64
	PV             []float64  // PV forecast per future hour, kW
	Rdn            []*float64 // RDN price per future hour, UAH/kWh; nil = not published
	// OutageHours is the share f of hour i inside a scheduled outage
	// (ems_planner_offgrid.md §2, §2.1). An hour with any share takes no
	// command. Without the grid the battery covers the load less the sun
	// up to IslandMaxKw, a PV surplus charges it, the rest is curtailed;
	// what stays uncovered is Unserved. With IslandRules the whole hour
	// has no grid; without them the grid is there for 1 − f of it.
	OutageHours map[int]float64
	// IslandMaxKw caps the discharge without the grid; 0 = the rating.
	IslandMaxKw float64
	// IslandRules is the site's «Обмеження» → «Без мережі» switch (§2.1):
	// the load uncovered without the grid is minimised after the
	// operator's commands and before money, so the plan comes to each
	// outage charged and a command that spends that charge goes with a
	// warning (§2.7 п. 5); the charge in an outage hour stays above
	// IslandFloorPct, and the load there is planned LoadMarginPct higher
	// (L_розр). Without them Unserved is shown and priced just above
	// keeping the energy: the plan stays the prices'.
	IslandRules    bool
	IslandFloorPct float64
	LoadMarginPct  float64
	// IslandPV is the sun an hour without the grid is planned with,
	// PV_обер (§2.7): no more than the sun gave in that hour of the day
	// lately. An hour absent takes PV.
	IslandPV map[int]float64
	// IslandFloorAt is a lower floor for the island hours of an outage
	// allowed to go deeper (ems_offgrid_advice.md §10.5 п. 6), by hour.
	IslandFloorAt map[int]float64
	// LoadFill is the load of an hour the plan has none for: the 7-day
	// average up to the end of the horizon's last outage (§4), shown as
	// an estimate.
	LoadFill map[int]float64
	// AutoOutages are the charge rules of «Auto з відключеннями» (§2.10);
	// nil = plain AUTO.
	AutoOutages *AutoOutages
}

// unservedMargin puts uncovered outage load just above keeping the energy.
const unservedMargin = 0.01

const outageEps = 1e-6

// OffGridHour reports hour i as touched by a scheduled outage: no
// command acts in it (ems_planner_offgrid.md §3.2).
func OffGridHour(in Inputs, i int) bool { return in.OutageHours[i] > outageEps }

// gridShare is the part of hour i the grid is there for (§2.1).
func gridShare(in Inputs, i int) float64 {
	f := math.Min(1, in.OutageHours[i])
	switch {
	case f <= outageEps:
		return 1
	case in.IslandRules || f >= 1-outageEps:
		return 0
	}
	return 1 - f
}

// hourShare is how much of hour i the plan acts in: the rest of the
// current hour, every later hour whole (§2.6).
func hourShare(in Inputs, i int) float64 {
	if i == 0 && in.FirstHourShare > 0 && in.FirstHourShare < 1 {
		return in.FirstHourShare
	}
	return 1
}

// loadAt is hour i's load: the plan's, else the estimate.
func loadAt(in Inputs, m Model, i int) (load float64, estimated, ok bool) {
	valid := func(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 }
	if i < len(m.Loads) && m.Loads[i] != nil {
		return *m.Loads[i], false, valid(*m.Loads[i])
	}
	if v, has := in.LoadFill[i]; has && valid(v) {
		return v, true, true
	}
	return 0, false, false
}

// islandLoad is the load an hour without the grid is planned for.
func islandLoad(in Inputs, load float64) float64 {
	if in.IslandRules {
		return load * (1 + in.LoadMarginPct/100)
	}
	return load
}

// HourPlan is the LP decision for one hour.
type HourPlan struct {
	Charge    float64 `json:"charge_kw"`
	Discharge float64 `json:"discharge_kw"`
	Curtailed float64 `json:"curtailed_kw"`
	// Unserved is the load an hour of an outage leaves uncovered.
	Unserved float64 `json:"unserved_kw,omitempty"`
}

// KnownHours is the contiguous run of hours from now with a known load
// and, where the grid is there, a published RDN price: the economics
// cannot look past a gap. An hour without the grid needs no price.
func KnownHours(in Inputs, m Model) int {
	for i := range m.Loads {
		if _, _, ok := loadAt(in, m, i); !ok {
			return i
		}
		if gridShare(in, i) > 0 && (i >= len(in.Rdn) || in.Rdn[i] == nil) {
			return i
		}
	}
	return len(m.Loads)
}

func pvAt(in Inputs, i int) float64 {
	if i < len(in.PV) {
		return in.PV[i]
	}
	return 0
}

// islandPVAt is the sun of hour i's part without the grid (§2.7 п. 3).
func islandPVAt(in Inputs, i int) float64 {
	if v, ok := in.IslandPV[i]; ok {
		return v
	}
	return pvAt(in, i)
}

// lpBuilder accumulates A·x ≤ b rows over a growing variable set.
type lpBuilder struct {
	cost []float64
	rows []map[int]float64
	rhs  []float64
}

func (b *lpBuilder) variable(weight float64) int {
	b.cost = append(b.cost, weight)
	return len(b.cost) - 1
}

func (b *lpBuilder) limit(terms map[int]float64, rhs float64) {
	b.rows = append(b.rows, terms)
	b.rhs = append(b.rhs, rhs)
}

func (b *lpBuilder) upper(v int, max float64) {
	b.limit(map[int]float64{v: 1}, math.Max(0, max))
}

func (b *lpBuilder) equal(terms map[int]float64, rhs float64) {
	b.limit(terms, rhs)
	b.limit(negate(terms), -rhs)
}

func (b *lpBuilder) solve(objective []float64) ([]float64, error) {
	n := len(b.cost)
	A := make([][]float64, len(b.rows))
	for i, terms := range b.rows {
		row := make([]float64, n)
		for v, k := range terms {
			row[v] = k
		}
		A[i] = row
	}
	obj := make([]float64, n)
	copy(obj, objective)
	x, err := solveLP(A, b.rhs, obj)
	if err != nil {
		return nil, err
	}
	if x == nil {
		return nil, ErrInfeasible
	}
	return x, nil
}

// preserveMinimum minimises Σ variables and pins that minimum, so later
// stages cannot trade it away (the mockup's lexicographic step).
func (b *lpBuilder) preserveMinimum(variables []int) error {
	objective := make([]float64, len(b.cost))
	for _, v := range variables {
		objective[v] = -1
	}
	x, err := b.solve(objective)
	if err != nil {
		return err
	}
	minimum := 0.0
	terms := make(map[int]float64, len(variables))
	for _, v := range variables {
		minimum += math.Max(0, x[v])
		terms[v] = 1
	}
	b.limit(terms, minimum+1e-7)
	return nil
}

func negate(terms map[int]float64) map[int]float64 {
	out := make(map[int]float64, len(terms))
	for v, k := range terms {
		out[v] = -k
	}
	return out
}

func copyTerms(terms map[int]float64) map[int]float64 {
	out := make(map[int]float64, len(terms)+1)
	for v, k := range terms {
		out[v] = k
	}
	return out
}

// ErrInfeasible means the LP has no solution at all (never expected:
// every hard limit has a slack); callers surface it as a plan error.
var ErrInfeasible = errors.New("dispatch: plan is infeasible")

// An hour has the grid's share and the share without it (§2.1), each
// with its own battery flows; a whole hour of either has the other's
// bounded to nothing.
type hourVars struct {
	charge, discharge, buy, sell, curtail   int
	iCharge, iDischarge, iCurtail, unserved int // -1: the grid is there all hour
}

// islandBlock is a run of hours without the grid where the load exceeds
// the sun. There the battery holds the bus and carries the load whatever
// the plan says (ems_planner_offgrid.md §2.1): it discharges as much as
// the island's power and its floor allow, and only what is left is the
// other hours'.
type islandBlock struct {
	hours []int
	need  []float64 // the discharge that covers each hour, kW
	low   float64   // the charge floor at the block's end, kWh
}

// The LP cannot say «as much as there is» (it is not convex): a block is
// solved as one of two branches.
type blockFix int

const (
	blockCovered blockFix = iota + 1 // every hour of the block covered
	blockDrained                     // the block ends at the floor
)

// lpScore is a solution's stages in order, to compare branches.
type lpScore struct {
	overflow, unserved, shortfall float64
	gaps                          []float64
	auto                          []float64 // §2.10's stages
	money                         float64
}

func (a lpScore) better(b lpScore) bool {
	cmp := func(x, y float64) int {
		switch {
		case x < y-1e-4:
			return -1
		case x > y+1e-4:
			return 1
		}
		return 0
	}
	if c := cmp(a.overflow, b.overflow); c != 0 {
		return c < 0
	}
	for k := range a.gaps {
		if k < len(b.gaps) {
			if c := cmp(a.gaps[k], b.gaps[k]); c != 0 {
				return c < 0
			}
		}
	}
	for _, c := range []int{cmp(a.unserved, b.unserved), cmp(a.shortfall, b.shortfall)} {
		if c != 0 {
			return c < 0
		}
	}
	for k := range a.auto {
		if k < len(b.auto) {
			if c := cmp(a.auto[k], b.auto[k]); c != 0 {
				return c < 0
			}
		}
	}
	return a.money > b.money+1e-3
}

type lpSolution struct {
	x       []float64
	hours   []hourVars
	stateAt []map[int]float64 // the change of charge to the end of each hour
	score   lpScore
}

// energyAt is the charge at the end of hour i; i < 0 is the start.
func (s lpSolution) energyAt(in Inputs, i int) float64 {
	e := in.StartKwh
	if i < 0 {
		return e
	}
	for v, k := range s.stateAt[i] {
		e += k * s.x[v]
	}
	return e
}

// shortOf is the block's load the battery leaves uncovered though the
// island's power would carry it, kW over its hours.
func (s lpSolution) shortOf(bl islandBlock) float64 {
	short := 0.0
	for k, h := range bl.hours {
		short += math.Max(0, bl.need[k]-s.x[s.hours[h].iDischarge])
	}
	return short
}

// violated: load left uncovered while charge is left — physics says the
// battery would have carried it.
func (s lpSolution) violated(in Inputs, bl islandBlock) bool {
	return s.shortOf(bl) > 1e-3 && s.energyAt(in, bl.hours[len(bl.hours)-1]) > bl.low+1e-3
}

func firstViolated(in Inputs, s lpSolution, blocks []islandBlock) int {
	for k, bl := range blocks {
		if s.violated(in, bl) {
			return k
		}
	}
	return -1
}

// lpLimits are the charge window and the island's power for a run.
func lpLimits(in Inputs, m Model) (floor, ceiling, islandKw float64) {
	site := in.Site
	floor = site.CapacityKwh * math.Max(site.SocMinPct, m.Cfg.ReservePct) / 100
	ceiling = site.CapacityKwh * site.SocMaxPct / 100
	// A live SOC can sit outside the window (below a freshly raised
	// reserve): keep the LP feasible by never asking it to jump inside —
	// the battery just may not discharge below where it already is.
	floor = math.Min(floor, in.StartKwh)
	ceiling = math.Max(ceiling, in.StartKwh)
	islandKw = site.DischargeKw
	if in.IslandMaxKw > 0 {
		islandKw = math.Min(islandKw, in.IslandMaxKw)
	}
	return floor, ceiling, islandKw
}

// islandFloorPct is hour i's lowest charge without the grid: the site's
// island floor, or the deep one of an outage allowed to go down to it.
func islandFloorPct(in Inputs, i int) float64 {
	pct := in.IslandFloorPct
	if v, ok := in.IslandFloorAt[i]; ok {
		pct = v
	}
	return math.Max(in.Site.SocMinPct, pct)
}

func islandFloorKwh(in Inputs, i int) float64 {
	return math.Min(in.Site.CapacityKwh*islandFloorPct(in, i)/100, in.StartKwh)
}

func islandBlocks(in Inputs, m Model, count int) []islandBlock {
	floor, _, islandKw := lpLimits(in, m)
	var out []islandBlock
	open := false
	for i := 0; i < count; i++ {
		g := gridShare(in, i)
		load, _, _ := loadAt(in, m, i)
		inet := islandLoad(in, load) - islandPVAt(in, i)
		if g >= 1 || inet <= 1e-6 {
			open = false
			continue
		}
		low := floor
		if in.IslandRules && g == 0 {
			low = islandFloorKwh(in, i)
		}
		if !open {
			out = append(out, islandBlock{})
			open = true
		}
		bl := &out[len(out)-1]
		bl.hours = append(bl.hours, i)
		bl.need = append(bl.need, (1-g)*hourShare(in, i)*math.Min(islandKw, inet))
		bl.low = low
	}
	return out
}

// Optimize solves the first `count` hours (see KnownHours). An hour
// without the grid is the battery's to carry: a solution that keeps
// energy through an island while load there goes uncovered is fixed
// block by block — covered when the charge at the block's start is
// enough for it all, else drained to the floor — then each fixed block
// is tried the other way, and the better plan by the stages stays.
func Optimize(in Inputs, m Model, count int) ([]HourPlan, error) {
	if count <= 0 {
		return nil, nil
	}
	blocks := islandBlocks(in, m, count)
	fixes := map[int]blockFix{}
	sol, err := optimizeFixed(in, m, count, blocks, fixes)
	if err != nil {
		return nil, err
	}
	eta := in.Site.Eta()
	for range blocks {
		k := firstViolated(in, sol, blocks)
		if k < 0 {
			break
		}
		bl := blocks[k]
		needKwh := 0.0
		for _, a := range bl.need {
			needKwh += a / eta
		}
		order := []blockFix{blockDrained, blockCovered}
		if sol.energyAt(in, bl.hours[0]-1) >= bl.low+needKwh-1e-6 {
			order = []blockFix{blockCovered, blockDrained}
		}
		fixed := false
		for _, f := range order {
			try := cloneFixes(fixes)
			try[k] = f
			if next, err := optimizeFixed(in, m, count, blocks, try); err == nil {
				sol, fixes, fixed = next, try, true
				break
			}
		}
		if !fixed {
			break
		}
	}
	for _, k := range sortedFixes(fixes) {
		alt := cloneFixes(fixes)
		alt[k] = blockCovered + blockDrained - fixes[k]
		cand, err := optimizeFixed(in, m, count, blocks, alt)
		if err == nil && firstViolated(in, cand, blocks) < 0 && cand.score.better(sol.score) {
			sol, fixes = cand, alt
		}
	}
	return sol.plan(blocks), nil
}

func cloneFixes(f map[int]blockFix) map[int]blockFix {
	out := make(map[int]blockFix, len(f)+1)
	for k, v := range f {
		out[k] = v
	}
	return out
}

func sortedFixes(f map[int]blockFix) []int {
	keys := make([]int, 0, len(f))
	for k := range f {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	return keys
}

// plan reads the hours off the solution. A block the battery cannot
// carry to its end drains from its first hour: the earlier hours are
// covered, the later ones go uncovered — the order physics keeps.
func (s lpSolution) plan(blocks []islandBlock) []HourPlan {
	x := append([]float64(nil), s.x...)
	for _, bl := range blocks {
		if s.shortOf(bl) <= 1e-3 {
			continue
		}
		left := 0.0
		for _, h := range bl.hours {
			left += x[s.hours[h].iDischarge]
		}
		for k, h := range bl.hours {
			hv := s.hours[h]
			d := math.Min(bl.need[k], left)
			x[hv.unserved] += x[hv.iDischarge] - d
			x[hv.iDischarge] = d
			left -= d
		}
	}
	clean := func(v float64) float64 {
		if math.Abs(v) < 1e-6 {
			return 0
		}
		return math.Max(0, v)
	}
	plan := make([]HourPlan, len(s.hours))
	for i, h := range s.hours {
		plan[i] = HourPlan{Charge: clean(x[h.charge]), Discharge: clean(x[h.discharge]), Curtailed: clean(x[h.curtail])}
		if h.unserved >= 0 {
			plan[i].Charge = clean(x[h.charge] + x[h.iCharge])
			plan[i].Discharge = clean(x[h.discharge] + x[h.iDischarge])
			plan[i].Curtailed = clean(x[h.curtail] + x[h.iCurtail])
			plan[i].Unserved = clean(x[h.unserved])
		}
	}
	return plan
}

// saleFloorPrice is ems_planner_offgrid.md §2.9 п. 6: the battery sells
// in no hour whose price is under the cheapest charge of the horizon
// with the round trip's losses — such a sale loses whatever the forecast.
func saleFloorPrice(in Inputs, count int, eta float64) float64 {
	floor := math.Inf(1)
	for i := 0; i < count; i++ {
		if gridShare(in, i) > 0 && in.Rdn[i] != nil {
			buy, _ := in.Site.Prices(*in.Rdn[i])
			floor = math.Min(floor, buy)
		}
	}
	if math.IsInf(floor, 1) || eta <= 0 {
		return 0
	}
	return floor / (eta * eta)
}

// optimizeFixed is one LP run with the given blocks fixed.
func optimizeFixed(in Inputs, m Model, count int, blocks []islandBlock, fixes map[int]blockFix) (lpSolution, error) {
	site, cfg := in.Site, m.Cfg
	eta := site.Eta()
	floor, ceiling, islandKw := lpLimits(in, m)
	exportCap := cfg.EffectiveExportCap()

	var (
		b           lpBuilder
		hours       []hourVars
		stateAt     []map[int]float64
		manualGoals [][]int
		overflows   []int
		unserved    []int
		shortfalls  []int
		curtails    []int // the sun cut with the grid there
	)
	aim := func(v int, target float64) {
		b.upper(v, target)
		gap := b.variable(0)
		b.limit(map[int]float64{v: -1, gap: -1}, -target)
		manualGoals = append(manualGoals, []int{gap})
	}
	saleFloor := saleFloorPrice(in, count, eta)
	state := map[int]float64{}
	afterIsland, islandFloor := false, floor
	for i := 0; i < count; i++ {
		g := gridShare(in, i)
		var buyPrice, sellPrice float64
		if g > 0 {
			buyPrice, sellPrice = site.Prices(*in.Rdn[i])
		}
		load, _, _ := loadAt(in, m, i)
		pv := pvAt(in, i)
		net := load - pv
		// The variables are the hour's energy: kW × the hours it has.
		d := hourShare(in, i)
		gd := g * d
		var cmd *Command
		if i < len(m.Commands) {
			cmd = m.Commands[i]
		}
		charge := b.variable(0)
		discharge := b.variable(-site.Tariffs.DegradationUahPerKwh)
		buy := b.variable(-buyPrice)
		sell := b.variable(sellPrice)
		curtail := b.variable(0)
		if gd > 0 && pv > 0 {
			curtails = append(curtails, curtail)
		}
		overflow := b.variable(0)
		overflows = append(overflows, overflow)
		hv := hourVars{charge, discharge, buy, sell, curtail, -1, -1, -1, -1}

		chargeRoom := math.Max(0, -net)
		if cfg.GridCharge {
			chargeRoom = math.Max(0, cfg.ImportCapKw-net)
		}
		b.upper(charge, gd*math.Min(site.ChargeKw, chargeRoom))
		saleRoom := 0.0
		if cfg.EssSale && (sellPrice >= saleFloor || (cmd != nil && cmd.Type != CmdAuto)) {
			saleRoom = exportCap
		}
		b.upper(discharge, gd*math.Min(site.DischargeKw, math.Max(0, net+saleRoom)))
		b.upper(sell, gd*exportCap)
		b.upper(curtail, gd*pv)
		b.limit(map[int]float64{buy: 1, overflow: -1}, gd*cfg.ImportCapKw)
		b.equal(map[int]float64{buy: 1, sell: -1, charge: -1, discharge: 1, curtail: -1}, gd*net)
		state[charge] = eta
		state[discharge] = -1 / eta

		if f := (1 - g) * d; f > 0 {
			ipv := islandPVAt(in, i)
			inet := islandLoad(in, load) - ipv
			hv.iCharge = b.variable(0)
			hv.iDischarge = b.variable(-site.Tariffs.DegradationUahPerKwh)
			hv.iCurtail = b.variable(0)
			hv.unserved = b.variable(0) // priced with the terminal value below
			b.upper(hv.iCharge, f*math.Min(site.ChargeKw, math.Max(0, -inet)))
			b.upper(hv.iDischarge, f*math.Min(islandKw, math.Max(0, inet)))
			b.upper(hv.iCurtail, f*ipv)
			b.equal(map[int]float64{hv.iDischarge: 1, hv.iCharge: -1, hv.iCurtail: -1, hv.unserved: 1}, f*inet)
			state[hv.iCharge] = eta
			state[hv.iDischarge] = -1 / eta
			unserved = append(unserved, hv.unserved)
		}
		hours = append(hours, hv)
		stateAt = append(stateAt, copyTerms(state))

		b.limit(copyTerms(state), ceiling-in.StartKwh)
		switch {
		case in.IslandRules && g == 0:
			islandFloor = islandFloorKwh(in, i)
			b.limit(negate(state), in.StartKwh-islandFloor)
			afterIsland = true
		case afterIsland && islandFloor < floor:
			// The site's reserve after an island under it: charged for
			// ahead or regained as soon as it can be, after the outage's
			// own load — never an infeasible plan.
			short := b.variable(0)
			low := negate(state)
			low[short] = -1
			b.limit(low, in.StartKwh-floor)
			shortfalls = append(shortfalls, short)
		default:
			b.limit(negate(state), in.StartKwh-floor)
		}

		if cmd == nil || OffGridHour(in, i) {
			continue
		}
		switch cmd.Type {
		case CmdHold:
			b.upper(charge, 0)
			b.upper(discharge, 0)
		case CmdFixed:
			if cmd.Direction == "charge" {
				b.upper(discharge, 0)
				aim(charge, d*cmd.Value)
			} else {
				b.upper(charge, 0)
				aim(discharge, d*cmd.Value)
			}
		case CmdCover:
			b.upper(charge, 0)
			aim(discharge, d*math.Min(math.Max(0, net), cmd.Value))
		case CmdSolar:
			b.upper(discharge, 0)
			aim(charge, d*math.Min(math.Max(0, -net), cmd.Value))
		case CmdCap:
			gap := b.variable(0)
			manualGoals = append(manualGoals, []int{gap})
			b.limit(map[int]float64{buy: 1, sell: -1, gap: -1}, d*cmd.Value)
		case CmdExport:
			// N caps the battery's sale, not the sun's (ems_planner_offgrid.md
			// §2.10, відповідь автора 03.12.2026): the sun over N still goes out.
			gap := b.variable(0)
			manualGoals = append(manualGoals, []int{gap})
			b.limit(map[int]float64{buy: 1, sell: -1, gap: -1}, -d*cmd.Value)
			b.upper(charge, d*math.Max(0, -net-cmd.Value))
			b.upper(discharge, d*math.Max(0, net+cmd.Value))
		case CmdTarget:
			b.upper(discharge, 0)
			// asap: the goal on every hour of the block, the earlier first
			// (the goals go in time order), so the charge comes at once.
			if isBlockEnd(m, i) || cmd.Pace == PaceASAP {
				gap := b.variable(0)
				excess := b.variable(0)
				manualGoals = append(manualGoals, []int{gap, excess})
				target := site.CapacityKwh * cmd.Value / 100
				low := negate(state)
				low[gap] = -1
				b.limit(low, in.StartKwh-target)
				high := copyTerms(state)
				high[excess] = -1
				b.limit(high, target-in.StartKwh)
			}
		}
	}

	for k, fix := range fixes {
		bl := blocks[k]
		switch fix {
		case blockCovered:
			for j, h := range bl.hours {
				b.limit(map[int]float64{hours[h].iDischarge: -1}, -bl.need[j])
			}
		case blockDrained:
			b.limit(copyTerms(stateAt[bl.hours[len(bl.hours)-1]]), bl.low-in.StartKwh+1e-6)
		}
	}
	auto := autoGoals(&b, in, m, count, blocks, stateAt, floor, ceiling)

	// Physical feasibility first; then attainable manual goals in time
	// order: a later command cannot trade away an earlier manual goal for
	// a higher RDN price; with the island rules the load without the grid
	// next — a command spends the outage's charge only as the operator
	// asked, with a warning (§2.7 п. 5) — then the reserve after an
	// island (§4).
	if err := b.preserveMinimum(overflows); err != nil {
		return lpSolution{}, err
	}
	for _, goal := range manualGoals {
		if err := b.preserveMinimum(goal); err != nil {
			return lpSolution{}, err
		}
	}
	if in.IslandRules && len(unserved) > 0 {
		if err := b.preserveMinimum(unserved); err != nil {
			return lpSolution{}, err
		}
	}
	if len(shortfalls) > 0 {
		if err := b.preserveMinimum(shortfalls); err != nil {
			return lpSolution{}, err
		}
	}
	// «Auto з відключеннями» (§2.10) before money: the minimum at once,
	// the target at each outage, the charge-up.
	for _, goal := range auto {
		if len(goal) > 0 {
			if err := b.preserveMinimum(goal); err != nil {
				return lpSolution{}, err
			}
		}
	}
	// ems_planner_offgrid.md §2.10: with the grid the sun is not cut for
	// a price — only as far as the export ceiling, the owner's ban on
	// export or the operator's command leave it nowhere to go.
	if len(curtails) > 0 {
		if err := b.preserveMinimum(curtails); err != nil {
			return lpSolution{}, err
		}
	}
	// Terminal value (SHADOW_SOC): energy left above the floor is worth
	// the cheapest all-in import of the horizon.
	shadowPrice := math.Inf(1)
	for i := 0; i < count; i++ {
		if gridShare(in, i) > 0 {
			buyPrice, _ := site.Prices(*in.Rdn[i])
			shadowPrice = math.Min(shadowPrice, buyPrice)
		}
	}
	if math.IsInf(shadowPrice, 1) {
		shadowPrice = 0
	}
	for _, h := range hours {
		b.cost[h.charge] += eta * shadowPrice
		b.cost[h.discharge] -= shadowPrice / eta
		if h.unserved >= 0 {
			b.cost[h.iCharge] += eta * shadowPrice
			b.cost[h.iDischarge] -= shadowPrice / eta
			b.cost[h.unserved] = -(site.Tariffs.DegradationUahPerKwh + shadowPrice/eta + unservedMargin)
		}
	}
	x, err := b.solve(b.cost)
	if err != nil {
		return lpSolution{}, err
	}
	sum := func(vars []int) float64 {
		s := 0.0
		for _, v := range vars {
			s += x[v]
		}
		return s
	}
	sc := lpScore{overflow: sum(overflows), shortfall: sum(shortfalls)}
	if in.IslandRules {
		sc.unserved = sum(unserved)
	}
	for _, goal := range manualGoals {
		sc.gaps = append(sc.gaps, sum(goal))
	}
	for _, goal := range auto {
		sc.auto = append(sc.auto, sum(goal))
	}
	for j, c := range b.cost {
		sc.money += c * x[j]
	}
	return lpSolution{x: x, hours: hours, stateAt: stateAt, score: sc}, nil
}

// isBlockStart reports whether hour i is the first hour of its command
// block (the hour before carries another block or no command).
func isBlockStart(m Model, i int) bool {
	if i == 0 {
		return true
	}
	prev, cur := m.Commands[i-1], m.Commands[i]
	return prev == nil || cur == nil || prev.ID != cur.ID || prev.Type != cur.Type
}

// isBlockEnd reports whether hour i is the last hour of its command
// block (the next hour carries another block or no command).
func isBlockEnd(m Model, i int) bool {
	cmd := m.Commands[i]
	if i+1 >= len(m.Commands) {
		return true
	}
	next := m.Commands[i+1]
	return next == nil || next.Type != cmd.Type || next.ID != cmd.ID
}

// HourResult is one simulated future hour. Pointer fields are nil past
// the known horizon (no forecast — never read as zero).
type HourResult struct {
	P         *float64 `json:"p_kw"`      // + discharge / − charge
	Wanted    *float64 `json:"wanted_kw"` // what the manual command asked for
	Soc       *float64 `json:"soc_pct"`   // at the end of the hour
	Before    *float64 `json:"soc_before_pct"`
	Import    *float64 `json:"import_kw"`
	Export    *float64 `json:"export_kw"`
	Curtailed *float64 `json:"curtailed_kw"`
	Charge    float64  `json:"charge_kw"`
	Discharge float64  `json:"discharge_kw"`
	// Hours: the current hour's part the plan acts in when less than all
	// of it (§2.6); its energy is the powers × this.
	Hours float64 `json:"hours,omitempty"`
	// TargetAt: an «asap» charge reaches its goal in this hour, at so
	// many hours from the plan's start (§2.4 of the manual control).
	TargetAt *float64 `json:"target_at,omitempty"`
	// Load is the hour's load the plan used; LoadEstimated: the plan had
	// none and the 7-day average stood in (ems_planner_offgrid.md §4).
	Load          *float64 `json:"load_kw"`
	LoadEstimated bool     `json:"load_estimated,omitempty"`
	// OffGrid: an hour touched by a scheduled outage; Unserved is the
	// load the battery and the sun do not cover in it.
	OffGrid  bool     `json:"offgrid,omitempty"`
	Unserved *float64 `json:"unserved_kw,omitempty"`
	// MarginKw is the island load's margin on plan errors in the hour
	// (ems_planner_offgrid.md §2.3 п. 4): discharge for it is no export.
	MarginKw *float64 `json:"margin_kw,omitempty"`
	// PVPlan is the sun the hour's balance stands on where it is not the
	// forecast: PV_обер without the grid (§2.7), by the outage's share of
	// a partial hour; nil where the forecast stood. Split the battery's
	// power with it: the rest of the forecast is no export.
	PVPlan  *float64 `json:"pv_plan_kw,omitempty"`
	Reasons []string `json:"reasons"`
	Unknown bool     `json:"unknown"`
}

// LoadEstimateNote is an hour's reason when its load is the 7-day average
// the plan had to take (ems_planner_offgrid.md §4).
const LoadEstimateNote = "споживання — оцінка, середнє за 7 днів"

// IssueLoadEstimate is the warning of the hours with LoadEstimateNote.
const IssueLoadEstimate = "load_estimate"

// Issue is a manual goal or limit the plan cannot meet in one hour.
// Outage: the warning covers a whole outage, its text says when.
type Issue struct {
	Hour     int      `json:"hour"`
	Text     string   `json:"text"`
	Wanted   *float64 `json:"wanted_kw"`
	P        float64  `json:"p_kw"`
	Source   string   `json:"source"` // manual | network
	Blocking bool     `json:"blocking"`
	Outage   bool     `json:"outage,omitempty"`
	// Kind names a warning the desk acts on: IssueLoadEstimate offers
	// «Ввести споживання».
	Kind string `json:"kind,omitempty"`
	// Until and LimitPct: a fixed command stops at the charge limit
	// (ems_planner_offgrid.md §2.4) — at Until, hours from the plan's
	// start, the charge at LimitPct.
	Until    *float64 `json:"until_hour,omitempty"`
	LimitPct *float64 `json:"limit_pct,omitempty"`
}

// fixedAtLimit is §2.4 for one hour of a fixed command short only of the
// charge limit: it ran part of the hour — a warning with when it stops;
// it cannot start (the first hour, at the limit already) — a blocker;
// a later hour at the limit — nothing more than the hour's note.
func fixedAtLimit(res *Result, m Model, i int, d, p, wanted float64, atFloor bool, floorPct, maxPct float64) {
	pct, what := maxPct, Fmt(maxPct)+" %"
	if atFloor {
		pct, what = floorPct, "резерву "+Fmt(floorPct)+" %"
	}
	w := wanted
	switch {
	case math.Abs(p) > .05:
		until := float64(i) + 1 - d + math.Abs(p)*d/math.Abs(wanted)
		res.Issues = append(res.Issues, Issue{Hour: i, Wanted: &w, P: p, Source: "manual", Until: &until, LimitPct: f64(pct),
			Text: Fmt(math.Abs(wanted)) + " кВт, далі 0 кВт: заряд дійде до " + what})
	case isBlockStart(m, i):
		state := "максимумі " + Fmt(maxPct) + " %"
		if atFloor {
			state = "резерві " + Fmt(floorPct) + " %"
		}
		res.Issues = append(res.Issues, Issue{Hour: i, Wanted: &w, P: p, Source: "manual", Blocking: true,
			Text: "команда не може початись: заряд уже на " + state})
	}
}

// Shortfall is the load one outage is left without (ems_planner_offgrid.md
// §2.3). The battery gives the load all it can from the first hour, so
// the charge runs short at the end; the island's power limit leaves load
// uncovered in the hours over it.
type Shortfall struct {
	From int `json:"from_hour"` // the outage's hours [From, To)
	To   int `json:"to_hour"`
	// First is the first hour with load uncovered.
	First       int     `json:"first_hour"`
	UnservedKwh float64 `json:"unserved_kwh"`
	// RunsOut is when the charge reaches its floor, in hours from the
	// plan's start; nil when the charge lasts.
	RunsOut *float64 `json:"runs_out_hour,omitempty"`
	// AvgLoadKw is the mean load, without the margin, the charge covers
	// the whole outage at; set with RunsOut.
	AvgLoadKw *float64 `json:"avg_load_kw,omitempty"`
	// OverPower are the hours whose load is over the island's power.
	OverPower []int `json:"over_power_hours,omitempty"`
	// ByCommandsKwh is the part of UnservedKwh the operator's commands
	// ahead of the outage make (§2.7 п. 5); CommandHour is the last of
	// them, where the warning goes.
	ByCommandsKwh float64 `json:"by_commands_kwh,omitempty"`
	CommandHour   *int    `json:"command_hour,omitempty"`
}

// Result is a full run: the LP plan replayed hour by hour.
type Result struct {
	Hours      []HourResult `json:"hours"`
	Issues     []Issue      `json:"issues"`
	Shortfalls []Shortfall  `json:"shortfalls,omitempty"`
	KnownHours int          `json:"known_hours"`
	EndSoc     *float64     `json:"end_soc_pct"`
	MinSoc     *float64     `json:"min_soc_pct"`
	PeakImport *float64     `json:"peak_import_kw"`
}

func f64(v float64) *float64 { return &v }

// hoursOf is HourResult.Hours: set only for a part of an hour.
func hoursOf(d float64) float64 {
	if d < 1 {
		return d
	}
	return 0
}

// Simulate runs the LP over the known horizon and replays it (the
// mockup's simulate): SOC, PCC exchange, and the reasons any manual
// command or limit falls short. len(Hours) = len(m.Loads).
func Simulate(in Inputs, m Model) (Result, error) {
	site, cfg := in.Site, m.Cfg
	future := len(m.Loads)
	count := KnownHours(in, m)
	plan, err := Optimize(in, m, count)
	if err != nil {
		return Result{}, err
	}
	eta := site.Eta()
	capKwh := site.CapacityKwh
	energy := in.StartKwh
	exportLimit := cfg.EffectiveExportCap()
	floor := capKwh * math.Max(site.SocMinPct, cfg.ReservePct) / 100

	res := Result{KnownHours: count, Hours: make([]HourResult, 0, future), Issues: []Issue{}}
	for i := 0; i < future; i++ {
		if i >= count {
			h := HourResult{Unknown: true, Reasons: []string{}}
			if i == count {
				h.Before = f64(energy / capKwh * 100)
			}
			res.Hours = append(res.Hours, h)
			continue
		}
		var cmd *Command
		if i < len(m.Commands) {
			cmd = m.Commands[i]
		}
		offGrid := OffGridHour(in, i)
		s := CmdAuto
		if cmd != nil && !offGrid {
			s = cmd.Type
		}
		before := energy
		load, estimated, _ := loadAt(in, m, i)
		pv := pvAt(in, i)
		net := load - pv
		var reasons []string
		// soft: the reasons that warn and block nothing — the command
		// starts and runs as far as the charge or the energy allows
		// (ems_planner_offgrid.md §2.8 п. 4).
		soft := map[string]bool{}
		warn := func(r string) {
			reasons = append(reasons, r)
			soft[r] = true
		}
		if estimated {
			reasons = append(reasons, LoadEstimateNote)
		}
		// The plan's energy over the hours it has, as power (§2.6).
		d := hourShare(in, i)
		p := (plan[i].Discharge - plan[i].Charge) / d
		wanted := p
		switch s {
		case CmdCover:
			wanted = math.Min(math.Max(0, net), cmd.Value)
		case CmdSolar:
			wanted = -math.Min(math.Max(0, -net), cmd.Value)
		case CmdFixed:
			if cmd.Direction == "charge" {
				wanted = -cmd.Value
			} else {
				wanted = cmd.Value
			}
		case CmdExport:
			wanted = net + cmd.Value
		}
		energy += plan[i].Charge*eta - plan[i].Discharge/eta
		curtailed := plan[i].Curtailed / d
		unservedKw := plan[i].Unserved / d
		g := gridShare(in, i)
		ipv := islandPVAt(in, i)
		inet := islandLoad(in, load) - ipv
		grid := g*net + (1-g)*inet - p + curtailed - unservedKw
		importPower := math.Max(0, grid)
		exportPower := math.Max(0, -grid)
		var unserved, margin, planPV *float64
		var islandNote string
		if offGrid {
			if g == 0 {
				importPower, exportPower = 0, 0
			}
			unserved = f64(unservedKw)
			if in.IslandRules {
				margin = f64((islandLoad(in, load) - load) * (1 - g))
			}
			if _, ok := in.IslandPV[i]; ok {
				planPV = f64(g*pv + (1-g)*ipv)
				if ipv < pv-.05 {
					reasons = append(reasons, "сонце без мережі — "+Fmt(ipv)+" кВт за фактом, прогноз "+Fmt(pv)+" кВт")
				}
			}
			if u := unservedKw; u > .05 {
				// §2.2: a warning, not a blocker; its cause only what is true.
				// The desk's warning is the outage's (§2.3, Shortfalls); the
				// hour keeps its own note.
				var why []string
				if in.IslandMaxKw > 0 && inet > in.IslandMaxKw+.05 {
					why = append(why, "межа потужності острова "+Fmt(in.IslandMaxKw)+" кВт")
				}
				lowPct := math.Max(site.SocMinPct, cfg.ReservePct)
				if in.IslandRules && g == 0 {
					lowPct = islandFloorPct(in, i)
				}
				if energy <= math.Min(capKwh*lowPct/100, in.StartKwh)+.5 {
					why = append(why, "заряд на нижній межі "+Fmt(lowPct)+" %")
				}
				islandNote = "в острові не покрито " + Fmt(u) + " кВт"
				if len(why) > 0 {
					islandNote += " (" + strings.Join(why, "; ") + ")"
				}
			}
		}
		incomplete := (s == CmdCover || s == CmdSolar || s == CmdFixed) && math.Abs(p-wanted) > .05
		exportMiss := s == CmdExport && exportPower < cmd.Value-.05
		var limitNote string
		if incomplete || exportMiss {
			atFloor := wanted > 0 && energy <= floor+.05
			atMax := wanted < 0 && energy >= capKwh*site.SocMaxPct/100-.05
			var other []string
			if wanted > site.DischargeKw+.05 || -wanted > site.ChargeKw+.05 {
				other = append(other, "ліміт потужності УЗЕ")
			}
			if wanted > 0 && !cfg.EssSale && wanted > math.Max(0, net)+.05 {
				other = append(other, "продаж енергії УЗЕ вимкнено")
			}
			if wanted < 0 && !cfg.GridCharge && -wanted > math.Max(0, -net)+.05 {
				other = append(other, "бракує надлишку СЕС; заряд із мережі вимкнено")
			}
			if s == CmdFixed && wanted < 0 && cfg.GridCharge && -wanted+net > cfg.ImportCapKw+.05 {
				other = append(other, "ліміт імпорту "+Fmt(cfg.ImportCapKw)+" кВт")
			}
			if cfg.BlockExport && wanted > math.Max(0, net)+.05 {
				other = append(other, "повна заборона експорту: СЕС та УЗЕ")
			}
			if s == CmdExport && cmd.Value > exportLimit+.05 && !cfg.BlockExport {
				other = append(other, "ціль експорту перевищує ліміт PCC")
			}
			if s == CmdFixed && len(other) == 0 && (atFloor || atMax) {
				// §2.4: the battery stops at the charge limit itself, as the
				// IoT2050 does: a warning with the stop, unless it cannot start.
				fixedAtLimit(&res, m, i, d, p, wanted, atFloor, math.Max(site.SocMinPct, cfg.ReservePct), site.SocMaxPct)
				// The hour keeps its note, in the mockup's words; it blocks
				// nothing by itself.
				limitNote = "максимум SOC " + Fmt(site.SocMaxPct) + "%"
				if atFloor {
					limitNote = "резерв SOC " + Fmt(cfg.ReservePct) + "%"
				}
				reasons = append(reasons, limitNote)
			} else {
				if atFloor {
					warn("резерв SOC " + Fmt(cfg.ReservePct) + "%")
				}
				if atMax {
					warn("максимум SOC " + Fmt(site.SocMaxPct) + "%")
				}
				reasons = append(reasons, other...)
				if !atFloor && !atMax && len(other) == 0 {
					warn("недостатньо доступної енергії або потужності для всіх ручних команд")
				}
			}
		}
		if s == CmdTarget && isBlockEnd(m, i) && energy < capKwh*cmd.Value/100-.05 {
			warn("ціль SOC " + Fmt(cmd.Value) + "% недосяжна")
		}
		if importPower > cfg.ImportCapKw+.05 {
			reasons = append(reasons, "імпорт "+Fmt(importPower)+" кВт перевищує ліміт "+Fmt(cfg.ImportCapKw)+" кВт")
		}
		if s == CmdCap && importPower > cmd.Value+.05 {
			if energy <= floor+.05 {
				warn("резерв SOC " + Fmt(cfg.ReservePct) + "%")
			}
			if net-cmd.Value > site.DischargeKw+.05 {
				reasons = append(reasons, "ліміт потужності УЗЕ")
			}
			warn("імпорт PCC " + Fmt(importPower) + " кВт перевищує задані " + Fmt(cmd.Value) + " кВт")
		}
		if exportMiss {
			warn("експорт PCC " + Fmt(exportPower) + " із запитаних " + Fmt(cmd.Value) + " кВт")
		}
		reasons = uniqueStrings(reasons)
		// The hour's issue: what it cannot do. The load estimate is the
		// desk's one line for all its hours (§2.8 п. 1), the charge limit
		// note the fixed command's own (§2.4); they are no issue here.
		// It blocks only with a reason that is a limit, and never without
		// the grid: there the plan still goes out, the reason stays.
		var shown []string
		hard := false
		for _, r := range reasons {
			if r == LoadEstimateNote || r == limitNote {
				continue
			}
			shown = append(shown, r)
			hard = hard || !soft[r]
		}
		if len(shown) > 0 {
			source := "manual"
			if s == CmdAuto {
				source = "network"
			}
			w := wanted
			res.Issues = append(res.Issues, Issue{Hour: i, Text: strings.Join(shown, "; "), Wanted: &w, P: p, Source: source, Blocking: hard && !offGrid})
		}
		if islandNote != "" {
			reasons = append(reasons, islandNote)
		}

		w := wanted
		var targetAt *float64
		if s == CmdTarget && cmd.Pace == PaceASAP {
			// asap charges at the most it may from the hour's start: the
			// goal comes when that power has put the rest in.
			goal := capKwh * cmd.Value / 100
			room := math.Max(0, -net)
			if cfg.GridCharge {
				room = math.Max(0, cfg.ImportCapKw-net)
			}
			if most := math.Min(site.ChargeKw, room) * eta; before < goal-.05 && energy >= goal-.05 && most > 0 {
				targetAt = f64(float64(i) + 1 - d + math.Min(d, (goal-before)/most))
			}
		}
		res.Hours = append(res.Hours, HourResult{
			TargetAt: targetAt,
			P:        f64(p), Wanted: &w,
			Soc: f64(energy / capKwh * 100), Before: f64(before / capKwh * 100),
			Import: f64(importPower), Export: f64(exportPower), Curtailed: f64(curtailed),
			Charge: plan[i].Charge / d, Discharge: plan[i].Discharge / d, Hours: hoursOf(d),
			Load: f64(load), LoadEstimated: estimated,
			OffGrid: offGrid, Unserved: unserved, MarginKw: margin, PVPlan: planPV,
			Reasons: nonNil(reasons),
		})
	}
	res.Shortfalls = shortfalls(in, res.Hours[:count])
	if in.IslandRules {
		commandsShort(in, m, count, res.Shortfalls)
	}
	res.Issues = append(res.Issues, autoTargetIssues(in, res.Hours, count)...)
	if count == future {
		res.EndSoc = f64(energy / capKwh * 100)
	}
	if count > 0 {
		minSoc := in.StartKwh / capKwh * 100
		peak := 0.0
		for i := 0; i < count; i++ {
			minSoc = math.Min(minSoc, *res.Hours[i].Soc)
			if i == 0 || *res.Hours[i].Import > peak {
				peak = *res.Hours[i].Import
			}
		}
		res.MinSoc = f64(minSoc)
		res.PeakImport = f64(peak)
	}
	return res, nil
}

// shortfalls sums up each outage the plan leaves load uncovered in
// (§2.3): how much, when the charge reaches its floor — within that
// hour at the rate the island served — and the mean load it would last
// the outage at, the margin taken off.
func shortfalls(in Inputs, hours []HourResult) []Shortfall {
	var out []Shortfall
	margin := 0.0
	if in.IslandRules {
		margin = in.LoadMarginPct / 100
	}
	for from := 0; from < len(hours); {
		if !hours[from].OffGrid {
			from++
			continue
		}
		to := from
		for to < len(hours) && hours[to].OffGrid {
			to++
		}
		sf := Shortfall{From: from, To: to, First: -1}
		var covered, span float64
		for i := from; i < to; i++ {
			h := hours[i]
			g := gridShare(in, i)
			d := hourShare(in, i)
			isl := (1 - g) * d
			rate := islandLoad(in, *h.Load)
			u := 0.0
			if h.Unserved != nil {
				u = *h.Unserved * d
			}
			over := 0.0
			if in.IslandMaxKw > 0 {
				over = math.Max(0, rate-islandPVAt(in, i)-in.IslandMaxKw)
			}
			overKwh := math.Min(u, over*isl)
			served := math.Max(0, rate*isl-u)
			covered += served
			span += isl
			if u <= .05 {
				continue
			}
			sf.UnservedKwh += u
			if sf.First < 0 {
				sf.First = i
			}
			if overKwh > .05 {
				sf.OverPower = append(sf.OverPower, i)
			}
			if u-overKwh > .05 && sf.RunsOut == nil {
				start := float64(i) + 1 - d // the current hour from now
				if i == from && g > 0 {
					start += g * d // the outage comes in late in its first hour
				}
				within := 0.0
				if r := rate - over; r > 0 {
					within = math.Min(isl, served/r)
				}
				sf.RunsOut = f64(start + within)
			}
		}
		if sf.First >= 0 {
			if sf.RunsOut != nil && span > 0 {
				sf.AvgLoadKw = f64(covered / span / (1 + margin))
			}
			out = append(out, sf)
		}
		from = to
	}
	return out
}

// commandsShort is §2.7 п. 5: the part of each outage's shortfall the
// operator's commands ahead of it make — the plan without the commands
// since the grid came back before it leaves that much less uncovered —
// and the last of those commands, the warning's hour.
func commandsShort(in Inputs, m Model, count int, sfs []Shortfall) {
	for k := range sfs {
		sf := &sfs[k]
		start := sf.From
		for start > 0 && !OffGridHour(in, start-1) {
			start--
		}
		cmds := slices.Clone(m.Commands)
		last := -1
		for i := start; i < sf.From && i < len(cmds); i++ {
			if cmds[i] == nil {
				continue
			}
			if last < 0 || isBlockStart(m, i) {
				last = i
			}
			cmds[i] = nil
		}
		if last < 0 {
			continue
		}
		alt := m
		alt.Commands = cmds
		plan, err := Optimize(in, alt, count)
		if err != nil {
			continue
		}
		left := 0.0
		for i := sf.From; i < sf.To && i < len(plan); i++ {
			left += plan[i].Unserved
		}
		if more := sf.UnservedKwh - left; more > .5 {
			sf.ByCommandsKwh, sf.CommandHour = more, &last
		}
	}
}

func uniqueStrings(in []string) []string {
	seen := map[string]bool{}
	out := in[:0]
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// FlowPart is one coloured piece of a BESS bar.
type FlowPart struct {
	Key   string  `json:"key"` // solar | grid | load | margin | export
	Power float64 `json:"power_kw"`
}

// SplitFlow attributes the BESS power by balance (PV supplies the
// local load first): charge from PV surplus vs grid, discharge into the
// load, the island's margin (HourResult.MarginKw) and export. The
// mockup's splitBessFlow.
func SplitFlow(p, pv, load, margin float64) []FlowPart {
	var parts []FlowPart
	if p < 0 {
		solar := math.Min(-p, math.Max(0, pv-load))
		parts = []FlowPart{{"solar", -solar}, {"grid", p + solar}}
	} else {
		local := math.Min(p, math.Max(0, load-pv))
		spare := math.Min(p-local, math.Max(0, margin))
		parts = []FlowPart{{"load", local}, {"margin", spare}, {"export", p - local - spare}}
	}
	out := parts[:0]
	for _, part := range parts {
		if math.Abs(part.Power) > .000001 {
			out = append(out, part)
		}
	}
	return out
}

// Fmt renders a number like the mockup (uk-UA, at most one decimal,
// no-break space between thousands).
func Fmt(x float64) string {
	neg := x < 0
	v := math.Round(math.Abs(x)*10) / 10
	whole := math.Floor(v)
	frac := int(math.Round((v - whole) * 10))
	digits := strconv.FormatFloat(whole, 'f', 0, 64)
	var groups []string
	for len(digits) > 3 {
		groups = append([]string{digits[len(digits)-3:]}, groups...)
		digits = digits[:len(digits)-3]
	}
	groups = append([]string{digits}, groups...)
	s := strings.Join(groups, "\u00a0")
	if frac > 0 {
		s += "," + strconv.Itoa(frac)
	}
	if neg && (whole > 0 || frac > 0) {
		s = "-" + s
	}
	return s
}
