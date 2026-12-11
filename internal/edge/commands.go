package edge

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/nesh/sestelemetry/internal/modbusclient"
)

// One-shot start/stop commands (ems_sl_write_cutover.md, approved
// 04.11.2026, §3, §4, §12.1): one button, one FC06 write of 0, once,
// never from the manual mode or the automaton. The registers are
// write-only, so the feedback is the logger's answer, then the
// equipment's state.
const (
	CmdPVStart       = "pv_start"
	CmdPVStop        = "pv_stop"
	CmdESSStart      = "ess_start"
	CmdESSStop       = "ess_stop"
	CmdArrayStartPV  = "array_start_pv"
	CmdArrayStopPV   = "array_stop_pv"
	CmdArrayStartESS = "array_start_ess"
	CmdArrayStopESS  = "array_stop_ess"
	// CmdPCSPQ sets the battery PCS to PQ (44365 = 0) before its start;
	// the edge sends it itself (cutover §12.7).
	CmdPCSPQ = "pcs_pq"
	// CmdGenESSStart is «Пуск УЗЕ з генератором» (offgrid §4.4): PQ,
	// its confirmation, then 40199; the generator control follows.
	CmdGenESSStart = "gen_ess_start"
	// The island sequence's own writes (offgrid §5.1, §5.3); no button
	// sends them directly. 44365 = 1 is refused by the writer until the
	// test order is approved. No battery start: the island comes up by
	// the black start alone.
	CmdPCSVSG        = "pcs_vsg"
	CmdIslandESSStop = "island_ess_stop"
	CmdIslandPVStart = "island_pv_start"
	// The stepwise black start 44360 (offgrid §5.1, §7): 3 quick, 1
	// normal preparation, 2 voltage, 0 off.
	CmdBSQuick   = "bs_quick"
	CmdBSNormal  = "bs_normal"
	CmdBSVoltage = "bs_voltage"
	CmdBSOff     = "bs_off"
	// CmdBSOneClick is the black start by one command, 44362 = 0 (§5.1,
	// the default way, as Encombi enters).
	CmdBSOneClick = "bs_one_click"
)

// The black start on the battery logger (offgrid §7): 44360, 44361;
// 44362 by one command.
const (
	regBlackStart       = 44360
	regBlackStartOne    = 44362
	keyBlackStartStatus = "black_start_status"
)

// Island buttons: sequences, not single writes.
const (
	ActIslandStart = "island_start"
	ActIslandStop  = "island_stop"
)

// oneShotValue is what a one-shot writes when it is not 0.
var oneShotValue = map[string]uint16{CmdPCSVSG: 1, CmdBSQuick: 3, CmdBSNormal: 1, CmdBSVoltage: 2}

// internalOneShots go out only from a sequence, never from a request.
var internalOneShots = map[string]bool{
	CmdPCSVSG: true, CmdIslandESSStop: true, CmdIslandPVStart: true,
	CmdBSQuick: true, CmdBSNormal: true, CmdBSVoltage: true, CmdBSOff: true, CmdBSOneClick: true,
}

// islandRegisterWrite is a write of the black start: which command may
// put what into 44360 and 44362 (offgrid §7).
func islandRegisterWrite(id string, addr, value uint16) bool {
	switch id {
	case CmdBSQuick, CmdBSNormal, CmdBSVoltage, CmdBSOff:
		return addr == regBlackStart && value == oneShotValue[id]
	case CmdBSOneClick:
		return addr == regBlackStartOne && value == 0
	}
	return false
}

const (
	commandConfirmWindow = 3 * time.Minute
	// 44364 must read PQ this soon after 44365 = 0, or no start goes out.
	pcsModeConfirmWindow = 30 * time.Second
	// A writer that has not answered by then (stuck dialing) counts as
	// no answer, so nothing waits on it forever.
	commandAnswerTimeout = 15 * time.Second
	// An ESS array stop is judged this long after the logger took it:
	// it also tells whether the sun stayed up (cutover §3).
	arrayStopObserveAfter = 30 * time.Second
	pvRunningKw           = 2.0 // 40388 above this: PV in operation (cutover §12.1)
	pvStoppedKw           = 0.5 // 40388 at 0
)

// Stage 1, the logger's answer to the write.
const (
	AnswerPending    = "pending"
	AnswerAccepted   = "accepted"
	AnswerRefused    = "refused"
	AnswerNoResponse = "no_response"
	AnswerNotSent    = "not_sent"
)

// Stage 2, the equipment's state.
const (
	CmdWaiting      = "waiting"
	CmdConfirmed    = "confirmed"
	CmdNotConfirmed = "not_confirmed"
	CmdFailed       = "failed"
)

const (
	EvCmdSent          = "SL_COMMAND_SENT"
	EvCmdRefused       = "SL_COMMAND_REFUSED"
	EvCmdNoResponse    = "SL_COMMAND_NO_RESPONSE"
	EvCmdConfirmed     = "SL_COMMAND_CONFIRMED"
	EvCmdNotConfirmed  = "SL_COMMAND_NOT_CONFIRMED"
	EvArrayStopPVCheck = "ESS_ARRAY_STOP_PV_CHECK"
	EvPVWriteRefused   = "PV_WRITE_REFUSED"
	EvPVWriteAccepted  = "PV_WRITE_ACCEPTED"
	EvESSWriteRefused  = "ESS_WRITE_REFUSED"
	EvESSWriteAccepted = "ESS_WRITE_ACCEPTED"
	EvPVNotRunning     = "PV_NOT_RUNNING"
)

type oneShot struct {
	ID       string
	Addr     uint16
	Role     DeviceRole
	Label    string
	Opposite string
	Start    bool
	Target   string // "pv" | "ess": the equipment its confirmation watches
}

