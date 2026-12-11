package api

import (
	"testing"
	"time"

	"github.com/nesh/sestelemetry/internal/economics"
	"github.com/nesh/sestelemetry/internal/fxrates"
)

func TestResolveCapexUah(t *testing.T) {
	versions := []TariffScheduleVersion{
		{EffectiveFrom: epochEffectiveFrom, Tariffs: OrgTariffs{CapexUah: 99e6}},
		{EffectiveFrom: "2025-06-01", Tariffs: OrgTariffs{CapexUah: 0}},
		{EffectiveFrom: "2025-06-20", Tariffs: OrgTariffs{CapexUah: 21e6}},
		{EffectiveFrom: "2026-03-15", Tariffs: OrgTariffs{CapexUah: 31e6}},
	}
	cases := []struct {
		month string
		want  float64
	}{
		{"2025-01", 21e6}, // before the first stage: the first stage's capital
		{"2025-12", 21e6},
		{"2026-03", 31e6}, // a stage mid-month counts for the whole month
		{"2026-12", 31e6},
	}
	for _, c := range cases {
		if got := resolveCapexUah(versions, 5e6, c.month); got != c.want {
			t.Errorf("%s: capex = %v, want %v", c.month, got, c.want)
		}
	}
	// Without a dated stage the tariff form's value stands.
	if got := resolveCapexUah(versions[:2], 5e6, "2026-12"); got != 5e6 {
		t.Errorf("form fallback = %v", got)
	}
	if got := resolveCapexUah(nil, 0, "2026-12"); got != 0 {
		t.Errorf("no capex = %v", got)
	}
}

// A month weighs a stage added inside it by the days it stood: 14 days
// of March 2026 on the first stage, 17 on the second.
func TestResolveMonthCapexUah(t *testing.T) {
	versions := []TariffScheduleVersion{
		{EffectiveFrom: epochEffectiveFrom, Tariffs: OrgTariffs{CapexUah: 99e6}},
		{EffectiveFrom: "2025-06-20", Tariffs: OrgTariffs{CapexUah: 21e6}},
		{EffectiveFrom: "2026-03-15", Tariffs: OrgTariffs{CapexUah: 31e6}},
	}
	cases := []struct {
		month string
		want  float64
	}{
		{"2025-06", 21e6}, // the first stage stands back to the 1st
		{"2026-02", 21e6},
		{"2026-03", (14*21e6 + 17*31e6) / 31},
		{"2026-04", 31e6},
	}
	for _, c := range cases {
		if got := resolveMonthCapexUah(versions, 5e6, c.month); !sameMoney(got, c.want) {
			t.Errorf("%s: capex = %v, want %v", c.month, got, c.want)
		}
	}
	if got := resolveMonthCapexUah(versions[:1], 5e6, "2026-03"); got != 5e6 {
		t.Errorf("form fallback = %v", got)
	}
}

// CAPEX in a currency converts at the period's EBITDA rate; an object
// with no EBITDA to weigh takes the rate of the period's last day.
func TestCapexInView(t *testing.T) {
	view := fxView{
		currency: "USD",
		table:    fxrates.NewTable(map[string]float64{"2025-06-20": 40, "2026-03-31": 50}),
		loc:      time.UTC,
	}
	if got := capexInView(31e6, economics.EbitdaWeights{}, fxView{}, "2026-03"); got != 31e6 {
		t.Errorf("UAH view = %v, want 31e6", got)
	}
	if got := capexInView(31e6, economics.EbitdaWeights{}, view, "2026-03"); !sameMoney(got, 31e6/50) {
		t.Errorf("no EBITDA = %v, want %v", got, 31e6/50)
	}
	if got := capexInView(0, economics.EbitdaWeights{}, view, "2026-03"); got != 0 {
		t.Errorf("no capex = %v", got)
	}
}
