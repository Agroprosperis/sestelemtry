// Package crmreport sends the daily grid-outage report of every elevator
// to the Agroprosperis CRM. The events are the moments an elevator's
// mains breakers opened and closed again, read from the Encombi
// controller's telemetry; the CRM takes one report per site and Kyiv
// day. The integration is switched on, pointed at the CRM and given each
// site's ЄДРПОУ and sender id in the settings pages, not in YAML.
package crmreport

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

// DefaultURL is the CRM endpoint; an empty address in the settings stands
// for it. It takes no authorization inside the Agroprosperis network.
const DefaultURL = "https://crm-api.agroprosperis.com/api/v1/crm/ap_outagereports"

// GridMetric is the telemetry key the grid is read from: the Encombi's
// mains breakers, a bit field that is above zero while the grid is
// connected (the rule energyflow.SupplyModeOf applies).
const GridMetric = "grid_breakers_on_bits"

// VoltageMetric is the Encombi's raw digital inputs, among them the
// voltage relays of the incomers (РН1, РН2): the grid of the oblenergo is
// there while one of them is on, whatever the breakers do — an island may
// go on with the grid back on an incomer.
const VoltageMetric = "encombi_di_bits"

// Signal is what a site's grid is read from: the incomers' voltage relays
// (Mask > 0, the bits of encombi_di_bits) or the mains breakers.
type Signal struct {
	Metric string
	Mask   int
}

// Signal names are kept in the ledger.
const (
	SignalVoltage  = "voltage"
	SignalBreakers = "breakers"
)

// On says whether a reading has the grid.
func (g Signal) On(v float64) bool {
	if g.Mask > 0 {
		return int64(v)&int64(g.Mask) != 0
	}
	return v > 0
}

// Name is the signal in the ledger's words.
func (g Signal) Name() string {
	if g.Mask > 0 {
		return SignalVoltage
	}
	return SignalBreakers
}

// MaxVoltageMask bounds a site's mask: the 16 inputs of the IO module.
const MaxVoltageMask = 0xFFFF

// Event types of the CRM's ap_events.
const (
	PowerOff = "powerOff"
	PowerOn  = "powerOn"
)

// Thresholds of the detector and the sync. They are constants, not
// settings: the CRM report must read the same everywhere.
const (
	// Debounce is how long a new grid state must hold to count (about six
	// 5-second polls of the Encombi).
	Debounce = 30 * time.Second
	// MaxGap is the longest silence of the telemetry that still counts as
	// a continuous reading; a longer one is a pause, not an outage.
	MaxGap = 2 * time.Minute
	// LeadIn is how far before the day the walk starts, so a state flip
	// near midnight is confirmed once, by the day it belongs to.
	LeadIn = time.Hour
	// Lookahead is how far past the day's end the readings are read, to
	// confirm a state flip in its last seconds.
	Lookahead = Debounce + MaxGap
	// CloseDelay is how long after Kyiv midnight a day stays open: room
	// for the debounce and for a late write of the collector.
	CloseDelay = 15 * time.Minute
	// LookbackDays is how many closed days every pass looks at.
	LookbackDays = 7
	// SettleAfter is how long after its end a day is still recomputed, to
	// notice readings that arrived late.
	SettleAfter = 24 * time.Hour
	// MaxSenderIDLen is the CRM's limit of ap_senderid.
	MaxSenderIDLen = 100
)

// Settings are the integration's switch and address, one row for all
// sites.
type Settings struct {
	Enabled bool   `json:"enabled"`
	URL     string `json:"url"`
	// Origin is sent as the Origin header when set: the CRM's gateway
	// refuses a request without one, and one outside its allow-list.
	Origin string `json:"origin"`
}

// Normalize trims what a paste tends to carry along.
func (s *Settings) Normalize() {
	s.URL = strings.TrimSpace(s.URL)
	s.Origin = strings.TrimRight(strings.TrimSpace(s.Origin), "/")
}

// Validate refuses an address the client could not call and an Origin
// that is not one (scheme and host, no path).
func (s Settings) Validate() error {
	if s.URL != "" {
		u, err := url.Parse(s.URL)
		if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
			return errors.New("адреса CRM має бути повною адресою http(s)://…")
		}
	}
	if s.Origin != "" {
		u, err := url.Parse(s.Origin)
		if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") ||
			u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
			return errors.New("Origin — це схема й адреса без шляху, наприклад https://sestelemetry.agroprosperis.com")
		}
	}
	return nil
}

// Endpoint is the address reports are posted to.
func (s Settings) Endpoint() string {
	if s.URL == "" {
		return DefaultURL
	}
	return s.URL
}

// Site is one elevator's passport for the CRM: the legal entity it reports
// for and who the CRM should take the sender to be.
type Site struct {
	OrganizationID string    `json:"organization_id"`
	EDRPOU         string    `json:"edrpou"`
	SenderID       string    `json:"sender_id"`
	UpdatedAt      time.Time `json:"-"`

	// GridVoltageMask: the bits of encombi_di_bits that are the incomers'
	// voltage relays (ЖЕ, АБ: 0xC0 = РН1 | РН2); 0 reads the breakers.
	GridVoltageMask int `json:"grid_voltage_mask"`
}

