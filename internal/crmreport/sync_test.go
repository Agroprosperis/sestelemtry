package crmreport

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// fakeStore is the Postgres side in memory.
type fakeStore struct {
	mu       sync.Mutex
	settings *Settings
	sites    map[string]Site
	reports  map[string]Report
	grid     map[string][]Sample
	// raw: readings by site and metric, read through the site's signal;
	// grid holds the breakers' already as on/off.
	raw map[string]map[string][]rawSample
}

type rawSample struct {
	at time.Time
	v  float64
}

// samples are the site's readings of sig.
func (f *fakeStore) samples(org string, sig Signal) []Sample {
	rs, ok := f.raw[org][sig.Metric]
	if !ok {
		if sig.Metric == GridMetric {
			return f.grid[org]
		}
		return nil
	}
	out := make([]Sample, 0, len(rs))
	for _, r := range rs {
		out = append(out, Sample{Time: r.at, GridOn: sig.On(r.v)})
	}
	return out
}

func newFakeStore() *fakeStore {
	return &fakeStore{sites: map[string]Site{}, reports: map[string]Report{}, grid: map[string][]Sample{}}
}

func (f *fakeStore) Settings(context.Context) (Settings, bool, error) {
	if f.settings == nil {
		return Settings{}, false, nil
	}
	return *f.settings, true, nil
}

func (f *fakeStore) Sites(context.Context) ([]Site, error) {
	var out []Site
	for _, s := range f.sites {
		out = append(out, s)
	}
	return out, nil
}

func (f *fakeStore) Site(_ context.Context, org string) (Site, bool, error) {
	s, ok := f.sites[org]
	if !ok {
		return Site{OrganizationID: org}, false, nil
	}
	return s, true, nil
}

func (f *fakeStore) Report(_ context.Context, org, date string) (Report, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.reports[org+"/"+date]
	return r, ok, nil
}

func (f *fakeStore) SaveReport(_ context.Context, r Report) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := r.OrganizationID + "/" + r.Date
	if old, ok := f.reports[key]; ok {
		if r.AttemptedAt.IsZero() {
			r.AttemptedAt = old.AttemptedAt
		}
		if r.SentAt == nil {
			r.SentAt = old.SentAt
		}
	}
	f.reports[key] = r
	return nil
}

func (f *fakeStore) GridSamples(_ context.Context, org string, sig Signal, from, to time.Time) ([]Sample, error) {
	var out []Sample
	for _, s := range f.samples(org, sig) {
		if !s.Time.Before(from) && s.Time.Before(to) {
			out = append(out, s)
		}
	}
	return out, nil
}

func (f *fakeStore) GridBaseline(_ context.Context, org string, sig Signal, before, notBefore time.Time) (Sample, bool, error) {
	var best Sample
	found := false
	for _, s := range f.samples(org, sig) {
		if !s.Time.Before(notBefore) && s.Time.Before(before) && (!found || s.Time.After(best.Time)) {
			best, found = s, true
		}
	}
	return best, found, nil
}

func (f *fakeStore) FirstGridSample(_ context.Context, org string, sig Signal) (time.Time, bool, error) {
	ss := f.samples(org, sig)
	if len(ss) == 0 {
		return time.Time{}, false, nil
	}
	return ss[0].Time, true, nil
}

// gridDays is the grid every 5 s from 00:00 of Kyiv day from to 00:00 of
// day to, on except in the given Kyiv-time outages [start, end).
func gridDays(from, to time.Time, outages ...[2]time.Time) []Sample {
	var out []Sample
	for t := from; t.Before(to); t = t.Add(5 * time.Second) {
		on := true
		for _, o := range outages {
			if !t.Before(o[0]) && t.Before(o[1]) {
				on = false
			}
		}
		out = append(out, Sample{Time: t, GridOn: on})
	}
	return out
}

// crmServer is a CRM that records what it was posted and answers with
// whatever respond says.
type crmServer struct {
	*httptest.Server
	mu      sync.Mutex
	bodies  []Body
	respond func(Body) (int, string)
}

