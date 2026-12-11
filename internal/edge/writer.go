package edge

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/nesh/sestelemetry/internal/modbusclient"
)

// writeReg is one SmartLogger register this build writes
// (ems_sl_write_cutover.md §12.1). Besides them only the one-shots of
// guardedWriteSingle go out; never 40202/40203, 40380 or 44376, and
// 44365 = 1 (VSG), 44360 and 44362 only from «Пуск острова» (offgrid §7).
type writeReg struct {
	Addr   uint16
	Name   string
	Role   DeviceRole // the logger it is written to
	Signed bool
	Scale  float64 // raw = kW × Scale
	// Active is the active-power setpoint of its logger; the reactive
	// ones are always 0.
	Active bool
}

var (
	regPVLimit  = writeReg{Addr: 40378, Name: "40378", Role: RolePV, Signed: false, Scale: 10, Active: true}
	regESSPower = writeReg{Addr: 40381, Name: "40381", Role: RoleESS, Signed: true, Scale: 10, Active: true}
	regPVQ      = writeReg{Addr: 40384, Name: "40384", Role: RolePV, Signed: true, Scale: 10}
	regESSQ     = writeReg{Addr: 40386, Name: "40386", Role: RoleESS, Signed: true, Scale: 10}
	writeRegs   = []writeReg{regPVLimit, regPVQ, regESSPower, regESSQ}
)

var (
	errWriteOff     = errors.New("запис вимкнено")
	errNotWritable  = errors.New("регістр не дозволений до запису")
	errReadbackDiff = errors.New("readback не збігся із записаним")
)

func writableAddr(addr uint16) bool {
	for _, r := range writeRegs {
		if r.Addr == addr {
			return true
		}
	}
	return false
}

// encode renders kW as the register's two big-endian words.
func (r writeReg) encode(kw float64) ([]byte, int64, error) {
	if math.IsNaN(kw) || math.IsInf(kw, 0) {
		return nil, 0, fmt.Errorf("%s: value %v", r.Name, kw)
	}
	raw := int64(math.Round(kw * r.Scale))
	b := make([]byte, 4)
	if r.Signed {
		if raw < math.MinInt32 || raw > math.MaxInt32 {
			return nil, 0, fmt.Errorf("%s: %v kW out of range", r.Name, kw)
		}
		binary.BigEndian.PutUint32(b, uint32(int32(raw)))
	} else {
		if raw < 0 || raw > math.MaxUint32 {
			return nil, 0, fmt.Errorf("%s: %v kW out of range", r.Name, kw)
		}
		binary.BigEndian.PutUint32(b, uint32(raw))
	}
	return b, raw, nil
}

func (r writeReg) decode(b []byte) (int64, error) {
	if len(b) < 4 {
		return 0, fmt.Errorf("%s: readback %d bytes", r.Name, len(b))
	}
	u := binary.BigEndian.Uint32(b)
	if r.Signed {
		return int64(int32(u)), nil
	}
	return int64(u), nil
}

// valueFor is the command's value for reg; false = nothing to write.
func (c WriteCommand) valueFor(reg writeReg) (float64, bool) {
	if c.ESSRefKw != nil && reg.Addr == regESSPower.Addr {
		return *c.ESSRefKw, true
	}
	if c.ESSHold && reg.Role == RoleESS {
		return 0, false
	}
	switch reg.Addr {
	case regESSPower.Addr:
		return c.ESSKw, true
	case regPVLimit.Addr:
		return c.PVLimitKw, c.PVKnown
	default:
		return 0, true
	}
}

// regsFor lists what a logger gets: on a dual site each its own pair,
// on a single site all four.
func regsFor(role DeviceRole) []writeReg {
	if role == RoleAll {
		return writeRegs
	}
	var out []writeReg
	for _, r := range writeRegs {
		if r.Role == role {
			out = append(out, r)
		}
	}
	return out
}

// registerSession is the Modbus surface of a writer. *modbusclient
// .Session satisfies it; tests inject a fake.
type registerSession interface {
	WriteMultiple(ctx context.Context, start uint16, payload []byte) error
	WriteSingle(ctx context.Context, addr, value uint16) error
	ReadHolding(ctx context.Context, start, quantity uint16) ([]byte, error)
	Close() error
}

