package edge

// The whole service, as the device runs it (docs/reports/
// edge_refactoring_plan_2026-11.md, stage 0.5): Run with its pollers,
// writers, uplink, manifest fetcher and console, against Modbus TCP
// loggers and an Encombi served on localhost and a cloud on httptest.
// Under -race in CI.

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nesh/sestelemetry/internal/registers"
)

// modbusServer is a Modbus TCP device on localhost: holding and input
// registers of one unit, FC3/4/6/16, a refusal (exception 4) of writes
// to the registers in refuse.
type modbusServer struct {
	t  *testing.T
	ln net.Listener

	mu      sync.Mutex
	holding map[uint16]uint16
	input   map[uint16]uint16
	refuse  map[uint16]bool
	writes  []modbusWrite
}

type modbusWrite struct {
	at   time.Time
	addr uint16
	vals []uint16
}

func newModbusServer(t *testing.T) *modbusServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	m := &modbusServer{t: t, ln: ln, holding: map[uint16]uint16{}, input: map[uint16]uint16{}, refuse: map[uint16]bool{}}
	t.Cleanup(func() { _ = ln.Close() })
	go m.serve()
	return m
}

func (m *modbusServer) port() int { return m.ln.Addr().(*net.TCPAddr).Port }

func (m *modbusServer) serve() {
	for {
		c, err := m.ln.Accept()
		if err != nil {
			return
		}
		go m.conn(c)
	}
}

func (m *modbusServer) conn(c net.Conn) {
	defer c.Close()
	head := make([]byte, 7)
	for {
		if _, err := io.ReadFull(c, head); err != nil {
			return
		}
		n := int(binary.BigEndian.Uint16(head[4:6])) - 1
		if n <= 0 || n > 260 {
			return
		}
		pdu := make([]byte, n)
		if _, err := io.ReadFull(c, pdu); err != nil {
			return
		}
		resp := m.answer(pdu)
		out := make([]byte, 7, 7+len(resp))
		copy(out, head[:4])
		binary.BigEndian.PutUint16(out[4:6], uint16(len(resp)+1))
		out[6] = head[6]
		if _, err := c.Write(append(out, resp...)); err != nil {
			return
		}
	}
}

func (m *modbusServer) answer(pdu []byte) []byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	fc := pdu[0]
	u16 := func(i int) uint16 { return binary.BigEndian.Uint16(pdu[i:]) }
	switch fc {
	case 3, 4:
		regs := m.holding
		if fc == 4 {
			regs = m.input
		}
		start, qty := u16(1), u16(3)
		out := []byte{fc, byte(2 * qty)}
		for i := uint16(0); i < qty; i++ {
			out = binary.BigEndian.AppendUint16(out, regs[start+i])
		}
		return out
	case 6:
		addr, v := u16(1), u16(3)
		if m.refuse[addr] {
			return []byte{fc | 0x80, 4}
		}
		m.holding[addr] = v
		m.writes = append(m.writes, modbusWrite{time.Now(), addr, []uint16{v}})
		return pdu[:5]
	case 16:
		start, qty := u16(1), u16(3)
		if m.refuse[start] {
			return []byte{fc | 0x80, 4}
		}
		vals := make([]uint16, qty)
		for i := range vals {
			vals[i] = u16(6 + 2*i)
			m.holding[start+uint16(i)] = vals[i]
		}
		m.writes = append(m.writes, modbusWrite{time.Now(), start, vals})
		return pdu[:5]
	}
	return []byte{fc | 0x80, 1}
}

func (m *modbusServer) refuseWrites(addr uint16) {
	m.mu.Lock()
	m.refuse[addr] = true
	m.mu.Unlock()
}

func (m *modbusServer) writesTo(addr uint16, since time.Time) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, w := range m.writes {
		if w.addr == addr && !w.at.Before(since) {
			n++
		}
	}
	return n
}

// catalog resolves the shipped register map once per test.
func catalog(t *testing.T) map[string]registers.ResolvedEntry {
	t.Helper()
	cat, err := registers.Load("../../registers/huawei_smartlogger.yaml")
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := cat.Resolve(0)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]registers.ResolvedEntry{}
	for _, e := range resolved {
		out[e.MetricKey] = e
	}
	return out
}

