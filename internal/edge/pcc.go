package edge

import (
	"fmt"
	"math"
	"time"
)

// pccRegulator is ems_mvp_edge_shadow_spec.md §5.4.1: «Покривати
// споживання» and «Заряд надлишком СЕС» hold the PCC (40505, + import) at
// a small import instead of following the load each second. The node
// balance comes from three readings taken apart, and the battery answers
// about 3 s late, so a setpoint from the balance chases its own last
// command (ze 30.11: 180–220 kW on a level load). Core loop only; replay
// runs without it, on the formula.
type pccRegulator struct {
	cfg ControlConfig
	// key is the block it runs for; a new block starts from the formula.
	key  string
	last float64 // the setpoint it gave last, after the clamps
	// stepAt starts the pause: no steps, no readings, until it is over;
	// reachedAt is when 40392 came to the setpoint after it.
	stepAt    time.Time
	reachedAt time.Time
	samples   []pccSample
	// low counts the readings below −PCCExportFastKw in a row.
	low int
	// offSince: the battery away from the setpoint since; past
	// pccFollowAfter the next step starts from what it gives.
	offSince time.Time
}

type pccSample struct {
	at time.Time
	kw float64
}

// The battery not following its setpoint (§5.4.1).
const (
	pccFollowKw    = 20.0
	pccFollowAfter = 10 * time.Second
)

// The pause is PCCSettle at least; a large step lasts longer than the
// battery takes to get there (15 kW/s on 30.11), so the pause also waits
// for 40392 within pccReachKw of the setpoint and for the meter's lag
// after it (2–3 s), at most pccPauseMax.
const (
	pccReachKw  = 10.0
	pccMeterLag = 3 * time.Second
	pccPauseMax = 30 * time.Second
)

// Step reasons for the telemetry (§5.4.1).
const (
	pccFormula = "formula" // the block's first setpoint, load less sun
	pccSettle  = "settle"  // the pause after a step
	pccMeasure = "measure" // the window not full yet
	pccZone    = "zone"    // within the target ± the deadband
	pccStep    = "step"
	pccJump    = "jump"
	pccExport  = "export"
	pccLimit   = "limit" // a step the bounds left where it was
	pccHold    = "hold"  // no fresh 40505: no steps
)

func newPCCRegulator(cfg ControlConfig) *pccRegulator { return &pccRegulator{cfg: cfg} }

func (r *pccRegulator) reset() { *r = pccRegulator{cfg: r.cfg} }

// next is this second's setpoint for block key: formula is the load less
// the sun, lo…hi the mode's and the battery's bounds. avg is the PCC mean
// a decision used, nil when none.
func (r *pccRegulator) next(now time.Time, t Tick, key string, formula, lo, hi float64) (kw float64, reason string, avg *float64) {
	if r.key != key {
		r.reset()
		r.key, r.last, r.stepAt = key, clampKw(formula, lo, hi), now
		return r.last, pccFormula, nil
	}
	prev := r.last
	if t.ESSPowerKw != nil && math.Abs(*t.ESSPowerKw-r.last) > pccFollowKw {
		if r.offSince.IsZero() {
			r.offSince = now
		}
		if now.Sub(r.offSince) >= pccFollowAfter {
			prev = *t.ESSPowerKw
		}
	} else {
		r.offSince = time.Time{}
	}
	if r.reachedAt.IsZero() && t.ESSPowerKw != nil && math.Abs(*t.ESSPowerKw-r.last) <= pccReachKw {
		r.reachedAt = now
	}
	hold := clampKw(r.last, lo, hi)
	if t.GridPowerKw == nil || t.DataQuality == QualityStale || t.DataQuality == QualityFault {
		r.samples, r.low = r.samples[:0], 0
		return hold, pccHold, nil
	}
	if r.paused(now) {
		r.samples, r.low = r.samples[:0], 0
		return hold, pccSettle, nil
	}
	g := *t.GridPowerKw
	target := r.cfg.PCCTargetKw
	if g < -r.cfg.PCCExportFastKw {
		r.low++
	} else {
		r.low = 0
	}
	r.samples = append(r.samples, pccSample{now, g})
	for len(r.samples) > 0 && now.Sub(r.samples[0].at) >= r.cfg.PCCWindow {
		r.samples = r.samples[1:]
	}
	var want float64
	n := len(r.samples)
	switch {
	case r.low >= 2:
		// Export: at once, by the export and the target.
		reason, want, avg = pccExport, prev+g-target, &g
	case n >= 2 && r.jumped(r.samples[n-2].kw, r.samples[n-1].kw):
		// A jump is judged on two readings, as the export: the window's
		// mean right after it is still half the old level, and its first
		// step would come out small.
		two := (r.samples[n-2].kw + r.samples[n-1].kw) / 2
		reason, want, avg = pccJump, prev+two-target, &two
	case n < int(r.cfg.PCCWindow/time.Second),
		// One reading past the jump or into the export waits for the
		// second rather than a small step on a half-old mean.
		math.Abs(g-target) > r.cfg.PCCJumpKw, g < -r.cfg.PCCExportFastKw:
		return hold, pccMeasure, nil
	default:
		sum := 0.0
		for _, s := range r.samples {
			sum += s.kw
		}
		mean := sum / float64(len(r.samples))
		dev := mean - target
		avg = &mean
		switch {
		case math.Abs(dev) <= r.cfg.PCCDeadbandKw:
			return hold, pccZone, avg
		case math.Abs(dev) > r.cfg.PCCJumpKw:
			reason, want = pccJump, prev+dev
		default:
			reason, want = pccStep, prev+r.cfg.PCCGain*dev
		}
	}
	kw, moved := r.step(now, want, lo, hi)
	if !moved {
		reason = pccLimit
	}
	return kw, reason, avg
}

