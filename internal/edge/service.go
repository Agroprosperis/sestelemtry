package edge

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nesh/sestelemetry/internal/registers"
)

const EvManifestRejected = "MANIFEST_REJECTED"

// Local-console override events.
const (
	EvOverrideSet     = "OVERRIDE_SET"
	EvOverrideCleared = "OVERRIDE_CLEARED"
)

// uplinkBacklogThreshold triggers the UPLINK_BACKLOG event (spec §8).
const uplinkBacklogThreshold = 10000

// Service wires the edge modules together: pollers → normalizer →
// black box → shadow engine, plus the uplink/heartbeat/manifest side
// loops. The core loop is single-threaded: readings, events and ticks
// are serialized through one select, so engine state and event
// deduplication need no locking.
//
// The fields here are what every goroutine may touch: set at
// construction, atomics, channels and the locked command table. What
// only the core loop touches is loopState; TestCoreLoopStateStaysInTheCoreLoop
// holds the other goroutines away from it.
type Service struct {
	cfg     *Config
	log     *slog.Logger
	version string
	// clock is the time of the edge's decisions, journal and consoles;
	// a test sets it before anything starts. Timers, the writers' pacing
	// and the times on the wire (EdgeReceivedAt, SentAt, batch IDs) stay
	// on the real clock — TestServiceTimeComesFromItsClock lists them.
	clock func() time.Time

	bb     *Blackbox
	client *UplinkClient

	manifest   atomic.Pointer[Manifest]
	lastPollOK atomic.Int64 // unix seconds of the last successful poll
	// lastCloudOK: unix nanoseconds of the last manifest poll the cloud
	// answered (ems_planner_offgrid.md §2.10 rule 5).
	lastCloudOK atomic.Int64

	// Local-console state (read by the HTTP goroutine, written by the
	// core loop / uplink — hence atomics and sync.Map).
	startedAt     time.Time
	lastTick      atomic.Pointer[Tick]
	lastDecision  atomic.Pointer[Decision]
	lastUplinkOK  atomic.Int64 // unix seconds of the last accepted batch
	devPollOK     sync.Map     // host → unix seconds of its last reading
	override      atomic.Pointer[overrideState]
	lastInverters atomic.Pointer[inverterFleet] // written by the 51xxx poller
	events        chan Event                    // core-loop event channel (console sends too)
	// uplinkNow ships the black box at once: the cloud learns that a new
	// manifest is in force without waiting for the batch interval.
	uplinkNow chan struct{}
	// heartbeatNow sends the health at once: the cloud's block shows the
	// grid back on an incomer, or its going, with the device
	// (ems_offgrid_block_ui.md §7.5), not up to a heartbeat later.
	heartbeatNow chan struct{}

	// Write path (ems_sl_write_cutover.md). The gate is the device flag;
	// the writers read writeCmd and report what they wrote in writeFB.
	gate          *WriteGate
	pin           *pinGate
	console       *consoleGate
	writeCmd      atomic.Pointer[WriteCommand]
	writeFB       sync.Map // register name → WriteFeedback
	writeFaults   chan writeFault
	writeRequests chan writeRequest
	appliedSeq    atomic.Int64

	// One-shot start/stop commands: the console asks the core loop, the
	// core loop hands a job to the logger's writer, the writer reports
	// the logger's answer back.
	cmdMu       sync.Mutex
	cmds        map[string]*CommandStatus
	cmdRequests chan cmdRequest
	cmdResults  chan cmdResult
	cmdJobs     map[DeviceRole]chan oneShotJob
	pvRefusing  atomic.Bool
	essRefusing atomic.Bool
	refFails    atomic.Int32 // the island's 40381 reference refused this many times in a row
	sessView    atomic.Pointer[WriteEquipment]
	// A battery start the logger took in this write session.
	essStartSent atomic.Bool
	// initialHold: the hold after a battery start in force, for the
	// consoles; the controller keeps its own.
	initialHold atomic.Int64
	// bsReads turns on the battery logger's 44361 read: the island's
	// entry, and while the bus is dead or in the island (offgrid §7);
	// bsReadable: its catalog has the register, set before anything
	// starts.
	bsReads    atomic.Bool
	bsReadable bool

	// Encombi read (ems_offgrid_island_generator.md §4): the poller
	// stores its last reading, the core loop takes the power mode, the
	// consoles read the status line.
	lastEncombi atomic.Pointer[encombiReading]
	supplyView  atomic.Pointer[SupplyStatus]

	loopState
}