var oneShots = map[string]oneShot{
	CmdPVStart:       {CmdPVStart, 40197, RolePV, "Пуск СЕС", CmdPVStop, true, "pv"},
	CmdPVStop:        {CmdPVStop, 40196, RolePV, "Зупинка СЕС", CmdPVStart, false, "pv"},
	CmdESSStart:      {CmdESSStart, 40199, RoleESS, "Пуск УЗЕ", CmdESSStop, true, "ess"},
	CmdESSStop:       {CmdESSStop, 40198, RoleESS, "Зупинка УЗЕ", CmdESSStart, false, "ess"},
	CmdArrayStartPV:  {CmdArrayStartPV, 40200, RolePV, "Пуск масиву (логер СЕС)", CmdArrayStopPV, true, "pv"},
	CmdArrayStopPV:   {CmdArrayStopPV, 40201, RolePV, "Зупинка масиву (логер СЕС)", CmdArrayStartPV, false, "pv"},
	CmdArrayStartESS: {CmdArrayStartESS, 40200, RoleESS, "Пуск масиву (логер УЗЕ)", CmdArrayStopESS, true, "ess"},
	CmdArrayStopESS:  {CmdArrayStopESS, 40201, RoleESS, "Зупинка масиву (логер УЗЕ)", CmdArrayStartESS, false, "ess"},
	CmdPCSPQ:         {CmdPCSPQ, regPCSMode, RoleESS, "Режим PCS: PQ", "", false, "pcs"},
	CmdGenESSStart:   {CmdGenESSStart, 40199, RoleESS, "Пуск УЗЕ з генератором", CmdESSStop, true, "ess"},

	CmdPCSVSG:        {CmdPCSVSG, regPCSMode, RoleESS, "Режим PCS: VSG (острів)", "", false, "pcs_vsg"},
	CmdIslandESSStop: {CmdIslandESSStop, 40198, RoleESS, "Зупинка УЗЕ (острів)", "", false, "ess"},
	CmdIslandPVStart: {CmdIslandPVStart, 40197, RolePV, "Пуск СЕС (острів)", "", true, "pv"},

	// The logger's answer is their whole confirmation: the entry watches
	// 44361 itself.
	CmdBSQuick:    {CmdBSQuick, regBlackStart, RoleESS, "Чорний старт: швидка підготовка (44360 = 3)", "", false, "answer"},
	CmdBSNormal:   {CmdBSNormal, regBlackStart, RoleESS, "Чорний старт: підготовка (44360 = 1)", "", false, "answer"},
	CmdBSVoltage:  {CmdBSVoltage, regBlackStart, RoleESS, "Чорний старт: встановлення напруги (44360 = 2)", "", false, "answer"},
	CmdBSOff:      {CmdBSOff, regBlackStart, RoleESS, "Чорний старт вимкнено (44360 = 0)", "", false, "answer"},
	CmdBSOneClick: {CmdBSOneClick, regBlackStartOne, RoleESS, "Чорний старт однією командою (44362 = 0)", "", false, "answer"},
}

// pinCommands are the off-grid buttons: each takes the device PIN, as
// turning writing on does (offgrid §4.4).
var pinCommands = map[string]bool{CmdGenESSStart: true, ActIslandStart: true, ActIslandStop: true, ActDeepAllow: true, ActDeepCancel: true}

// oneShotAddr: the start/stop registers an FC06 may go to. 40202/40203
// (the same start/stop pair with a confusing 0/1) never.
func oneShotAddr(addr uint16) bool { return addr >= 40196 && addr <= 40201 }

// window is how long a command's confirmation is waited for.
func (c oneShot) window() time.Duration {
	if c.Target == "pcs" || c.Target == "pcs_vsg" {
		return pcsModeConfirmWindow
	}
	return commandConfirmWindow
}

// pcsModeVSG: 44364 reads 1, the PCS forms the bus itself.
func pcsModeVSG(t Tick) bool {
	v, ok := t.Values["pcs_working_mode"]
	return ok && v == 1
}

// pcsModePQ: 44364 reads 0, the PCS works with the grid (cutover §12.7).
func pcsModePQ(t Tick) bool {
	v, ok := t.Values["pcs_working_mode"]
	return ok && v == 0
}

// pcsModeName names 44364 for the consoles: 0 PQ, 1 VSG, 2 and 3 a part
// of the PCS in VSG, 65535 or no reading unknown.
func pcsModeName(t Tick) string {
	v, ok := t.Values["pcs_working_mode"]
	switch {
	case !ok:
		return "unknown"
	case v == 0:
		return "pq"
	case v == 1:
		return "vsg"
	case v == 2 || v == 3:
		return "mixed"
	}
	return "unknown"
}

func pcsModeText(t Tick) string {
	if v, ok := t.Values["pcs_working_mode"]; ok {
		return fmt.Sprintf("44364 = %g", v)
	}
	return "44364 не прочитано"
}

// CommandStatus is one button's last command, for the consoles.
type CommandStatus struct {
	ID         string         `json:"id"`
	Label      string         `json:"label"`
	Register   uint16         `json:"register"`
	Host       string         `json:"host"`
	By         string         `json:"by"`
	SentAt     time.Time      `json:"sent_at"`
	Answer     string         `json:"answer"`
	Exception  int            `json:"exception,omitempty"`
	Error      string         `json:"error,omitempty"`
	AcceptedAt *time.Time     `json:"accepted_at,omitempty"`
	State      string         `json:"state"`
	Deadline   *time.Time     `json:"deadline,omitempty"`
	DoneAt     *time.Time     `json:"done_at,omitempty"`
	Live       map[string]any `json:"live,omitempty"`
	Note       string         `json:"note,omitempty"`
}

func (c *CommandStatus) open() bool { return c != nil && c.State == CmdWaiting }

func essRunningOn(t Tick) bool {
	if t.PCSShutdown == nil || *t.PCSShutdown {
		return false
	}
	v, ok := t.Values["pcs_in_operation"]
	return ok && v > 0
}

func essStoppedOn(t Tick) bool { return t.PCSShutdown != nil && *t.PCSShutdown }

// essRunningInPQ: 40540 = 0 and 44364 = 0 — the battery runs with the
// grid, as offgrid §4.3 (09.12.2026 п.1) takes it over.
func essRunningInPQ(t Tick) bool {
	return t.PCSShutdown != nil && !*t.PCSShutdown && pcsModePQ(t)
}

func pvRunningOn(t Tick) bool { return t.PVPowerKw != nil && *t.PVPowerKw > pvRunningKw }

func pvStoppedOn(t Tick, onGrid int, fleetKnown bool) bool {
	if t.PVPowerKw == nil || *t.PVPowerKw > pvStoppedKw {
		return false
	}
	return !fleetKnown || onGrid == 0
}

func liveValues(target string, t Tick, onGrid int, fleetKnown bool) map[string]any {
	out := map[string]any{}
	if target == "pcs" || target == "pcs_vsg" {
		if v, ok := t.Values["pcs_working_mode"]; ok {
			out["44364"] = v
		}
		return out
	}
	if target == "answer" {
		// The black start's writes: what the logger says of it.
		if v, ok := bsStatus(t); ok {
			out["44361"] = v
		}
		return out
	}
	if target == "ess" {
		if t.PCSShutdown != nil {
			out["40540"] = map[bool]int{true: 1, false: 0}[*t.PCSShutdown]
		}
		if v, ok := t.Values["pcs_in_operation"]; ok {
			out["40539"] = v
		}
		if t.ESSChargeMaxKw != nil {
			out["40490"] = round1(*t.ESSChargeMaxKw)
		}
		if t.ESSDischargeMaxKw != nil {
			out["40492"] = round1(*t.ESSDischargeMaxKw)
		}
		return out
	}
	if t.PVPowerKw != nil {
		out["40388"] = round1(*t.PVPowerKw)
	}
	if fleetKnown {
		out["inverters_on_grid"] = onGrid
	}
	return out
}

