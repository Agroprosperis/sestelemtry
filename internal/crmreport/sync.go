package crmreport

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

// Errors the settings page turns into plain words.
var (
	ErrBadDate  = errors.New("дата має бути у форматі РРРР-ММ-ДД")
	ErrOpenDay  = errors.New("доба ще не закінчилась: звіт надсилається за закриті доби")
	ErrNotReady = errors.New("у паспорті об'єкта немає ЄДРПОУ або ідентифікатора відправника")
	// ErrBadAddress is a saved address the client could not call.
	ErrBadAddress = errors.New("адреса CRM у налаштуваннях не годиться")
)

// errNoAnswer ends a pass: the CRM did not answer a POST, and every day
// still to go would wait out its own timeout while the pass holds the lock
// the manual send needs.
var errNoAnswer = errors.New("CRM не відповідає")

// SyncStatus is what the settings page shows about the loop.
type SyncStatus struct {
	Enabled     bool      `json:"enabled"`
	LastAttempt time.Time `json:"last_attempt"`
	LastSuccess time.Time `json:"last_success"`
	LastError   string    `json:"last_error,omitempty"`
}

// Preview is a day's report as it would go out, with what the ledger
// already holds for it.
type Preview struct {
	OrganizationID string
	Date           string
	Site           Site
	// Ready is false while the passport lacks the ЄДРПОУ or the sender id;
	// the body then carries the empty fields as they are.
	Ready       bool
	HasData     bool
	CoveragePct float64
	EventCount  int
	Body        Body
	Existing    *Report

	// Signal is what the day was read from (SignalVoltage, SignalBreakers).
	Signal string
}

// Syncer posts the closed days of every ready site, once an hour and when
// woken (after a save on a settings page). It rereads the settings and the
// passports on every pass, so a save takes effect without a restart.
type Syncer struct {
	store      Store
	loc        *time.Location
	log        *slog.Logger
	httpClient *http.Client
	every      time.Duration
	now        func() time.Time
	wake       chan struct{}

	// pass serializes the loop and the manual sends.
	pass sync.Mutex

	mu         sync.Mutex
	status     SyncStatus
	idleLogged bool
}

// NewSyncer builds a sync over store; days are civil days in loc.
func NewSyncer(store Store, loc *time.Location, log *slog.Logger) *Syncer {
	if log == nil {
		log = slog.Default()
	}
	return &Syncer{
		store: store,
		loc:   loc,
		log:   log,
		every: time.Hour,
		now:   time.Now,
		wake:  make(chan struct{}, 1),
	}
}

// Wake asks the loop for a pass now instead of at the next tick.
func (s *Syncer) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Status reports the last pass.
func (s *Syncer) Status() SyncStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

// Run syncs at start, then every hour or when woken, until ctx ends.
func (s *Syncer) Run(ctx context.Context) {
	for {
		if err := s.SyncOnce(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("crm_outages_sync_failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-time.After(s.every):
		}
	}
}

// SyncOnce runs one pass. It returns nil while the integration is off:
// there is nothing to do until a save wakes the loop. A site or a day
// that failed to send is in the ledger and in the status; the error is
// for what stopped the pass itself.
func (s *Syncer) SyncOnce(ctx context.Context) error {
	s.pass.Lock()
	defer s.pass.Unlock()

	settings, saved, err := s.store.Settings(ctx)
	if err != nil {
		return err
	}
	enabled := saved && settings.Enabled
	s.mu.Lock()
	announce := !enabled && !s.idleLogged
	s.idleLogged = !enabled
	s.status.Enabled = enabled
	s.mu.Unlock()
	if !enabled {
		if announce {
			s.log.Info("crm_outages_not_enabled", "hint", "switch the integration on at the «Звіти відключень у CRM» page")
		}
		return nil
	}
	attempt := s.now()
	if err := settings.Validate(); err != nil {
		s.mark(attempt, err.Error())
		return err
	}
	sites, err := s.store.Sites(ctx)
	if err != nil {
		s.mark(attempt, err.Error())
		return err
	}
	client := NewClient(settings, s.httpClient)

	var issue string
	var firstErr error
	for _, site := range sites {
		if !site.Ready() {
			continue
		}
		problem, err := s.syncSite(ctx, client, site, attempt)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, errNoAnswer) {
			// The days still to go would only wait out their own timeouts.
			if issue == "" {
				issue = problem
			}
			break
		}
		if err != nil {
			s.log.Warn("crm_outages_site_failed", "organization_id", site.OrganizationID, "err", err)
			if firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", site.OrganizationID, err)
			}
		}
		if issue == "" {
			issue = problem
		}
	}
	if firstErr != nil && issue == "" {
		issue = firstErr.Error()
	}
	s.mark(attempt, issue)
	return firstErr
}

