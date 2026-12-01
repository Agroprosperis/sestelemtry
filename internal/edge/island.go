package edge

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// The island (ems_offgrid_island_generator.md §5): the battery forms
// the bus alone, in VSG. Entered and left only by the console's buttons
// with the PIN; the exit also runs on its own triggers (§5.3), which
// only ever stop. The pauses and waits of §5.1 are settings; the writer
// refuses 44365 = 1, 44360 and 44362 until the test order is approved,
// and the entry then fails at that step with its reason.
//
// The entry is a black start by one command, 44362 = 0, as Encombi does
// (§5.1); stepwise (44360 = 3 or 1, then 2) is the fallback. No 40199
// in VSG onto a dead bus, whatever the config: with several converters
// the start alone may short them (slide 35). No 44376 (§7).

// islStep is a step of the island's entry or exit.
type islStep string

// Island phases.
const (
	islPVZero    islStep = "pv_zero"     // 40378 = 0, the pause
	islESSStop   islStep = "ess_stop"    // 40198 if the battery still runs
	islVSG       islStep = "vsg"         // 44365 = 1 and the pause, before the black start
	islOneClick  islStep = "bs_one"      // 44362 = 0, until the island holds or the timeout
	islPrep      islStep = "bs_prep"     // stepwise: 44360 = 3 or 1, until 44361 = 2
	islVoltage   islStep = "bs_voltage"  // 44360 = 2, until 44361 = 4
	islBSCheck   islStep = "bs_check"    // until 40540 = 0 and the bus is live
	islRun       islStep = "run"         // the battery holds the bus
	islExitRef   islStep = "exit_ref"    // 40381 = 0 before the stop of an island that was up
	islExitBSOff islStep = "exit_bs_off" // 44360 = 0 before the stop, after a failed black start
	islExitStop  islStep = "exit_stop"   // 40198, until 40540 ≠ 0
	islExitPQ    islStep = "exit_pq"     // 44365 = 0, until 44364 = 0
)

// islandRefZeroWait: the exit waits this long at most for 40381 = 0.
const islandRefZeroWait = 5 * time.Second

// 44361, the black start's state (§5.4).
const (
	bsPreparing  = 1
	bsPrepared   = 2
	bsVoltageSet = 4
	bsFailed     = 5
)

var bsStatusLabels = map[int]string{
	0: "не ввімкнено", 1: "іде підготовка", 2: "підготовку завершено",
	3: "встановлюється напруга", 4: "напругу встановлено", 5: "невдача",
}

func bsStatus(t Tick) (int, bool) {
	v, ok := t.Values[keyBlackStartStatus]
	return int(v), ok
}

func bsStatusText(v int, ok bool) string {
	if !ok {
		return "44361 не прочитано"
	}
	label := bsStatusLabels[v]
	if label == "" {
		label = "невідоме значення"
	}
	return fmt.Sprintf("44361 = %d, %s", v, label)
}

// bsFailText is a black start that came back 5: the reason is alarm
// 1140's bits in 50005 (§5.1).
func bsFailText(t Tick) string {
	why := "чорний старт не вдався (44361 = 5)"
	v, ok := t.Values["sl_alarm_6"]
	if !ok {
		return why + "; 50005 не прочитано"
	}
	var bits []string
	for b := 0; b < 8; b++ {
		if uint16(v)&(1<<b) != 0 {
			bits = append(bits, fmt.Sprint(b))
		}
	}
	if len(bits) == 0 {
		return why + fmt.Sprintf("; 50005 = 0x%04X, розрядів причини немає", uint16(v))
	}
	return why + fmt.Sprintf("; причина — 50005 = 0x%04X, розряди %s", uint16(v), strings.Join(bits, ", "))
}

// Island events.
const (
	EvIslandStart   = "ISLAND_START"
	EvIslandStep    = "ISLAND_STEP"
	EvIslandFailed  = "ISLAND_START_FAILED"
	EvIslandUp      = "ISLAND_UP"
	EvIslandSocWarn = "ISLAND_SOC_WARN"
	EvIslandSocLow  = "ISLAND_SOC_LOW"
	EvIslandAlarm   = "ISLAND_ALARM"
	EvIslandExit    = "ISLAND_EXIT"
	EvIslandDone    = "ISLAND_DONE"
	// The battery holds the bus in VSG without «Пуск острова».
	EvIslandExternal = "ISLAND_EXTERNAL"
)

var islandPhaseLabels = map[islStep]string{
	islPVZero:    "стеля СЕС 0, пауза",
	islESSStop:   "зупинка УЗЕ",
	islVSG:       "режим VSG записано (44365 = 1)",
	islOneClick:  "чорний старт",
	islPrep:      "підготовка до чорного старту",
	islVoltage:   "встановлення напруги",
	islBSCheck:   "перевірка: 40540 = 0 і напруга шини",
	islRun:       "острів",
	islExitRef:   "опорна потужність 0 (40381 = 0)",
	islExitBSOff: "чорний старт вимкнено (44360 = 0)",
	islExitStop:  "зупинка УЗЕ (40198)",
	islExitPQ:    "режим PCS PQ (44365 = 0)",
}

