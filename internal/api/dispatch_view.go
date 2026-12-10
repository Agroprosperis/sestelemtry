package api

import (
	"encoding/json"
	"net/http"
	"slices"

	"github.com/nesh/sestelemetry/internal/storage"
)

// planChartLines are the plan chart's lines a user may hide
// (ems_plan_block_client.md §15.1 п.3–4).
var planChartLines = []string{"price", "pv", "pv_forecast", "load", "load_estimate", "grid", "bess", "soc", "before"}

type dispatchViewBody struct {
	Hidden []string `json:"hidden"`
}

// dispatchView is the user's choice of the plan chart's lines on the site
// (§15.1 п.5): a view, not the plan — everyone who sees the chart keeps his
// own. Without a signed-in user nothing is kept.
func (h *Handlers) dispatchView(w http.ResponseWriter, r *http.Request) {
	siteID, ok := h.requireEdge(w, r, http.MethodGet, http.MethodPut)
	if !ok {
		return
	}
	ctx := r.Context()
	p := principalFrom(ctx)
	if r.Method == http.MethodGet {
		out := dispatchViewBody{Hidden: []string{}}
		if p != nil {
			raw, err := storage.GetViewPref(ctx, h.edge.Pool, p.Email, siteID, "plan_chart")
			if err != nil {
				h.edge.Log.Error("dispatch_view", "site_id", siteID, "err", err)
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if raw != nil {
				_ = json.Unmarshal(raw, &out)
			}
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	var body dispatchViewBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	hidden := []string{}
	for _, k := range body.Hidden {
		if !slices.Contains(planChartLines, k) {
			http.Error(w, "unknown line "+k, http.StatusBadRequest)
			return
		}
		if !slices.Contains(hidden, k) {
			hidden = append(hidden, k)
		}
	}
	if p != nil {
		raw, _ := json.Marshal(dispatchViewBody{Hidden: hidden})
		if err := storage.PutViewPref(ctx, h.edge.Pool, p.Email, siteID, "plan_chart", raw); err != nil {
			h.edge.Log.Error("dispatch_view_put", "site_id", siteID, "err", err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	writeJSON(w, http.StatusOK, dispatchViewBody{Hidden: hidden})
}
