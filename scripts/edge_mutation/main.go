// Command edge_mutation measures whether the edge's tests notice a
// deliberate defect (docs/reports/edge_refactoring_plan_2026-11.md).
//
// It copies the code outside the repository, puts one defect of
// mutants.go into a copy at a time and runs the edge's tests there. A
// defect the tests fail on is noticed; one they pass with is missed.
// The result is set against baseline.json: the run fails when a defect
// noticed before is missed now, when a defect is no longer found in the
// code exactly once, or when it does not compile.
//
//	make edge-mutation                    # every defect, the working tree
//	make edge-mutation ARGS="-only C,W07" # some, by ID or its prefix
//	make edge-mutation ARGS="-ref HEAD"   # a commit instead of the tree
//	make edge-mutation ARGS="-update"     # record this run as the baseline
//
// The repository itself is never changed, but for baseline.json with
// -update.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

// mutant is one deliberate defect.
type mutant struct {
	ID  string
	Why string
	// Old is the code to replace and New what goes in its place.
	Old, New string
}

const (
	statusKilled   = "killed"   // the tests failed: noticed
	statusSurvived = "survived" // the tests passed: missed
	statusInvalid  = "invalid"  // not found exactly once, or does not compile
)

type result struct {
	ID     string
	File   string // where Old was found, relative to the module root
	Status string
	Detail string // the first failing test, or why it is invalid
}

// baseline is the recorded result the next run is set against.
type baseline struct {
	Commit string            `json:"commit"`
	Date   string            `json:"date"`
	Status map[string]string `json:"status"`
}

const (
	baselinePath = "scripts/edge_mutation/baseline.json"
	// sourceDir holds the code the defects go into, testPackages its tests.
	sourceDir    = "internal/edge"
	testPackages = "./internal/edge/..."
)

func main() {
	ref := flag.String("ref", "", "test this commit instead of the working tree")
	workers := flag.Int("workers", min(8, runtime.NumCPU()), "copies of the code tested at once")
	only := flag.String("only", "", "comma-separated IDs or ID prefixes to run (default: all)")
	update := flag.Bool("update", false, "record this run in "+baselinePath)
	timeout := flag.Duration("timeout", 5*time.Minute, "the longest one run of the tests may take")
	keep := flag.Bool("keep", false, "keep the temporary copies")
	list := flag.Bool("list", false, "print the defects and exit")
	flag.Parse()

	if err := checkList(mutants); err != nil {
		fatal(err)
	}
	picked := pick(mutants, *only)
	if *list {
		for _, m := range picked {
			fmt.Printf("%s\t%s\n", m.ID, m.Why)
		}
		return
	}
	if len(picked) == 0 {
		fatal(fmt.Errorf("no defect matches -only %q", *only))
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	root, err := gitOutput(ctx, "", "rev-parse", "--show-toplevel")
	if err != nil {
		fatal(err)
	}
	tmp, err := os.MkdirTemp("", "edge-mutation-")
	if err != nil {
		fatal(err)
	}
	cleanup := func() {
		if *keep {
			fmt.Println("copies kept in", tmp)
			return
		}
		_ = os.RemoveAll(tmp)
	}

	code, err := run(ctx, root, tmp, picked, *ref, max(1, *workers), *timeout, *update, *only == "")
	cleanup()
	if err != nil {
		fatal(err)
	}
	os.Exit(code)
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "edge_mutation:", err)
	os.Exit(2)
}

// checkList refuses a list with a repeated or empty ID, or a defect
// that changes nothing.
func checkList(ms []mutant) error {
	seen := map[string]bool{}
	for _, m := range ms {
		switch {
		case m.ID == "" || m.Old == "" || m.Why == "":
			return fmt.Errorf("defect %q: ID, Old and Why are required", m.ID)
		case seen[m.ID]:
			return fmt.Errorf("defect %s is listed twice", m.ID)
		case strings.Join(strings.Fields(m.Old), " ") == strings.Join(strings.Fields(m.New), " "):
			return fmt.Errorf("defect %s changes nothing", m.ID)
		}
		seen[m.ID] = true
	}
	return nil
}

