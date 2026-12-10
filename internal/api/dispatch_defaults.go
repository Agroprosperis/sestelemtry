package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/nesh/sestelemetry/internal/dispatch"
	"github.com/nesh/sestelemetry/internal/storage"
)

// dispatchDefaults saves the site's plan limits — «Обмеження на всі
// години плану» as a setting of the site (ems_plan_block_client.md §15.2):
// in force at once, as after a load change — the plan in force is saved
// as a new version on them, without its own limits, and published.
func (h *Handlers) dispatchDefaults(w http.ResponseWriter, r *http.Request) {
	siteID, ok := h.requireEdge(w, r, http.MethodPut)
	if !ok {
		return
	}
	var cfg dispatch.Constraints
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&cfg); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	env, err := h.loadDispatchEnv(ctx, siteID)
	if err != nil {
		h.edge.Log.Error("dispatch_defaults", "site_id", siteID, "err", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	m, ver, err := h.appliedModel(ctx, env)
	if err != nil {
		h.edge.Log.Error("dispatch_defaults_applied", "site_id", siteID, "err", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	was := sanitizeConstraints(env, env.defaults)
	env.defaults = cfg
	m.Cfg = sanitizeConstraints(env, cfg)
	if msg := validateModel(env, m); msg != "" {
		writeJSON(w, http.StatusUnprocessableEntity, dispatchConfirmResponse{Invalid: msg})
		return
	}
	by := ""
	if p := principalFrom(ctx); p != nil {
		by = p.Email
	}
	raw, err := json.Marshal(cfg)
	if err == nil {
		err = storage.PutDispatchDefaults(ctx, h.edge.Pool, siteID, raw, by)
	}
	if err != nil {
		h.edge.Log.Error("dispatch_defaults_store", "site_id", siteID, "err", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	wasJSON, _ := json.Marshal(was)
	nowJSON, _ := json.Marshal(m.Cfg)
	h.edge.Log.Info("dispatch_defaults_saved", "site_id", siteID, "by", by, "was", string(wasJSON), "now", string(nowJSON))

	sm := storedFromModel(m, env.start)
	sm.Loads = []dispatchStoredLoad{}
	sm.Overrides = &[]string{}
	payload, err := json.Marshal(sm)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	next, err := storage.InsertDispatchVersion(ctx, h.edge.Pool, siteID, ver.Version, by, payload)
	if errors.Is(err, storage.ErrDispatchVersionConflict) {
		writeJSON(w, http.StatusConflict, dispatchConfirmResponse{
			Conflict: true, ResultHint: "Типові збережено, але план щойно змінив інший користувач: вони діятимуть із наступної версії.",
		})
		return
	}
	if err != nil {
		h.edge.Log.Error("dispatch_defaults_version", "site_id", siteID, "err", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	pub, err := h.publishDispatch(ctx, siteID)
	if err != nil {
		h.edge.Log.Error("dispatch_defaults_publish", "site_id", siteID, "version", next.Version, "err", err)
		http.Error(w, "типові збережено, але публікація не вдалася: "+err.Error(), http.StatusBadGateway)
		return
	}
	h.edge.Log.Info("dispatch_confirmed", "site_id", siteID, "version", next.Version, "by", by, "manifest_id", pub.ManifestID, "reason", "plan defaults")
	writeJSON(w, http.StatusOK, dispatchConfirmResponse{Version: next.Version, Publish: pub})
}
