package api

import (
	"context"
	"math"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/nesh/sestelemetry/internal/dispatch"
	"github.com/nesh/sestelemetry/internal/offgrid"
	"github.com/nesh/sestelemetry/internal/storage"
)

// The sun of the hours without the grid (ems_planner_offgrid.md §2.7):
// PV_обер, the forecast no higher than the most the sun gave in the same
// hour of the day on the last days it was not held back.

// sunHour is PV_обер of one desk hour without the grid.
type sunHour struct {
	Kw    float64
	Basis string // offgrid.SunFromFact | SunNoFact | SunAfterClean
}

// cautiousSun works out PV_обер for each desk hour without the grid that
// has a forecast; rows are the economics' hours of the last days.
func (h *Handlers) cautiousSun(ctx context.Context, env *dispatchEnv, o offgridSettings, rows []storage.EconomicsHourlyRow) map[int]sunHour {
	type want struct {
		i       int
		past    []time.Time
		cleaned bool // some day of the window was before the panels were cleaned
	}
	var wants []want
	var all []time.Time
	for i := 0; i < dispatchFutureHours && i < len(env.inputs.PV); i++ {
		if !dispatch.OffGridHour(env.inputs, i) || env.inputs.PV[i] <= 0.05 {
			continue
		}
		ts := env.start.Add(time.Duration(i) * time.Hour).In(env.loc)
		w := want{i: i}
		for k := 1; k <= o.SunLookbackDays; k++ {
			at := time.Date(ts.Year(), ts.Month(), ts.Day()-k, ts.Hour(), 0, 0, 0, env.loc).UTC()
			if o.CleanedAt != nil && at.Before(*o.CleanedAt) {
				w.cleaned = true
				continue
			}
			w.past = append(w.past, at)
			all = append(all, at)
		}
		wants = append(wants, w)
	}
	if len(wants) == 0 {
		return nil
	}
	held := h.sunHeldBack(ctx, env, all)
	byHour := make(map[time.Time]storage.EconomicsHourlyRow, len(rows))
	for _, r := range rows {
		byHour[r.HourStart.UTC()] = r
	}
	out := make(map[int]sunHour, len(wants))
	for _, w := range wants {
		var facts []offgrid.SunFact
		for _, at := range w.past {
			r, ok := byHour[at]
			if !ok {
				continue
			}
			g := r.Gen
			off := g.MinutesGenerator+g.MinutesIsland+g.MinutesBlackout+g.MinutesTransition >= sunHeldMinutes
			facts = append(facts, offgrid.SunFact{Kw: r.PVGeneration, Limited: off || held[at]})
		}
		share, basis := o.SunNoFactShare, offgrid.SunNoFact
		if w.cleaned {
			share, basis = o.SunCleanedShare, offgrid.SunAfterClean
		}
		kw, ok := offgrid.CautiousPV(env.inputs.PV[w.i], facts, share)
		if ok {
			basis = offgrid.SunFromFact
		}
		out[w.i] = sunHour{Kw: round1(kw), Basis: basis}
	}
	return out
}

// sunHeldTTL: a past hour's verdict is kept this long; a late upload
// from an IoT2050 that was offline may still change it.
const sunHeldTTL = time.Hour

type sunHeldCache struct {
	mu sync.Mutex
	m  map[string]sunHeldEntry // key: site|unix hour
}

type sunHeldEntry struct {
	held bool
	at   time.Time
}

// sunHeldBack tells for past hours whether the IoT2050's own series shows
// the sun held back there (§2.7 п. 1): the ceiling 40378 under the rating
// with the fact at it for sunHeldMinutes of the hour, or the array
// stopped — «Зупинка СЕС» confirmed in the hour, or within the day before
// and nothing since: no start and not even 1 kW in the hour. The island
// and the generator come from the economics' minutes.
func (h *Handlers) sunHeldBack(ctx context.Context, env *dispatchEnv, hours []time.Time) map[time.Time]bool {
	out := make(map[time.Time]bool, len(hours))
	if h.edge == nil || h.edge.Pool == nil || len(hours) == 0 {
		return out
	}
	now := time.Now()
	key := func(t time.Time) string { return env.siteID + "|" + strconv.FormatInt(t.Unix(), 10) }
	var todo []time.Time
	h.sunHeld.mu.Lock()
	for _, t := range hours {
		if e, ok := h.sunHeld.m[key(t)]; ok && now.Sub(e.at) < sunHeldTTL {
			out[t] = e.held
		} else {
			todo = append(todo, t)
		}
	}
	h.sunHeld.mu.Unlock()
	if len(todo) == 0 {
		return out
	}
	held, err := h.sunHeldQuery(ctx, env, todo)
	if err != nil {
		h.edge.Log.Warn("offgrid_sun_held", "site_id", env.siteID, "err", err)
		return out
	}
	h.sunHeld.mu.Lock()
	if h.sunHeld.m == nil {
		h.sunHeld.m = map[string]sunHeldEntry{}
	}
	for k, e := range h.sunHeld.m {
		if now.Sub(e.at) >= sunHeldTTL {
			delete(h.sunHeld.m, k)
		}
	}
	for _, t := range todo {
		out[t] = held[t]
		h.sunHeld.m[key(t)] = sunHeldEntry{held: held[t], at: now}
	}
	h.sunHeld.mu.Unlock()
	return out
}

// sunCeilingSlackKw: the fact this close to the ceiling (or 5 % of it)
// is the ceiling's, not the sky's.
const sunCeilingSlackKw = 5