// pick takes the defects named by only: IDs or their prefixes.
func pick(ms []mutant, only string) []mutant {
	var want []string
	for _, w := range strings.Split(only, ",") {
		if w = strings.TrimSpace(w); w != "" {
			want = append(want, w)
		}
	}
	if len(want) == 0 {
		return ms
	}
	var out []mutant
	for _, m := range ms {
		for _, w := range want {
			if strings.HasPrefix(m.ID, w) {
				out = append(out, m)
				break
			}
		}
	}
	return out
}

func run(ctx context.Context, root, tmp string, ms []mutant, ref string, workers int, timeout time.Duration, update, all bool) (int, error) {
	workers = min(workers, len(ms))
	what := "the working tree"
	if ref != "" {
		what = "commit " + ref
	}
	fmt.Printf("edge mutation: %d defects, %d copies of %s\n", len(ms), workers, what)

	first := filepath.Join(tmp, "w0")
	if err := populate(ctx, root, first, ref); err != nil {
		return 0, err
	}
	// The tests must pass on the code as it is: otherwise every defect
	// would count as noticed.
	if out, err := goTest(ctx, first, timeout); err != nil {
		return 0, fmt.Errorf("the tests fail without any defect:\n%s", tail(out, 40))
	}
	dirs := []string{first}
	for i := 1; i < workers; i++ {
		d := filepath.Join(tmp, fmt.Sprintf("w%d", i))
		if err := copyTree(first, d); err != nil {
			return 0, err
		}
		dirs = append(dirs, d)
	}

	queue := make(chan mutant)
	results := make([]result, 0, len(ms))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, dir := range dirs {
		wg.Add(1)
		go func(dir string) {
			defer wg.Done()
			for m := range queue {
				r := try(ctx, dir, m, timeout)
				mu.Lock()
				results = append(results, r)
				fmt.Printf("%3d/%d %-4s %s\n", len(results), len(ms), r.ID, r.Status)
				mu.Unlock()
			}
		}(dir)
	}
feed:
	for _, m := range ms {
		select {
		case queue <- m:
		case <-ctx.Done():
			break feed
		}
	}
	close(queue)
	wg.Wait()
	if ctx.Err() != nil {
		return 0, errors.New("interrupted")
	}
	sort.Slice(results, func(i, j int) bool { return idLess(results[i].ID, results[j].ID) })

	base, err := loadBaseline(filepath.Join(root, baselinePath))
	if err != nil {
		return 0, err
	}
	failed := report(results, base)
	if update {
		commit, _ := gitOutput(ctx, root, "rev-parse", "--short", "HEAD")
		if err := saveBaseline(filepath.Join(root, baselinePath), base, results, commit, all); err != nil {
			return 0, err
		}
		fmt.Println("recorded in", baselinePath)
	}
	if failed {
		return 1, nil
	}
	return 0, nil
}

// idLess orders IDs by their letter, then their number.
func idLess(a, b string) bool {
	if a[0] != b[0] {
		return a[0] < b[0]
	}
	if len(a) != len(b) {
		return len(a) < len(b)
	}
	return a < b
}

// populate puts the code into dir: the working tree as it is on disk,
// tracked and not ignored, or a commit. The web client is left out.
func populate(ctx context.Context, root, dir, ref string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if ref != "" {
		archive := exec.CommandContext(ctx, "git", "-C", root, "archive", "--format=tar", ref, "--", ".", ":!web")
		untar := exec.CommandContext(ctx, "tar", "-x", "-C", dir)
		pipe, err := archive.StdoutPipe()
		if err != nil {
			return err
		}
		var stderr bytes.Buffer
		archive.Stderr, untar.Stdin, untar.Stderr = &stderr, pipe, &stderr
		if err := untar.Start(); err != nil {
			return err
		}
		if err := archive.Run(); err != nil {
			return fmt.Errorf("git archive %s: %v: %s", ref, err, stderr.String())
		}
		if err := untar.Wait(); err != nil {
			return fmt.Errorf("tar: %v: %s", err, stderr.String())
		}
		return nil
	}
	out, err := gitOutput(ctx, root, "ls-files", "-z", "-co", "--exclude-standard")
	if err != nil {
		return err
	}
	for _, rel := range strings.Split(out, "\x00") {
		if rel == "" || strings.HasPrefix(rel, "web/") {
			continue
		}
		src := filepath.Join(root, rel)
		if info, err := os.Lstat(src); err != nil || !info.Mode().IsRegular() {
			continue // deleted in the tree, or not a plain file
		}
		if err := copyFile(src, filepath.Join(dir, rel)); err != nil {
			return err
		}
	}
	return nil
}

