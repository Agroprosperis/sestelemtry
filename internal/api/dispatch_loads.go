package api

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/nesh/sestelemetry/internal/dispatch"
	"github.com/nesh/sestelemetry/internal/storage"
)

// The expected load on its own (ems_plan_block_client.md §5): saved by
// whoever has control.load, at once, outside the draft of actions. The
// plan in force is the last applied version's actions with the last saved
// load; a save republishes it.

// loadKeepHours: how far back a saved version keeps the hours entered.
const loadKeepHours = 48

// loadsAt aligns the saved hours to start over n hours.
func loadsAt(v storage.DispatchLoadVersion, start time.Time, n int) []*float64 {
	out := make([]*float64, n)
	for _, h := range v.Hours {
		if i := int(math.Round(h.TS.Sub(start).Hours())); i >= 0 && i < n {
			kw := h.Kw
			out[i] = &kw
		}
	}
	return out
}

// withLoads lays hours over loads: the typed load tried over the saved one.
func withLoads(loads []*float64, hours []storage.DispatchLoadChange, start time.Time) []*float64 {
	out := make([]*float64, len(loads))
	copy(out, loads)
	for _, h := range hours {
		if i := int(math.Round(h.TS.Sub(start).Hours())); i >= 0 && i < len(out) {
			out[i] = h.Kw
		}
	}
	return out
}

// savedLoads puts the last saved load on m and remembers its version on
// env; a site with none keeps the loads its plan version carries.
func (h *Handlers) savedLoads(ctx context.Context, env *dispatchEnv, m *dispatch.Model) error {
	if h.edge.Pool == nil {
		return nil
	}
	v, ok, err := storage.LatestDispatchLoads(ctx, h.edge.Pool, env.siteID)
	if err != nil || !ok {
		return err
	}
	env.loadVersion = &v
	m.Loads = loadsAt(v, env.start, len(m.Loads))
	return nil
}

// issueKey matches an issue across two runs: its hour and what it is.
func issueKey(x dispatch.Issue) string {
	if x.Kind != "" {
		return strconv.Itoa(x.Hour) + "|" + x.Kind
	}
	return strconv.Itoa(x.Hour) + "|" + x.Text
}

// excuseLoad makes a warning of every blocker the plan in force has with
// the same load: the load caused it, not the draft (§5 «Сервер»).
func excuseLoad(res *dispatch.Result, inForce dispatch.Result) {
	have := map[string]bool{}
	for _, x := range inForce.Issues {
		have[issueKey(x)] = true
	}
	for i := range res.Issues {
		if res.Issues[i].Blocking && have[issueKey(res.Issues[i])] {
			res.Issues[i].Blocking = false
		}
	}
}

// loadLimit is the most the site can take in hour i (§5 «Межі»): with the
// grid, the import limit, the battery's discharge and the hour's PV; without
// it, the island or the generator with the battery, whichever is more, and
// the PV; a site without a saved import limit — five times the most it took
// in an hour over 7 days, none without those data.
func (env *dispatchEnv) loadLimit(i int) (*float64, string) {
	pv := 0.0
	if i < len(env.inputs.PV) {
		pv = env.inputs.PV[i]
	}
	switch {
	case dispatch.OffGridHour(env.inputs, i):
		v := round1(math.Max(env.islandMaxKw, env.genRatedKw+env.site.DischargeKw) + pv)
		return &v, "island"
	case env.importSet:
		v := round1(env.site.ImportKw + env.site.DischargeKw + pv)
		return &v, "grid"
	case env.loadMax7d != nil:
		v := round1(5 * *env.loadMax7d)
		return &v, "usual"
	}
	return nil, "usual"
}

// --- handlers ------------------------------------------------------------

type dispatchLoadsResponse struct {
	SiteID    string     `json:"site_id"`
	StartHour time.Time  `json:"start_hour"`
	Version   int        `json:"version"`
	Loads     []*float64 `json:"loads"`
	SavedAt   *time.Time `json:"saved_at,omitempty"`
	By        string     `json:"by"`
}

type dispatchLoadsRequest struct {
	KnownVersion int                          `json:"known_version"`
	Hours        []storage.DispatchLoadChange `json:"hours"`
}

type dispatchLoadsSaveResponse struct {
	Version     int                             `json:"version"`
	Overwritten []storage.DispatchLoadOverwrite `json:"overwritten"`
	Previous    []storage.DispatchLoadChange    `json:"previous"`
	Issues      []dispatch.Issue                `json:"issues"`
	Invalid     string                          `json:"invalid,omitempty"`
}

