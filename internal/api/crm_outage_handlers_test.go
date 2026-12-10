package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nesh/sestelemetry/internal/auth"
	"github.com/nesh/sestelemetry/internal/crmreport"
)

// fakeCrmStore keeps the CRM reports' settings, passports and ledger in
// memory.
type fakeCrmStore struct {
	settings *crmreport.Settings
	sites    map[string]crmreport.Site
	reports  []crmreport.Report
}

func newFakeCrmStore() *fakeCrmStore {
	return &fakeCrmStore{sites: map[string]crmreport.Site{
		"ze": {OrganizationID: "ze", EDRPOU: "38328468", SenderID: "sestelemetry-ze"},
	}}
}

func (f *fakeCrmStore) Settings(context.Context) (crmreport.Settings, bool, error) {
	if f.settings == nil {
		return crmreport.Settings{}, false, nil
	}
	return *f.settings, true, nil
}

func (f *fakeCrmStore) SaveSettings(_ context.Context, s crmreport.Settings) error {
	f.settings = &s
	return nil
}

func (f *fakeCrmStore) Sites(context.Context) ([]crmreport.Site, error) {
	var out []crmreport.Site
	for _, s := range f.sites {
		out = append(out, s)
	}
	return out, nil
}

func (f *fakeCrmStore) Site(_ context.Context, org string) (crmreport.Site, bool, error) {
	s, ok := f.sites[org]
	if !ok {
		return crmreport.Site{OrganizationID: org}, false, nil
	}
	return s, true, nil
}

func (f *fakeCrmStore) SaveSite(_ context.Context, s crmreport.Site) error {
	f.sites[s.OrganizationID] = s
	return nil
}

