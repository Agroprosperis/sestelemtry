package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/nesh/sestelemetry/internal/pvalarm"
	"github.com/nesh/sestelemetry/internal/storage"
)

// pvAlarmStep is the loop's tick and the spacing of the checkpoints.
const pvAlarmStep = 5 * time.Minute

// pvAlarm is the site's thresholds; 0 = the spec's.
func (s *EdgeSiteSettings) pvAlarm(ratedKw float64) pvalarm.Params {
	p := pvalarm.DefaultParams(ratedKw)
	if s == nil {
		return p
	}
	set := func(dst *float64, v float64) {
		if v > 0 {
			*dst = v
		}
	}
	set(&p.MinForecastPct, s.PvAlarmMinForecastPct)
	set(&p.LowPct, s.PvAlarmLowPct)
	set(&p.ClearPct, s.PvAlarmClearPct)
	if s.PvAlarmHoldMin > 0 {
		p.Hold = time.Duration(s.PvAlarmHoldMin) * time.Minute
	}
	if s.PvAlarmRearmMin > 0 {
		p.Rearm = time.Duration(s.PvAlarmRearmMin) * time.Minute
	}
	return p
}

// pvAlarmView is the active alarm on the desk's responses.
type pvAlarmView struct {
	Active     bool      `json:"active"`
	Since      time.Time `json:"since"`
	FactKw     *float64  `json:"fact_kw,omitempty"`
	ForecastKw *float64  `json:"forecast_kw,omitempty"`
	Text       string    `json:"text"`
}

// loadPvAlarm is the site's active alarm; nil while there is none.
func (h *Handlers) loadPvAlarm(ctx context.Context, siteID string) *pvAlarmView {
	if h.edge == nil || h.edge.Pool == nil {
		return nil
	}
	st, ok, err := storage.GetPvAlarmState(ctx, h.edge.Pool, siteID)
	if err != nil {
		h.edge.Log.Warn("pv_alarm_get", "site_id", siteID, "err", err)
		return nil
	}
	if !ok || !st.Active || st.Since == nil {
		return nil
	}
	return &pvAlarmView{Active: true, Since: st.Since.UTC(), FactKw: st.FactKw, ForecastKw: st.ForecastKw, Text: st.Message}
}