// islandSeq is the island's sequence. Core loop only.
type islandSeq struct {
	phase    islStep
	since    time.Time
	by       string
	exitWhy  string
	warned   bool
	failedAt time.Time
	failWhy  string

	started time.Time // «Пуск острова»
	quick   bool      // the black start's quick preparation
	bsArmed bool      // a black start went out: 44360 = 0, 40198, 44365 = 0 on a failure
	bs      *int      // 44361 as last seen in the entry
	up      bool      // the island came up: its exit puts 40381 to 0 first
	// deepWarned: «заряд 20 %, дозволено до 10 %» went out (§5.2).
	deepWarned bool

	// One command (§5.1 after 30.11): 44361 before 44362 means nothing
	// until it moves; the island holds by the facts for islandHoldOK.
	bsBefore *int
	bsMoved  bool
	okSince  time.Time
	// What the journal has seen of the PCS, its converters and the bus.
	pcs   string
	run   *bool
	bus   bool
	force bool // the exit writes 44365 = 0 whatever 44364 reads
}

// islandHoldOK: VSG, the converters and the bus together this long are
// the island up (§5.1 п. 5).
const islandHoldOK = 3 * time.Second

var pcsModeLabels = map[string]string{"pq": "PQ", "vsg": "VSG", "mixed": "змішаний", "unknown": "невідомо"}

// islandPhaseLabel is the step for the consoles.
func (q islandSeq) phaseLabel() string {
	label := islandPhaseLabels[q.phase]
	if q.phase == islPrep {
		if q.quick {
			label += " (швидка)"
		} else {
			label += " (звичайна)"
		}
	}
	return label
}

// sinceStart is the time from «Пуск острова», for the journal.
func (q islandSeq) sinceStart(now time.Time) string {
	return fmt.Sprintf("%.0f с від початку входу", now.Sub(q.started).Seconds())
}

// islandStartGate is «Пуск острова» now (§4.4).
func (s *Service) islandStartGate(now time.Time, t Tick) Avail {
	og, sup := s.cfg.Offgrid, s.supplyNow
	switch {
	case !og.IslandActionsEnabled || s.supply == nil:
		return Avail{Reason: "дії острова вимкнені до відповіді вендора (offgrid.island_actions_enabled)"}
	case !og.BlackStart():
		return Avail{Reason: "вхід без чорного старту заборонений (offgrid.island_black_start: false): пуск 40199 у VSG на знеструмлену шину не пишеться"}
	case !s.bsReadable:
		return Avail{Reason: "у каталозі регістрів логера УЗЕ немає 44361 (black_start_status)"}
	case islandState(s.ctl.State()):
		return Avail{Reason: "острів уже запущено"}
	case !sup.Fresh:
		return Avail{Reason: "немає свіжих даних Encombi"}
	case sup.Mode != SupplyBlackout:
		return Avail{Reason: "лише на знеструмленій шині (живлення «Знеструмлено»)"}
	case !sup.SwitchHeld(now, SwitchVSG, og.IslandSwitchHold):
		return Avail{Reason: fmt.Sprintf("перемикач у VSG щонайменше %.0f с", og.IslandSwitchHold.Seconds())}
	case sup.Breaker(diT1) || sup.Breaker(diT2):
		return Avail{Reason: "вимикачі вводів 1QF і 2QF мають бути розімкнені"}
	case sup.Breaker(diGen):
		return Avail{Reason: "вимикач генератора має бути розімкнений"}
	case !sup.Breaker(diESS):
		return Avail{Reason: "вимикач УЗЕ має бути замкнений"}
	case t.SocPercent == nil || *t.SocPercent <= og.IslandStartMinSocPct:
		return Avail{Reason: fmt.Sprintf("заряд має бути вище %.0f %%", og.IslandStartMinSocPct)}
	case !essStoppedOn(t):
		return Avail{Reason: "УЗЕ має бути зупинена (40540)"}
	case s.ctl.State() != WriteModeStop:
		return Avail{Reason: offgridStartWait(s.ctl.State())}
	case !s.isl.failedAt.IsZero() && now.Sub(s.isl.failedAt) < og.IslandRetryAfter:
		at := s.isl.failedAt.Add(og.IslandRetryAfter).In(s.siteLoc())
		return Avail{Reason: "після невдалого пуску — не раніше " + at.Format("15:04")}
	}
	return open
}

