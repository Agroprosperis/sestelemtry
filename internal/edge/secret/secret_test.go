package secret

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A secret written and read back matches itself and nothing else; a
// missing file is os.ErrNotExist, a broken one ErrCorrupt.
func TestRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	if _, err := Read(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing: %v", err)
	}
	f, err := New("246813", time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if err := Write(path, f); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, %v", st.Mode().Perm(), err)
	}
	got, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := got.Matches("246813"); !ok || err != nil {
		t.Fatalf("own secret: %v %v", ok, err)
	}
	if ok, _ := got.Matches("246814"); ok {
		t.Fatal("another secret matches")
	}
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(path); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("broken: %v", err)
	}
}
