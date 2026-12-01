package edge

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// loopState takes no locks because only the core loop touches it. The
// goroutines Run starts besides it — the pollers, the writers, the
// uplink, the heartbeat, the manifest fetcher, the console's HTTP
// handlers — must not reach any of its fields, directly or through the
// Service methods they call. This reads the package's code: a method
// reachable from such a goroutine that names a loopState field fails it.
func TestCoreLoopStateStaysInTheCoreLoop(t *testing.T) {
	loopFields := map[string]bool{}
	lt := reflect.TypeOf(loopState{})
	for i := 0; i < lt.NumField(); i++ {
		loopFields[lt.Field(i).Name] = true
	}

	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	type method struct {
		touches map[string]token.Pos // loopState field → first use
		calls   map[string]bool      // Service methods called or taken as values
	}
	methods := map[string]*method{}
	var run *ast.FuncDecl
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
			if fd.Recv == nil {
				if fd.Name.Name == "Run" {
					run = fd
				}
				continue
			}
			recv, isService := serviceReceiver(fd)
			if !isService {
				continue
			}
			methods[fd.Name.Name] = &method{touches: map[string]token.Pos{}, calls: map[string]bool{}}
			if recv != "" {
				methods[fd.Name.Name].touches, methods[fd.Name.Name].calls = selectorsOf(fd.Body, recv, loopFields)
			}
		}
	}
	if run == nil {
		t.Fatal("no Run in the package")
	}

	// The goroutines Run starts: every Service method a `go` statement in
	// it calls. The loop itself is Run's own body and stays out.
	roots := map[string]bool{}
	ast.Inspect(run.Body, func(n ast.Node) bool {
		g, ok := n.(*ast.GoStmt)
		if !ok {
			return true
		}
		_, calls := selectorsOf(g.Call, "s", nil)
		for m := range calls {
			if methods[m] != nil { // a method, not a field such as s.cmdJobs
				roots[m] = true
			}
		}
		return false
	})
	for _, want := range []string{"runUplink", "runHeartbeat", "runManifestFetcher", "runMaintenance", "runEncombiPoller", "runLocalUI", "runWriter"} {
		if !roots[want] {
			t.Fatalf("Run starts no %s: the test no longer sees the goroutines (roots %v)", want, keys(roots))
		}
	}

	// Who reaches what: the call chain from a root, for the message.
	via := map[string]string{}
	queue := keys(roots)
	for _, r := range queue {
		via[r] = ""
	}
	for len(queue) > 0 {
		m := queue[0]
		queue = queue[1:]
		info := methods[m]
		if info == nil {
			continue
		}
		for c := range info.calls {
			if _, seen := via[c]; !seen && methods[c] != nil {
				via[c] = m
				queue = append(queue, c)
			}
		}
	}
	chain := func(m string) string {
		parts := []string{m}
		for p := via[m]; p != ""; p = via[p] {
			parts = append([]string{p}, parts...)
		}
		return strings.Join(parts, " → ")
	}
	var bad []string
	for m := range via {
		for field, pos := range methods[m].touches {
			bad = append(bad, fset.Position(pos).String()+": "+chain(m)+" uses s."+field)
		}
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		t.Fatalf("loopState reached from outside the core loop:\n%s", strings.Join(bad, "\n"))
	}
	if len(via) < 30 {
		t.Fatalf("only %d methods reached from the goroutines: the call graph is not being followed", len(via))
	}
}

// serviceReceiver: fd is a method of Service or *Service, and its
// receiver's name ("" when unnamed).
func serviceReceiver(fd *ast.FuncDecl) (string, bool) {
	if len(fd.Recv.List) == 0 {
		return "", false
	}
	field := fd.Recv.List[0]
	typ := field.Type
	if st, ok := typ.(*ast.StarExpr); ok {
		typ = st.X
	}
	if id, ok := typ.(*ast.Ident); !ok || id.Name != "Service" {
		return "", false
	}
	if len(field.Names) == 0 {
		return "", true
	}
	return field.Names[0].Name, true
}

// selectorsOf lists what node does with recv: the loopState fields it
// names (also as recv.loopState.field) and every other selector, taken
// as a call or a method value.
func selectorsOf(node ast.Node, recv string, loopFields map[string]bool) (map[string]token.Pos, map[string]bool) {
	touches, calls := map[string]token.Pos{}, map[string]bool{}
	ast.Inspect(node, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		base := sel.X
		if inner, ok := base.(*ast.SelectorExpr); ok && inner.Sel.Name == "loopState" {
			base = inner.X
		}
		id, ok := base.(*ast.Ident)
		if !ok || id.Name != recv {
			return true
		}
		switch name := sel.Sel.Name; {
		case loopFields[name]:
			if _, seen := touches[name]; !seen {
				touches[name] = sel.Pos()
			}
		default:
			calls[name] = true
		}
		return true
	})
	return touches, calls
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
