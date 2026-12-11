package api

import "testing"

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

// In a currency each stage's increment converts at the rate of its own
// date, and the form's flat value at the rate of formDay.
func TestResolveCapexInCurrency(t *testing.T) {
	versions := []TariffScheduleVersion{
		{EffectiveFrom: epochEffectiveFrom, Tariffs: OrgTariffs{CapexUah: 99e6}},
		{EffectiveFrom: "2025-06-20", Tariffs: OrgTariffs{CapexUah: 21e6}},
		{EffectiveFrom: "2026-03-15", Tariffs: OrgTariffs{CapexUah: 31e6}},
	}
	rates := map[string]float64{"2025-06-20": 40, "2026-03-15": 50, "2024-08-01": 38}
	scaleOn := func(day string) float64 { return 1 / rates[day] }
	formDay := func() string { return "2024-08-01" }

	cases := []struct {
		month string
		want  float64
	}{
		{"2025-01", 21e6 / 40},
		{"2025-12", 21e6 / 40},
		{"2026-03", 21e6/40 + 10e6/50},
	}
	for _, c := range cases {
		if got := resolveCapex(versions, 5e6, c.month, scaleOn, formDay); !sameMoney(got, c.want) {
			t.Errorf("%s: capex = %v, want %v", c.month, got, c.want)
		}
	}
	if got := resolveCapex(versions[:1], 5e6, "2026-12", scaleOn, formDay); !sameMoney(got, 5e6/38) {
		t.Errorf("form fallback = %v, want %v", got, 5e6/38)
	}
}

// A month weighs a stage added inside it by the days it stood: 14 days
// of March 2026 on the first stage, 17 on the second.
func TestResolveMonthCapex(t *testing.T) {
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
		if got := resolveMonthCapex(versions, 5e6, c.month, nil, nil); !sameMoney(got, c.want) {
			t.Errorf("%s: capex = %v, want %v", c.month, got, c.want)
		}
	}

	rates := map[string]float64{"2025-06-20": 40, "2026-03-15": 50, "2024-08-01": 38}
	scaleOn := func(day string) float64 { return 1 / rates[day] }
	formDay := func() string { return "2024-08-01" }
	want := (14*(21e6/40) + 17*(21e6/40+10e6/50)) / 31
	if got := resolveMonthCapex(versions, 5e6, "2026-03", scaleOn, formDay); !sameMoney(got, want) {
		t.Errorf("in currency: capex = %v, want %v", got, want)
	}
	if got := resolveMonthCapex(versions[:1], 5e6, "2026-03", scaleOn, formDay); !sameMoney(got, 5e6/38) {
		t.Errorf("form fallback = %v, want %v", got, 5e6/38)
	}
}
