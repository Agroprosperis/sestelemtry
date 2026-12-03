package edge

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// EvSwitchAuto journals what the cabinet switch started or stopped by
// itself, and why (ems_offgrid_island_generator.md §4.3 rule 8).
const EvSwitchAuto = "SWITCH_AUTO"

// autoBy is who the switch's own commands are from.
const autoBy = "edge: перемикач"

// The rows of rule 8 a start is remembered by, once per placing.
const (
	autoGrid   = "grid"
	autoIsland = "island"
	autoGen    = "gen"
	autoGenPV  = "gen_pv"
)

// noteConsoleAction: a stop from the console holds the switch's start
// until the switch passes OFF; a start from the console lifts it (§4.3
// rule 8 — else the switch would start at once what a person stopped).
func (s *Service) noteConsoleAction(req cmdRequest) {
	if strings.HasPrefix(req.by, "edge") {
		return
	}
	switch req.id {
	case CmdESSStop, CmdArrayStopESS, ActIslandStop:
		label := req.id
		if c, ok := oneShots[req.id]; ok {
			label = c.Label
		} else if l, ok := actionLabels[req.id]; ok {
			label = l
		}
		s.sess.autoHeld = "«" + label + "» (" + req.by + ")"
	case CmdESSStart, CmdArrayStartESS, CmdGenESSStart, ActIslandStart:
		s.sess.autoHeld = ""
	}
}

// switchAuto is §4.3 rule 8, once a tick while writing is on: the
// switch's position and the power mode start the battery, the island
// and the sun through the buttons' own gates, and stop the battery on
// the generator. Each start goes once per placing of the switch; what
// waits, and why, is the console's line.
func (s *Service) switchAuto(ctx context.Context, now time.Time, t Tick) {
	og, sup := s.cfg.Offgrid, s.supplyNow
	s.sess.autoNote = ""
	if !og.SwitchTransitionsEnabled || s.supply == nil {
		return
	}
	st := s.ctl.State()
	if st == WriteOff || st == WriteStopping {
		return
	}
	if s.sess.autoDone == nil {
		s.sess.autoDone = map[string]bool{}
	}
	// Starts come back by themselves now, so each latched stop sends its
	// stops anew, not once a session.
	if !s.ctl.StopAuto() {
		s.sess.autoStopSent = false
	}
	if !sup.Fresh {
		s.sess.autoNote = "автопуск не виконано: дані Encombi старші за 5 с"
		return
	}
	// The grid's and the generator's starts arm anew with the mode or
	// the switch; the island's only once the switch has left VSG, so a
	// stopped or failed island is not started again by itself.
	if sup.Mode != SupplyGrid || sup.Switch != SwitchPQ {
		delete(s.sess.autoDone, autoGrid)
		s.sess.autoPQSent = false
	}
	if sup.Mode != SupplyGenerator || sup.Switch != SwitchPQ {
		delete(s.sess.autoDone, autoGen)
		delete(s.sess.autoDone, autoGenPV)
	}
	if sup.Switch == SwitchPQ || sup.Switch == SwitchOff {
		delete(s.sess.autoDone, autoIsland)
	}
	if sup.Switch == SwitchOff {
		s.sess.autoHeld = ""
		if st == WriteStopped {
			s.sess.autoSawOff = true
		}
	}
	// A latched stop (a check, or the operator's stop on the grid) is
	// lifted by the switch passing OFF and back.
	if st == WriteStopped {
		if !s.sess.autoSawOff || sup.Switch == SwitchOff || sup.Switch == SwitchUnknown {
			s.sess.autoNote = "автопуск не виконано: запис зупинено: " + s.ctl.Reason() + " — поставте перемикач в OFF на кілька секунд і поверніть, або натисніть „Пуск“"
			return
		}
		s.liftStop(ctx, now, "перемикач пройшов через OFF")
		st = s.ctl.State()
	}

	switch {
	case sup.Mode == SupplyGrid && sup.Switch == SwitchPQ:
		s.autoGridStart(ctx, now, t, st)
	case sup.Mode == SupplyBlackout && sup.Switch == SwitchVSG:
		s.autoIslandStart(ctx, now, t, st)
	case sup.Mode == SupplyGenerator && sup.Switch == SwitchPQ:
		s.autoGenStart(ctx, now, t, st)
	case sup.Mode == SupplyGenerator && sup.Switch == SwitchOff:
		s.autoGenStop(ctx, now, st)
	}
}