func (f *fakeCrmStore) RecentReports(_ context.Context, org string, limit int) ([]crmreport.Report, error) {
	var out []crmreport.Report
	for _, r := range f.reports {
		if r.OrganizationID == org && len(out) < limit {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeCrmStore) LatestReports(context.Context) (map[string]crmreport.Report, error) {
	out := map[string]crmreport.Report{}
	for _, r := range f.reports {
		if cur, ok := out[r.OrganizationID]; !ok || r.Date > cur.Date {
			out[r.OrganizationID] = r
		}
	}
	return out, nil
}

// fakeCrmSync answers the preview and the send with what the test set.
type fakeCrmSync struct {
	woken   int
	preview crmreport.Preview
	report  crmreport.Report
	err     error
	asked   []string
}

func (f *fakeCrmSync) Wake()                        { f.woken++ }
func (f *fakeCrmSync) Status() crmreport.SyncStatus { return crmreport.SyncStatus{Enabled: true} }
func (f *fakeCrmSync) Preview(_ context.Context, org, date string) (crmreport.Preview, error) {
	f.asked = append(f.asked, "preview "+org+" "+date)
	return f.preview, f.err
}
func (f *fakeCrmSync) SendDay(_ context.Context, org, date string) (crmreport.Report, error) {
	f.asked = append(f.asked, "send "+org+" "+date)
	return f.report, f.err
}

func crmRig(t *testing.T) (http.Handler, *fakeCrmStore, *fakeCrmSync, map[string]*http.Cookie) {
	t.Helper()
	h, accounts := authTestHandlers(t, nil)
	store, sync := newFakeCrmStore(), &fakeCrmSync{}
	h.SetCrmOutages(store, sync)
	cookies := map[string]*http.Cookie{
		"global": sessionCookie(t, accounts, "root@example.com", auth.Grant{Role: auth.RoleAdmin}),
		"admin":  sessionCookie(t, accounts, "ze@example.com", auth.Grant{Role: auth.RoleAdmin, OrganizationID: "ze"}),
		"viewer": sessionCookie(t, accounts, "eng@example.com", auth.Grant{Role: auth.RoleEngineer, OrganizationID: "ze"}),
	}
	return h.Router(), store, sync, cookies
}

func TestCrmOutageSettingsSaveWakeAndListTheSites(t *testing.T) {
	router, store, sync, cookies := crmRig(t)
	get := func() CrmOutageSettingsResponse {
		t.Helper()
		rec := serve(router, http.MethodGet, "/api/v1/crm-outage-settings", cookies["global"], nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET: %d %s", rec.Code, rec.Body.String())
		}
		var out CrmOutageSettingsResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	got := get()
	if got.Saved || got.Enabled || got.DefaultURL != crmreport.DefaultURL || len(got.Sites) != 1 || !got.Sites[0].Ready {
		t.Fatalf("before the first save = %+v", got)
	}

	sent := time.Date(2026, 12, 9, 0, 20, 0, 0, time.UTC)
	store.reports = []crmreport.Report{{OrganizationID: "ze", Date: "2026-12-08", Status: crmreport.StatusSent, EventCount: 2, SentAt: &sent,
		Payload: &crmreport.Body{Date: "2026-12-08", Events: "[]"}}}

	rec := serve(router, http.MethodPut, "/api/v1/crm-outage-settings", cookies["global"], map[string]any{
		"enabled": true, "url": "  https://crm.example/api  ", "origin": " https://sestelemetry.agroprosperis.com/ ",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT: %d %s", rec.Code, rec.Body.String())
	}
	if store.settings == nil || !store.settings.Enabled || store.settings.URL != "https://crm.example/api" ||
		store.settings.Origin != "https://sestelemetry.agroprosperis.com" {
		t.Fatalf("stored = %+v", store.settings)
	}
	if sync.woken != 1 {
		t.Errorf("a save woke the sync %d times, want 1", sync.woken)
	}
	got = get()
	if !got.Saved || !got.Enabled || got.Origin != "https://sestelemetry.agroprosperis.com" || got.Sites[0].Last == nil || got.Sites[0].Last.Status != "sent" || got.Sites[0].Last.EventCount != 2 {
		t.Fatalf("after the save = %+v", got)
	}
	if got.Sites[0].Last.Body != nil {
		t.Error("the table must not carry the bodies")
	}

	for _, body := range []map[string]any{
		{"enabled": true, "url": "crm.example/no-scheme"},
		{"enabled": true, "origin": "https://ses.example/path"},
		{"enabled": true, "unknown": 1},
	} {
		if rec := serve(router, http.MethodPut, "/api/v1/crm-outage-settings", cookies["global"], body); rec.Code != http.StatusBadRequest {
			t.Errorf("%v: %d, want 400", body, rec.Code)
		}
	}
	if sync.woken != 1 {
		t.Errorf("a refused save woke the sync: %d", sync.woken)
	}
}

func TestCrmOutageSettingsAreForAdministratorsOfEveryOrganization(t *testing.T) {
	router, _, _, cookies := crmRig(t)
	for _, who := range []string{"admin", "viewer"} {
		for _, target := range []string{"/api/v1/crm-outage-settings", "/api/v1/crm-outage-settings/preview", "/api/v1/crm-outage-settings/send"} {
			method := http.MethodGet
			if strings.HasSuffix(target, "preview") || strings.HasSuffix(target, "send") {
				method = http.MethodPost
			}
			if rec := serve(router, method, target, cookies[who], map[string]any{"organization_id": "ze", "date": "2026-12-08"}); rec.Code != http.StatusForbidden {
				t.Errorf("%s %s: %d, want 403", who, target, rec.Code)
			}
		}
	}
}

func TestCrmOutagePreviewAndSend(t *testing.T) {
	router, _, sync, cookies := crmRig(t)
	body := crmreport.Body{Date: "2026-12-08", EDRPOU: "38328468", SenderID: "sestelemetry-ze", Events: `[{"type":"powerOff","date":"2026-12-08T10:01:00Z"}]`}
	sync.preview = crmreport.Preview{OrganizationID: "ze", Date: "2026-12-08", Ready: true, HasData: true, CoveragePct: 99.9, EventCount: 1, Body: body}

	rec := serve(router, http.MethodPost, "/api/v1/crm-outage-settings/preview", cookies["global"], map[string]any{"organization_id": "ze", "date": "2026-12-08"})
	var pv CrmOutagePreviewResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &pv); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", rec.Code, rec.Body.String())
	}
	if !pv.HasData || pv.Body == nil || *pv.Body != body || pv.EventCount != 1 {
		t.Fatalf("preview = %+v", pv)
	}
	if !strings.Contains(rec.Body.String(), `"ap_events":"[{\"type\":\"powerOff\"`) {
		t.Fatalf("ap_events must stay an escaped string: %s", rec.Body.String())
	}

	// A day without readings has no body.
	sync.preview = crmreport.Preview{OrganizationID: "ze", Date: "2026-12-01"}
	rec = serve(router, http.MethodPost, "/api/v1/crm-outage-settings/preview", cookies["global"], map[string]any{"organization_id": "ze", "date": "2026-12-01"})
	if strings.Contains(rec.Body.String(), `"body"`) {
		t.Fatalf("a day without readings has a body: %s", rec.Body.String())
	}

	sent := time.Date(2026, 12, 9, 7, 0, 0, 0, time.UTC)
	sync.report = crmreport.Report{OrganizationID: "ze", Date: "2026-12-08", Status: crmreport.StatusRejected, HTTPStatus: 400,
		ErrorCode: "0x80044331", ErrorMessage: "A validation error occurred.", Payload: &body, CheckedAt: sent, AttemptedAt: sent}
	rec = serve(router, http.MethodPost, "/api/v1/crm-outage-settings/send", cookies["global"], map[string]any{"organization_id": "ze", "date": "2026-12-08"})
	var rep CrmOutageReportJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("send: %d %s", rec.Code, rec.Body.String())
	}
	if rep.Status != "rejected" || rep.ErrorCode != "0x80044331" || rep.ErrorMessage != "A validation error occurred." || rep.Body == nil {
		t.Fatalf("send = %+v", rep)
	}
	if want := []string{"preview ze 2026-12-08", "preview ze 2026-12-01", "send ze 2026-12-08"}; strings.Join(sync.asked, "|") != strings.Join(want, "|") {
		t.Fatalf("asked %v, want %v", sync.asked, want)
	}
}

func TestCrmOutageRefusalsAreBadRequests(t *testing.T) {
	router, _, sync, cookies := crmRig(t)
	for _, err := range []error{crmreport.ErrBadDate, crmreport.ErrOpenDay, crmreport.ErrNotReady, crmreport.ErrBadAddress} {
		sync.err = err
		for _, target := range []string{"/api/v1/crm-outage-settings/preview", "/api/v1/crm-outage-settings/send"} {
			rec := serve(router, http.MethodPost, target, cookies["global"], map[string]any{"organization_id": "ze", "date": "x"})
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), err.Error()) {
				t.Errorf("%s with %v: %d %s", target, err, rec.Code, rec.Body.String())
			}
		}
	}
	sync.err = context.DeadlineExceeded
	if rec := serve(router, http.MethodPost, "/api/v1/crm-outage-settings/send", cookies["global"], map[string]any{"organization_id": "ze", "date": "2026-12-08"}); rec.Code != http.StatusInternalServerError {
		t.Errorf("an internal error: %d", rec.Code)
	}
	sync.err = nil
	for _, body := range []map[string]any{{"date": "2026-12-08"}, {"organization_id": "ze", "bogus": 1}} {
		if rec := serve(router, http.MethodPost, "/api/v1/crm-outage-settings/send", cookies["global"], body); rec.Code != http.StatusBadRequest {
			t.Errorf("%v: %d, want 400", body, rec.Code)
		}
	}
}