func newCRM(t *testing.T) *crmServer {
	t.Helper()
	c := &crmServer{respond: func(Body) (int, string) { return http.StatusOK, "" }}
	c.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var b Body
		_ = json.Unmarshal(raw, &b)
		c.mu.Lock()
		c.bodies = append(c.bodies, b)
		respond := c.respond
		c.mu.Unlock()
		code, text := respond(b)
		w.WriteHeader(code)
		_, _ = io.WriteString(w, text)
	}))
	t.Cleanup(c.Close)
	return c
}

func (c *crmServer) posted() []Body {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]Body(nil), c.bodies...)
}

func (c *crmServer) set(f func(Body) (int, string)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.respond = f
}

// rig is a store with one site on three days of data (7–9 December, with
// an outage on the 8th), a CRM and a syncer whose clock is the 10th, noon.
type rig struct {
	store *fakeStore
	crm   *crmServer
	sync  *Syncer
	now   time.Time
}

func newRig(t *testing.T) *rig {
	t.Helper()
	store := newFakeStore()
	crm := newCRM(t)
	store.settings = &Settings{Enabled: true, URL: crm.URL}
	store.sites["ab"] = Site{OrganizationID: "ab", EDRPOU: "35599189", SenderID: "sestelemetry-ab"}
	d := func(day, h, m int) time.Time { return time.Date(2026, 12, day, h, m, 0, 0, kyiv) }
	store.grid["ab"] = gridDays(d(7, 0, 0), d(10, 0, 0), [2]time.Time{d(8, 12, 1), d(8, 14, 3)})

	r := &rig{store: store, crm: crm, now: d(10, 12, 0)}
	r.sync = NewSyncer(store, kyiv, slog.New(slog.NewTextHandler(io.Discard, nil)))
	r.sync.httpClient = crm.Client()
	r.sync.now = func() time.Time { return r.now }
	return r
}

func (r *rig) pass(t *testing.T) {
	t.Helper()
	if err := r.sync.SyncOnce(context.Background()); err != nil {
		t.Fatalf("pass: %v", err)
	}
}

func (r *rig) report(t *testing.T, date string) Report {
	t.Helper()
	rep, ok, _ := r.store.Report(context.Background(), "ab", date)
	if !ok {
		t.Fatalf("no report for %s", date)
	}
	return rep
}

func TestSyncPostsEveryClosedDayOnceWithDataAndStoresTheBody(t *testing.T) {
	r := newRig(t)
	r.pass(t)

	posted := r.crm.posted()
	if len(posted) != 3 {
		t.Fatalf("posted %d bodies, want the 3 closed days with data: %+v", len(posted), posted)
	}
	byDate := map[string]Body{}
	for _, b := range posted {
		byDate[b.Date] = b
	}
	if byDate["2026-12-07"].Events != "[]" || byDate["2026-12-09"].Events != "[]" {
		t.Fatalf("quiet days must say []: %+v", byDate)
	}
	// 12:01 and 14:03 Kyiv are 10:01 and 12:03 UTC.
	want := `[{"type":"powerOff","date":"2026-12-08T10:01:00Z"},{"type":"powerOn","date":"2026-12-08T12:03:00Z"}]`
	if got := byDate["2026-12-08"]; got.Events != want || got.EDRPOU != "35599189" || got.SenderID != "sestelemetry-ab" {
		t.Fatalf("outage day = %+v", got)
	}

	rep := r.report(t, "2026-12-08")
	if rep.Status != StatusSent || rep.EventCount != 2 || rep.CoveragePct != 100 || rep.SentAt == nil || rep.Payload == nil || rep.Payload.Events != want {
		t.Fatalf("ledger = %+v", rep)
	}
	if _, ok, _ := r.store.Report(context.Background(), "ab", "2026-12-10"); ok {
		t.Fatal("today is still open and must not be in the ledger")
	}

	// A second pass posts nothing: the CRM already took the same bodies.
	r.now = r.now.Add(time.Hour)
	r.pass(t)
	if n := len(r.crm.posted()); n != 3 {
		t.Fatalf("second pass posted again: %d", n)
	}
	if st := r.sync.Status(); !st.Enabled || st.LastError != "" || st.LastSuccess.IsZero() {
		t.Fatalf("status = %+v", st)
	}
}