// confirmedOn reports that the equipment reached the command's state.
func (c oneShot) confirmedOn(t Tick, now, acceptedAt time.Time, onGrid int, fleetKnown bool) bool {
	switch {
	case c.Target == "answer":
		return true
	case c.Target == "pcs":
		return pcsModePQ(t)
	case c.Target == "pcs_vsg":
		return pcsModeVSG(t)
	case c.Target == "ess" && c.Start:
		return essRunningOn(t)
	case c.Target == "ess":
		return essStoppedOn(t) && (c.ID != CmdArrayStopESS || now.Sub(acceptedAt) >= arrayStopObserveAfter)
	case c.Start:
		return pvRunningOn(t)
	default:
		return pvStoppedOn(t, onGrid, fleetKnown)
	}
}

// --- core loop ---------------------------------------------------------

type cmdRequest struct {
	id    string
	by    string
	reply chan cmdReply
}

type cmdReply struct {
	OK     bool           `json:"ok"`
	Error  string         `json:"error,omitempty"`
	Status *CommandStatus `json:"status,omitempty"`
}

type oneShotJob struct {
	id    string
	addr  uint16
	value uint16
}

type cmdResult struct {
	id  string
	at  time.Time
	err error
}

// writeSession is what one write session knows about the start/stop
// commands. Core loop only.
type writeSession struct {
	pvRunningAtEnable bool
	pvStartedByTest   bool // PV was not running at the hand-over and the logger took a start from the test
	essStopConfirmed  bool // a battery stop was confirmed after the last start the logger took
	autoStopSent      bool
	disableByOperator bool
	stopPhase         string // turning off: zero | ess_stop | pv_stop
	essStopAwaited    bool   // turning off waits for a battery stop
	pvStopAwaited     bool   // turning off waits for a PV stop
	pqSent            bool   // 44365 = 0 went out in this session
	stopNotes         []string
	pvCheckDay        string
	// genStartAfterPQ: «Пуск УЗЕ з генератором» waits for its PQ.
	genStartAfterPQ string // the presser, "" = none
	pqAwaited       bool   // turning off from the island waits for PQ
	// offStop: the switch in OFF on the grid sent the battery's stop;
	// offStopped: its confirmation went to the journal (§4.3 rule 7).
	offStop, offStopped bool
	// The switch's starts (§4.3 rule 8): autoDone — the row's start went
	// for this placing of the switch; autoHeld — a stop from the console
	// holds until the switch passes OFF; autoSawOff — the switch read OFF
	// under a latched stop; autoPQSent — the battery's PQ went for the
	// grid's start; autoNote — the console's line.
	autoDone   map[string]bool
	autoHeld   string
	autoSawOff bool
	autoPQSent bool
	autoNote   string
}

// essStartedByTest reports that the test started the battery: the
// logger took a start in this session, confirmed or not yet.
func (s *Service) essStartedByTest() bool {
	return s.essStartSent.Load() || s.ctl.ESSStartedInSession()
}

// WriteEquipment is the equipment side of the write block.
type WriteEquipment struct {
	ESS             string `json:"ess"` // running | stopped | unknown
	PV              string `json:"pv"`  // running | not_running | unknown
	ESSStarted      bool   `json:"ess_started"`
	PVStartedByTest bool   `json:"pv_started_by_test"`
	PVRefusing      bool   `json:"pv_refusing"`
	// PCSMode is 44364 by name: pq | vsg | mixed | unknown (§12.7).
	PCSMode    string   `json:"pcs_mode"`
	PCSModeRaw *float64 `json:"pcs_mode_raw,omitempty"`
}

func (s *Service) deviceFor(role DeviceRole) (Device, bool) {
	for _, d := range s.cfg.SmartLogger.Devices {
		if d.Role == role || d.Role == RoleAll {
			return d, true
		}
	}
	return Device{}, false
}

// commandStatuses is a sorted copy for the consoles.
func (s *Service) commandStatuses() []CommandStatus {
	s.cmdMu.Lock()
	defer s.cmdMu.Unlock()
	out := make([]CommandStatus, 0, len(s.cmds))
	for _, c := range s.cmds {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SentAt.Before(out[j].SentAt) })
	return out
}

func (s *Service) commandStatus(id string) (CommandStatus, bool) {
	s.cmdMu.Lock()
	defer s.cmdMu.Unlock()
	c, ok := s.cmds[id]
	if !ok {
		return CommandStatus{}, false
	}
	return *c, true
}