// islandEntryView is the entry or the exit under way for the consoles;
// nil in the island itself and outside it.
func (s *Service) islandEntryView(t Tick) *IslandEntryStatus {
	q := s.isl
	if q.phase == "" || q.phase == islRun || !islandState(s.ctl.State()) {
		return nil
	}
	label := []rune(q.phaseLabel())
	if len(label) > 0 {
		label[0] = unicode.ToUpper(label[0])
	}
	e := &IslandEntryStatus{Step: string(q.phase), Label: string(label), Seconds: max(0, int(t.TS.Sub(q.since).Seconds())), BlackStart: true}
	if q.phase == islOneClick {
		e.Typical = "зазвичай 2–3 хв"
	}
	if v, ok := bsStatus(t); ok {
		e.Status, e.StatusLabel = &v, bsStatusLabels[v]
	} else if q.bs != nil {
		v := *q.bs
		e.Status, e.StatusLabel = &v, bsStatusLabels[v]
	}
	e.PCSMode = pcsModeLabels[pcsModeName(t)]
	if t.PCSShutdown != nil {
		run := !*t.PCSShutdown
		e.ESSRunning = &run
	}
	e.BusV = s.supplyNow.BusVoltageV
	return e
}

// entryFacts are the last 44361, 44364, 40540, the bus and 50005 for a
// failed or cancelled entry (§5.1 п. 8).
func (s *Service) entryFacts(t Tick) string {
	v, ok := bsStatus(t)
	run := "40540 не прочитано"
	if t.PCSShutdown != nil {
		run = map[bool]string{true: "40540 ≠ 0, перетворювачі стоять", false: "40540 = 0, перетворювачі працюють"}[*t.PCSShutdown]
	}
	bus := "шина: немає даних"
	if b := s.supplyNow.BusVoltageV; b != nil {
		bus = fmt.Sprintf("шина %.0f В", *b)
	}
	alarm := "50005 не прочитано"
	if w, ok := t.Values["sl_alarm_6"]; ok {
		alarm = fmt.Sprintf("50005 = 0x%04X", uint16(w))
	}
	return strings.Join([]string{bsStatusText(v, ok), pcsModeText(t), run, bus, alarm}, "; ")
}

// islandStopGate is «Зупинка острова» now: the island started by its
// button, in or on its way.
func (s *Service) islandStopGate() Avail {
	if st := s.ctl.State(); st == WriteIslandStart || st == WriteIsland {
		return open
	}
	return Avail{Reason: "острів не запущено цією кнопкою"}
}

// islandAction serves the two island buttons.
func (s *Service) islandAction(ctx context.Context, now time.Time, id, by string) cmdReply {
	t := s.lastTick.Load()
	if t == nil {
		return cmdReply{Error: "немає телеметрії"}
	}
	switch id {
	case ActIslandStart:
		if g := s.islandStartGate(now, *t); !g.OK {
			return cmdReply{Error: g.Reason}
		}
		if !s.ctl.IslandBegin(now, by) {
			return cmdReply{Error: "стан запису не дозволяє пуск острова"}
		}
		s.isl = islandSeq{phase: islPVZero, since: now, by: by, started: now}
		order := "чорний старт однією командою (44362)"
		switch og := s.cfg.Offgrid; {
		case !og.OneClick():
			order = "чорний старт покроково (44365 = 1, потім 44360)"
		case og.VSGFirst():
			order += ", перед ним 44365 = 1"
		}
		s.writeEventDeduped(ctx, Event{TS: now, Severity: SevWarning, Code: EvIslandStart,
			Message: "«Пуск острова» (" + by + "): стеля СЕС 0, далі кроки §5.1, " + order})
	case ActIslandStop:
		if g := s.islandStopGate(); !g.OK {
			return cmdReply{Error: g.Reason}
		}
		s.islandExit(ctx, now, *t, "«Зупинка острова» ("+by+")")
	}
	return cmdReply{OK: true}
}

func (s *Service) islandPhase(ctx context.Context, now time.Time, phase islStep) {
	s.islandPhaseNote(ctx, now, phase, "")
}

// islandPhaseNote moves to a step; note is the value written for it.
// Order Б's steps say when since the entry began (§5.1).
func (s *Service) islandPhaseNote(ctx context.Context, now time.Time, phase islStep, note string) {
	s.isl.phase, s.isl.since = phase, now
	msg := "острів: " + s.isl.phaseLabel()
	if note != "" {
		msg += ", " + note
	}
	msg += " — " + s.isl.sinceStart(now)
	s.writeEventDeduped(ctx, Event{TS: now, Severity: SevInfo, Code: EvIslandStep, Message: msg,
		Context: map[string]any{"phase": string(phase), "since_start_s": int(now.Sub(s.isl.started).Seconds())}})
}

// islandSend hands one of the sequence's writes to the logger; a write
// not sent fails the step.
func (s *Service) islandSend(ctx context.Context, now time.Time, id string) bool {
	r := s.sendOneShot(ctx, now, oneShots[id], "edge: острів ("+s.isl.by+")", true)
	return r.OK
}

// islandFailed: the step's command came back refused or unanswered.
func (s *Service) islandFailed(id string) (string, bool) {
	st, ok := s.commandStatus(id)
	if !ok || st.State != CmdFailed {
		return "", false
	}
	return st.Error, true
}