// autoHeldNote is the console's line while a stop from the console holds.
func (s *Service) autoHeldNote() bool {
	if s.sess.autoHeld == "" {
		return false
	}
	s.sess.autoNote = "автопуск не виконано: зупинено кнопкою " + s.sess.autoHeld + " — поставте перемикач в OFF на кілька секунд і поверніть, або натисніть „Пуск“"
	return true
}

// autoGridStart is the row «Мережа, PQ»: the grid stable for
// auto_start_grid_stable — voltage on an incomer relay (РН1/РН2) without
// a break, the counter of «Напруга на вводі тримається» (§5.3, answer of
// 03.12.2026), so held before the incomer closed it starts at once — the
// battery stopped — 44365 = 0, its
// confirmation, 40199, as «Пуск УЗЕ» does; then the hold and the plan.
func (s *Service) autoGridStart(ctx context.Context, now time.Time, t Tick, st WriteState) {
	og, sup := s.cfg.Offgrid, s.supplyNow
	if st != WriteAwaitStart || !essStoppedOn(t) || s.autoHeldNote() {
		return
	}
	if s.sess.autoDone[autoGrid] {
		if c, ok := s.commandStatus(CmdESSStart); ok && c.State == CmdFailed {
			s.sess.autoNote = "автопуск УЗЕ не виконано: " + c.Error + " — натисніть „Пуск“ або поставте перемикач в OFF на кілька секунд і поверніть"
		}
		return
	}
	held := time.Duration(0)
	if !sup.IncomerSince.IsZero() {
		held = now.Sub(sup.IncomerSince)
	}
	if held < og.AutoStartGridStable {
		s.sess.autoNote = fmt.Sprintf("автопуск УЗЕ: напруга на вводі %.0f с із %.0f", held.Seconds(), og.AutoStartGridStable.Seconds())
		return
	}
	for _, id := range []string{CmdPCSPQ, CmdESSStart, CmdESSStop} {
		if c, ok := s.commandStatus(id); ok && c.open() {
			return
		}
	}
	if !pcsModePQ(t) {
		if s.sess.autoPQSent {
			s.sess.autoNote = "автопуск УЗЕ не виконано: режим PCS не став PQ (" + pcsModeText(t) + ")"
			return
		}
		s.sess.autoPQSent = true
		if r := s.onCommandRequest(ctx, now, cmdRequest{id: CmdPCSPQ, by: autoBy}); !r.OK {
			s.sess.autoNote = "автопуск УЗЕ не виконано: " + r.Error
		}
		return
	}
	s.sess.autoDone[autoGrid] = true
	if r := s.onCommandRequest(ctx, now, cmdRequest{id: CmdESSStart, by: autoBy}); !r.OK {
		s.sess.autoNote = "автопуск УЗЕ не виконано: " + r.Error + " — «Пуск УЗЕ» на консолі"
		return
	}
	s.autoJournal(ctx, now, SevInfo, fmt.Sprintf("пуск УЗЕ: перемикач у PQ, напруга на вводі %.0f с", og.AutoStartGridStable.Seconds()))
}

// autoIslandStart is the row «Знеструмлено, VSG»: the switch in VSG and
// the bus dead for island_switch_hold — «Пуск острова», one attempt per
// placing in VSG (a failed black start waits for OFF and VSG again).
func (s *Service) autoIslandStart(ctx context.Context, now time.Time, t Tick, st WriteState) {
	og, sup := s.cfg.Offgrid, s.supplyNow
	if st != WriteModeStop || s.sess.autoDone[autoIsland] || s.autoHeldNote() {
		return
	}
	if dead := now.Sub(sup.ModeSince); dead < og.IslandSwitchHold {
		s.sess.autoNote = fmt.Sprintf("автопуск острова: шина знеструмлена %.0f с із %.0f", dead.Seconds(), og.IslandSwitchHold.Seconds())
		return
	}
	if g := s.islandStartGate(now, t); !g.OK {
		s.sess.autoNote = "автопуск острова не виконано: " + g.Reason
		return
	}
	s.sess.autoDone[autoIsland] = true
	if r := s.onCommandRequest(ctx, now, cmdRequest{id: ActIslandStart, by: autoBy}); !r.OK {
		s.sess.autoNote = "автопуск острова не виконано: " + r.Error
		return
	}
	s.autoJournal(ctx, now, SevWarning, fmt.Sprintf("пуск острова: перемикач у VSG, шина знеструмлена %.0f с", og.IslandSwitchHold.Seconds()))
}