// syncSite posts the site's closed days of the lookback window. problem
// is the first day the CRM did not take, worded for the status.
func (s *Syncer) syncSite(ctx context.Context, client *Client, site Site, now time.Time) (problem string, err error) {
	first, ok, err := s.store.FirstGridSample(ctx, site.OrganizationID, site.Signal())
	if err != nil {
		return "", err
	}
	if !ok {
		return "", nil
	}
	local := first.In(s.loc)
	firstDay := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, s.loc)

	last := s.lastClosedDay(now)
	for i := LookbackDays - 1; i >= 0; i-- {
		day := last.AddDate(0, 0, -i)
		if day.Before(firstDay) {
			continue
		}
		rep, err := s.processDay(ctx, client, site, day, false)
		if err != nil {
			return problem, err
		}
		if problem == "" && (rep.Status == StatusFailed || rep.Status == StatusRejected) {
			problem = fmt.Sprintf("%s %s: %s", site.OrganizationID, rep.Date, reportProblem(rep))
		}
		if rep.Status == StatusFailed && rep.HTTPStatus == 0 {
			// Posted just now and got no answer at all (a failed day is
			// always posted again, never taken from the ledger).
			return problem, errNoAnswer
		}
	}
	return problem, nil
}

func reportProblem(r Report) string {
	msg := r.ErrorMessage
	if r.ErrorCode != "" {
		msg = r.ErrorCode + " " + msg
	}
	if msg == "" {
		msg = string(r.Status)
	}
	return msg
}

// lastClosedDay is the latest civil day the sync reports: yesterday, once
// CloseDelay has passed since midnight, else the day before.
func (s *Syncer) lastClosedDay(now time.Time) time.Time {
	n := now.In(s.loc)
	today := time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, s.loc)
	if n.Sub(today) >= CloseDelay {
		return today.AddDate(0, 0, -1)
	}
	return today.AddDate(0, 0, -2)
}

// dayBounds is the Kyiv day beginning at its midnight.
func (s *Syncer) dayBounds(date string) (from, to time.Time, err error) {
	d, err := time.ParseInLocation("2006-01-02", date, s.loc)
	if err != nil || d.Format("2006-01-02") != date {
		return time.Time{}, time.Time{}, ErrBadDate
	}
	return d, d.AddDate(0, 0, 1), nil
}

// detect reads the readings a day needs and finds its changes.
func (s *Syncer) detect(ctx context.Context, organizationID string, sig Signal, from, to time.Time) (Detection, error) {
	lead := from.Add(-LeadIn)
	var samples []Sample
	base, ok, err := s.store.GridBaseline(ctx, organizationID, sig, lead, from.Add(-24*time.Hour))
	if err != nil {
		return Detection{}, err
	}
	if ok {
		samples = append(samples, base)
	}
	rest, err := s.store.GridSamples(ctx, organizationID, sig, lead, to.Add(Lookahead))
	if err != nil {
		return Detection{}, err
	}
	samples = append(samples, rest...)
	return Detect(samples, from, to), nil
}

// settled reports whether a day needs no new look: it was computed after
// its late readings could have come, did not fail, and still describes
// the passport.
func settled(r Report, site Site, dayEnd time.Time) bool {
	if r.Status == StatusFailed || r.Signal != site.Signal().Name() {
		return false
	}
	if r.CheckedAt.Before(dayEnd.Add(SettleAfter)) {
		return false
	}
	if r.Status == StatusNoData {
		return true
	}
	return r.Payload != nil && r.Payload.EDRPOU == site.EDRPOU && r.Payload.SenderID == site.SenderID
}