// loopState is what only the core loop touches, so it takes no locks:
// the engine's and the controller's memory, the write session, the
// island and the power mode. The consoles, the heartbeat, the writers
// and the pollers read what they need through Service's atomics.
type loopState struct {
	// supplyKick: the power mode or the voltage on an incomer changed this
	// tick; the heartbeat goes once the status is published.
	supplyKick bool
	// supplySig: Encombi's inputs and the battery's stop as last seen;
	// supplyKickAt: the last kick.
	supplySig    uint32
	supplySigSet bool
	supplyKickAt time.Time

	norm *Normalizer
	pcc  *pccRegulator // «cover» and «solar» on the PCC (§5.4.1)

	lastManifestID  string
	manifestExpired bool
	// cloudSince: the first tick, the cloud's silence counted from it
	// before any answer; fallbackReserve: rule 5 keeps the reserve.
	cloudSince       time.Time
	fallbackReserve  bool
	eventLastWritten map[string]time.Time
	ctl              *Controller
	sess             writeSession
	tz               *time.Location
	supply           *supplyTracker // nil while encombi is off
	supplyNow        SupplyState
	avail            *Availability // nil while encombi is off
	isl              islandSeq
	deep             deepState // the permission to go below the island floor (offgrid §5.2)

	// resume: a planned update's marker taken at start, writing to come
	// back on by itself within its term; resumeWhy what still keeps it off;
	// resumeSince the first tick it was tried.
	resume      *UpdateMarker
	resumeWhy   string
	resumeSince time.Time
}

// writeRequest is a console action on the write flag, served by the
// core loop so the controller stays single-threaded.
type writeRequest struct {
	action  string // enable | stop | disable | prepare_update (confirm: the version to come)
	by      string
	confirm string
	// pinOK is set by the console handler after the PIN matched; the
	// hash runs there, not in the core loop.
	pinOK bool
	reply chan writeReply
}

type writeReply struct {
	OK            bool                `json:"ok"`
	Error         string              `json:"error,omitempty"`
	Preconditions []WritePrecondition `json:"preconditions,omitempty"`
}

// overrideState is the local emergency override (spec ems_ui_edge_vs
// _cloud §2: локальний UI = стан + логи + emergency override). While
// active the shadow engine ignores the manifest: "fallback_safe" runs
// the self_consumption_safe preset, "monitor" suspends decisions
// entirely. Expires automatically at Until.
type overrideState struct {
	Mode  string    `json:"mode"` // fallback_safe | monitor
	Until time.Time `json:"until"`
}

func (o *overrideState) activeAt(now time.Time) bool {
	return o != nil && o.Mode != "" && now.Before(o.Until)
}

