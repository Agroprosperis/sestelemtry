package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/nesh/sestelemetry/internal/crmreport"
)

// --- Daily outage reports to the CRM: /api/v1/crm-outage-settings, /api/v1/crm-outage-site ---
//
// Every elevator reports to the group's CRM once a day which moments its
// grid went and came back. The switch and the address are one setting of
// the whole system (an administrator of every organization); each site's
// ЄДРПОУ and sender id are on its passport. A background sync
// (crmreport.Syncer) posts the closed days and keeps a ledger; request
// paths only read the ledger, except the page's own «Надіслати за дату».

const (
	maxCrmOutageBody = 4 << 10
	crmSendTimeout   = 45 * time.Second
	// crmRecentDays is how many days of the ledger the passport lists.
	crmRecentDays = 7
)

// crmOutageStore is the reports' Postgres side as the handlers see it.
type crmOutageStore interface {
	Settings(ctx context.Context) (crmreport.Settings, bool, error)
	SaveSettings(ctx context.Context, s crmreport.Settings) error
	Sites(ctx context.Context) ([]crmreport.Site, error)
	Site(ctx context.Context, organizationID string) (crmreport.Site, bool, error)
	SaveSite(ctx context.Context, s crmreport.Site) error
	RecentReports(ctx context.Context, organizationID string, limit int) ([]crmreport.Report, error)
	LatestReports(ctx context.Context) (map[string]crmreport.Report, error)
}

// crmOutageSyncer is the background sync as the handlers see it.
type crmOutageSyncer interface {
	Wake()
	Status() crmreport.SyncStatus
	Preview(ctx context.Context, organizationID, date string) (crmreport.Preview, error)
	SendDay(ctx context.Context, organizationID, date string) (crmreport.Report, error)
}

// SetCrmOutages installs the CRM reports' store and sync. Without them the
// routes answer 503.
func (h *Handlers) SetCrmOutages(store crmOutageStore, sync crmOutageSyncer) {
	h.crm = store
	h.crmSync = sync
}

// CrmOutageReportJSON is one day of the ledger. Body is the exact body
// that went out; the lists leave it out.
type CrmOutageReportJSON struct {
	OrganizationID string          `json:"organization_id"`
	Date           string          `json:"date"`
	Status         string          `json:"status"`
	EventCount     int             `json:"event_count"`
	CoveragePct    float64         `json:"coverage_pct"`
	HTTPStatus     int             `json:"http_status,omitempty"`
	ErrorCode      string          `json:"error_code,omitempty"`
	ErrorMessage   string          `json:"error_message,omitempty"`
	CheckedAt      string          `json:"checked_at,omitempty"`
	AttemptedAt    string          `json:"attempted_at,omitempty"`
	SentAt         string          `json:"sent_at,omitempty"`
	Body           *crmreport.Body `json:"body,omitempty"`
	// Signal is what the day was read from: voltage (the incomers' relays)
	// or breakers.
	Signal string `json:"signal,omitempty"`
}

func crmReportToJSON(r crmreport.Report, withBody bool) CrmOutageReportJSON {
	out := CrmOutageReportJSON{
		OrganizationID: r.OrganizationID,
		Date:           r.Date,
		Status:         string(r.Status),
		EventCount:     r.EventCount,
		CoveragePct:    r.CoveragePct,
		HTTPStatus:     r.HTTPStatus,
		ErrorCode:      r.ErrorCode,
		ErrorMessage:   r.ErrorMessage,
		CheckedAt:      crmMoment(r.CheckedAt),
		AttemptedAt:    crmMoment(r.AttemptedAt),
		Signal:         r.Signal,
	}
	if r.SentAt != nil {
		out.SentAt = crmMoment(*r.SentAt)
	}
	if withBody {
		out.Body = r.Payload
	}
	return out
}

