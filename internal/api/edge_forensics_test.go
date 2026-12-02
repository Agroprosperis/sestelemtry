package api

import (
	"bufio"
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func sliceIter[T any](xs []T) func() (T, bool, error) {
	i := 0
	return func() (T, bool, error) {
		var zero T
		if i >= len(xs) {
			return zero, false, nil
		}
		i++
		return xs[i-1], true, nil
	}
}

// ems_blackbox_offline_buffer.md §9.1: one line a second joining the
// readings, the control record and the events, in local time with its
// offset, after a meta line; seconds with nothing are not written.
func TestWriteForensicsJoinsBySecond(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Kyiv")
	t0 := time.Date(2026, 12, 1, 11, 57, 24, 0, time.UTC) // 13:57:24 local
	readings := []forensicsReading{
		{T: t0.Add(100 * time.Millisecond), Key: "gen_meter_freq_hz", Value: 50.01},
		{T: t0.Add(200 * time.Millisecond), Key: "pv_active_power_adjustment_kw", Value: 84},
		{T: t0.Add(time.Second), Key: "gen_meter_freq_hz", Value: 50.02},
		{T: t0.Add(5 * time.Second), Key: "gen_meter_freq_hz", Value: 50.12},
	}
	decisions := []forensicsDecision{
		{T: t0, Record: json.RawMessage(`{"outputs":{"written_40378":84}}`)},
		{T: t0.Add(time.Second), Record: json.RawMessage(`{"rationale":"заряд 90.0% ≥ 90% — заряд 0"}`)},
	}
	events := []forensicsEvent{{T: t0.Add(5*time.Second + 500*time.Millisecond), Severity: "warning", Code: "GEN_BELOW_MIN", Message: "m"}}
	var buf bytes.Buffer
	n, err := writeForensics(&buf, loc, forensicsMeta{SiteID: "ze", Complete: true}, sliceIter(readings), sliceIter(decisions), sliceIter(events))
	if err != nil || n != 3 {
		t.Fatalf("lines %d, %v", n, err)
	}
	sc := bufio.NewScanner(&buf)
	var lines []map[string]json.RawMessage
	for sc.Scan() {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("not JSON: %s", sc.Text())
		}
		lines = append(lines, m)
	}
	if len(lines) != 4 || lines[0]["meta"] == nil {
		t.Fatalf("lines %d, first %v", len(lines), lines[0])
	}
	var first forensicsLine
	b, _ := json.Marshal(lines[1])
	_ = json.Unmarshal(b, &first)
	if first.T != "2026-12-01T13:57:24+02:00" || first.Readings["pv_active_power_adjustment_kw"] != 84 ||
		first.Readings["gen_meter_freq_hz"] != 50.01 || !strings.Contains(string(first.Decision), "written_40378") {
		t.Fatalf("13:57:24: %+v", first)
	}
	if !strings.Contains(string(lines[2]["d"]), "заряд 90.0%") {
		t.Fatalf("13:57:25 decision: %s", lines[2]["d"])
	}
	if !strings.Contains(string(lines[3]["e"]), "GEN_BELOW_MIN") || !strings.Contains(string(lines[3]["t"]), "13:57:29") {
		t.Fatalf("13:57:29: %v", lines[3])
	}
}

// From and to are taken to the minute in the site's time, or RFC3339.
func TestParseForensicsTime(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Kyiv")
	got, err := parseForensicsTime("2026-12-01T13:56", loc)
	if err != nil || !got.Equal(time.Date(2026, 12, 1, 11, 56, 0, 0, time.UTC)) {
		t.Fatalf("local: %v %v", got, err)
	}
	if got, err := parseForensicsTime("2026-12-01T11:56:00Z", loc); err != nil || got.Hour() != 11 {
		t.Fatalf("RFC3339: %v %v", got, err)
	}
	if _, err := parseForensicsTime("yesterday", loc); err == nil {
		t.Fatal("garbage accepted")
	}
}