// autoGenStart is the row «Генератор, PQ»: the generator on the bus for
// auto_start_grid_stable — «Пуск УЗЕ з генератором» and «Пуск СЕС» (its
// ceiling from 0, §6 rule 9), each once per placing.
func (s *Service) autoGenStart(ctx context.Context, now time.Time, t Tick, st WriteState) {
	og, sup := s.cfg.Offgrid, s.supplyNow
	if s.autoHeldNote() {
		return
	}
	if held := now.Sub(sup.ModeSince); held < og.AutoStartGridStable {
		s.sess.autoNote = fmt.Sprintf("автопуск з генератором: генератор стабільно %.0f с із %.0f", held.Seconds(), og.AutoStartGridStable.Seconds())
		return
	}
	if !s.sess.autoDone[autoGen] && st == WriteModeStop {
		if g := s.genStartGate(t); !g.OK {
			s.sess.autoNote = "автопуск УЗЕ з генератором не виконано: " + g.Reason
		} else {
			s.sess.autoDone[autoGen] = true
			if r := s.onCommandRequest(ctx, now, cmdRequest{id: CmdGenESSStart, by: autoBy}); !r.OK {
				s.sess.autoNote = "автопуск УЗЕ з генератором не виконано: " + r.Error
			} else {
				s.autoJournal(ctx, now, SevWarning, fmt.Sprintf("пуск УЗЕ з генератором: перемикач у PQ, генератор стабільно %.0f с", og.AutoStartGridStable.Seconds()))
			}
		}
	}
	if s.sess.autoDone[autoGenPV] {
		return
	}
	for _, id := range []string{CmdPCSPQ, CmdGenESSStart, CmdESSStop} {
		if c, ok := s.commandStatus(id); ok && c.open() {
			return
		}
	}
	if pvRunningOn(t) {
		s.sess.autoDone[autoGenPV] = true
		return
	}
	if g := s.genPVStartGate(t); g.OK {
		s.sess.autoDone[autoGenPV] = true
		if r := s.onCommandRequest(ctx, now, cmdRequest{id: CmdPVStart, by: autoBy}); r.OK {
			s.autoJournal(ctx, now, SevInfo, "пуск СЕС з генератором: перемикач у PQ, стеля з 0")
		}
	}
}

// autoGenStop is the row «Генератор, OFF»: the switch in OFF for
// switch_off_hold stops the battery working with the generator; the sun
// stays under its ceiling (§6 rule 5).
func (s *Service) autoGenStop(ctx context.Context, now time.Time, st WriteState) {
	og, sup := s.cfg.Offgrid, s.supplyNow
	if st != WriteGenRun || !sup.SwitchHeld(now, SwitchOff, og.SwitchOffHold) {
		return
	}
	s.ctl.OperatorStopOffgrid(now, "перемикач в OFF")
	s.sendOneShot(ctx, now, oneShots[CmdESSStop], autoBy+" в OFF", true)
	s.autoJournal(ctx, now, SevWarning, fmt.Sprintf("зупинка УЗЕ з генератором: перемикач в OFF %.0f с; СЕС веде стеля", og.SwitchOffHold.Seconds()))
}

// liftStop ends a latched stop by the switch or by «Пуск» (§4.3 rule 8).
func (s *Service) liftStop(ctx context.Context, now time.Time, why string) {
	if !s.ctl.ClearStop(now, s.supplyNow.Mode, why) {
		return
	}
	s.sess.autoSawOff, s.sess.autoHeld = false, ""
	s.autoJournal(ctx, now, SevWarning, "зупинку знято: "+why)
}

func (s *Service) autoJournal(ctx context.Context, now time.Time, sev, msg string) {
	s.writeEventDeduped(ctx, Event{TS: now, Severity: sev, Code: EvSwitchAuto, Message: msg})
}