// newService builds the service as Run runs it — the controller, the PCC
// regulator, the core loop's channels, the power mode's tracker — around
// an open black box and write flag. Nothing starts; the tests build it
// this same way. bb and gate may be nil for a service that never writes
// nor journals.
func newService(cfg *Config, log *slog.Logger, version string, bb *Blackbox, gate *WriteGate) *Service {
	s := &Service{
		cfg:           cfg,
		log:           log,
		version:       version,
		clock:         time.Now,
		bb:            bb,
		startedAt:     time.Now(),
		gate:          gate,
		pin:           &pinGate{path: cfg.Control.Write.PinPath},
		console:       &consoleGate{path: cfg.LocalUI.PasswordPath},
		events:        make(chan Event, 128),
		writeFaults:   make(chan writeFault, 8),
		writeRequests: make(chan writeRequest),
		cmds:          map[string]*CommandStatus{},
		cmdRequests:   make(chan cmdRequest),
		cmdResults:    make(chan cmdResult, 16),
		cmdJobs:       map[DeviceRole]chan oneShotJob{},
		uplinkNow:     make(chan struct{}, 1),
		heartbeatNow:  make(chan struct{}, 1),
		loopState: loopState{
			norm:             NewNormalizer(cfg),
			pcc:              newPCCRegulator(cfg.Control),
			eventLastWritten: map[string]time.Time{},
			ctl:              NewController(cfg.Control.Write).WithOffgrid(cfg.Offgrid).WithGridHold(cfg.Encombi.GridHold),
		},
	}
	for _, dev := range cfg.SmartLogger.Devices {
		s.cmdJobs[dev.Role] = make(chan oneShotJob, 4)
	}
	if cfg.Uplink.Enabled {
		s.client = NewUplinkClient(cfg.Uplink)
	}
	if cfg.Encombi.Enabled {
		s.supply = newSupplyTracker(cfg.Encombi.Debounce)
	}
	s.initialHold.Store(int64(cfg.Control.Write.InitialHold))
	if cs, err := loadConsoleSettings(consoleSettingsPath(cfg)); err != nil {
		if log != nil {
			log.Warn("edge_console_settings", "err", err)
		}
	} else if cs.InitialHoldMin > 0 {
		d := time.Duration(cs.InitialHoldMin) * time.Minute
		s.ctl.SetInitialHold(d)
		s.initialHold.Store(int64(d))
	}
	return s
}

// now is the service's clock; a Service built past newService reads the
// real one.
func (s *Service) now() time.Time {
	if s.clock == nil {
		return time.Now()
	}
	return s.clock()
}

// Run starts the edge service and blocks until ctx is cancelled.
func Run(ctx context.Context, cfg *Config, log *slog.Logger, version string) error {
	readsByDevice, err := resolveDeviceEntries(cfg)
	if err != nil {
		return err
	}

	bb, err := OpenBlackbox(cfg.Blackbox, cfg.SiteID)
	if err != nil {
		return err
	}
	defer bb.Close()

	// The write flag always comes up off (WriteGate).
	gate, gateEv, err := OpenWriteGate(cfg.Control.Write.StatePath, time.Now())
	if err != nil {
		return err
	}

	s := newService(cfg, log, version, bb, gate)
	s.openResume(ctx, gateEv, s.now())
	if gateEv != nil {
		s.writeEventDeduped(ctx, *gateEv)
	}
	s.seedSupply(ctx)

	// A cached manifest survives reboots and cloud outages: the engine
	// keeps following it until valid_until, then falls back.
	if m, err := loadManifestCache(cfg.Manifest.CachePath, cfg.SiteID); err != nil {
		log.Warn("edge_manifest_cache", "err", err)
	} else if m != nil {
		s.manifest.Store(m)
		s.appliedSeq.Store(m.ManifestSeq)
		log.Info("edge_manifest_cache_loaded", "manifest_id", m.ManifestID, "valid_until", m.ValidUntil)
	}

	readings := make(chan reading, 16)
	events := s.events

	var wg sync.WaitGroup
	for _, dev := range cfg.SmartLogger.Devices {
		dev := dev
		reads := readsByDevice[dev.Role]
		if len(reads.entry) > 0 {
			reads.entryOn = s.bsReads.Load
			s.bsReadable = true
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			runDevicePoller(ctx, log, dev, cfg.SmartLogger.PollInterval, reads, readings, events)
		}()
	}
	if s.client != nil {
		wg.Add(1)
		go func() { defer wg.Done(); s.runUplink(ctx, events) }()
		wg.Add(1)
		go func() { defer wg.Done(); s.runHeartbeat(ctx) }()
		wg.Add(1)
		go func() { defer wg.Done(); s.runManifestFetcher(ctx, events) }()
	}
	wg.Add(1)
	go func() { defer wg.Done(); s.runMaintenance(ctx) }()
	if len(cfg.Diagnostics.Inverters.DeviceAddresses) > 0 {
		wg.Add(1)
		go func() { defer wg.Done(); s.runInverterPoller(ctx, events) }()
	}
	if cfg.Encombi.Enabled {
		wg.Add(1)
		go func() { defer wg.Done(); s.runEncombiPoller(ctx) }()
	}
	if cfg.LocalUI.On() {
		wg.Add(1)
		go func() { defer wg.Done(); s.runLocalUI(ctx) }()
	}
	// One writer per logger; idle and unconnected while the flag is off.
	for _, dev := range cfg.SmartLogger.Devices {
		dev := dev
		every := cfg.Control.Write.ESSInterval
		switch dev.Role {
		case RolePV:
			every = cfg.Control.Write.PVInterval
		case RoleAll:
			every = min(cfg.Control.Write.PVInterval, cfg.Control.Write.ESSInterval)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.runWriter(ctx, dev, regsFor(dev.Role), every, dialModbus, s.cmdJobs[dev.Role])
		}()
	}

	log.Info("edge_start",
		"site_id", cfg.SiteID, "edge_id", cfg.Edge.EdgeID,
		"topology", string(cfg.SmartLogger.Topology),
		"mode", string(cfg.Control.Mode), "preset", cfg.Control.Preset,
		"uplink", cfg.Uplink.Enabled, "version", version)

	t := time.NewTicker(cfg.Control.Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			wg.Wait()
			log.Info("edge_stop")
			return nil
		case r := <-readings:
			s.norm.Observe(r)
			s.lastPollOK.Store(r.at.Unix())
			s.devPollOK.Store(r.host, r.at.Unix())
		case ev := <-events:
			s.writeEventDeduped(ctx, ev)
		case f := <-s.writeFaults:
			s.onWriteFault(ctx, f)
		case req := <-s.writeRequests:
			req.reply <- s.onWriteRequest(ctx, s.now().UTC(), req)
		case req := <-s.cmdRequests:
			req.reply <- s.onCommandRequest(ctx, s.now().UTC(), req)
		case res := <-s.cmdResults:
			s.onCommandResult(ctx, res)
		case now := <-t.C:
			s.onTick(ctx, now.UTC())
		}
	}
}