func copyTree(from, to string) error {
	return filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, path)
		switch {
		case d.IsDir():
			return os.MkdirAll(filepath.Join(to, rel), 0o755)
		case d.Type().IsRegular():
			return copyFile(path, filepath.Join(to, rel))
		}
		return nil
	})
}

func copyFile(from, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(to)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// sources reads the non-test Go files of the edge in a copy.
func sources(dir string) (map[string]string, error) {
	files := map[string]string{}
	err := filepath.WalkDir(filepath.Join(dir, sourceDir), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		files[rel] = string(b)
		return nil
	})
	return files, err
}

// try puts one defect into the copy, runs the tests and takes it out.
func try(ctx context.Context, dir string, m mutant, timeout time.Duration) result {
	r := result{ID: m.ID, Status: statusInvalid}
	files, err := sources(dir)
	if err != nil {
		r.Detail = err.Error()
		return r
	}
	file, changed, err := apply(files, m)
	if err != nil {
		r.Detail = err.Error()
		return r
	}
	r.File = file
	path := filepath.Join(dir, file)
	if err := os.WriteFile(path, []byte(changed), 0o644); err != nil {
		r.Detail = err.Error()
		return r
	}
	out, err := goTest(ctx, dir, timeout)
	if werr := os.WriteFile(path, []byte(files[file]), 0o644); werr != nil {
		r.Detail = "the copy is not restored: " + werr.Error()
		return r
	}
	switch {
	case err == nil:
		r.Status = statusSurvived
	case strings.Contains(out, "[build failed]") || strings.Contains(out, "[setup failed]"):
		r.Detail = "does not compile: " + firstLine(out, ".go:")
	case strings.Contains(out, "panic: test timed out"):
		r.Status, r.Detail = statusKilled, "the tests did not finish"
	default:
		r.Status, r.Detail = statusKilled, firstLine(out, "--- FAIL: ")
	}
	return r
}

// flexible turns code into a pattern in which any run of whitespace
// stands for any other, so a defect survives its code being re-indented
// or moved to another file. A name or a number at either end is taken
// whole: «limit > 0» is not found in «limit > 01».
func flexible(code string) (*regexp.Regexp, error) {
	fields := strings.Fields(code)
	if len(fields) == 0 {
		return nil, errors.New("empty pattern")
	}
	for i, f := range fields {
		fields[i] = regexp.QuoteMeta(f)
	}
	pattern := strings.Join(fields, `\s+`)
	flat := strings.Join(strings.Fields(code), " ")
	if wordByte(flat[0]) {
		pattern = `\b` + pattern
	}
	if wordByte(flat[len(flat)-1]) {
		pattern += `\b`
	}
	return regexp.Compile(pattern)
}

func wordByte(c byte) bool {
	return c == '_' || '0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
}

// apply finds m.Old in files, exactly once among all of them, and
// returns that file with m.New in its place.
func apply(files map[string]string, m mutant) (file, changed string, err error) {
	re, err := flexible(m.Old)
	if err != nil {
		return "", "", err
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	found := 0
	for _, name := range names {
		locs := re.FindAllStringIndex(files[name], -1)
		found += len(locs)
		if len(locs) == 1 && file == "" {
			src := files[name]
			file, changed = name, src[:locs[0][0]]+m.New+src[locs[0][1]:]
		}
	}
	if found != 1 {
		return "", "", fmt.Errorf("found %d times in %s, want once", found, sourceDir)
	}
	return file, changed, nil
}

func goTest(ctx context.Context, dir string, timeout time.Duration) (string, error) {
	cmd := exec.CommandContext(ctx, "go", "test", testPackages, "-count=1", "-vet=off", "-failfast", "-timeout", timeout.String())
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func gitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}

func firstLine(out, marker string) string {
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, marker) {
			return strings.TrimSpace(line)
		}
	}
	return tail(out, 3)
}

