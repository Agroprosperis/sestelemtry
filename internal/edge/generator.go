package edge

import (
	"fmt"
	"math"
	"time"
)

// Work with the generator (ems_offgrid_island_generator.md §6): the
// battery in PQ, the generator holds the bus. The battery charges so the
// generator rises to its target; it discharges only on what goes over
// the generator's rating. The edge never starts or stops the generator.

// Generator events.
const (
	EvGenBelowMin     = "GEN_BELOW_MIN"
	EvGenInBand       = "GEN_IN_BAND"
	EvGenReversePower = "GEN_REVERSE_POWER"
	EvGenDataStale    = "GEN_DATA_STALE"
)

// genState is the generator control's memory; reset on each start.
type genState struct {
	last         float64
	reverseSince time.Time
	// pvCeil is the PV ceiling last set (§6 п. 7): down at once, up a
	// step a second; a start begins at the 0 of rule 5.
	pvCeil float64
	// pvZeroSince: «Пуск СЕС» went out then; the ceiling stays 0 until
	// the PV logger has taken a 0 since (rule 9). Zero: no such wait.
	pvZeroSince time.Time
	// chargeRef/chargeSince: under the minimum, the battery's charge
	// last seen to rise and since when it has not (§8.2: past
	// offgrid.generator_pv_cut_delay the sun gives way, whatever the cause).
	chargeRef   float64
	chargeSince time.Time
	// belowEventAt: the last GEN_BELOW_MIN of the case going on; zero
	// while the generator is in its band (rule 10).
	belowEventAt time.Time
}

const (
	// genChargeRiseKw: under the minimum a charge that has not risen by
	// this for offgrid.generator_pv_cut_delay lowers the sun;
	// genChargeAtLimitKw: a charge this close to 40490 is at the limit at
	// once.
	genChargeRiseKw    = 2.0
	genChargeAtLimitKw = 2.0
	// genBelowMinEvery: GEN_BELOW_MIN repeats no more often while it lasts.
	genBelowMinEvery = 5 * time.Minute
	// genStartingFor: after the start is confirmed 40490 reads 0 a while;
	// the battery is starting, not full.
	genStartingFor = 30 * time.Second
)

// genCommand is one second of §6: the battery command and the PV ceiling.
func (c *Controller) genCommand(in ControlInputs, cmd *WriteCommand) []Event {
	t, st, now := in.Tick, in.Supply, in.Now
	note := func(s string) { cmd.Clamps = append(cmd.Clamps, s) }
	var events []Event
	cmd.PVLimitKw, cmd.PVKnown = c.pvCeiling(in, &cmd.Clamps)
	normal := cmd.PVLimitKw

	if st.Mode == SupplyTransition {
		note("перехід живлення: мережа і генератор разом — УЗЕ 0")
		c.gen.last, cmd.ESSKw = 0, 0
		cmd.PVLimitKw = math.Min(normal, c.gen.pvCeil)
		return nil
	}
	if !st.Fresh || st.GenPowerKw == nil {
		return c.genStale(in, cmd)
	}

	p := *st.GenPowerKw
	socMax, hold := c.genManual(in.Decision)
	want := c.genWant(t, p, hold, note)
	want, full := c.genSOC(t, want, socMax, note)

	reverse, ev := c.genReverse(now, p, "розряд 0, стеля СЕС донизу")
	if reverse {
		want = math.Min(want, 0)
		note("зворотна потужність генератора — розряд 0, стеля СЕС донизу")
		events = append(events, ev)
	}
	want = c.genLimits(t, want, note)

	// A battery that cannot take the surplus — full, paused, 40490 at 0,
	// or charging too little for too long — cannot lift the generator:
	// the sun gives way (§6 п. 5, 7).
	noCharge := t.ESSChargeMaxKw != nil && *t.ESSChargeMaxKw <= 0
	why := c.genWhy(now, full, hold, noCharge, socMax)
	events = append(events, c.genPVCeiling(in, p, normal, full || hold || reverse || noCharge, reverse, why, cmd)...)
	c.gen.last, cmd.ESSKw = want, want
	return events
}