// alarmWordKeys drops alarm words 7 and 8 for a firmware with the older
// six-word map.
func alarmWordKeys(keys []string, words int) []string {
	if words != 6 {
		return keys
	}
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		if k != "sl_alarm_7" && k != "sl_alarm_8" {
			out = append(out, k)
		}
	}
	return out
}

// resolveDeviceEntries loads the register catalog and computes each
// device's required whitelist plus the optional/slow/meter sets.
func resolveDeviceEntries(cfg *Config) (map[DeviceRole]deviceReads, error) {
	cat, err := registers.Load(cfg.RegisterCatalog)
	if err != nil {
		return nil, fmt.Errorf("edge: register catalog: %w", err)
	}
	resolved, err := cat.Resolve(0)
	if err != nil {
		return nil, err
	}
	out := map[DeviceRole]deviceReads{}
	for _, dev := range cfg.SmartLogger.Devices {
		keys := dev.MetricKeys
		if len(keys) == 0 {
			keys = DefaultMetricKeys(dev.Role)
		}
		required, err := registers.Subset(resolved, keys)
		if err != nil {
			return nil, fmt.Errorf("edge: device %s (%s): %w", dev.Host, dev.Role, err)
		}
		optional, err := registers.Subset(resolved, alarmWordKeys(DefaultOptionalMetricKeys(dev.Role), cfg.SmartLogger.AlarmWords))
		if err != nil {
			return nil, fmt.Errorf("edge: device %s (%s) optional: %w", dev.Host, dev.Role, err)
		}
		slow, err := registers.Subset(resolved, DefaultSlowMetricKeys(dev.Role))
		if err != nil {
			return nil, fmt.Errorf("edge: device %s (%s) slow: %w", dev.Host, dev.Role, err)
		}
		var meter []registers.ResolvedEntry
		if dev.Meter != nil {
			meter, err = registers.Subset(resolved, MeterMetricKeys)
			if err != nil {
				return nil, fmt.Errorf("edge: device %s (%s) meter: %w", dev.Host, dev.Role, err)
			}
		}
		reads := deviceReads{
			required: required,
			optional: subtractEntries(optional, required),
			slow:     subtractEntries(slow, required),
			meter:    meter,
		}
		// 44361 for order Б: a device catalog without it keeps order А
		// working; «Пуск острова» by order Б then says why not.
		if dev.Role == RoleESS || dev.Role == RoleAll {
			reads.entry, _ = registers.Subset(resolved, []string{keyBlackStartStatus})
		}
		out[dev.Role] = reads
	}
	return out, nil
}