func crmMoment(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// crmClientError is a refusal the page words itself: the request, not the
// server, is at fault.
func crmClientError(err error) bool {
	return errors.Is(err, crmreport.ErrBadDate) || errors.Is(err, crmreport.ErrOpenDay) ||
		errors.Is(err, crmreport.ErrNotReady) || errors.Is(err, crmreport.ErrBadAddress)
}

func (h *Handlers) writeCrmError(w http.ResponseWriter, route string, err error) {
	if crmClientError(err) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	h.log.Error(route, "err", err)
	http.Error(w, "internal server error", http.StatusInternalServerError)
}

func decodeCrmBody(w http.ResponseWriter, r *http.Request, into any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxCrmOutageBody)
	defer r.Body.Close()
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		return fmt.Errorf("не вдалося прочитати тіло запиту: %v", err)
	}
	return nil
}

// --- Settings: /api/v1/crm-outage-settings ---

// CrmOutageSiteSummary is one site of the settings page's table.
type CrmOutageSiteSummary struct {
	OrganizationID string               `json:"organization_id"`
	EDRPOU         string               `json:"edrpou"`
	SenderID       string               `json:"sender_id"`
	Ready          bool                 `json:"ready"`
	Last           *CrmOutageReportJSON `json:"last,omitempty"`
}

// CrmOutageSettingsResponse is the body of GET/PUT /api/v1/crm-outage-settings.
type CrmOutageSettingsResponse struct {
	crmreport.Settings
	Saved      bool                   `json:"saved"`
	DefaultURL string                 `json:"default_url"`
	Sync       crmreport.SyncStatus   `json:"sync"`
	Sites      []CrmOutageSiteSummary `json:"sites"`
}

// CrmOutageSettingsRequest is the body of PUT /api/v1/crm-outage-settings.
type CrmOutageSettingsRequest struct {
	crmreport.Settings
}

// CrmOutageDayRequest is the body of the preview and the send.
type CrmOutageDayRequest struct {
	OrganizationID string `json:"organization_id"`
	Date           string `json:"date"`
}

// CrmOutagePreviewResponse is a day's report as it would go out.
type CrmOutagePreviewResponse struct {
	OrganizationID string  `json:"organization_id"`
	Date           string  `json:"date"`
	Ready          bool    `json:"ready"`
	HasData        bool    `json:"has_data"`
	CoveragePct    float64 `json:"coverage_pct"`
	EventCount     int     `json:"event_count"`
	// Body is empty for a day without a single reading.
	Body *crmreport.Body `json:"body,omitempty"`
	// Existing is what the ledger already holds for the day.
	Existing *CrmOutageReportJSON `json:"existing,omitempty"`
	// Signal is what the day is read from: voltage or breakers.
	Signal string `json:"signal"`
}

func (h *Handlers) crmReady(w http.ResponseWriter) bool {
	if h.crm == nil || h.crmSync == nil {
		http.Error(w, "crm outage reports not configured", http.StatusServiceUnavailable)
		return false
	}
	return true
}

