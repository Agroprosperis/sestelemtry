package crmreport

import (
	"reflect"
	"testing"
	"time"
)

var (
	kyiv    = mustLoc("Europe/Kyiv")
	dayFrom = time.Date(2026, 12, 8, 0, 0, 0, 0, kyiv)
	dayTo   = dayFrom.AddDate(0, 0, 1)
)

func mustLoc(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return loc
}

// at is a moment of the test day, h:m:s Kyiv time.
func at(h, m, s int) time.Time {
	return time.Date(2026, 12, 8, h, m, s, 0, kyiv)
}

// run is a stretch of readings every 5 s in one state, [from, to].
func run(from, to time.Time, on bool) []Sample {
	var out []Sample
	for t := from; !t.After(to); t = t.Add(5 * time.Second) {
		out = append(out, Sample{Time: t, GridOn: on})
	}
	return out
}

func join(parts ...[]Sample) []Sample {
	var out []Sample
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func eventsOf(d Detection) []string {
	var out []string
	for _, e := range d.Events {
		out = append(out, e.Type+"@"+e.At.In(kyiv).Format("15:04:05"))
	}
	return out
}

func TestDetectOffAndOn(t *testing.T) {
	samples := join(
		run(at(0, 0, 0), at(10, 0, 55), true),
		run(at(10, 1, 0), at(12, 2, 55), false),
		run(at(12, 3, 0), at(23, 59, 55), true),
	)
	got := Detect(samples, dayFrom, dayTo)
	want := []string{"powerOff@10:01:00", "powerOn@12:03:00"}
	if !reflect.DeepEqual(eventsOf(got), want) {
		t.Fatalf("events = %v, want %v", eventsOf(got), want)
	}
	if !got.HasData || got.CoveragePct != 100 {
		t.Fatalf("has data %v coverage %v", got.HasData, got.CoveragePct)
	}
}

func TestDetectNoOutageIsAnEmptyList(t *testing.T) {
	got := Detect(run(at(0, 0, 0), at(23, 59, 55), true), dayFrom, dayTo)
	if len(got.Events) != 0 || !got.HasData {
		t.Fatalf("got %+v", got)
	}
}

func TestDetectNoReadingsInTheDay(t *testing.T) {
	// A reading before the day alone is a baseline, not data.
	got := Detect([]Sample{{Time: at(0, 0, 0).Add(-time.Hour), GridOn: true}}, dayFrom, dayTo)
	if got.HasData || got.CoveragePct != 0 {
		t.Fatalf("got %+v", got)
	}
	if got := Detect(nil, dayFrom, dayTo); got.HasData {
		t.Fatalf("nil: %+v", got)
	}
}

func TestDetectGridAlreadyDownAtMidnightMakesNoPowerOff(t *testing.T) {
	samples := join(
		run(at(0, 0, 0), at(3, 59, 55), false),
		run(at(4, 0, 0), at(23, 59, 55), true),
	)
	got := Detect(samples, dayFrom, dayTo)
	if want := []string{"powerOn@04:00:00"}; !reflect.DeepEqual(eventsOf(got), want) {
		t.Fatalf("events = %v, want %v", eventsOf(got), want)
	}
}

func TestDetectBaselineBeforeTheDayCarriesTheState(t *testing.T) {
	// The last reading of the day before says the grid was down.
	samples := join(
		[]Sample{{Time: at(0, 0, 0).Add(-10 * time.Second), GridOn: false}},
		run(at(0, 0, 0), at(0, 59, 55), false),
		run(at(1, 0, 0), at(23, 59, 55), true),
	)
	got := Detect(samples, dayFrom, dayTo)
	if want := []string{"powerOn@01:00:00"}; !reflect.DeepEqual(eventsOf(got), want) {
		t.Fatalf("events = %v, want %v", eventsOf(got), want)
	}
}

func TestDetectFlickerShorterThanTheDebounceIsNoEvent(t *testing.T) {
	samples := join(
		run(at(0, 0, 0), at(9, 59, 55), true),
		run(at(10, 0, 0), at(10, 0, 20), false), // 25 s
		run(at(10, 0, 25), at(23, 59, 55), true),
	)
	got := Detect(samples, dayFrom, dayTo)
	if len(got.Events) != 0 {
		t.Fatalf("events = %v", eventsOf(got))
	}
}

func TestDetectFlickerHoldingTheDebounceCounts(t *testing.T) {
	samples := join(
		run(at(0, 0, 0), at(9, 59, 55), true),
		run(at(10, 0, 0), at(10, 0, 30), false), // 30 s held
		run(at(10, 0, 35), at(23, 59, 55), true),
	)
	got := Detect(samples, dayFrom, dayTo)
	want := []string{"powerOff@10:00:00", "powerOn@10:00:35"}
	if !reflect.DeepEqual(eventsOf(got), want) {
		t.Fatalf("events = %v, want %v", eventsOf(got), want)
	}
}

func TestDetectPauseWithTheSameStateIsNoEvent(t *testing.T) {
	// Telemetry is silent for 20 minutes, the grid is on on both sides: an
	// outage that hid in the pause is not reported.
	samples := join(
		run(at(0, 0, 0), at(10, 0, 0), true),
		run(at(10, 20, 0), at(23, 59, 55), true),
	)
	got := Detect(samples, dayFrom, dayTo)
	if len(got.Events) != 0 {
		t.Fatalf("events = %v", eventsOf(got))
	}
	if got.CoveragePct >= 100 || got.CoveragePct < 98 {
		t.Fatalf("coverage = %v", got.CoveragePct)
	}
}

func TestDetectPauseWithAnotherStateStampsTheFirstReadingAfterIt(t *testing.T) {
	samples := join(
		run(at(0, 0, 0), at(10, 0, 0), true),
		run(at(10, 20, 0), at(23, 59, 55), false),
	)
	got := Detect(samples, dayFrom, dayTo)
	if want := []string{"powerOff@10:20:00"}; !reflect.DeepEqual(eventsOf(got), want) {
		t.Fatalf("events = %v, want %v", eventsOf(got), want)
	}
}

func TestDetectPauseBreaksAChangeInTheMaking(t *testing.T) {
	// Off for 20 s, then 5 minutes of silence, then off again: the 20 s
	// before the pause do not add to the 20 s after it.
	samples := join(
		run(at(0, 0, 0), at(9, 59, 55), true),
		run(at(10, 0, 0), at(10, 0, 20), false),
		run(at(10, 5, 0), at(10, 5, 20), false),
		run(at(10, 5, 25), at(23, 59, 55), true),
	)
	got := Detect(samples, dayFrom, dayTo)
	if len(got.Events) != 0 {
		t.Fatalf("events = %v", eventsOf(got))
	}
}

func TestDetectChangeInTheLastSecondsIsConfirmedByTheNextDay(t *testing.T) {
	// The grid goes at 23:59:40, and the readings past midnight confirm it.
	samples := join(
		run(at(0, 0, 0), at(23, 59, 35), true),
		run(at(23, 59, 40), at(23, 59, 55), false),
		run(dayTo, dayTo.Add(time.Minute), false),
	)
	got := Detect(samples, dayFrom, dayTo)
	if want := []string{"powerOff@23:59:40"}; !reflect.DeepEqual(eventsOf(got), want) {
		t.Fatalf("events = %v, want %v", eventsOf(got), want)
	}
}

func TestDetectChangeConfirmedAfterMidnightBelongsToTheDayItBeganIn(t *testing.T) {
	// The next day's walk sees the same flip in its lead-in and does not
	// stamp it a second time.
	samples := join(
		run(at(23, 0, 0), at(23, 59, 35), true),
		run(at(23, 59, 40), at(23, 59, 55), false),
		run(dayTo, dayTo.Add(10*time.Minute), false),
	)
	next := Detect(samples, dayTo, dayTo.AddDate(0, 0, 1))
	if len(next.Events) != 0 {
		t.Fatalf("next day events = %v", eventsOf(next))
	}
}

func TestDetectUnsortedInputIsOrdered(t *testing.T) {
	samples := join(
		run(at(0, 0, 0), at(10, 0, 55), true),
		run(at(10, 1, 0), at(23, 59, 55), false),
	)
	for i, j := 0, len(samples)-1; i < j; i, j = i+1, j-1 {
		samples[i], samples[j] = samples[j], samples[i]
	}
	got := Detect(samples, dayFrom, dayTo)
	if want := []string{"powerOff@10:01:00"}; !reflect.DeepEqual(eventsOf(got), want) {
		t.Fatalf("events = %v, want %v", eventsOf(got), want)
	}
}

func TestDetectCoverageOfAHalfDay(t *testing.T) {
	got := Detect(run(at(12, 0, 0), at(23, 59, 55), true), dayFrom, dayTo)
	if got.CoveragePct < 49.9 || got.CoveragePct > 50.1 {
		t.Fatalf("coverage = %v", got.CoveragePct)
	}
}