func TestSyncAndSendDayCarryTheSavedOrigin(t *testing.T) {
	r := newRig(t)
	const origin = "https://sestelemetry.agroprosperis.com"
	r.store.settings = &Settings{Enabled: true, URL: r.crm.URL, Origin: origin}
	var mu sync.Mutex
	var seen []string
	r.crm.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		seen = append(seen, req.Header.Get("Origin"))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	})
	r.pass(t)
	if _, err := r.sync.SendDay(context.Background(), "ab", "2026-12-08"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 4 {
		t.Fatalf("posted %d, want 3 days and 1 by hand", len(seen))
	}
	for _, o := range seen {
		if o != origin {
			t.Fatalf("Origin = %q", o)
		}
	}
}

func TestSyncDoesNothingWhileOffOrUnset(t *testing.T) {
	r := newRig(t)
	r.store.settings = nil
	r.pass(t)
	r.store.settings = &Settings{Enabled: false, URL: r.crm.URL}
	r.pass(t)
	if n := len(r.crm.posted()); n != 0 {
		t.Fatalf("posted %d while off", n)
	}
	if r.sync.Status().Enabled {
		t.Fatal("status says enabled")
	}
}

func TestSyncDayStaysOpenUntilCloseDelayAfterMidnight(t *testing.T) {
	r := newRig(t)
	r.now = time.Date(2026, 12, 10, 0, 10, 0, 0, kyiv) // 10 minutes past midnight
	r.pass(t)
	for _, b := range r.crm.posted() {
		if b.Date == "2026-12-09" {
			t.Fatalf("the 9th was posted 10 minutes after it ended")
		}
	}
	r.now = time.Date(2026, 12, 10, 0, 16, 0, 0, kyiv)
	r.pass(t)
	if _, ok, _ := r.store.Report(context.Background(), "ab", "2026-12-09"); !ok {
		t.Fatal("the 9th must be reported once the delay has passed")
	}
}

func TestSyncSkipsSitesWithAnEmptyField(t *testing.T) {
	r := newRig(t)
	r.store.sites["ab"] = Site{OrganizationID: "ab", EDRPOU: "35599189"}
	r.pass(t)
	if n := len(r.crm.posted()); n != 0 {
		t.Fatalf("posted %d without a sender id", n)
	}
}

func TestSyncNoDataDayIsNotPosted(t *testing.T) {
	r := newRig(t)
	// The grid is silent on the 8th; the 7th and the 9th have readings.
	d := func(day, h int) time.Time { return time.Date(2026, 12, day, h, 0, 0, 0, kyiv) }
	r.store.grid["ab"] = append(gridDays(d(7, 0), d(8, 0)), gridDays(d(9, 0), d(10, 0))...)
	r.pass(t)
	if rep := r.report(t, "2026-12-08"); rep.Status != StatusNoData || rep.Payload != nil {
		t.Fatalf("silent day = %+v", rep)
	}
	for _, b := range r.crm.posted() {
		if b.Date == "2026-12-08" {
			t.Fatal("a day without readings must not claim there were no outages")
		}
	}
}

func TestSyncDoesNotReachBeforeTheFirstReading(t *testing.T) {
	r := newRig(t)
	r.pass(t)
	if _, ok, _ := r.store.Report(context.Background(), "ab", "2026-12-06"); ok {
		t.Fatal("the 6th is before the site's first reading")
	}
}

func TestSyncRejectedIsNotRetriedUntilTheBodyChanges(t *testing.T) {
	r := newRig(t)
	r.crm.set(func(Body) (int, string) {
		return http.StatusBadRequest, `{"error":{"code":"0x80044331","message":"A validation error occurred."}}`
	})
	r.pass(t)
	if n := len(r.crm.posted()); n != 3 {
		t.Fatalf("first pass posted %d", n)
	}
	rep := r.report(t, "2026-12-08")
	if rep.Status != StatusRejected || rep.ErrorCode != "0x80044331" || rep.ErrorMessage != "A validation error occurred." || rep.HTTPStatus != 400 {
		t.Fatalf("ledger = %+v", rep)
	}
	if st := r.sync.Status(); st.LastError == "" {
		t.Fatal("the status must say what the CRM refused")
	}

	r.now = r.now.Add(time.Hour)
	r.pass(t)
	if n := len(r.crm.posted()); n != 3 {
		t.Fatalf("a refused body was posted again: %d", n)
	}

	// Fixing the passport changes the body, so it goes again.
	r.crm.set(func(Body) (int, string) { return http.StatusOK, "" })
	r.store.sites["ab"] = Site{OrganizationID: "ab", EDRPOU: "35599189", SenderID: "sestelemetry-ab-fixed"}
	r.now = r.now.Add(time.Hour)
	r.pass(t)
	if n := len(r.crm.posted()); n != 6 {
		t.Fatalf("after the fix posted %d, want 6", n)
	}
	if rep := r.report(t, "2026-12-08"); rep.Status != StatusSent || rep.Payload.SenderID != "sestelemetry-ab-fixed" {
		t.Fatalf("ledger = %+v", rep)
	}
}

