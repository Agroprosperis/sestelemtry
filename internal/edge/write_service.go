package edge

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"
)

// stepWrite runs the controller for this tick while the write flag is on
// and records the write side of the decision. d is nil when no decision
// was made this tick.
func (s *Service) stepWrite(ctx context.Context, now time.Time, tick Tick, d *Decision) {
	if !s.gate.Enabled() || s.ctl == nil {
		if s.ctl != nil && s.ctl.State() != WriteOff {
			s.ctl.Off()
		}
		s.writeCmd.Store(nil)
		return
	}
	before := s.ctl.State()
	s.updateCommands(ctx, now, tick)
	s.islandStep(ctx, now, tick)
	if s.ctl.State() == WriteStopping && s.advanceStopping(ctx, now, tick) {
		return
	}
	s.sendPQ(ctx, now, tick)
	s.switchOffStop(ctx, now, tick)
	s.switchAuto(ctx, now, tick)
	decision := Decision{TS: now, ReasonCode: "no_decision"}
	if d != nil {
		decision = *d
	}
	n, faults := s.inverterCounts(now)
	supply, avail := s.supplyInputs()
	in := ControlInputs{
		Now:            now,
		Tick:           tick,
		Decision:       decision,
		ExportCapKw:    s.exportCapKw(now),
		ImportLimitKw:  s.effectiveImportLimitKw(now),
		InverterCount:  n,
		InverterFaults: faults,
		Supply:         supply,
		Avail:          avail,
		ChargeMaxKw:    s.essChargeMaxKw(tick),
		IslandRefKw:    s.islandRefKw(now, tick),
	}
	if fb, ok := s.feedback(regPVLimit); ok && fb.OK {
		kw := fb.Kw
		in.PVWrittenKw, in.PVWrittenAt = &kw, fb.At
	}
	cmd, evs := s.ctl.Step(in)
	s.writeCmd.Store(&cmd)
	for _, ev := range evs {
		s.writeEventDeduped(ctx, ev)
	}
	if before == WriteModeStop && s.ctl.State() != WriteModeStop {
		// The next loss of the grid stops again what was started since.
		s.sess.autoStopSent = false
	}
	if typ := decision.ManualType; typ != "" && avail != nil {
		if a := avail.ManualOK(typ); !a.OK {
			s.writeEventDeduped(ctx, Event{
				TS: now, Severity: SevWarning, Code: EvManualUnavailable,
				Message: fmt.Sprintf("ручна команда %s («%s») не виконується: %s", decision.ManualCommandID, typ, a.Reason),
				Context: map[string]any{"command_id": decision.ManualCommandID, "type": typ, "reason": a.Reason},
			})
		}
	}
	s.sendAutoStops(ctx, now)
	s.checkDaytimePV(ctx, now, tick)
	s.sessView.Store(&WriteEquipment{ESSStarted: s.ctl.ESSStartedInSession(), PVStartedByTest: s.sess.pvStartedByTest})
	if d == nil {
		return
	}
	d.WriteEnabled = true
	d.StateMachine = "WRITE_" + strings.ToUpper(string(cmd.State))
	d.WriteState, d.WriteReason, d.WriteClamps = cmd.State, cmd.Reason, cmd.Clamps
	ess := cmd.ESSKw
	d.CommandESSKw = &ess
	if cmd.PVKnown {
		pv := cmd.PVLimitKw
		d.CommandPVLimitKw = &pv
	}
	if fb, ok := s.feedback(regESSPower); ok && fb.Err == "" {
		kw := fb.Kw
		d.Written40381 = &kw
		if fb.ReadbackKw != nil {
			d.Readback40381 = fb.ReadbackKw
		}
	}
	if fb, ok := s.feedback(regPVLimit); ok && fb.Err == "" {
		kw := fb.Kw
		d.Written40378 = &kw
		if fb.ReadbackKw != nil {
			d.Readback40378 = fb.ReadbackKw
		}
	}
}

