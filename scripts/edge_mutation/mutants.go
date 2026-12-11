package main

// The deliberate defects. Each is one edit of the edge's non-test code
// that changes what the device does; Old is matched with any run of
// whitespace standing for any other, and must be found exactly once.
// The letter of an ID names the file the defect was first written for;
// the run reports the file it is found in now.
var mutants = []mutant{
	// The write state machine: stops, clamps, resets (control.go).
	{
		ID:  "C01",
		Why: "grid loss no longer lifts a latched stop",
		Old: `case offGridMode(m) && (c.state == WriteAwaitStart || c.state == WriteHold || c.state == WriteRun || c.state == WriteStopped):`,
		New: `case offGridMode(m) && (c.state == WriteAwaitStart || c.state == WriteHold || c.state == WriteRun):`,
	},
	{
		ID:  "C02",
		Why: "operator stop reported as a check's prior stop",
		Old: `if c.state == WriteStopped && c.stopAuto {`,
		New: `if c.state == WriteStopped {`,
	},
	{
		ID:  "C03",
		Why: "grid back never leaves mode_stop",
		Old: `case m == SupplyGrid && c.state == WriteModeStop:`,
		New: `case false && m == SupplyGrid && c.state == WriteModeStop:`,
	},
	{
		ID:  "C04",
		Why: "generator run goes on when the grid is back",
		Old: `case c.state == WriteGenRun && (m == SupplyGrid || m == SupplyBlackout || m == SupplyIsland):`,
		New: `case c.state == WriteGenRun && (m == SupplyBlackout || m == SupplyIsland):`,
	},
	{
		ID:  "C05",
		Why: "no settling window on a mode change",
		Old: `settling := in.Supply != nil && in.Supply.Settling`,
		New: `settling := false`,
	},
	{
		ID:  "C06",
		Why: "no stop checks while running with the generator",
		Old: `if (gridStates || c.state == WriteGenRun) && !settling {`,
		New: `if gridStates && !settling {`,
	},
	{
		ID:  "C07",
		Why: "discharge allowed exactly at the SOC floor",
		Old: `if p > 0 && soc <= c.cfg.SocMinPct {`,
		New: `if p > 0 && soc < c.cfg.SocMinPct {`,
	},
	{
		ID:  "C08",
		Why: "first-command cap loses the sign",
		Old: `p = math.Copysign(capKw, p)`,
		New: `p = capKw`,
	},
	{
		ID:  "C09",
		Why: "export ceiling ignores the command's delta",
		Old: `export := -*t.GridPowerKw + (ess - *t.ESSPowerKw)`,
		New: `export := -*t.GridPowerKw`,
	},
	{
		ID:  "C10",
		Why: "a stopped PCS before the start stops writing",
		Old: `if t := in.Tick; c.essStarted && t.PCSShutdown != nil && *t.PCSShutdown {`,
		New: `if t := in.Tick; t.PCSShutdown != nil && *t.PCSShutdown {`,
	},
	{
		ID:  "C11",
		Why: "import stop at 100 % instead of 95 %",
		Old: `limit > 0 && p >= importStopShare*limit`,
		New: `limit > 0 && p >= limit`,
	},
	{
		ID:  "C12",
		Why: "export stop never fires",
		Old: `capKw > 0 && -p > capKw, stopExportAfter`,
		New: `false && capKw > 0 && -p > capKw, stopExportAfter`,
	},
	{
		ID:  "C13",
		Why: "fact tolerance loses the 5 % share",
		Old: `tol = math.Max(factMinTolKw, factTolShare*math.Max(math.Abs(lo), math.Abs(hi)))`,
		New: `tol = factMinTolKw`,
	},
	{
		ID:  "C14",
		Why: "no start grace tolerance",
		Old: `case c.essStarted && now.Sub(c.essStartedAt) < startGrace:`,
		New: `case false:`,
	},
	{
		ID:  "C15",
		Why: "no high-SOC tolerance",
		Old: `if t.SocPercent != nil && *t.SocPercent > c.cfg.SocMaxPct && tol < highSocTolKw {`,
		New: `if false {`,
	},
	{
		ID:  "C16",
		Why: "PV ceiling ignores inverters in fault",
		Old: `return rated * float64(n-f) / float64(n), true`,
		New: `return rated, true`,
	},
	{
		ID:  "C17",
		Why: "grid data hold forgets the last setpoint",
		Old: `c.lastRunESS = cmd.ESSKw`,
		New: `c.lastRunESS = 0`,
	},
	{
		ID:  "C18",
		Why: "island: PV not cut to the load at full charge",
		Old: `if *t.SocPercent >= c.og.IslandPVFullSocPct {`,
		New: `if false {`,
	},
	{
		ID:  "C19",
		Why: "40381=0 written on exit of an island that never came up",
		Old: `case c.state == WriteIslandStop && c.essStarted:`,
		New: `case c.state == WriteIslandStop:`,
	},
	{
		ID:  "C20",
		Why: "stopped on the generator: the PV ceiling does not guard it",
		Old: `if c.genBus { events = append(events, c.genBusPV(in, &cmd)...)`,
		New: "if false {\nevents = append(events, c.genBusPV(in, &cmd)...)",
	},
	{
		ID:  "C21",
		Why: "turning off from the island writes battery setpoints",
		Old: `cmd.ESSHold = c.state == WriteStopping && c.essHold`,
		New: `cmd.ESSHold = false`,
	},
	{
		ID:  "C22",
		Why: "a latched stop can be re-latched (reason overwritten)",
		Old: `if c.state == WriteOff || c.state == WriteStopped || c.state == WriteStopping {`,
		New: `if c.state == WriteOff || c.state == WriteStopping {`,
	},
	{
		ID:  "C23",
		Why: "Encombi data gone: the setpoint held for ever",
		Old: `if st.DataAge <= c.gridHold {`,
		New: `if true {`,
	},
	{
		ID:  "C24",
		Why: "external island latched without VSG",
		Old: `if c.extIsland || islandState(c.state) || !pcsModeVSG(in.Tick) {`,
		New: `if c.extIsland || islandState(c.state) {`,
	},
	{
		ID:  "C25",
		Why: "essHold stays after the island is done",
		Old: `c.essStarted, c.essStartedAt, c.islandPV, c.essHold = false, time.Time{}, false, false`,
		New: `c.essStarted, c.essStartedAt, c.islandPV, c.essHold = false, time.Time{}, false, true`,
	},
	{
		ID:  "C26",
		Why: "Start() drops gridHold (reset slip)",
		Old: `*c = Controller{cfg: c.cfg, og: c.og, lastPVRatedKw: c.lastPVRatedKw, genBus: c.genBus, lastMode: c.lastMode, gridHold: c.gridHold}`,
		New: `*c = Controller{cfg: c.cfg, og: c.og, lastPVRatedKw: c.lastPVRatedKw, genBus: c.genBus, lastMode: c.lastMode}`,
	},
	{
		ID:  "C27",
		Why: "the reset drops lastPVRatedKw (reset slip)",
		Old: `*c = Controller{cfg: c.cfg, og: c.og, lastPVRatedKw: c.lastPVRatedKw, genBus: c.genBus, lastMode: c.lastMode, gridHold: c.gridHold}`,
		New: `*c = Controller{cfg: c.cfg, og: c.og, genBus: c.genBus, lastMode: c.lastMode, gridHold: c.gridHold}`,
	},
	{
		ID:  "C28",
		Why: "the reset drops genBus (reset slip)",
		Old: `*c = Controller{cfg: c.cfg, og: c.og, lastPVRatedKw: c.lastPVRatedKw, genBus: c.genBus, lastMode: c.lastMode, gridHold: c.gridHold}`,
		New: `*c = Controller{cfg: c.cfg, og: c.og, lastPVRatedKw: c.lastPVRatedKw, lastMode: c.lastMode, gridHold: c.gridHold}`,
	},
	{
		ID:  "C29",
		Why: "modeStop keeps firstConfirmed",
		Old: `c.essStarted, c.essStartedAt, c.firstConfirmed = false, time.Time{}, false c.gen = genState{pvCeil: c.gen.pvCeil, pvZeroSince: c.gen.pvZeroSince}`,
		New: "c.essStarted, c.essStartedAt = false, time.Time{}\nc.gen = genState{pvCeil: c.gen.pvCeil, pvZeroSince: c.gen.pvZeroSince}",
	},
	{
		ID:  "C30",
		Why: "gridBack keeps the prior stop warning",
		Old: `c.priorStop = "" c.resetChecks()`,
		New: `c.resetChecks()`,
	},
	{
		ID:  "C31",
		Why: "voltage stop after 100 s",
		Old: `stopVoltageAfter = 10 * time.Second`,
		New: `stopVoltageAfter = 100 * time.Second`,
	},
	{
		ID:  "C32",
		Why: "export stop after an hour",
		Old: `stopExportAfter = time.Minute`,
		New: `stopExportAfter = time.Hour`,
	},
	{
		ID:  "C33",
		Why: "import stop after 50 s",
		Old: `stopImportAfter = 5 * time.Second`,
		New: `stopImportAfter = 50 * time.Second`,
	},
	{
		ID:  "C34",
		Why: "poll loss stop after 100 s",
		Old: `stopPollLossAfter = 10 * time.Second`,
		New: `stopPollLossAfter = 100 * time.Second`,
	},
	{
		ID:  "C35",
		Why: "fact stop after 300 s",
		Old: `factStopAfter = 30 * time.Second`,
		New: `factStopAfter = 300 * time.Second`,
	},
	{
		ID:  "C36",
		Why: "zero tolerance 20 kW",
		Old: `factZeroTolKw = 2.0`,
		New: `factZeroTolKw = 20.0`,
	},
	{
		ID:  "C37",
		Why: "turning off waits 150 s",
		Old: `stoppingTimeout = 15 * time.Second`,
		New: `stoppingTimeout = 150 * time.Second`,
	},
	{
		ID:  "C38",
		Why: "stale command lives 500 s",
		Old: `commandStaleAfter = 5 * time.Second`,
		New: `commandStaleAfter = 500 * time.Second`,
	},
	{
		ID:  "C39",
		Why: "PCS mode stop after 100 s",
		Old: `stopPCSModeAfter = 10 * time.Second`,
		New: `stopPCSModeAfter = 100 * time.Second`,
	},
	{
		ID:  "C40",
		Why: "line undervoltage threshold 250 V",
		Old: `{"лінія", "лінія", lineVoltageKeys(""), lineMinV, true},`,
		New: `{"лінія", "лінія", lineVoltageKeys(""), 250, true},`,
	},
	{
		ID:  "C41",
		Why: "phase undervoltage threshold 100 V",
		Old: `return append([]voltageGroup{{"фаза", "фази", meterPhaseKeys, phaseMinV, false}}, groups...)`,
		New: `return append([]voltageGroup{{"фаза", "фази", meterPhaseKeys, 100, false}}, groups...)`,
	},
	{
		ID:  "C42",
		Why: "40737 != 4 no longer stops",
		Old: `if mode, bad := controlModeOff(in.Tick); bad {`,
		New: `if mode, bad := controlModeOff(in.Tick); false && bad {`,
	},
	{
		ID:  "C43",
		Why: "no initial hold",
		Old: `if c.state == WriteHold && in.Now.Sub(c.since) >= c.holdFor {`,
		New: `if c.state == WriteHold {`,
	},

	// The only way to the loggers (writer.go).
	{
		ID:  "W01",
		Why: "guardedWrite ignores the flag (sanity: must die)",
		Old: `if !s.gate.Enabled() { return errWriteOff } if !writableAddr(reg.Addr) {`,
		New: `if !writableAddr(reg.Addr) {`,
	},
	{
		ID:  "W02",
		Why: "any register writable",
		Old: `if !writableAddr(reg.Addr) { return errNotWritable } return w.WriteMultiple`,
		New: `return w.WriteMultiple`,
	},
	{
		ID:  "W03",
		Why: "non-zero value into a start/stop register",
		Old: `if !vsg && !blackStart && (value != 0 || !(oneShotAddr(addr) || pcsMode)) {`,
		New: `if !vsg && !blackStart && !(oneShotAddr(addr) || pcsMode) {`,
	},
	{
		ID:  "W04",
		Why: "40199 goes out of PQ / onto a dead bus",
		Old: `if addr == regESSStart && role != RolePV {`,
		New: `if false {`,
	},
	{
		ID:  "W05",
		Why: "44365=1 without the owner's switch",
		Old: `vsg := pcsMode && value == 1 && id == CmdPCSVSG && og.IslandVSGAllowed`,
		New: `vsg := pcsMode && value == 1 && id == CmdPCSVSG`,
	},
	{
		ID:  "W06",
		Why: "battery setpoints written in the island",
		Old: `if c.ESSHold && reg.Role == RoleESS {`,
		New: `if false {`,
	},
	{
		ID:  "W07",
		Why: "a stale command keeps going out",
		Old: `if c := s.writeCmd.Load(); c != nil && now.Sub(c.At) <= commandStaleAfter {`,
		New: `if c := s.writeCmd.Load(); c != nil {`,
	},
	{
		ID:  "W08",
		Why: "island reference written every writer tick",
		Old: `if ref && time.Since(w.lastRef) < s.cfg.Offgrid.IslandPowerRefPeriod-refSlack {`,
		New: `if false && ref && time.Since(w.lastRef) < s.cfg.Offgrid.IslandPowerRefPeriod-refSlack {`,
	},
	{
		ID:  "W09",
		Why: "battery logger refusals tolerated without the switch",
		Old: `if !s.cfg.Control.Write.TolerateStoppedESSRefusal {`,
		New: `if false {`,
	},
	{
		ID:  "W10",
		Why: "turning off confirmed with a non-zero 40381",
		Old: `if reg.Addr == regESSPower.Addr && fb.Kw != 0 {`,
		New: `if false {`,
	},
	{
		ID:  "W11",
		Why: "a lower readback of 40381 counts as taken",
		Old: `if reg.Addr == regPVLimit.Addr && got < raw { fb.OK, fb.Clipped = true, true`,
		New: "if got < raw {\nfb.OK, fb.Clipped = true, true",
	},
	{
		ID:  "W12",
		Why: "a failed write is never reported as a fault",
		Old: `if fb.OK || fb.Tolerated { continue`,
		New: "if true {\ncontinue",
	},
	{
		ID:  "W13",
		Why: "no fault when the writer cannot connect",
		Old: `if now.Sub(w.dialFailedSince) >= writeDialFaultAfter {`,
		New: `if false {`,
	},
	{
		ID:  "W14",
		Why: "black start registers without the owner's switch",
		Old: `blackStart := role == RoleESS && og.IslandVSGAllowed && og.BlackStart() && islandRegisterWrite(id, addr, value)`,
		New: `blackStart := role == RoleESS && og.BlackStart() && islandRegisterWrite(id, addr, value)`,
	},
	{
		ID:  "W15",
		Why: "one-shots go by the other Modbus function",
		Old: `if s.cfg.Modbus.fc16() {`,
		New: `if !s.cfg.Modbus.fc16() {`,
	},
	{
		ID:  "W16",
		Why: "PV logger refusal tolerated for ever",
		Old: `if fb.At.Sub(first) < refuseGrace {`,
		New: `if true {`,
	},
	{
		ID:  "W17",
		Why: "stale command keeps the battery power",
		Old: `safe := WriteCommand{At: now, State: WriteStopped, ESSKw: 0, Reason: "команда застаріла"}`,
		New: `safe := WriteCommand{At: now, State: WriteStopped, ESSKw: s.writeCmd.Load().ESSKw, Reason: "команда застаріла"}`,
	},
	{
		ID:  "W18",
		Why: "refuse grace 300 s",
		Old: `refuseGrace = 30 * time.Second`,
		New: `refuseGrace = 300 * time.Second`,
	},
	{
		ID:  "W19",
		Why: "encode truncates instead of rounding",
		Old: `raw := int64(math.Round(kw * r.Scale))`,
		New: `raw := int64(kw * r.Scale)`,
	},

	// Buttons, one-shots, turning off (commands.go).
	{
		ID:  "K01",
		Why: "a start goes out after a latched stop",
		Old: `if state := s.ctl.State(); cmd.Start && (state == WriteStopped || state == WriteStopping) {`,
		New: `if state := s.ctl.State(); cmd.Start && state == WriteStopping {`,
	},
	{
		ID:  "K02",
		Why: "battery start without PQ",
		Old: `if cmd.Target == "ess" && cmd.Start && (t == nil || !pcsModePQ(*t)) {`,
		New: `if false {`,
	},
	{
		ID:  "K03",
		Why: "PCS mode set on a running battery",
		Old: `if cmd.ID == CmdPCSPQ && (t == nil || !essStoppedOn(*t)) {`,
		New: `if false {`,
	},
	{
		ID:  "K04",
		Why: "internal one-shots (VSG, black start) accepted from the console",
		Old: `if !ok || internalOneShots[req.id] {`,
		New: `if !ok {`,
	},
	{
		ID:  "K05",
		Why: "closed buttons can be pressed",
		Old: `if a := s.avail.Button(req.id); !a.OK {`,
		New: `if a := s.avail.Button(req.id); false && !a.OK {`,
	},
	{
		ID:  "K06",
		Why: "a start interrupted by a stop stays open",
		Old: `c.State, c.DoneAt, c.Note = CmdNotConfirmed, &at, "перервано зупинкою"`,
		New: `c.Note = "перервано зупинкою"; _ = at`,
	},
	{
		ID:  "K07",
		Why: "operator stop with the generator leaves gen_run",
		Old: `s.ctl.OperatorStopOffgrid(now, "«"+cmd.Label+"» ("+by+")")`,
		New: `{}`,
	},
	{
		ID:  "K08",
		Why: "an accepted start is not counted as started by the test",
		Old: `s.essStartSent.Store(true)`,
		New: `{}`,
	},
	{
		ID:  "K09",
		Why: "a latched stop does not stop the battery",
		Old: `if s.essStartedByTest() && !s.sess.essStopConfirmed { s.sendOneShot(ctx, now, oneShots[CmdESSStop], "edge: зупинка", true)`,
		New: "if false {\ns.sendOneShot(ctx, now, oneShots[CmdESSStop], \"edge: зупинка\", true)",
	},
	{
		ID:  "K10",
		Why: "auto stops go out under an external island",
		Old: `s.sess.autoStopSent = true if s.ctl.ExternalIsland() {`,
		New: "s.sess.autoStopSent = true\nif false {",
	},
	{
		ID:  "K11",
		Why: "operator turning off does not stop a battery the test did not start",
		Old: `} else if (s.sess.disableByOperator || s.essStartedByTest()) && !s.sess.essStopConfirmed {`,
		New: `} else if s.essStartedByTest() && !s.sess.essStopConfirmed {`,
	},
	{
		ID:  "K12",
		Why: "turning off on the generator leaves the sun running",
		Old: `} else if s.sess.pvStartedByTest || s.ctl.GeneratorBus() {`,
		New: `} else if s.sess.pvStartedByTest {`,
	},
	{
		ID:  "K13",
		Why: "turned off from the island: PCS left in VSG",
		Old: `if s.ctl.TurningOffFromIsland() && !pcsModePQ(t) {`,
		New: `if false {`,
	},
	{
		ID:  "K14",
		Why: "turning off does not wait for the safe readback",
		Old: `if !confirmed && !s.ctl.StoppingTimedOut(now) {`,
		New: `if false {`,
	},
	{
		ID:  "K15",
		Why: "44365=0 sent on a running battery",
		Old: `if s.sess.pqSent || s.ctl.State() != WriteAwaitStart || !essStoppedOn(t) || s.essStartedByTest() {`,
		New: `if s.sess.pqSent || s.ctl.State() != WriteAwaitStart || s.essStartedByTest() {`,
	},
	{
		ID:  "K16",
		Why: "switch-OFF stop fires off the grid too",
		Old: `off := s.supply != nil && sup.Fresh && sup.Mode == SupplyGrid && held &&`,
		New: `off := s.supply != nil && sup.Fresh && held &&`,
	},
	{
		ID:  "K17",
		Why: "array stop judged at once",
		Old: `return essStoppedOn(t) && (c.ID != CmdArrayStopESS || now.Sub(acceptedAt) >= arrayStopObserveAfter)`,
		New: `return essStoppedOn(t)`,
	},
	{
		ID:  "K18",
		Why: "generator start after PQ without re-checking the gate",
		Old: `if d.confirmed && s.genStartGate(t).OK {`,
		New: `if d.confirmed {`,
	},
	{
		ID:  "K19",
		Why: "generator start with the switch out of PQ",
		Old: `case st.Switch != SwitchPQ: return Avail{Reason: "перемикач на шафі не в PQ"}`,
		New: "case false:\nreturn Avail{Reason: \"перемикач на шафі не в PQ\"}",
	},
	{
		ID:  "K20",
		Why: "PV start on the generator while writing turns off",
		Old: `case s.ctl.State() == WriteOff || s.ctl.State() == WriteStopping:`,
		New: `case false:`,
	},
	{
		ID:  "K21",
		Why: "session state survives turning off (reset slip)",
		Old: `s.sess = writeSession{} s.essStartSent.Store(false)`,
		New: `s.essStartSent.Store(false)`,
	},
	{
		ID:  "K22",
		Why: "a stuck writer leaves a command pending for ever",
		Old: `if st.Answer == AnswerPending && now.Sub(st.SentAt) > commandAnswerTimeout {`,
		New: `if false && st.Answer == AnswerPending {`,
	},
	{
		ID:  "K23",
		Why: "an unconfirmed command never times out",
		Old: `case now.After(*st.Deadline):`,
		New: `case false:`,
	},
	{
		ID:  "K24",
		Why: "operator stop also stops what the test started",
		Old: `if s.sess.autoStopSent || !s.ctl.StopAuto() {`,
		New: `if s.sess.autoStopSent {`,
	},
	{
		ID:  "K25",
		Why: "confirm window 30 min",
		Old: `commandConfirmWindow = 3 * time.Minute`,
		New: `commandConfirmWindow = 30 * time.Minute`,
	},
	{
		ID:  "K26",
		Why: "PCS mode confirm window 300 s",
		Old: `pcsModeConfirmWindow = 30 * time.Second`,
		New: `pcsModeConfirmWindow = 300 * time.Second`,
	},
	{
		ID:  "K27",
		Why: "start button writes the stop register",
		Old: `CmdESSStart: {CmdESSStart, 40199, RoleESS,`,
		New: `CmdESSStart: {CmdESSStart, 40198, RoleESS,`,
	},
	{
		ID:  "K28",
		Why: "PV stop writes the start register",
		Old: `CmdPVStop: {CmdPVStop, 40196, RolePV,`,
		New: `CmdPVStop: {CmdPVStop, 40197, RolePV,`,
	},
	{
		ID:  "K29",
		Why: "quick and normal black start values swapped",
		Old: `var oneShotValue = map[string]uint16{CmdPCSVSG: 1, CmdBSQuick: 3, CmdBSNormal: 1, CmdBSVoltage: 2}`,
		New: `var oneShotValue = map[string]uint16{CmdPCSVSG: 1, CmdBSQuick: 1, CmdBSNormal: 3, CmdBSVoltage: 2}`,
	},
	{
		ID:  "K30",
		Why: "40202/40203 writable",
		Old: `func oneShotAddr(addr uint16) bool { return addr >= 40196 && addr <= 40201 }`,
		New: `func oneShotAddr(addr uint16) bool { return addr >= 40196 && addr <= 40203 }`,
	},

	// The island's entry, run and exit (island.go).
	{
		ID:  "I01",
		Why: "island start with incomer 2 closed",
		Old: `case sup.Breaker(diT1) || sup.Breaker(diT2): return Avail{Reason: "вимикачі вводів`,
		New: "case sup.Breaker(diT1):\nreturn Avail{Reason: \"вимикачі вводів",
	},
	{
		ID:  "I02",
		Why: "island does not stop when incomer 2 closes",
		Old: `case sup.Breaker(diT1) || sup.Breaker(diT2): return "замкнувся вимикач вводу"`,
		New: "case sup.Breaker(diT1):\nreturn \"замкнувся вимикач вводу\"",
	},
	{
		ID:  "I03",
		Why: "island start without the switch in VSG",
		Old: `case !sup.SwitchHeld(now, SwitchVSG, og.IslandSwitchHold):`,
		New: `case false:`,
	},
	{
		ID:  "I04",
		Why: "island start with the generator breaker closed",
		Old: `case sup.Breaker(diGen): return Avail{Reason: "вимикач генератора має бути розімкнений"}`,
		New: "case false:\nreturn Avail{Reason: \"вимикач генератора має бути розімкнений\"}",
	},
	{
		ID:  "I05",
		Why: "island start on a running battery",
		Old: `case !essStoppedOn(t): return Avail{Reason: "УЗЕ має бути зупинена (40540)"}`,
		New: "case false:\nreturn Avail{Reason: \"УЗЕ має бути зупинена (40540)\"}",
	},
	{
		ID:  "I06",
		Why: "island start below the minimum charge",
		Old: `case t.SocPercent == nil || *t.SocPercent <= og.IslandStartMinSocPct:`,
		New: `case false:`,
	},
	{
		ID:  "I07",
		Why: "island retry at once after a failed start",
		Old: `case !s.isl.failedAt.IsZero() && now.Sub(s.isl.failedAt) < og.IslandRetryAfter:`,
		New: `case false:`,
	},
	{
		ID:  "I08",
		Why: "entry does not stop when a breaker closes",
		Old: `if why := s.islandExitWhy(now, t); why != "" && !(why == "УЗЕ зупинилась (40540)") {`,
		New: `if why := s.islandExitWhy(now, t); false && why != "" {`,
	},
	{
		ID:  "I09",
		Why: "a stale 44361=5 before 44362 fails the entry (30.11)",
		Old: `case s.isl.bsMoved && v == bsFailed:`,
		New: `case v == bsFailed:`,
	},
	{
		ID:  "I10",
		Why: "island up without the 3 s hold",
		Old: `if now.Sub(s.isl.okSince) >= islandHoldOK {`,
		New: `if true {`,
	},
	{
		ID:  "I11",
		Why: "exit skips 40381=0",
		Old: `if s.isl.up { s.islandPhase(ctx, now, islExitRef)`,
		New: "if false {\ns.islandPhase(ctx, now, islExitRef)",
	},
	{
		ID:  "I12",
		Why: "failed black start: 44360=0 not sent",
		Old: `if s.isl.bsArmed { s.isl.bsArmed, s.isl.force = false, true`,
		New: "if false {\ns.isl.bsArmed, s.isl.force = false, true",
	},
	{
		ID:  "I13",
		Why: "after a black start 44365=0 skipped when 44364 reads PQ",
		Old: `if !pcsModePQ(t) || s.isl.force {`,
		New: `if !pcsModePQ(t) {`,
	},
	{
		ID:  "I14",
		Why: "island never stops at the charge floor",
		Old: `case t.SocPercent != nil && *t.SocPercent <= s.islandFloorPct(): return fmt.Sprintf("заряд`,
		New: "case false:\nreturn fmt.Sprintf(\"заряд",
	},
	{
		ID:  "I15",
		Why: "island does not see the battery stop",
		Old: `case essStoppedOn(t): return "УЗЕ зупинилась (40540)"`,
		New: "case false:\nreturn \"УЗЕ зупинилась (40540)\"",
	},
	{
		ID:  "I16",
		Why: "island does not stop when the switch leaves VSG",
		Old: `case sup.Fresh && sup.Switch != SwitchVSG && sup.Switch != SwitchUnknown && now.Sub(sup.SwitchSince) >= og.IslandSwitchHold:`,
		New: `case false && sup.Fresh && now.Sub(sup.SwitchSince) >= og.IslandSwitchHold:`,
	},
	{
		ID:  "I17",
		Why: "stepwise: island up without a live bus",
		Old: `case !essStoppedOn(t) && busLive: s.islandUp(ctx, now, t)`,
		New: "case !essStoppedOn(t):\ns.islandUp(ctx, now, t)",
	},
	{
		ID:  "I18",
		Why: "one-click: island up without VSG",
		Old: `case pcsModeVSG(t) && !essStoppedOn(t) && busLive:`,
		New: `case !essStoppedOn(t) && busLive:`,
	},
	{
		ID:  "I19",
		Why: "island up does not start the sun",
		Old: `if !pvRunningOn(t) { s.islandSend(ctx, now, CmdIslandPVStart)`,
		New: "if false {\ns.islandSend(ctx, now, CmdIslandPVStart)",
	},
	{
		ID:  "I20",
		Why: "after 44360=0 the battery stop is not sent",
		Old: `// may be half up (§5.1: 44360 = 0, 40198, 44365 = 0).
	s.islandSend(ctx, now, CmdIslandESSStop)
	s.islandPhase(ctx, now, islExitStop)`,
		New: `// may be half up (§5.1: 44360 = 0, 40198, 44365 = 0).
	s.islandPhase(ctx, now, islExitStop)`,
	},
	{
		ID:  "I21",
		Why: "exit waits for 40381=0 for ever",
		Old: `(fb.OK || fb.Tolerated)) || elapsed >= islandRefZeroWait {`,
		New: `(fb.OK || fb.Tolerated)) {`,
	},
	{
		ID:  "I22",
		Why: "failed start sets no retry lock",
		Old: `s.isl.failedAt, s.isl.failWhy = now, why`,
		New: `s.isl.failWhy = why`,
	},
	{
		ID:  "I23",
		Why: "islandDone forgets the failed start (reset slip)",
		Old: `s.isl = islandSeq{failedAt: s.isl.failedAt, failWhy: s.isl.failWhy}`,
		New: `s.isl = islandSeq{}`,
	},
	{
		ID:  "I24",
		Why: "quick preparation after a long dead bus",
		Old: `return !d.IsZero() && now.Sub(d) <= s.cfg.Offgrid.IslandQuickPrepMaxDead`,
		New: `return !d.IsZero()`,
	},
	{
		ID:  "I25",
		Why: "44361 not read on a dead bus",
		Old: `return sup.Fresh && (sup.Mode == SupplyBlackout || sup.Mode == SupplyIsland)`,
		New: `return false && sup.Fresh`,
	},
	{
		ID:  "I26",
		Why: "entry waits for the battery stop for ever",
		Old: `case elapsed > s.cfg.Offgrid.IslandStopTimeout: s.islandFail(ctx, now, t, "УЗЕ не зупинилась")`,
		New: "case false:\ns.islandFail(ctx, now, t, \"УЗЕ не зупинилась\")",
	},
	{
		ID:  "I27",
		Why: "one-click entry never times out",
		Old: `if elapsed > s.cfg.Offgrid.IslandOneClickTimeout {`,
		New: `if false {`,
	},
	{
		ID:  "I28",
		Why: "exit waits for PQ for ever",
		Old: `case pcsModePQ(t): s.islandDone(ctx, now, "") case elapsed > s.cfg.Offgrid.IslandVSGTimeout:`,
		New: "case pcsModePQ(t):\ns.islandDone(ctx, now, \"\")\ncase false:",
	},
	{
		ID:  "I29",
		Why: "no alarm when the island reference stops",
		Old: `if s.islandRefKw(now, t) == nil {`,
		New: `if false {`,
	},
	{
		ID:  "I31",
		Why: "island start without the owner's switch",
		Old: `case !og.IslandActionsEnabled || s.supply == nil:`,
		New: `case s.supply == nil:`,
	},
	{
		ID:  "I32",
		Why: "island up not remembered: exit skips 40381=0",
		Old: `s.isl.since, s.isl.phase, s.isl.bsArmed, s.isl.up = now, islRun, false, true`,
		New: `s.isl.since, s.isl.phase, s.isl.bsArmed, s.isl.up = now, islRun, false, false`,
	},
	{
		ID:  "I33",
		Why: "island hold 30 s",
		Old: `const islandHoldOK = 3 * time.Second`,
		New: `const islandHoldOK = 30 * time.Second`,
	},
	{
		ID:  "I34",
		Why: "no «запускайте генератор» warning",
		Old: `if t.SocPercent != nil && *t.SocPercent <= og.IslandSocWarnPct && !s.isl.warned {`,
		New: `if false {`,
	},

	// Turning writing on and the write step (write_service.go).
	{
		ID:  "S01",
		Why: "second grid loss does not stop what was started since",
		Old: `if before == WriteModeStop && s.ctl.State() != WriteModeStop {`,
		New: `if false && before == WriteModeStop {`,
	},
	{
		ID:  "S02",
		Why: "a write fault restarts turning off",
		Old: `if !s.gate.Enabled() || s.ctl.State() == WriteStopping { return } s.writeEventDeduped(ctx, Event{ TS: f.at`,
		New: "if !s.gate.Enabled() {\nreturn\n}\ns.writeEventDeduped(ctx, Event{\nTS: f.at",
	},
	{
		ID:  "S03",
		Why: "writing on without the PIN",
		Old: `if !req.pinOK {`,
		New: `if false {`,
	},
	{
		ID:  "S04",
		Why: "writing on without the site code",
		Old: `if strings.TrimSpace(req.confirm) != s.cfg.SiteID {`,
		New: `if false {`,
	},
	{
		ID:  "S05",
		Why: "writing on with failed preconditions",
		Old: `if !p.OK { return writeReply{Error: "не виконані передумови запису"`,
		New: `if false && !p.OK { return writeReply{Error: "не виконані передумови запису"`,
	},
	{
		ID:  "S06",
		Why: "writing on off-grid waits for a grid start",
		Old: `case s.supply != nil && (s.supplyNow.Mode == SupplyBlackout || s.supplyNow.Mode == SupplyGenerator):`,
		New: `case false:`,
	},
	{
		ID:  "S07",
		Why: "«0 кВт» latches a stop in the island",
		Old: `if islandState(s.ctl.State()) { return writeReply{Error: "в острові потужність УЗЕ не задається`,
		New: "if false {\nreturn writeReply{Error: \"в острові потужність УЗЕ не задається",
	},
	{
		ID:  "S08",
		Why: "precondition: battery need not be stopped",
		Old: `add("ess_stopped", essStoppedOn(t) || resume,`,
		New: `add("ess_stopped", true,`,
	},
	{
		ID:  "S09",
		Why: "precondition: 40737 need not be 4",
		Old: `add("control_mode_"+k, has && v == controlModeRemote,`,
		New: `add("control_mode_"+k, true,`,
	},
	{
		ID:  "S10",
		Why: "precondition: override ignored",
		Old: `add("override", !ov.activeAt(now),`,
		New: `add("override", true,`,
	},
	{
		ID:  "S11",
		Why: "precondition: no export ceiling needed",
		Old: `add("export_cap", capKw > 0,`,
		New: `add("export_cap", true,`,
	},
	{
		ID:  "S12",
		Why: "island reference repeats a stale 40392",
		Old: `if t.ESSPowerKw == nil || now.Sub(s.norm.ESSReadAt()) > islandRefFresh {`,
		New: `if t.ESSPowerKw == nil {`,
	},
	{
		ID:  "S13",
		Why: "writing on with the generator and the switch out of PQ",
		Old: `p.OK = fresh && sp.Switch == SwitchPQ`,
		New: `p.OK = fresh`,
	},
	{
		ID:  "S14",
		Why: "an expired manifest's export ceiling stays",
		Old: `if m := s.manifest.Load(); m != nil && m.ActiveAt(now) { return m.GridLimits.ExportCapKw`,
		New: "if m := s.manifest.Load(); m != nil {\nreturn m.GridLimits.ExportCapKw",
	},
	{
		ID:  "S15",
		Why: "a stale inverter sweep still cuts the PV ceiling",
		Old: `if n == 0 || !s.fleetFresh(now, fleet) {`,
		New: `if n == 0 || fleet == nil {`,
	},
	{
		ID:  "S16",
		Why: "island reference above 40492",
		Old: `if m := t.ESSDischargeMaxKw; m != nil && v > *m {`,
		New: `if m := t.ESSDischargeMaxKw; false && m != nil && v > *m {`,
	},
	{
		ID:  "S17",
		Why: "precondition: stale telemetry accepted",
		Old: `add("telemetry", t.DataQuality == QualityOK || t.DataQuality == QualityEstimated,`,
		New: `add("telemetry", true,`,
	},
	{
		ID:  "S18",
		Why: "precondition: logger alarms ignored",
		Old: `add("alarms", clear,`,
		New: `add("alarms", true,`,
	},
	{
		ID:  "S19",
		Why: "disable pressed twice restarts turning off",
		Old: `if s.ctl.State() == WriteStopping { return writeReply{Error: "запис уже вимикається`,
		New: "if false {\nreturn writeReply{Error: \"запис уже вимикається",
	},
	{
		ID:  "S20",
		Why: "precondition: old tick accepted",
		Old: `if tick == nil || now.Sub(tick.TS) > 5*time.Second {`,
		New: `if tick == nil {`,
	},
	{
		ID:  "S21",
		Why: "auto stops never sent",
		Old: `s.sendAutoStops(ctx, now)`,
		New: `{}`,
	},
	{
		ID:  "S22",
		Why: "switch OFF does not stop the battery",
		Old: `s.switchOffStop(ctx, now, tick)`,
		New: `{}`,
	},
	{
		ID:  "S23",
		Why: "PQ not sent after writing on",
		Old: `s.sendPQ(ctx, now, tick)`,
		New: `{}`,
	},

	// Work with the generator (generator.go).
	{
		ID:  "G02",
		Why: "charge held for ever on stale data",
		Old: `if st.DataAge >= og.GeneratorChargeHold {`,
		New: `if false && st.DataAge >= og.GeneratorChargeHold {`,
	},
	{
		ID:  "G03",
		Why: "discharge below the SOC floor with the generator",
		Old: `case want > 0 && *soc <= c.cfg.SocMinPct:`,
		New: `case false:`,
	},
	{
		ID:  "G05",
		Why: "no ramp of the battery command",
		Old: `if d := want - last; math.Abs(d) > c.og.GeneratorStepKw {`,
		New: `if d := want - last; false && math.Abs(d) > c.og.GeneratorStepKw {`,
	},
	{
		ID:  "G06",
		Why: "no discharge over the generator's rating",
		Old: `case p > og.GeneratorRatedKw:`,
		New: `case false:`,
	},
	{
		ID:  "G07",
		Why: "PV not cut when the generator is under its minimum",
		Old: `case (lower || reserve) && p < floor:`,
		New: `case false && (lower || reserve) && p < floor:`,
	},
	{
		ID:  "G08",
		Why: "generator control goes on in a transition",
		Old: `if st.Mode == SupplyTransition {`,
		New: `if false {`,
	},
	{
		ID:  "G09",
		Why: "charge above the SOC maximum with the generator",
		Old: `case want < 0 && *soc >= socMax:`,
		New: `case false:`,
	},
	{
		ID:  "G10",
		Why: "PV ceiling jumps up with the generator",
		Old: `ceiling = math.Min(normal, ceiling+og.GeneratorPVRampKw)`,
		New: `ceiling = normal`,
	},
	{
		ID:  "G11",
		Why: "stale data keep a discharge too",
		Old: `ess := math.Min(c.gen.last, 0)`,
		New: `ess := c.gen.last`,
	},

	// The engine's verdict and clamps (shadow.go).
	{
		ID:  "H01",
		Why: "engine: discharge below SOC min",
		Old: `if p > 0 && soc <= params.socMinPct {`,
		New: `if false {`,
	},
	{
		ID:  "H02",
		Why: "regulated cover clamped by the node balance",
		Old: `if p <= 0 || t.PVPowerKw == nil || t.LoadPowerKw == nil || params.exportAllowed || params.regulated {`,
		New: `if p <= 0 || t.PVPowerKw == nil || t.LoadPowerKw == nil || params.exportAllowed {`,
	},
	{
		ID:  "H03",
		Why: "self-consumption charges from the grid",
		Old: `if -p > surplus {`,
		New: `if false {`,
	},
	{
		ID:  "H04",
		Why: "policy charge limit ignored",
		Old: `if p < 0 && params.chargeMaxKw > 0 && -p > params.chargeMaxKw {`,
		New: `if false {`,
	},
	{
		ID:  "H05",
		Why: "an expired manifest keeps its plan",
		Old: `if !m.ActiveAt(now) {`,
		New: `if false {`,
	},
	{
		ID:  "H06",
		Why: "engine ignores PCS shutdown",
		Old: `case t.PCSShutdown != nil && *t.PCSShutdown: d.ReasonCode = "pcs_shutdown"`,
		New: "case false:\nd.ReasonCode = \"pcs_shutdown\"",
	},
	{
		ID:  "H07",
		Why: "engine ignores a data fault",
		Old: `case t.DataQuality == QualityFault: d.ReasonCode = "data_fault"`,
		New: "case false:\nd.ReasonCode = \"data_fault\"",
	},
	{
		ID:  "H08",
		Why: "an island row of the plan runs on the grid",
		Old: `if iv.Offgrid {`,
		New: `if false {`,
	},
	{
		ID:  "H09",
		Why: "manual export clamped to no export",
		Old: `p.exportAllowed = true`,
		New: `p.exportAllowed = false`,
	},
	{
		ID:  "H10",
		Why: "engine ignores logger alarms",
		Old: `case t.SLAlarmActive(): words, _ := t.SLAlarmWords() hex := slAlarmHex(words) d.ReasonCode = "sl_alarm"`,
		New: "case false:\nwords, _ := t.SLAlarmWords()\nhex := slAlarmHex(words)\nd.ReasonCode = \"sl_alarm\"",
	},
	{
		ID:  "H11",
		Why: "manual cap not applied",
		Old: `p.importCapKw = c.Value`,
		New: `p.importCapKw = 0`,
	},

	// Manual blocks (manual.go).
	{
		ID:  "N01",
		Why: "manual import cap does not cut the charge",
		Old: `p += predicted - capKw`,
		New: `p += 0`,
	},
	{
		ID:  "N02",
		Why: "charge-to-SOC goes on past the target",
		Old: `case *t.SocPercent >= c.Value:`,
		New: `case false:`,
	},
	{
		ID:  "N03",
		Why: "cover discharges its whole limit",
		Old: `s.kw = math.Min(c.Value, math.Max(0, *load-*pv))`,
		New: `s.kw = c.Value`,
	},
	{
		ID:  "N04",
		Why: "spread target ignores the time left",
		Old: `s.kw = -missing / left`,
		New: `s.kw = -missing`,
	},
	{
		ID:  "N05",
		Why: "manual export ignores the load",
		Old: `s.kw = *load - *pv + c.Value`,
		New: `s.kw = c.Value`,
	},

	// Manifest validation (manifest.go).
	{
		ID:  "F01",
		Why: "a manifest asking for writing accepted",
		Old: `if m.WriteEnabled {`,
		New: `if false {`,
	},
	{
		ID:  "F02",
		Why: "unnumbered manifest accepted while writing",
		Old: `if writing && m.ManifestSeq == 0 {`,
		New: `if false {`,
	},
	{
		ID:  "F03",
		Why: "the same manifest number accepted again",
		Old: `if m.ManifestSeq > 0 && appliedSeq > 0 && m.ManifestSeq <= appliedSeq {`,
		New: `if m.ManifestSeq > 0 && appliedSeq > 0 && m.ManifestSeq < appliedSeq {`,
	},
	{
		ID:  "F04",
		Why: "manifest never expires",
		Old: `if !m.ValidUntil.IsZero() && t.After(m.ValidUntil) {`,
		New: `if false {`,
	},
	{
		ID:  "F05",
		Why: "the first interval covers all later time",
		Old: `&& t.Before(iv.TS.Add(d)) {`,
		New: `&& (true || t.Before(iv.TS.Add(d))) {`,
	},
	{
		ID:  "F06",
		Why: "another site's manifest accepted",
		Old: `if m.SiteID != siteID {`,
		New: `if false {`,
	},

	// The write flag (writegate.go).
	{
		ID:  "Q01",
		Why: "writing resumes after a restart (sanity: must die)",
		Old: `g.state = prev if !prev.Enabled {`,
		New: "g.state = prev\ng.on.Store(prev.Enabled)\nif !prev.Enabled {",
	},
	{
		ID:  "Q02",
		Why: "Disable does not drop the flag (sanity: must die)",
		Old: `g.on.Store(false) g.mu.Lock()`,
		New: `g.mu.Lock()`,
	},

	// Ticks and data quality (tick.go).
	{
		ID:  "T01",
		Why: "SOC blink 0 taken as a reading",
		Old: `if n.lastSoc >= socBlinkFloorPct && now.Sub(n.lastSocAt) <= socBlinkWindow {`,
		New: `if false {`,
	},
	{
		ID:  "T02",
		Why: "old data never become a fault",
		Old: `if !ok || now.Sub(r.at) > n.faultAfter {`,
		New: `if !ok {`,
	},
	{
		ID:  "T03",
		Why: "old data never become stale",
		Old: `if now.Sub(r.at) > n.staleAfter && quality != QualityFault {`,
		New: `if false {`,
	},
	{
		ID:  "T04",
		Why: "ESS sign config ignored",
		Old: `t.ESSPowerKw = f64ptr(v * essSign)`,
		New: `t.ESSPowerKw = f64ptr(v)`,
	},
	{
		ID:  "T05",
		Why: "grid sign config ignored",
		Old: `t.GridPowerKw = f64ptr(v * gridSign)`,
		New: `t.GridPowerKw = f64ptr(v)`,
	},
	{
		ID:  "T06",
		Why: "data fault after 300 s",
		Old: `faultAfter: 30 * time.Second,`,
		New: `faultAfter: 300 * time.Second,`,
	},

	// The power mode (powermode.go).
	{
		ID:  "P01",
		Why: "grid through incomer 2 not seen",
		Old: `grid := (diOn(in.bits, diT1) && diOn(in.bits, diRN1)) || (diOn(in.bits, diT2) && diOn(in.bits, diRN2))`,
		New: `grid := (diOn(in.bits, diT1) && diOn(in.bits, diRN1))`,
	},
	{
		ID:  "P02",
		Why: "silent meter with a running battery read as blackout",
		Old: `if !grid && !diOn(in.bits, diGen) && in.essStopped {`,
		New: `if !grid && !diOn(in.bits, diGen) {`,
	},
	{
		ID:  "P03",
		Why: "generator breaker on a dead bus read as generator",
		Old: `gen := diOn(in.bits, diGen) && busLive`,
		New: `gen := diOn(in.bits, diGen)`,
	},
	{
		ID:  "P04",
		Why: "power mode taken without the debounce",
		Old: `if tr.cand != tr.mode && now.Sub(tr.candSince) >= tr.debounce {`,
		New: `if tr.cand != tr.mode {`,
	},
	{
		ID:  "P05",
		Why: "a flickering reading holds the checks off for ever",
		Old: `tr.settling = offGridMode(raw) && raw != tr.mode && now.Sub(tr.pendSince) < tr.debounce+supplySettleExtra`,
		New: `tr.settling = offGridMode(raw) && raw != tr.mode`,
	},
	{
		ID:  "P06",
		Why: "both switch inputs read as PQ",
		Old: `case pq && vsg: return SwitchUnknown`,
		New: "case false:\nreturn SwitchUnknown",
	},
	{
		ID:  "P07",
		Why: "offSince set when the edge came up without the grid",
		Old: `case offGridMode(tr.mode) && !offGridMode(prevMode) && prevMode != SupplyUnknown:`,
		New: `case offGridMode(tr.mode) && !offGridMode(prevMode):`,
	},

	// The availability table (availability.go).
	{
		ID:  "A01",
		Why: "charge-to-level closed with the generator",
		Old: `a.Manual[ManualHold], a.Manual[ManualTarget] = open, open`,
		New: `a.Manual[ManualHold] = open`,
	},
	{
		ID:  "A02",
		Why: "PV start closed with the switch in OFF",
		Old: `closeAll("перемикач в OFF") closeStarts(a.Restriction, true)`,
		New: "closeAll(\"перемикач в OFF\")\ncloseStarts(a.Restriction, false)",
	},
	{
		ID:  "A03",
		Why: "stops closed together with starts",
		Old: `if !c.Start || internalOneShots[id] || (keepPV && c.Target == "pv") {`,
		New: `if internalOneShots[id] || (keepPV && c.Target == "pv") {`,
	},
	{
		ID:  "A04",
		Why: "writing may go on in an external island",
		Old: `return "острів тримає інша система: виведіть перемикач із VSG, тоді «Знеструмлено»"`,
		New: `return ""`,
	},

	// The permission to go below the island floor (deep.go).
	{
		ID:  "D01",
		Why: "a cancelled permission still in force",
		Old: `if c := s.deep.cancelled; c != nil && c.off.Equal(off) {`,
		New: `if c := s.deep.cancelled; false && c != nil && c.off.Equal(off) {`,
	},
	{
		ID:  "D02",
		Why: "the plan's permission never lapses",
		Old: `if at.Before(w.From.Add(-deepEarly)) || !at.Before(w.Until) || !now.Before(w.Until.Add(deepLate)) {`,
		New: `if at.Before(w.From.Add(-deepEarly)) || !at.Before(w.Until) {`,
	},
	{
		ID:  "D03",
		Why: "the plan may ask below the device's deep floor",
		Old: `f := math.Max(w.FloorPct, floor)`,
		New: `f := w.FloorPct`,
	},
	{
		ID:  "D04",
		Why: "the console's permission survives the grid's return",
		Old: `if s.supplyNow.Mode == SupplyGrid {`,
		New: `if false {`,
	},
	{
		ID:  "D05",
		Why: "deep floor in force on the grid",
		Old: `if s.supply == nil || !sup.Fresh || (sup.Mode != SupplyBlackout && sup.Mode != SupplyIsland) {`,
		New: `if s.supply == nil || !sup.Fresh {`,
	},

	// The Encombi read (encombi.go).
	{
		ID:  "E01",
		Why: "a stale Encombi reading stays fresh",
		Old: `if r == nil || now.Sub(r.At) > s.cfg.Encombi.StaleAfter {`,
		New: `if r == nil {`,
	},
	{
		ID:  "E02",
		Why: "charge max not capped by the passport",
		Old: `return math.Min(*t.ESSChargeMaxKw, passport)`,
		New: `return *t.ESSChargeMaxKw`,
	},
	{
		ID:  "E03",
		Why: "generator power decoded unsigned",
		Old: `GenPowerKw: float64(int32(u32(0))) / 1000,`,
		New: `GenPowerKw: float64(u32(0)) / 1000,`,
	},

	// The core loop and its wiring (service.go).
	{
		ID:  "V01",
		Why: "monitor override does not suspend decisions",
		Old: `if s.cfg.Control.Mode != ModeShadow || (ov.activeAt(now) && ov.Mode == "monitor") {`,
		New: `if s.cfg.Control.Mode != ModeShadow {`,
	},
	{
		ID:  "V02",
		Why: "no event dedup",
		Old: `if last, ok := s.eventLastWritten[key]; ok && ev.TS.Sub(last) < eventRepeatWindow(ev.Code) {`,
		New: `if last, ok := s.eventLastWritten[key]; false && ok && ev.TS.Sub(last) < eventRepeatWindow(ev.Code) {`,
	},
	{
		ID:  "V03",
		Why: "fetcher: older manifest accepted (loop has 0 % coverage)",
		Old: `err = m.AcceptAfter(s.appliedSeq.Load(), s.gate.Enabled())`,
		New: `err = nil`,
	},
	{
		ID:  "V04",
		Why: "core loop drops write faults (Run has 0 % coverage)",
		Old: `s.onWriteFault(ctx, f)`,
		New: `_ = f`,
	},
	{
		ID:  "V05",
		Why: "cached manifest loaded unvalidated",
		Old: `if err := m.ValidateForEdge(siteID); err != nil { return nil, err } return &m, nil`,
		New: `return &m, nil`,
	},
	{
		ID:  "V06",
		Why: "fallback_safe override ignored",
		Old: `decision, evs := decideLive(tick, effective, s.cfg, s.pcc, s.cloudSilent(now))`,
		New: "_ = effective\ndecision, evs := decideLive(tick, cur, s.cfg, s.pcc, s.cloudSilent(now))",
	},
	{
		ID:  "V07",
		Why: "monitor with writing on: no 0 hold decision",
		Old: `s.stepWrite(ctx, now, tick, &hold)`,
		New: "_ = hold\ns.stepWrite(ctx, now, tick, nil)",
	},
	{
		ID:  "V08",
		Why: "core loop never ticks (Run has 0 % coverage)",
		Old: `s.onTick(ctx, now.UTC())`,
		New: `_ = now`,
	},
	{
		ID:  "V09",
		Why: "single-logger writer interval (wiring)",
		Old: `every = min(cfg.Control.Write.PVInterval, cfg.Control.Write.ESSInterval)`,
		New: `every = max(cfg.Control.Write.PVInterval, cfg.Control.Write.ESSInterval)`,
	},

	// Config defaults and validation (config.go).
	{
		ID:  "O01",
		Why: "default initial hold 5 min",
		Old: `w.InitialHold = 15 * time.Minute`,
		New: `w.InitialHold = 5 * time.Minute`,
	},
	{
		ID:  "O02",
		Why: "default island start SOC 22 %",
		Old: `og.IslandStartMinSocPct = 25`,
		New: `og.IslandStartMinSocPct = 22`,
	},
	{
		ID:  "O03",
		Why: "default grid hold 300 s",
		Old: `e.GridHold = 30 * time.Second`,
		New: `e.GridHold = 300 * time.Second`,
	},
	{
		ID:  "O04",
		Why: "default generator charge hold 300 s",
		Old: `og.GeneratorChargeHold = 30 * time.Second`,
		New: `og.GeneratorChargeHold = 300 * time.Second`,
	},
	{
		ID:  "O05",
		Why: "default one-click timeout 2 min",
		Old: `og.IslandOneClickTimeout = 12 * time.Minute`,
		New: `og.IslandOneClickTimeout = 2 * time.Minute`,
	},
	{
		ID:  "O06",
		Why: "default island PV full SOC 98 %",
		Old: `og.IslandPVFullSocPct = 88`,
		New: `og.IslandPVFullSocPct = 98`,
	},
	{
		ID:  "O07",
		Why: "default first command 1000 kW",
		Old: `w.FirstCommandMaxKw = 100`,
		New: `w.FirstCommandMaxKw = 1000`,
	},
	{
		ID:  "O08",
		Why: "default switch hold 50 s",
		Old: `og.IslandSwitchHold = 5 * time.Second`,
		New: `og.IslandSwitchHold = 50 * time.Second`,
	},
	{
		ID:  "O09",
		Why: "default Encombi stale after 50 s",
		Old: `e.StaleAfter = 5 * time.Second`,
		New: `e.StaleAfter = 50 * time.Second`,
	},
	{
		ID:  "O10",
		Why: "validate: VSG allowed without island actions",
		Old: `if og.IslandVSGAllowed && !og.IslandActionsEnabled {`,
		New: `if false {`,
	},
	{
		ID:  "O11",
		Why: "validate: write SOC window unchecked",
		Old: `if w.SocMinPct < 0 || w.SocMaxPct > 100 || w.SocMinPct >= w.SocMaxPct {`,
		New: `if false {`,
	},
	{
		ID:  "O12",
		Why: "default island reference period 9 s",
		Old: `og.IslandPowerRefPeriod = 3 * time.Second`,
		New: `og.IslandPowerRefPeriod = 9 * time.Second`,
	},
	{
		ID:  "O13",
		Why: "default island retry 5 s",
		Old: `og.IslandRetryAfter = 5 * time.Minute`,
		New: `og.IslandRetryAfter = 5 * time.Second`,
	},
	{
		ID:  "O14",
		Why: "default PCC target 40 kW",
		Old: `ctl.PCCTargetKw = 10`,
		New: `ctl.PCCTargetKw = 40`,
	},
	{
		ID:  "O15",
		Why: "default write SOC min 12 %",
		Old: `w.SocMinPct = 20`,
		New: `w.SocMinPct = 12`,
	},
	{
		ID:  "O16",
		Why: "default island warn 40 %",
		Old: `og.IslandSocWarnPct = 30`,
		New: `og.IslandSocWarnPct = 40`,
	},
	{
		ID:  "O17",
		Why: "default Encombi debounce 20 s",
		Old: `e.Debounce = 2 * time.Second`,
		New: `e.Debounce = 20 * time.Second`,
	},
	{
		ID:  "O18",
		Why: "default reverse power after 20 s",
		Old: `og.GeneratorReverseAfter = 2 * time.Second`,
		New: `og.GeneratorReverseAfter = 20 * time.Second`,
	},
	{
		ID:  "O19",
		Why: "default generator minimum 120 kW",
		Old: `og.GeneratorMinKw = 220`,
		New: `og.GeneratorMinKw = 120`,
	},
	{
		ID:  "O20",
		Why: "validate: generator without encombi",
		Old: `if og.GeneratorEnabled && !c.Encombi.Enabled {`,
		New: `if false {`,
	},
	{
		ID:  "O21",
		Why: "default Modbus unit id",
		Old: `return 99`,
		New: `return 1`,
	},
	{
		ID:  "O22",
		Why: "default island PV charge share 100 %",
		Old: `og.IslandPVChargeMaxPct = 70`,
		New: `og.IslandPVChargeMaxPct = 100`,
	},
	{
		ID:  "O23",
		Why: "default switch-OFF hold x10",
		Old: `og.SwitchOffHold = og.IslandSwitchHold`,
		New: `og.SwitchOffHold = 10 * og.IslandSwitchHold`,
	},
	{
		ID:  "O24",
		Why: "default PV write interval 20 s",
		Old: `w.PVInterval = 2 * time.Second`,
		New: `w.PVInterval = 20 * time.Second`,
	},
	{
		ID:  "G12",
		Why: "with the generator a charge short of the command stops the battery (control.go)",
		Old: `if c.state == WriteGenRun && hi <= 0 && actual >= lo-tol && actual <= tol {`,
		New: `if false {`,
	},
	{
		ID:  "G13",
		Why: "on the generator without the battery the sun's ceiling does not come down (generator.go)",
		Old: `return append(events, c.genPVCeiling(in, p, normal, true, reverse, "УЗЕ з генератором не працює", cmd)...)`,
		New: `return append(events, c.genPVCeiling(in, p, normal, false, reverse, "УЗЕ з генератором не працює", cmd)...)`,
	},
	// The core loop's state read from another goroutine (stage 1.2).
	{
		ID:  "L01",
		Why: "the console reads the controller's state (localui.go)",
		Old: `"write_enabled": s.gate.Enabled(),`,
		New: `"write_enabled": s.ctl.State() != WriteOff,`,
	},
	{
		ID:  "B01",
		Why: "the heartbeat's health reads the core loop's power mode (health.go)",
		Old: `h.Supply = s.supplyView.Load()`,
		New: `h.Supply = buildSupplyStatus(s.supplyNow, Tick{}, "", s.cfg, 0)`,
	},
	{
		ID:  "R01",
		Why: "the writer takes its command at the real time, not the service's (writer.go)",
		Old: `cmd := s.currentWriteCommand(s.now().UTC())`,
		New: `cmd := s.currentWriteCommand(time.Now().UTC())`,
	},
	{
		ID:  "R02",
		Why: "the console's override runs out by the real clock (localui.go)",
		Old: `Until: now.Add(time.Duration(ttl) * time.Minute)`,
		New: `Until: time.Now().UTC().Add(time.Duration(ttl) * time.Minute)`,
	},
	{
		ID:  "U01",
		Why: "«Пуск СЕС» open while the PV runs (cutover §4, commands.go)",
		Old: "case pvRunningOn(*t):\n\t\t\treturn Avail{Reason: \"уже в роботі\"}",
		New: "case false:\n\t\t\treturn Avail{Reason: \"уже в роботі\"}",
	},
	{
		ID:  "U02",
		Why: "a stop waits behind a pending start (cutover §4, commands.go)",
		Old: `force = force || (!cmd.Start && cmd.Opposite != "")`,
		New: `force = force || false`,
	},
	{
		ID:  "U03",
		Why: "a start over a running battery after enabling does not hand the control over (commands.go)",
		Old: "s.ctl.ESSStarted(now)\n\t\t\ts.sess.essStopConfirmed = false\n\t\t\ts.writeEventDeduped",
		New: "s.sess.essStopConfirmed = false\n\t\t\ts.writeEventDeduped",
	},
	{
		ID:  "U04",
		Why: "a start while a command of the same device waits is open (commands.go)",
		Old: `return Avail{Reason: "виконується попередня команда"}`,
		New: `return open`,
	},
	{
		ID:  "P08",
		Why: "the manifest's PCC regulator is not taken over the config (shadow.go)",
		Old: `pcc.cfg = pccConfig(cfg.Control, m)`,
		New: `pcc.cfg = cfg.Control`,
	},
	{
		ID:  "P09",
		Why: "a PCC zone under 3 kW in the manifest is accepted (manifest.go)",
		Old: `p.DeadbandKw < 3 ||`,
		New: `p.DeadbandKw < 0 ||`,
	},
	{
		ID:  "Y01",
		Why: "a stale tick reads as good data in the health (health.go)",
		Old: `case QualityStale:
		return HealthCheck{ID: "data_quality", OK: false, Severity: CheckWarning,`,
		New: `case QualityStale:
		return HealthCheck{ID: "data_quality", OK: true, Severity: CheckWarning,`,
	},
	{
		ID:  "Y02",
		Why: "the SOC band check lets a SOC over the window pass (health.go)",
		Old: `if soc < params.socMinPct || soc > params.socMaxPct {`,
		New: `if soc < params.socMinPct {`,
	},
	{
		ID:  "Y03",
		Why: "a shut-down PCS is no alarm in the health (health.go)",
		Old: `case pcsShutOK && pcsShut != 0:
		return HealthCheck{ID: "pcs", OK: false,`,
		New: `case pcsShutOK && pcsShut != 0:
		return HealthCheck{ID: "pcs", OK: true,`,
	},
	{
		ID:  "Y04",
		Why: "import over the limit is no alarm in the health (health.go)",
		Old: `if imp > limitKw {`,
		New: `if imp > 2*limitKw {`,
	},
	{
		ID:  "Y05",
		Why: "an inverter fault does not redden the fleet (health.go)",
		Old: `case counts[InvFault] > 0 || counts[InvUnreachable] > 0:`,
		New: `case counts[InvUnreachable] > 0:`,
	},
	{
		ID:  "Y06",
		Why: "a logger that went silent reads OK in the health (health.go)",
		Old: `out = append(out, HealthCheck{ID: id, OK: false, Severity: CheckAlarm, Label: label, Expected: "poll OK", Actual: "останній poll застарів", Detail: dev.Host})`,
		New: `out = append(out, HealthCheck{ID: id, OK: true, Severity: CheckAlarm, Label: label, Expected: "poll OK", Actual: "останній poll застарів", Detail: dev.Host})`,
	},
	{
		ID:  "Z01",
		Why: "the poller keeps a session after a failed poll (poller.go)",
		Old: `_ = p.sess.Close()
		p.sess = nil
		return true`,
		New: `return true`,
	},
	{
		ID:  "Z02",
		Why: "a dial failure is not counted (poller.go)",
		Old: `p.failures++
			p.failEventSent = maybeEmitPollFail(ctx, p.events, dev, p.failures, p.failEventSent, err)
			p.log.Error("edge_modbus_dial"`,
		New: `p.failEventSent = maybeEmitPollFail(ctx, p.events, dev, p.failures, p.failEventSent, err)
			p.log.Error("edge_modbus_dial"`,
	},
	{
		ID:  "Z03",
		Why: "the outage count is not reset by a good poll (poller.go)",
		Old: `p.failures = 0
	p.failEventSent = false`,
		New: `p.failEventSent = false`,
	},
	{
		ID:  "Z04",
		Why: "the soft reads' held values do not reach the reading (poller.go)",
		Old: `for k, v := range p.held {
		values[k] = v
	}`,
		New: `for range p.held {
	}`,
	},
	{
		ID:  "G14",
		Why: "under the minimum a charge that does not rise does not lower the sun (§8.2, generator.go)",
		Old: `return now.Sub(c.gen.chargeSince) >= c.og.GeneratorPVCutDelay`,
		New: `return false`,
	},
	{
		ID:  "G15",
		Why: "GEN_BELOW_MIN every second while it lasts (§6 rule 10, generator.go)",
		Old: `(c.gen.belowEventAt.IsZero() || now.Sub(c.gen.belowEventAt) >= genBelowMinEvery)`,
		New: `true`,
	},
	{
		ID:  "G16",
		Why: "after «Пуск СЕС» the ramp does not wait for the logger to take 0 (§6 rule 9, generator.go)",
		Old: `if !c.gen.pvZeroSince.IsZero() {`,
		New: `if false {`,
	},
	{
		ID:  "G17",
		Why: "the reserve for a sudden loss of load is ignored (§6 rule 11, generator.go)",
		Old: `floor, reserve := og.GeneratorMinKw, og.GeneratorLoadDropReserveKw > og.GeneratorMinKw`,
		New: `floor, reserve := og.GeneratorMinKw, false`,
	},
	{
		ID:  "G18",
		Why: "«УЗЕ запускається» is never the reason (§6 rule 10, generator.go)",
		Old: `case noCharge && c.essStarted && now.Sub(c.essStartedAt) < genStartingFor:`,
		New: `case false:`,
	},
	{
		ID:  "G19",
		Why: "the service does not tell the controller what 40378 the PV logger took (§6 rule 9, write_service.go)",
		Old: `in.PVWrittenKw, in.PVWrittenAt = &kw, fb.At`,
		New: `_ = kw`,
	},
	{
		ID:  "J01",
		Why: "the plan's discharge for the load is not cut to the deficit (§2.9, shadow.go)",
		Old: `run := math.Min(load, deficit)`,
		New: `run := load`,
	},
	{
		ID:  "J02",
		Why: "the plan's discharge for sale is dropped (§2.9, shadow.go)",
		Old: `s.kw = run + sold`,
		New: `s.kw = run`,
	},
	{
		ID:  "J03",
		Why: "an older plan's one number is taken as a sale (§2.9, shadow.go)",
		Old: `load, sold := iv.EssKw, 0.0`,
		New: `load, sold := 0.0, iv.EssKw`,
	},
	{
		ID:  "J04",
		Why: "the PCC regulator never runs the plan's discharge for the load (§2.9, shadow.go)",
		Old: `if sold == 0 && load > 0 && params.pcc != nil {`,
		New: `if false {`,
	},
	{
		ID:  "G20",
		Why: "a charge at 40490 under the minimum does not lower the sun at once (§8.2, generator.go)",
		Old: `if t.ESSChargeMaxKw != nil && charge >= *t.ESSChargeMaxKw-genChargeAtLimitKw {`,
		New: `if false {`,
	},
	{
		ID:  "G21",
		Why: "offgrid.generator_pv_cut_delay defaults to 10 s, not 3 s (§8.2, config.go)",
		Old: `og.GeneratorPVCutDelay = 3 * time.Second`,
		New: `og.GeneratorPVCutDelay = 10 * time.Second`,
	},
	{
		ID:  "M01",
		Why: "the switch's transitions never run (§4.3 rule 8, write_service.go)",
		Old: `s.switchAuto(ctx, now, tick)`,
		New: `{}`,
	},
	{
		ID:  "M02",
		Why: "the switch's transitions run with offgrid.switch_transitions_enabled off (§4.3 rule 8, switchauto.go)",
		Old: `if !og.SwitchTransitionsEnabled || s.supply == nil {`,
		New: `if false && og.SwitchTransitionsEnabled || s.supply == nil {`,
	},
	{
		ID:  "M03",
		Why: "the battery starts on the grid without the grid stable 60 s (§4.3 rule 8, switchauto.go)",
		Old: `	if held < og.AutoStartGridStable {
		s.sess.autoNote = fmt.Sprintf("автопуск УЗЕ: напруга`,
		New: `	if held < 0 {
		s.sess.autoNote = fmt.Sprintf("автопуск УЗЕ: напруга`,
	},
	{
		ID:  "M03b",
		Why: "the grid's minute counts from the mode, not from the voltage on the incomer (§4.3 rule 8, answer 03.12.2026, switchauto.go)",
		Old: `		held = now.Sub(sup.IncomerSince)`,
		New: `		held = now.Sub(sup.ModeSince)`,
	},
	{
		ID:  "M04",
		Why: "a failed start on the grid is sent again and again (§4.3 rule 8, switchauto.go)",
		Old: `s.sess.autoDone[autoGrid] = true`,
		New: `s.sess.autoDone[autoGrid] = false`,
	},
	{
		ID:  "M05",
		Why: "a stop from the console does not hold the switch's start (§4.3 rule 8, switchauto.go)",
		Old: `s.sess.autoHeld = "«" + label + "» (" + req.by + ")"`,
		New: `s.sess.autoHeld, _ = "", label`,
	},
	{
		ID:  "M06",
		Why: "a start from the console does not lift the hold (§4.3 rule 8, switchauto.go)",
		Old: `	case CmdESSStart, CmdArrayStartESS, CmdGenESSStart, ActIslandStart:
		s.sess.autoHeld = ""`,
		New: `	case CmdESSStart, CmdArrayStartESS, CmdGenESSStart, ActIslandStart:`,
	},
	{
		ID:  "M07",
		Why: "the switch passing OFF does not lift a latched stop (§4.3 rule 8, switchauto.go)",
		Old: `s.liftStop(ctx, now, "перемикач пройшов через OFF")`,
		New: `_ = 0`,
	},
	{
		ID:  "M09",
		Why: "a failed island is started again with the switch still in VSG (§4.3 rule 8, switchauto.go)",
		Old: `if sup.Switch == SwitchPQ || sup.Switch == SwitchOff {
		delete(s.sess.autoDone, autoIsland)`,
		New: `if true {
		delete(s.sess.autoDone, autoIsland)`,
	},
	{
		ID:  "M10",
		Why: "the island starts without the bus dead 5 s (§4.3 rule 8, switchauto.go)",
		Old: `if dead := now.Sub(sup.ModeSince); dead < og.IslandSwitchHold {`,
		New: `if dead := now.Sub(sup.ModeSince); dead < 0 {`,
	},
	{
		ID:  "M11",
		Why: "OFF on the generator does not stop the battery (§4.3 rule 8, switchauto.go)",
		Old: `s.sendOneShot(ctx, now, oneShots[CmdESSStop], autoBy+" в OFF", true)`,
		New: `_ = autoBy`,
	},
	{
		ID:  "M12",
		Why: "OFF on the generator stops the battery at once (§4.3 rule 8, switchauto.go)",
		Old: `if st != WriteGenRun || !sup.SwitchHeld(now, SwitchOff, og.SwitchOffHold) {`,
		New: `if st != WriteGenRun || sup.Switch != SwitchOff {`,
	},
	{
		ID:  "M13",
		Why: "VSG on the grid does not stop a running battery (§4.3 rule 8, commands.go)",
		Old: `(s.cfg.Offgrid.SwitchTransitionsEnabled && sup.SwitchHeld(now, SwitchVSG, s.cfg.Offgrid.SwitchOffHold))`,
		New: `false`,
	},
	{
		ID:  "M14",
		Why: "VSG on the grid stops the battery with the parameter off (§4.3 rule 8, commands.go)",
		Old: `(s.cfg.Offgrid.SwitchTransitionsEnabled && sup.SwitchHeld(now, SwitchVSG, s.cfg.Offgrid.SwitchOffHold))`,
		New: `sup.SwitchHeld(now, SwitchVSG, s.cfg.Offgrid.SwitchOffHold)`,
	},
	{
		ID:  "M15",
		Why: "the switch starts on stale Encombi data (§4.3 rule 8, switchauto.go)",
		Old: `	if !sup.Fresh {
		s.sess.autoNote = "автопуск не виконано: дані Encombi старші за 5 с"`,
		New: `	if false {
		s.sess.autoNote = "автопуск не виконано: дані Encombi старші за 5 с"`,
	},
	{
		ID:  "M16",
		Why: "the generator's start does not wait 60 s (§4.3 rule 8, switchauto.go)",
		Old: `if held := now.Sub(sup.ModeSince); held < og.AutoStartGridStable {
		s.sess.autoNote = fmt.Sprintf("автопуск з генератором`,
		New: `if held := now.Sub(sup.ModeSince); held < 0 {
		s.sess.autoNote = fmt.Sprintf("автопуск з генератором`,
	},
	{
		ID:  "M18",
		Why: "«Пуск УЗЕ» in a latched stop sends the start but leaves the stop (§4.3 rule 8, commands.go)",
		Old: `	if lift {
		s.liftStop(ctx, now, "«"+cmd.Label+"» ("+req.by+")")`,
		New: `	if false && lift {
		s.liftStop(ctx, now, "«"+cmd.Label+"» ("+req.by+")")`,
	},
	{
		ID:  "M19",
		Why: "«Пуск УЗЕ» lifts a latched stop with the switch's transitions off (§4.3 rule 8, commands.go)",
		Old: `return s.cfg.Offgrid.SwitchTransitionsEnabled && s.ctl.State() == WriteStopped &&`,
		New: `return s.ctl.State() == WriteStopped &&`,
	},
	{
		ID:  "M20",
		Why: "a second latched stop after a lifted one sends no 40198 (§4.3 rule 8, switchauto.go)",
		Old: `	if !s.ctl.StopAuto() {
		s.sess.autoStopSent = false`,
		New: `	if false {
		s.sess.autoStopSent = false`,
	},
	{
		ID:  "M17",
		Why: "offgrid.auto_start_grid_stable defaults to 10 s, not 60 s (§4.3 rule 8, config.go)",
		Old: `og.AutoStartGridStable = time.Minute`,
		New: `og.AutoStartGridStable = 10 * time.Second`,
	},
	{
		ID:  "X01",
		Why: "the reserve without a plan acts with control.plan_fallback_enabled off (§2.10 rule 5, shadow.go)",
		Old: `p.fallbackOn = cfg.Control.PlanFallbackEnabled && m.Offgrid != nil && m.Offgrid.Auto`,
		New: `p.fallbackOn = m.Offgrid != nil && m.Offgrid.Auto`,
	},
	{
		ID:  "X02",
		Why: "the reserve without a plan acts on a site not in «Auto з відключеннями» (§2.10 rule 5, shadow.go)",
		Old: `p.fallbackOn = cfg.Control.PlanFallbackEnabled && m.Offgrid != nil && m.Offgrid.Auto`,
		New: `p.fallbackOn = cfg.Control.PlanFallbackEnabled`,
	},
	{
		ID:  "X03",
		Why: "a manifest out of force keeps no reserve (§2.10 rule 5, shadow.go)",
		Old: `		if p.fallbackOn {
			p.fallback = "manifest не чинний"`,
		New: `		if false {
			p.fallback = "manifest не чинний"`,
	},
	{
		ID:  "X04",
		Why: "the cloud's silence keeps no reserve (§2.10 rule 5, shadow.go)",
		Old: `	case silent >= cfg.Control.PlanFallbackAfter:`,
		New: `	case false:`,
	},
	{
		ID:  "X05",
		Why: "the cloud's silence keeps the reserve before plan_fallback_after (§2.10 rule 5, shadow.go)",
		Old: `	case silent >= cfg.Control.PlanFallbackAfter:`,
		New: `	case silent > 0:`,
	},
	{
		ID:  "X06",
		Why: "no plan for the hour keeps no reserve (§2.10 rule 5, shadow.go)",
		Old: `	case params.preset == PresetEconomicArbitrage && params.plan.IntervalAt(t.TS) == nil:`,
		New: `	case false:`,
	},
	{
		ID:  "X07",
		Why: "the reserve's import limit applies to the operator's block (§2.10 rule 5, shadow.go)",
		Old: `	case !params.fallbackOn || params.manual != nil:`,
		New: `	case !params.fallbackOn:`,
	},
	{
		ID:  "X08",
		Why: "above the reserve the battery discharges (§2.10 rule 5, shadow.go)",
		Old: `	if soc >= target {`,
		New: `	if soc == target {`,
	},
	{
		ID:  "X09",
		Why: "the charge to the reserve does not slow at its edge (§2.10 rule 5, shadow.go)",
		Old: `	kw *= math.Min(1, (target-soc)/fallbackTaperPct)`,
		New: `	_ = fallbackTaperPct`,
	},
	{
		ID:  "X10",
		Why: "the reserve's charge from the grid ignores the import limit (§2.10 rule 5, shadow.go)",
		Old: `	if limit := params.importLimitKw; params.fallback != "" && limit > 0 {`,
		New: `	if limit := params.importLimitKw; false && limit > 0 {`,
	},
	{
		ID:  "X11",
		Why: "the cloud's answer to the manifest poll is not counted (§2.10 rule 5, service.go)",
		Old: `		s.lastCloudOK.Store(s.now().UnixNano())`,
		New: `		_ = 0`,
	},
	{
		ID:  "X12",
		Why: "the silence counts from the first tick though the cloud answered (§2.10 rule 5, service.go)",
		Old: `	if v := s.lastCloudOK.Load(); v > 0 && time.Unix(0, v).After(seen) {`,
		New: `	if v := s.lastCloudOK.Load(); false && v > 0 {`,
	},
	{
		ID:  "X13",
		Why: "the reserve's end is never journaled (§2.10 rule 5, service.go)",
		Old: `	s.fallbackReserve = on`,
		New: `	_ = on`,
	},
	{
		ID:  "X14",
		Why: "control.plan_fallback_after defaults to 5 min, not 15 (§2.10 rule 5, config.go)",
		Old: `ctl.PlanFallbackAfter = 15 * time.Minute`,
		New: `ctl.PlanFallbackAfter = 5 * time.Minute`,
	},
	{
		ID:  "X15",
		Why: "control.plan_fallback_target_pct defaults to 80 %, not 90 (§2.10 rule 5, config.go)",
		Old: `ctl.PlanFallbackTargetPct = 90`,
		New: `ctl.PlanFallbackTargetPct = 80`,
	},
	{
		ID:  "M30",
		Why: "the voltage's coming or going on an incomer sends no heartbeat at once (block_ui §7.5, encombi.go)",
		Old: `		sig := uint32(in.bits)`,
		New: `		sig := uint32(in.bits) &^ (1<<diRN1 | 1<<diRN2)`,
	},
	{
		ID:  "M31",
		Why: "the status does not say since when the voltage holds on an incomer (block_ui §7.5, powermode.go)",
		Old: `		out.IncomerSince = &at`,
		New: `		_ = at`,
	},
	{
		ID:  "M32",
		Why: "the status does not name the mode before — a dead bus after an island reads as any (block_ui §13 п.17, powermode.go)",
		Old: "\t\tif tr.mode != SupplyUnknown {\n\t\t\ttr.prevMode = tr.mode\n\t\t}\n",
		New: "",
	},
	{
		ID:  "M33",
		Why: "«Невідомо» between an island and a dead bus hides the island (block_ui §14.10 п.53, powermode.go)",
		Old: `		if tr.mode != SupplyUnknown {`,
		New: `		if true {`,
	},
	{
		ID:  "M34",
		Why: "a restart hides the island before the dead bus (block_ui §14.10 п.53, powermode.go)",
		Old: `			s.supply.seedPrev(e.Context.To)`,
		New: `			_ = e`,
	},
	{
		ID:  "M35",
		Why: "stale Encombi data start the incomer's seconds again (block_ui §7.5, §14.10 п.57, encombi.go)",
		Old: "\tif in.fresh {\n\t\ts.supply.trackIncomer(now, diOn(in.bits, diRN1) || diOn(in.bits, diRN2))\n\t}",
		New: "\ts.supply.trackIncomer(now, in.fresh && (diOn(in.bits, diRN1) || diOn(in.bits, diRN2)))",
	},
	{
		ID:  "M36",
		Why: "the status does not say when the grid went — the cloud takes the mode's start (block_ui §14.10 п.58, powermode.go)",
		Old: `		out.OffSince = &at`,
		New: `		_ = at`,
	},
	{
		ID:  "M37",
		Why: "a breaker or relay changed and the status waits for the 30 s heartbeat (block_ui §13.1 п.9, encombi.go)",
		Old: "\t\tif s.supplySigSet && sig != s.supplySig {\n\t\t\ts.supplyKick = true\n\t\t}",
		New: "\t\t_ = s.supplySigSet",
	},
	{
		ID:  "M38",
		Why: "with the voltage on an incomer its seconds reach the desk only every 30 s (block_ui §13.1 п.9, encombi.go)",
		Old: `	if !s.supply.incomerSince.IsZero() && now.Sub(s.supplyKickAt) >= incomerBeat {`,
		New: `	if false && now.Sub(s.supplyKickAt) >= incomerBeat {`,
	},
	{
		ID:  "M39",
		Why: "autonomy_min without the battery's losses (block_ui §13.1 п.39, encombi.go)",
		Old: `		c *= m.Limits.EssDischargeEta`,
		New: `		_ = c`,
	},
	{
		ID:  "M40",
		Why: "autonomy_min to the nearest minute, the desk's 5 min a minute late (block_ui §14.10 п.109, powermode.go)",
		Old: `	return f64ptr(math.Floor((*socPct - floorPct) / 100 * capacityKwh / netKw * 60))`,
		New: `	return f64ptr(math.Round((*socPct - floorPct) / 100 * capacityKwh / netKw * 60))`,
	},
	{
		ID:  "M41",
		Why: "after a restart writing comes back on a running battery for ever, Encombi's too (cutover §6, owner 09.12.2026, writegate.go)",
		Old: `!st.At.After(now) && now.Sub(st.At) <= restartResume`,
		New: `!st.At.After(now)`,
	},
	{
		ID:  "M43",
		Why: "writing over the running battery holds it at 0 waiting for a start it never gives (offgrid §4.3 п.1, write_service.go)",
		Old: `			s.ctl.TakeOver(now, *tick.ESSPowerKw)`,
		New: `			_ = now`,
	},
	// The day 09–10.12.2026 under the IoT2050 (offgrid §8.3).
	{
		ID:  "D06",
		Why: "a failed island reference waits the whole period before the next try (offgrid §8.3 п.1, writer.go)",
		Old: `w.lastRef = w.lastWrite.Add(refRetry + refSlack - s.cfg.Offgrid.IslandPowerRefPeriod)`,
		New: `_ = refRetry`,
	},
	{
		ID:  "D07",
		Why: "the first failed island reference is already the alarm (offgrid §8.3 п.1, writer.go)",
		Old: `case n < refAlarmAfter:`,
		New: `case n < 1:`,
	},
	{
		ID:  "D08",
		Why: "every inverter off for the dead bus is an alarm again (offgrid §8.3 п.2, inverters.go)",
		Old: `case bad(r.Class) && (!seen || !bad(prev)) && down && r.busLoss():`,
		New: `case false && down:`,
	},
	{
		ID:  "D09",
		Why: "an inverter's real fault on a dead bus is swallowed into the info line (offgrid §8.3 п.2, inverters.go)",
		Old: `return inverterdecode.DecodeFaultU32(uint32(major)).AlarmID == gridLossAlarm`,
		New: `return true`,
	},
	{
		ID:  "D10",
		Why: "inverters off are taken for the bus for ever after a mode change (offgrid §8.3 п.2, inverters.go)",
		Old: `now.Sub(st.ModeSince) < busOffSettle`,
		New: `true`,
	},
	{
		ID:  "D11",
		Why: "in the island the plan row without the grid still says «на мережі не виконується» (offgrid §8.3 п.4, service.go)",
		Old: `	offgridHoldWords(&decision)`,
		New: `	_ = decision`,
	},
	{
		ID:  "M44",
		Why: "the battery taken over gets 0 for its first setpoint, not its own power (offgrid §4.3 п.1, control.go)",
		Old: `planned.Decision.PBessVirtualKw = *kw`,
		New: `planned.Decision.PBessVirtualKw = 0`,
	},
	{
		ID:  "M45",
		Why: "the first-command cap cuts the battery taken over down to 100 kW (offgrid §4.3 п.1, control.go)",
		Old: `return math.Max(c.cfg.FirstCommandMaxKw, c.firstMaxKw)`,
		New: `return c.cfg.FirstCommandMaxKw`,
	},
	{
		ID:  "M46",
		Why: "a battery in VSG is taken over as if in PQ (offgrid §4.3 п.1, commands.go)",
		Old: `return t.PCSShutdown != nil && !*t.PCSShutdown && pcsModePQ(t)`,
		New: `return t.PCSShutdown != nil && !*t.PCSShutdown`,
	},
	{
		ID:  "M42",
		Why: "a person's «вимкнути запис» lets it back on a running battery (cutover §6, writegate.go)",
		Old: `!st.Enabled && st.By == "edge" && st.Reason == restartReason &&`,
		New: `!st.Enabled &&`,
	},
	// The planned update (offgrid island generator, «Оновлення і плановий
	// перезапуск служби», owner 09.12.2026, update.go).
	{
		ID:  "U11",
		Why: "an update marker of any age turns writing back on",
		Old: `case now.Sub(mk.At) > updateResumeWindow:`,
		New: `case false:`,
	},
	{
		ID:  "U12",
		Why: "writing comes back after an update off the grid or off PQ",
		Old: `if s.supplyNow.Mode != SupplyGrid || s.supplyNow.Switch != SwitchPQ {
		s.resumeWhy =`,
		New: `if false {
		s.resumeWhy =`,
	},
	{
		ID:  "U13",
		Why: "writing comes back after an update with the write preconditions failing",
		Old: `	if len(failed) > 0 {
		s.resumeWhy = strings.Join(failed, "; ")`,
		New: `	if false {
		s.resumeWhy = strings.Join(failed, "; ")`,
	},
	{
		ID:  "U14",
		Why: "an update prepared with the switch out of PQ",
		Old: `if s.supplyNow.Switch != SwitchPQ {
		return refuse(`,
		New: `if false {
		return refuse(`,
	},
	{
		ID:  "U15",
		Why: "the update endpoint open from the network",
		Old: `if !loopback(r) {`,
		New: `if false {`,
	},
	{
		ID:  "U17",
		Why: "writing comes back on the mode seeded at start, before Encombi's readings settle",
		Old: `if !s.supplyNow.Fresh || s.supplyNow.Settling || now.Sub(s.resumeSince) < resumeSettle {`,
		New: `if false {`,
	},
	// «Утримання після пуску УЗЕ» from the console (offgrid island
	// generator, owner 09.12.2026, console_settings.go, control.go).
	{
		ID:  "Q03",
		Why: "the hold after a start set under 1 min from the console",
		Old: `if err != nil || n < minInitialHoldMin || n > maxInitialHoldMin {`,
		New: `if err != nil || n > maxInitialHoldMin {`,
	},
	{
		ID:  "Q04",
		Why: "the hold after a start changed from the console without the PIN",
		Old: `	if pin := req.pinOK; !pin {
		return writeReply{Error: "потрібен PIN"}
	}
	n, err := strconv.Atoi(`,
		New: `	n, err := strconv.Atoi(`,
	},
	{
		ID:  "Q05",
		Why: "a hold under way cut short by a new setting",
		Old: `	c.state, c.since, c.reason = WriteHold, now, "пуск УЗЕ підтверджено — утримання на 0"
	c.holdFor = c.cfg.InitialHold`,
		New: `	c.state, c.since, c.reason = WriteHold, now, "пуск УЗЕ підтверджено — утримання на 0"
	c.holdFor = 0`,
	},
	{
		ID:  "Q06",
		Why: "the console's hold forgotten at a restart",
		Old: `	} else if cs.InitialHoldMin > 0 {
		d := time.Duration(cs.InitialHoldMin) * time.Minute
		s.ctl.SetInitialHold(d)`,
		New: `	} else if false {
		d := time.Duration(cs.InitialHoldMin) * time.Minute
		s.ctl.SetInitialHold(d)`,
	},
	{
		ID:  "U16",
		Why: "past the marker's term it keeps waiting to turn writing on",
		Old: `	if now.Sub(m.At) > updateResumeWindow {
		s.resume = nil`,
		New: `	if false {
		s.resume = nil`,
	},
}