type dialFunc func(ctx context.Context, dev Device) (registerSession, error)

func dialModbus(ctx context.Context, dev Device) (registerSession, error) {
	return modbusclient.Dial(ctx, modbusclient.DialTarget{
		Host:           dev.Host,
		Port:           dev.Port,
		UnitID:         dev.EffectiveUnitID(),
		ConnectTimeout: dev.ConnectTimeout,
		RequestTimeout: dev.RequestTimeout,
	})
}

// WriteFeedback is the last write of one register, for the journal and
// the consoles.
type WriteFeedback struct {
	Register   string    `json:"register"`
	Host       string    `json:"host"`
	At         time.Time `json:"at"`
	Kw         float64   `json:"kw"`
	Raw        int64     `json:"raw"`
	ReadbackKw *float64  `json:"readback_kw,omitempty"`
	OK         bool      `json:"ok"`
	Err        string    `json:"error,omitempty"`
	// Tolerated: a refusal that is the equipment's expected answer, not
	// a fault (expectedRefusal).
	Tolerated bool `json:"tolerated,omitempty"`
	// Clipped: the PV logger holds a lower ceiling than written, cut to
	// the power its inverters have now. A lower PV ceiling is the safe
	// side, so the write counts as taken; a higher one never does.
	Clipped bool `json:"clipped,omitempty"`

	exc      byte // Modbus exception code of the write; 0 = none
	mismatch bool // the readback differed from what was written
}

// How long a logger may refuse its setpoints while its equipment still
// reads as running, and how long a writer may fail to connect.
var (
	refuseGrace         = 30 * time.Second
	writeDialFaultAfter = 10 * time.Second
)

// A logger applies a new setpoint with a delay: right after the write
// the readback can still be the value before it (ze 17.11 15:25: 605
// written over 660, 660 read back, 605 held three seconds later). The
// readback is repeated for settleFor before it counts as differing.
var (
	settleFor  = 5 * time.Second
	settleStep = 500 * time.Millisecond
)

type writeFault struct {
	at  time.Time
	msg string
}

// guardedWrite is the only call of a SmartLogger write. The flag is
// checked here, right before the bytes go out, whoever asked.
func (s *Service) guardedWrite(ctx context.Context, w registerSession, reg writeReg, payload []byte) error {
	if !s.gate.Enabled() {
		return errWriteOff
	}
	if !writableAddr(reg.Addr) {
		return errNotWritable
	}
	return w.WriteMultiple(ctx, reg.Addr, payload)
}

// regPCSMode is the battery PCS working mode (WO): 0 = PQ, 1 = VSG.
const regPCSMode = 44365

// guardedWriteSingle is the only call of a one-shot: the flag is checked
// right before, and only 0 goes out — into 40196…40201, or into 44365
// (PCS mode PQ) on the battery logger alone (cutover §12.7). The
// exceptions are «Пуск острова»'s own writes (id), once the owner allowed
// the island's registers (E5, offgrid §7): 44365 = 1 for VSG and the
// black start 44360 or 44362, each only its own value; no request can
// queue those jobs. The battery start 40199 never goes out with the PCS
// out of PQ or onto a dead bus (offgrid §5.1).
func (s *Service) guardedWriteSingle(ctx context.Context, w registerSession, role DeviceRole, id string, addr, value uint16) error {
	if !s.gate.Enabled() {
		return errWriteOff
	}
	og := s.cfg.Offgrid
	pcsMode := addr == regPCSMode && role == RoleESS
	vsg := pcsMode && value == 1 && id == CmdPCSVSG && og.IslandVSGAllowed
	blackStart := role == RoleESS && og.IslandVSGAllowed && og.BlackStart() && islandRegisterWrite(id, addr, value)
	if !vsg && !blackStart && (value != 0 || !(oneShotAddr(addr) || pcsMode)) {
		return errNotWritable
	}
	if addr == regESSStart && role != RolePV {
		if err := s.essStartBarred(); err != nil {
			return err
		}
	}
	// One format for every one-shot, as Encombi writes them: one register
	// by FC16 (pcap 21.06). On 30.11 the logger answered 44365 = 1 by
	// FC06 and left the PCS in PQ (offgrid §5.1).
	if s.cfg.Modbus.fc16() {
		return w.WriteMultiple(ctx, addr, []byte{byte(value >> 8), byte(value)})
	}
	return w.WriteSingle(ctx, addr, value)
}