// islandRefFresh: 40392 older than this is not repeated into 40381.
const islandRefFresh = 5 * time.Second

// islandRefKw is the island's reference (offgrid §5.2): the battery's
// power as last read, to 0.1 kW, within its charge and discharge limits
// (40490, 40492); nil when the read is older than islandRefFresh.
func (s *Service) islandRefKw(now time.Time, t Tick) *float64 {
	if t.ESSPowerKw == nil || now.Sub(s.norm.ESSReadAt()) > islandRefFresh {
		return nil
	}
	v := *t.ESSPowerKw
	if m := t.ESSDischargeMaxKw; m != nil && v > *m {
		v = *m
	}
	if m := t.ESSChargeMaxKw; m != nil && v < -*m {
		v = -*m
	}
	v = round1(v)
	return &v
}

// onWriteFault handles a failed write or a readback that differs
// (handoff §9.1 п. 2): battery 0, then the flag drops.
func (s *Service) onWriteFault(ctx context.Context, f writeFault) {
	if !s.gate.Enabled() || s.ctl.State() == WriteStopping {
		return
	}
	s.writeEventDeduped(ctx, Event{
		TS: f.at, Severity: SevAlarm, Code: EvWriteFault,
		Message: "відмова запису: " + f.msg + " — УЗЕ 0 кВт, запис вимикається",
	})
	s.beginStopping(f.at, "відмова запису: "+f.msg, false)
}

// beginStopping starts turning writing off. byOperator: the battery is
// stopped whatever happened before (cutover §7 step 5); on a fault only
// if the test started it.
func (s *Service) beginStopping(now time.Time, reason string, byOperator bool) {
	s.sess.disableByOperator, s.sess.stopPhase, s.sess.stopNotes = byOperator, "", nil
	s.ctl.BeginStopping(now, reason)
}

// onWriteRequest serves a console action in the core loop.
func (s *Service) onWriteRequest(ctx context.Context, now time.Time, req writeRequest) (reply writeReply) {
	if req.action == "prepare_update" {
		return s.prepareUpdate(ctx, now, req)
	}
	if req.action == "initial_hold" {
		return s.setInitialHold(ctx, now, req)
	}
	if req.action == "enable" {
		defer func() {
			if !reply.OK {
				s.journalRefusedEnable(ctx, now, req.by, reply)
			}
		}()
	}
	switch req.action {
	case "enable":
		if s.gate.Enabled() {
			return writeReply{Error: "запис уже ввімкнено"}
		}
		if strings.TrimSpace(req.confirm) != s.cfg.SiteID {
			return writeReply{Error: fmt.Sprintf("для підтвердження введіть код об'єкта (%s)", s.cfg.SiteID)}
		}
		if !req.pinOK {
			return writeReply{Error: "потрібен PIN"}
		}
		pre := s.writePreconditions(now)
		for _, p := range pre {
			if !p.OK {
				return writeReply{Error: "не виконані передумови запису", Preconditions: pre}
			}
		}
		var tick Tick
		if t := s.lastTick.Load(); t != nil {
			tick = *t
		}
		ev, err := s.gate.Enable(req.by, now)
		if err != nil {
			return writeReply{Error: err.Error(), Preconditions: pre}
		}
		s.beginWriteSession(tick)
		s.ctl.Start(now)
		switch {
		case s.supply != nil && (s.supplyNow.Mode == SupplyBlackout || s.supplyNow.Mode == SupplyGenerator):
			s.ctl.StartOffgrid(now, s.supplyNow.Mode)
		case essRunningInPQ(tick) && tick.ESSPowerKw != nil:
			// Writing went on over a running battery (offgrid §4.3,
			// 09.12.2026 п.1): the control passes without «Пуск УЗЕ»,
			// from its own power on.
			s.ctl.TakeOver(now, *tick.ESSPowerKw)
			ev.Message += fmt.Sprintf(" — керування працюючою УЗЕ перейшло до IoT2050 при ввімкненні запису: перша уставка %s кВт (40392), далі план", wholeKw(*tick.ESSPowerKw))
		case essRunningInPQ(tick):
			s.ctl.ESSStarted(now)
			ev.Message += " — керування працюючою УЗЕ перейшло до IoT2050 при ввімкненні запису: потужність 40392 невідома — утримання на 0, далі план"
		}
		s.writeEventDeduped(ctx, ev)
		return writeReply{OK: true, Preconditions: pre}
	case "stop":
		if !s.gate.Enabled() {
			return writeReply{Error: "запис не ввімкнено"}
		}
		if islandState(s.ctl.State()) {
			return writeReply{Error: "в острові потужність УЗЕ не задається — «Зупинка острова»"}
		}
		if ev, ok := s.ctl.Stop(now, "оператор: УЗЕ 0 кВт ("+req.by+")", false); ok {
			s.writeEventDeduped(ctx, ev)
		}
		return writeReply{OK: true}
	case "disable":
		if !s.gate.Enabled() {
			return writeReply{Error: "запис не ввімкнено"}
		}
		if s.ctl.State() == WriteStopping {
			return writeReply{Error: "запис уже вимикається: УЗЕ 0, зупинка УЗЕ, потім прапорець"}
		}
		s.beginStopping(now, "вимкнено оператором ("+req.by+")", true)
		return writeReply{OK: true}
	}
	return writeReply{Error: "action must be enable, stop or disable"}
}