func subtractEntries(entries, already []registers.ResolvedEntry) []registers.ResolvedEntry {
	seen := make(map[string]bool, len(already))
	for _, e := range already {
		seen[e.MetricKey] = true
	}
	out := make([]registers.ResolvedEntry, 0, len(entries))
	for _, e := range entries {
		if !seen[e.MetricKey] {
			out = append(out, e)
		}
	}
	return out
}

// onTick is the 1 s heart of the edge: normalize → black box → shadow.
func (s *Service) onTick(ctx context.Context, now time.Time) {
	tick := s.norm.BuildTick(now)
	s.observeSupply(ctx, now, &tick)
	s.lastTick.Store(&tick)
	s.tryResume(ctx, now)
	if err := s.bb.WriteTick(ctx, tick); err != nil {
		s.log.Error("edge_blackbox_tick", "err", err)
	}

	cur := s.manifest.Load()
	if cur != nil && cur.ManifestID != s.lastManifestID {
		s.lastManifestID = cur.ManifestID
		s.manifestExpired = false
		s.writeEventDeduped(ctx, Event{
			TS: now, Severity: SevInfo, Code: EvManifestApplied,
			Message: "manifest applied: " + cur.ManifestID,
			Context: map[string]any{
				"manifest_id": cur.ManifestID, "valid_until": cur.ValidUntil,
				"manifest_seq": cur.ManifestSeq, "manual_commands": len(cur.ManualCommands),
			},
		})
		select {
		case s.uplinkNow <- struct{}{}:
		default:
		}
	}
	if cur != nil && !cur.ActiveAt(now) && !s.manifestExpired {
		s.manifestExpired = true
		s.writeEventDeduped(ctx, Event{
			TS: now, Severity: SevWarning, Code: EvManifestExpired,
			Message: fmt.Sprintf("manifest %s expired — falling back to %s", cur.ManifestID, FallbackPreset),
			Context: map[string]any{"manifest_id": cur.ManifestID},
		})
	}

	// Local emergency override (set from the on-device console). It
	// expires on its own; the transition back to the manifest is logged
	// once.
	ov := s.override.Load()
	if ov != nil && !ov.activeAt(now) {
		s.override.Store(nil)
		ov = nil
		s.writeEventDeduped(ctx, Event{
			TS: now, Severity: SevInfo, Code: EvOverrideCleared,
			Message: "local override expired — back to manifest",
		})
	}

	if s.cfg.Control.Mode != ModeShadow || (ov.activeAt(now) && ov.Mode == "monitor") {
		// Telemetry only, no decisions. Writing never starts in monitor
		// mode; should the console's monitor override land while it is
		// on, the battery is held at 0.
		if s.gate.Enabled() {
			hold := Decision{TS: now, Mode: s.cfg.Control.Mode, ReasonCode: "monitor_hold", Rationale: "монітор — УЗЕ 0"}
			s.stepWrite(ctx, now, tick, &hold)
		} else {
			s.stepWrite(ctx, now, tick, nil)
		}
		s.publishSupply(tick)
		return
	}
	effective := cur
	if ov.activeAt(now) && ov.Mode == "fallback_safe" {
		// A synthetic expired manifest routes resolveParams onto the
		// standard fallback path: self_consumption_safe with site
		// limits intact — exactly the emergency behaviour.
		effective = &Manifest{
			ManifestID: "local-override",
			SiteID:     s.cfg.SiteID,
			Mode:       ModeShadow,
			ValidUntil: now.Add(-time.Second),
		}
	}
	decision, evs := decideLive(tick, effective, s.cfg, s.pcc, s.cloudSilent(now))
	if ov.activeAt(now) {
		decision.PlanSource = "override"
	}
	s.journalFallback(ctx, now, decision)
	s.stepWrite(ctx, now, tick, &decision)
	decision.Supply = s.publishSupply(tick)
	offgridHoldWords(&decision)
	s.lastDecision.Store(&decision)
	if err := s.bb.WriteDecision(ctx, decision); err != nil {
		s.log.Error("edge_blackbox_decision", "err", err)
	}
	for _, ev := range evs {
		s.writeEventDeduped(ctx, ev)
	}
}