// regESSStart is the battery start (40199).
const regESSStart = 40199

var errStartOffPQ = errors.New("пуск 40199 заборонений: PCS не в PQ або шина знеструмлена (offgrid §5.1)")

// essStartBarred: the PCS reads other than PQ, or the bus is dead or in
// the island — a start then would bring the converters up apart.
func (s *Service) essStartBarred() error {
	if t := s.lastTick.Load(); t != nil {
		if v, ok := t.Values["pcs_working_mode"]; ok && v != 0 {
			return errStartOffPQ
		}
	}
	if st := s.supplyView.Load(); st != nil && (st.Mode == SupplyBlackout || st.Mode == SupplyIsland) {
		return errStartOffPQ
	}
	return nil
}

// expectedRefusal reports a refusal that is the equipment's expected
// answer rather than a fault, and the note for the consoles.
//
// The PV logger refuses its setpoints with exception 4 while the sun is
// not in operation: at night, or stopped (handoff §9.1 п. 2). A readback
// that differs is as immaterial then. Around a stop or a start the
// logger turns before 40388 does, so with the sun still reading as
// running an exception 4 is let through for refuseGrace from its first
// occurrence on that register (since, the writer's own); after that it
// is a fault.
//
// The battery logger's refusals are faults always (the same brief),
// unless the device config treats it like the PV logger: expected while
// the battery is stopped.
func (s *Service) expectedRefusal(reg writeReg, fb WriteFeedback, since map[uint16]time.Time) (bool, string) {
	if fb.exc != 4 && !fb.mismatch {
		return false, ""
	}
	t := s.lastTick.Load()
	var idle bool
	var note string
	switch reg.Role {
	case RolePV:
		idle, note = t == nil || !pvRunningOn(*t), "СЕС не в роботі"
	case RoleESS:
		if !s.cfg.Control.Write.TolerateStoppedESSRefusal {
			return false, ""
		}
		idle, note = t != nil && essStoppedOn(*t), "УЗЕ зупинена"
	default:
		return false, ""
	}
	if idle {
		delete(since, reg.Addr)
		return true, note
	}
	if fb.exc != 4 {
		return false, ""
	}
	first, ok := since[reg.Addr]
	if !ok {
		first = fb.At
		since[reg.Addr] = first
	}
	if fb.At.Sub(first) < refuseGrace {
		return true, "обладнання зупиняється або запускається"
	}
	return false, ""
}

func readBack(ctx context.Context, sess registerSession, reg writeReg) (int64, error) {
	b, err := sess.ReadHolding(ctx, reg.Addr, 2)
	if err != nil {
		return 0, fmt.Errorf("readback: %w", err)
	}
	return reg.decode(b)
}

// writeOne writes one value and reads the same register back.
func (s *Service) writeOne(ctx context.Context, sess registerSession, dev Device, reg writeReg, kw float64) WriteFeedback {
	fb := WriteFeedback{Register: reg.Name, Host: dev.Host, At: time.Now().UTC(), Kw: kw}
	payload, raw, err := reg.encode(kw)
	if err != nil {
		fb.Err = err.Error()
		return fb
	}
	fb.Raw = raw
	wctx, cancel := context.WithTimeout(ctx, dev.RequestTimeout)
	defer cancel()
	if err := s.guardedWrite(wctx, sess, reg, payload); err != nil {
		fb.Err = err.Error()
		if code, ok := modbusclient.ExceptionCode(err); ok {
			fb.exc = code
			fb.Err = fmt.Sprintf("exception %d", code)
		}
		return fb
	}
	got, err := readBack(wctx, sess, reg)
	// A lower PV ceiling is taken at once (Clipped below); anything else
	// that differs is read again until the logger applies the value.
	for err == nil && got != raw && !(reg.Addr == regPVLimit.Addr && got < raw) && time.Since(fb.At) < settleFor {
		t := time.NewTimer(settleStep)
		select {
		case <-ctx.Done():
			t.Stop()
			err = ctx.Err()
		case <-t.C:
			rctx, rcancel := context.WithTimeout(ctx, dev.RequestTimeout)
			got, err = readBack(rctx, sess, reg)
			rcancel()
		}
	}
	if err != nil {
		fb.Err = err.Error()
		return fb
	}
	rb := float64(got) / reg.Scale
	fb.ReadbackKw = &rb
	// The logger cut the ceiling to what its inverters have, or still
	// holds the lower one before it (ze 17.11 14:50: 660 written, 550
	// read back, 660 two seconds later).
	if reg.Addr == regPVLimit.Addr && got < raw {
		fb.OK, fb.Clipped = true, true
		return fb
	}
	if got != raw {
		fb.Err = fmt.Sprintf("%s: записано %d, прочитано %d", errReadbackDiff, raw, got)
		fb.mismatch = true
		return fb
	}
	fb.OK = true
	return fb
}