func TestSyncFailedIsRetriedNextPass(t *testing.T) {
	r := newRig(t)
	r.crm.set(func(Body) (int, string) { return http.StatusServiceUnavailable, "" })
	r.pass(t)
	if rep := r.report(t, "2026-12-08"); rep.Status != StatusFailed || rep.SentAt != nil {
		t.Fatalf("ledger = %+v", rep)
	}
	r.crm.set(func(Body) (int, string) { return http.StatusOK, "" })
	r.now = r.now.Add(time.Hour)
	r.pass(t)
	if n := len(r.crm.posted()); n != 6 {
		t.Fatalf("posted %d, want every day twice", n)
	}
	if rep := r.report(t, "2026-12-08"); rep.Status != StatusSent || rep.SentAt == nil {
		t.Fatalf("ledger = %+v", rep)
	}
}

func TestSyncStopsThePassWhenTheCRMDoesNotAnswer(t *testing.T) {
	r := newRig(t)
	r.store.sites["ke"] = Site{OrganizationID: "ke", EDRPOU: "36744485", SenderID: "sestelemetry-ke"}
	r.store.grid["ke"] = gridDays(time.Date(2026, 12, 7, 0, 0, 0, 0, kyiv), time.Date(2026, 12, 10, 0, 0, 0, 0, kyiv))
	// The connection is cut without an answer.
	r.crm.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.crm.mu.Lock()
		r.crm.bodies = append(r.crm.bodies, Body{})
		r.crm.mu.Unlock()
		panic(http.ErrAbortHandler)
	})
	r.pass(t)
	if n := len(r.crm.posted()); n != 1 {
		t.Fatalf("posted %d times to a CRM that does not answer, want the pass to stop after 1", n)
	}
	if st := r.sync.Status(); st.LastError == "" || !st.LastSuccess.IsZero() {
		t.Fatalf("status = %+v", st)
	}
	// The day that got no answer is in the ledger as failed, and is posted
	// again at the next pass.
	failed := 0
	for _, rep := range r.store.reports {
		if rep.Status == StatusFailed && rep.HTTPStatus == 0 {
			failed++
		}
	}
	if failed != 1 {
		t.Fatalf("%d failed days in the ledger, want 1", failed)
	}
}

func TestSyncOneSitesFailureDoesNotStopTheOthers(t *testing.T) {
	r := newRig(t)
	r.store.sites["ke"] = Site{OrganizationID: "ke", EDRPOU: "36744485", SenderID: "sestelemetry-ke"}
	r.store.grid["ke"] = gridDays(time.Date(2026, 12, 9, 0, 0, 0, 0, kyiv), time.Date(2026, 12, 10, 0, 0, 0, 0, kyiv))
	r.crm.set(func(b Body) (int, string) {
		if b.SenderID == "sestelemetry-ab" {
			return http.StatusInternalServerError, ""
		}
		return http.StatusOK, ""
	})
	r.pass(t)
	rep, ok, _ := r.store.Report(context.Background(), "ke", "2026-12-09")
	if !ok || rep.Status != StatusSent {
		t.Fatalf("ke = %+v ok=%v", rep, ok)
	}
}

func TestSyncSettledDaysAreNotRecomputed(t *testing.T) {
	r := newRig(t)
	r.pass(t)
	// Past the settle time the days are left alone, even to late readings.
	r.now = time.Date(2026, 12, 11, 12, 0, 0, 0, kyiv)
	r.pass(t) // computes the 10th's neighbours once more, marks them settled
	before := len(r.crm.posted())
	// The outage of the 8th is gone from the readings: a recomputed day
	// would now post an empty list.
	r.store.grid["ab"] = gridDays(time.Date(2026, 12, 7, 0, 0, 0, 0, kyiv), time.Date(2026, 12, 10, 0, 0, 0, 0, kyiv))
	r.now = r.now.Add(time.Hour)
	r.pass(t)
	if got := len(r.crm.posted()); got != before {
		t.Fatalf("posted %d after settle, was %d", got, before)
	}
	if rep := r.report(t, "2026-12-08"); rep.Status != StatusSent || rep.EventCount != 2 {
		t.Fatalf("a settled day was recomputed: %+v", rep)
	}
}