// journalRefusedEnable writes a refused «Увімкнути запис» with the
// conditions not met and their values (offgrid §4.6 п. 2): the screen
// shows them only while it is looked at.
func (s *Service) journalRefusedEnable(ctx context.Context, now time.Time, by string, r writeReply) {
	var failed []string
	var detail []map[string]string
	for _, p := range r.Preconditions {
		if !p.OK {
			failed = append(failed, p.Label+": "+p.Actual)
			detail = append(detail, map[string]string{"id": p.ID, "actual": p.Actual})
		}
	}
	msg := "«Увімкнути запис» відхилено (" + by + "): " + r.Error
	if len(failed) > 0 {
		msg += " — " + strings.Join(failed, "; ")
	}
	c := map[string]any{"by": by, "reason": r.Error}
	if len(detail) > 0 {
		c["failed"] = detail
	}
	if s.supply != nil {
		c["mode"], c["switch"] = s.supplyNow.Mode, s.supplyNow.Switch
	}
	s.writeEventDeduped(ctx, Event{TS: now, Severity: SevWarning, Code: EvWriteEnableRefused, Message: msg, Context: c})
}

// requestWrite hands a console action to the core loop. pinOK only
// after the caller matched the PIN.
func (s *Service) requestWrite(ctx context.Context, action, by, confirm string, pinOK bool) writeReply {
	req := writeRequest{action: action, by: by, confirm: confirm, pinOK: pinOK, reply: make(chan writeReply, 1)}
	select {
	case s.writeRequests <- req:
	case <-ctx.Done():
		return writeReply{Error: ctx.Err().Error()}
	case <-time.After(5 * time.Second):
		return writeReply{Error: "сервіс не відповів"}
	}
	select {
	case r := <-req.reply:
		return r
	case <-ctx.Done():
		return writeReply{Error: ctx.Err().Error()}
	}
}

// requestCommand hands a start/stop button to the core loop.
func (s *Service) requestCommand(ctx context.Context, id, by string) cmdReply {
	req := cmdRequest{id: id, by: by, reply: make(chan cmdReply, 1)}
	select {
	case s.cmdRequests <- req:
	case <-ctx.Done():
		return cmdReply{Error: ctx.Err().Error()}
	case <-time.After(5 * time.Second):
		return cmdReply{Error: "сервіс не відповів"}
	}
	select {
	case r := <-req.reply:
		return r
	case <-ctx.Done():
		return cmdReply{Error: ctx.Err().Error()}
	}
}