// processDay brings one day of one site up to date and returns what the
// ledger then holds. force posts even a body the CRM already took or
// refused. An error is only for what is not the CRM's answer.
func (s *Syncer) processDay(ctx context.Context, client *Client, site Site, day time.Time, force bool) (Report, error) {
	date := day.Format("2006-01-02")
	end := day.AddDate(0, 0, 1)
	now := s.now()

	existing, have, err := s.store.Report(ctx, site.OrganizationID, date)
	if err != nil {
		return Report{}, err
	}
	if !force && have && settled(existing, site, end) {
		return existing, nil
	}

	sig := site.Signal()
	det, err := s.detect(ctx, site.OrganizationID, sig, day, end)
	if err != nil {
		return Report{}, err
	}
	rep := Report{
		OrganizationID: site.OrganizationID,
		Date:           date,
		CheckedAt:      now,
		CoveragePct:    det.CoveragePct,
		EventCount:     len(det.Events),
		Signal:         sig.Name(),
	}
	if !det.HasData {
		if have && existing.Status == StatusSent {
			// Readings do not vanish; keep what the CRM was told.
			return existing, nil
		}
		rep.Status = StatusNoData
		return rep, s.store.SaveReport(ctx, rep)
	}
	body, err := NewBody(date, site, det.Events)
	if err != nil {
		return Report{}, err
	}
	rep.Payload = &body

	if !force && have && existing.Payload != nil && *existing.Payload == body &&
		(existing.Status == StatusSent || existing.Status == StatusRejected) {
		// The CRM already took or refused exactly this.
		existing.CheckedAt = now
		existing.CoveragePct = det.CoveragePct
		existing.Signal = sig.Name()
		return existing, s.store.SaveReport(ctx, existing)
	}

	res := client.Send(ctx, body)
	if ctx.Err() != nil {
		return Report{}, ctx.Err()
	}
	rep.Status = res.Status
	rep.HTTPStatus = res.HTTPStatus
	rep.ErrorCode = res.ErrorCode
	rep.ErrorMessage = res.ErrorMessage
	rep.AttemptedAt = now
	if res.Status == StatusSent {
		t := now
		rep.SentAt = &t
	}
	s.log.Info("crm_outages_report",
		"organization_id", site.OrganizationID,
		"date", date,
		"status", string(res.Status),
		"http_status", res.HTTPStatus,
		"events", rep.EventCount,
		"coverage_pct", rep.CoveragePct,
		"signal", rep.Signal,
		"error_code", res.ErrorCode,
	)
	return rep, s.store.SaveReport(ctx, rep)
}

// Preview computes a day's report for the settings page without posting
// anything.
func (s *Syncer) Preview(ctx context.Context, organizationID, date string) (Preview, error) {
	from, to, err := s.dayBounds(date)
	if err != nil {
		return Preview{}, err
	}
	site, _, err := s.store.Site(ctx, organizationID)
	if err != nil {
		return Preview{}, err
	}
	site.OrganizationID = organizationID
	det, err := s.detect(ctx, organizationID, site.Signal(), from, to)
	if err != nil {
		return Preview{}, err
	}
	out := Preview{
		OrganizationID: organizationID,
		Date:           date,
		Site:           site,
		Ready:          site.Ready(),
		Signal:         site.Signal().Name(),
		HasData:        det.HasData,
		CoveragePct:    det.CoveragePct,
		EventCount:     len(det.Events),
	}
	if det.HasData {
		if out.Body, err = NewBody(date, site, det.Events); err != nil {
			return Preview{}, err
		}
	}
	if r, ok, err := s.store.Report(ctx, organizationID, date); err != nil {
		return Preview{}, err
	} else if ok {
		out.Existing = &r
	}
	return out, nil
}

// SendDay posts one closed day of one site now, whether or not the CRM
// already took the same body and whether or not the integration is
// switched on: the page uses it to try the integration before it is.
func (s *Syncer) SendDay(ctx context.Context, organizationID, date string) (Report, error) {
	s.pass.Lock()
	defer s.pass.Unlock()

	day, _, err := s.dayBounds(date)
	if err != nil {
		return Report{}, err
	}
	n := s.now().In(s.loc)
	if !day.Before(time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, s.loc)) {
		return Report{}, ErrOpenDay
	}
	site, ok, err := s.store.Site(ctx, organizationID)
	if err != nil {
		return Report{}, err
	}
	if !ok || !site.Ready() {
		return Report{}, ErrNotReady
	}
	settings, _, err := s.store.Settings(ctx)
	if err != nil {
		return Report{}, err
	}
	if err := settings.Validate(); err != nil {
		return Report{}, fmt.Errorf("%w: %v", ErrBadAddress, err)
	}
	return s.processDay(ctx, NewClient(settings, s.httpClient), site, day, true)
}

func (s *Syncer) mark(attempt time.Time, issue string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status.LastAttempt = attempt
	s.status.LastError = issue
	if issue == "" {
		s.status.LastSuccess = attempt
	}
}
