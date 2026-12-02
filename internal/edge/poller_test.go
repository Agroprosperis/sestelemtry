package edge

import (
	"context"
	"encoding/binary"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/grid-x/modbus"

	"github.com/nesh/sestelemetry/internal/modbusclient"
	"github.com/nesh/sestelemetry/internal/registers"
)

type fakeHolding struct {
	hold func(start, qty uint16) ([]byte, error)
	unit func(unitID byte, start, qty uint16) ([]byte, error)
}

func (f fakeHolding) ReadHolding(_ context.Context, start, qty uint16) ([]byte, error) {
	if f.hold == nil {
		return nil, errors.New("hold not stubbed")
	}
	return f.hold(start, qty)
}

func (f fakeHolding) ReadHoldingUnit(_ context.Context, unitID byte, start, qty uint16) ([]byte, error) {
	if f.unit == nil {
		return nil, errors.New("unit not stubbed")
	}
	return f.unit(unitID, start, qty)
}

func testCatalog(t *testing.T, keys []string) []registers.ResolvedEntry {
	t.Helper()
	cat, err := registers.Load("../../registers/huawei_smartlogger.yaml")
	if err != nil {
		t.Fatal(err)
	}
	all, err := cat.Resolve(0)
	if err != nil {
		t.Fatal(err)
	}
	got, err := registers.Subset(all, keys)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func zeros(qty uint16) []byte { return make([]byte, int(qty)*2) }

func TestPollSoftDropsExceptionChunkKeepsRest(t *testing.T) {
	entries := testCatalog(t, []string{"sl_alarm_7", "sl_alarm_8", "ess_active_power_adjustment_kw"})
	sess := fakeHolding{hold: func(start, qty uint16) ([]byte, error) {
		if start == 50006 {
			return nil, &modbus.Error{FunctionCode: 3, ExceptionCode: modbus.ExceptionCodeIllegalDataAddress}
		}
		out := zeros(qty)
		if start == 40381 { // INT32, gain 0.1: 100 kW = 1000
			binary.BigEndian.PutUint32(out, 1000)
		}
		return out, nil
	}}
	got, remaining, dropped, ioErr, err := pollSoft(context.Background(), sess, time.Second, entries, nil)
	if err != nil || ioErr != nil {
		t.Fatalf("err=%v ioErr=%v", err, ioErr)
	}
	if got["ess_active_power_adjustment_kw"] != 100 {
		t.Fatalf("readback = %v, want 100", got["ess_active_power_adjustment_kw"])
	}
	if _, ok := got["sl_alarm_7"]; ok {
		t.Fatal("alarm 7 must not survive an exception")
	}
	if !alarmWordsDropped(dropped) {
		t.Fatalf("dropped = %v, want sl_alarm_7/8", dropped)
	}
	if hasKey(remaining, "sl_alarm_7") || hasKey(remaining, "sl_alarm_8") {
		t.Fatal("refused words must leave the next cycle's plan")
	}
}

func TestPollSoftIOErrorStopsGroupKeepsEntries(t *testing.T) {
	// Two chunks (40378 and 40575…40577): the first times out, so the
	// second must not cost another request timeout this cycle.
	entries := testCatalog(t, []string{"pv_active_power_adjustment_kw", "grid_line_voltage_ab_v"})
	calls := 0
	sess := fakeHolding{hold: func(start, qty uint16) ([]byte, error) {
		calls++
		return nil, errors.New("i/o timeout")
	}}
	got, remaining, dropped, ioErr, err := pollSoft(context.Background(), sess, time.Second, entries, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ioErr == nil {
		t.Fatal("transport error must be reported")
	}
	if calls != 1 {
		t.Fatalf("requests = %d, want 1 (stop after the first transport error)", calls)
	}
	if len(got) != 0 || len(dropped) != 0 || len(remaining) != len(entries) {
		t.Fatalf("got=%v dropped=%v remaining=%d: keys stay planned, nothing decoded", got, dropped, len(remaining))
	}
}

func TestPollSoftMeterUsesUnitID(t *testing.T) {
	entries := testCatalog(t, []string{"meter_active_power_kw"})
	var saw byte
	sess := fakeHolding{unit: func(unitID byte, start, qty uint16) ([]byte, error) {
		saw = unitID
		out := zeros(qty)
		raw := int32(-150000) // INT32, gain 0.001: −150 kW
		binary.BigEndian.PutUint32(out, uint32(raw))
		return out, nil
	}}
	uid := byte(11)
	got, _, dropped, ioErr, err := pollSoft(context.Background(), sess, time.Second, entries, &uid)
	if err != nil || ioErr != nil || len(dropped) != 0 {
		t.Fatalf("err=%v ioErr=%v dropped=%v", err, ioErr, dropped)
	}
	if saw != 11 {
		t.Fatalf("unit id = %d, want 11", saw)
	}
	if v := got["meter_active_power_kw"]; v != -150 {
		t.Fatalf("meter = %v, want -150", v)
	}
}

// words answers every read with the given registers, zeros elsewhere.
func words(regs map[uint16]uint16) fakeHolding {
	read := func(start, qty uint16) ([]byte, error) {
		out := zeros(qty)
		for addr, w := range regs {
			if addr >= start && addr < start+qty {
				binary.BigEndian.PutUint16(out[2*(addr-start):], w)
			}
		}
		return out, nil
	}
	return fakeHolding{hold: read, unit: func(_ byte, start, qty uint16) ([]byte, error) { return read(start, qty) }}
}

// The logger's "no value" marker is no reading (ze 17.11: a silent PCC
// meter, 40505 read as 2 147 483 kW). Codes and alarm words keep all
// ones, which the checks read as a fault.
func TestPollDropsTheNoValueMarker(t *testing.T) {
	entries := testCatalog(t, []string{"grid_connected_active_power_kw", "load_power_kw", "soc_percent", "pcs_shutdown", "sl_alarm_1"})
	sess := words(map[uint16]uint16{
		40505: 0x7FFF, 40506: 0xFFFF, // INT32 max
		40503: 0x0001, 40504: 0x3880, // 80 000 = 80 kW
		40515: 0xFFFF,
		40540: 0xFFFF,
		50000: 0xFFFF,
	})
	got, err := pollOnce(context.Background(), sess, Device{RequestTimeout: time.Second}, entries, modbusclient.PlanChunks(entries))
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"grid_connected_active_power_kw", "soc_percent"} {
		if v, ok := got[k]; ok {
			t.Fatalf("%s = %v, want no value", k, v)
		}
	}
	if got["load_power_kw"] != 80 || got["pcs_shutdown"] != 0xFFFF || got["sl_alarm_1"] != 0xFFFF {
		t.Fatalf("got %v", got)
	}

	meter := testCatalog(t, MeterMetricKeys)
	uid := byte(11)
	got, remaining, dropped, ioErr, err := pollSoft(context.Background(), words(map[uint16]uint16{
		32260: 0xFFFF, 32261: 0xFFFF, // UINT32 all ones
		32278: 0x7FFF, 32279: 0xFFFF,
	}), time.Second, meter, &uid)
	if err != nil || ioErr != nil || len(dropped) != 0 || len(remaining) != len(meter) {
		t.Fatalf("err=%v ioErr=%v dropped=%v remaining=%d", err, ioErr, dropped, len(remaining))
	}
	if _, ok := got["meter_phase_a_voltage_v"]; ok {
		t.Fatalf("phase A = %v, want no value", got["meter_phase_a_voltage_v"])
	}
	if _, ok := got["meter_active_power_kw"]; ok {
		t.Fatalf("32278 = %v, want no value", got["meter_active_power_kw"])
	}
	if v, ok := got["meter_phase_b_voltage_v"]; !ok || v != 0 {
		t.Fatalf("phase B = %v (%v), a real 0 V stays a reading", v, ok)
	}
}

func TestDeviceMetricKeyPrefixesDualSite(t *testing.T) {
	if got := DeviceMetricKey(RolePV, "grid_line_voltage_ab_v"); got != "pv_grid_line_voltage_ab_v" {
		t.Fatalf("pv line V = %s", got)
	}
	if got := DeviceMetricKey(RoleESS, "active_power_control_mode"); got != "ess_active_power_control_mode" {
		t.Fatalf("ess 40737 = %s", got)
	}
	if got := DeviceMetricKey(RolePV, "pv_rated_kw"); got != "pv_rated_kw" {
		t.Fatalf("unique keys must stay unprefixed, got %s", got)
	}
	if got := DeviceMetricKey(RoleAll, "grid_line_voltage_ab_v"); got != "grid_line_voltage_ab_v" {
		t.Fatalf("single topology must stay unprefixed, got %s", got)
	}
}

func TestMergeSoftStoresPrefixedKeys(t *testing.T) {
	entries := testCatalog(t, []string{"grid_line_voltage_ab_v"})
	sess := fakeHolding{hold: func(start, qty uint16) ([]byte, error) {
		out := zeros(qty)
		binary.BigEndian.PutUint16(out, 4000) // gain 0.1: 400 V
		return out, nil
	}}
	held := map[string]float64{}
	_, dropped, ioErr, err := mergeSoft(context.Background(), sess, Device{Role: RolePV}, entries, held, nil)
	if err != nil || ioErr != nil || len(dropped) != 0 {
		t.Fatalf("err=%v ioErr=%v dropped=%v", err, ioErr, dropped)
	}
	if held["pv_grid_line_voltage_ab_v"] != 400 {
		t.Fatalf("held = %v", held)
	}
}

func TestMergeSoftFailureClearsHeldValue(t *testing.T) {
	// A value must not outlive a failed read: stale readback or
	// voltage would read as live in the journal and health.
	entries := testCatalog(t, []string{"meter_phase_a_voltage_v"})
	held := map[string]float64{"meter_phase_a_voltage_v": 231}
	sess := fakeHolding{unit: func(byte, uint16, uint16) ([]byte, error) {
		return nil, errors.New("i/o timeout")
	}}
	uid := byte(11)
	_, _, ioErr, err := mergeSoft(context.Background(), sess, Device{Role: RolePV}, entries, held, &uid)
	if err != nil || ioErr == nil {
		t.Fatalf("err=%v ioErr=%v, want transport error", err, ioErr)
	}
	if _, ok := held["meter_phase_a_voltage_v"]; ok {
		t.Fatalf("held = %v, stale value must be removed", held)
	}
}

func TestSoftDueBacksOffAfterTransportError(t *testing.T) {
	log := slog.New(slog.NewTextHandler(nopWriter{}, nil))
	now := testTS
	if got := softDue(log, "slow", now, slowReadInterval, nil); !got.Equal(now.Add(slowReadInterval)) {
		t.Fatalf("ok: next = %v, want +1h", got.Sub(now))
	}
	if got := softDue(log, "slow", now, slowReadInterval, errors.New("timeout")); !got.Equal(now.Add(softReadBackoff)) {
		t.Fatalf("io error: next = %v, want +%v (not an hour)", got.Sub(now), softReadBackoff)
	}
}

type nopWriter struct{}

func (nopWriter) Write(p []byte) (int, error) { return len(p), nil }

// closingHolding is a poll session that counts its closes.
type closingHolding struct {
	fakeHolding
	closed *int
}

func (c closingHolding) Close() error { *c.closed++; return nil }

// One poller step with no ticker (edge refactoring stage 2): a dial
// failure counts and sends nothing; a poll sends the reading; a failed
// poll drops the session and the next step dials again.
func TestDevicePollerStep(t *testing.T) {
	dev := Device{Role: RoleESS, Host: "ess", RequestTimeout: time.Second}
	reads := deviceReads{required: testCatalog(t, []string{"ess_active_power_adjustment_kw"})}
	out := make(chan reading, 4)
	events := make(chan Event, 8)
	fail, closed, dials := true, 0, 0
	pollErr := error(nil)
	sess := closingHolding{fakeHolding{hold: func(start, qty uint16) ([]byte, error) {
		if pollErr != nil {
			return nil, pollErr
		}
		return zeros(qty), nil
	}}, &closed}
	p := newDevicePoller(slog.Default(), dev, reads, out, events, func(context.Context, Device) (pollSession, error) {
		dials++
		if fail {
			return nil, errors.New("connection refused")
		}
		return sess, nil
	})
	ctx := context.Background()

	if !p.step(ctx) || p.failures != 1 || len(out) != 0 {
		t.Fatalf("dial failure: failures %d, readings %d", p.failures, len(out))
	}
	fail = false
	if !p.step(ctx) || p.failures != 0 || len(out) != 1 {
		t.Fatalf("poll: failures %d, readings %d", p.failures, len(out))
	}
	if r := <-out; r.role != RoleESS || r.host != "ess" {
		t.Fatalf("reading %+v", r)
	}
	pollErr = errors.New("i/o timeout")
	if !p.step(ctx) || p.sess != nil || closed != 1 || len(out) != 0 {
		t.Fatalf("failed poll: session %v, closed %d, readings %d", p.sess, closed, len(out))
	}
	pollErr = nil
	if !p.step(ctx) || dials != 3 || len(out) != 1 {
		t.Fatalf("after the failure: dials %d, readings %d", dials, len(out))
	}
}