// exportCapKw is the PCC export ceiling in force: the active manifest's
// (the site's «Налаштування» in the cloud), even when it has none; the
// device config only while no manifest is active. 0 = none.
func (s *Service) exportCapKw(now time.Time) float64 {
	if m := s.manifest.Load(); m != nil && m.ActiveAt(now) {
		return m.GridLimits.ExportCapKw
	}
	return s.cfg.Limits.Grid.ExportCapKw
}

// fleetFresh: the 51xxx sweep is within three poll intervals — fresh
// enough to size the PV ceiling or confirm a PV command by.
func (s *Service) fleetFresh(now time.Time, fleet *inverterFleet) bool {
	return fleet != nil && now.Sub(fleet.TS) <= 3*s.cfg.Diagnostics.Inverters.PollInterval
}

// inverterCounts sizes the PV ceiling: configured inverters and those in
// fault in a fresh sweep. A stale sweep counts no faults.
func (s *Service) inverterCounts(now time.Time) (int, int) {
	n := len(s.cfg.Diagnostics.Inverters.DeviceAddresses)
	fleet := s.lastInverters.Load()
	if n == 0 || !s.fleetFresh(now, fleet) {
		return n, 0
	}
	faults := 0
	for _, inv := range fleet.Inverters {
		if inv.PollOK && inv.Class == inverterFaultClass {
			faults++
		}
	}
	return n, faults
}

// WritePrecondition is one condition that must hold to turn writing on
// (ems_sl_write_cutover.md §6, §12.6).
type WritePrecondition struct {
	ID     string `json:"id"`
	OK     bool   `json:"ok"`
	Label  string `json:"label"`
	Actual string `json:"actual"`
}

// writePreconditions checks the live state against the cutover's
// start conditions. Every one must hold. The order is the consoles'.
func (s *Service) writePreconditions(now time.Time) []WritePrecondition {
	var out preconds
	s.preDevice(&out, now)
	tick := s.lastTick.Load()
	if tick == nil || now.Sub(tick.TS) > 5*time.Second {
		out.add("telemetry", false, "свіжа телеметрія", "немає")
		return out
	}
	t := *tick
	s.preLoggers(&out, now, t)
	// §4.3 (29.11): writing goes on from the grid, a dead bus or the
	// generator. The grid's own conditions — its voltages, the PCC meter,
	// the import headroom, the PV rating — hold only on the grid.
	supply, onGrid := s.writeSupply()
	preBattery(&out, t, onGrid)
	limit := s.preLimits(&out, now)
	if onGrid {
		s.preGrid(&out, t, limit)
	}
	if supply != nil {
		out = append(out, *supply)
	}
	s.prePCCSign(&out, t, onGrid)
	if m := s.manifest.Load(); m != nil && m.ActiveAt(now) {
		out.add("manifest_seq", m.ManifestSeq > 0, "чинний manifest пронумерований", fmt.Sprintf("seq %d", m.ManifestSeq))
	}
	return out
}

// preconds is the list writePreconditions builds.
type preconds []WritePrecondition

func (p *preconds) add(id string, ok bool, label, actual string) {
	*p = append(*p, WritePrecondition{ID: id, OK: ok, Label: label, Actual: actual})
}

var yesNo = map[bool]string{true: "так", false: "ні"}

// preDevice: the device's own — shadow mode, the PIN, no override.
func (s *Service) preDevice(out *preconds, now time.Time) {
	out.add("mode", s.cfg.Control.Mode == ModeShadow, "режим контролера shadow", string(s.cfg.Control.Mode))
	pinSet := s.pin.isSet()
	out.add("pin", pinSet, "PIN задано на пристрої (ems-edge -set-write-pin)", yesNo[pinSet])
	ov := s.override.Load()
	out.add("override", !ov.activeAt(now), "немає локального override", map[bool]string{true: "діє override", false: "немає"}[ov.activeAt(now)])
}

