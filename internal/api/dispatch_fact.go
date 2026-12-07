package api

import (
	"context"
	"encoding/json"
	"math"
	"slices"
	"time"

	"github.com/nesh/sestelemetry/internal/dispatch"
	"github.com/nesh/sestelemetry/internal/offgrid"
	"github.com/nesh/sestelemetry/internal/storage"
)

// outageNotComeAfter: «Мережа» held this long inside an outage of the
// schedule under way and the outage has not come (ems_planner_offgrid.md
// §2.5).
const outageNotComeAfter = 2 * time.Minute

// supplyFact is the power mode the IoT2050 last reported; Mode "" = not
// known (no fresh heartbeat): the schedule rules.
type supplyFact struct {
	Mode  string
	Since time.Time
}

func (h *Handlers) loadSupplyFact(ctx context.Context, siteID string, now time.Time) supplyFact {
	st, err := storage.GetEdgeSiteStatus(ctx, h.edge.Pool, siteID, false)
	if err != nil || st.HeartbeatAt.IsZero() || now.Sub(st.HeartbeatAt) > edgeOnlineThreshold || len(st.Health) == 0 {
		return supplyFact{}
	}
	var health struct {
		Supply *struct {
			Mode      string    `json:"mode"`
			ModeSince time.Time `json:"mode_since"`
		} `json:"supply"`
	}
	if json.Unmarshal(st.Health, &health) != nil || health.Supply == nil {
		return supplyFact{}
	}
	return supplyFact{Mode: health.Supply.Mode, Since: health.Supply.ModeSince}
}

// edgeCapDeep: the IoT2050 holds the island down to the deep floor for
// an outage allowed so (ems_offgrid_island_generator.md §5.2). Until it
// says so in its heartbeat, the desk neither offers nor plans it.
const edgeCapDeep = "deep_discharge"

// edgeCapable: the IoT2050's last heartbeat lists feature in
// health.capabilities.
func (h *Handlers) edgeCapable(ctx context.Context, siteID, feature string) bool {
	st, err := storage.GetEdgeSiteStatus(ctx, h.edge.Pool, siteID, false)
	if err != nil || len(st.Health) == 0 {
		return false
	}
	var health struct {
		Capabilities []string `json:"capabilities"`
	}
	if json.Unmarshal(st.Health, &health) != nil {
		return false
	}
	return slices.Contains(health.Capabilities, feature)
}

// applySupplyFact is §2.5: the current hour goes by the fact, not by the
// schedule. An outage under way that has not come leaves the current
// hour to the grid; the rest of it stays in the plan as possible, its
// reserve held. The grid gone off the schedule makes the current hour
// one without the grid. Future outages stay the schedule's.
func applySupplyFact(env *dispatchEnv, f supplyFact) {
	switch {
	case f.Mode == "grid":
		for _, o := range env.outages {
			from := o.Start
			if f.Since.After(from) {
				from = f.Since
			}
			if !o.Start.After(env.now) && o.End.After(env.now) && env.now.Sub(from) >= outageNotComeAfter {
				nc := o
				env.notCome = &nc
				break
			}
		}
		if env.notCome == nil {
			return
		}
		next := env.start.Add(time.Hour)
		var rest []offgrid.Outage
		for _, o := range env.outages {
			if o.Start.Equal(env.notCome.Start) && o.Start.Before(next) {
				o.Start = next
			}
			if o.End.After(o.Start) {
				rest = append(rest, o)
			}
		}
		env.inputs.OutageHours = offgrid.OutageShares(rest, env.start, dispatchFutureHours)
	case offgridModeOff(f.Mode):
		env.offNow = f.Mode
		if env.inputs.OutageHours == nil {
			env.inputs.OutageHours = map[int]float64{}
		}
		env.inputs.OutageHours[0] = 1
	}
}

