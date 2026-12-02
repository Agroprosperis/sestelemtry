package api

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// forensicsMaxRange is the longest interval one file takes
// (ems_blackbox_offline_buffer.md §9.1).
const forensicsMaxRange = 24 * time.Hour

// forensicsWindow is the span of one readings query.
const forensicsWindow = 10 * time.Minute

// forensicsReading is one value of a reading, forensicsDecision one
// second's control record as the edge sent it, forensicsEvent one event.
type (
	forensicsReading struct {
		T     time.Time
		Key   string
		Value float64
	}
	forensicsDecision struct {
		T      time.Time
		Record json.RawMessage
	}
	forensicsEvent struct {
		T        time.Time       `json:"-"`
		Severity string          `json:"severity"`
		Code     string          `json:"code"`
		Message  string          `json:"message"`
		Context  json.RawMessage `json:"context,omitempty"`
	}
)

// forensicsMeta heads the file: what was asked, how far the cloud has
// the site's data, and who took it.
type forensicsMeta struct {
	SiteID      string    `json:"site_id"`
	From        string    `json:"from"`
	To          string    `json:"to"`
	TZ          string    `json:"tz"`
	DataUntil   string    `json:"data_until,omitempty"`
	Complete    bool      `json:"complete"`
	Note        string    `json:"note,omitempty"`
	By          string    `json:"by,omitempty"`
	GeneratedAt time.Time `json:"generated_at"`
}

// forensicsLine is one second of the file.
type forensicsLine struct {
	T        string             `json:"t"`
	Readings map[string]float64 `json:"m,omitempty"`
	Decision json.RawMessage    `json:"d,omitempty"`
	Events   []forensicsEvent   `json:"e,omitempty"`
}

// writeForensics is §9.1's file: the meta line, then a line for every
// second that has a reading, a decision or an event, the three sources
// joined by the second, each read once in time order. It returns the
// seconds written.
func writeForensics(w io.Writer, loc *time.Location, meta forensicsMeta,
	readings func() (forensicsReading, bool, error),
	decisions func() (forensicsDecision, bool, error),
	events func() (forensicsEvent, bool, error),
) (int, error) {
	bw := bufio.NewWriterSize(w, 64<<10)
	enc := json.NewEncoder(bw)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(map[string]forensicsMeta{"meta": meta}); err != nil {
		return 0, err
	}
	r, rOK, err := readings()
	if err != nil {
		return 0, err
	}
	d, dOK, err := decisions()
	if err != nil {
		return 0, err
	}
	e, eOK, err := events()
	if err != nil {
		return 0, err
	}
	sec := func(t time.Time) time.Time { return t.Truncate(time.Second) }
	lines := 0
	for rOK || dOK || eOK {
		var next time.Time
		for _, c := range []struct {
			ok bool
			t  time.Time
		}{{rOK, r.T}, {dOK, d.T}, {eOK, e.T}} {
			if c.ok && (next.IsZero() || sec(c.t).Before(next)) {
				next = sec(c.t)
			}
		}
		line := forensicsLine{T: next.In(loc).Format(time.RFC3339)}
		for rOK && sec(r.T).Equal(next) {
			if line.Readings == nil {
				line.Readings = map[string]float64{}
			}
			line.Readings[r.Key] = r.Value
			if r, rOK, err = readings(); err != nil {
				return lines, err
			}
		}
		for dOK && sec(d.T).Equal(next) {
			line.Decision = d.Record
			if d, dOK, err = decisions(); err != nil {
				return lines, err
			}
		}
		for eOK && sec(e.T).Equal(next) {
			line.Events = append(line.Events, e)
			if e, eOK, err = events(); err != nil {
				return lines, err
			}
		}
		if err := enc.Encode(line); err != nil {
			return lines, err
		}
		lines++
	}
	return lines, bw.Flush()
}

// parseForensicsTime takes RFC3339 or a local «2006-01-02T15:04» in loc:
// the interval is given to the minute.
func parseForensicsTime(s string, loc *time.Location) (time.Time, error) {
	s = strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	return time.ParseInLocation("2006-01-02T15:04", s, loc)
}