// preLoggers: the telemetry, the loggers on line, their alarms, the
// stopped battery and 40737.
func (s *Service) preLoggers(out *preconds, now time.Time, t Tick) {
	out.add("telemetry", t.DataQuality == QualityOK || t.DataQuality == QualityEstimated, "якість телеметрії ok", t.DataQuality)
	for _, dev := range s.cfg.SmartLogger.Devices {
		fresh, _ := s.hostFresh(now, dev.Host)
		out.add("poll_"+string(dev.Role), fresh, "SmartLogger "+dev.Host+" на зв'язку", yesNo[fresh])
	}

	words, ok := t.SLAlarmWords()
	clear := ok
	for _, w := range words {
		clear = clear && w == 0
	}
	alarmActual := "не опитуються"
	if ok {
		alarmActual = strings.Join(slAlarmHex(words), " ")
	}
	out.add("alarms", clear, "слова аварій 50000… усі 0", alarmActual)
	// Cutover 04.11.2026 §6, §7 step 2: the installers stop the battery
	// before the hand-over; the test starts it with «Пуск УЗЕ».
	pcsActual := "немає даних"
	if t.PCSShutdown != nil {
		pcsActual = fmt.Sprintf("40540=%v", map[bool]int{true: 1, false: 0}[*t.PCSShutdown])
	}
	// After a restart of this service the battery running is its own: it
	// comes back without a stop for 2 h (owner's decision, 09.12.2026).
	resume := !essStoppedOn(t) && s.gate.OffByRestart(now)
	if resume {
		pcsActual += fmt.Sprintf("; запис вимкнено перезапуском IoT2050 %.0f хв тому", math.Floor(now.Sub(s.gate.State().At).Minutes()))
	}
	out.add("ess_stopped", essStoppedOn(t) || resume, "УЗЕ зупинена до стику (40540 ≠ 0) або запис вимкнено перезапуском IoT2050 до 2 год тому", pcsActual)

	for _, k := range s.controlModeKeys() {
		v, has := t.Values[k]
		actual := "не прочитано"
		if has {
			actual = fmt.Sprintf("%g", v)
		}
		out.add("control_mode_"+k, has && v == controlModeRemote, "40737 = 4 ("+k+")", actual)
	}
}

// preBattery: the PV rating (on the grid), the SOC and 40490/40492.
func preBattery(out *preconds, t Tick, onGrid bool) {
	if onGrid {
		// A stopped sun may read 0 here; its ceiling is written once 40396
		// is read after «Пуск СЕС».
		rated, hasRated := t.Values["pv_rated_kw"]
		ratedOK := (hasRated && rated > 0) || !pvRunningOn(t)
		ratedActual := fmtKw(rated, hasRated)
		if !(hasRated && rated > 0) && ratedOK {
			ratedActual += " (СЕС не в роботі)"
		}
		out.add("pv_rated", ratedOK, "номінал СЕС 40396 прочитано, якщо СЕС у роботі", ratedActual)
	}
	out.add("soc", t.SocPercent != nil, "SOC відомий", fmtPtrPct(t.SocPercent))
	out.add("ess_limits", t.ESSChargeMaxKw != nil && t.ESSDischargeMaxKw != nil, "40490/40492 відомі",
		fmt.Sprintf("%s / %s", fmtPtrKw(t.ESSChargeMaxKw), fmtPtrKw(t.ESSDischargeMaxKw)))
}

// preLimits: the export ceiling and the import limit set; the limit.
func (s *Service) preLimits(out *preconds, now time.Time) float64 {
	capKw := s.exportCapKw(now)
	out.add("export_cap", capKw > 0, "стеля відпуску задана (manifest: «Налаштування» → режим відпуску; без manifest — конфіг)", fmtKw(capKw, capKw > 0))
	limit := s.effectiveImportLimitKw(now)
	out.add("import_limit", limit > 0, "ліміт імпорту заданий", fmtKw(limit, limit > 0))
	return limit
}

