package edge

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The edge's decisions, journal and consoles read Service.clock. The
// real clock stays only where real time is the point; each place is
// listed here with its count, so a new time.Now() outside them fails.
func TestServiceTimeComesFromItsClock(t *testing.T) {
	real := map[string]int{
		"newService":           2, // the clock itself; startedAt for the uptime
		"Service.now":          1, // a Service built without newService
		"Run":                  1, // the write flag opens before the service exists
		"Service.uiStatus":     1, // uptime_s
		"Service.runUplink":    2, // the retry backoff, a timer
		"Service.sendOneBatch": 1, // SentAt on the wire
		"loggerWriter.space":   1, // the writers' pacing
		"loggerWriter.oneShot": 1,
		"loggerWriter.pass":    2,
		"Service.writeOne":     2, // the write's read-back window
		"newBatchID":           1, // batch IDs
		"buildTickFromValues":  1, // EdgeReceivedAt on the wire
		"runDevicePoller":      1, // the pollers' own reading time
		"maybeEmitPollFail":    1,
		"readEncombi":          1,
	}
	got := map[string]int{}
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range af.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			name := fd.Name.Name
			if fd.Recv != nil && len(fd.Recv.List) == 1 {
				typ := fd.Recv.List[0].Type
				if st, ok := typ.(*ast.StarExpr); ok {
					typ = st.X
				}
				if id, ok := typ.(*ast.Ident); ok {
					name = id.Name + "." + name
				}
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "time" {
					switch sel.Sel.Name {
					case "Now", "Since", "Until":
						got[name]++
					}
				}
				return true
			})
		}
	}
	for fn, n := range got {
		if n != real[fn] {
			t.Errorf("%s reads the real clock %d times, want %d: decisions take s.now()", fn, n, real[fn])
		}
	}
	for fn, n := range real {
		if got[fn] == 0 {
			t.Errorf("%s: listed with %d real-clock reads, has none — take it off the list", fn, n)
		}
	}
}

// A clock set by the test is the console's: the override runs out by it.
func TestTheConsoleRunsOnTheServiceClock(t *testing.T) {
	s := localUITestService(t)
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	s.clock = func() time.Time { return at }
	rec := httptest.NewRecorder()
	s.uiOverride(rec, httptest.NewRequest("POST", "/api/override", strings.NewReader(`{"mode":"monitor","ttl_minutes":30}`)))
	ov := s.override.Load()
	if rec.Code != 200 || ov == nil || !ov.Until.Equal(at.Add(30*time.Minute)) {
		t.Fatalf("code %d, override %+v", rec.Code, ov)
	}
}
