package edge

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// gridPQRunning is a second on the grid with the switch in PQ and the
// battery running, the loggers polled.
func gridPQRunning(s *Service, at time.Time) {
	s.publishSupply(supplyTick(s, at, bitsGridPQ, 228, essRunning()))
	for _, d := range s.cfg.SmartLogger.Devices {
		s.devPollOK.Store(d.Host, at.Unix())
	}
}

// restart is the service coming up again on its files: the write flag
// reopened, the controller and the loop's session forgotten.
func restart(t *testing.T, s *Service, at time.Time) *Event {
	t.Helper()
	g, ev, err := OpenWriteGate(s.cfg.Control.Write.StatePath, at)
	if err != nil {
		t.Fatal(err)
	}
	s.gate = g
	s.ctl.reset()
	s.resume, s.resumeWhy, s.resumeSince = nil, "", time.Time{}
	s.openResume(context.Background(), ev, at)
	return ev
}

// writingOn is writing turned on by a person and the battery started:
// the hold, as on ЖЕ.
func writingOn(t *testing.T) (*Service, time.Time) {
	t.Helper()
	s := offgridService(t)
	readyToEnable(t, s, testTS)
	for i := 0; i < 3; i++ {
		s.publishSupply(supplyTick(s, testTS.Add(time.Duration(i)*time.Second), bitsGridPQ, 228, essStopped()))
	}
	at := testTS.Add(3 * time.Second)
	if r := enableAt(s, at); !r.OK {
		t.Fatalf("enable: %+v", r)
	}
	s.ctl.ESSStarted(at)
	gridPQRunning(s, at.Add(time.Second))
	return s, at.Add(time.Second)
}

// ems_offgrid_island_generator.md «Оновлення і плановий перезапуск
// служби» п.2–4, «Як перевірити» (а): on the grid, PQ, the battery running
// — the update holds it at 0 running, leaves the marker; after the restart
// writing is back by itself, the battery taken as started: the hold, then
// the plan.
func TestPlannedUpdateResumesWriting(t *testing.T) {
	s, at := writingOn(t)
	ctx := context.Background()
	r := s.onWriteRequest(ctx, at, writeRequest{action: "prepare_update", by: "update-script", confirm: "abc1234"})
	if !r.OK {
		t.Fatalf("prepare: %+v", r)
	}
	if s.ctl.State() != WriteHold || !strings.Contains(s.ctl.Reason(), "оновлення") {
		t.Fatalf("before the restart: %s, %s", s.ctl.State(), s.ctl.Reason())
	}
	path := updateMarkerPath(s.cfg)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("no marker: %v", err)
	}

	up := at.Add(40 * time.Second)
	ev := restart(t, s, up)
	if ev == nil || ev.Severity != SevWarning || !strings.Contains(ev.Message, "повернеться сам") {
		t.Fatalf("the restart's event: %+v", ev)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("the marker serves one start only")
	}
	if s.gate.Enabled() {
		t.Fatal("the flag comes up off")
	}
	for i := 0; i < 7; i++ {
		now := up.Add(time.Duration(i) * time.Second)
		gridPQRunning(s, now)
		s.tryResume(ctx, now)
		if i < 5 && s.gate.Enabled() {
			t.Fatalf("back on %d s after the start, before the mode settled", i)
		}
	}
	if !s.gate.Enabled() || s.ctl.State() != WriteHold || !s.ctl.ESSStartedInSession() {
		t.Fatalf("after the restart: on %v, %s, %s", s.gate.Enabled(), s.ctl.State(), s.ctl.Reason())
	}
	if got := eventsOf(t, s, EvWriteResumedAfterUpdate); len(got) != 1 || !strings.Contains(got[0], "→ ") {
		t.Fatalf("resumed: %v", got)
	}
}

