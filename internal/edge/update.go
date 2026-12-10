package edge

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// A planned update of the service (ems_offgrid_island_generator.md,
// «Оновлення і плановий перезапуск служби», owner's decision of
// 09.12.2026): before the restart the battery goes to 0 kW and stays
// running, and the service leaves a marker; after it, a marker no older
// than updateResumeWindow on the grid with the switch in PQ, the battery
// running and the write preconditions met turns writing back on by itself
// and takes the battery as started. A restart without the marker is as
// before: writing off, a person turns it on.
const (
	EvUpdatePrepared          = "UPDATE_PREPARED"
	EvUpdateRefused           = "UPDATE_REFUSED"
	EvWriteResumedAfterUpdate = "WRITE_RESUMED_AFTER_UPDATE"
	EvWriteResumeSkipped      = "WRITE_RESUME_SKIPPED"
)

// updateResumeWindow is how long the marker holds (update.resume_window):
// the term of the marker, not a wait — later, the site may have changed
// unwatched.
const updateResumeWindow = 5 * time.Minute

// resumeSettle: writing does not come back sooner after the start, the
// power mode's debounce well inside it.
const resumeSettle = 5 * time.Second

// UpdateMarker is what the service leaves before a planned restart.
type UpdateMarker struct {
	At           time.Time `json:"at"`
	Version      string    `json:"version"`
	To           string    `json:"to,omitempty"`
	WriteEnabled bool      `json:"write_enabled"`
	ESSStarted   bool      `json:"ess_started"`
	By           string    `json:"by,omitempty"`
}

// updateMarkerPath sits by the write flag; "" without one.
func updateMarkerPath(cfg *Config) string {
	if cfg.Control.Write.StatePath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(cfg.Control.Write.StatePath), "update_marker.json")
}

// takeUpdateMarker reads the marker once and removes it: a marker serves
// one start only. why says why one found does not count.
func takeUpdateMarker(path string, now time.Time) (m *UpdateMarker, why string) {
	if path == "" {
		return nil, ""
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, ""
	}
	_ = os.Remove(path)
	var mk UpdateMarker
	switch {
	case json.Unmarshal(raw, &mk) != nil:
		return nil, "позначку оновлення пошкоджено"
	case !mk.WriteEnabled:
		return nil, ""
	case mk.At.After(now.Add(time.Minute)):
		return nil, "позначка оновлення з майбутнього"
	case now.Sub(mk.At) > updateResumeWindow:
		return nil, fmt.Sprintf("позначка оновлення старша за %.0f хв", updateResumeWindow.Minutes())
	}
	return &mk, ""
}

