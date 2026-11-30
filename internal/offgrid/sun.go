package offgrid

import "math"

// The sun of an hour without the grid (ems_planner_offgrid.md §2.7): the
// weather's forecast does not know of snow on the panels, and a shortfall
// costs fuel or a stop. Such an hour is planned with PV_обер — the
// forecast, no more than the most the sun gave in that hour of the day
// on the last days.

// SunFact is the same clock hour on one of the last days: the sun's mean
// power, and whether something held it back (the island, the generator,
// the ceiling 40378, a stop) — then it tells nothing of the sky.
type SunFact struct {
	Kw      float64
	Limited bool
}

// Where PV_обер came from.
const (
	SunFromFact   = "fact"    // the most of the last days
	SunNoFact     = "no_fact" // no day to go by: a share of the forecast (§2.7 п. 2)
	SunAfterClean = "cleaned" // no day since the panels were cleaned (п. 6)
)

// CautiousPV is PV_обер for one hour: the forecast, no more than the most
// of the facts not held back; with none, share of the forecast. ok: from
// the facts.
func CautiousPV(forecastKw float64, facts []SunFact, share float64) (kw float64, ok bool) {
	for _, f := range facts {
		if !f.Limited {
			kw, ok = math.Max(kw, f.Kw), true
		}
	}
	if !ok {
		return forecastKw * share, false
	}
	return math.Min(forecastKw, kw), true
}