// set puts value into the registers of key, scaled as the catalog reads it.
func (m *modbusServer) set(cat map[string]registers.ResolvedEntry, values map[string]float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, v := range values {
		e, ok := cat[key]
		if !ok {
			m.t.Fatalf("no %s in the catalog", key)
		}
		raw := int64(math.Round((v - e.Offset) / e.Gain))
		switch e.WordCount {
		case 1:
			m.holding[e.PDUStart] = uint16(raw)
		case 2:
			m.holding[e.PDUStart], m.holding[e.PDUStart+1] = uint16(uint32(raw)>>16), uint16(raw)
		default:
			m.t.Fatalf("%s: %d words", key, e.WordCount)
		}
	}
}

// The loggers as at ze's hand-over: the battery stopped and in PQ, the
// grid at 228 V, remote control (40737 = 4), no alarm.
var (
	pvLoggerValues = map[string]float64{
		"active_pv_power_kw": 100, "load_power_kw": 300, "grid_connected_active_power_kw": 200, "pv_rated_kw": 600,
		"active_power_control_mode": 4, "grid_line_voltage_ab_v": 400, "grid_line_voltage_bc_v": 400, "grid_line_voltage_ca_v": 400,
	}
	essLoggerValues = map[string]float64{
		"active_ess_power_kw": 0, "soc_percent": 50, "ess_charge_max_kw": 800, "ess_discharge_max_kw": 800,
		"pcs_shutdown": 1, "pcs_in_operation": 0, "pcs_working_mode": 0, "active_power_control_mode": 4,
		"grid_line_voltage_ab_v": 400, "grid_line_voltage_bc_v": 400, "grid_line_voltage_ca_v": 400,
	}
)

// encombiServer answers the IoT2050's Encombi read: the grid on both
// incomers, the switch in PQ, the bus at 228 V.
func encombiServer(t *testing.T) *modbusServer {
	m := newModbusServer(t)
	m.input[encombiAliveAddr] = 1
	m.input[encombiDIAddr] = bitsGridPQ
	for i := 0; i < 3; i++ {
		m.input[uint16(39+2*i)] = 2280
	}
	return m
}

// cloud is the sestelemetry API as the edge sees it.
type cloud struct {
	mu         sync.Mutex
	manifest   *Manifest
	batches    []BatchRequest
	heartbeats int
}