// cloudSilent is how long the cloud has not answered a manifest poll;
// before any answer, since the first tick.
func (s *Service) cloudSilent(now time.Time) time.Duration {
	if s.cloudSince.IsZero() {
		s.cloudSince = now
	}
	seen := s.cloudSince
	if v := s.lastCloudOK.Load(); v > 0 && time.Unix(0, v).After(seen) {
		seen = time.Unix(0, v)
	}
	return now.Sub(seen)
}

// EvPlanFallbackReserve / EvPlanFallbackEnd journal ems_planner_offgrid.md
// §2.10 rule 5: no plan, the reserve kept; the plan back in charge.
const (
	EvPlanFallbackReserve = "PLAN_FALLBACK_RESERVE"
	EvPlanFallbackEnd     = "PLAN_FALLBACK_END"
)

// journalFallback writes rule 5's start, with why, and its end.
func (s *Service) journalFallback(ctx context.Context, now time.Time, d Decision) {
	on := d.PlanSource == PlanSourceFallbackReserve
	if on == s.fallbackReserve {
		return
	}
	s.fallbackReserve = on
	if on {
		s.writeEventDeduped(ctx, Event{TS: now, Severity: SevWarning, Code: EvPlanFallbackReserve,
			Message: fmt.Sprintf("плану немає — тримаю резерв %.0f %% (%s)", s.cfg.Control.PlanFallbackTargetPct, d.FallbackWhy),
			Context: map[string]any{"why": d.FallbackWhy}})
		return
	}
	s.writeEventDeduped(ctx, Event{TS: now, Severity: SevInfo, Code: EvPlanFallbackEnd,
		Message: "план знову є — керування за планом"})
}

// siteLoc is the site's clock for the journal and the consoles, from
// the start: before writing ever goes on, too. The config's timezone is
// validated on load; UTC only for a Service built without one.
func (s *Service) siteLoc() *time.Location {
	if s.tz == nil {
		s.tz = time.UTC
		if loc, err := time.LoadLocation(s.cfg.Timezone); err == nil {
			s.tz = loc
		}
	}
	return s.tz
}

// writeEventDeduped drops repeats of the same (code, message) within
// 5 minutes so a persistent condition (e.g. SOC at the floor for an
// hour) yields one event, not 3600.
func (s *Service) writeEventDeduped(ctx context.Context, ev Event) {
	key := ev.Code + "|" + ev.Message
	if last, ok := s.eventLastWritten[key]; ok && ev.TS.Sub(last) < eventRepeatWindow(ev.Code) {
		return
	}
	s.eventLastWritten[key] = ev.TS
	if err := s.bb.WriteEvent(ctx, ev); err != nil {
		s.log.Error("edge_blackbox_event", "err", err)
	}
	s.log.Info("edge_event", "code", ev.Code, "severity", ev.Severity, "msg", ev.Message)
}

