// Package pvalarm is the alarm «СЕС дає значно менше прогнозу»
// (ems-spec docs/specs/ems_pv_underperformance_alarm.md): the cloud
// checks every 5 minutes, on 15-minute averages, whether the plant gives
// much less than its forecast while nothing limits it. The system cannot
// see the panels; it says what the inverters show and names the cause
// as a guess.
package pvalarm

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// Event codes in the site's journal (edge_events, written by the cloud).
const (
	CodeRaised  = "PV_BELOW_FORECAST"
	CodeCleared = "PV_BELOW_FORECAST_CLEARED"
)

// Params are the site's thresholds (§2); the defaults are the spec's
// starting values.
type Params struct {
	RatedKw        float64
	MinForecastPct float64       // no check while the forecast is under this share of the rating
	LowPct         float64       // the fact under this share of the forecast
	ClearPct       float64       // cleared once the fact holds this share
	Hold           time.Duration // that long in a row
	Rearm          time.Duration // not again sooner after a clear
	Window         time.Duration // the averages; and the quiet after a power mode change
}

func DefaultParams(ratedKw float64) Params {
	return Params{RatedKw: ratedKw, MinForecastPct: 10, LowPct: 30, ClearPct: 60,
		Hold: 30 * time.Minute, Rearm: 2 * time.Hour, Window: 15 * time.Minute}
}

// Point is one check: the averages over the Window ending at At.
type Point struct {
	At         time.Time
	FactKw     float64
	ForecastKw float64
	CeilingKw  *float64 // the PV ceiling (40378); nil = not known
	Fresh      bool     // enough fresh data in the window
}

// Inverter is one inverter as the edge's health shows it now.
type Inverter struct {
	ID        string // its label, else its device address
	Class     string // on_grid, starting, standby, fault, shutdown, unknown, unreachable
	StatusRaw string // e.g. 0x0200; 0x0201/0x0202 limit their power
	PKw       float64
	PollOK    bool
}

// Inputs are one evaluation. Points run oldest first, one every 5
// minutes, over Hold.
type Inputs struct {
	Now       time.Time
	Points    []Point
	Inverters []Inverter
	Mode      string // the power mode now
	ModeSince time.Time
}

// State is the alarm between evaluations.
type State struct {
	Active    bool
	Since     time.Time
	ClearedAt time.Time
}

// Decision is one evaluation's outcome.
type Decision struct {
	Raise, Clear bool
	Skip         string // why the check was skipped (§3); "" when checked
	Text         string // the alarm's text, while it is (or goes) active
	FactKw       float64
	ForecastKw   float64
}

// limited: an inverter limits its power (0x0201 power limited, 0x0202
// derating) or is shut down (§3). Standby is not: panels under snow put
// the inverters there — the very case the alarm is for.
func limited(inv []Inverter) bool {
	for _, x := range inv {
		if x.Class == "shutdown" || strings.EqualFold(x.StatusRaw, "0x0201") || strings.EqualFold(x.StatusRaw, "0x0202") {
			return true
		}
	}
	return false
}

// usable says whether a point counts (§2 п. 1, §3); "" = it does.
func usable(p Point, in Inputs, prm Params) string {
	switch {
	case !p.Fresh:
		return "дані СЕС застарілі"
	case in.Mode == "blackout" || in.Mode == "unknown" || in.Mode == "":
		return "шина знеструмлена або режим живлення невідомий"
	case !in.ModeSince.IsZero() && p.At.Sub(in.ModeSince) < prm.Window:
		return "режим живлення змінювався менше 15 хвилин тому"
	case p.CeilingKw != nil && *p.CeilingKw < p.ForecastKw:
		return "СЕС обмежує система керування"
	case p.ForecastKw < prm.RatedKw*prm.MinForecastPct/100:
		return "прогноз нижчий за поріг перевірки"
	}
	return ""
}