// onCommandRequest serves a console button in the core loop. A button
// refused before anything went to a logger is journaled with its reason
// (offgrid §4.6 п. 2).
func (s *Service) onCommandRequest(ctx context.Context, now time.Time, req cmdRequest) (reply cmdReply) {
	defer func() {
		if !reply.OK && reply.Error != "" && reply.Status == nil {
			s.journalRefusedCommand(ctx, now, req, reply.Error)
		}
		if reply.OK {
			s.noteConsoleAction(req)
		}
	}()
	if req.id == ActIslandStart || req.id == ActIslandStop {
		if !s.gate.Enabled() {
			return cmdReply{Error: "запис не ввімкнено: острів запускається лише з увімкненим записом"}
		}
		return s.islandAction(ctx, now, req.id, req.by)
	}
	if req.id == ActDeepAllow || req.id == ActDeepCancel {
		if !s.gate.Enabled() {
			return cmdReply{Error: "запис не ввімкнено: межа острова діє лише для острова від «Пуск острова»"}
		}
		return s.deepAction(ctx, now, req.id, req.by)
	}
	cmd, ok := oneShots[req.id]
	if !ok || internalOneShots[req.id] {
		return cmdReply{Error: "невідома команда"}
	}
	if !s.gate.Enabled() {
		return cmdReply{Error: "запис не ввімкнено: команди пуску й зупинки йдуть лише з увімкненим записом"}
	}
	if a := s.avail.Button(req.id); !a.OK {
		if a.Reason == "уже в роботі" {
			return cmdReply{Error: "пуск не потрібен: уже в роботі"}
		}
		return cmdReply{Error: a.Reason}
	}
	// With the switch's transitions on, «Пуск УЗЕ» lifts a latched stop
	// (§4.3 rule 8); otherwise writing goes off and on again.
	lift := false
	if state := s.ctl.State(); cmd.Start && (state == WriteStopped || state == WriteStopping) {
		if !s.startLiftsStop(cmd.ID) {
			return cmdReply{Error: "після зупинки повторний пуск не надсилається — вимкніть запис і почніть заново"}
		}
		lift = true
	}
	// Cutover §12.7: the battery starts only in PQ, and PQ is set only
	// on the stopped battery.
	t := s.lastTick.Load()
	// Cutover §4: a start for a device already running goes to no
	// logger; over a running battery right after writing went on it
	// hands the control over.
	if cmd.Start && cmd.ID != CmdGenESSStart && t != nil {
		if g := s.startGate(now, cmd.ID, t); !g.OK {
			return cmdReply{Error: "пуск не потрібен: " + g.Reason}
		} else if cmd.ID == CmdESSStart && essRunningOn(*t) && s.ctl.State() == WriteAwaitStart {
			s.ctl.ESSStarted(now)
			s.sess.essStopConfirmed = false
			s.writeEventDeduped(ctx, Event{TS: now, Severity: SevInfo, Code: EvCmdConfirmed,
				Message: "«Пуск УЗЕ» (" + req.by + "): пуск не потрібен — уже в роботі; керування перейшло до IoT2050 без запису в логер"})
			return cmdReply{OK: true}
		}
	}
	if cmd.ID == CmdGenESSStart {
		return s.startWithGenerator(ctx, now, t, req.by)
	}
	if cmd.ID == CmdPVStart && s.ctl.GeneratorBus() {
		s.ctl.GenPVStart(now)
	}
	if cmd.Target == "ess" && cmd.Start && (t == nil || !pcsModePQ(*t)) {
		return cmdReply{Error: s.pcsStartRefusal(t)}
	}
	if cmd.ID == CmdPCSPQ && (t == nil || !essStoppedOn(*t)) {
		return cmdReply{Error: "режим PCS задається лише на зупиненій УЗЕ (40540 ≠ 0)"}
	}
	if lift {
		s.liftStop(ctx, now, "«"+cmd.Label+"» ("+req.by+")")
	}
	return s.sendOneShot(ctx, now, cmd, req.by, false)
}

// startLiftsStop: this start, pressed in a latched stop, lifts it.
func (s *Service) startLiftsStop(id string) bool {
	return s.cfg.Offgrid.SwitchTransitionsEnabled && s.ctl.State() == WriteStopped &&
		(id == CmdESSStart || id == CmdArrayStartESS)
}

var actionLabels = map[string]string{ActIslandStart: "Пуск острова", ActIslandStop: "Зупинка острова",
	ActDeepAllow: "Дозволити розряд до 10 % на це відключення", ActDeepCancel: "Скасувати дозвіл на розряд до 10 %"}

func (s *Service) journalRefusedCommand(ctx context.Context, now time.Time, req cmdRequest, reason string) {
	label := req.id
	if c, ok := oneShots[req.id]; ok {
		label = c.Label
	} else if l, ok := actionLabels[req.id]; ok {
		label = l
	}
	s.writeEventDeduped(ctx, Event{
		TS: now, Severity: SevWarning, Code: EvCommandRefused,
		Message: "«" + label + "» відхилено (" + req.by + "): " + reason,
		Context: map[string]any{"command": req.id, "by": req.by, "reason": reason},
	})
}

// startWithGenerator is the button's sequence (§4.4): 44365 = 0 if the
// PCS is not in PQ yet, its confirmation, then 40199. Nothing else
// starts it.
func (s *Service) startWithGenerator(ctx context.Context, now time.Time, t *Tick, by string) cmdReply {
	if t == nil {
		return cmdReply{Error: "немає телеметрії"}
	}
	if g := s.genStartGate(*t); !g.OK {
		return cmdReply{Error: g.Reason}
	}
	if pcsModePQ(*t) {
		return s.sendOneShot(ctx, now, oneShots[CmdGenESSStart], by, false)
	}
	r := s.sendOneShot(ctx, now, oneShots[CmdPCSPQ], by+": «Пуск УЗЕ з генератором»", false)
	if r.OK {
		s.sess.genStartAfterPQ = by
	}
	return r
}

// offgridStartWait is why a start without the grid waits on the write
// state, in the words of what to do (§4.5 п. 4).
func offgridStartWait(state WriteState) string {
	switch state {
	case WriteOff:
		return "спершу ввімкніть запис"
	case WriteStopping:
		return "запис вимикається, зачекайте"
	}
	return "запис переходить у режим без мережі, зачекайте"
}

// genStartGate is «Пуск УЗЕ з генератором» in this tick: open only with
// the generator on the bus, the switch in PQ, the battery stopped after
// the grid's loss, and the owner's switch on.
func (s *Service) genStartGate(t Tick) Avail {
	switch st := s.supplyNow; {
	case !s.cfg.Offgrid.GeneratorEnabled || s.supply == nil:
		return Avail{Reason: "робота з генератором вимкнена в конфігу пристрою (offgrid.generator_enabled)"}
	case st.Mode != SupplyGenerator:
		return Avail{Reason: "лише коли шину живить генератор"}
	case st.Switch != SwitchPQ:
		return Avail{Reason: "перемикач на шафі не в PQ"}
	case s.ctl.State() == WriteGenRun:
		return Avail{Reason: "УЗЕ вже працює з генератором"}
	case s.ctl.State() != WriteModeStop:
		return Avail{Reason: offgridStartWait(s.ctl.State())}
	case !essStoppedOn(t):
		return Avail{Reason: "УЗЕ не зупинена (40540)"}
	case s.sess.genStartAfterPQ != "":
		return Avail{Reason: "режим PCS переходить у PQ — пуск після підтвердження"}
	}
	return open
}

// genPVStartGate is «Пуск СЕС» on the generator (§4.3, §6 п. 5): with
// writing on and fresh Encombi data, the battery working or not — the
// PV ceiling keeps the generator off reverse power and over its minimum.
func (s *Service) genPVStartGate(t Tick) Avail {
	switch st := s.supplyNow; {
	case s.ctl.State() == WriteOff || s.ctl.State() == WriteStopping:
		return Avail{Reason: offgridStartWait(s.ctl.State())}
	case !st.Fresh || st.GenPowerKw == nil:
		return Avail{Reason: "немає свіжих даних Encombi — сонце з генератором не запускається"}
	}
	return open
}