// runWriter rewrites one logger's setpoints every `every` while the flag
// is on (cutover §12.1: СЕС ~2 с, УЗЕ ~3 с), each followed by a
// readback. With the flag off it holds no connection at all. A failed
// write or a readback that differs is reported to the core loop, which
// puts the battery to 0 and turns writing off; it is not retried here.
func (s *Service) runWriter(ctx context.Context, dev Device, regs []writeReg, every time.Duration, dial dialFunc, jobs <-chan oneShotJob) {
	t := time.NewTicker(every)
	defer t.Stop()
	w := &loggerWriter{s: s, dev: dev, regs: regs, dial: dial, refusedSince: map[uint16]time.Time{}}
	defer w.closeSess()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if !w.pass(ctx) {
				return
			}
		case j := <-jobs:
			w.oneShot(ctx, j)
		}
	}
}

// loggerWriter is one logger's writer between its ticks: the session,
// the pacing, the refusals it tolerates. Only runWriter's goroutine
// touches it.
type loggerWriter struct {
	s    *Service
	dev  Device
	regs []writeReg
	dial dialFunc

	sess            registerSession
	lastWrite       time.Time
	lastRef         time.Time
	refusedSince    map[uint16]time.Time // register → first exception 4 with the sun still reading as running
	dialFailedSince time.Time
}

func (w *loggerWriter) closeSess() {
	if w.sess != nil {
		_ = w.sess.Close()
		w.sess = nil
	}
}

// ensure dials the logger when there is no session. A logger the writer
// cannot reach is a logger that takes no command: after
// writeDialFaultAfter it is a write fault, not a silent retry.
func (w *loggerWriter) ensure(ctx context.Context) bool {
	if w.sess != nil {
		return true
	}
	s, dev := w.s, w.dev
	ns, err := w.dial(ctx, dev)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return false
		}
		now := s.now().UTC()
		s.log.Error("edge_write_dial", "host", dev.Host, "err", err)
		for _, reg := range w.regs {
			s.storeFeedback(WriteFeedback{Register: reg.Name, Host: dev.Host, At: now, Err: "dial: " + err.Error()})
		}
		if w.dialFailedSince.IsZero() {
			w.dialFailedSince = now
		}
		if now.Sub(w.dialFailedSince) >= writeDialFaultAfter {
			s.reportWriteFault(writeFault{at: now, msg: "немає з'єднання з логером " + dev.Host + " для запису: " + err.Error()})
		}
		return false
	}
	w.dialFailedSince = time.Time{}
	w.sess = ns
	return true
}

// space keeps the writes apart: Huawei takes a new command at most
// every 200 ms.
func (w *loggerWriter) space(ctx context.Context) bool {
	if wait := 250*time.Millisecond - time.Since(w.lastWrite); wait > 0 {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(wait):
		}
	}
	return true
}

