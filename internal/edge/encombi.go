package edge

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"time"

	"github.com/nesh/sestelemetry/internal/modbusclient"
)

// Encombi reads (ems_offgrid_island_generator.md §4.1), FC04, unit 1:
// the generator meter block from 0 (power at 0, bus phases at 38, 40,
// 42, the bus frequency at 52, all 32-bit big-endian), the meter's
// online flag at 199 and the discrete inputs at 20500. Read only:
// nothing here ever writes.
const (
	encombiMeterStart = 0
	encombiMeterQty   = 54
	// encombiMeterQtyBase is the block without the frequency: a meter
	// that refuses the longer read still gives the power mode.
	encombiMeterQtyBase = 44
	encombiAliveAddr    = 199
	encombiDIAddr       = 20500
	encombiNoValue      = 0xFFFFFFFF
	// incomerBeat: how often the status goes while an incomer has the
	// voltage (ems_offgrid_block_ui.md §13.1 п.9).
	incomerBeat = 10 * time.Second
)

// encombiReading is one complete poll.
type encombiReading struct {
	At         time.Time
	DIBits     uint16
	GenPowerKw float64
	BusV       [3]float64
	Alive      bool
	FreqHz     float64
	HasFreq    bool
}

func decodeEncombi(meter, alive, di []byte, at time.Time) (encombiReading, error) {
	if len(meter) < encombiMeterQtyBase*2 || len(alive) < 2 || len(di) < 2 {
		return encombiReading{}, fmt.Errorf("encombi: short frame (%d/%d/%d bytes)", len(meter), len(alive), len(di))
	}
	u32 := func(reg int) uint32 { return binary.BigEndian.Uint32(meter[reg*2:]) }
	r := encombiReading{
		At:         at,
		DIBits:     binary.BigEndian.Uint16(di),
		GenPowerKw: float64(int32(u32(0))) / 1000,
		Alive:      binary.BigEndian.Uint16(alive) == 1,
	}
	for i := range r.BusV {
		r.BusV[i] = float64(u32(38+2*i)) / 10
	}
	if len(meter) >= encombiMeterQty*2 {
		if f := u32(52); f != encombiNoValue {
			r.FreqHz, r.HasFreq = float64(f)/100, true
		}
	}
	return r, nil
}

// values are the tick keys of a fresh reading.
func (r encombiReading) values() map[string]float64 {
	v := map[string]float64{
		keyEncombiDI:  float64(r.DIBits),
		keyGenPowerKw: round3(r.GenPowerKw),
		keyGenAlive:   0,
	}
	if r.Alive {
		v[keyGenAlive] = 1
	}
	for i, k := range busVoltageKeys {
		v[k] = round1(r.BusV[i])
	}
	if r.Alive && r.HasFreq {
		v[keyGenFreqHz] = math.Round(r.FreqHz*100) / 100
	}
	return v
}

type inputReader interface {
	ReadInput(ctx context.Context, start, quantity uint16) ([]byte, error)
	Close() error
}

func readEncombi(ctx context.Context, sess inputReader, meterQty uint16) (encombiReading, error) {
	meter, err := sess.ReadInput(ctx, encombiMeterStart, meterQty)
	if err != nil {
		return encombiReading{}, fmt.Errorf("encombi %d: %w", encombiMeterStart, err)
	}
	alive, err := sess.ReadInput(ctx, encombiAliveAddr, 1)
	if err != nil {
		return encombiReading{}, fmt.Errorf("encombi %d: %w", encombiAliveAddr, err)
	}
	di, err := sess.ReadInput(ctx, encombiDIAddr, 1)
	if err != nil {
		return encombiReading{}, fmt.Errorf("encombi %d: %w", encombiDIAddr, err)
	}
	return decodeEncombi(meter, alive, di, time.Now().UTC())
}

// readEncombiFallback reads with the frequency; a meter that answers the
// longer block with an exception is read without it from then on — the
// frequency is for the journal, the power mode must not wait for it.
func readEncombiFallback(ctx context.Context, sess inputReader, meterQty *uint16) (encombiReading, bool, error) {
	r, err := readEncombi(ctx, sess, *meterQty)
	if _, refused := modbusclient.ExceptionCode(err); refused && *meterQty == encombiMeterQty {
		*meterQty = encombiMeterQtyBase
		r, err = readEncombi(ctx, sess, *meterQty)
		return r, true, err
	}
	return r, false, err
}