// RunPvAlarmLoop checks each edge site's generation against its
// forecast every interval (ems_pv_underperformance_alarm.md §2).
func (h *Handlers) RunPvAlarmLoop(ctx context.Context, sites []string, interval time.Duration) {
	if h.edge == nil || h.edge.Pool == nil || len(sites) == 0 {
		return
	}
	if interval <= 0 {
		interval = pvAlarmStep
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		for _, site := range sites {
			if err := h.checkPvAlarm(ctx, site, time.Now().UTC()); err != nil {
				h.edge.Log.Warn("pv_alarm", "site_id", site, "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (h *Handlers) checkPvAlarm(ctx context.Context, siteID string, now time.Time) error {
	params := edgeSiteParams{Now: now}
	if err := h.applyEdgeSiteParams(ctx, siteID, &params); err != nil {
		return err
	}
	if params.PvRatedKw <= 0 {
		return nil
	}
	settings, _ := h.loadEdgeSiteSettings(ctx, siteID)
	prm := settings.pvAlarm(params.PvRatedKw)
	points, err := h.pvAlarmPoints(ctx, siteID, now, prm)
	if err != nil {
		return err
	}
	in := pvalarm.Inputs{Now: now, Points: points}
	if err := h.pvAlarmHealth(ctx, siteID, now, &in); err != nil {
		return err
	}
	prev, _, err := storage.GetPvAlarmState(ctx, h.edge.Pool, siteID)
	if err != nil {
		return err
	}
	st := pvalarm.State{Active: prev.Active}
	if prev.Since != nil {
		st.Since = *prev.Since
	}
	if prev.ClearedAt != nil {
		st.ClearedAt = *prev.ClearedAt
	}
	d := pvalarm.Evaluate(in, st, prm)

	next := prev
	next.SiteID = siteID
	fact, forecast := d.FactKw, d.ForecastKw
	switch {
	case d.Raise:
		next.Active, next.Since, next.Message = true, &now, d.Text
		next.FactKw, next.ForecastKw = &fact, &forecast
	case d.Clear:
		next.Active, next.ClearedAt = false, &now
		next.FactKw, next.ForecastKw = &fact, &forecast
	case prev.Active && d.Text != "":
		next.Message, next.FactKw, next.ForecastKw = d.Text, &fact, &forecast
	default:
		return nil
	}
	ctxDoc, _ := json.Marshal(map[string]any{
		"fact_kw": fact, "forecast_kw": forecast, "ceiling_kw": lastCeiling(points),
		"rated_kw": params.PvRatedKw, "minutes": alarmMinutes(next, now, prm),
	})
	next.Context = ctxDoc
	if err := storage.UpsertPvAlarmState(ctx, h.edge.Pool, next); err != nil {
		return err
	}
	if !d.Raise && !d.Clear {
		return nil
	}
	code, msg := pvalarm.CodeRaised, d.Text
	if d.Clear {
		code = pvalarm.CodeCleared
		msg = fmt.Sprintf("СЕС знову дає %.0f кВт при прогнозі %.0f кВт: тривогу знято.", fact, forecast)
		if forecast < prm.RatedKw*prm.MinForecastPct/100 {
			msg = fmt.Sprintf("Прогноз СЕС упав нижче %.0f %% номіналу: тривогу знято до наступної перевірки.", prm.MinForecastPct)
		}
	}
	doc, _ := json.Marshal(map[string]any{
		"ts": now, "severity": "warning", "code": code, "message": msg, "context": json.RawMessage(ctxDoc),
	})
	if _, err := storage.InsertEdgeEvents(ctx, h.edge.Pool, siteID, "cloud-pv-alarm", []json.RawMessage{doc}); err != nil {
		return err
	}
	h.edge.Log.Info("pv_alarm", "site_id", siteID, "code", code, "fact_kw", fact, "forecast_kw", forecast)
	return nil
}

// alarmMinutes is how long the low output has lasted: since the hold
// began for an active alarm, the whole alarm for a cleared one.
func alarmMinutes(s storage.PvAlarmState, now time.Time, prm pvalarm.Params) float64 {
	if s.Since == nil {
		return 0
	}
	return math.Round(now.Sub(s.Since.Add(-prm.Hold)).Minutes())
}

func lastCeiling(points []pvalarm.Point) *float64 {
	if len(points) == 0 {
		return nil
	}
	return points[len(points)-1].CeilingKw
}

// pvAlarmPoints are the checkpoints floor5(now) − k·5 min, oldest first,
// each with the 15-min means of the fact, the ceiling and the forecast
// before it. The edge's own series (org = site + suffix) carries both
// the fact and the ceiling (40378).
func (h *Handlers) pvAlarmPoints(ctx context.Context, siteID string, now time.Time, prm pvalarm.Params) ([]pvalarm.Point, error) {
	n := int(prm.Hold/pvAlarmStep) + 1
	last := now.Truncate(pvAlarmStep)
	first := last.Add(-time.Duration(n-1) * pvAlarmStep)
	from := first.Add(-prm.Window)

	type bucket struct{ fact, ceil, factN, ceilN float64 }
	buckets := map[time.Time]*bucket{}
	rows, err := h.edge.Pool.Query(ctx, `
		SELECT time_bucket('5 minutes', time) AS b, metric_key, avg(value), count(*)
		FROM telemetry_samples
		WHERE organization_id = $1
		  AND metric_key IN ('active_pv_power_kw', 'pv_active_power_adjustment_kw')
		  AND time >= $2 AND time < $3
		GROUP BY 1, 2`, siteID+h.edge.OrgSuffix, from, last)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var b time.Time
		var key string
		var avg float64
		var count int64
		if err := rows.Scan(&b, &key, &avg, &count); err != nil {
			return nil, err
		}
		x := buckets[b.UTC()]
		if x == nil {
			x = &bucket{}
			buckets[b.UTC()] = x
		}
		if key == "active_pv_power_kw" {
			x.fact, x.factN = avg, float64(count)
		} else {
			x.ceil, x.ceilN = avg, float64(count)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	forecast, err := h.pvAlarmForecast(ctx, siteID, from, last, prm.RatedKw)
	if err != nil {
		return nil, err
	}
	// A window counts with at least a third of its 1 Hz samples, the
	// newest 5 minutes among them.
	minSamples := prm.Window.Seconds() / 3
	points := make([]pvalarm.Point, 0, n)
	for k := 0; k < n; k++ {
		at := first.Add(time.Duration(k) * pvAlarmStep)
		var fact, factN, ceil, ceilN float64
		for b := at.Add(-prm.Window); b.Before(at); b = b.Add(pvAlarmStep) {
			if x := buckets[b]; x != nil {
				fact += x.fact * x.factN
				factN += x.factN
				ceil += x.ceil * x.ceilN
				ceilN += x.ceilN
			}
		}
		p := pvalarm.Point{
			At:         at,
			ForecastKw: forecast(at.Add(-prm.Window / 2)),
			Fresh:      factN >= minSamples && buckets[at.Add(-pvAlarmStep)] != nil && buckets[at.Add(-pvAlarmStep)].factN > 0,
		}
		if factN > 0 {
			p.FactKw = fact / factN
		}
		if ceilN > 0 {
			c := ceil / ceilN
			p.CeilingKw = &c
		}
		points = append(points, p)
	}
	return points, nil
}

// pvAlarmForecast is the plan's hourly PV forecast (the GTI estimate with
// the station's generation plan on top), linear between the hours'
// midpoints: the 15-min mean ending at t is its value at t − 7.5 min.
func (h *Handlers) pvAlarmForecast(ctx context.Context, siteID string, from, to time.Time, ratedKw float64) (func(time.Time) float64, error) {
	start := from.Truncate(time.Hour).Add(-time.Hour)
	end := to.Truncate(time.Hour).Add(2 * time.Hour)
	pv, _, err := h.edgePvForecast(ctx, siteID, start, end, ratedKw)
	if err != nil {
		return nil, err
	}
	loc := time.UTC
	if tz := h.edge.PlannerTimezone; tz != "" {
		if l, err := time.LoadLocation(tz); err == nil {
			loc = l
		}
	} else if l, err := time.LoadLocation("Europe/Kyiv"); err == nil {
		loc = l
	}
	if plan, ok := h.edgePvPlanForecast(ctx, siteID, loc, start, end); ok {
		for k, v := range plan {
			pv[k] = v
		}
	}
	return func(t time.Time) float64 { return hourlyAt(pv, t) }, nil
}

// hourlyAt reads hourly means (keyed by the hour's start) at t, linear
// between the hours' midpoints.
func hourlyAt(pv map[time.Time]float64, t time.Time) float64 {
	t = t.UTC()
	mid := t.Add(-30 * time.Minute).Truncate(time.Hour)
	a, b := pv[mid], pv[mid.Add(time.Hour)]
	frac := t.Sub(mid.Add(30 * time.Minute)).Hours()
	return a + (b-a)*frac
}

// pvAlarmHealth fills the inverters and the power mode from the latest
// heartbeat; one older than two steps leaves the mode unknown.
func (h *Handlers) pvAlarmHealth(ctx context.Context, siteID string, now time.Time, in *pvalarm.Inputs) error {
	var updated time.Time
	var raw []byte
	err := h.edge.Pool.QueryRow(ctx, `SELECT updated_at, health FROM edge_heartbeats WHERE site_id = $1`, siteID).Scan(&updated, &raw)
	if err != nil || len(raw) == 0 {
		return nil
	}
	var health struct {
		Inverters []struct {
			Label         string  `json:"label"`
			DeviceAddress int     `json:"device_address"`
			Class         string  `json:"class"`
			StatusRaw     string  `json:"status_raw"`
			PKw           float64 `json:"p_kw"`
			PollOK        bool    `json:"poll_ok"`
		} `json:"inverters"`
		Supply struct {
			Mode      string    `json:"mode"`
			ModeSince time.Time `json:"mode_since"`
		} `json:"supply"`
	}
	if err := json.Unmarshal(raw, &health); err != nil {
		return fmt.Errorf("heartbeat health: %w", err)
	}
	for _, x := range health.Inverters {
		id := x.Label
		if id == "" {
			id = strconv.Itoa(x.DeviceAddress)
		}
		in.Inverters = append(in.Inverters, pvalarm.Inverter{ID: id, Class: x.Class, StatusRaw: x.StatusRaw, PKw: x.PKw, PollOK: x.PollOK})
	}
	if now.Sub(updated) <= 2*pvAlarmStep {
		in.Mode, in.ModeSince = health.Supply.Mode, health.Supply.ModeSince
	}
	return nil
}