// openHour: hour i belongs to the outage of the schedule that has not
// come; a command there is taken with a warning (§2.5).
func (env *dispatchEnv) openHour(i int) bool {
	o := env.notCome
	if o == nil || env.gridBack != nil {
		return false
	}
	from := env.start.Add(time.Duration(i) * time.Hour)
	return o.Start.Before(from.Add(time.Hour)) && o.End.After(from)
}

// inputsFor are the run's inputs for model m: an hour of the outage that
// has not come with the operator's command in it is planned as a grid
// hour with the command — what runs while the grid stays.
func (env *dispatchEnv) inputsFor(m dispatch.Model) dispatch.Inputs {
	in := env.inputs
	if env.notCome == nil {
		return in
	}
	hours := make(map[int]float64, len(in.OutageHours))
	for i, f := range in.OutageHours {
		if c := commandAt(m, i); c == nil || !env.openHour(i) {
			hours[i] = f
		}
	}
	in.OutageHours = hours
	return in
}

func commandAt(m dispatch.Model, i int) *dispatch.Command {
	if i < 0 || i >= len(m.Commands) {
		return nil
	}
	if c := m.Commands[i]; c != nil && c.Type != dispatch.CmdAuto && c.Type != "" {
		return c
	}
	return nil
}

// notComeIssues warn of the operator's commands over the outage that has
// not come, one a run of hours.
func notComeIssues(env *dispatchEnv, m dispatch.Model) []dispatch.Issue {
	var out []dispatch.Issue
	for i := 0; i < len(m.Commands); {
		if commandAt(m, i) == nil || !env.openHour(i) {
			i++
			continue
		}
		j := i
		for j < len(m.Commands) && commandAt(m, j) != nil && env.openHour(j) {
			j++
		}
		out = append(out, dispatch.Issue{
			Hour: i, Outage: true,
			Text: spanLabel(env, i, j) + ": за графіком тут відключення; якщо мережа зникне, команда не виконається.",
		})
		i = j
	}
	return out
}

// dispatchFactKey is what §2.5 makes of the current hour; the planner
// loop republishes when it changes.
func (h *Handlers) dispatchFactKey(ctx context.Context, siteID string) string {
	now := time.Now().UTC()
	env := &dispatchEnv{now: now, start: now.Truncate(time.Hour)}
	if h.outages != nil {
		ivs, err := h.outages.Intervals(ctx, siteID, env.start, env.start.Add(dispatchFutureHours*time.Hour))
		if err == nil {
			for _, iv := range ivs {
				env.outages = append(env.outages, offgrid.Outage{Start: iv.Start, End: iv.End, Kind: string(iv.Kind)})
			}
			env.outages = offgrid.MergeOutages(env.outages)
		}
	}
	applySupplyFact(env, h.loadSupplyFact(ctx, siteID, now))
	key := env.start.Format(time.RFC3339) + "|" + env.offNow + "|" + h.essFactKey(ctx, siteID, now)
	if o := env.notCome; o != nil {
		key += "|" + o.Start.Format(time.RFC3339)
		if h.edge.Pool != nil {
			if changes, err := storage.SupplyChanges(ctx, h.edge.Pool, siteID, o.Start, now, 500); err == nil && gridBackAfter(changes) != nil {
				key += "|back"
			}
		}
	}
	return key
}

// essFactKey is what the current hour is re-planned on besides the power
// mode (ems_planner_offgrid.md §2.6): the battery started or stopped, and
// every 5 minutes while it stands or strays from the plan by over 10 %.
func (h *Handlers) essFactKey(ctx context.Context, siteID string, now time.Time) string {
	st, err := storage.GetEdgeSiteStatus(ctx, h.edge.Pool, siteID, false)
	if err != nil || st.HeartbeatAt.IsZero() || now.Sub(st.HeartbeatAt) > edgeOnlineThreshold || len(st.Health) == 0 {
		return ""
	}
	var health struct {
		Bess *struct {
			Class   string   `json:"class"`
			PKw     *float64 `json:"p_kw"`
			PPlanKw *float64 `json:"p_plan_kw"`
		} `json:"bess"`
	}
	if json.Unmarshal(st.Health, &health) != nil || health.Bess == nil {
		return ""
	}
	return essKey(health.Bess.Class, health.Bess.PKw, health.Bess.PPlanKw, now)
}