// availabilityNow is §4.3 plus this tick's off-grid buttons, and the
// starts that would change nothing closed (cutover §4).
func (s *Service) availabilityNow(now time.Time, t Tick) *Availability {
	a := availabilityFor(s.supplyNow)
	a.Buttons[CmdGenESSStart] = s.genStartGate(t)
	a.Buttons[ActIslandStart] = s.islandStartGate(now, t)
	a.Buttons[ActIslandStop] = s.islandStopGate()
	a.Buttons[ActDeepAllow] = s.deepAllowGate()
	a.Buttons[ActDeepCancel] = s.deepCancelGate()
	a.AutoNote = s.sess.autoNote
	if st := s.supplyNow; st.Mode == SupplyGenerator && st.Switch == SwitchPQ {
		a.Buttons[CmdPVStart] = s.genPVStartGate(t)
	}
	for _, id := range startButtons {
		if b := a.Button(id); b.OK {
			a.Buttons[id] = s.startGate(now, id, &t)
		}
	}
	return a
}

// startButtons are the four starts of the consoles (cutover §4).
var startButtons = []string{CmdPVStart, CmdESSStart, CmdArrayStartPV, CmdArrayStartESS}

// startGate is cutover §4 «Коли кнопки пуску активні»: a start is open
// only when it changes something — the device of its logger is not
// running and no start or stop of it is under way. The state is the one
// the consoles' «СЕС» and «УЗЕ» lines show, from the reading. Not read,
// the start is open with «стан невідомий».
func (s *Service) startGate(now time.Time, id string, t *Tick) Avail {
	cmd := oneShots[id]
	for oid, o := range oneShots {
		if o.Target != cmd.Target {
			continue
		}
		if st, ok := s.commandStatus(oid); ok && st.open() {
			return Avail{Reason: "виконується попередня команда"}
		}
	}
	if t == nil {
		return Avail{OK: true, Note: "стан невідомий"}
	}
	switch cmd.Target {
	case "ess":
		switch {
		case essRunningOn(*t) && id == CmdESSStart && s.ctl.State() == WriteAwaitStart:
			// Writing went on over a running battery: the press hands the
			// control over without a write (see onCommandRequest).
			return Avail{OK: true, Note: "уже в роботі — «Пуск» передасть керування без запису в логер"}
		case essRunningOn(*t):
			return Avail{Reason: "уже в роботі"}
		case !essStoppedOn(*t):
			return Avail{OK: true, Note: "стан невідомий"}
		}
	case "pv":
		onGrid, fleetKnown := s.invertersOnGrid(now)
		switch {
		case pvRunningOn(*t):
			return Avail{Reason: "уже в роботі"}
		case !fleetKnown || !pvStoppedOn(*t, onGrid, fleetKnown):
			return Avail{OK: true, Note: "стан невідомий"}
		}
	}
	return open
}

// pcsStartRefusal says why «Пуск УЗЕ» waits for PQ.
func (s *Service) pcsStartRefusal(t *Tick) string {
	mode := "44364 не прочитано"
	if t != nil {
		mode = pcsModeText(*t)
	}
	if st, ok := s.commandStatus(CmdPCSPQ); ok {
		switch {
		case st.open() || st.Answer == AnswerPending:
			return "режим PCS ще переходить у PQ (" + mode + ") — пуск після підтвердження"
		case st.State == CmdNotConfirmed || st.State == CmdFailed:
			return "режим PCS не став PQ після 44365 = 0 (" + mode + ") — пуск не надсилається; вимкніть запис і почніть заново"
		}
	}
	return "режим PCS не PQ (" + mode + ") — пуск не надсилається"
}

// sendPQ writes 44365 = 0 once a session: after writing is turned on,
// on the stopped battery, before «Пуск УЗЕ» (cutover §12.7).
func (s *Service) sendPQ(ctx context.Context, now time.Time, t Tick) {
	if s.sess.pqSent || s.ctl.State() != WriteAwaitStart || !essStoppedOn(t) || s.essStartedByTest() {
		return
	}
	for _, id := range []string{CmdESSStart, CmdArrayStartESS} {
		if _, pressed := s.commandStatus(id); pressed {
			return
		}
	}
	s.sess.pqSent = true
	s.sendOneShot(ctx, now, oneShots[CmdPCSPQ], "edge: увімкнення запису", false)
}

// sendOneShot hands one command to its logger's writer. A pending
// command blocks itself and its opposite; nothing is ever retried.
// force is the edge's own stop (a latched stop, turning writing off):
// it goes out over a start that still waits for its confirmation, and
// is not doubled when the same stop is already on its way.
func (s *Service) sendOneShot(ctx context.Context, now time.Time, cmd oneShot, by string, force bool) cmdReply {
	dev, ok := s.deviceFor(cmd.Role)
	if !ok {
		return cmdReply{Error: "немає логера для «" + cmd.Label + "»"}
	}
	// A stop always goes (cutover §4): it interrupts a start waiting for
	// its confirmation, and a stop already waiting stands for it.
	force = force || (!cmd.Start && cmd.Opposite != "")
	s.cmdMu.Lock()
	if c := s.cmds[cmd.ID]; c.open() {
		snap := *c
		s.cmdMu.Unlock()
		if force {
			return cmdReply{OK: true, Status: &snap}
		}
		return cmdReply{Error: "«" + snap.Label + "» ще чекає підтвердження"}
	}
	if c := s.cmds[cmd.Opposite]; c.open() {
		if !force {
			s.cmdMu.Unlock()
			return cmdReply{Error: "«" + c.Label + "» ще чекає підтвердження"}
		}
		at := now
		c.State, c.DoneAt, c.Note = CmdNotConfirmed, &at, "перервано зупинкою"
	}
	st := &CommandStatus{
		ID: cmd.ID, Label: cmd.Label, Register: cmd.Addr, Host: dev.Host, By: by,
		SentAt: now, Answer: AnswerPending, State: CmdWaiting,
	}
	s.cmds[cmd.ID] = st
	s.cmdMu.Unlock()

	select {
	case s.cmdJobs[dev.Role] <- oneShotJob{id: cmd.ID, addr: cmd.Addr, value: oneShotValue[cmd.ID]}:
	default:
		s.onCommandResult(ctx, cmdResult{id: cmd.ID, at: now, err: errors.New("writer зайнятий")})
		snap, _ := s.commandStatus(cmd.ID)
		return cmdReply{Error: "логер зайнятий, команду не надіслано", Status: &snap}
	}
	s.writeEventDeduped(ctx, Event{
		TS: now, Severity: SevWarning, Code: EvCmdSent,
		Message: fmt.Sprintf("«%s»: %d = %d на %s (%s)", cmd.Label, cmd.Addr, oneShotValue[cmd.ID], dev.Host, by),
		Context: map[string]any{"command": cmd.ID, "register": cmd.Addr, "host": dev.Host, "by": by},
	})
	// The operator stopping a running battery ends the day's commands
	// as an operator stop: nothing else is stopped for it. Without the
	// grid the session goes on, so the mode's start stays possible.
	if !cmd.Start && cmd.Target == "ess" && s.ctl.ESSStartedInSession() {
		switch state := s.ctl.State(); state {
		case WriteHold, WriteRun:
			if ev, ok := s.ctl.Stop(now, "«"+cmd.Label+"» ("+by+")", false); ok {
				s.writeEventDeduped(ctx, ev)
			}
		case WriteGenRun:
			s.ctl.OperatorStopOffgrid(now, "«"+cmd.Label+"» ("+by+")")
		}
	}
	snap, _ := s.commandStatus(cmd.ID)
	return cmdReply{OK: true, Status: &snap}
}