// genWhy is why the battery takes no surplus, in the words of rule 10:
// «батарея повна» only at the charge's top.
func (c *Controller) genWhy(now time.Time, full, hold, noCharge bool, socMax float64) string {
	switch {
	case hold:
		return "ручна команда: пауза"
	case full && socMax < c.cfg.SocMaxPct:
		return fmt.Sprintf("досягнуто заряд %.0f %% із команди", socMax)
	case full:
		return "батарея повна"
	case noCharge && c.essStarted && now.Sub(c.essStartedAt) < genStartingFor:
		return "УЗЕ запускається"
	case noCharge:
		return "доступний заряд 0 (40490)"
	default:
		return "УЗЕ не забирає надлишок"
	}
}

// genStale: without the generator meter reverse power is not seen; the
// discharge and the sun stop at once, the charge holds for
// generator_charge_hold (§6 п. 5).
func (c *Controller) genStale(in ControlInputs, cmd *WriteCommand) []Event {
	og, st := c.og, in.Supply
	ess := math.Min(c.gen.last, 0)
	msg := "дані Encombi застаріли — розряд 0, заряд тримається, стеля СЕС 0"
	if st.DataAge >= og.GeneratorChargeHold {
		ess, msg = 0, fmt.Sprintf("дані Encombi старші за %.0f с — заряд теж 0, стеля СЕС 0", og.GeneratorChargeHold.Seconds())
	}
	cmd.Clamps = append(cmd.Clamps, msg)
	c.gen.reverseSince = time.Time{}
	c.gen.last, cmd.ESSKw = ess, ess
	c.gen.pvCeil = 0
	cmd.PVLimitKw, cmd.PVKnown = 0, true
	return []Event{{TS: in.Now, Severity: SevAlarm, Code: EvGenDataStale, Message: "робота з генератором: " + msg}}
}

// genManual is what the manual command allows with the generator: the
// charge's top (a «target» block stops at its level) and the pause.
func (c *Controller) genManual(d Decision) (socMax float64, hold bool) {
	socMax = c.cfg.SocMaxPct
	switch d.ManualType {
	case ManualHold:
		hold = true
	case ManualTarget:
		// «Заряд до рівня»: the charge stops at the block's level.
		if v := d.ManualTargetPct; v > 0 && v < socMax {
			socMax = v
		}
	}
	return socMax, hold
}

// genWant is the battery's aim (§6 table): the discharge on what goes
// over the rating, otherwise the charge that lifts the generator to its
// target, held inside the deadband.
func (c *Controller) genWant(t Tick, p float64, hold bool, note func(string)) float64 {
	og := c.og
	ess := 0.0
	if t.ESSPowerKw != nil {
		ess = *t.ESSPowerKw
	}
	switch {
	case hold:
		note("ручна команда: пауза — УЗЕ 0")
		return 0
	case p > og.GeneratorRatedKw:
		note(fmt.Sprintf("генератор %.0f кВт понад номінал %.0f — розряд на перевищення", p, og.GeneratorRatedKw))
		return ess + (p - og.GeneratorRatedKw)
	case math.Abs(p-og.GeneratorTargetKw) < og.GeneratorDeadbandKw:
		return math.Min(c.gen.last, 0)
	default:
		return math.Min(0, ess+(p-og.GeneratorTargetKw))
	}
}

// genSOC is the SOC window on the aim; full: the charge's top reached.
func (c *Controller) genSOC(t Tick, want, socMax float64, note func(string)) (float64, bool) {
	full := false
	switch soc := t.SocPercent; {
	case soc == nil:
		want = 0
		note("SOC невідомий — 0")
	case want < 0 && *soc >= socMax:
		want, full = 0, true
		note(fmt.Sprintf("заряд %.1f%% ≥ %.0f%% — заряд 0", *soc, socMax))
	case want > 0 && *soc <= c.cfg.SocMinPct:
		want = 0
		note(fmt.Sprintf("SOC %.1f%% ≤ %.0f%% — розряд заборонено", *soc, c.cfg.SocMinPct))
	}
	if t.SocPercent != nil && *t.SocPercent >= socMax {
		full = true
	}
	return want, full
}