// eventRepeatWindow is how long the same event is not written again
// (offgrid §4.6 п. 3). A person's action, the logger's answer to it and
// a change of the power mode or the switch are written every time; a
// refused action at most every 10 s; an alarm or warning that repeats
// while its cause lasts, every 5 minutes.
func eventRepeatWindow(code string) time.Duration {
	switch code {
	case EvCmdSent, EvCmdRefused, EvCmdNoResponse, EvCmdConfirmed, EvCmdNotConfirmed,
		EvWriteEnabled, EvWriteDisabled, EvWriteDenied, EvWriteStop, EvOverrideSet, EvOverrideCleared,
		EvIslandStart, EvIslandStep, EvIslandFailed, EvIslandUp, EvIslandExit, EvIslandDone,
		EvSupplyMode, EvCabinetSwitch:
		return 0
	case EvWriteEnableRefused, EvCommandRefused:
		return 10 * time.Second
	}
	return 5 * time.Minute
}

// runUplink ships pending black-box rows to the cloud on the batch
// interval, honouring the spec priority events → control_decisions →
// telemetry and the [10,30,60,300]s retry ladder.
func (s *Service) runUplink(ctx context.Context, events chan<- Event) {
	t := time.NewTicker(s.cfg.Uplink.BatchInterval)
	defer t.Stop()
	failures := 0
	var blockedUntil time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.uplinkNow:
		}
		if time.Now().Before(blockedUntil) {
			continue
		}
		sentAny, err := s.sendOneBatch(ctx)
		if err != nil {
			failures++
			blockedUntil = time.Now().Add(backoffFor(failures))
			s.log.Warn("edge_uplink", "err", err, "failures", failures)
			if failures == pollFailThreshold {
				emitEvent(ctx, events, Event{
					TS: s.now().UTC(), Severity: SevWarning, Code: EvUplinkOffline,
					Message: "uplink failing: " + err.Error(),
				})
			}
			continue
		}
		failures = 0
		blockedUntil = time.Time{}
		if !sentAny {
			continue
		}
		if pending, err := s.bb.PendingCount(ctx); err == nil && pending > uplinkBacklogThreshold {
			emitEvent(ctx, events, Event{
				TS: s.now().UTC(), Severity: SevInfo, Code: EvUplinkBacklog,
				Message: fmt.Sprintf("uplink backlog: %d pending rows", pending),
			})
		}
	}
}

// sendOneBatch builds and sends a single batch. Returns whether
// anything was pending.
func (s *Service) sendOneBatch(ctx context.Context) (bool, error) {
	capacity := s.cfg.Uplink.BatchMaxRecords

	evs, err := s.bb.PendingEvents(ctx, capacity)
	if err != nil {
		return false, err
	}
	capacity -= len(evs.IDs)

	var decs Pending
	if capacity > 0 {
		if decs, err = s.bb.PendingDecisions(ctx, capacity); err != nil {
			return false, err
		}
		capacity -= len(decs.IDs)
	}

	var ticks Pending
	if capacity > 0 {
		if ticks, err = s.bb.PendingTicks(ctx, capacity); err != nil {
			return false, err
		}
	}

	total := len(evs.IDs) + len(decs.IDs) + len(ticks.IDs)
	if total == 0 {
		return false, nil
	}

	req := BatchRequest{
		BatchID:        newBatchID(),
		SiteID:         s.cfg.SiteID,
		EdgeID:         s.cfg.Edge.EdgeID,
		SentAt:         time.Now().UTC(),
		Records:        ticks.Docs,
		ControlRecords: decs.Docs,
		Events:         evs.Docs,
	}
	if _, err := s.client.SendBatch(ctx, req); err != nil {
		return true, err
	}

	if err := s.bb.MarkUploaded(ctx, "events", evs.IDs); err != nil {
		return true, err
	}
	if err := s.bb.MarkUploaded(ctx, "control_decisions", decs.IDs); err != nil {
		return true, err
	}
	if err := s.bb.MarkUploaded(ctx, "telemetry_raw", ticks.IDs); err != nil {
		return true, err
	}
	s.lastUplinkOK.Store(s.now().Unix())
	s.log.Info("edge_uplink_ok", "events", len(evs.IDs), "decisions", len(decs.IDs), "ticks", len(ticks.IDs))
	return true, nil
}