// onCommandResult records the logger's answer to a command.
func (s *Service) onCommandResult(ctx context.Context, res cmdResult) {
	s.cmdMu.Lock()
	st := s.cmds[res.id]
	if st == nil || st.Answer != AnswerPending {
		s.cmdMu.Unlock()
		return
	}
	at := res.at
	switch {
	case res.err == nil:
		dl := at.Add(oneShots[res.id].window())
		st.Answer, st.AcceptedAt, st.Deadline = AnswerAccepted, &at, &dl
	case errors.Is(res.err, errWriteOff):
		st.Answer, st.State, st.Error, st.DoneAt = AnswerNotSent, CmdFailed, res.err.Error(), &at
	default:
		if code, ok := modbusclient.ExceptionCode(res.err); ok {
			st.Answer, st.Exception = AnswerRefused, int(code)
		} else {
			st.Answer = AnswerNoResponse
		}
		st.State, st.Error, st.DoneAt = CmdFailed, res.err.Error(), &at
	}
	snap := *st
	s.cmdMu.Unlock()
	// A start the logger took counts as started by the test from here
	// on, before its confirmation: a stop must follow it either way.
	if cmd := oneShots[snap.ID]; snap.Answer == AnswerAccepted && cmd.Start {
		if cmd.Target == "ess" {
			s.essStartSent.Store(true)
			s.sess.essStopConfirmed = false
		} else if !s.sess.pvRunningAtEnable {
			s.sess.pvStartedByTest = true
		}
	}
	switch snap.Answer {
	case AnswerRefused:
		s.writeEventDeduped(ctx, Event{TS: at, Severity: SevAlarm, Code: EvCmdRefused,
			Message: fmt.Sprintf("«%s»: логер відмовив, exception %d", snap.Label, snap.Exception),
			Context: map[string]any{"command": snap.ID, "register": snap.Register, "host": snap.Host, "exception": snap.Exception}})
	case AnswerNoResponse, AnswerNotSent:
		s.writeEventDeduped(ctx, Event{TS: at, Severity: SevAlarm, Code: EvCmdNoResponse,
			Message: fmt.Sprintf("«%s»: немає відповіді логера — %s", snap.Label, snap.Error),
			Context: map[string]any{"command": snap.ID, "register": snap.Register, "host": snap.Host}})
	}
}

// updateCommands checks the accepted commands against the equipment's
// state: confirmed, or not confirmed after the window.
func (s *Service) updateCommands(ctx context.Context, now time.Time, t Tick) {
	s.timeOutUnanswered(ctx, now)
	onGrid, fleetKnown := s.invertersOnGrid(now)
	for _, d := range s.settleAccepted(now, t, onGrid, fleetKnown) {
		s.onCommandSettled(ctx, now, t, d, onGrid, fleetKnown)
	}
}

// settledCommand is a command whose window closed in this tick.
type settledCommand struct {
	cmd       oneShot
	snap      CommandStatus
	confirmed bool
}

// timeOutUnanswered fails the commands the logger has not answered.
func (s *Service) timeOutUnanswered(ctx context.Context, now time.Time) {
	var stuck []string
	s.cmdMu.Lock()
	for id, st := range s.cmds {
		if st.Answer == AnswerPending && now.Sub(st.SentAt) > commandAnswerTimeout {
			stuck = append(stuck, id)
		}
	}
	s.cmdMu.Unlock()
	for _, id := range stuck {
		s.onCommandResult(ctx, cmdResult{id: id, at: now, err: errors.New("логер не відповів за 15 с")})
	}
}

// settleAccepted reads the equipment for every accepted command and
// closes those confirmed or out of their window.
func (s *Service) settleAccepted(now time.Time, t Tick, onGrid int, fleetKnown bool) []settledCommand {
	var finished []settledCommand
	s.cmdMu.Lock()
	defer s.cmdMu.Unlock()
	for id, st := range s.cmds {
		if st.Answer != AnswerAccepted || st.State != CmdWaiting {
			continue
		}
		cmd := oneShots[id]
		st.Live = liveValues(cmd.Target, t, onGrid, fleetKnown)
		switch {
		case cmd.confirmedOn(t, now, *st.AcceptedAt, onGrid, fleetKnown):
			at := now
			st.State, st.DoneAt = CmdConfirmed, &at
			finished = append(finished, settledCommand{cmd, *st, true})
		case now.After(*st.Deadline):
			at := now
			st.State, st.DoneAt = CmdNotConfirmed, &at
			finished = append(finished, settledCommand{cmd, *st, false})
		}
	}
	return finished
}

// onCommandSettled journals a closed command and takes what it did into
// the controller and the write session.
func (s *Service) onCommandSettled(ctx context.Context, now time.Time, t Tick, d settledCommand, onGrid int, fleetKnown bool) {
	if d.cmd.ID == CmdPCSPQ && s.sess.genStartAfterPQ != "" {
		by := s.sess.genStartAfterPQ
		s.sess.genStartAfterPQ = ""
		if d.confirmed && s.genStartGate(t).OK {
			s.sendOneShot(ctx, now, oneShots[CmdGenESSStart], by+": після PQ", false)
		}
	}
	if !d.confirmed {
		within := "3 хв"
		if d.cmd.window() < time.Minute {
			within = fmt.Sprintf("%.0f с", d.cmd.window().Seconds())
		}
		s.writeEventDeduped(ctx, Event{TS: now, Severity: SevAlarm, Code: EvCmdNotConfirmed,
			Message: fmt.Sprintf("«%s» не підтверджено за %s: %s", d.cmd.Label, within, fmtLive(d.snap.Live)),
			Context: map[string]any{"command": d.cmd.ID, "live": d.snap.Live}})
		return
	}
	s.writeEventDeduped(ctx, Event{TS: now, Severity: SevInfo, Code: EvCmdConfirmed,
		Message: fmt.Sprintf("«%s» підтверджено: %s", d.cmd.Label, fmtLive(d.snap.Live)),
		Context: map[string]any{"command": d.cmd.ID, "live": d.snap.Live}})
	switch {
	case d.cmd.ID == CmdGenESSStart:
		s.ctl.GenStarted(now)
		s.sess.essStopConfirmed = false
	case d.cmd.Target == "ess" && d.cmd.Start:
		s.ctl.ESSStarted(now)
		s.sess.essStopConfirmed = false
	case d.cmd.Target == "ess":
		s.sess.essStopConfirmed = true
		if d.cmd.ID == CmdArrayStopESS {
			pv := "немає даних"
			if t.PVPowerKw != nil {
				pv = fmt.Sprintf("%.1f кВт", *t.PVPowerKw)
			}
			verdict := "сонце згасло"
			if pvRunningOn(t) {
				verdict = "сонце лишилось"
			}
			s.writeEventDeduped(ctx, Event{TS: now, Severity: SevInfo, Code: EvArrayStopPVCheck,
				Message: "після зупинки масиву УЗЕ " + verdict + " (40388 " + pv + ")",
				Context: map[string]any{"pv_running": pvRunningOn(t), "live": liveValues("pv", t, onGrid, fleetKnown)}})
		}
	case d.cmd.Start:
		if !s.sess.pvRunningAtEnable {
			s.sess.pvStartedByTest = true
		}
	}
}