// preGrid: the import headroom and the grid's voltages at the PCC.
func (s *Service) preGrid(out *preconds, t Tick, limit float64) {
	switch {
	case t.GridPowerKw == nil:
		out.add("import_now", false, "потужність PCC 40505 відома", pccMissing(&t))
	case limit > 0:
		out.add("import_now", *t.GridPowerKw < importStopShare*limit, "імпорт не біля ліміту", fmt.Sprintf("%.0f кВт", *t.GridPowerKw))
	default:
		out.add("import_now", false, "імпорт не біля ліміту", fmt.Sprintf("%.0f кВт, ліміт не заданий", *t.GridPowerKw))
	}
	// The grid at the PCC is the meter's phases; the loggers' line
	// voltages alone do not prove it.
	low := lowVoltages(&t)
	const voltageLabel = "мережа є, напруги в нормі"
	switch {
	case pccMeterSilent(&t) && busLive(&t):
		out.add("voltage", false, voltageLabel, "лічильник PCC не відповідає: мережу в точці приєднання не підтверджено")
	case s.hasPCCMeter() && !meterPhasesRead(&t) && len(low) == 0:
		out.add("voltage", false, voltageLabel, "фази лічильника PCC не прочитано: мережу в точці приєднання не підтверджено")
	default:
		out.add("voltage", len(low) == 0 && hasVoltage(t), voltageLabel, voltageActual(t, low))
	}
}

// prePCCSign: 40505 and the meter agree on the direction, on the grid.
func (s *Service) prePCCSign(out *preconds, t Tick, onGrid bool) {
	if meter, has := t.Values["meter_active_power_kw"]; onGrid && has && t.GridPowerKw != nil &&
		math.Abs(meter) >= pccSignDeadbandKw && math.Abs(*t.GridPowerKw) >= pccSignDeadbandKw {
		out.add("pcc_sign", pccSignsAgree(*t.GridPowerKw, meter*s.cfg.EffectiveMeterSign()),
			"40505 і лічильник 32278 показують один напрям (grid_import_sign / meter_import_sign)",
			fmt.Sprintf("імпорт за 40505 %+.1f · за 32278 %+.1f кВт", *t.GridPowerKw, meter*s.cfg.EffectiveMeterSign()))
	}
}

// writeSupply is §4.3's power mode for turning writing on: the grid with
// the switch in PQ; a dead bus, any switch; the generator on the bus
// with the switch in PQ. A mode is taken only after it held 2 s. Not in
// an island another system holds, a transition or an unknown mode.
// onGrid: the grid's own conditions apply (also without encombi).
func (s *Service) writeSupply() (p *WritePrecondition, onGrid bool) {
	if !s.cfg.Encombi.Enabled {
		return nil, true
	}
	p = &WritePrecondition{ID: "supply", Label: "живлення (Encombi): мережа з перемикачем у PQ, знеструмлено або генератор з перемикачем у PQ"}
	sp := s.supplyView.Load()
	if sp == nil {
		p.Actual = "немає даних Encombi"
		return p, true
	}
	p.Actual = sp.ModeLabel + " · перемикач " + sp.SwitchLabel
	fresh := sp.DIBits != nil
	switch sp.Mode {
	case SupplyGrid:
		p.OK = sp.Switch == SwitchPQ
		return p, true
	case SupplyBlackout:
		p.OK = fresh
		return p, false
	case SupplyGenerator:
		p.OK = fresh && sp.Switch == SwitchPQ
		return p, false
	case SupplyIsland:
		p.Actual += " — острів тримає інша система: енергетик виводить перемикач із VSG, тоді «Знеструмлено»"
	default:
		p.Actual += " — у перехідному чи невідомому режимі запис не вмикається"
	}
	return p, true
}

// hasPCCMeter: a logger reads the PCC meter's own registers.
func (s *Service) hasPCCMeter() bool {
	for _, d := range s.cfg.SmartLogger.Devices {
		if d.Meter != nil {
			return true
		}
	}
	return false
}

