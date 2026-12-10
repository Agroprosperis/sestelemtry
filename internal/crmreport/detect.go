package crmreport

import (
	"math"
	"sort"
	"time"
)

// Event is one change of the grid, as the CRM's ap_events lists it.
type Event struct {
	Type string
	At   time.Time
}

// Detection is what a day's readings say.
type Detection struct {
	// Events are the day's changes, oldest first.
	Events []Event
	// HasData is true when at least one reading falls in the day.
	HasData bool
	// CoveragePct is the share of the day a fresh reading (not older than
	// MaxGap) covered.
	CoveragePct float64
}

// Detect finds the grid's changes that happened in [from, to).
//
// samples may reach before from (a lead-in and, first of all, the last
// reading before it) and past to (to confirm a change in the day's last
// seconds); they are read oldest first. The rules:
//
//   - The first reading sets the starting state without an event, so a
//     grid that is already down at midnight does not make a powerOff at
//     00:00.
//   - A new state counts once it has held for Debounce; the event is
//     stamped with the first reading of the new state.
//   - A silence longer than MaxGap is a pause, not an outage. It breaks
//     a change in the making. If the state after the pause differs, the
//     event is the first reading after it, once that holds for Debounce;
//     if it is the same, there is no event, so an outage that hid in the
//     pause is not reported.
func Detect(samples []Sample, from, to time.Time) Detection {
	sorted := make([]Sample, len(samples))
	copy(sorted, samples)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Time.Before(sorted[j].Time) })

	var (
		out      Detection
		known    bool
		state    bool
		hasCand  bool
		candFrom time.Time
		prev     time.Time
		hasPrev  bool
	)
	for _, s := range sorted {
		if !s.Time.Before(from) && s.Time.Before(to) {
			out.HasData = true
		}
		gap := hasPrev && s.Time.Sub(prev) > MaxGap
		prev, hasPrev = s.Time, true

		if !known {
			known, state = true, s.GridOn
			continue
		}
		if gap {
			hasCand = false
		}
		if s.GridOn == state {
			hasCand = false
			continue
		}
		if !hasCand {
			hasCand, candFrom = true, s.Time
		}
		if s.Time.Sub(candFrom) < Debounce {
			continue
		}
		state, hasCand = s.GridOn, false
		if candFrom.Before(from) || !candFrom.Before(to) {
			continue
		}
		typ := PowerOff
		if state {
			typ = PowerOn
		}
		out.Events = append(out.Events, Event{Type: typ, At: candFrom})
	}
	out.CoveragePct = coverage(sorted, from, to)
	return out
}

// coverage is the share of [from, to) in which a reading, taken to hold
// until the next one or MaxGap after itself, was in force.
func coverage(sorted []Sample, from, to time.Time) float64 {
	total := to.Sub(from)
	if total <= 0 {
		return 0
	}
	var covered time.Duration
	for i, s := range sorted {
		start, end := s.Time, s.Time.Add(MaxGap)
		if i+1 < len(sorted) && sorted[i+1].Time.Before(end) {
			end = sorted[i+1].Time
		}
		if start.Before(from) {
			start = from
		}
		if end.After(to) {
			end = to
		}
		if end.After(start) {
			covered += end.Sub(start)
		}
	}
	pct := float64(covered) / float64(total) * 100
	return math.Round(math.Min(pct, 100)*10) / 10
}