// paused: within PCCSettle of the last change, or the battery not at
// the setpoint yet, or the meter not caught up with it.
func (r *pccRegulator) paused(now time.Time) bool {
	since := now.Sub(r.stepAt)
	switch {
	case since < r.cfg.PCCSettle:
		return true
	case since >= pccPauseMax:
		return false
	case r.reachedAt.IsZero():
		return true
	}
	return now.Sub(r.reachedAt) < pccMeterLag
}

// jumped: both readings past the target by more than PCCJumpKw, on the
// same side.
func (r *pccRegulator) jumped(a, b float64) bool {
	da, db := a-r.cfg.PCCTargetKw, b-r.cfg.PCCTargetKw
	return math.Abs(da) > r.cfg.PCCJumpKw && math.Abs(db) > r.cfg.PCCJumpKw && (da > 0) == (db > 0)
}

// step moves the setpoint within lo…hi; a change starts the pause.
func (r *pccRegulator) step(now time.Time, kw, lo, hi float64) (float64, bool) {
	kw = round1(clampKw(kw, lo, hi))
	if math.Abs(kw-r.last) < 0.05 {
		return r.last, false
	}
	r.last, r.stepAt, r.reachedAt = kw, now, time.Time{}
	r.samples, r.low, r.offSince = r.samples[:0], 0, time.Time{}
	return kw, true
}

// commit takes the setpoint as the clamp chain left it.
func (r *pccRegulator) commit(kw float64) { r.last = kw }

func clampKw(v, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, v)) }

// regulatedSetpoint runs a «cover» or «solar» block through the
// regulator: the formula's setpoint is the first one, the PCC holds it
// after (§5.4.1). The mode's bounds and 40490 / 40492 apply to the step;
// the clamp chain follows as for any setpoint.
func regulatedSetpoint(t Tick, params engineParams, c ManualCommand, s setpoint, d *Decision) setpoint {
	lo, hi := 0.0, c.Value
	if c.Type == ManualSolar {
		lo, hi = -c.Value, 0
	}
	if m := t.ESSDischargeMaxKw; m != nil {
		hi = math.Min(hi, *m)
	}
	if m := t.ESSChargeMaxKw; m != nil {
		lo = math.Max(lo, -*m)
	}
	kw, reason, avg := params.pcc.next(t.TS, t, c.ID+"|"+c.Type, s.kw, lo, hi)
	s.kw = kw
	d.PCCAvgKw, d.PCCStep = avg, reason
	s.rationale += " · " + pccText(reason, avg, params.pcc.cfg.PCCTargetKw)
	return s
}

func pccText(reason string, avg *float64, target float64) string {
	mean := ""
	if avg != nil {
		mean = fmt.Sprintf(", PCC %.0f кВт, ціль %.0f", *avg, target)
	}
	switch reason {
	case pccFormula:
		return "перша уставка: споживання мінус СЕС"
	case pccSettle:
		return "пауза після кроку"
	case pccMeasure:
		return "вимір PCC"
	case pccZone:
		return "у зоні спокою" + mean
	case pccStep:
		return "крок за PCC" + mean
	case pccJump:
		return "великий крок за PCC" + mean
	case pccExport:
		return "експорт — одразу" + mean
	case pccLimit:
		return "на межі режиму" + mean
	default:
		return "немає свіжого 40505 — без кроків"
	}
}