// п.5–6, (в): a marker older than 5 min is no marker — writing waits for a
// person; a restart with none, as before.
func TestUpdateMarkerTerm(t *testing.T) {
	s, at := writingOn(t)
	ctx := context.Background()
	if r := s.onWriteRequest(ctx, at, writeRequest{action: "prepare_update", by: "t", confirm: "x"}); !r.OK {
		t.Fatalf("prepare: %+v", r)
	}
	late := at.Add(6 * time.Minute)
	if ev := restart(t, s, late); ev == nil || ev.Severity != SevAlarm {
		t.Fatalf("a stale marker keeps the alarm: %+v", ev)
	}
	gridPQRunning(s, late)
	s.tryResume(ctx, late)
	if s.gate.Enabled() || s.resume != nil {
		t.Fatal("a stale marker turned writing on")
	}
	if got := eventsOf(t, s, EvWriteResumeSkipped); len(got) != 1 || !strings.Contains(got[0], "старша за 5 хв") {
		t.Fatalf("skipped: %v", got)
	}

	// Taken in time, but the conditions do not come within the term.
	s2, at2 := writingOn(t)
	if r := s2.onWriteRequest(ctx, at2, writeRequest{action: "prepare_update", by: "t", confirm: "x"}); !r.OK {
		t.Fatalf("prepare: %+v", r)
	}
	up := at2.Add(30 * time.Second)
	restart(t, s2, up)
	for i := 0; i < 7; i++ {
		s2.publishSupply(supplyTick(s2, up.Add(time.Duration(i)*time.Second), bitsGridVSG, 228, essRunning()))
		s2.tryResume(ctx, up.Add(time.Duration(i)*time.Second))
	}
	if s2.gate.Enabled() {
		t.Fatal("resumed with the switch in VSG")
	}
	end := at2.Add(5*time.Minute + time.Second)
	s2.publishSupply(supplyTick(s2, end, bitsGridVSG, 228, essRunning()))
	s2.tryResume(ctx, end)
	if s2.resume != nil || s2.gate.Enabled() {
		t.Fatal("past the term the marker still counts")
	}
	if got := eventsOf(t, s2, EvWriteResumeSkipped); len(got) != 1 || !strings.Contains(got[0], "VSG") {
		t.Fatalf("why it did not come back: %v", got)
	}
}

// п.1, (б): only from the grid with the switch in PQ — else the update is
// refused with the reason and no marker is left.
func TestPrepareUpdateRefusedOffThePQ(t *testing.T) {
	s, at := writingOn(t)
	for i := 0; i < 3; i++ {
		s.publishSupply(supplyTick(s, at.Add(time.Duration(i)*time.Second), bitsGridVSG, 228, essRunning()))
	}
	r := s.onWriteRequest(context.Background(), at.Add(3*time.Second), writeRequest{action: "prepare_update", by: "t", confirm: "x"})
	if r.OK || !strings.Contains(r.Error, "PQ") {
		t.Fatalf("VSG: %+v", r)
	}
	if _, err := os.Stat(updateMarkerPath(s.cfg)); !os.IsNotExist(err) {
		t.Fatal("a refused update left a marker")
	}
	if len(eventsOf(t, s, EvUpdateRefused)) != 1 {
		t.Fatal("the refusal is not journaled")
	}
}

// The update script asks from the device itself; from the network the
// endpoint is closed.
func TestPrepareUpdateOnlyFromTheDevice(t *testing.T) {
	s := offgridService(t)
	h := s.localUIHandler()
	req := httptest.NewRequest(http.MethodPost, "/api/update/prepare", strings.NewReader(`{"to":"x"}`))
	req.RemoteAddr = "10.28.40.50:51000"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("from the network: %d", rec.Code)
	}
	req.RemoteAddr = "127.0.0.1:51000"
	if !loopback(req) {
		t.Fatal("loopback not seen")
	}
}

// п.4: only from the grid, the write preconditions met — on the generator
// in PQ, or with a logger off line, writing stays off.
func TestUpdateResumeOnlyFromTheGridWithThePreconditions(t *testing.T) {
	ctx := context.Background()
	s, at := writingOn(t)
	if r := s.onWriteRequest(ctx, at, writeRequest{action: "prepare_update", by: "t", confirm: "x"}); !r.OK {
		t.Fatalf("prepare: %+v", r)
	}
	up := at.Add(30 * time.Second)
	restart(t, s, up)
	for i := 0; i < 8; i++ {
		now := up.Add(time.Duration(i) * time.Second)
		s.publishSupply(supplyTick(s, now, bitsGenPQ, 228, essRunning()))
		for _, d := range s.cfg.SmartLogger.Devices {
			s.devPollOK.Store(d.Host, now.Unix())
		}
		s.tryResume(ctx, now)
	}
	if s.gate.Enabled() || !strings.Contains(s.resumeWhy, "PQ") {
		t.Fatalf("on the generator: on %v, %q", s.gate.Enabled(), s.resumeWhy)
	}

	s2, at2 := writingOn(t)
	if r := s2.onWriteRequest(ctx, at2, writeRequest{action: "prepare_update", by: "t", confirm: "x"}); !r.OK {
		t.Fatalf("prepare: %+v", r)
	}
	up2 := at2.Add(2 * time.Minute)
	restart(t, s2, up2)
	for i := 0; i < 7; i++ {
		now := up2.Add(time.Duration(i) * time.Second)
		s2.publishSupply(supplyTick(s2, now, bitsGridPQ, 228, essRunning()))
		s2.tryResume(ctx, now)
	}
	if s2.gate.Enabled() || !strings.Contains(s2.resumeWhy, "SmartLogger") {
		t.Fatalf("the loggers not polled since: on %v, %q", s2.gate.Enabled(), s2.resumeWhy)
	}
}
