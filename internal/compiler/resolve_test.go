package compiler

import (
	goparser "go/parser"
	"go/token"
	"path/filepath"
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