// sunHeldMinutes: held back for less of the hour, its mean still tells
// the sky — at ze the test islands of 28–30.11 took 1–5 minutes of the
// snowy mornings.
const sunHeldMinutes = 10

func (h *Handlers) sunHeldQuery(ctx context.Context, env *dispatchEnv, hours []time.Time) (map[time.Time]bool, error) {
	sorted := append([]time.Time(nil), hours...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Before(sorted[j]) })
	type bucket struct {
		fact, ceil *float64
	}
	buckets := map[time.Time]*bucket{}
	// One query a run of hours: the index keeps each to a few ms, an OR
	// of them is slower than all of them in turn.
	for k := 0; k < len(sorted); {
		j := k
		for j+1 < len(sorted) && sorted[j+1].Equal(sorted[j].Add(time.Hour)) {
			j++
		}
		if err := h.sunBuckets(ctx, env, sorted[k], sorted[j].Add(time.Hour), func(b time.Time, key string, v float64) {
			x := buckets[b]
			if x == nil {
				x = &bucket{}
				buckets[b] = x
			}
			if key == "active_pv_power_kw" {
				x.fact = &v
			} else {
				x.ceil = &v
			}
		}); err != nil {
			return nil, err
		}
		k = j + 1
	}
	type hourSums struct{ fact, n, bound float64 }
	sums := map[time.Time]*hourSums{}
	held := map[time.Time]bool{}
	rated := env.params.PvRatedKw
	for b, x := range buckets {
		hour := b.Truncate(time.Hour)
		s := sums[hour]
		if s == nil {
			s = &hourSums{}
			sums[hour] = s
		}
		if x.fact != nil {
			s.fact += *x.fact
			s.n++
		}
		if x.fact == nil || x.ceil == nil {
			continue
		}
		c := *x.ceil
		if (rated <= 0 || c < 0.98*rated) && *x.fact >= c-math.Max(sunCeilingSlackKw, 0.05*c) {
			s.bound += 5
		}
	}
	for hour, s := range sums {
		if s.bound >= sunHeldMinutes {
			held[hour] = true
		}
	}

	// «Зупинка СЕС»: the IoT2050's confirmed commands; a start from the
	// logger or the Encombi leaves no trace there, so a stop counts for
	// a day at most and only while the array gives nothing.
	ev, err := h.edge.Pool.Query(ctx, `
		SELECT time, context->>'command'
		FROM edge_events
		WHERE site_id = $1 AND code = 'SL_COMMAND_CONFIRMED'
		  AND context->>'command' IN ('pv_stop', 'pv_start', 'island_pv_start')
		  AND time >= $2 AND time < $3
		ORDER BY time`, env.siteID, sorted[0].Add(-24*time.Hour), sorted[len(sorted)-1].Add(time.Hour))
	if err != nil {
		return nil, err
	}
	defer ev.Close()
	type cmd struct {
		at   time.Time
		stop bool
	}
	var cmds []cmd
	for ev.Next() {
		var at time.Time
		var name string
		if err := ev.Scan(&at, &name); err != nil {
			return nil, err
		}
		cmds = append(cmds, cmd{at: at.UTC(), stop: name == "pv_stop"})
	}
	if err := ev.Err(); err != nil {
		return nil, err
	}
	for _, t := range sorted {
		end := t.Add(time.Hour)
		var last *cmd
		for k := range cmds {
			c := &cmds[k]
			if !c.at.Before(end) {
				break
			}
			if c.stop && !c.at.Before(t) {
				held[t] = true
			}
			if c.at.Before(t) {
				last = c
			}
		}
		if last != nil && last.stop && t.Sub(last.at) < 24*time.Hour {
			if s := sums[t]; s == nil || s.n == 0 || s.fact/s.n < 1 {
				held[t] = true
			}
		}
	}
	return held, nil
}

// sunBuckets reads the IoT2050's 5-minute means of the fact and the
// ceiling over [from, to).
func (h *Handlers) sunBuckets(ctx context.Context, env *dispatchEnv, from, to time.Time, add func(b time.Time, key string, v float64)) error {
	rows, err := h.edge.Pool.Query(ctx, `
		SELECT time_bucket('5 minutes', time) AS b, metric_key, avg(value)
		FROM telemetry_samples
		WHERE organization_id = $1
		  AND metric_key IN ('active_pv_power_kw', 'pv_active_power_adjustment_kw')
		  AND time >= $2 AND time < $3
		GROUP BY 1, 2`, env.siteID+h.edge.OrgSuffix, from, to)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var b time.Time
		var key string
		var avg float64
		if err := rows.Scan(&b, &key, &avg); err != nil {
			return err
		}
		add(b.UTC(), key, avg)
	}
	return rows.Err()
}

// sunLabel names the sun an outage is counted with, for its first time
// (§2.7: «без сонця — до 08:50; із сонцем за прогнозом — до 10:00»).
func sunLabel(sunKwh float64, basis string, o offgridSettings) string {
	switch {
	case sunKwh < 0.5:
		return "без сонця"
	case basis == offgrid.SunAfterClean:
		return "із сонцем " + dispatch.Fmt(o.SunCleanedShare*100) + " % прогнозу (панелі почищено)"
	case basis == offgrid.SunNoFact:
		return "із сонцем " + dispatch.Fmt(o.SunNoFactShare*100) + " % прогнозу (немає днів для порівняння)"
	}
	return "із сонцем за фактом " + strconv.Itoa(o.SunLookbackDays) + " днів"
}
