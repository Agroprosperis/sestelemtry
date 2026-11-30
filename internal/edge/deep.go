package edge

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// The permission to go down to the deep floor for one outage
// (ems_offgrid_island_generator.md §5.2). The floor stays 20 %; the plan
// may allow 10 % for the outage of its window, the console's PIN button
// for the outage under way. Either lasts until the grid is back, the
// plan's also no longer than 30 min past its window. Core loop only.

// The console's buttons.
const (
	ActDeepAllow  = "deep_discharge"
	ActDeepCancel = "deep_discharge_off"
)

// Its journal.
const (
	EvDeepAllowed   = "DEEP_DISCHARGE_ALLOWED"
	EvDeepCancelled = "DEEP_DISCHARGE_CANCELLED"
	EvDeepPlan      = "DEEP_DISCHARGE_PLAN"
)

// edgeCapDeep tells the cloud in the heartbeat that this edge holds the
// deep floor: until then the desk neither offers nor plans it.
const edgeCapDeep = "deep_discharge"

const (
	// deepLate: the plan's permission lapses this long past its window.
	deepLate = 30 * time.Minute
	// deepEarly: the grid gone this long before the window still counts
	// as its outage — schedules run early too.
	deepEarly = 30 * time.Minute
)

type deepState struct {
	// console is the button's permission for the outage that began at
	// its off (OffSince; zero when the edge did not see the grid go).
	console *deepGrant
	// cancelled: the button took the permission back for that outage,
	// the plan's too.
	cancelled *deepGrant
	key       string      // the permission in force, for the journal
	status    *DeepStatus // and for the consoles
	plan      []string    // the plan's windows last seen, for the journal
}

type deepGrant struct {
	by  string
	off time.Time
}

func (s *Service) deepClock(t time.Time) string {
	if s.tz != nil {
		t = t.In(s.tz)
	}
	return t.Format("15:04")
}

// deepNow is the permission in force: only without the grid, the
// button's before the plan's.
func (s *Service) deepNow(now time.Time) (*DeepStatus, string) {
	sup := s.supplyNow
	if s.supply == nil || !sup.Fresh || (sup.Mode != SupplyBlackout && sup.Mode != SupplyIsland) {
		return nil, ""
	}
	off := sup.OffSince
	if c := s.deep.cancelled; c != nil && c.off.Equal(off) {
		return nil, ""
	}
	floor := s.cfg.Offgrid.IslandSocFloorAllowedPct
	if g := s.deep.console; g != nil && g.off.Equal(off) {
		return &DeepStatus{FloorPct: floor, Source: "console", By: g.by,
			Label: fmt.Sprintf("Розряд до %.0f %% дозволено на це відключення (консоль, %s)", floor, g.by)}, "console|" + g.by
	}
	m := s.manifest.Load()
	if m == nil || m.Offgrid == nil {
		return nil, ""
	}
	// Unseen loss (the service started without the grid): the outage
	// is the one under way now.
	at := off
	if at.IsZero() {
		at = now
	}
	for _, w := range m.Offgrid.DeepDischarge {
		if at.Before(w.From.Add(-deepEarly)) || !at.Before(w.Until) || !now.Before(w.Until.Add(deepLate)) {
			continue
		}
		f := math.Max(w.FloorPct, floor)
		window := s.deepClock(w.From) + "–" + s.deepClock(w.Until)
		return &DeepStatus{FloorPct: f, Source: "plan", Window: window, By: w.By,
			Label: fmt.Sprintf("Розряд до %.0f %% дозволено на %s", f, window)}, "plan|" + w.From.UTC().Format(time.RFC3339)
	}
	return nil, ""
}

// deepStep follows the permission each second and journals each one
// given and taken back: who, when, for which outage (§5.2).
func (s *Service) deepStep(ctx context.Context, now time.Time) {
	s.deepPlanJournal(ctx, now)
	st, key := s.deepNow(now)
	prev := s.deep.status
	if key != s.deep.key {
		switch {
		case st != nil:
			who := "з плану"
			if st.Source == "console" {
				who = "консоль"
			}
			if st.By != "" {
				who += ", " + st.By
			}
			s.writeEventDeduped(ctx, Event{TS: now, Severity: SevWarning, Code: EvDeepAllowed,
				Message: fmt.Sprintf("%s (%s): межа острова %.0f %% замість %.0f %%", st.Label, who, st.FloorPct, s.cfg.Offgrid.IslandSocFloorPct),
				Context: map[string]any{"source": st.Source, "by": st.By, "window": st.Window, "floor_pct": st.FloorPct}})
		case prev != nil:
			s.writeEventDeduped(ctx, Event{TS: now, Severity: SevInfo, Code: EvDeepCancelled,
				Message: fmt.Sprintf("дозвіл на розряд до %.0f %% знято: %s — межа острова знову %.0f %%", prev.FloorPct, s.deepWhyGone(now, prev), s.cfg.Offgrid.IslandSocFloorPct),
				Context: map[string]any{"source": prev.Source, "window": prev.Window}})
		}
	}
	s.deep.key, s.deep.status = key, st
	if s.supplyNow.Mode == SupplyGrid {
		// The grid is back: the button's permission and its taking back
		// belonged to that outage.
		s.deep.console, s.deep.cancelled = nil, nil
	}
}