// crmOutageSettings serves the integration's switch and address.
//
//	GET|PUT /api/v1/crm-outage-settings
func (h *Handlers) crmOutageSettings(w http.ResponseWriter, r *http.Request) {
	if !h.crmReady(w) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		h.getCrmOutageSettings(w, r)
	case http.MethodPut:
		h.putCrmOutageSettings(w, r)
	default:
		w.Header().Set("Allow", "GET, PUT")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *Handlers) getCrmOutageSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	settings, saved, err := h.crm.Settings(ctx)
	if err != nil {
		h.writeCrmError(w, "api_crm_outage_settings_get", err)
		return
	}
	sites, err := h.crm.Sites(ctx)
	if err != nil {
		h.writeCrmError(w, "api_crm_outage_settings_sites", err)
		return
	}
	latest, err := h.crm.LatestReports(ctx)
	if err != nil {
		h.writeCrmError(w, "api_crm_outage_settings_latest", err)
		return
	}
	resp := CrmOutageSettingsResponse{
		Settings:   settings,
		Saved:      saved,
		DefaultURL: crmreport.DefaultURL,
		Sync:       h.crmSync.Status(),
		Sites:      make([]CrmOutageSiteSummary, 0, len(sites)),
	}
	for _, s := range sites {
		row := CrmOutageSiteSummary{OrganizationID: s.OrganizationID, EDRPOU: s.EDRPOU, SenderID: s.SenderID, Ready: s.Ready()}
		if last, ok := latest[s.OrganizationID]; ok {
			j := crmReportToJSON(last, false)
			row.Last = &j
		}
		resp.Sites = append(resp.Sites, row)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handlers) putCrmOutageSettings(w http.ResponseWriter, r *http.Request) {
	var req CrmOutageSettingsRequest
	if err := decodeCrmBody(w, r, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	req.Normalize()
	if err := req.Validate(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := h.crm.SaveSettings(r.Context(), req.Settings); err != nil {
		h.writeCrmError(w, "api_crm_outage_settings_put", err)
		return
	}
	h.crmSync.Wake()
	h.log.Info("api_crm_outage_settings_saved",
		"by", principalLabel(r),
		"enabled", req.Enabled,
		"url", req.Endpoint(),
		"origin", req.Origin,
	)
	h.getCrmOutageSettings(w, r)
}

func decodeCrmDay(w http.ResponseWriter, r *http.Request) (CrmOutageDayRequest, error) {
	var req CrmOutageDayRequest
	if err := decodeCrmBody(w, r, &req); err != nil {
		return req, err
	}
	req.OrganizationID = strings.TrimSpace(req.OrganizationID)
	req.Date = strings.TrimSpace(req.Date)
	if req.OrganizationID == "" {
		return req, errors.New("вкажіть об'єкт")
	}
	return req, nil
}

// crmOutagePreview shows the report of a day as it would go out and posts
// nothing.
//
//	POST /api/v1/crm-outage-settings/preview
func (h *Handlers) crmOutagePreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.crmReady(w) {
		return
	}
	req, err := decodeCrmDay(w, r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	p, err := h.crmSync.Preview(r.Context(), req.OrganizationID, req.Date)
	if err != nil {
		h.writeCrmError(w, "api_crm_outage_preview", err)
		return
	}
	resp := CrmOutagePreviewResponse{
		OrganizationID: p.OrganizationID,
		Date:           p.Date,
		Ready:          p.Ready,
		HasData:        p.HasData,
		CoveragePct:    p.CoveragePct,
		EventCount:     p.EventCount,
		Signal:         p.Signal,
	}
	if p.HasData {
		body := p.Body
		resp.Body = &body
	}
	if p.Existing != nil {
		j := crmReportToJSON(*p.Existing, true)
		resp.Existing = &j
	}
	writeJSON(w, http.StatusOK, resp)
}

// crmOutageSend posts one closed day of one site now, the same body again
// too, and answers with the ledger's row. It works with the integration
// switched off so it can be tried first.
//
//	POST /api/v1/crm-outage-settings/send
func (h *Handlers) crmOutageSend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.crmReady(w) {
		return
	}
	req, err := decodeCrmDay(w, r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), crmSendTimeout)
	defer cancel()
	rep, err := h.crmSync.SendDay(ctx, req.OrganizationID, req.Date)
	if err != nil {
		h.writeCrmError(w, "api_crm_outage_send", err)
		return
	}
	h.log.Info("api_crm_outage_sent_by_hand",
		"by", principalLabel(r),
		"organization_id", req.OrganizationID,
		"date", req.Date,
		"status", string(rep.Status),
	)
	writeJSON(w, http.StatusOK, crmReportToJSON(rep, true))
}

// --- Site passport: /api/v1/crm-outage-site ---

