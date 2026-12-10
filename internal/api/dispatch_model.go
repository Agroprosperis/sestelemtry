package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/nesh/sestelemetry/internal/dispatch"
	"github.com/nesh/sestelemetry/internal/storage"
)

// dispatchStoredModel is a confirmed plan keyed by UTC hour.
type dispatchStoredModel struct {
	Loads  []dispatchStoredLoad  `json:"loads"`
	Blocks []dispatchStoredBlock `json:"blocks"`
	Cfg    dispatch.Constraints  `json:"cfg"`
	Deep   []dispatch.DeepWindow `json:"deep_discharge,omitempty"`
	// Overrides are the limits this version set for itself; the rest are
	// the site's (ems_plan_block_client.md §15.2 п.3–4). nil: a version from
	// before — all of Cfg is its own.
	Overrides *[]string `json:"cfg_overrides,omitempty"`
}

// cfgFields are the limits a version may set for itself.
var cfgFields = []string{"reserve_pct", "grid_charge", "ess_sale", "block_export", "import_cap_kw", "export_cap_kw", "standing_reserve_pct", "pre_outage_target_pct"}

// mergeCfg is the site's limits with the version's own named ones.
func mergeCfg(site, own dispatch.Constraints, names []string) dispatch.Constraints {
	out := site
	for _, n := range names {
		switch n {
		case "reserve_pct":
			out.ReservePct = own.ReservePct
		case "grid_charge":
			out.GridCharge = own.GridCharge
		case "ess_sale":
			out.EssSale = own.EssSale
		case "block_export":
			out.BlockExport = own.BlockExport
		case "import_cap_kw":
			out.ImportCapKw = own.ImportCapKw
		case "export_cap_kw":
			out.ExportCapKw = copyKw(own.ExportCapKw)
		case "standing_reserve_pct":
			out.StandingReservePct = copyKw(own.StandingReservePct)
		case "pre_outage_target_pct":
			out.PreOutageTargetPct = copyKw(own.PreOutageTargetPct)
		}
	}
	return out
}

// versionOverrides are the limits a version set for itself; none for no
// version, nil for one from before (all its own).
func versionOverrides(ver storage.DispatchVersion) *[]string {
	if ver.Version == 0 {
		return &[]string{}
	}
	var sm struct {
		Overrides *[]string `json:"cfg_overrides"`
	}
	if json.Unmarshal(ver.Model, &sm) != nil {
		return nil
	}
	return sm.Overrides
}