// islandFail ends an entry that did not come up (§5.1 п. 6): the battery
// stopped, back in PQ, the reason on the console; a new press only after
// the device off time.
func (s *Service) islandFail(ctx context.Context, now time.Time, t Tick, why string) {
	why += " · " + s.entryFacts(t)
	s.isl.failedAt, s.isl.failWhy = now, why
	s.writeEventDeduped(ctx, Event{TS: now, Severity: SevAlarm, Code: EvIslandFailed,
		Message: "острів не зібрано на кроці «" + s.isl.phaseLabel() + "»: " + why,
		Context: map[string]any{"phase": string(s.isl.phase), "reason": why}})
	s.islandExit(ctx, now, t, "невдалий пуск: "+why)
}

// islandExit runs §5.3: 40198, then 44365 = 0, then the power mode.
// An island that was up gets 40381 = 0 first (§5.2); after a black start
// began, 44360 = 0 goes first: the logger must not stay in its
// preparation (§5.1).
func (s *Service) islandExit(ctx context.Context, now time.Time, t Tick, why string) {
	s.ctl.IslandExit(now, why)
	s.isl.exitWhy = why
	s.writeEventDeduped(ctx, Event{TS: now, Severity: SevWarning, Code: EvIslandExit, Message: "вихід з острова: " + why})
	if s.isl.up {
		s.islandPhase(ctx, now, islExitRef)
		return
	}
	s.islandExitStop(ctx, now, t)
}

func (s *Service) islandExitStop(ctx context.Context, now time.Time, t Tick) {
	if s.isl.bsArmed {
		s.isl.bsArmed, s.isl.force = false, true
		s.islandSend(ctx, now, CmdBSOff)
		s.islandPhase(ctx, now, islExitBSOff)
		return
	}
	s.islandStopESS(ctx, now, t)
}

func (s *Service) islandStopESS(ctx context.Context, now time.Time, t Tick) {
	if !essStoppedOn(t) {
		s.islandSend(ctx, now, CmdIslandESSStop)
		s.islandPhase(ctx, now, islExitStop)
		return
	}
	s.islandToPQ(ctx, now, t)
}

// islandToPQ writes 44365 = 0 unless the PCS reads PQ; after a black
// start always (§5.1 п. 7): the logger took 44365 = 1 without 44364
// showing it on 30.11.
func (s *Service) islandToPQ(ctx context.Context, now time.Time, t Tick) {
	if !pcsModePQ(t) || s.isl.force {
		s.islandSend(ctx, now, CmdPCSPQ)
	}
	s.islandPhase(ctx, now, islExitPQ)
}

// islandDone follows a confirmed battery stop. §8: the incomers close by
// a button with no interlock, so the console says when one may close.
func (s *Service) islandDone(ctx context.Context, now time.Time, note string) {
	reason := "острів завершено: " + s.isl.exitWhy
	if note == "" {
		reason += " — УЗЕ зупинена і в PQ, можна вмикати ввід"
	} else {
		reason += " — УЗЕ зупинена, але " + note + "; перевірте режим PCS перед вмиканням вводу"
	}
	s.ctl.IslandDone(now, reason)
	s.isl = islandSeq{failedAt: s.isl.failedAt, failWhy: s.isl.failWhy}
	s.writeEventDeduped(ctx, Event{TS: now, Severity: SevInfo, Code: EvIslandDone, Message: reason})
}

// islandExitWhy is a §5.3 trigger while the island runs, or "".
func (s *Service) islandExitWhy(now time.Time, t Tick) string {
	og, sup := s.cfg.Offgrid, s.supplyNow
	switch {
	case sup.Fresh && sup.Switch != SwitchVSG && sup.Switch != SwitchUnknown && now.Sub(sup.SwitchSince) >= og.IslandSwitchHold:
		return "перемикач на шафі не у VSG"
	case sup.Breaker(diT1) || sup.Breaker(diT2):
		return "замкнувся вимикач вводу"
	case sup.Breaker(diGen):
		return "замкнувся вимикач генератора"
	case t.SocPercent != nil && *t.SocPercent <= s.islandFloorPct():
		return fmt.Sprintf("заряд %.1f %% дійшов до %.0f %%", *t.SocPercent, s.islandFloorPct())
	case essStoppedOn(t):
		return "УЗЕ зупинилась (40540)"
	}
	return ""
}