// CrmOutageSiteResponse is the body of GET/PUT /api/v1/crm-outage-site.
type CrmOutageSiteResponse struct {
	OrganizationID string `json:"organization_id"`
	EDRPOU         string `json:"edrpou"`
	SenderID       string `json:"sender_id"`
	// Ready is true when both fields are filled in.
	Ready bool `json:"ready"`
	// Saved is false until the passport holds a row for the site.
	Saved bool `json:"saved"`
	// Enabled is the integration's switch, so the passport can say that
	// nothing is sent while it is off.
	Enabled bool `json:"enabled"`
	// Recent are the site's latest days of the ledger, newest first.
	Recent []CrmOutageReportJSON `json:"recent"`
	// GridVoltageMask: the bits of encombi_di_bits that are the incomers'
	// voltage relays; 0 reads the breakers. Signal names which.
	GridVoltageMask int    `json:"grid_voltage_mask"`
	Signal          string `json:"signal"`
}

// CrmOutageSiteRequest is the body of PUT /api/v1/crm-outage-site.
type CrmOutageSiteRequest struct {
	EDRPOU   string `json:"edrpou"`
	SenderID string `json:"sender_id"`
	// GridVoltageMask: absent keeps the site's.
	GridVoltageMask *int `json:"grid_voltage_mask,omitempty"`
}

// crmOutageSite serves a site's CRM passport: its ЄДРПОУ and sender id and
// how its latest reports went.
//
//	GET|PUT /api/v1/crm-outage-site?organization_id=
func (h *Handlers) crmOutageSite(w http.ResponseWriter, r *http.Request) {
	orgID := strings.TrimSpace(r.URL.Query().Get("organization_id"))
	if orgID == "" {
		http.Error(w, "organization_id is required", http.StatusBadRequest)
		return
	}
	if !h.crmReady(w) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		h.getCrmOutageSite(w, r, orgID)
	case http.MethodPut:
		h.putCrmOutageSite(w, r, orgID)
	default:
		w.Header().Set("Allow", "GET, PUT")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *Handlers) getCrmOutageSite(w http.ResponseWriter, r *http.Request, orgID string) {
	ctx := r.Context()
	site, saved, err := h.crm.Site(ctx, orgID)
	if err != nil {
		h.writeCrmError(w, "api_crm_outage_site_get", err)
		return
	}
	settings, _, err := h.crm.Settings(ctx)
	if err != nil {
		h.writeCrmError(w, "api_crm_outage_site_settings", err)
		return
	}
	recent, err := h.crm.RecentReports(ctx, orgID, crmRecentDays)
	if err != nil {
		h.writeCrmError(w, "api_crm_outage_site_recent", err)
		return
	}
	resp := CrmOutageSiteResponse{
		OrganizationID: orgID,
		EDRPOU:         site.EDRPOU,
		SenderID:       site.SenderID,
		Ready:          site.Ready(),
		Saved:          saved,
		Enabled:        settings.Enabled,
		Recent:         make([]CrmOutageReportJSON, 0, len(recent)),

		GridVoltageMask: site.GridVoltageMask,
		Signal:          site.Signal().Name(),
	}
	for _, rep := range recent {
		resp.Recent = append(resp.Recent, crmReportToJSON(rep, false))
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handlers) putCrmOutageSite(w http.ResponseWriter, r *http.Request, orgID string) {
	var req CrmOutageSiteRequest
	if err := decodeCrmBody(w, r, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	site := crmreport.Site{OrganizationID: orgID, EDRPOU: req.EDRPOU, SenderID: req.SenderID}
	if req.GridVoltageMask != nil {
		site.GridVoltageMask = *req.GridVoltageMask
	} else if was, _, err := h.crm.Site(r.Context(), orgID); err == nil {
		site.GridVoltageMask = was.GridVoltageMask
	} else {
		h.writeCrmError(w, "api_crm_outage_site_put", err)
		return
	}
	site.Normalize()
	if err := site.Validate(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := h.crm.SaveSite(r.Context(), site); err != nil {
		h.writeCrmError(w, "api_crm_outage_site_put", err)
		return
	}
	h.crmSync.Wake()
	h.log.Info("api_crm_outage_site_saved",
		"by", principalLabel(r),
		"organization_id", orgID,
		"edrpou", site.EDRPOU,
		"sender_id", site.SenderID,
		"grid_voltage_mask", site.GridVoltageMask,
	)
	h.getCrmOutageSite(w, r, orgID)
}
