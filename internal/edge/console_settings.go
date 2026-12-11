package edge

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Settings a person changes on the local console, kept on the device
// over restarts and updates; a value set here wins over the config file
// (offgrid island generator, «Утримання після пуску УЗЕ», 09.12.2026).
type ConsoleSettings struct {
	InitialHoldMin int       `json:"initial_hold_min,omitempty"`
	By             string    `json:"by,omitempty"`
	At             time.Time `json:"at"`
}

// EvConsoleSetting journals a console setting changed: old, new, who.
const EvConsoleSetting = "CONSOLE_SETTING_CHANGED"

// The hold after a battery start, in whole minutes: under 1 the logger is
// still raising 40490/40492 (01.12.2026 13:10:43, a false «command does
// not match the fact»).
const (
	minInitialHoldMin = 1
	maxInitialHoldMin = 15
)

// consoleSettingsPath sits by the write flag; "" without one.
func consoleSettingsPath(cfg *Config) string {
	if cfg.Control.Write.StatePath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(cfg.Control.Write.StatePath), "console_settings.json")
}

func loadConsoleSettings(path string) (ConsoleSettings, error) {
	var cs ConsoleSettings
	if path == "" {
		return cs, nil
	}
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return cs, nil
	}
	if err != nil {
		return cs, err
	}
	if err := json.Unmarshal(raw, &cs); err != nil {
		return ConsoleSettings{}, fmt.Errorf("console settings: %w", err)
	}
	if cs.InitialHoldMin != 0 && (cs.InitialHoldMin < minInitialHoldMin || cs.InitialHoldMin > maxInitialHoldMin) {
		cs.InitialHoldMin = 0
	}
	return cs, nil
}

func saveConsoleSettings(path string, cs ConsoleSettings) error {
	if path == "" {
		return fmt.Errorf("немає шляху до прапорця запису")
	}
	raw, err := json.Marshal(cs)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// setInitialHold is «Утримання після пуску УЗЕ» from the console, with the
// PIN: whole minutes 1–15, kept on the device, in force from the next
// start without a restart or writing off.
func (s *Service) setInitialHold(ctx context.Context, now time.Time, req writeRequest) writeReply {
	if pin := req.pinOK; !pin {
		return writeReply{Error: "потрібен PIN"}
	}
	n, err := strconv.Atoi(strings.TrimSpace(req.confirm))
	if err != nil || n < minInitialHoldMin || n > maxInitialHoldMin {
		return writeReply{Error: fmt.Sprintf("утримання — цілі хвилини від %d до %d (не менше %d хв)", minInitialHoldMin, maxInitialHoldMin, minInitialHoldMin)}
	}
	was := s.ctl.InitialHold()
	d := time.Duration(n) * time.Minute
	if err := saveConsoleSettings(consoleSettingsPath(s.cfg), ConsoleSettings{InitialHoldMin: n, By: req.by, At: now}); err != nil {
		return writeReply{Error: "не збережено: " + err.Error()}
	}
	s.ctl.SetInitialHold(d)
	s.initialHold.Store(int64(d))
	s.writeEventDeduped(ctx, Event{TS: now, Severity: SevInfo, Code: EvConsoleSetting,
		Message: fmt.Sprintf("утримання після пуску УЗЕ: %s → %d хв (%s)", holdWords(was), n, req.by),
		Context: map[string]any{"setting": "initial_hold", "was_s": was.Seconds(), "now_s": d.Seconds(), "by": req.by}})
	return writeReply{OK: true}
}

func holdWords(d time.Duration) string {
	if d%time.Minute == 0 {
		return strconv.Itoa(int(d/time.Minute)) + " хв"
	}
	return strconv.Itoa(int(d/time.Second)) + " с"
}