func TestCrmOutageSitePassport(t *testing.T) {
	router, store, sync, cookies := crmRig(t)
	const target = "/api/v1/crm-outage-site?organization_id=ze"
	sent := time.Date(2026, 12, 9, 0, 20, 0, 0, time.UTC)
	store.reports = []crmreport.Report{
		{OrganizationID: "ze", Date: "2026-12-08", Status: crmreport.StatusFailed, ErrorMessage: "немає відповіді CRM", CheckedAt: sent},
		{OrganizationID: "ze", Date: "2026-12-07", Status: crmreport.StatusSent, SentAt: &sent, CheckedAt: sent},
	}

	rec := serve(router, http.MethodGet, target, cookies["viewer"], nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("an engineer reads the passport: %d", rec.Code)
	}
	rec = serve(router, http.MethodGet, target, cookies["admin"], nil)
	var got CrmOutageSiteResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("GET: %d %s", rec.Code, rec.Body.String())
	}
	if got.EDRPOU != "38328468" || got.SenderID != "sestelemetry-ze" || !got.Ready || !got.Saved || got.Enabled || len(got.Recent) != 2 || got.Recent[0].Status != "failed" {
		t.Fatalf("GET = %+v", got)
	}

	rec = serve(router, http.MethodPut, target, cookies["admin"], map[string]any{"edrpou": " 38328468 ", "sender_id": " Жмеринка, ТОВ "})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT: %d %s", rec.Code, rec.Body.String())
	}
	if s := store.sites["ze"]; s.SenderID != "Жмеринка, ТОВ" || s.EDRPOU != "38328468" {
		t.Fatalf("stored = %+v", s)
	}
	if sync.woken != 1 {
		t.Errorf("woken %d times, want 1", sync.woken)
	}

	// Clearing a field keeps the row, so the seed does not bring it back.
	rec = serve(router, http.MethodPut, target, cookies["admin"], map[string]any{"edrpou": "38328468", "sender_id": ""})
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK || got.Ready || !got.Saved {
		t.Fatalf("cleared = %d %+v", rec.Code, got)
	}

	for _, body := range []map[string]any{
		{"edrpou": "123", "sender_id": "x"},
		{"edrpou": "3832846x", "sender_id": "x"},
		{"edrpou": "38328468", "sender_id": strings.Repeat("я", crmreport.MaxSenderIDLen+1)},
		{"edrpou": "38328468", "sender_id": "x", "bogus": true},
	} {
		if rec := serve(router, http.MethodPut, target, cookies["admin"], body); rec.Code != http.StatusBadRequest {
			t.Errorf("%v: %d, want 400", body, rec.Code)
		}
	}
	// Another organization is not this admin's.
	if rec := serve(router, http.MethodPut, "/api/v1/crm-outage-site?organization_id=pe", cookies["admin"], map[string]any{"edrpou": "35882888", "sender_id": "x"}); rec.Code != http.StatusForbidden {
		t.Errorf("another organization: %d", rec.Code)
	}
	if rec := serve(router, http.MethodGet, "/api/v1/crm-outage-site", cookies["admin"], nil); rec.Code == http.StatusOK {
		t.Errorf("without organization_id: %d", rec.Code)
	}
}

func TestCrmOutageRoutesAnswer503WithoutAStore(t *testing.T) {
	h, accounts := authTestHandlers(t, nil)
	cookie := sessionCookie(t, accounts, "root@example.com", auth.Grant{Role: auth.RoleAdmin})
	rec := serve(h.Router(), http.MethodGet, "/api/v1/crm-outage-settings", cookie, nil)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d", rec.Code)
	}
}