func (c *cloud) serve(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch r.URL.Path {
	case "/api/v1/edge/batch":
		var b BatchRequest
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		c.batches = append(c.batches, b)
		_ = json.NewEncoder(w).Encode(BatchResponse{})
	case "/api/v1/edge/heartbeat":
		c.heartbeats++
	case "/api/v1/edge/manifest":
		if c.manifest == nil {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("If-None-Match") == `"`+c.manifest.ManifestID+`"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_ = json.NewEncoder(w).Encode(c.manifest)
	default:
		http.NotFound(w, r)
	}
}

func (c *cloud) serveManifest(m *Manifest) {
	c.mu.Lock()
	c.manifest = m
	c.mu.Unlock()
}

// events are the event messages delivered so far, by code.
func (c *cloud) events() map[string][]string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[string][]string{}
	for _, b := range c.batches {
		for _, raw := range b.Events {
			var ev Event
			if json.Unmarshal(raw, &ev) == nil {
				out[ev.Code] = append(out[ev.Code], ev.Message)
			}
		}
	}
	return out
}

func (c *cloud) delivered() (ticks, decisions int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, b := range c.batches {
		ticks += len(b.Records)
		decisions += len(b.ControlRecords)
	}
	return ticks, decisions
}

func manifestAt(id string, seq int64) *Manifest {
	now := time.Now().UTC()
	return &Manifest{
		ManifestID: id, SiteID: "ze", Mode: ModeShadow, Preset: PresetSelfConsumption, ManifestSeq: seq,
		ValidFrom: now.Add(-time.Hour), ValidUntil: now.Add(time.Hour),
		GridLimits: ManifestGridLimits{ImportLimitKw: 1700, TargetImportKw: 1600, ExportCapKw: 850},
	}
}

// device is the IoT2050 under test.
type device struct {
	t       *testing.T
	cfg     *Config
	cloud   *cloud
	console string
	stop    func()
	done    chan error
}

const (
	testConsolePass = "console pass 1"
	testWritePin    = "246813"
)

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// startDevice runs the service with loggers at the given ports, the
// cloud and the console; tune adjusts the config before the start.
func startDevice(t *testing.T, topology Topology, loggers map[DeviceRole]*modbusServer, enc *modbusServer, tune func(*Config)) *device {
	t.Helper()
	dir := t.TempDir()
	cl := &cloud{}
	srv := httptest.NewServer(http.HandlerFunc(cl.serve))
	t.Cleanup(srv.Close)
	t.Setenv("EDGE_TEST_TOKEN", "token")
	local := fmt.Sprintf("127.0.0.1:%d", freePort(t))
	on := true
	cfg := &Config{
		SiteID: "ze", Timezone: "Europe/Kyiv", RegisterCatalog: "../../registers/huawei_smartlogger.yaml",
		SmartLogger: SmartLogger{Topology: topology, PollInterval: 200 * time.Millisecond},
		Edge:        EdgeIdentity{EdgeID: "iot2050-ze-test"},
		Blackbox:    BlackboxConfig{Enabled: true, DBPath: filepath.Join(dir, "bb.db"), RetentionDays: 1, DiskCriticalPct: 99},
		Uplink: UplinkConfig{Enabled: true, BaseURL: srv.URL, BatchInterval: 300 * time.Millisecond, HeartbeatInterval: 300 * time.Millisecond,
			HTTPTimeout: 2 * time.Second, SiteTokenEnv: "EDGE_TEST_TOKEN"},
		Manifest: ManifestConfig{PollInterval: 200 * time.Millisecond, CachePath: filepath.Join(dir, "manifest", "active_manifest.json")},
		Control:  ControlConfig{Mode: ModeShadow, Preset: PresetSelfConsumption, Interval: 200 * time.Millisecond},
		Limits:   Limits{Grid: GridLimits{ImportLimitKw: 1700, TargetImportKw: 1600}, Bess: BessLimits{SocMinEconomicPct: 20, SocMaxEconomicPct: 90}},
		LocalUI:  LocalUIConfig{Enabled: &on, Listen: local},
		Encombi:  EncombiConfig{Enabled: true, Host: "127.0.0.1", Port: enc.port(), PollInterval: 200 * time.Millisecond},
	}
	for _, role := range []DeviceRole{RolePV, RoleESS, RoleAll} {
		if m, ok := loggers[role]; ok {
			cfg.SmartLogger.Devices = append(cfg.SmartLogger.Devices, Device{Role: role, Host: "127.0.0.1", Port: m.port(),
				ConnectTimeout: time.Second, RequestTimeout: time.Second})
		}
	}
	cfg.applyDefaults()
	if tune != nil {
		tune(cfg)
	}
	if err := cfg.validate(); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{cfg.Control.Write.PinPath, cfg.LocalUI.PasswordPath} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := SetWritePin(cfg.Control.Write.PinPath, testWritePin, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := SetConsolePassword(cfg.LocalUI.PasswordPath, "operator", testConsolePass, time.Now()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	d := &device{t: t, cfg: cfg, cloud: cl, console: "http://" + local, stop: cancel, done: make(chan error, 1)}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	go func() { d.done <- Run(ctx, cfg, log, "test") }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-d.done:
		case <-time.After(10 * time.Second):
			t.Error("Run did not stop within 10 s")
		}
	})
	return d
}

// waitFor polls cond every 100 ms until it holds or the time is out.
func (d *device) waitFor(what string, within time.Duration, cond func() bool) {
	d.t.Helper()
	deadline := time.Now().Add(within)
	for !cond() {
		if time.Now().After(deadline) {
			d.t.Fatalf("no %s within %s", what, within)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// call is one console request with the device login.
func (d *device) call(method, path string, body any) (int, []byte) {
	d.t.Helper()
	var rd io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rd = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, d.console+path, rd)
	req.SetBasicAuth("operator", testConsolePass)
	req.Header.Set(consoleCSRFHeader, "fetch")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, []byte(err.Error())
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, raw
}

func (d *device) writeState() (enabled bool, state string, seq int64) {
	d.t.Helper()
	code, raw := d.call(http.MethodGet, "/api/write", nil)
	if code != http.StatusOK {
		return false, fmt.Sprintf("HTTP %d %s", code, raw), 0
	}
	var w struct {
		Write WriteHealth `json:"write"`
	}
	_ = json.Unmarshal(raw, &w)
	return w.Write.Enabled, string(w.Write.State), w.Write.AppliedManifestSeq
}

// enable turns writing on from the console once every precondition holds.
func (d *device) enable() {
	d.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		code, raw := d.call(http.MethodPost, "/api/write", map[string]string{"action": "enable", "confirm": "ze", "pin": testWritePin})
		if code == http.StatusOK {
			return
		}
		if time.Now().After(deadline) {
			d.t.Fatalf("writing not on within 15 s: HTTP %d %s", code, raw)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func dualLoggers(t *testing.T) (map[DeviceRole]*modbusServer, map[string]registers.ResolvedEntry) {
	cat := catalog(t)
	pv, ess := newModbusServer(t), newModbusServer(t)
	pv.set(cat, pvLoggerValues)
	ess.set(cat, essLoggerValues)
	return map[DeviceRole]*modbusServer{RolePV: pv, RoleESS: ess}, cat
}

// Run on two loggers: it polls, ticks and decides, ships all three
// streams and the heartbeat; it takes the cloud's manifest and refuses
// an older one; it ignores a cached manifest of another site.
func TestRunShipsTicksAndKeepsTheNewerManifest(t *testing.T) {
	loggers, _ := dualLoggers(t)
	d := startDevice(t, TopologyDual, loggers, encombiServer(t), func(cfg *Config) {
		raw, _ := json.Marshal(&Manifest{ManifestID: "cached-other-site", SiteID: "other", Mode: ModeShadow, ManifestSeq: 9,
			ValidUntil: time.Now().Add(time.Hour)})
		if err := os.MkdirAll(filepath.Dir(cfg.Manifest.CachePath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cfg.Manifest.CachePath, raw, 0o644); err != nil {
			t.Fatal(err)
		}
	})
	d.cloud.serveManifest(manifestAt("ze-5", 5))
	d.waitFor("the manifest applied", 10*time.Second, func() bool {
		for _, m := range d.cloud.events()[EvManifestApplied] {
			if strings.Contains(m, "ze-5") {
				return true
			}
		}
		return false
	})
	d.cloud.serveManifest(manifestAt("ze-3", 3))
	d.waitFor("the older manifest refused", 10*time.Second, func() bool { return len(d.cloud.events()[EvManifestRejected]) > 0 })
	d.waitFor("ticks and decisions shipped", 10*time.Second, func() bool {
		ticks, decisions := d.cloud.delivered()
		return ticks >= 10 && decisions >= 10
	})
	time.Sleep(time.Second)
	for _, m := range d.cloud.events()[EvManifestApplied] {
		if strings.Contains(m, "ze-3") || strings.Contains(m, "cached-other-site") {
			t.Fatalf("applied %q", m)
		}
	}
	if _, _, seq := d.writeState(); seq != 5 {
		t.Fatalf("applied manifest seq %d, want 5", seq)
	}
	d.cloud.mu.Lock()
	hb := d.cloud.heartbeats
	d.cloud.mu.Unlock()
	if hb == 0 {
		t.Fatal("no heartbeat")
	}
}

// Run with writing on: a setpoint the battery logger refuses reaches
// the core loop as a write fault — the journal, then turning off.
func TestRunTurnsWritingOffOnAWriteFault(t *testing.T) {
	loggers, _ := dualLoggers(t)
	loggers[RoleESS].refuseWrites(regESSPower.Addr)
	d := startDevice(t, TopologyDual, loggers, encombiServer(t), nil)
	d.cloud.serveManifest(manifestAt("ze-5", 5))
	d.enable()
	d.waitFor("the write fault in the journal", 10*time.Second, func() bool { return len(d.cloud.events()[EvWriteFault]) > 0 })
	if msg := d.cloud.events()[EvWriteFault][0]; !strings.Contains(msg, "40381") {
		t.Fatalf("fault %q", msg)
	}
	d.waitFor("turning off", 5*time.Second, func() bool {
		enabled, state, _ := d.writeState()
		return state == string(WriteStopping) || !enabled
	})
}

// Run on one logger: its writer rewrites at the shorter of the two
// intervals (cutover §12.1). With 0.5 s and 5 s, four registers 250 ms
// apart make a round about a second: 40378 goes out at least three
// times in 4 s, at the longer interval once.
func TestRunSingleLoggerWritesAtTheShorterInterval(t *testing.T) {
	cat := catalog(t)
	all := newModbusServer(t)
	all.set(cat, pvLoggerValues)
	all.set(cat, essLoggerValues)
	d := startDevice(t, TopologySingle, map[DeviceRole]*modbusServer{RoleAll: all}, encombiServer(t), func(cfg *Config) {
		cfg.Control.Write.PVInterval, cfg.Control.Write.ESSInterval = 500*time.Millisecond, 5*time.Second
	})
	d.cloud.serveManifest(manifestAt("ze-5", 5))
	d.enable()
	d.waitFor("the first 40378", 10*time.Second, func() bool { return all.writesTo(regPVLimit.Addr, time.Time{}) > 0 })
	from := time.Now()
	time.Sleep(4 * time.Second)
	if n := all.writesTo(regPVLimit.Addr, from); n < 3 {
		t.Fatalf("40378 written %d times in 4 s, want a round about every second", n)
	}
}