// invertersOnGrid counts the inverters on grid in a fresh sweep.
func (s *Service) invertersOnGrid(now time.Time) (int, bool) {
	fleet := s.lastInverters.Load()
	if len(s.cfg.Diagnostics.Inverters.DeviceAddresses) == 0 || !s.fleetFresh(now, fleet) {
		return 0, false
	}
	n := 0
	for _, inv := range fleet.Inverters {
		if inv.PollOK && inv.Class == InvOnGrid {
			n++
		}
	}
	return n, true
}

// sendAutoStops stops what the test started once a check latched a
// stop (cutover §9, §12.4): the battery if the test started it, the sun
// only if the test started it. The battery stop goes out even when the
// PCS already reads as shut down: a PCS that tripped comes back by
// itself, a stopped one does not. Nothing goes out while an island the
// console did not start holds the bus.
func (s *Service) sendAutoStops(ctx context.Context, now time.Time) {
	if s.sess.autoStopSent || !s.ctl.StopAuto() {
		return
	}
	s.sess.autoStopSent = true
	if s.ctl.ExternalIsland() {
		return
	}
	if s.essStartedByTest() && !s.sess.essStopConfirmed {
		s.sendOneShot(ctx, now, oneShots[CmdESSStop], "edge: зупинка", true)
	}
	// On the generator the sun stays: the PV ceiling guards the
	// generator without the battery (offgrid §6 п. 5).
	if s.sess.pvStartedByTest && !s.ctl.GeneratorBus() {
		s.sendOneShot(ctx, now, oneShots[CmdPVStop], "edge: зупинка", true)
	}
}

// EvSwitchOffStop journals the battery stopped by the switch in OFF.
const EvSwitchOffStop = "ESS_STOP_SWITCH_OFF"

// switchOffStop is offgrid §4.3 rule 7: on the grid, the cabinet switch
// in OFF for switch_off_hold stops the battery, as Encombi does. 40381
// is 0 already (the switch closes the battery's power); the sun is left
// alone, writing and the plan stay. Back in PQ nothing starts by itself:
// «Пуск УЗЕ» opens and a person presses it.
func (s *Service) switchOffStop(ctx context.Context, now time.Time, t Tick) {
	sup := s.supplyNow
	st := s.ctl.State()
	// With rule 8 on, VSG on the grid stops a running battery as OFF does.
	held := sup.SwitchHeld(now, SwitchOff, s.cfg.Offgrid.SwitchOffHold) ||
		(s.cfg.Offgrid.SwitchTransitionsEnabled && sup.SwitchHeld(now, SwitchVSG, s.cfg.Offgrid.SwitchOffHold))
	off := s.supply != nil && sup.Fresh && sup.Mode == SupplyGrid && held &&
		(st == WriteRun || st == WriteHold || st == WriteAwaitStart)
	if !off {
		s.sess.offStop, s.sess.offStopped = false, false
		return
	}
	switch {
	case s.sess.offStop && !s.sess.offStopped && essStoppedOn(t):
		s.sess.offStopped = true
		how := "пуск після повернення в PQ кнопкою «Пуск УЗЕ»"
		if s.cfg.Offgrid.SwitchTransitionsEnabled {
			how = "після повернення в PQ запуститься сама"
		}
		s.writeEventDeduped(ctx, Event{TS: now, Severity: SevWarning, Code: EvSwitchOffStop,
			Message: "УЗЕ зупинена: перемикач в " + switchLabels[sup.Switch] + " — " + how})
	case !s.sess.offStop && essRunningOn(t):
		// Waiting for the start, not latched: the stop below then ends
		// no session.
		s.ctl.SwitchOffStop(now)
		s.sess.offStop = true
		s.sendOneShot(ctx, now, oneShots[CmdESSStop], "edge: перемикач в "+switchLabels[sup.Switch], true)
	}
}

// advanceStopping walks turning writing off (cutover §7 step 5): the
// battery at 0 and read back, then the battery stopped and confirmed,
// then the sun stopped if the test started it, then the flag drops.
// Each step that fails or times out is noted and the next one runs, so
// the flag always drops. true = the flag dropped.
func (s *Service) advanceStopping(ctx context.Context, now time.Time, t Tick) bool {
	if s.sess.stopPhase == "" {
		s.sess.stopPhase = "zero"
	}
	for {
		switch s.sess.stopPhase {
		case "zero":
			if !s.stoppingZero(ctx, now) {
				return false
			}
		case "ess_stop":
			if !s.stoppingESSStop(ctx, now, t) {
				return false
			}
		case "pq":
			if !s.stoppingPQ(ctx, now) {
				return false
			}
		case "pv_stop":
			return s.stoppingPVStop(ctx, now)
		}
	}
}

// stoppingZero waits for the safe values' readback, then sends the
// battery stop; false while it waits.
func (s *Service) stoppingZero(ctx context.Context, now time.Time) bool {
	confirmed := s.stoppingConfirmed(s.ctl.StoppingSince())
	if !confirmed && !s.ctl.StoppingTimedOut(now) {
		return false
	}
	if !confirmed {
		s.sess.stopNotes = append(s.sess.stopNotes, "readback безпечних уставок не підтверджено")
	}
	s.sess.stopPhase = "ess_stop"
	// At the end the battery is stopped always; after a fault, if the
	// test started it. A stop already on its way (sent by a latched
	// stop) is waited for, not doubled. An island the console did not
	// start is left to whoever holds it.
	if s.ctl.ExternalIsland() {
		s.sess.stopNotes = append(s.sess.stopNotes, "острів тримає УЗЕ — зупинку УЗЕ не надсилали")
	} else if (s.sess.disableByOperator || s.essStartedByTest()) && !s.sess.essStopConfirmed {
		if r := s.sendOneShot(ctx, now, oneShots[CmdESSStop], "edge: вимкнення запису", true); r.OK {
			s.sess.essStopAwaited = true
		} else {
			s.sess.stopNotes = append(s.sess.stopNotes, "зупинку УЗЕ не надіслано: "+r.Error)
		}
	}
	return true
}