func TestSendDayPostsAgainEvenTheSameBodyAndWhileOff(t *testing.T) {
	r := newRig(t)
	r.store.settings = &Settings{Enabled: false, URL: r.crm.URL}
	rep, err := r.sync.SendDay(context.Background(), "ab", "2026-12-08")
	if err != nil || rep.Status != StatusSent || rep.EventCount != 2 {
		t.Fatalf("send = %+v, %v", rep, err)
	}
	if _, err := r.sync.SendDay(context.Background(), "ab", "2026-12-08"); err != nil {
		t.Fatal(err)
	}
	if n := len(r.crm.posted()); n != 2 {
		t.Fatalf("posted %d, want the same day twice", n)
	}
}

func TestSendDayRefusals(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	if _, err := r.sync.SendDay(ctx, "ab", "2026-12-10"); !errors.Is(err, ErrOpenDay) {
		t.Fatalf("today: %v", err)
	}
	if _, err := r.sync.SendDay(ctx, "ab", "08.12.2026"); !errors.Is(err, ErrBadDate) {
		t.Fatalf("bad date: %v", err)
	}
	if _, err := r.sync.SendDay(ctx, "zz", "2026-12-08"); !errors.Is(err, ErrNotReady) {
		t.Fatalf("unknown site: %v", err)
	}
	r.store.sites["ab"] = Site{OrganizationID: "ab", EDRPOU: "35599189"}
	if _, err := r.sync.SendDay(ctx, "ab", "2026-12-08"); !errors.Is(err, ErrNotReady) {
		t.Fatalf("no sender id: %v", err)
	}
	if n := len(r.crm.posted()); n != 0 {
		t.Fatalf("posted %d on refusals", n)
	}
}

func TestSendDayWithoutDataPostsNothing(t *testing.T) {
	r := newRig(t)
	rep, err := r.sync.SendDay(context.Background(), "ab", "2026-12-01")
	if err != nil || rep.Status != StatusNoData {
		t.Fatalf("send = %+v, %v", rep, err)
	}
	if n := len(r.crm.posted()); n != 0 {
		t.Fatalf("posted %d for a day without readings", n)
	}
}

func TestPreviewComputesWithoutPosting(t *testing.T) {
	r := newRig(t)
	p, err := r.sync.Preview(context.Background(), "ab", "2026-12-08")
	if err != nil {
		t.Fatal(err)
	}
	if !p.Ready || !p.HasData || p.EventCount != 2 || p.Body.EDRPOU != "35599189" || p.Existing != nil {
		t.Fatalf("preview = %+v", p)
	}
	if n := len(r.crm.posted()); n != 0 {
		t.Fatalf("preview posted %d", n)
	}
	// A site that has no passport still previews, marked not ready.
	p, err = r.sync.Preview(context.Background(), "ke", "2026-12-08")
	if err != nil || p.Ready || p.HasData {
		t.Fatalf("unknown site preview = %+v, %v", p, err)
	}
}

func TestLastClosedDay(t *testing.T) {
	s := NewSyncer(newFakeStore(), kyiv, nil)
	cases := []struct {
		now  time.Time
		want string
	}{
		{time.Date(2026, 12, 10, 0, 14, 0, 0, kyiv), "2026-12-08"},
		{time.Date(2026, 12, 10, 0, 15, 0, 0, kyiv), "2026-12-09"},
		{time.Date(2026, 12, 10, 23, 59, 0, 0, kyiv), "2026-12-09"},
		// UTC clock, Kyiv date.
		{time.Date(2026, 12, 9, 22, 20, 0, 0, time.UTC), "2026-12-09"},
	}
	for _, c := range cases {
		if got := s.lastClosedDay(c.now).Format("2006-01-02"); got != c.want {
			t.Errorf("%v: got %s, want %s", c.now, got, c.want)
		}
	}
}