// Signal is what the site's grid is read from.
func (s Site) Signal() Signal {
	if s.GridVoltageMask > 0 {
		return Signal{Metric: VoltageMetric, Mask: s.GridVoltageMask}
	}
	return Signal{Metric: GridMetric}
}

// Normalize trims what a paste tends to carry along.
func (s *Site) Normalize() {
	s.EDRPOU = strings.TrimSpace(s.EDRPOU)
	s.SenderID = strings.TrimSpace(s.SenderID)
}

// Validate checks the fields as typed. Empty is allowed: clearing a field
// takes the site off the reports.
func (s Site) Validate() error {
	if s.EDRPOU != "" {
		if n := len(s.EDRPOU); n != 8 && n != 10 {
			return errors.New("ЄДРПОУ — 8 цифр (для ФОП — 10)")
		}
		for _, r := range s.EDRPOU {
			if r < '0' || r > '9' {
				return errors.New("ЄДРПОУ складається лише з цифр")
			}
		}
	}
	if s.GridVoltageMask < 0 || s.GridVoltageMask > MaxVoltageMask {
		return fmt.Errorf("біти напруги вводів — від 0 до 0x%X", MaxVoltageMask)
	}
	if n := utf8.RuneCountInString(s.SenderID); n > MaxSenderIDLen {
		return fmt.Errorf("ідентифікатор відправника — не довше %d символів, зараз %d", MaxSenderIDLen, n)
	}
	return nil
}

// Ready reports whether the site has both fields a report needs.
func (s Site) Ready() bool {
	return s.EDRPOU != "" && s.SenderID != ""
}

// SeedSites are the passports a fresh database starts with: the ЄДРПОУ of
// each elevator's legal entity and a sender id that names this system and
// the site. The CRM takes any string up to 100 characters; the purpose
// is to tell the author of the data. Дубовʼязівський is one legal entity
// with two sites, told apart by their sender ids.
var SeedSites = []Site{
	{OrganizationID: "ab", EDRPOU: "35599189", SenderID: "sestelemetry-ab", GridVoltageMask: 0xC0},
	{OrganizationID: "ze", EDRPOU: "38328468", SenderID: "sestelemetry-ze", GridVoltageMask: 0xC0},
	{OrganizationID: "ke", EDRPOU: "36744485", SenderID: "sestelemetry-ke"},
	{OrganizationID: "pe", EDRPOU: "35882888", SenderID: "sestelemetry-pe"},
	{OrganizationID: "pde", EDRPOU: "35291996", SenderID: "sestelemetry-pde"},
	{OrganizationID: "sm", EDRPOU: "34709632", SenderID: "sestelemetry-sm"},
	{OrganizationID: "de", EDRPOU: "34072570", SenderID: "sestelemetry-de"},
	{OrganizationID: "de1", EDRPOU: "34072570", SenderID: "sestelemetry-de1"},
}

// ReportStatus is how a day's report stands.
type ReportStatus string

const (
	// StatusSent: the CRM took the report (any 2xx).
	StatusSent ReportStatus = "sent"
	// StatusFailed: the report did not get there (no connection, timeout,
	// 5xx); the next pass tries again.
	StatusFailed ReportStatus = "failed"
	// StatusRejected: the CRM refused the report (4xx); the same body
	// would be refused again, so it is not retried until it changes.
	StatusRejected ReportStatus = "rejected"
	// StatusNoData: the day has no reading at all, so there is nothing to
	// report ("no outages" would be a claim without evidence).
	StatusNoData ReportStatus = "no_data"
)

// Report is one site's day in the ledger.
type Report struct {
	OrganizationID string
	// Date is the Kyiv civil day, YYYY-MM-DD.
	Date         string
	Status       ReportStatus
	EventCount   int
	CoveragePct  float64
	HTTPStatus   int
	ErrorCode    string
	ErrorMessage string
	// Payload is the exact body that went (or would have gone) out; nil for
	// a day without data.
	Payload *Body
	// CheckedAt is when the day was last computed, AttemptedAt when it was
	// last posted, SentAt when the CRM last took it.
	CheckedAt   time.Time
	AttemptedAt time.Time
	SentAt      *time.Time

	// Signal is what the day was read from (SignalVoltage, SignalBreakers).
	Signal string
}

// Sample is one reading of the grid.
type Sample struct {
	Time   time.Time
	GridOn bool
}

// Store is the Postgres side of the reports.
type Store interface {
	Settings(ctx context.Context) (Settings, bool, error)
	Sites(ctx context.Context) ([]Site, error)
	Site(ctx context.Context, organizationID string) (Site, bool, error)
	Report(ctx context.Context, organizationID, date string) (Report, bool, error)
	SaveReport(ctx context.Context, r Report) error
	// GridSamples are the readings of sig in [from, to), oldest first.
	GridSamples(ctx context.Context, organizationID string, sig Signal, from, to time.Time) ([]Sample, error)
	// GridBaseline is the last reading of sig in [notBefore, before).
	GridBaseline(ctx context.Context, organizationID string, sig Signal, before, notBefore time.Time) (Sample, bool, error)
	// FirstGridSample is the time of the site's first reading of sig ever.
	FirstGridSample(ctx context.Context, organizationID string, sig Signal) (time.Time, bool, error)
}
