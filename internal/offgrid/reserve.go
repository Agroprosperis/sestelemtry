// Package offgrid is the cloud side of work without the grid
// (ems-spec ems_offgrid_advice.md): the charge to hold for each outage
// of the schedule, the advice when the grid goes, the power at hand,
// plan against fact. Everything here is arithmetic and hints; nothing
// is written to the loggers or the Encombi.
package offgrid

import (
	"math"
	"sort"
	"time"
)

// Where an hour's expected load comes from (§4).
const (
	SourcePlan  = "plan"  // the energy manager's planned consumption
	SourceAvg7d = "avg7d" // the same hour of the last 7 days, measured
	SourceNone  = "none"  // neither: no estimate
	SourceMixed = "mixed" // the outage's hours come from both
)

// Params are the site's figures (§12).
type Params struct {
	CapacityKwh float64
	// FloorPct is the lowest charge without the grid; MaxPct caps the
	// reserve.
	FloorPct float64
	MaxPct   float64
	// ErrorMarginPct is added to the planned load: plans run short.
	ErrorMarginPct float64
	// Eta is the battery's discharge efficiency as the plan counts it
	// (0 = 1); IslandMaxKw caps what it gives an hour (0 = no cap). With
	// them the charge to have is the plan's own (ems_planner_offgrid.md
	// §2.7 п. 4).
	Eta         float64
	IslandMaxKw float64
}

func (p Params) eta() float64 {
	if p.Eta <= 0 || p.Eta > 1 {
		return 1
	}
	return p.Eta
}

// Outage is one stretch of the schedule.
type Outage struct {
	Start time.Time
	End   time.Time
	Kind  string
}

// KindSchedule is the cabinet's hourly outage schedule (ГПВ); any other
// kind is work or an accident it announces.
const KindSchedule = "schedule"

// MergeOutages joins outages that overlap or touch, whatever their kind:
// the cabinet lists one outage under the schedule and again as other
// work. A joined outage on the schedule keeps the schedule's kind.
func MergeOutages(list []Outage) []Outage {
	sorted := append([]Outage(nil), list...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Start.Before(sorted[j].Start) })
	out := make([]Outage, 0, len(sorted))
	for _, o := range sorted {
		if n := len(out); n > 0 && !o.Start.After(out[n-1].End) {
			last := &out[n-1]
			if o.End.After(last.End) {
				last.End = o.End
			}
			if o.Kind == KindSchedule {
				last.Kind = KindSchedule
			}
			continue
		}
		out = append(out, o)
	}
	return out
}

// OutageShares is the share of each of hours [start, start+hours) inside
// an outage, for the plan's hours without the grid (§10.4 п. 2).
func OutageShares(outages []Outage, start time.Time, hours int) map[int]float64 {
	out := map[int]float64{}
	for i := 0; i < hours; i++ {
		from := start.Add(time.Duration(i) * time.Hour)
		share := 0.0
		for _, o := range outages {
			share += overlap(from, from.Add(time.Hour), o.Start, o.End).Hours()
		}
		if share > 0 {
			out[i] = math.Min(1, round3(share))
		}
	}
	return out
}

// Loads gives an hour's expected load, kW, and where it came from;
// false when nothing is known.
type Loads func(hour time.Time) (kw float64, source string, ok bool)

// HourNeed is one hour of an outage.
type HourNeed struct {
	TS     time.Time `json:"ts"`
	LoadKw *float64  `json:"load_kw"`
	Source string    `json:"source"`
	// Fraction is the share of the hour inside the outage.
	Fraction float64 `json:"fraction"`
	// PVKw is the sun the hour counts on, PV_обер (§2.7).
	PVKw float64 `json:"pv_kw"`
}

// Sun gives an hour's sun without the grid, kW; nil counts none.
type Sun func(hour time.Time) float64

// Reserve is §5 for one outage: the charge to have when it starts.
type Reserve struct {
	Start          time.Time  `json:"start"`
	End            time.Time  `json:"end"`
	Kind           string     `json:"kind"`
	Hours          []HourNeed `json:"hours"`
	Source         string     `json:"source"`
	ErrorMarginPct float64    `json:"error_margin_pct"`
	// NeedKwh is the expected load over the outage with the margin;
	// nil when some hour has no estimate. SunKwh is what the sun covers
	// of it; the battery gives the rest, and TargetPct holds that.
	NeedKwh   *float64 `json:"need_kwh"`
	SunKwh    *float64 `json:"sun_kwh,omitempty"`
	TargetPct float64  `json:"target_pct"`
	// ShownPct: the same without the losses in the УЗЕ, unrounded — what
	// the block shows by «нижня межа 20 %» (ems_offgrid_block_ui.md
	// §14.10 п.38, §13 п.10); the plan counts TargetPct.
	ShownPct float64 `json:"shown_pct,omitempty"`
	// Short: the battery does not cover the outage; RunsOutAt is when
	// it reaches the floor from the full reserve.
	Short     bool       `json:"short"`
	RunsOutAt *time.Time `json:"runs_out_at,omitempty"`
	// PlanSocStartPct/PlanSocEndPct are the plan's own charge at the
	// outage's start and end, PlanUnservedKwh the load it leaves
	// uncovered in it (§10.4); nil where the plan does not reach.
	PlanSocStartPct *float64 `json:"plan_soc_start_pct,omitempty"`
	PlanSocEndPct   *float64 `json:"plan_soc_end_pct,omitempty"`
	PlanUnservedKwh *float64 `json:"plan_unserved_kwh,omitempty"`
	// NotCome: under way by the schedule, the grid there in fact
	// (ems_planner_offgrid.md §2.5) — the line for the power block.
	NotCome string `json:"not_come,omitempty"`
	// GridBack: it came, and the grid came back then — the rest of the
	// record is the grid's: no reserve, no advice (§2.5, 03.12.2026).
	GridBack *time.Time `json:"grid_back,omitempty"`
}