// islandStep advances the sequence once a second, before the controller.
func (s *Service) islandStep(ctx context.Context, now time.Time, t Tick) {
	s.bsReads.Store(s.bsReadWanted())
	if !islandState(s.ctl.State()) {
		return
	}
	sup := s.supplyNow
	elapsed := now.Sub(s.isl.since)
	busLive := sup.Fresh && sup.BusVoltageV != nil && *sup.BusVoltageV >= s.cfg.Encombi.BusLiveMinV
	switch s.isl.phase {
	case islPVZero, islESSStop, islVSG, islOneClick, islPrep, islVoltage, islBSCheck:
		// A breaker closed onto the bus or the switch taken away while
		// coming up: stop at once.
		if why := s.islandExitWhy(now, t); why != "" && !(why == "УЗЕ зупинилась (40540)") {
			s.islandFail(ctx, now, t, why)
			return
		}
	}
	switch s.isl.phase {
	case islOneClick, islPrep, islVoltage, islBSCheck:
		// Every change of 44361 goes to the journal (§5.1).
		if v, ok := bsStatus(t); ok && (s.isl.bs == nil || *s.isl.bs != v) {
			s.isl.bs = &v
			s.writeEventDeduped(ctx, Event{TS: now, Severity: SevInfo, Code: EvIslandStep,
				Message: "острів: " + bsStatusText(v, ok) + " — " + s.isl.sinceStart(now),
				Context: map[string]any{"44361": v, "since_start_s": int(now.Sub(s.isl.started).Seconds())}})
		}
	}
	switch s.isl.phase {
	case islVSG, islOneClick, islPrep, islVoltage, islBSCheck:
		s.islandWatch(ctx, now, t, busLive)
	}
	switch s.isl.phase {
	case islPVZero:
		s.islandStepPVZero(ctx, now, t, elapsed)
	case islESSStop:
		s.islandStepESSStop(ctx, now, t, elapsed)
	case islVSG:
		s.islandStepVSG(ctx, now, t, elapsed)
	case islOneClick:
		s.islandStepOneClick(ctx, now, t, elapsed, busLive)
	case islPrep:
		s.islandStepPrep(ctx, now, t, elapsed)
	case islVoltage:
		s.islandStepVoltage(ctx, now, t, elapsed)
	case islBSCheck:
		s.islandStepBSCheck(ctx, now, t, elapsed, busLive)
	case islExitRef:
		s.islandStepExitRef(ctx, now, t, elapsed)
	case islExitBSOff:
		s.islandStepExitBSOff(ctx, now, t, elapsed)
	case islRun:
		s.islandRun(ctx, now, t)
	case islExitStop:
		s.islandStepExitStop(ctx, now, t, elapsed)
	case islExitPQ:
		s.islandStepExitPQ(ctx, now, t, elapsed)
	}
}

// islandStepPVZero is the pause after the PV ceiling 0, then the battery stop.
func (s *Service) islandStepPVZero(ctx context.Context, now time.Time, t Tick, elapsed time.Duration) {
	if elapsed < s.cfg.Offgrid.IslandStepPause {
		return
	}
	if !essStoppedOn(t) {
		if s.islandSend(ctx, now, CmdIslandESSStop) {
			s.islandPhase(ctx, now, islESSStop)
		} else {
			s.islandFail(ctx, now, t, "зупинку УЗЕ не надіслано")
		}
		return
	}
	s.islandToBlackStart(ctx, now, t)
}

// islandStepESSStop waits for the battery stop before the black start.
func (s *Service) islandStepESSStop(ctx context.Context, now time.Time, t Tick, elapsed time.Duration) {
	switch {
	case essStoppedOn(t):
		s.islandToBlackStart(ctx, now, t)
	case elapsed > s.cfg.Offgrid.IslandStopTimeout:
		s.islandFail(ctx, now, t, "УЗЕ не зупинилась")
	}
}

// islandStepVSG is the pause after 44365 = 1, then the black start.
func (s *Service) islandStepVSG(ctx context.Context, now time.Time, t Tick, elapsed time.Duration) {
	og := s.cfg.Offgrid
	if err, failed := s.islandFailed(CmdPCSVSG); failed {
		why := "44365 = 1 не записано: " + err
		if err == errNotWritable.Error() {
			why = "запис 44365 = 1 (VSG) заборонений до погодження порядку тесту (offgrid.island_vsg_allowed)"
		}
		s.islandFail(ctx, now, t, why)
		return
	}
	// 44364 is not waited for (§5.1): the pause, then the black start.
	switch {
	case elapsed < og.IslandStepPause:
	case og.OneClick():
		s.islandOneClick(ctx, now, t)
	default:
		s.islandPrep(ctx, now, t, s.quickPrep(now))
	}
}

// islandStepOneClick waits for VSG, the converters and the bus after 44362 = 0.
func (s *Service) islandStepOneClick(ctx context.Context, now time.Time, t Tick, elapsed time.Duration, busLive bool) {
	if err, failed := s.islandFailed(CmdBSOneClick); failed {
		why := "44362 = 0: логер відповів помилкою — " + err
		if err == errNotWritable.Error() {
			why = "запис 44362 = 0 (чорний старт) заборонений до погодження порядку тесту (offgrid.island_vsg_allowed)"
		}
		s.islandFail(ctx, now, t, why)
		return
	}
	v, ok := bsStatus(t)
	switch {
	case !ok:
	case s.isl.bsBefore == nil:
		s.isl.bsBefore = &v
	case v != *s.isl.bsBefore:
		s.isl.bsMoved = true
	}
	switch {
	case s.isl.bsMoved && v == bsFailed:
		s.islandFail(ctx, now, t, bsFailText(t))
	case pcsModeVSG(t) && !essStoppedOn(t) && busLive:
		if s.isl.okSince.IsZero() {
			s.isl.okSince = now
		}
		if now.Sub(s.isl.okSince) >= islandHoldOK {
			s.islandUp(ctx, now, t)
		}
	default:
		s.isl.okSince = time.Time{}
		if elapsed > s.cfg.Offgrid.IslandOneClickTimeout {
			s.islandFail(ctx, now, t, fmt.Sprintf("за %.0f хв після 44362 немає разом VSG, перетворювачів і напруги шини",
				s.cfg.Offgrid.IslandOneClickTimeout.Minutes()))
		}
	}
}