// oneShot writes a start or stop command and reports the logger's answer.
func (w *loggerWriter) oneShot(ctx context.Context, job oneShotJob) {
	s, dev := w.s, w.dev
	res := cmdResult{id: job.id, err: errWriteOff}
	if s.gate.Enabled() && w.ensure(ctx) && w.space(ctx) {
		wctx, cancel := context.WithTimeout(ctx, dev.RequestTimeout)
		res.err = s.guardedWriteSingle(wctx, w.sess, dev.Role, job.id, job.addr, job.value)
		cancel()
		w.lastWrite = time.Now()
		if res.err != nil {
			if _, refused := modbusclient.ExceptionCode(res.err); !refused {
				w.closeSess()
			}
		}
	} else if s.gate.Enabled() {
		res.err = errors.New("немає зв'язку з логером " + dev.Host)
	}
	res.at = s.now().UTC()
	s.reportCommandResult(res)
}

// pass is one tick: every setpoint of the current command written and
// read back. false: the writer stops (its context is done).
func (w *loggerWriter) pass(ctx context.Context) bool {
	s, dev := w.s, w.dev
	if !s.gate.Enabled() {
		w.closeSess()
		return true
	}
	cmd := s.currentWriteCommand(s.now().UTC())
	if !w.ensure(ctx) {
		return !errors.Is(ctx.Err(), context.Canceled)
	}
	for _, reg := range w.regs {
		kw, ok := cmd.valueFor(reg)
		if !ok {
			continue
		}
		ref := reg.Addr == regESSPower.Addr && cmd.ESSRefKw != nil
		if ref && time.Since(w.lastRef) < s.cfg.Offgrid.IslandPowerRefPeriod-refSlack {
			continue
		}
		if !w.space(ctx) {
			return false
		}
		fb := s.writeOne(ctx, w.sess, dev, reg, kw)
		w.lastWrite = time.Now()
		if ref {
			w.lastRef = w.lastWrite
		}
		if fb.OK {
			delete(w.refusedSince, reg.Addr)
		} else if ok, note := s.expectedRefusal(reg, fb, w.refusedSince); ok {
			fb.Tolerated, fb.Err = true, fb.Err+" — "+note
		}
		s.storeFeedback(fb)
		s.noteRefusal(reg, fb)
		if ref {
			// The island's reference is no setpoint: a refusal is an
			// alarm, the island and writing go on (§5.2). A failed one
			// is written again after refRetry, not the period.
			s.noteRefFault(fb)
			if !fb.OK {
				w.lastRef = w.lastWrite.Add(refRetry + refSlack - s.cfg.Offgrid.IslandPowerRefPeriod)
			}
			continue
		}
		if fb.OK || fb.Tolerated {
			continue
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return false
		}
		if fb.Err == errWriteOff.Error() {
			return true
		}
		s.reportWriteFault(writeFault{at: fb.At, msg: fmt.Sprintf("%s на %s: %s", reg.Name, dev.Host, fb.Err)})
		w.closeSess()
		return true
	}
	return true
}

// noteRefusal logs a logger going from accepting to an expected refusal
// and back, once per transition: the PV logger with the sun down, the
// battery logger with the battery stopped (where the config allows it).
func (s *Service) noteRefusal(reg writeReg, fb WriteFeedback) {
	flag, name, refused, accepted := &s.pvRefusing, "СЕС", EvPVWriteRefused, EvPVWriteAccepted
	if reg.Role == RoleESS {
		flag, name, refused, accepted = &s.essRefusing, "УЗЕ", EvESSWriteRefused, EvESSWriteAccepted
	}
	switch {
	case fb.Tolerated && !flag.Swap(true):
		s.pushEvent(Event{TS: fb.At, Severity: SevWarning, Code: refused,
			Message: "логер " + name + " не приймає " + fb.Register + ": " + fb.Err + " — запис триває",
			Context: map[string]any{"register": fb.Register, "host": fb.Host}})
	case fb.OK && flag.Swap(false):
		s.pushEvent(Event{TS: fb.At, Severity: SevInfo, Code: accepted,
			Message: "логер " + name + " знову приймає " + fb.Register,
			Context: map[string]any{"register": fb.Register, "host": fb.Host}})
	}
}

// refSlack lets a reference due on this writer tick go out although the
// ticker ran a little early.
const refSlack = 500 * time.Millisecond