func (s *Service) deepWhyGone(now time.Time, prev *DeepStatus) string {
	sup := s.supplyNow
	switch {
	case sup.Mode == SupplyGrid:
		return "мережа повернулась"
	case s.deep.cancelled != nil && s.deep.cancelled.off.Equal(sup.OffSince):
		return "скасовано на консолі (" + s.deep.cancelled.by + ")"
	case sup.Mode != SupplyBlackout && sup.Mode != SupplyIsland:
		return "живлення: " + supplyModeLabels[sup.Mode]
	case prev.Source == "plan":
		return "минув кінець відключення " + prev.Window + " і 30 хв, або план його більше не дозволяє"
	}
	return "дозвіл більше не діє"
}

// deepPlanJournal writes the plan's windows as they come and go: the
// permission reaches the edge with the plan, before the outage.
func (s *Service) deepPlanJournal(ctx context.Context, now time.Time) {
	var cur []string
	label := map[string]string{}
	if m := s.manifest.Load(); m != nil && m.Offgrid != nil {
		for _, w := range m.Offgrid.DeepDischarge {
			if !now.Before(w.Until.Add(deepLate)) {
				continue
			}
			k := w.From.UTC().Format(time.RFC3339) + "|" + w.Until.UTC().Format(time.RFC3339)
			cur = append(cur, k)
			by := ""
			if w.By != "" {
				by = " (" + w.By + ")"
			}
			label[k] = fmt.Sprintf("розряд до %.0f %% на %s–%s%s", math.Max(w.FloorPct, s.cfg.Offgrid.IslandSocFloorAllowedPct),
				s.deepClock(w.From), s.deepClock(w.Until), by)
		}
	}
	sort.Strings(cur)
	if strings.Join(cur, ",") == strings.Join(s.deep.plan, ",") {
		return
	}
	seen := map[string]bool{}
	for _, k := range s.deep.plan {
		seen[k] = true
	}
	for _, k := range cur {
		if !seen[k] {
			s.writeEventDeduped(ctx, Event{TS: now, Severity: SevInfo, Code: EvDeepPlan, Message: "у плані дозвіл: " + label[k]})
		}
		delete(seen, k)
	}
	for k := range seen {
		parts := strings.SplitN(k, "|", 2)
		from, _ := time.Parse(time.RFC3339, parts[0])
		until, _ := time.Parse(time.RFC3339, parts[1])
		if now.Before(until.Add(deepLate)) {
			s.writeEventDeduped(ctx, Event{TS: now, Severity: SevInfo, Code: EvDeepPlan,
				Message: "з плану знято дозвіл на розряд на " + s.deepClock(from) + "–" + s.deepClock(until)})
		}
	}
	s.deep.plan = cur
}

// islandFloorPct is the island's floor now: the deep one while a
// permission is in force.
func (s *Service) islandFloorPct() float64 {
	if st := s.deep.status; st != nil {
		return st.FloorPct
	}
	return s.cfg.Offgrid.IslandSocFloorPct
}

// deepAllowGate is the button «Дозволити розряд до 10 % на це
// відключення»: in the island and on a dead bus before it.
func (s *Service) deepAllowGate() Avail {
	sup := s.supplyNow
	switch {
	case s.supply == nil || !sup.Fresh:
		return Avail{Reason: "немає свіжих даних Encombi"}
	case sup.Mode != SupplyIsland && sup.Mode != SupplyBlackout:
		return Avail{Reason: "лише в острові або на знеструмленій шині"}
	case s.deep.status != nil:
		return Avail{Reason: s.deep.status.Label}
	}
	return open
}

func (s *Service) deepCancelGate() Avail {
	if s.deep.status == nil {
		return Avail{Reason: "дозволу на глибший розряд немає"}
	}
	return open
}

// deepAction serves the two buttons; the journal follows on this tick.
func (s *Service) deepAction(ctx context.Context, now time.Time, id, by string) cmdReply {
	off := s.supplyNow.OffSince
	switch id {
	case ActDeepAllow:
		if g := s.deepAllowGate(); !g.OK {
			return cmdReply{Error: g.Reason}
		}
		s.deep.console, s.deep.cancelled = &deepGrant{by: by, off: off}, nil
	case ActDeepCancel:
		if g := s.deepCancelGate(); !g.OK {
			return cmdReply{Error: g.Reason}
		}
		s.deep.console, s.deep.cancelled = nil, &deepGrant{by: by, off: off}
	}
	s.deepStep(ctx, now)
	if t := s.lastTick.Load(); t != nil {
		s.avail = s.availabilityNow(now, *t)
	}
	return cmdReply{OK: true}
}