func writeUpdateMarker(path string, m UpdateMarker) error {
	if path == "" {
		return fmt.Errorf("немає шляху до прапорця запису")
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// openResume takes the marker at start. gateEv is the write flag's own
// restart event (nil: writing was off before, nothing to resume).
func (s *Service) openResume(ctx context.Context, gateEv *Event, now time.Time) {
	m, why := takeUpdateMarker(updateMarkerPath(s.cfg), now)
	if why != "" && gateEv != nil {
		s.writeEventDeduped(ctx, Event{TS: now.UTC(), Severity: SevWarning, Code: EvWriteResumeSkipped,
			Message: "запис не повертається сам: " + why + " — вмикає людина"})
	}
	if m == nil || gateEv == nil {
		return
	}
	s.resume = m
	gateEv.Severity = SevWarning
	gateEv.Message = "запис вимкнено на час оновлення IoT2050 (" + m.Version + " → " + s.version + ") — повернеться сам, щойно виконаються передумови"
	if gateEv.Context == nil {
		gateEv.Context = map[string]any{}
	}
	gateEv.Context["update_from"] = m.Version
}

// tryResume turns writing back on after a planned update once the
// conditions hold, within the marker's term; past it, a person does.
func (s *Service) tryResume(ctx context.Context, now time.Time) {
	m := s.resume
	if m == nil {
		return
	}
	if s.gate.Enabled() {
		s.resume = nil
		return
	}
	if now.Sub(m.At) > updateResumeWindow {
		s.resume = nil
		why := s.resumeWhy
		if why == "" {
			why = "передумови не виконались"
		}
		s.writeEventDeduped(ctx, Event{TS: now, Severity: SevAlarm, Code: EvWriteResumeSkipped,
			Message: fmt.Sprintf("запис не повернувся сам за %.0f хв після оновлення: %s — вмикає людина", updateResumeWindow.Minutes(), why)})
		return
	}
	tick := s.lastTick.Load()
	if fresh := tick != nil && now.Sub(tick.TS) <= 5*time.Second; !fresh {
		s.resumeWhy = "немає свіжої телеметрії"
		return
	}
	if s.supply == nil {
		s.resumeWhy = "режим живлення невідомий: Encombi не опитується"
		return
	}
	// Right after the start the mode may still be the one seeded from the
	// black box: it waits for Encombi's own readings to settle.
	if s.resumeSince.IsZero() {
		s.resumeSince = now
	}
	if !s.supplyNow.Fresh || s.supplyNow.Settling || now.Sub(s.resumeSince) < resumeSettle {
		s.resumeWhy = "режим живлення ще не встановився після запуску"
		return
	}
	if s.supplyNow.Mode != SupplyGrid || s.supplyNow.Switch != SwitchPQ {
		s.resumeWhy = "не мережа з перемикачем у PQ (" + supplyModeLabels[s.supplyNow.Mode] + ", " + switchLabels[s.supplyNow.Switch] + ")"
		return
	}
	if essStoppedOn(*tick) {
		s.resumeWhy = "УЗЕ зупинена (40540 ≠ 0)"
		return
	}
	var failed []string
	for _, p := range s.writePreconditions(now) {
		if !p.OK {
			failed = append(failed, p.Label+": "+p.Actual)
		}
	}
	if len(failed) > 0 {
		s.resumeWhy = strings.Join(failed, "; ")
		return
	}
	by := "edge: оновлення " + m.Version + " → " + s.version
	ev, err := s.gate.Enable(by, now)
	if err != nil {
		s.resumeWhy = err.Error()
		return
	}
	s.resume = nil
	s.beginWriteSession(*tick)
	s.ctl.Start(now)
	s.ctl.ESSStarted(now)
	s.writeEventDeduped(ctx, ev)
	s.writeEventDeduped(ctx, Event{TS: now, Severity: SevWarning, Code: EvWriteResumedAfterUpdate,
		Message: "запис повернено після оновлення IoT2050 " + m.Version + " → " + s.version + ": УЗЕ працює, утримання на 0, далі план",
		Context: map[string]any{"from": m.Version, "to": s.version, "marker_at": m.At}})
}

// prepareUpdate is the core loop's half of «підготувати оновлення»: on the
// grid with the switch in PQ and nothing under way, the battery goes to
// 0 kW running and the marker is left; else a one-line reason.
func (s *Service) prepareUpdate(ctx context.Context, now time.Time, req writeRequest) writeReply {
	refuse := func(why string) writeReply {
		s.writeEventDeduped(ctx, Event{TS: now, Severity: SevWarning, Code: EvUpdateRefused,
			Message: "оновлення IoT2050 відхилено: " + why, Context: map[string]any{"by": req.by, "to": req.confirm}})
		return writeReply{Error: why}
	}
	if s.supply == nil {
		return refuse("режим живлення невідомий: Encombi не опитується")
	}
	if s.supplyNow.Mode != SupplyGrid {
		return refuse("режим живлення " + supplyModeLabels[s.supplyNow.Mode] + ": оновлюється лише від мережі")
	}
	if s.supplyNow.Switch != SwitchPQ {
		return refuse("перемикач на шафі " + switchLabels[s.supplyNow.Switch] + ", а має бути PQ")
	}
	st := s.ctl.State()
	if islandState(st) || st == WriteStopping {
		return refuse("триває " + s.ctl.Reason())
	}
	if s.cmdBusy() {
		return refuse("триває пуск чи зупинка обладнання")
	}
	if s.gate.Enabled() {
		s.ctl.PrepareUpdate(now)
	}
	m := UpdateMarker{At: now, Version: s.version, To: req.confirm, WriteEnabled: s.gate.Enabled(),
		ESSStarted: s.ctl.ESSStartedInSession() || s.essStartSent.Load(), By: req.by}
	if err := writeUpdateMarker(updateMarkerPath(s.cfg), m); err != nil {
		return refuse("позначку оновлення не записано: " + err.Error())
	}
	msg := "оновлення IoT2050 підготовлено (" + s.version + " → " + req.confirm + ")"
	if on := m.WriteEnabled; on {
		msg += ": УЗЕ 0 кВт у роботі, запис повернеться сам після перезапуску"
	}
	s.writeEventDeduped(ctx, Event{TS: now, Severity: SevInfo, Code: EvUpdatePrepared, Message: msg,
		Context: map[string]any{"by": req.by, "to": req.confirm, "write_enabled": m.WriteEnabled}})
	return writeReply{OK: true}
}

// uiPrepareUpdate is POST /api/update/prepare for the update script on the
// device itself: loopback only, no console login.
func (s *Service) uiPrepareUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		To string `json:"to"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&body)
	reply := s.requestWrite(r.Context(), "prepare_update", "update-script", strings.TrimSpace(body.To), true)
	if !reply.OK {
		w.WriteHeader(http.StatusConflict)
	}
	uiJSON(w, reply)
}

// loopback: the request came from the device itself.
func loopback(r *http.Request) bool {
	ip := net.ParseIP(remoteIP(r))
	return ip != nil && ip.IsLoopback()
}

// cmdBusy: a one-shot start or stop still waits for the logger's answer.
func (s *Service) cmdBusy() bool {
	s.cmdMu.Lock()
	defer s.cmdMu.Unlock()
	for _, c := range s.cmds {
		if c.open() {
			return true
		}
	}
	return false
}
