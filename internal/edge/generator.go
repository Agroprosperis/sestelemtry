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
}

// genCommand is one second of §6: the battery command and the PV ceiling.
func (c *Controller) genCommand(in ControlInputs, cmd *WriteCommand) []Event {
	t, og, st, now := in.Tick, c.og, in.Supply, in.Now
	note := func(s string) { cmd.Clamps = append(cmd.Clamps, s) }
	var events []Event
	cmd.PVLimitKw, cmd.PVKnown = c.pvCeiling(in, &cmd.Clamps)
	normal := cmd.PVLimitKw
	last := c.gen.last

	if st.Mode == SupplyTransition {
		note("перехід живлення: мережа і генератор разом — УЗЕ 0")
		c.gen.last, cmd.ESSKw = 0, 0
		cmd.PVLimitKw = math.Min(normal, c.gen.pvCeil)
		return nil
	}
	if !st.Fresh || st.GenPowerKw == nil {
		// Without the generator meter reverse power is not seen: the
		// discharge and the sun stop at once (§6 п. 5).
		ess := math.Min(last, 0)
		msg := "дані Encombi застаріли — розряд 0, заряд тримається, стеля СЕС 0"
		if st.DataAge >= og.GeneratorChargeHold {
			ess, msg = 0, fmt.Sprintf("дані Encombi старші за %.0f с — заряд теж 0, стеля СЕС 0", og.GeneratorChargeHold.Seconds())
		}
		note(msg)
		c.gen.reverseSince = time.Time{}
		c.gen.last, cmd.ESSKw = ess, ess
		c.gen.pvCeil = 0
		cmd.PVLimitKw, cmd.PVKnown = 0, true
		return []Event{{TS: now, Severity: SevAlarm, Code: EvGenDataStale, Message: "робота з генератором: " + msg}}
	}

	p := *st.GenPowerKw
	ess := 0.0
	if t.ESSPowerKw != nil {
		ess = *t.ESSPowerKw
	}
	socMax := c.cfg.SocMaxPct
	hold := false
	switch in.Decision.ManualType {
	case ManualHold:
		hold = true
	case ManualTarget:
		// «Заряд до рівня»: the charge stops at the block's level.
		if v := in.Decision.ManualTargetPct; v > 0 && v < socMax {
			socMax = v
		}
	}

	var want float64
	switch {
	case hold:
		note("ручна команда: пауза — УЗЕ 0")
	case p > og.GeneratorRatedKw:
		want = ess + (p - og.GeneratorRatedKw)
		note(fmt.Sprintf("генератор %.0f кВт понад номінал %.0f — розряд на перевищення", p, og.GeneratorRatedKw))
	case math.Abs(p-og.GeneratorTargetKw) < og.GeneratorDeadbandKw:
		want = math.Min(last, 0)
	default:
		want = math.Min(0, ess+(p-og.GeneratorTargetKw))
	}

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

	reverse, ev := c.genReverse(now, p, "розряд 0, стеля СЕС донизу")
	if reverse {
		want = math.Min(want, 0)
		note("зворотна потужність генератора — розряд 0, стеля СЕС донизу")
		events = append(events, ev)
	}

	// A charge or discharge grows by a step per second; anything toward
	// 0 is taken at once.
	if math.Abs(want) > math.Abs(last) && math.Signbit(want) == math.Signbit(last) || last == 0 {
		if d := want - last; math.Abs(d) > og.GeneratorStepKw {
			want = last + math.Copysign(og.GeneratorStepKw, d)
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

	// A battery that cannot take the surplus — full, paused, or 40490 at
	// 0 — cannot lift the generator: the sun gives way (§6 п. 5, 7).
	noCharge := t.ESSChargeMaxKw != nil && *t.ESSChargeMaxKw <= 0
	why := "батарея повна"
	if !full && !hold && noCharge {
		why = "доступний заряд 0 (40490)"
	}
	events = append(events, c.genPVCeiling(in, p, normal, full || hold || reverse || noCharge, reverse, why, cmd)...)
	c.gen.last, cmd.ESSKw = want, want
	return events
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
	og, t := c.og, in.Tick
	note := func(s string) { cmd.Clamps = append(cmd.Clamps, s) }
	var events []Event
	pv := 0.0
	if t.PVPowerKw != nil {
		pv = *t.PVPowerKw
	}
	ceiling := math.Min(c.gen.pvCeil, normal)
	switch {
	case lower && p < og.GeneratorMinKw:
		if down := math.Max(0, pv+(p-og.GeneratorMinKw)); down < ceiling {
			ceiling = down
			note(fmt.Sprintf("генератор %.0f кВт нижче мінімуму %.0f — стеля СЕС %.0f кВт", p, og.GeneratorMinKw, ceiling))
		}
		if pv < pvRunningKw && !reverse {
			events = append(events, Event{TS: in.Now, Severity: SevWarning, Code: EvGenBelowMin,
				Message: fmt.Sprintf("%s, генератор нижче мінімуму: %.0f кВт < %.0f", why, p, og.GeneratorMinKw)})
		}
	case p >= og.GeneratorMinKw+og.GeneratorDeadbandKw:
		ceiling = math.Min(normal, ceiling+og.GeneratorPVRampKw)
	}
	c.gen.pvCeil = ceiling
	if cmd.PVKnown {
		if ceiling < normal {
			note(fmt.Sprintf("стеля СЕС %.0f кВт: вгору по %.0f кВт/с", ceiling, og.GeneratorPVRampKw))
		}
		cmd.PVLimitKw = ceiling
	}
	return events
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

// GenPVStart: «Пуск СЕС» went out on the generator; the ceiling begins
// at 0 and rises by the ramp (§6 п. 5).
func (c *Controller) GenPVStart() { c.gen.pvCeil = 0 }