func tail(out string, lines int) string {
	all := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(all) > lines {
		all = all[len(all)-lines:]
	}
	return strings.Join(all, "\n")
}

func loadBaseline(path string) (baseline, error) {
	b := baseline{Status: map[string]string{}}
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return b, nil
	}
	if err != nil {
		return b, err
	}
	if err := json.Unmarshal(raw, &b); err != nil {
		return b, fmt.Errorf("%s: %w", path, err)
	}
	if b.Status == nil {
		b.Status = map[string]string{}
	}
	return b, nil
}

// saveBaseline records the run. A run of every defect replaces the
// baseline; a run of some updates only those.
func saveBaseline(path string, old baseline, results []result, commit string, all bool) error {
	b := baseline{Commit: commit, Date: time.Now().Format("2006-01-02"), Status: map[string]string{}}
	if !all {
		for id, st := range old.Status {
			b.Status[id] = st
		}
	}
	for _, r := range results {
		if r.Status != statusInvalid {
			b.Status[r.ID] = r.Status
		}
	}
	raw, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o644)
}

// report prints the run and how it differs from the baseline; true when
// the run must fail.
func report(results []result, base baseline) (failed bool) {
	why := map[string]string{}
	for _, m := range mutants {
		why[m.ID] = m.Why
	}
	type count struct{ killed, survived int }
	byFile := map[string]*count{}
	var total count
	var survived, invalid, lost, gained, fresh []result
	for _, r := range results {
		if r.Status == statusInvalid {
			invalid = append(invalid, r)
			continue
		}
		c := byFile[r.File]
		if c == nil {
			c = &count{}
			byFile[r.File] = c
		}
		if r.Status == statusKilled {
			c.killed++
			total.killed++
		} else {
			c.survived++
			total.survived++
			survived = append(survived, r)
		}
		switch was, known := base.Status[r.ID]; {
		case !known:
			fresh = append(fresh, r)
		case was == statusKilled && r.Status == statusSurvived:
			lost = append(lost, r)
		case was == statusSurvived && r.Status == statusKilled:
			gained = append(gained, r)
		}
	}

	files := make([]string, 0, len(byFile))
	for f := range byFile {
		files = append(files, f)
	}
	sort.Slice(files, func(i, j int) bool {
		a, b := byFile[files[i]], byFile[files[j]]
		if a.survived != b.survived {
			return a.survived > b.survived
		}
		return files[i] < files[j]
	})
	fmt.Printf("\n%-36s %7s %7s %8s\n", "file", "noticed", "missed", "noticed")
	for _, f := range files {
		c := byFile[f]
		fmt.Printf("%-36s %7d %7d %7.0f%%\n", f, c.killed, c.survived, share(c.killed, c.survived))
	}
	fmt.Printf("%-36s %7d %7d %7.0f%%\n", "total", total.killed, total.survived, share(total.killed, total.survived))

	section := func(title string, rs []result) {
		if len(rs) == 0 {
			return
		}
		fmt.Printf("\n%s (%d):\n", title, len(rs))
		for _, r := range rs {
			line := fmt.Sprintf("  %-4s %-28s %s", r.ID, filepath.Base(r.File), why[r.ID])
			if r.Status == statusInvalid {
				line += " — " + r.Detail
			}
			fmt.Println(line)
		}
	}
	section("missed by the tests", survived)
	if base.Commit != "" {
		fmt.Printf("\nagainst the baseline of %s (%s):\n", base.Date, base.Commit)
	}
	section("FAIL: noticed before, missed now", lost)
	section("FAIL: not found exactly once, or does not compile", invalid)
	section("noticed now, missed before (record with -update)", gained)
	section("not in the baseline (record with -update)", fresh)
	if len(lost) == 0 && len(invalid) == 0 && len(gained) == 0 && len(fresh) == 0 {
		fmt.Println("  no change")
	}
	return len(lost) > 0 || len(invalid) > 0
}

func share(killed, survived int) float64 {
	if killed+survived == 0 {
		return 0
	}
	return 100 * float64(killed) / float64(killed+survived)
}
