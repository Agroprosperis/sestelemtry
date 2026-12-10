package api

import (
	"testing"
	"time"

	"github.com/nesh/sestelemetry/internal/storage"
)

// ems_plan_block_client.md §15.3 «Як перевірити»: ЖЕ 09.12.2026 by the
// IoT2050's log — grid till 10:00, dead 10:00–10:03, island to 11:44, dead
// to 11:49, island to 12:03, grid to 17:53, dead to 17:58, island on.
func TestSupplySpans(t *testing.T) {
	kyiv, _ := time.LoadLocation("Europe/Kyiv")
	at := func(hm string) time.Time {
		v, _ := time.ParseInLocation("2006-01-02 15:04", "2026-12-09 "+hm, kyiv)
		return v
	}
	ch := func(hm, to string) storage.SupplyChange { return storage.SupplyChange{Time: at(hm), To: to} }
	got := supplySpans(at("00:00"), at("19:00"), "grid", []storage.SupplyChange{
		ch("10:00", "blackout"), ch("10:03", "island"), ch("11:44", "blackout"), ch("11:49", "island"),
		ch("12:03", "grid"), ch("17:53", "blackout"), ch("17:58", "island"),
	})
	want := []struct{ from, to, mode string }{
		{"00:00", "10:00", "grid"}, {"10:00", "10:03", "blackout"}, {"10:03", "11:44", "island"}, {"11:44", "11:49", "blackout"},
		{"11:49", "12:03", "island"}, {"12:03", "17:53", "grid"}, {"17:53", "17:58", "blackout"}, {"17:58", "19:00", "island"},
	}
	if len(got) != len(want) {
		t.Fatalf("spans %+v", got)
	}
	for i, w := range want {
		if !got[i].From.Equal(at(w.from)) || !got[i].To.Equal(at(w.to)) || got[i].Mode != w.mode {
			t.Fatalf("span %d: %+v, want %+v", i, got[i], w)
		}
	}
	// Unknown before the first change: no span for it; the same mode twice is one span.
	got = supplySpans(at("00:00"), at("12:00"), "", []storage.SupplyChange{ch("10:00", "grid"), ch("11:00", "grid")})
	if len(got) != 1 || !got[0].From.Equal(at("10:00")) || !got[0].To.Equal(at("12:00")) {
		t.Fatalf("from the first change: %+v", got)
	}
}