// islandStepPrep waits for 44361 = 2 after 44360 = 3 or 1.
func (s *Service) islandStepPrep(ctx context.Context, now time.Time, t Tick, elapsed time.Duration) {
	og := s.cfg.Offgrid
	id, limit := CmdBSNormal, og.IslandPrepTimeout
	if s.isl.quick {
		id, limit = CmdBSQuick, og.IslandQuickPrepTimeout
	}
	if err, failed := s.islandFailed(id); failed {
		if s.isl.quick {
			s.islandSlowPrep(ctx, now, t, "запис 44360 = 3: "+err)
			return
		}
		s.islandFail(ctx, now, t, "44360 = 1 не записано: "+err)
		return
	}
	v, ok := bsStatus(t)
	switch {
	case ok && v == bsFailed:
		s.islandFail(ctx, now, t, bsFailText(t))
	case ok && v == bsPrepared:
		if s.islandSend(ctx, now, CmdBSVoltage) {
			s.islandPhaseNote(ctx, now, islVoltage, "44360 = 2")
		} else {
			s.islandFail(ctx, now, t, "44360 = 2 не надіслано")
		}
	case s.isl.quick && elapsed >= og.IslandQuickPrepAck && !(ok && (v == bsPreparing || v == bsPrepared)):
		s.islandSlowPrep(ctx, now, t, fmt.Sprintf("за %.0f с %s", og.IslandQuickPrepAck.Seconds(), bsStatusText(v, ok)))
	case elapsed > limit:
		s.islandFail(ctx, now, t, fmt.Sprintf("підготовка до чорного старту не завершилась за %.0f хв (%s)", limit.Minutes(), bsStatusText(v, ok)))
	}
}

// islandStepVoltage waits for 44361 = 4 after 44360 = 2.
func (s *Service) islandStepVoltage(ctx context.Context, now time.Time, t Tick, elapsed time.Duration) {
	if err, failed := s.islandFailed(CmdBSVoltage); failed {
		s.islandFail(ctx, now, t, "44360 = 2 не записано: "+err)
		return
	}
	v, ok := bsStatus(t)
	switch {
	case ok && v == bsFailed:
		s.islandFail(ctx, now, t, bsFailText(t))
	case ok && v == bsVoltageSet:
		s.islandPhase(ctx, now, islBSCheck)
	case elapsed > s.cfg.Offgrid.IslandVoltageTimeout:
		s.islandFail(ctx, now, t, fmt.Sprintf("напругу не встановлено за %.0f хв (%s)", s.cfg.Offgrid.IslandVoltageTimeout.Minutes(), bsStatusText(v, ok)))
	}
}

// islandStepBSCheck: 44361 = 4, then the converters and the bus (§5.1 4в).
func (s *Service) islandStepBSCheck(ctx context.Context, now time.Time, t Tick, elapsed time.Duration, busLive bool) {
	// No 40199 after the black start: the vendor's slide shows none,
	// and stopped converters at 44361 = 4 are a failure (§5.1 4в).
	v, ok := bsStatus(t)
	switch {
	case ok && v == bsFailed:
		s.islandFail(ctx, now, t, bsFailText(t))
	case !essStoppedOn(t) && busLive:
		s.islandUp(ctx, now, t)
	case elapsed > s.cfg.Offgrid.IslandStartTimeout:
		s.islandFail(ctx, now, t, fmt.Sprintf("44361 = 4, але за %.0f хв немає 40540 = 0 і напруги шини; 40199 після чорного старту не пишеться",
			s.cfg.Offgrid.IslandStartTimeout.Minutes()))
	}
}

// islandStepExitRef waits for 40381 = 0 before the stop (§5.2).
func (s *Service) islandStepExitRef(ctx context.Context, now time.Time, t Tick, elapsed time.Duration) {
	// The writer may be slow or refuse it, the stop goes on regardless.
	if fb, ok := s.feedback(regESSPower); (ok && fb.Kw == 0 && !fb.At.Before(s.isl.since) && (fb.OK || fb.Tolerated)) || elapsed >= islandRefZeroWait {
		s.islandExitStop(ctx, now, t)
	}
}

