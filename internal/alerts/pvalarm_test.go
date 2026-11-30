package alerts

import (
	"strings"
	"testing"
	"time"
)

func TestBuildPvAlarmMessage(t *testing.T) {
	kyiv, _ := time.LoadLocation("Europe/Kyiv")
	fact, forecast := 40.0, 310.0
	msg := BuildPvAlarmMessage(PvAlarmEvent{
		OrganizationID: "ze", OrganizationName: "ЖЕ",
		Since:  time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC),
		FactKw: &fact, ForecastKw: &forecast,
		Text: "СЕС дає 40 кВт при прогнозі 310 кВт уже 30 хвилин.",
	}, time.Date(2026, 11, 30, 10, 2, 0, 0, time.UTC), kyiv)
	if msg.Subject != "СЕС дає значно менше прогнозу — ЖЕ" {
		t.Fatalf("subject %q", msg.Subject)
	}
	for _, want := range []string{
		"СЕС дає 40 кВт при прогнозі 310 кВт уже 30 хвилин.",
		"Факт: 40 кВт · прогноз: 310 кВт",
		"Тривога з: 30.11.2026 12:00:00",
	} {
		if !strings.Contains(msg.Body, want) {
			t.Errorf("body misses %q:\n%s", want, msg.Body)
		}
	}
}