// controlModeKeys are the 40737 readings expected on this topology.
func (s *Service) controlModeKeys() []string {
	var out []string
	for _, d := range s.cfg.SmartLogger.Devices {
		out = append(out, DeviceMetricKey(d.Role, "active_power_control_mode"))
	}
	return out
}

func hasVoltage(t Tick) bool {
	for _, k := range []string{
		"meter_phase_a_voltage_v", "grid_line_voltage_ab_v", "pv_grid_line_voltage_ab_v", "ess_grid_line_voltage_ab_v",
	} {
		if v, ok := t.Values[k]; ok && v > 0 {
			return true
		}
	}
	return false
}

func voltageActual(t Tick, low []string) string {
	if len(low) > 0 {
		return strings.Join(low, "; ")
	}
	if !hasVoltage(t) {
		return "напруги не прочитано"
	}
	if v, ok := t.Values["meter_phase_a_voltage_v"]; ok {
		return fmt.Sprintf("фаза A %.0f В", v)
	}
	return "ok"
}

func fmtKw(v float64, ok bool) string {
	if !ok {
		return "немає"
	}
	return fmt.Sprintf("%.0f кВт", v)
}

func fmtPtrKw(v *float64) string {
	if v == nil {
		return "—"
	}
	return fmt.Sprintf("%.0f кВт", *v)
}

func fmtPtrPct(v *float64) string {
	if v == nil {
		return "немає"
	}
	return fmt.Sprintf("%.1f %%", *v)
}

// WriteHealth is the write block of the health snapshot, for the cloud
// console: is the IoT2050 writing, what, and what the loggers accepted.
type WriteHealth struct {
	Enabled            bool            `json:"enabled"`
	Writer             string          `json:"writer"` // iot2050 | other
	State              WriteState      `json:"state"`
	Reason             string          `json:"reason,omitempty"`
	Gate               GateState       `json:"gate"`
	PinSet             bool            `json:"pin_set"`
	Command            *WriteCommand   `json:"command,omitempty"`
	Registers          []WriteFeedback `json:"registers,omitempty"`
	AppliedManifestSeq int64           `json:"applied_manifest_seq,omitempty"`
	Equipment          *WriteEquipment `json:"equipment,omitempty"`
	Commands           []CommandStatus `json:"commands,omitempty"`
	// StartLiftsStop: «Пуск УЗЕ» lifts the latched stop (§4.3 rule 8).
	StartLiftsStop bool `json:"start_lifts_stop,omitempty"`
	// StoppedAt: when the latched stop came, with Reason why.
	StoppedAt *time.Time `json:"stopped_at,omitempty"`

	// InitialHoldMin: «Утримання після пуску УЗЕ» in force, whole minutes.
	InitialHoldMin int `json:"initial_hold_min"`
}

func (s *Service) writeHealth() *WriteHealth {
	h := &WriteHealth{
		Enabled:            s.gate.Enabled(),
		Writer:             "other",
		State:              WriteOff,
		Gate:               s.gate.State(),
		PinSet:             s.pin.isSet(),
		InitialHoldMin:     int(time.Duration(s.initialHold.Load()) / time.Minute),
		AppliedManifestSeq: s.appliedSeq.Load(),
		Equipment:          s.equipmentView(s.lastTick.Load()),
		Commands:           s.commandStatuses(),
	}
	if h.Enabled {
		h.Writer = "iot2050"
		if c := s.writeCmd.Load(); c != nil {
			cc := *c
			h.Command = &cc
			h.State, h.Reason = cc.State, cc.Reason
			h.StartLiftsStop = cc.State == WriteStopped && s.cfg.Offgrid.SwitchTransitionsEnabled
			if cc.State == WriteStopped && !cc.Since.IsZero() {
				at := cc.Since
				h.StoppedAt = &at
			}
		}
		for _, reg := range s.configuredWriteRegs() {
			if fb, ok := s.feedback(reg); ok {
				h.Registers = append(h.Registers, fb)
			}
		}
	}
	return h
}