// runEncombiPoller keeps the latest complete reading in lastEncombi.
// A failed poll drops the session and keeps the last good reading; its
// age alone makes the power mode unknown.
func (s *Service) runEncombiPoller(ctx context.Context) {
	cfg := s.cfg.Encombi
	log := s.log.With("host", cfg.Host)
	log.Info("edge_encombi_start", "interval", cfg.PollInterval.String())
	var sess inputReader
	defer func() {
		if sess != nil {
			_ = sess.Close()
		}
	}()
	failures := 0
	meterQty := uint16(encombiMeterQty)
	t := time.NewTicker(cfg.PollInterval)
	defer t.Stop()
	for {
		if sess == nil {
			ns, err := modbusclient.Dial(ctx, modbusclient.DialTarget{
				Host: cfg.Host, Port: cfg.Port, UnitID: cfg.UnitID,
				ConnectTimeout: cfg.ConnectTimeout, RequestTimeout: cfg.RequestTimeout,
			})
			if err == nil {
				sess = ns
			} else if ctx.Err() == nil {
				failures++
				if failures == 1 || failures%60 == 0 {
					log.Warn("edge_encombi_dial", "err", err, "failures", failures)
				}
			}
		}
		if sess != nil {
			r, fellBack, err := readEncombiFallback(ctx, sess, &meterQty)
			if fellBack {
				log.Warn("edge_encombi_freq_unavailable", "meter_registers", meterQty)
			}
			switch {
			case err == nil:
				if failures > 0 {
					log.Info("edge_encombi_ok", "after_failures", failures)
				}
				failures = 0
				s.lastEncombi.Store(&r)
			case ctx.Err() == nil:
				failures++
				if failures == 1 || failures%60 == 0 {
					log.Warn("edge_encombi_read", "err", err, "failures", failures)
				}
				_ = sess.Close()
				sess = nil
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// encombiValues are the Encombi keys for a tick at now, nil when the
// last reading is older than stale_after.
func (s *Service) encombiValues(now time.Time) map[string]float64 {
	r := s.lastEncombi.Load()
	if r == nil || now.Sub(r.At) > s.cfg.Encombi.StaleAfter {
		return nil
	}
	return r.values()
}

// observeSupply puts a fresh Encombi reading into the tick and takes
// the power mode. No-op while encombi is off.
func (s *Service) observeSupply(ctx context.Context, now time.Time, tick *Tick) {
	if s.supply == nil {
		return
	}
	if v := s.encombiValues(now); v != nil {
		if tick.Values == nil {
			tick.Values = map[string]float64{}
		}
		for k, x := range v {
			tick.Values[k] = x
		}
	}
	in := supplyInputsOf(*tick)
	changed, swChanged, prevMode, prevSw := s.supply.observe(now, classifySupply(in, s.cfg.Encombi.BusLiveMinV), switchPosition(in))
	wasIncomer := !s.supply.incomerSince.IsZero()
	// Only a break of the voltage starts the count again, not a reading
	// gone stale (block_ui §7.5, §14.10 п.57).
	if in.fresh {
		s.supply.trackIncomer(now, diOn(in.bits, diRN1) || diOn(in.bits, diRN2))
	}
	if changed || wasIncomer != !s.supply.incomerSince.IsZero() {
		s.supplyKick = true
	}
	// §13.1 п.9: the block sees each change it shows as it comes — an
	// input's voltage, a breaker, the battery — and, while an incomer has
	// the voltage and its count runs, every 10 s.
	if in.fresh {
		sig := uint32(in.bits)
		if in.essStopped {
			sig |= 1 << 16
		}
		if s.supplySigSet && sig != s.supplySig {
			s.supplyKick = true
		}
		s.supplySig, s.supplySigSet = sig, true
	}
	if !s.supply.incomerSince.IsZero() && now.Sub(s.supplyKickAt) >= incomerBeat {
		s.supplyKick = true
	}
	if s.supplyKick {
		s.supplyKickAt = now
	}
	s.supplyNow = s.supply.state(in)
	s.supplyNow.DataAge = time.Duration(math.MaxInt64)
	if r := s.lastEncombi.Load(); r != nil {
		s.supplyNow.DataAge = now.Sub(r.At)
	}
	s.deepStep(ctx, now)
	s.avail = s.availabilityNow(now, *tick)
	if changed {
		s.writeEventDeduped(ctx, supplyEvent(now, prevMode, s.supplyNow.Mode, s.supplyNow))
	}
	if swChanged && prevSw != SwitchUnknown && s.supplyNow.Switch != SwitchUnknown {
		s.writeEventDeduped(ctx, switchEvent(now, prevSw, s.supplyNow.Switch))
	}
}

// publishSupply builds the status line after this tick's write step.
func (s *Service) publishSupply(tick Tick) *SupplyStatus {
	if s.supply == nil {
		return nil
	}
	st := buildSupplyStatus(s.supplyNow, tick, s.controllerNow(), s.cfg, s.essBusKwh(tick))
	if d := s.deep.status; d != nil {
		st.DeepDischarge, st.SocFloorPct = d, d.FloorPct
		if st.LoadKw != nil {
			net := *st.LoadKw
			if tick.PVPowerKw != nil {
				net -= *tick.PVPowerKw
			}
			st.AutonomyMin = autonomyMin(tick.SocPercent, d.FloorPct, s.essBusKwh(tick), net)
		}
	}
	if s.avail != nil {
		st.Restriction, st.Actions = s.avail.Restriction, s.avail
	}
	// advice §10.7 п. 1: when it happened, what stopped, what to do —
	// not «перед відключенням» for a stop on the generator.
	if r := s.ctl.PriorStop(); r != "" && s.gate.Enabled() {
		st.StopWarning = s.ctl.PriorStopAt().In(s.siteLoc()).Format("15:04") + " УЗЕ зупинена захистом: " + r + ". Запис увімкнено; пуск — кнопкою"
	}
	st.GenPowerMaxKw = s.genPowerMaxKw(tick)
	st.IslandEntry = s.islandEntryView(tick)
	if w := s.ctl.State(); s.cfg.Offgrid.SwitchTransitionsEnabled && w != WriteOff && w != WriteStopping {
		st.SwitchAuto = true
	}
	s.supplyView.Store(st)
	if s.supplyKick {
		s.supplyKick = false
		select {
		case s.heartbeatNow <- struct{}{}:
		default:
		}
	}
	return st
}

// genPowerMaxKw is the generator's rating and 40492 capped by the
// passport the manifest carries: at ze 40492 reads up to 1 121 kW
// against 864.
func (s *Service) genPowerMaxKw(t Tick) *float64 {
	if t.ESSDischargeMaxKw == nil {
		return nil
	}
	dis := *t.ESSDischargeMaxKw
	if m := s.manifest.Load(); m != nil && m.Limits.EssDischargeMaxKw > 0 {
		dis = math.Min(dis, m.Limits.EssDischargeMaxKw)
	}
	return f64ptr(round1(s.cfg.Offgrid.GeneratorRatedKw + dis))
}

// supplyInputs are the controller's view of the power mode; nil while
// encombi is off.
func (s *Service) supplyInputs() (*SupplyState, *Availability) {
	if s.supply == nil {
		return nil, nil
	}
	st := s.supplyNow
	return &st, s.avail
}

// controllerNow is «Хто керує»: the IoT2050 while its flag is on and no
// stop holds the battery at 0, nobody under such a stop, Encombi while
// the flag is off.
func (s *Service) controllerNow() string {
	if !s.gate.Enabled() {
		return ControllerEncombi
	}
	switch s.ctl.State() {
	case WriteStopped, WriteStopping:
		return ControllerNone
	}
	return ControllerEMS
}

// essBusKwh is what of the capacity reaches the bus: the cloud's discharge
// efficiency from the manifest, none without it (ems_offgrid_block_ui.md
// §13.1 п.39); the config is not touched.
func (s *Service) essBusKwh(t Tick) float64 {
	c := s.essCapacityKwh(t)
	if m := s.manifest.Load(); m != nil && m.Limits.EssDischargeEta > 0 && m.Limits.EssDischargeEta <= 1 {
		c *= m.Limits.EssDischargeEta
	}
	return c
}

// essCapacityKwh is the passport capacity, else the logger's rating.
// essChargeMaxKw is the battery's largest charge power: 40490 capped by
// the passport (the manifest's, else the device config's) — at ze 40490
// reads more than the 864 kW passport. 0 = unknown.
func (s *Service) essChargeMaxKw(t Tick) float64 {
	passport := s.cfg.Limits.Bess.PassportKw
	if m := s.manifest.Load(); m != nil && m.Limits.EssChargeMaxKw > 0 {
		passport = m.Limits.EssChargeMaxKw
	}
	switch {
	case t.ESSChargeMaxKw != nil && passport > 0:
		return math.Min(*t.ESSChargeMaxKw, passport)
	case t.ESSChargeMaxKw != nil:
		return *t.ESSChargeMaxKw
	}
	return passport
}

func (s *Service) essCapacityKwh(t Tick) float64 {
	if c := s.cfg.Limits.Bess.PassportKwh; c > 0 {
		return c
	}
	return t.Values["ess_rated_kwh"]
}