// Reserves computes §5 for each outage. The sun counts as sun says:
// PV_обер, the cautious one (ems_planner_offgrid.md §2.7), the very
// figure the plan charges for.
func Reserves(outages []Outage, loads Loads, sun Sun, p Params) []Reserve {
	out := make([]Reserve, 0, len(outages))
	for _, o := range outages {
		out = append(out, reserveFor(o, loads, sun, p))
	}
	return out
}

// draw is what the battery gives an hour: L_розр less the sun, up to the
// island's power.
func (p Params) draw(loadKw, pvKw float64) float64 {
	net := math.Max(0, loadKw-pvKw)
	if p.IslandMaxKw > 0 {
		net = math.Min(net, p.IslandMaxKw)
	}
	return net
}

func reserveFor(o Outage, loads Loads, sun Sun, p Params) Reserve {
	r := Reserve{Start: o.Start, End: o.End, Kind: o.Kind, ErrorMarginPct: p.ErrorMarginPct, TargetPct: p.MaxPct}
	k := 1 + p.ErrorMarginPct/100
	need, draw, covered, known, sources := 0.0, 0.0, 0.0, true, map[string]bool{}
	for h := o.Start.Truncate(time.Hour); h.Before(o.End); h = h.Add(time.Hour) {
		frac := overlap(h, h.Add(time.Hour), o.Start, o.End).Hours()
		hn := HourNeed{TS: h, Fraction: round3(frac), Source: SourceNone}
		if sun != nil {
			hn.PVKw = round1(sun(h))
		}
		if kw, src, ok := loads(h); ok {
			hn.LoadKw, hn.Source = ptr(round1(kw)), src
			need += kw * k * frac
			draw += p.draw(kw*k, hn.PVKw) * frac
			covered += math.Min(kw*k, hn.PVKw) * frac
			sources[src] = true
		} else {
			known = false
		}
		r.Hours = append(r.Hours, hn)
	}
	switch {
	case !known || len(r.Hours) == 0:
		r.Source = SourceNone
		return r
	case len(sources) > 1:
		r.Source = SourceMixed
	default:
		for s := range sources {
			r.Source = s
		}
	}
	r.NeedKwh = ptr(round1(need))
	if covered > 0.05 {
		r.SunKwh = ptr(round1(covered))
	}
	if p.CapacityKwh <= 0 {
		return r
	}
	r.TargetPct = round1(math.Min(p.MaxPct, p.FloorPct+draw/p.eta()/p.CapacityKwh*100))
	r.ShownPct = math.Min(p.MaxPct, p.FloorPct+draw/p.CapacityKwh*100)
	usable := (p.MaxPct - p.FloorPct) / 100 * p.CapacityKwh * p.eta()
	if draw > usable {
		r.Short = true
		r.RunsOutAt = runsOut(r.Hours, o, k, usable, p)
	}
	return r
}

// runsOut walks the outage until the usable energy is spent.
func runsOut(hours []HourNeed, o Outage, k, usable float64, p Params) *time.Time {
	left := usable
	for _, h := range hours {
		from := maxTime(h.TS, o.Start)
		to := minTime(h.TS.Add(time.Hour), o.End)
		kw := p.draw(*h.LoadKw*k, h.PVKw)
		e := kw * to.Sub(from).Hours()
		if e >= left && kw > 0 {
			at := from.Add(time.Duration(left / kw * float64(time.Hour))).Truncate(time.Minute)
			return &at
		}
		left -= e
	}
	return nil
}

func overlap(a0, a1, b0, b1 time.Time) time.Duration {
	from, to := maxTime(a0, b0), minTime(a1, b1)
	if !to.After(from) {
		return 0
	}
	return to.Sub(from)
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func ptr(v float64) *float64 { return &v }

func round1(v float64) float64 { return math.Round(v*10) / 10 }
func round3(v float64) float64 { return math.Round(v*1000) / 1000 }

// HourlyAverage is the 7-day average of each local hour of the day,
// from measured hourly loads (kWh in the hour = mean kW).
func HourlyAverage(samples map[time.Time]float64, loc *time.Location) map[int]float64 {
	sum, n := map[int]float64{}, map[int]int{}
	for ts, v := range samples {
		h := ts.In(loc).Hour()
		sum[h] += v
		n[h]++
	}
	out := make(map[int]float64, len(sum))
	for h, s := range sum {
		out[h] = s / float64(n[h])
	}
	return out
}