// stoppingESSStop waits for the battery stop, then puts a battery turned
// off from the island back in PQ; false while it waits.
func (s *Service) stoppingESSStop(ctx context.Context, now time.Time, t Tick) bool {
	if s.sess.essStopAwaited {
		if st, ok := s.commandStatus(CmdESSStop); ok && st.open() {
			return false
		}
		if !s.sess.essStopConfirmed {
			s.sess.stopNotes = append(s.sess.stopNotes, "зупинку УЗЕ не підтверджено")
		}
	}
	s.sess.stopPhase = "pq"
	if s.ctl.TurningOffFromIsland() && !pcsModePQ(t) {
		if r := s.sendOneShot(ctx, now, oneShots[CmdPCSPQ], "edge: вимкнення запису з острова", true); r.OK {
			s.sess.pqAwaited = true
		} else {
			s.sess.stopNotes = append(s.sess.stopNotes, "режим PQ не надіслано: "+r.Error)
		}
	}
	return true
}

// stoppingPQ waits for PQ, then stops the sun; false while it waits.
func (s *Service) stoppingPQ(ctx context.Context, now time.Time) bool {
	if s.sess.pqAwaited {
		if st, ok := s.commandStatus(CmdPCSPQ); ok && st.open() {
			return false
		}
		if st, _ := s.commandStatus(CmdPCSPQ); st.State != CmdConfirmed {
			s.sess.stopNotes = append(s.sess.stopNotes, "режим PQ не підтверджено")
		}
	}
	s.sess.stopPhase = "pv_stop"
	// On the generator the sun stops before writing goes off, whoever
	// started it: without writing nothing guards the generator (§6 п. 6).
	if s.sess.pvStartedByTest && s.ctl.ExternalIsland() {
		s.sess.stopNotes = append(s.sess.stopNotes, "острів тримає УЗЕ — зупинку СЕС не надсилали")
	} else if s.sess.pvStartedByTest || s.ctl.GeneratorBus() {
		if r := s.sendOneShot(ctx, now, oneShots[CmdPVStop], "edge: вимкнення запису", true); r.OK {
			s.sess.pvStopAwaited = true
		} else {
			s.sess.stopNotes = append(s.sess.stopNotes, "зупинку СЕС не надіслано: "+r.Error)
		}
	}
	return true
}

// stoppingPVStop waits for the sun's stop, then the flag drops and the
// session ends; false while it waits.
func (s *Service) stoppingPVStop(ctx context.Context, now time.Time) bool {
	if s.sess.pvStopAwaited {
		st, ok := s.commandStatus(CmdPVStop)
		if ok && st.open() {
			return false
		}
		if !ok || st.State != CmdConfirmed {
			s.sess.stopNotes = append(s.sess.stopNotes, "зупинку СЕС не підтверджено")
		}
	}
	reason := s.ctl.Reason()
	if len(s.sess.stopNotes) > 0 {
		reason += " (" + joinNotes(s.sess.stopNotes) + ")"
	}
	ev, err := s.gate.Disable("edge", reason, now)
	if err != nil {
		s.log.Error("edge_write_gate_persist", "err", err)
	}
	s.writeEventDeduped(ctx, ev)
	s.endWriteSession(now)
	return true
}

func joinNotes(notes []string) string { return strings.Join(notes, "; ") }

// fmtLive renders the watched values as "40540=1, 40539=0".
func fmtLive(live map[string]any) string {
	keys := make([]string, 0, len(live))
	for k := range live {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%v", k, live[k]))
	}
	if len(parts) == 0 {
		return "немає даних"
	}
	return strings.Join(parts, ", ")
}

// beginWriteSession starts a session's command state at enabling.
func (s *Service) beginWriteSession(t Tick) {
	s.sess = writeSession{pvRunningAtEnable: pvRunningOn(t)}
	s.essStartSent.Store(false)
	s.cmdMu.Lock()
	s.cmds = map[string]*CommandStatus{}
	s.cmdMu.Unlock()
}

// endWriteSession closes what is still open once the flag is off.
func (s *Service) endWriteSession(now time.Time) {
	s.ctl.Off()
	s.writeCmd.Store(nil)
	s.cmdMu.Lock()
	for _, c := range s.cmds {
		if c.open() {
			at := now
			c.State, c.DoneAt, c.Note = CmdNotConfirmed, &at, "запис вимкнено"
		}
	}
	s.cmdMu.Unlock()
	s.sess = writeSession{}
	s.essStartSent.Store(false)
}

// checkDaytimePV notes once a day at 10:00 that the sun is not in
// operation while writing is on: there is no autostart, the operator
// presses «Пуск СЕС» (handoff §9.1 п. 2).
func (s *Service) checkDaytimePV(ctx context.Context, now time.Time, t Tick) {
	local := now.In(s.siteLoc())
	day := local.Format("2006-01-02")
	if local.Hour() != 10 || s.sess.pvCheckDay == day {
		return
	}
	s.sess.pvCheckDay = day
	if pvRunningOn(t) {
		return
	}
	s.writeEventDeduped(ctx, Event{TS: now, Severity: SevWarning, Code: EvPVNotRunning,
		Message: "о 10:00 СЕС не в роботі — якщо сонце є, оператор натискає «Пуск СЕС»"})
}

// equipmentView is the equipment block for the consoles.
func (s *Service) equipmentView(t *Tick) *WriteEquipment {
	e := &WriteEquipment{ESS: "unknown", PV: "unknown", PVRefusing: s.pvRefusing.Load(), PCSMode: "unknown"}
	if t != nil {
		e.PCSMode = pcsModeName(*t)
		if v, ok := t.Values["pcs_working_mode"]; ok {
			e.PCSModeRaw = &v
		}
		switch {
		case essRunningOn(*t):
			e.ESS = "running"
		case essStoppedOn(*t):
			e.ESS = "stopped"
		}
		if t.PVPowerKw != nil {
			e.PV = map[bool]string{true: "running", false: "not_running"}[pvRunningOn(*t)]
		}
	}
	if v := s.sessView.Load(); v != nil {
		e.ESSStarted, e.PVStartedByTest = v.ESSStarted, v.PVStartedByTest
	}
	return e
}