// cleanOverrides keeps the known names once each; nil stays nil.
func cleanOverrides(names *[]string) *[]string {
	if names == nil {
		return nil
	}
	out := []string{}
	for _, n := range *names {
		if slices.Contains(cfgFields, n) && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return &out
}

// deepKeep is how long past its outage's end a permission to go deeper
// still holds (ems_offgrid_island_generator.md §5.2): the end plus 30 min.
const deepKeep = 30 * time.Minute

// liveDeep drops the permissions whose outage is over by start.
func liveDeep(ws []dispatch.DeepWindow, start time.Time) []dispatch.DeepWindow {
	var out []dispatch.DeepWindow
	for _, w := range ws {
		if w.End.Add(deepKeep).After(start) && w.End.After(w.Start) {
			out = append(out, dispatch.DeepWindow{Start: w.Start.UTC(), End: w.End.UTC()})
		}
	}
	return out
}

type dispatchStoredLoad struct {
	TS time.Time `json:"ts"`
	Kw float64   `json:"kw"`
}

type dispatchStoredBlock struct {
	ID        string               `json:"id"`
	From      time.Time            `json:"from"`
	Until     time.Time            `json:"until"`
	Type      dispatch.CommandType `json:"type"`
	Value     float64              `json:"value"`
	Direction string               `json:"direction,omitempty"`
	Pace      string               `json:"charge_pace,omitempty"`
}

// storedFromModel keys an aligned model by UTC hour; consecutive hours
// of one block (same ID and command) become one stored block.
func storedFromModel(m dispatch.Model, start time.Time) dispatchStoredModel {
	sm := dispatchStoredModel{Loads: []dispatchStoredLoad{}, Blocks: []dispatchStoredBlock{}, Cfg: m.Cfg, Deep: liveDeep(m.Deep, start)}
	for i, v := range m.Loads {
		if v != nil {
			sm.Loads = append(sm.Loads, dispatchStoredLoad{TS: start.Add(time.Duration(i) * time.Hour), Kw: *v})
		}
	}
	for i := 0; i < len(m.Commands); i++ {
		c := m.Commands[i]
		if c == nil || c.Type == dispatch.CmdAuto {
			continue
		}
		j := i + 1
		for j < len(m.Commands) && m.Commands[j] != nil && *m.Commands[j] == *c {
			j++
		}
		sm.Blocks = append(sm.Blocks, dispatchStoredBlock{
			ID: c.ID, From: start.Add(time.Duration(i) * time.Hour), Until: start.Add(time.Duration(j) * time.Hour),
			Type: c.Type, Value: c.Value, Direction: c.Direction, Pace: c.Pace,
		})
		i = j - 1
	}
	return sm
}

// modelFromStored aligns a stored plan to `start` over n hours. Hours
// already gone are dropped; a block in progress keeps its remainder.
func modelFromStored(sm dispatchStoredModel, start time.Time, n int) dispatch.Model {
	m := dispatch.Model{Loads: make([]*float64, n), Commands: make([]*dispatch.Command, n), Cfg: sm.Cfg, Deep: liveDeep(sm.Deep, start)}
	index := func(ts time.Time) int { return int(math.Round(ts.Sub(start).Hours())) }
	for _, l := range sm.Loads {
		if i := index(l.TS); i >= 0 && i < n {
			v := l.Kw
			m.Loads[i] = &v
		}
	}
	for _, b := range sm.Blocks {
		cmd := dispatch.Command{Type: b.Type, Value: b.Value, Direction: b.Direction, ID: b.ID, Pace: b.Pace}
		for i := index(b.From); i < index(b.Until); i++ {
			if i >= 0 && i < n {
				c := cmd
				m.Commands[i] = &c
			}
		}
	}
	return m
}

// sanitizeConstraints fits a stored or defaulted cfg into the current
// envelope (limits may have changed in «Обмеження» since it was saved).
func sanitizeConstraints(env *dispatchEnv, cfg dispatch.Constraints) dispatch.Constraints {
	site := env.site
	cfg.ReservePct = math.Min(math.Max(cfg.ReservePct, site.SocMinPct), site.SocMaxPct)
	if cfg.ImportCapKw <= 0 || cfg.ImportCapKw > site.ImportKw {
		cfg.ImportCapKw = site.ImportKw
	}
	// A cleared cap is the operator's «експорт вимкнено», not «take the
	// ceiling»; only a value above the ceiling is cut down.
	switch {
	case env.exportCeiling == nil:
		cfg.ExportCapKw = nil
	case cfg.ExportCapKw != nil && *cfg.ExportCapKw > *env.exportCeiling:
		cfg.ExportCapKw = copyKw(env.exportCeiling)
	}
	if cfg.ExportCapKw == nil {
		cfg.EssSale = false
	}
	if env.offgrid != nil {
		standing, target := env.outageRules(cfg)
		cfg.StandingReservePct, cfg.PreOutageTargetPct = &standing, &target
	} else {
		cfg.StandingReservePct, cfg.PreOutageTargetPct = nil, nil
	}
	return cfg
}

// outageRules are AUTO's outage rules for cfg (ems_plan_block_client.md
// §12 п.9): its own numbers; a plan from before them takes the site's
// «Auto з відключеннями», or the SOC minimum (off) where that was off.
func (env *dispatchEnv) outageRules(cfg dispatch.Constraints) (standing, target float64) {
	site := env.site
	pick := func(v *float64, auto float64) float64 {
		x := site.SocMinPct
		switch {
		case v != nil:
			x = *v
		case env.offgrid != nil && env.offgrid.settings.Auto:
			x = auto
		}
		return math.Min(math.Max(x, site.SocMinPct), site.SocMaxPct)
	}
	var s offgridSettings
	if env.offgrid != nil {
		s = env.offgrid.settings
	}
	return pick(cfg.StandingReservePct, s.AutoReservePct), pick(cfg.PreOutageTargetPct, s.AutoTargetPct)
}

// outageRulesOn: «Без мережі» is on and a number is above the SOC minimum —
// both at it is «вимкнено», AUTO as without the rules (§12 п.9).
func (env *dispatchEnv) outageRulesOn(cfg dispatch.Constraints) bool {
	if env.offgrid == nil || !env.offgrid.settings.Apply {
		return false
	}
	standing, target := env.outageRules(cfg)
	return standing > env.site.SocMinPct || target > env.site.SocMinPct
}

// appliedModel is the latest confirmed plan aligned to env.start, or an
// empty AUTO model with the default limits, with the last saved load
// (ems_plan_block_client.md §5).
func (h *Handlers) appliedModel(ctx context.Context, env *dispatchEnv) (dispatch.Model, storage.DispatchVersion, error) {
	ver, has, err := storage.LatestDispatchVersion(ctx, h.edge.Pool, env.siteID)
	if err != nil {
		return dispatch.Model{}, ver, err
	}
	sm := dispatchStoredModel{Cfg: env.defaults}
	if has {
		if err := json.Unmarshal(ver.Model, &sm); err != nil {
			return dispatch.Model{}, ver, fmt.Errorf("dispatch version %d: %w", ver.Version, err)
		}
	}
	m := modelFromStored(sm, env.start, dispatchFutureHours)
	if sm.Overrides != nil {
		m.Cfg = mergeCfg(env.defaults, sm.Cfg, *sm.Overrides)
	}
	if err := h.savedLoads(ctx, env, &m); err != nil {
		return dispatch.Model{}, ver, fmt.Errorf("dispatch loads: %w", err)
	}
	m.Cfg = sanitizeConstraints(env, m.Cfg)
	env.dropped = dropOutageCommands(env, &m)
	return m, ver, nil
}

// dropOutageCommands takes the commands off the hours a changed schedule
// put into an outage (ems_planner_offgrid.md §6): the rest of the plan
// stays, and the desk says what went. The outage that has not come keeps
// them (§2.5); the grid gone takes the current hour's.
func dropOutageCommands(env *dispatchEnv, m *dispatch.Model) []string {
	var notes []string
	from := -1
	flush := func(to int) {
		if from >= 0 {
			why := "відключення за графіком"
			if from == 0 && env.offNow != "" {
				why = "мережі немає"
			}
			notes = append(notes, spanLabel(env, from, to)+": команду знято — "+why)
			from = -1
		}
	}
	for i, c := range m.Commands {
		if c != nil && c.Type != dispatch.CmdAuto && dispatch.OffGridHour(env.inputs, i) && !env.openHour(i) {
			m.Commands[i] = nil
			if from < 0 {
				from = i
			}
			continue
		}
		flush(i)
	}
	flush(len(m.Commands))
	return notes
}

// --- request / response --------------------------------------------------

type dispatchDraftRequest struct {
	StartHour   time.Time             `json:"start_hour"`
	BaseVersion int                   `json:"base_version"`
	Loads       []*float64            `json:"loads"`
	Commands    []*dispatch.Command   `json:"commands"`
	Cfg         dispatch.Constraints  `json:"cfg"`
	Deep        []dispatch.DeepWindow `json:"deep_discharge,omitempty"`
	// CurrentOnly: apply the draft's current hour alone over the applied
	// plan (ems_planner_offgrid.md §2.8 п. 3).
	CurrentOnly bool `json:"current_only,omitempty"`
	// CfgOverrides: the limits the draft sets for this version alone, the
	// rest the site's (§15.2); absent from an older desk — all its own.
	CfgOverrides *[]string `json:"cfg_overrides,omitempty"`
	// LoadsTry: hours whose load is typed and not saved yet, laid over the
	// saved load for a preview only (ems_plan_block_client.md §5). The
	// draft's own Loads are not taken: the load is saved on its own.
	LoadsTry []storage.DispatchLoadChange `json:"loads_try,omitempty"`
}

// currentHourOnly is the applied plan with the draft's current hour's
// command; the load is the saved one, the draft's constraints and
// permissions stay the draft's.
func currentHourOnly(applied, draft dispatch.Model) dispatch.Model {
	m := applied
	m.Commands = slices.Clone(applied.Commands)
	m.Commands[0] = draft.Commands[0]
	return m
}

// model aligns the draft to the server's current hour: hours that went
// by since the client loaded the page are dropped.
func (r dispatchDraftRequest) model(start time.Time) (dispatch.Model, error) {
	shift := 0
	if !r.StartHour.IsZero() {
		shift = int(math.Round(start.Sub(r.StartHour.UTC()).Hours()))
	}
	if shift < 0 {
		return dispatch.Model{}, fmt.Errorf("start_hour is in the future")
	}
	m := dispatch.Model{Loads: make([]*float64, dispatchFutureHours), Commands: make([]*dispatch.Command, dispatchFutureHours), Cfg: r.Cfg, Deep: liveDeep(r.Deep, start)}
	for i := 0; i < dispatchFutureHours; i++ {
		src := i + shift
		if src < len(r.Loads) {
			m.Loads[i] = r.Loads[src]
		}
		if src < len(r.Commands) {
			if c := r.Commands[src]; c != nil && c.Type != dispatch.CmdAuto {
				m.Commands[i] = c
			}
		}
	}
	return m, nil
}

// validateModel runs the mockup's input checks on every command and on
// the horizon-wide limits. "" = valid.
func validateModel(env *dispatchEnv, m dispatch.Model) string {
	if msg := dispatch.ValidateConstraints(env.site, m.Cfg, env.exportCeiling); msg != "" {
		return msg
	}
	for i, c := range m.Commands {
		if c == nil {
			continue
		}
		if msg := dispatch.ValidateCommand(env.site, m.Cfg, *c); msg != "" {
			return hourLabel(env, i) + ": " + msg
		}
		if c.Type != dispatch.CmdAuto && dispatch.OffGridHour(env.inputs, i) && !env.openHour(i) {
			if i == 0 && env.offNow != "" {
				return hourLabel(env, i) + ": мережі немає — команди на цю годину не приймаються."
			}
			return hourLabel(env, i) + ": відключення за графіком — команди на ці години не приймаються."
		}
	}
	return ""
}

func hourLabel(env *dispatchEnv, i int) string { return spanLabel(env, i, i+1) }

// spanLabel is desk hours [from, to) in local time with the day once
// (ems_plan_block_client.md §15.5): both ends in one day — before the
// start; in two — at each end not today; 00:00 is the next day's.
func spanLabel(env *dispatchEnv, from, to int) string {
	a, b := deskDay(env, from), deskDay(env, to)
	at := func(i int) string { return env.start.Add(time.Duration(i) * time.Hour).In(env.loc).Format("15:04") }
	if a == b {
		return dayWord(a) + at(from) + "–" + at(to)
	}
	return dayWord(a) + at(from) + " – " + dayWord(b) + at(to)
}

// deskDay is the desk hour's day from today on the site's clock.
func deskDay(env *dispatchEnv, i int) int {
	today := env.now
	if today.IsZero() {
		today = env.start
	}
	y, m, d := today.In(env.loc).Date()
	t := env.start.Add(time.Duration(i) * time.Hour).In(env.loc)
	return int(math.Round(time.Date(t.Year(), t.Month(), t.Day(), 12, 0, 0, 0, time.UTC).Sub(time.Date(y, m, d, 12, 0, 0, 0, time.UTC)).Hours() / 24))
}

func dayWord(d int) string {
	switch {
	case d <= 0:
		return ""
	case d == 1:
		return "завтра "
	case d == 2:
		return "післязавтра "
	}
	return "через " + strconv.Itoa(d) + " дні "
}