func essKey(class string, pKw, planKw *float64, now time.Time) string {
	stopped := class == "shutdown"
	key := "run"
	if stopped {
		key = "stop"
	}
	astray := pKw != nil && planKw != nil && math.Abs(*pKw-*planKw) > math.Max(5, 0.1*math.Abs(*planKw))
	if stopped || astray {
		key += "|" + now.UTC().Truncate(5*time.Minute).Format("15:04")
	}
	return key
}

// gridIsBack is §2.5 for the outage under way that came and is over
// (answer of 03.12.2026): the rest of its record is the grid's in the
// plan. Another loss in it makes gridBack nil again, and the record an
// outage again.
func gridIsBack(env *dispatchEnv) {
	if env.gridBack == nil || env.notCome == nil {
		return
	}
	var rest []offgrid.Outage
	for _, o := range env.outages {
		if !o.Start.Equal(env.notCome.Start) {
			rest = append(rest, o)
		}
	}
	env.inputs.OutageHours = offgrid.OutageShares(rest, env.start, dispatchFutureHours)
}

// gridBackAfter is when the grid came back after the IoT2050 last had it
// gone among changes — the first «→ Мережа» after it, not a restart's
// «Невідомо → Мережа» later; nil when it never went or is gone still.
func gridBackAfter(changes []storage.SupplyChange) *time.Time {
	var back *time.Time
	gone := false
	for _, c := range changes {
		switch {
		case offgridModeOff(c.To):
			gone, back = true, nil
		case gone && back == nil && c.To == "grid":
			t := c.Time
			back = &t
		}
	}
	return back
}

// notComeText is the power block's line for the outage under way while
// the grid is there: «відключення 14:00–16:00 за графіком не настало,
// мережа є»; one that came and is over before its end, «…: мережа
// повернулась раніше, о 21:04». A day not today goes with its date:
// ze 02.12 read «20:02–22:00» of a record from 01.12, 20:02 to 02.12.
func notComeText(env *dispatchEnv) string {
	o := env.notCome
	if o == nil {
		return ""
	}
	day := func(t time.Time) string { return t.In(env.loc).Format("02.01") }
	at := func(t time.Time) string {
		if day(t) != day(env.now) {
			return day(t) + " " + t.In(env.loc).Format("15:04")
		}
		return t.In(env.loc).Format("15:04")
	}
	// Across midnight as the block's row says it: «22:00 – завтра 02:00»
	// (ems_offgrid_block_ui.md §1 п.20).
	span := at(o.Start) + "–" + o.End.In(env.loc).Format("15:04")
	if day(o.End.Add(-time.Nanosecond)) != day(o.Start) {
		end := day(o.End) + " " + o.End.In(env.loc).Format("15:04")
		switch day(o.End) {
		case day(env.now):
			end = o.End.In(env.loc).Format("15:04")
		case day(env.now.AddDate(0, 0, 1)):
			end = "завтра " + o.End.In(env.loc).Format("15:04")
		}
		span = at(o.Start) + " – " + end
	}
	what := "відключення " + span + " за графіком"
	if o.Kind != offgrid.KindSchedule {
		what = "позапланове відключення " + span
	}
	if b := env.gridBack; b != nil {
		when := "о " + b.In(env.loc).Format("15:04")
		if day(*b) != day(env.now) {
			when = day(*b) + " о " + b.In(env.loc).Format("15:04")
		}
		return what + ": мережа повернулась раніше, " + when
	}
	return what + " не настало, мережа є"
}
