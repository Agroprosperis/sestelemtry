package crmreport

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestNewBodyEventsAreAnEscapedStringInUTC(t *testing.T) {
	site := Site{OrganizationID: "ab", EDRPOU: "35599189", SenderID: "sestelemetry-ab"}
	// 12:01 Kyiv in December is 10:01 UTC.
	events := []Event{
		{Type: PowerOff, At: time.Date(2026, 12, 8, 12, 1, 0, 0, kyiv)},
		{Type: PowerOn, At: time.Date(2026, 12, 8, 14, 3, 0, 0, kyiv)},
	}
	b, err := NewBody("2026-12-08", site, events)
	if err != nil {
		t.Fatal(err)
	}
	wantEvents := `[{"type":"powerOff","date":"2026-12-08T10:01:00Z"},{"type":"powerOn","date":"2026-12-08T12:03:00Z"}]`
	if b.Events != wantEvents {
		t.Fatalf("ap_events = %s", b.Events)
	}

	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["ap_date"] != "2026-12-08" || doc["ap_edrpou"] != "35599189" || doc["ap_senderid"] != "sestelemetry-ab" {
		t.Fatalf("doc = %v", doc)
	}
	if s, ok := doc["ap_events"].(string); !ok || s != wantEvents {
		t.Fatalf("ap_events must be a string holding the array, got %T %v", doc["ap_events"], doc["ap_events"])
	}
	if !strings.Contains(string(raw), `\"type\":\"powerOff\"`) {
		t.Fatalf("the array must be escaped inside the string: %s", raw)
	}
}

func TestNewBodyWithoutEventsIsAnEmptyArrayString(t *testing.T) {
	b, err := NewBody("2026-12-08", Site{EDRPOU: "35599189", SenderID: "x"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if b.Events != "[]" {
		t.Fatalf("ap_events = %q, want \"[]\"", b.Events)
	}
}

func TestBodyParseEventsRoundTrip(t *testing.T) {
	in := []Event{{Type: PowerOff, At: time.Date(2026, 12, 8, 10, 1, 0, 0, time.UTC)}}
	b, _ := NewBody("2026-12-08", Site{}, in)
	out, err := b.ParseEvents()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(out, in) {
		t.Fatalf("got %v, want %v", out, in)
	}
}

func TestSiteValidate(t *testing.T) {
	long := strings.Repeat("я", MaxSenderIDLen+1)
	cases := []struct {
		name string
		site Site
		ok   bool
	}{
		{"both empty clears the passport", Site{}, true},
		{"8 digits", Site{EDRPOU: "35599189", SenderID: "a"}, true},
		{"10 digits", Site{EDRPOU: "1234567890", SenderID: "a"}, true},
		{"7 digits", Site{EDRPOU: "3559918"}, false},
		{"letters", Site{EDRPOU: "3559918a"}, false},
		{"100 characters", Site{EDRPOU: "35599189", SenderID: strings.Repeat("я", MaxSenderIDLen)}, true},
		{"101 characters", Site{EDRPOU: "35599189", SenderID: long}, false},
	}
	for _, c := range cases {
		if err := c.site.Validate(); (err == nil) != c.ok {
			t.Errorf("%s: err = %v", c.name, err)
		}
	}
}

func TestSiteReadyNeedsBothFields(t *testing.T) {
	if (Site{EDRPOU: "35599189"}).Ready() || (Site{SenderID: "x"}).Ready() || !(Site{EDRPOU: "35599189", SenderID: "x"}).Ready() {
		t.Fatal("Ready must need both the ЄДРПОУ and the sender id")
	}
}

func TestSeedSitesAreValidAndReady(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range SeedSites {
		if err := s.Validate(); err != nil || !s.Ready() {
			t.Errorf("seed %s: ready %v err %v", s.OrganizationID, s.Ready(), err)
		}
		if seen[s.OrganizationID] {
			t.Errorf("seed %s twice", s.OrganizationID)
		}
		seen[s.OrganizationID] = true
	}
}

func TestSettingsValidate(t *testing.T) {
	for url, ok := range map[string]bool{
		"":                        true,
		"https://crm.example/api": true,
		"http://10.0.0.1:8080/x":  true,
		"ftp://crm.example":       false,
		"crm.example/api":         false,
		"https://":                false,
	} {
		if err := (Settings{URL: url}).Validate(); (err == nil) != ok {
			t.Errorf("%q: err = %v", url, err)
		}
	}
	if got := (Settings{}).Endpoint(); got != DefaultURL {
		t.Errorf("empty endpoint = %q", got)
	}
}

func TestSettingsOrigin(t *testing.T) {
	for origin, ok := range map[string]bool{
		"":                                       true,
		"https://sestelemetry.agroprosperis.com": true,
		"http://10.201.50.10:8080":               true,
		"https://sestelemetry.agroprosperis.com/x": false,
		"sestelemetry.agroprosperis.com":           false,
		"null":                                     false,
		"https://a.example?x=1":                    false,
	} {
		if err := (Settings{Origin: origin}).Validate(); (err == nil) != ok {
			t.Errorf("%q: err = %v", origin, err)
		}
	}
	// A pasted trailing slash is not part of an Origin.
	s := Settings{Origin: "  https://sestelemetry.agroprosperis.com/ "}
	s.Normalize()
	if s.Origin != "https://sestelemetry.agroprosperis.com" || s.Validate() != nil {
		t.Errorf("normalized = %q", s.Origin)
	}
}
