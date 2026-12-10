package api

import (
	"slices"
	"testing"

	"github.com/nesh/sestelemetry/internal/dispatch"
)

// ems_plan_block_client.md §15.2 п.3–4: a version takes the site's limits
// but those it set for itself; one from before keeps all its own.
func TestMergeCfg(t *testing.T) {
	site := dispatch.Constraints{ReservePct: 20, GridCharge: true, ImportCapKw: 1700, ExportCapKw: kwp(850), StandingReservePct: kwp(30)}
	own := dispatch.Constraints{ReservePct: 40, GridCharge: false, ImportCapKw: 500, ExportCapKw: kwp(200), StandingReservePct: kwp(50)}
	got := mergeCfg(site, own, []string{"export_cap_kw", "reserve_pct"})
	if got.ReservePct != 40 || !got.GridCharge || got.ImportCapKw != 1700 || *got.ExportCapKw != 200 || *got.StandingReservePct != 30 {
		t.Fatalf("merged %+v", got)
	}
	if got := mergeCfg(site, own, nil); got.ReservePct != 20 || *got.ExportCapKw != 850 {
		t.Fatalf("no own limits: %+v", got)
	}
	if cleanOverrides(nil) != nil {
		t.Fatal("a version from before stays nil")
	}
	if c := cleanOverrides(&[]string{"reserve_pct", "nonsense", "reserve_pct"}); !slices.Equal(*c, []string{"reserve_pct"}) {
		t.Fatalf("clean %v", *c)
	}
}
