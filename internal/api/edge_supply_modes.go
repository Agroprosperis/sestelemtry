package api

import (
	"net/http"
	"time"

	"github.com/nesh/sestelemetry/internal/storage"
)

type supplyModeSpan struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
	Mode string    `json:"mode"`
}

// maxSupplySpan bounds the window of the power mode strip.
const maxSupplySpan = 8 * 24 * time.Hour

// edgeSupplyModes is the power mode strip under the day chart
// (ems_plan_block_client.md §15.3): the modes the IoT2050 took
// (SUPPLY_MODE_CHANGED) over [from, to), to the minute, cut at now.
func (h *Handlers) edgeSupplyModes(w http.ResponseWriter, r *http.Request) {
	siteID, ok := h.requireEdge(w, r, http.MethodGet)
	if !ok {
		return
	}
	q := r.URL.Query()
	from, err1 := time.Parse(time.RFC3339, q.Get("from"))
	to, err2 := time.Parse(time.RFC3339, q.Get("to"))
	if err1 != nil || err2 != nil || !to.After(from) || to.Sub(from) > maxSupplySpan {
		http.Error(w, "from and to: RFC 3339, to after from, at most 8 days", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	if now := time.Now(); to.After(now) {
		to = now
	}
	out := []supplyModeSpan{}
	if !to.After(from) {
		writeJSON(w, http.StatusOK, out)
		return
	}
	mode, err := storage.SupplyModeAt(ctx, h.edge.Pool, siteID, from)
	if err == nil {
		var changes []storage.SupplyChange
		changes, err = storage.SupplyChanges(ctx, h.edge.Pool, siteID, from, to, 2000)
		out = supplySpans(from, to, mode, changes)
	}
	if err != nil {
		h.edge.Log.Error("edge_supply_modes", "site_id", siteID, "err", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// supplySpans cuts [from, to) by the changes, starting in mode ("" — unknown
// till the first change, no span for it).
func supplySpans(from, to time.Time, mode string, changes []storage.SupplyChange) []supplyModeSpan {
	out := []supplyModeSpan{}
	at := from
	push := func(end time.Time) {
		if mode != "" && end.After(at) {
			if n := len(out); n > 0 && out[n-1].Mode == mode && out[n-1].To.Equal(at) {
				out[n-1].To = end
			} else {
				out = append(out, supplyModeSpan{From: at, To: end, Mode: mode})
			}
		}
	}
	for _, c := range changes {
		push(c.Time)
		at, mode = c.Time, c.To
	}
	push(to)
	return out
}
