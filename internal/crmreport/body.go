package crmreport

import (
	"encoding/json"
	"time"
)

// Body is what the CRM takes: one site's day. ap_events is a string that
// holds a JSON array (the CRM's table column is text), not a nested array;
// a day with readings and no outages is "[]".
type Body struct {
	Date     string `json:"ap_date"`
	EDRPOU   string `json:"ap_edrpou"`
	SenderID string `json:"ap_senderid"`
	Events   string `json:"ap_events"`
}

// wireEvent is one element of the ap_events array.
type wireEvent struct {
	Type string `json:"type"`
	Date string `json:"date"`
}

// eventTimeLayout is the UTC moment of an event, to the second.
const eventTimeLayout = "2006-01-02T15:04:05Z"

// NewBody builds the body of the Kyiv civil day date for site. events must
// be oldest first; their times go out in UTC.
func NewBody(date string, site Site, events []Event) (Body, error) {
	wire := make([]wireEvent, 0, len(events))
	for _, e := range events {
		wire = append(wire, wireEvent{Type: e.Type, Date: e.At.UTC().Format(eventTimeLayout)})
	}
	raw, err := json.Marshal(wire)
	if err != nil {
		return Body{}, err
	}
	return Body{Date: date, EDRPOU: site.EDRPOU, SenderID: site.SenderID, Events: string(raw)}, nil
}

// ParseEvents reads ap_events back: the ledger shows what went out.
func (b Body) ParseEvents() ([]Event, error) {
	var wire []wireEvent
	if err := json.Unmarshal([]byte(b.Events), &wire); err != nil {
		return nil, err
	}
	out := make([]Event, 0, len(wire))
	for _, w := range wire {
		at, err := time.Parse(eventTimeLayout, w.Date)
		if err != nil {
			return nil, err
		}
		out = append(out, Event{Type: w.Type, At: at})
	}
	return out, nil
}