// genLimits: a charge or discharge grows by a step per second, anything
// toward 0 is taken at once; then 40490/40492 and the first command's cap.
func (c *Controller) genLimits(t Tick, want float64, note func(string)) float64 {
	last := c.gen.last
	if math.Abs(want) > math.Abs(last) && math.Signbit(want) == math.Signbit(last) || last == 0 {
		if d := want - last; math.Abs(d) > c.og.GeneratorStepKw {
			want = last + math.Copysign(c.og.GeneratorStepKw, d)
		}
	}
	if want > 0 && t.ESSDischargeMaxKw != nil && want > *t.ESSDischargeMaxKw {
		want = *t.ESSDischargeMaxKw
		note(fmt.Sprintf("доступний розряд %.0f кВт (40492)", want))
	}
	if want < 0 && t.ESSChargeMaxKw != nil && -want > *t.ESSChargeMaxKw {
		want = -*t.ESSChargeMaxKw
		note(fmt.Sprintf("доступний заряд %.0f кВт (40490)", -want))
	}
	if !c.firstConfirmed && math.Abs(want) > c.cfg.FirstCommandMaxKw {
		want = math.Copysign(c.cfg.FirstCommandMaxKw, want)
		note(fmt.Sprintf("перша ненульова команда ≤ %.0f кВт", c.cfg.FirstCommandMaxKw))
	}
	return want
}

// genReverse tracks the generator's reverse power (§6): P ≤ 0 for
// generator_reverse_after; then the alarm, with what is done about it.
func (c *Controller) genReverse(now time.Time, p float64, action string) (bool, Event) {
	if p <= 0 {
		if c.gen.reverseSince.IsZero() {
			c.gen.reverseSince = now
		}
	} else {
		c.gen.reverseSince = time.Time{}
	}
	if c.gen.reverseSince.IsZero() || now.Sub(c.gen.reverseSince) < c.og.GeneratorReverseAfter {
		return false, Event{}
	}
	return true, Event{TS: now, Severity: SevAlarm, Code: EvGenReversePower,
		Message: fmt.Sprintf("зворотна потужність генератора: %.0f кВт — %s", p, action)}
}

// genPVCeiling is §6 п. 7: while the battery cannot take the surplus
// (lower) the sun gives way at once until the generator is back at its
// minimum, and comes back a step a second only while the generator is
// over its band. The generator then rests at 220–240 kW instead of
// swinging round its minimum. why says why the battery takes nothing.
func (c *Controller) genPVCeiling(in ControlInputs, p, normal float64, lower, reverse bool, why string, cmd *WriteCommand) []Event {
	og, t, now := c.og, in.Tick, in.Now
	note := func(s string) { cmd.Clamps = append(cmd.Clamps, s) }
	var events []Event
	pv := 0.0
	if t.PVPowerKw != nil {
		pv = *t.PVPowerKw
	}
	// §8.2 (replacing rule 7's weak spot): under the minimum the sun
	// gives way whenever the battery takes no more — its charge at 40490,
	// or not up for offgrid.generator_pv_cut_delay; the cause does not
	// matter.
	if p < og.GeneratorMinKw {
		if c.genChargeNotRising(t, now) {
			lower = true
		}
	} else {
		c.gen.chargeSince = time.Time{}
	}
	// Rule 11: the sun keeps the generator over the larger of its
	// minimum and the reserve for a sudden loss of load, battery or not.
	floor, reserve := og.GeneratorMinKw, og.GeneratorLoadDropReserveKw > og.GeneratorMinKw
	if reserve {
		floor = og.GeneratorLoadDropReserveKw
	}
	ceiling := math.Min(c.gen.pvCeil, normal)
	switch {
	case (lower || reserve) && p < floor:
		if down := math.Max(0, pv+(p-floor)); down < ceiling {
			ceiling = down
			if reserve && p >= og.GeneratorMinKw {
				note(fmt.Sprintf("сонце обмежено запасом на скидання навантаження %.0f кВт — стеля СЕС %.0f кВт", floor, ceiling))
			} else {
				note(fmt.Sprintf("генератор %.0f кВт нижче мінімуму %.0f — стеля СЕС %.0f кВт", p, og.GeneratorMinKw, ceiling))
			}
		}
	case p >= floor+og.GeneratorDeadbandKw:
		ceiling = math.Min(normal, ceiling+og.GeneratorPVRampKw)
	}
	// Rule 9: after «Пуск СЕС» the logger may still hold an old ceiling
	// it would not take a write over; 0 goes first, the ramp after it.
	if !c.gen.pvZeroSince.IsZero() {
		if in.PVWrittenKw != nil && *in.PVWrittenKw == 0 && !in.PVWrittenAt.Before(c.gen.pvZeroSince) {
			c.gen.pvZeroSince = time.Time{}
		} else {
			ceiling = 0
			note("«Пуск СЕС»: стеля СЕС 0, доки логер її не прийняв")
		}
	}
	c.gen.pvCeil = ceiling
	if cmd.PVKnown {
		if ceiling < normal {
			note(fmt.Sprintf("стеля СЕС %.0f кВт: вгору по %.0f кВт/с", ceiling, og.GeneratorPVRampKw))
		}
		cmd.PVLimitKw = ceiling
	}
	return append(events, c.genBelowMinEvent(now, p, lower && pv < pvRunningKw && !reverse, why)...)
}

