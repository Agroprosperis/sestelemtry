package alerts

import (
	"fmt"
	"strings"
	"time"
)

// PvAlarmEvent is one raised «СЕС дає значно менше прогнозу»
// (ems_pv_underperformance_alarm.md). Only the raise is mailed; the
// clear goes to the journal.
type PvAlarmEvent struct {
	OrganizationID   string
	OrganizationName string
	Since            time.Time
	FactKw           *float64
	ForecastKw       *float64
	Text             string
}

// BuildPvAlarmMessage renders one raised alarm into an email.
func BuildPvAlarmMessage(e PvAlarmEvent, now time.Time, loc *time.Location) Message {
	if loc == nil {
		loc = time.Local
	}
	name := e.OrganizationName
	if name == "" {
		name = e.OrganizationID
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s: СЕС дає значно менше прогнозу.\n\n", name)
	if e.Text != "" {
		fmt.Fprintf(&b, "%s\n\n", e.Text)
	}
	if e.FactKw != nil && e.ForecastKw != nil {
		fmt.Fprintf(&b, "Факт: %.0f кВт · прогноз: %.0f кВт\n", *e.FactKw, *e.ForecastKw)
	}
	fmt.Fprintf(&b, "Тривога з: %s\n", e.Since.In(loc).Format(timestampLayout))
	b.WriteString("Порада «Без мережі» до зняття тривоги рахує сонце не більше, ніж СЕС дає зараз.\n")
	fmt.Fprintf(&b, "Перевірено: %s\n", now.In(loc).Format(timestampLayout))
	return Message{Subject: "СЕС дає значно менше прогнозу — " + name, Body: b.String()}
}