// islandStepExitBSOff: 44360 = 0 answered, then 40198.
func (s *Service) islandStepExitBSOff(ctx context.Context, now time.Time, t Tick, elapsed time.Duration) {
	if st, ok := s.commandStatus(CmdBSOff); ok && st.Answer == AnswerPending && elapsed <= commandAnswerTimeout {
		return
	}
	// After a black start 40198 goes whatever 40540 says: converters
	// may be half up (§5.1: 44360 = 0, 40198, 44365 = 0).
	s.islandSend(ctx, now, CmdIslandESSStop)
	s.islandPhase(ctx, now, islExitStop)
}

// islandStepExitStop waits for 40540, then PQ.
func (s *Service) islandStepExitStop(ctx context.Context, now time.Time, t Tick, elapsed time.Duration) {
	switch {
	case essStoppedOn(t):
		s.islandToPQ(ctx, now, t)
	case elapsed > s.cfg.Offgrid.IslandStopTimeout:
		s.writeEventDeduped(ctx, Event{TS: now, Severity: SevAlarm, Code: EvIslandAlarm,
			Message: "вихід з острова: УЗЕ не зупинилась за " + s.cfg.Offgrid.IslandStopTimeout.String() + " — потрібна людина"})
	}
}

// islandStepExitPQ waits for 44364 = 0, then the sequence is done.
func (s *Service) islandStepExitPQ(ctx context.Context, now time.Time, t Tick, elapsed time.Duration) {
	switch {
	case pcsModePQ(t):
		s.islandDone(ctx, now, "")
	case elapsed > s.cfg.Offgrid.IslandVSGTimeout:
		s.islandDone(ctx, now, "44364 не став 0: "+pcsModeText(t))
	}
}

// islandRun is §5.2: watch, warn, and leave only on a §5.3 trigger.
func (s *Service) islandRun(ctx context.Context, now time.Time, t Tick) {
	og, sup := s.cfg.Offgrid, s.supplyNow
	if why := s.islandExitWhy(now, t); why != "" {
		if t.SocPercent != nil && *t.SocPercent <= s.islandFloorPct() {
			s.writeEventDeduped(ctx, Event{TS: now, Severity: SevAlarm, Code: EvIslandSocLow,
				Message: "острів: " + why + " — зупинка УЗЕ"})
		}
		s.islandExit(ctx, now, t, why)
		return
	}
	// With a permission the usual floor only warns (§5.2).
	if d := s.deep.status; d != nil && t.SocPercent != nil && *t.SocPercent <= og.IslandSocFloorPct && !s.isl.deepWarned {
		s.isl.deepWarned = true
		s.writeEventDeduped(ctx, Event{TS: now, Severity: SevAlarm, Code: EvIslandSocWarn,
			Message: fmt.Sprintf("острів: заряд %.0f %%, дозволено до %.0f %%", og.IslandSocFloorPct, d.FloorPct)})
	}
	if t.SocPercent != nil && *t.SocPercent <= og.IslandSocWarnPct && !s.isl.warned {
		s.isl.warned = true
		s.writeEventDeduped(ctx, Event{TS: now, Severity: SevWarning, Code: EvIslandSocWarn,
			Message: fmt.Sprintf("острів: заряд %.1f %% — запускайте генератор", *t.SocPercent)})
	}
	// Alarms, not stops: stopping the island would cut the elevator off.
	var alarms []string
	if !sup.Fresh {
		alarms = append(alarms, "немає свіжих даних Encombi")
	}
	if t.SLAlarmActive() {
		words, _ := t.SLAlarmWords()
		alarms = append(alarms, "аварія SmartLogger ["+strings.Join(slAlarmHex(words), " ")+"]")
	}
	if !pcsModeVSG(t) {
		alarms = append(alarms, "режим PCS не VSG ("+pcsModeText(t)+")")
	}
	if s.islandRefKw(now, t) == nil {
		alarms = append(alarms, "40392 не оновлюється — опорна потужність 40381 не пишеться")
	}
	if len(alarms) > 0 {
		s.writeEventDeduped(ctx, Event{TS: now, Severity: SevAlarm, Code: EvIslandAlarm,
			Message: "острів: " + strings.Join(alarms, "; ") + " — рішення за людиною"})
	}
}

// islandUp: the battery holds the bus. The sun is started, the load goes
// on in parts; 40381 repeats the battery's power from the next write
// (§5.2). 44376 is not written (§7).
func (s *Service) islandUp(ctx context.Context, now time.Time, t Tick) {
	og, sup := s.cfg.Offgrid, s.supplyNow
	if !pvRunningOn(t) {
		s.islandSend(ctx, now, CmdIslandPVStart)
	}
	s.ctl.IslandPVOn()
	s.ctl.IslandUp(now)
	s.isl.since, s.isl.phase, s.isl.bsArmed, s.isl.up = now, islRun, false, true
	s.writeEventDeduped(ctx, Event{TS: now, Severity: SevInfo, Code: EvIslandUp,
		Message: fmt.Sprintf("острів зібрано: шина %.0f В, навантаження вмикати частинами, разом не більше %.0f кВт",
			*sup.BusVoltageV, og.IslandPowerMaxKw)})
}