// The island's reference right after ISLAND_UP: the logger drops its
// link for a moment after a black start (offgrid §8.3 п.1: EOF on the
// first 40381 three times of three, 09–10.12.2026). A failed write goes
// again after refRetry; refAlarmAfter failures in a row are the alarm.
const (
	refRetry      = 2 * time.Second
	refAlarmAfter = 3
)

// noteRefFault journals the island's reference failing: a single failed
// write as info, refAlarmAfter in a row as the alarm, and its return.
func (s *Service) noteRefFault(fb WriteFeedback) {
	if fb.OK {
		if s.refFails.Swap(0) >= refAlarmAfter {
			s.pushEvent(Event{TS: fb.At, Severity: SevInfo, Code: EvIslandStep,
				Message: "острів: опорна потужність 40381 знову записується"})
		}
		return
	}
	what := "острів: опорну потужність 40381 = " + fmt.Sprintf("%.1f", fb.Kw) + " кВт не записано (" + fb.Err + ")"
	switch n := s.refFails.Add(1); {
	case n < refAlarmAfter:
		s.pushEvent(Event{TS: fb.At, Severity: SevInfo, Code: EvIslandStep,
			Message: what + fmt.Sprintf(" — повтор через %.0f с", refRetry.Seconds()),
			Context: map[string]any{"register": fb.Register, "host": fb.Host, "attempt": n}})
	case n == refAlarmAfter:
		s.pushEvent(Event{TS: fb.At, Severity: SevAlarm, Code: EvIslandAlarm,
			Message: what + fmt.Sprintf(" %d спроби поспіль — острів працює", n),
			Context: map[string]any{"register": fb.Register, "host": fb.Host}})
	}
}

func (s *Service) reportCommandResult(r cmdResult) {
	select {
	case s.cmdResults <- r:
	default:
		s.log.Error("edge_command_result_dropped", "command", r.id)
	}
}

func (s *Service) storeFeedback(fb WriteFeedback) {
	s.writeFB.Store(fb.Register, fb)
}

func (s *Service) feedback(reg writeReg) (WriteFeedback, bool) {
	v, ok := s.writeFB.Load(reg.Name)
	if !ok {
		return WriteFeedback{}, false
	}
	return v.(WriteFeedback), true
}

func (s *Service) reportWriteFault(f writeFault) {
	select {
	case s.writeFaults <- f:
	default:
	}
}

// currentWriteCommand is the core loop's latest command, or the safe
// values when it is missing or stale (the loop stalled): battery 0, PV
// at the last value that went out.
func (s *Service) currentWriteCommand(now time.Time) WriteCommand {
	if c := s.writeCmd.Load(); c != nil && now.Sub(c.At) <= commandStaleAfter {
		return *c
	}
	safe := WriteCommand{At: now, State: WriteStopped, ESSKw: 0, Reason: "команда застаріла"}
	if fb, ok := s.feedback(regPVLimit); ok && fb.OK {
		safe.PVLimitKw, safe.PVKnown = fb.Kw, true
	}
	if c := s.writeCmd.Load(); c != nil && c.ESSHold {
		// In the island the battery's setpoints stay unwritten.
		safe.ESSHold = true
	}
	return safe
}

// configuredWriteRegs lists the registers this site's loggers get.
func (s *Service) configuredWriteRegs() []writeReg {
	var out []writeReg
	for _, d := range s.cfg.SmartLogger.Devices {
		out = append(out, regsFor(d.Role)...)
	}
	return out
}

// stoppingConfirmed reports that every logger took the safe values after
// turning off began: the battery written 0 and read back, PV read back.
func (s *Service) stoppingConfirmed(since time.Time) bool {
	cur := s.writeCmd.Load()
	for _, reg := range s.configuredWriteRegs() {
		if reg.Addr == regPVLimit.Addr && cur != nil && !cur.PVKnown {
			continue
		}
		if reg.Role == RoleESS && cur != nil && cur.ESSHold {
			continue
		}
		fb, ok := s.feedback(reg)
		if !ok || !(fb.OK || fb.Tolerated) || fb.At.Before(since) {
			return false
		}
		if reg.Addr == regESSPower.Addr && fb.Kw != 0 {
			return false
		}
	}
	return true
}