func (s *Service) runHeartbeat(ctx context.Context) {
	t := time.NewTicker(s.cfg.Uplink.HeartbeatInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.heartbeatNow:
		}
		pending, err := s.bb.PendingCount(ctx)
		if err != nil {
			s.log.Error("edge_heartbeat_pending", "err", err)
			continue
		}
		hb := Heartbeat{
			SiteID:          s.cfg.SiteID,
			EdgeID:          s.cfg.Edge.EdgeID,
			Status:          "online",
			BufferPending:   pending,
			FirmwareVersion: s.version,
		}
		if unix := s.lastPollOK.Load(); unix > 0 {
			ts := time.Unix(unix, 0).UTC()
			hb.LastSLPollOK = &ts
		}
		if raw, err := json.Marshal(s.buildHealth(s.now().UTC())); err == nil {
			hb.Health = raw
		}
		if err := s.client.SendHeartbeat(ctx, hb); err != nil {
			s.log.Warn("edge_heartbeat", "err", err)
		}
	}
}

// runManifestFetcher polls the cloud for a newer manifest, validates
// the MVP gate and atomically persists + swaps it on change.
func (s *Service) runManifestFetcher(ctx context.Context, events chan<- Event) {
	t := time.NewTicker(s.cfg.Manifest.PollInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		cur := s.manifest.Load()
		m, err := s.client.FetchManifest(ctx, s.cfg.SiteID, manifestETag(cur))
		if err != nil {
			s.log.Warn("edge_manifest_fetch", "err", err)
			continue
		}
		s.lastCloudOK.Store(s.now().UnixNano())
		if m == nil || sameManifest(m, cur) {
			continue
		}
		err = m.ValidateForEdge(s.cfg.SiteID)
		if err == nil {
			err = m.AcceptAfter(s.appliedSeq.Load(), s.gate.Enabled())
		}
		if err != nil {
			emitEvent(ctx, events, Event{
				TS: s.now().UTC(), Severity: SevWarning, Code: EvManifestRejected,
				Message: err.Error(),
				Context: map[string]any{"manifest_id": m.ManifestID, "manifest_seq": m.ManifestSeq},
			})
			continue
		}
		if err := saveManifestCache(s.cfg.Manifest.CachePath, m); err != nil {
			s.log.Error("edge_manifest_cache_write", "err", err)
		}
		if m.ManifestSeq > 0 {
			s.appliedSeq.Store(m.ManifestSeq)
		}
		s.manifest.Store(m)
		s.log.Info("edge_manifest_new", "manifest_id", m.ManifestID, "manifest_seq", m.ManifestSeq, "valid_until", m.ValidUntil)
	}
}

// manifestETag is the fetcher's If-None-Match. A manifest without a
// number came from an older build's cache, which dropped the fields it
// did not know (manifest_seq, export_cap_kw, manual_commands), or from
// a cloud that does not number: it is fetched in full instead.
func manifestETag(cur *Manifest) string {
	if cur == nil || cur.ManifestSeq == 0 {
		return ""
	}
	return cur.ManifestID
}

// sameManifest reports that m is the manifest already applied.
func sameManifest(m, cur *Manifest) bool {
	return cur != nil && m.ManifestID == cur.ManifestID && m.ManifestSeq == cur.ManifestSeq
}

func (s *Service) runMaintenance(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			if err := s.bb.Maintain(ctx, now.UTC()); err != nil {
				s.log.Error("edge_blackbox_maintain", "err", err)
			}
		}
	}
}

func loadManifestCache(path, siteID string) (*Manifest, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("manifest cache corrupt: %w", err)
	}
	if err := m.ValidateForEdge(siteID); err != nil {
		return nil, err
	}
	return &m, nil
}

// saveManifestCache writes atomically (tmp + rename) so a power cut
// mid-write never leaves a truncated active manifest.
func saveManifestCache(path string, m *Manifest) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