// islandOneClick is the black start by one command (§5.1 after 30.11):
// 44361 as it stood before goes to the journal on its own line, then
// 44362 = 0.
func (s *Service) islandOneClick(ctx context.Context, now time.Time, t Tick) {
	before := "44361 не прочитано"
	if v, ok := bsStatus(t); ok {
		s.isl.bsBefore = &v
		before = bsStatusText(v, ok)
	}
	s.writeEventDeduped(ctx, Event{TS: now, Severity: SevInfo, Code: EvIslandStep,
		Message: "острів: перед чорним стартом " + before + " — це ще не успіх і не невдача; " + s.isl.sinceStart(now)})
	s.isl.bsArmed = true
	if !s.islandSend(ctx, now, CmdBSOneClick) {
		s.islandFail(ctx, now, t, "44362 = 0 не надіслано")
		return
	}
	s.islandPhaseNote(ctx, now, islOneClick, "44362 = 0")
}

// islandWatch journals each change of 44364 and 40540 and the bus coming
// live while order Б comes up (§5.1), with the time from the press.
func (s *Service) islandWatch(ctx context.Context, now time.Time, t Tick, busLive bool) {
	note := func(msg string) {
		s.writeEventDeduped(ctx, Event{TS: now, Severity: SevInfo, Code: EvIslandStep,
			Message: "острів: " + msg + " — " + s.isl.sinceStart(now)})
	}
	if pcs := pcsModeName(t); pcs != s.isl.pcs {
		if s.isl.pcs != "" {
			note("режим PCS " + pcsModeLabels[pcs] + " (" + pcsModeText(t) + ")")
		}
		s.isl.pcs = pcs
	}
	run := !essStoppedOn(t)
	if s.isl.run != nil && *s.isl.run != run {
		note(map[bool]string{true: "перетворювачі працюють (40540 = 0)", false: "перетворювачі стоять (40540 ≠ 0)"}[run])
	}
	s.isl.run = &run
	if busLive && !s.isl.bus {
		note(fmt.Sprintf("на шині напруга %.0f В", *s.supplyNow.BusVoltageV))
	}
	s.isl.bus = busLive
}

// quickPrep: the bus went dead, as this edge saw, no longer ago than the
// quick preparation allows (§5.1); unseen — the normal one.
func (s *Service) quickPrep(now time.Time) bool {
	d := s.supplyNow.DeadSince
	return !d.IsZero() && now.Sub(d) <= s.cfg.Offgrid.IslandQuickPrepMaxDead
}

// islandPrep is step 4а of the stepwise black start: the preparation.
func (s *Service) islandPrep(ctx context.Context, now time.Time, t Tick, quick bool) {
	id, note := CmdBSNormal, "44360 = 1"
	if quick {
		id, note = CmdBSQuick, "44360 = 3"
	}
	s.isl.quick, s.isl.bsArmed = quick, true
	if !s.islandSend(ctx, now, id) {
		s.islandFail(ctx, now, t, note+" не надіслано")
		return
	}
	s.islandPhaseNote(ctx, now, islPrep, note)
}

// islandSlowPrep: the logger took no quick preparation; the normal one
// follows, and the entry goes on (§5.1).
func (s *Service) islandSlowPrep(ctx context.Context, now time.Time, t Tick, why string) {
	s.isl.quick = false
	s.writeEventDeduped(ctx, Event{TS: now, Severity: SevWarning, Code: EvIslandStep,
		Message: "острів: швидку підготовку логер не прийняв, іде звичайна (" + why + ")"})
	if !s.islandSend(ctx, now, CmdBSNormal) {
		s.islandFail(ctx, now, t, "44360 = 1 не надіслано")
		return
	}
	s.islandPhaseNote(ctx, now, islPrep, "44360 = 1")
}

// islandToBlackStart follows the battery's stop: by default 44362 = 0
// at once — Encombi writes no 44365 = 1 on its way in; 44365 = 1 and the
// pause first by the stepwise start or when configured (§5.1 п. 3).
func (s *Service) islandToBlackStart(ctx context.Context, now time.Time, t Tick) {
	if !s.cfg.Offgrid.VSGFirst() {
		s.islandOneClick(ctx, now, t)
		return
	}
	if pcsModeVSG(t) {
		s.islandPhase(ctx, now, islVSG)
		return
	}
	if !s.islandSend(ctx, now, CmdPCSVSG) {
		s.islandFail(ctx, now, t, "44365 = 1 не надіслано")
		return
	}
	s.islandPhase(ctx, now, islVSG)
}

// bsReadWanted: 44361 is read once a second through the entry, and while
// this edge sees the bus dead or in the island (§7).
func (s *Service) bsReadWanted() bool {
	switch s.isl.phase {
	case islPVZero, islESSStop, islVSG, islOneClick, islPrep, islVoltage, islBSCheck:
		if islandState(s.ctl.State()) {
			return true
		}
	}
	sup := s.supplyNow
	return sup.Fresh && (sup.Mode == SupplyBlackout || sup.Mode == SupplyIsland)
}
