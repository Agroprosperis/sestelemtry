package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestApplyFindsTheCodeWhateverItsWhitespace(t *testing.T) {
	files := map[string]string{
		"internal/edge/a.go": "package edge\n\nfunc a() {\n\tif x &&\n\t\ty {\n\t\treturn\n\t}\n}\n",
		"internal/edge/b.go": "package edge\n\nfunc b() {}\n",
	}
	file, changed, err := apply(files, mutant{ID: "X01", Old: "if x && y { return }", New: "if x {\nreturn\n}"})
	if err != nil || file != "internal/edge/a.go" {
		t.Fatalf("file %q, err %v", file, err)
	}
	if want := "package edge\n\nfunc a() {\n\tif x {\nreturn\n}\n}\n"; changed != want {
		t.Fatalf("changed:\n%s", changed)
	}
}

func TestApplyWantsTheCodeExactlyOnce(t *testing.T) {
	files := map[string]string{
		"internal/edge/a.go": "package edge\n\nvar a = limit > 0\n",
		"internal/edge/b.go": "package edge\n\nvar b = limit > 0\n",
	}
	for old, want := range map[string]string{"limit > 0": "found 2 times", "limit > 1": "found 0 times"} {
		if _, _, err := apply(files, mutant{ID: "X01", Old: old, New: "false"}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err %v, want %q", old, err, want)
		}
	}
	// A longer name or number is not the same code.
	for _, src := range []string{"var a = limit > 01\n", "var a = xlimit > 0\n"} {
		if _, _, err := apply(map[string]string{"a.go": src}, mutant{ID: "X01", Old: "limit > 0", New: "false"}); err == nil {
			t.Errorf("found in %q", src)
		}
	}
}

func TestPickTakesIDsAndPrefixes(t *testing.T) {
	ms := []mutant{{ID: "C01"}, {ID: "C02"}, {ID: "W07"}, {ID: "K01"}}
	var got []string
	for _, m := range pick(ms, " C, W07 ") {
		got = append(got, m.ID)
	}
	if strings.Join(got, " ") != "C01 C02 W07" {
		t.Fatalf("picked %v", got)
	}
	if len(pick(ms, "")) != len(ms) {
		t.Fatal("an empty -only takes every defect")
	}
}

func TestCheckListRefusesABrokenList(t *testing.T) {
	for name, ms := range map[string][]mutant{
		"twice":   {{ID: "C01", Old: "a", New: "b", Why: "w"}, {ID: "C01", Old: "c", New: "d", Why: "w"}},
		"nothing": {{ID: "C01", Old: "a  b", New: "a b", Why: "w"}},
		"no why":  {{ID: "C01", Old: "a", New: "b"}},
	} {
		if err := checkList(ms); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// The list keeps up with the code: every defect is still found in the
// edge exactly once, so a change that moves or rewrites its code shows
// here, long before the next full run.
func TestEveryDefectIsFoundInTheCodeOnce(t *testing.T) {
	if err := checkList(mutants); err != nil {
		t.Fatal(err)
	}
	files, err := sources(filepath.Join("..", ".."))
	if err != nil || len(files) == 0 {
		t.Fatalf("edge sources: %d files, err %v", len(files), err)
	}
	for _, m := range mutants {
		if _, _, err := apply(files, m); err != nil {
			t.Errorf("%s (%s): %v", m.ID, m.Why, err)
		}
	}
}

// The baseline names exactly the defects of the list.
func TestBaselineCoversTheList(t *testing.T) {
	base, err := loadBaseline("baseline.json")
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	for _, m := range mutants {
		listed[m.ID] = true
		if st := base.Status[m.ID]; st != statusKilled && st != statusSurvived {
			t.Errorf("%s: baseline status %q", m.ID, st)
		}
	}
	for id := range base.Status {
		if !listed[id] {
			t.Errorf("%s is in the baseline but not in the list", id)
		}
	}
}