// dispatchLoads: GET the load in force (control.monitor), POST a save
// (control.load, checked by the route).
func (h *Handlers) dispatchLoads(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		h.dispatchLoadsSave(w, r)
		return
	}
	siteID, ok := h.requireEdge(w, r, http.MethodGet)
	if !ok {
		return
	}
	start := time.Now().Truncate(time.Hour).UTC()
	resp := dispatchLoadsResponse{SiteID: siteID, StartHour: start, Loads: make([]*float64, dispatchFutureHours)}
	if h.edge.Pool != nil {
		v, has, err := storage.LatestDispatchLoads(r.Context(), h.edge.Pool, siteID)
		if err != nil {
			h.edge.Log.Error("dispatch_loads", "site_id", siteID, "err", err)
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
		if has {
			at := v.CreatedAt
			resp.Version, resp.Loads, resp.SavedAt, resp.By = v.Version, loadsAt(v, start, dispatchFutureHours), &at, v.CreatedBy
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// checkLoads: every hour of the desk's horizon once, a load the site can
// take (§5 «Межі»). "" = valid.
func checkLoads(env *dispatchEnv, hours []storage.DispatchLoadChange) string {
	seen := map[int]bool{}
	for _, x := range hours {
		d := x.TS.Sub(env.start)
		i := int(d / time.Hour)
		if d < 0 || d%time.Hour != 0 || i >= dispatchFutureHours || seen[i] {
			return "Година поза планом: " + x.TS.In(env.loc).Format("02.01 15:04") + "."
		}
		seen[i] = true
		if x.Kw == nil {
			continue
		}
		if v := *x.Kw; math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return "Споживання — невідʼємне число."
		}
		if max, kind := env.loadLimit(i); max != nil && *x.Kw > *max {
			if kind == "island" {
				return "Без мережі обʼєкт може взяти до " + dispatch.Fmt(*max) + " кВт (острів чи генератор з УЗЕ, разом із СЕС)."
			}
			return "Більше, ніж обʼєкт може взяти в ці години: до " + dispatch.Fmt(*max) + " кВт (імпорт, розряд УЗЕ і прогноз СЕС разом)."
		}
	}
	return ""
}

func (h *Handlers) dispatchLoadsSave(w http.ResponseWriter, r *http.Request) {
	siteID, ok := h.requireEdge(w, r, http.MethodPost)
	if !ok {
		return
	}
	var req dispatchLoadsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	env, err := h.loadDispatchEnv(ctx, siteID)
	if err != nil {
		h.edge.Log.Error("dispatch_loads_save", "site_id", siteID, "err", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if msg := checkLoads(env, req.Hours); msg != "" {
		writeJSON(w, http.StatusUnprocessableEntity, dispatchLoadsSaveResponse{Invalid: msg})
		return
	}
	before, err := h.planInForce(ctx, env)
	if err != nil {
		h.edge.Log.Error("dispatch_loads_before", "site_id", siteID, "err", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	by := ""
	if p := principalFrom(ctx); p != nil {
		by = p.Email
	}
	save, err := storage.SaveDispatchLoads(ctx, h.edge.Pool, siteID, by, req.KnownVersion, req.Hours, env.start.Add(-loadKeepHours*time.Hour))
	if errors.Is(err, storage.ErrDispatchVersionConflict) {
		http.Error(w, "збереження збіглося з іншим — спробуйте ще раз", http.StatusConflict)
		return
	}
	if err != nil {
		h.edge.Log.Error("dispatch_loads_store", "site_id", siteID, "err", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	resp := dispatchLoadsSaveResponse{Version: save.Version.Version, Overwritten: save.Overwritten, Previous: save.Previous, Issues: []dispatch.Issue{}}
	if resp.Overwritten == nil {
		resp.Overwritten = []storage.DispatchLoadOverwrite{}
	}
	if !save.Saved {
		writeJSON(w, http.StatusOK, resp)
		return
	}
	if _, err := h.publishDispatch(ctx, siteID); err != nil {
		h.edge.Log.Error("dispatch_loads_publish", "site_id", siteID, "version", save.Version.Version, "err", err)
		http.Error(w, "споживання збережено, але публікація плану не вдалася: "+err.Error(), http.StatusBadGateway)
		return
	}
	after, err := h.planInForce(ctx, env)
	if err == nil {
		old := map[string]bool{}
		for _, x := range before.Issues {
			old[issueKey(x)] = true
		}
		for _, x := range after.Issues {
			if x.Kind != dispatch.IssueLoadEstimate && !old[issueKey(x)] {
				resp.Issues = append(resp.Issues, x)
			}
		}
	}
	h.edge.Log.Info("dispatch_loads_saved", "site_id", siteID, "version", save.Version.Version, "by", by, "hours", len(req.Hours))
	writeJSON(w, http.StatusOK, resp)
}

// planInForce runs the applied plan with the saved load.
func (h *Handlers) planInForce(ctx context.Context, env *dispatchEnv) (dispatch.Result, error) {
	m, _, err := h.appliedModel(ctx, env)
	if err != nil {
		return dispatch.Result{}, err
	}
	return simulateEnv(env, m)
}

// dispatchLoadsPreview is the plan in force with the typed load over the
// saved one, for whoever has control.load (§5 «Примірка»).
func (h *Handlers) dispatchLoadsPreview(w http.ResponseWriter, r *http.Request) {
	siteID, ok := h.requireEdge(w, r, http.MethodPost)
	if !ok {
		return
	}
	var req dispatchLoadsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	env, err := h.loadDispatchEnv(ctx, siteID)
	if err != nil {
		h.edge.Log.Error("dispatch_loads_preview", "site_id", siteID, "err", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	resp := dispatchPreviewResponse{StartHour: env.start}
	if msg := checkLoads(env, req.Hours); msg != "" {
		resp.Invalid = msg
		writeJSON(w, http.StatusOK, resp)
		return
	}
	m, _, err := h.appliedModel(ctx, env)
	if err != nil {
		h.edge.Log.Error("dispatch_loads_preview_applied", "site_id", siteID, "err", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	m.Loads = withLoads(m.Loads, req.Hours, env.start)
	res, err := simulateEnv(env, m)
	if err != nil {
		h.edge.Log.Error("dispatch_loads_preview_lp", "site_id", siteID, "err", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	resp.Result = &res
	resp.Offgrid = h.draftOffgrid(ctx, env, m, res)
	writeJSON(w, http.StatusOK, resp)
}