// genChargeNotRising: the battery's charge at 40490, or not up by
// genChargeRiseKw for offgrid.generator_pv_cut_delay while the generator is under
// its minimum.
func (c *Controller) genChargeNotRising(t Tick, now time.Time) bool {
	charge := 0.0
	if t.ESSPowerKw != nil {
		charge = math.Max(0, -*t.ESSPowerKw)
	}
	if t.ESSChargeMaxKw != nil && charge >= *t.ESSChargeMaxKw-genChargeAtLimitKw {
		return true
	}
	if c.gen.chargeSince.IsZero() || charge > c.gen.chargeRef+genChargeRiseKw {
		c.gen.chargeRef, c.gen.chargeSince = charge, now
		return false
	}
	return now.Sub(c.gen.chargeSince) >= c.og.GeneratorPVCutDelay
}

// genBelowMinEvent is rule 10: one GEN_BELOW_MIN when the case begins,
// again no more often than genBelowMinEvery while it lasts, and one
// GEN_IN_BAND when the generator is back over its minimum.
func (c *Controller) genBelowMinEvent(now time.Time, p float64, below bool, why string) []Event {
	og := c.og
	switch {
	case below && p < og.GeneratorMinKw && (c.gen.belowEventAt.IsZero() || now.Sub(c.gen.belowEventAt) >= genBelowMinEvery):
		c.gen.belowEventAt = now
		return []Event{{TS: now, Severity: SevWarning, Code: EvGenBelowMin,
			Message: fmt.Sprintf("%s, генератор нижче мінімуму: %.0f кВт < %.0f", why, p, og.GeneratorMinKw)}}
	case !c.gen.belowEventAt.IsZero() && p >= og.GeneratorMinKw:
		c.gen.belowEventAt = time.Time{}
		return []Event{{TS: now, Severity: SevInfo, Code: EvGenInBand,
			Message: fmt.Sprintf("генератор знову в смузі: %.0f кВт ≥ %.0f", p, og.GeneratorMinKw)}}
	}
	return nil
}

// genBusPV is the sun on the generator without the battery working with
// it — not started, stopped, or stopped by itself (§6 п. 5): the PV
// ceiling alone keeps the generator off reverse power and over its
// minimum. Without fresh Encombi data, or turning writing off, it is 0.
func (c *Controller) genBusPV(in ControlInputs, cmd *WriteCommand) []Event {
	st := in.Supply
	if c.state == WriteStopping || st == nil || !st.Fresh || st.GenPowerKw == nil || st.Mode != SupplyGenerator {
		c.gen.pvCeil = 0
		cmd.PVLimitKw, cmd.PVKnown = 0, true
		cmd.Clamps = append(cmd.Clamps, "живлення від генератора, немає свіжих даних Encombi — стеля СЕС 0")
		return nil
	}
	normal, known := c.pvCeiling(in, &cmd.Clamps)
	cmd.PVLimitKw, cmd.PVKnown = normal, known
	cmd.Clamps = append(cmd.Clamps, "УЗЕ з генератором не працює — генератор тримає стеля СЕС")
	p := *st.GenPowerKw
	var events []Event
	reverse, ev := c.genReverse(in.Now, p, "стеля СЕС донизу")
	if reverse {
		events = append(events, ev)
	}
	return append(events, c.genPVCeiling(in, p, normal, true, reverse, "УЗЕ з генератором не працює", cmd)...)
}

// GenPVStart: «Пуск СЕС» went out on the generator; the ceiling is 0
// until the logger takes it, then rises by the ramp (§6 rules 5, 9).
func (c *Controller) GenPVStart(now time.Time) { c.gen.pvCeil, c.gen.pvZeroSince = 0, now }