// edgeForensics handles GET /api/v1/edge/forensics
// (ems_blackbox_offline_buffer.md §9.1): every reading, control record
// and event of a site, second by second, over up to 24 h, as JSON
// Lines. The first line says how far the cloud has the site's data, so
// a file of an interval not yet uploaded is not silently short.
func (h *Handlers) edgeForensics(w http.ResponseWriter, r *http.Request) {
	siteID, ok := h.requireEdge(w, r, http.MethodGet)
	if !ok {
		return
	}
	q := r.URL.Query()
	tz := strings.TrimSpace(q.Get("tz"))
	if tz == "" {
		tz = "Europe/Kyiv"
	}
	loc, err := loadLocation(tz)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	from, err1 := parseForensicsTime(q.Get("from"), loc)
	to, err2 := parseForensicsTime(q.Get("to"), loc)
	switch {
	case err1 != nil || err2 != nil:
		http.Error(w, "from and to are required: RFC3339 or 2006-01-02T15:04 in tz", http.StatusBadRequest)
		return
	case !to.After(from):
		http.Error(w, "to must be after from", http.StatusBadRequest)
		return
	case to.Sub(from) > forensicsMaxRange:
		http.Error(w, "the interval is at most 24 h", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	pool := h.edge.Pool
	org := siteID + h.edge.OrgSuffix

	meta := forensicsMeta{SiteID: siteID, From: from.In(loc).Format(time.RFC3339), To: to.In(loc).Format(time.RFC3339),
		TZ: tz, GeneratedAt: time.Now().In(loc).Truncate(time.Second)}
	if p := principalFrom(ctx); p != nil {
		meta.By = p.Email
	}
	var until *time.Time
	if err := pool.QueryRow(ctx, `SELECT max(time) FROM control_decisions WHERE site_id = $1 AND time >= $2 AND time < $3`,
		siteID, from, to).Scan(&until); err != nil {
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	switch {
	case until == nil:
		meta.Note = "у хмарі ще немає рішень IoT2050 за цей інтервал"
	default:
		meta.DataUntil = until.In(loc).Format(time.RFC3339)
		meta.Complete = !until.Before(to.Add(-5 * time.Second))
		if !meta.Complete {
			meta.Note = "хмара має дані лише до " + until.In(loc).Format("15:04:05") + "; решту IoT2050 ще не передав"
		}
	}

	dRows, err := pool.Query(ctx, `SELECT time, record FROM control_decisions
		WHERE site_id = $1 AND time >= $2 AND time < $3 ORDER BY time`, siteID, from, to)
	if err != nil {
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	defer dRows.Close()
	eRows, err := pool.Query(ctx, `SELECT time, COALESCE(severity,''), COALESCE(code,''), COALESCE(message,''), context
		FROM edge_events WHERE site_id = $1 AND time >= $2 AND time < $3 ORDER BY time`, siteID, from, to)
	if err != nil {
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	defer eRows.Close()

	if rc := http.NewResponseController(w); rc != nil {
		_ = rc.SetWriteDeadline(time.Time{})
	}
	name := fmt.Sprintf("forensics_%s_%s_%s.jsonl", sanitizeFilenameSegment(siteID),
		from.In(loc).Format("20060102T1504"), to.In(loc).Format("20060102T1504"))
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")

	// The readings window by window: telemetry_samples is indexed by
	// metric, so one time-ordered query over a day of every key would
	// sort millions of rows at once.
	var (
		rRows interface {
			Next() bool
			Scan(...any) error
			Err() error
			Close()
		}
		winFrom = from
	)
	defer func() {
		if rRows != nil {
			rRows.Close()
		}
	}()
	nextReading := func() (forensicsReading, bool, error) {
		for {
			if rRows != nil {
				if rRows.Next() {
					var x forensicsReading
					return x, true, rRows.Scan(&x.T, &x.Key, &x.Value)
				}
				err := rRows.Err()
				rRows.Close()
				rRows = nil
				if err != nil {
					return forensicsReading{}, false, err
				}
			}
			if !winFrom.Before(to) {
				return forensicsReading{}, false, nil
			}
			winTo := winFrom.Add(forensicsWindow)
			if winTo.After(to) {
				winTo = to
			}
			rows, err := pool.Query(ctx, `SELECT time, metric_key, value FROM telemetry_samples
				WHERE organization_id = $1 AND time >= $2 AND time < $3 ORDER BY time, metric_key`, org, winFrom, winTo)
			if err != nil {
				return forensicsReading{}, false, err
			}
			rRows, winFrom = rows, winTo
		}
	}

	lines, err := writeForensics(w, loc, meta, nextReading,
		func() (forensicsDecision, bool, error) {
			if !dRows.Next() {
				return forensicsDecision{}, false, dRows.Err()
			}
			var x forensicsDecision
			return x, true, dRows.Scan(&x.T, &x.Record)
		},
		func() (forensicsEvent, bool, error) {
			if !eRows.Next() {
				return forensicsEvent{}, false, eRows.Err()
			}
			var x forensicsEvent
			var c []byte
			err := eRows.Scan(&x.T, &x.Severity, &x.Code, &x.Message, &c)
			if len(c) > 0 {
				x.Context = c
			}
			return x, true, err
		})
	h.edge.Log.Info("edge_forensics_export", "site_id", siteID, "from", from, "to", to, "by", meta.By,
		"seconds", lines, "complete", meta.Complete, "err", errString(err))
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