// Evaluate is one check (§2–§4).
func Evaluate(in Inputs, st State, prm Params) Decision {
	if len(in.Points) == 0 {
		return Decision{Skip: "немає даних"}
	}
	last := in.Points[len(in.Points)-1]
	d := Decision{FactKw: math.Round(last.FactKw), ForecastKw: math.Round(last.ForecastKw)}
	if st.Active && last.ForecastKw < prm.RatedKw*prm.MinForecastPct/100 {
		d.Clear = true
		return d
	}
	if limited(in.Inverters) {
		d.Skip = "інвертор обмежує потужність або СЕС зупинена"
		return d
	}
	need := int(prm.Hold/(5*time.Minute)) + 1
	if len(in.Points) < need {
		d.Skip = "замало перевірок"
		return d
	}
	low, high := true, true
	for _, p := range in.Points[len(in.Points)-need:] {
		if why := usable(p, in, prm); why != "" {
			d.Skip = why
			return d
		}
		low = low && p.FactKw < p.ForecastKw*prm.LowPct/100
		high = high && p.FactKw >= p.ForecastKw*prm.ClearPct/100
	}
	switch {
	case st.Active && high:
		d.Clear = true
	case !st.Active && low && (st.ClearedAt.IsZero() || in.Now.Sub(st.ClearedAt) >= prm.Rearm):
		d.Raise = true
	}
	if d.Raise || st.Active && !d.Clear {
		since := in.Now.Add(-prm.Hold)
		if st.Active && !st.Since.IsZero() {
			since = st.Since.Add(-prm.Hold)
		}
		d.Text = Text(d.FactKw, d.ForecastKw, in.Now.Sub(since), in.Inverters, prm.LowPct)
	}
	return d
}

// Text is the alarm's words (§4): the fact, the forecast and how long,
// and what the inverters show — the cause as a guess. Laggards are named
// only while the rest give at least lowPct of their share of the
// forecast: when every inverter is low, it is the panels.
func Text(factKw, forecastKw float64, lasted time.Duration, inv []Inverter, lowPct float64) string {
	head := fmt.Sprintf("СЕС дає %.0f кВт при прогнозі %.0f кВт уже %s.", factKw, forecastKw, minutes(lasted))
	var faulty []string
	for _, x := range inv {
		if x.Class == "fault" || x.Class == "unreachable" || !x.PollOK {
			faulty = append(faulty, x.ID)
		}
	}
	if len(faulty) > 0 {
		return head + " Інвертори " + strings.Join(faulty, ", ") + " в аварії або не на зв'язку — див. тривогу інвертора (INVERTER_FAULT)."
	}
	floor := 2.0
	if len(inv) > 0 {
		floor = math.Max(floor, forecastKw/float64(len(inv))*lowPct/100)
	}
	if lag := laggards(inv, floor); len(lag) > 0 {
		return head + " Відстають інвертори " + strings.Join(lag, ", ") + ": перевірте їх і їхні стрінги."
	}
	return head + " Обмеження немає, інвертори справні. Перевірте панелі: сніг, іній, бруд або затінення."
}

// laggards give under half the median of the rest (§4), a median of at
// least floor kW.
func laggards(inv []Inverter, floor float64) []string {
	var out []string
	for i, x := range inv {
		var rest []float64
		for j, y := range inv {
			if j != i {
				rest = append(rest, y.PKw)
			}
		}
		if len(rest) == 0 {
			continue
		}
		sort.Float64s(rest)
		med := rest[len(rest)/2]
		if len(rest)%2 == 0 {
			med = (rest[len(rest)/2-1] + rest[len(rest)/2]) / 2
		}
		if med >= floor && x.PKw < med/2 {
			out = append(out, x.ID)
		}
	}
	return out
}

func minutes(d time.Duration) string {
	m := int(math.Round(d.Minutes()))
	if m >= 120 {
		return fmt.Sprintf("%d год %d хв", m/60, m%60)
	}
	word := "хвилин"
	switch {
	case m%100 >= 11 && m%100 <= 14:
	case m%10 == 1:
		word = "хвилину"
	case m%10 >= 2 && m%10 <= 4:
		word = "хвилини"
	}
	return fmt.Sprintf("%d %s", m, word)
}
