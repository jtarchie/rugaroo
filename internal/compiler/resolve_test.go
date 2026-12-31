package compiler

import (
	"fmt"
	"go/ast"
	goparser "go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

const resolveSample = `package p

type Box[T any] struct{ v T }

type pair struct{ a, b int }

const (
	one = iota
	two
)

var table = map[string]pair{"x": {a: one, b: two}}

func (b *Box[T]) Get() T { return b.v }

func walk[K comparable, V any](m map[K]V, f func(K, V) bool) (n int) {
outer:
	for k, v := range m {
		switch x := any(v).(type) {
		case int:
			if y := x + 1; y > 2 {
				continue outer
			}
		case pair:
			_ = pair{a: x.a, b: x.b}
		default:
			_ = x
		}
		g := func(k K) bool { return f(k, v) }
		if !g(k) {
			break outer
		}
		n++
	}
	var i interface{ Get() int }
	_ = i
	select {
	case c := <-make(chan int):
		n += c
	default:
	}
	for i := 0; i < n; i++ {
		n, i := i, n
		_, _ = n, i
	}
	return n
}
`

// TestResolve: resolveFile must bind every identifier as go/parser does, since the pruner reads that binding.
func TestResolve(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("../../prelude/go/*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no prelude Go files: %v", err)
	}
	check := func(name string, src any) {
		fset := token.NewFileSet()
		f, err := goparser.ParseFile(fset, name, src, goparser.ParseComments)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if report, differ := resolveCheck(fset, f); differ != 0 {
			t.Errorf("%s: %s", name, report)
		}
	}
	check("sample.go", resolveSample)
	for _, name := range files {
		check(name, nil)
	}
}

// resolveCheck reports where resolveFile and the parser disagree on f, and leaves f as the parser resolved it.
func resolveCheck(fset *token.FileSet, f *ast.File) (report string, differ int) {
	type bound struct {
		id  *ast.Ident
		obj *ast.Object //nolint:staticcheck // the parser's own types: prune.go reads them
	}
	var was []bound
	ast.Inspect(f, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok {
			was = append(was, bound{id, id.Obj})
			id.Obj = nil
		}
		return true
	})
	scope, unres := f.Scope, f.Unresolved
	resolveFile(f)
	same := func(a, b *ast.Object) bool { //nolint:staticcheck // the parser's own types: prune.go reads them
		if a == nil || b == nil {
			return a == b
		}
		if a.Kind != b.Kind || a.Name != b.Name {
			return false
		}
		if x, ok := a.Decl.(*ast.AssignStmt); ok {
			y, ok := b.Decl.(*ast.AssignStmt)
			return ok && x.TokPos == y.TokPos
		}
		return a.Decl == b.Decl
	}
	diff := 0
	var out strings.Builder
	for _, w := range was {
		if !same(w.obj, w.id.Obj) {
			if diff < 8 {
				fmt.Fprintf(&out, "  %s %s: parser %v, resolver %v\n", fset.Position(w.id.Pos()), w.id.Name, w.obj, w.id.Obj)
			}
			diff++
		}
		w.id.Obj = w.obj
	}
	scopeDiff := 0
	for name, obj := range scope.Objects {
		if !same(obj, f.Scope.Objects[name]) {
			scopeDiff++
		}
	}
	head := fmt.Sprintf("resolve check: %d identifiers, %d differ; scope %d names (resolver %d), %d differ; unresolved %d (resolver %d)\n", len(was), diff, len(scope.Objects), len(f.Scope.Objects), scopeDiff, len(unres), len(f.Unresolved))
	differ = diff + scopeDiff
	if len(unres) != len(f.Unresolved) {
		differ++
	}
	f.Scope, f.Unresolved = scope, unres
	return head + out.String(), differ
}
