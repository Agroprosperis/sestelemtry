package crmreport

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"
)

// ЖЕ's inputs (ze_encombi_di_io_map.md): РН1 0x40, РН2 0x80 are the
// oblenergo's voltage on the incomers whatever the breakers do.
func TestSignalOn(t *testing.T) {
	v := Signal{Metric: VoltageMetric, Mask: 0xC0}
	for raw, want := range map[float64]bool{0x20c: false, 0x2cc: true, 0x1ce: true, 0x14e: true, 0x10c: false} {
		if got := v.On(raw); got != want {
			t.Errorf("voltage 0x%x: %v, want %v", int(raw), got, want)
		}
	}
	b := Signal{Metric: GridMetric}
	if b.On(0) || !b.On(1) || !b.On(2) || b.Name() != SignalBreakers || v.Name() != SignalVoltage {
		t.Fatal("breakers")
	}
	if (Site{GridVoltageMask: 0xC0}).Signal() != v || (Site{}).Signal() != b {
		t.Fatal("site signal")
	}
}

func TestVoltageMaskValidated(t *testing.T) {
	for mask, ok := range map[int]bool{0: true, 0xC0: true, 0xFFFF: true, -1: false, 0x10000: false} {
		if err := (Site{GridVoltageMask: mask}).Validate(); (err == nil) != ok {
			t.Errorf("mask 0x%x: %v", mask, err)
		}
	}
}

// The island 08.12 under ЖЕ's inputs: no grid till 10:00 (0x20c), the
// oblenergo's voltage back on both incomers at 10:00 while the island goes
// on (0x2cc), the incomer closed at 12:00 (0x1ce). By the voltage the CRM is
// told powerOn at 10:00; by the breakers, at 12:00.
func TestPowerOnByTheIncomersVoltage(t *testing.T) {
	store := newFakeStore()
	d := func(h, m int) time.Time { return time.Date(2026, 12, 8, h, m, 0, 0, kyiv) }
	var di, brk []rawSample
	for at := d(0, 0).Add(-2 * time.Hour); at.Before(d(0, 0).Add(26 * time.Hour)); at = at.Add(5 * time.Second) {
		switch {
		case at.Before(d(10, 0)):
			di, brk = append(di, rawSample{at, 0x20c}), append(brk, rawSample{at, 0})
		case at.Before(d(12, 0)):
			di, brk = append(di, rawSample{at, 0x2cc}), append(brk, rawSample{at, 0})
		default:
			di, brk = append(di, rawSample{at, 0x1ce}), append(brk, rawSample{at, 1})
		}
	}
	store.raw = map[string]map[string][]rawSample{"ze": {VoltageMetric: di, GridMetric: brk}}
	sync := NewSyncer(store, kyiv, slog.New(slog.NewTextHandler(io.Discard, nil)))

	on := func(mask int) (string, []Event) {
		store.sites["ze"] = Site{OrganizationID: "ze", EDRPOU: "38328468", SenderID: "sestelemetry-ze", GridVoltageMask: mask}
		p, err := sync.Preview(context.Background(), "ze", "2026-12-08")
		if err != nil {
			t.Fatal(err)
		}
		evs, err := p.Body.ParseEvents()
		if err != nil {
			t.Fatal(err)
		}
		return p.Signal, evs
	}
	sig, evs := on(0xC0)
	if sig != SignalVoltage || len(evs) != 1 || evs[0].Type != PowerOn || !evs[0].At.Equal(d(10, 0)) {
		t.Fatalf("by the voltage: %s %+v", sig, evs)
	}
	sig, evs = on(0)
	if sig != SignalBreakers || len(evs) != 1 || evs[0].Type != PowerOn || !evs[0].At.Equal(d(12, 0)) {
		t.Fatalf("by the breakers: %s %+v", sig, evs)
	}
}

// A day the ledger read from the breakers is read again once the site's
// mask is set: the CRM gets the voltage's times.
func TestMaskChangeRecomputesTheDay(t *testing.T) {
	r := newRig(t)
	r.pass(t)
	before := len(r.crm.posted())
	if before == 0 {
		t.Fatal("setup: nothing posted")
	}
	rep, _, _ := r.store.Report(context.Background(), "ab", "2026-12-08")
	if rep.Signal != SignalBreakers {
		t.Fatalf("signal in the ledger: %q", rep.Signal)
	}
	var di []rawSample
	for _, s := range r.store.grid["ab"] {
		v := 0x20c
		if s.GridOn {
			v = 0x14e
		}
		di = append(di, rawSample{s.Time, float64(v)})
	}
	r.store.raw = map[string]map[string][]rawSample{"ab": {VoltageMetric: di}}
	site := r.store.sites["ab"]
	site.GridVoltageMask = 0xC0
	r.store.sites["ab"] = site
	r.now = r.now.Add(48 * time.Hour)
	r.pass(t)
	rep, _, _ = r.store.Report(context.Background(), "ab", "2026-12-08")
	if rep.Signal != SignalVoltage {
		t.Fatalf("after the mask: %q", rep.Signal)
	}
}
