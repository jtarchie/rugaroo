package compiler

import (
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestStdInterfaceMethods: stdInterfaceMethods lists every exported method an interface declares, by name or in a
// literal, in the std packages generated code can import and in what those import.
func TestStdInterfaceMethods(t *testing.T) {
	t.Parallel()
	pkgs := map[string]bool{}
	for _, p := range stdImports {
		pkgs[p] = true
	}
	helpers, err := filepath.Glob("../../prelude/go/*.go")
	if err != nil || len(helpers) == 0 {
		t.Fatal(helpers, err)
	}
	for _, h := range helpers {
		f, err := parser.ParseFile(token.NewFileSet(), h, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range f.Imports {
			pkgs[strings.Trim(i.Path.Value, `"`)] = true
		}
	}
	maps.DeleteFunc(pkgs, func(p string, _ bool) bool { // the other modules (purego, wazero, go-yaml) are handed bytes and funcs, no value with methods of ours
		return p == "C" || strings.Contains(p, ".") && !strings.HasPrefix(p, "golang.org/x/text/")
	})
	files := map[string]bool{}
	for _, goos := range []string{"darwin", "linux"} {
		cmd := exec.CommandContext(t.Context(), "go", append([]string{"list", "-deps", "-f", "{{$d := .Dir}}{{range .GoFiles}}{{$d}}/{{.}}\n{{end}}"}, slices.Sorted(maps.Keys(pkgs))...)...) //nolint:gosec // our own import paths
		cmd.Env = append(os.Environ(), "GOOS="+goos, "CGO_ENABLED=0")
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range strings.Fields(string(out)) {
			files[f] = true
		}
	}
	want := map[string]bool{}
	for file := range files {
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if it, ok := n.(*ast.InterfaceType); ok {
				for _, m := range it.Methods.List {
					for _, id := range m.Names {
						if id.IsExported() {
							want[id.Name] = true
						}
					}
				}
			}
			return true
		})
	}
	var missing []string
	for _, n := range slices.Sorted(maps.Keys(want)) {
		if !stdInterfaceMethods[n] {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		t.Errorf("add to stdInterfaceMethods: %s", strings.Join(missing, " "))
	}
}

// TestPruneArgs: a selector keeps the methods it can call (decision 49). Each program is checked by go/types after
// pruning, as a method dropped wrongly has to be a build error.
func TestPruneArgs(t *testing.T) {
	t.Parallel()
	const marshal = "type M struct{}\nfunc (m *M) Load(src any) any { return src }\n"
	std := importer.ForCompiler(token.NewFileSet(), "source", nil)
	for name, c := range map[string]struct {
		src        []string // batches
		keep, drop string
		stub       string // kept without a body
	}{
		"another argument count": {
			src:  []string{marshal + "type P struct{}\nfunc (p *P) Load() int { return 1 }\nfunc main() { _ = &M{}; (&P{}).Load() }"},
			keep: "M P.Load", drop: "M.Load",
		},
		"the same argument count": {
			src:  []string{marshal + "type P struct{}\nfunc (p *P) Load(n int) {}\nfunc main() { _ = &M{}; (&P{}).Load(1) }"},
			keep: "P.Load M.Load",
		},
		"parameters that share a type count one by one": {
			src:  []string{"type T struct{}\nfunc (t T) Two(a, b int) {}\nfunc (t T) One(a int) {}\ntype U struct{}\nfunc (u U) Two(a int) {}\nfunc (u U) One(a, b int) {}\nfunc main() { _ = U{}; T{}.Two(1, 2); T{}.One(1) }"},
			keep: "T.Two T.One", drop: "U.Two U.One",
		},
		"a block and optional parameters are arguments": {
			src:  []string{"type T struct{}\nfunc (t T) Each(n *int, blk func(int)) {}\ntype U struct{}\nfunc (u U) Each(blk func(int)) {}\nfunc main() { _ = U{}; T{}.Each(nil, func(int) {}) }"},
			keep: "T.Each", drop: "U.Each",
		},
		"a variadic method takes its fixed arguments or more": {
			src:  []string{"type A struct{}\nfunc (a A) Fire(x int, r ...int) {}\ntype B struct{}\nfunc (b B) G(x int, r ...int) {}\ntype C struct{}\nfunc (c C) H(x, y int, r ...int) {}\ntype D struct{}\nfunc (d D) H(x int) {}\nfunc main() { A{}.Fire(1); B{}.G(1, 2, 3); _ = C{}; D{}.H(1) }"},
			keep: "A.Fire B.G D.H", drop: "C.H",
		},
		"a spread call": {
			src:  []string{"type A struct{}\nfunc (a A) Fire(x int, r ...int) {}\nfunc main() { A{}.Fire(1, []int{2}...) }"},
			keep: "A.Fire",
		},
		"a call that passes several results": {
			src:  []string{"type A struct{}\nfunc (a A) Fire(x, y int) {}\nfunc two() (int, int) { return 1, 2 }\nfunc main() { A{}.Fire((two())) }"},
			keep: "A.Fire",
		},
		"a method value": {
			src:  []string{"type A struct{}\nfunc (a A) Fire(x, y int) {}\nfunc main() { f := A{}.Fire; f(1, 2) }"},
			keep: "A.Fire",
		},
		"a method called in parentheses": {
			src:  []string{"type A struct{}\nfunc (a A) Fire(x int) {}\ntype B struct{}\nfunc (b B) Fire() {}\nfunc main() { _ = B{}; (A{}.Fire)(1) }"},
			keep: "A.Fire", drop: "B.Fire",
		},
		"a type parameter's method expression passes the receiver": {
			src:  []string{"type T struct{}\nfunc (t T) Extent() {}\nfunc f[E interface{ Extent() }](v E) { E.Extent(v) }\nfunc main() { f(T{}) }"},
			keep: "T.Extent",
		},
		"a generic type's and a local type's method expression pass the receiver": {
			src:  []string{"type Box[E any] struct{}\nfunc (b *Box[E]) Extent(n int) {}\ntype T struct{}\nfunc (t T) Len2() {}\nfunc main() { (*Box[int]).Extent(&Box[int]{}, 1); type L struct{ T }; L.Len2(L{}) }"},
			keep: "Box.Extent T.Len2",
		},
		"a later batch's type in a method expression": {
			src:  []string{"func main() { Late.Extent(mk(), 1) }", "type Late struct{}\nfunc (l Late) Extent(n int) {}\nfunc mk() Late { return Late{} }"},
			keep: "Late.Extent",
		},
		"a promoted method, through an embedded pointer": {
			src:  []string{"type Base struct{}\nfunc (b *Base) Load(n int) {}\ntype T struct{ *Base }\nfunc (t T) Store() {}\nfunc main() { T{&Base{}}.Load(1) }"},
			keep: "Base.Load", drop: "T.Store",
		},
		"an interface's call reaches every implementation": {
			src:  []string{"type I interface{ Load(n int); Store() }\ntype T struct{}\nfunc (t T) Load(n int) {}\nfunc (t T) Store() {}\nfunc main() { var i I = T{}; i.Load(1) }"},
			keep: "I T.Load", drop: "T.Store",
		},
		"an embedded interface's call": {
			src:  []string{"type I interface{ Load(n int) }\ntype J interface{ I; More() }\ntype T struct{}\nfunc (t T) Load(n int) {}\nfunc (t T) More() {}\nfunc main() { var j J = T{}; j.Load(1) }"},
			keep: "I J T.Load",
		},
		"a marked interface drops what no call can mean, and so do its classes": {
			src:  []string{"type FooI interface{ _Foo() *Foo; Load(src any) any }\ntype Foo struct{}\nfunc (f *Foo) _Foo() *Foo { return f }\nfunc (f *Foo) Load(src any) any { return src }\ntype P struct{}\nfunc (p P) Load() {}\nfunc is(x any) bool { _, ok := x.(FooI); return ok }\nfunc main() { is(&Foo{}); P{}.Load() }"},
			keep: "FooI Foo._Foo P.Load", drop: "Foo.Load", stub: "Foo._Foo",
		},
		"an unmarked interface keeps its question": {
			src:  []string{"type loader interface{ Load(src any) any }\n" + marshal + "type P struct{}\nfunc (p P) Load() {}\nfunc is(x any) bool { _, ok := x.(loader); return ok }\nfunc main() { is(&M{}); P{}.Load() }"},
			keep: "loader M.Load P.Load", stub: "M.Load",
		},
		"an unmarked interface tested through a type argument": {
			src:  []string{"type loader interface{ Load(src any) any }\n" + marshal + "type P struct{}\nfunc (p P) Load() {}\nfunc is[T any](x any) bool { _, ok := x.(T); return ok }\nfunc main() { is[loader](&M{}); P{}.Load() }"},
			keep: "loader M.Load", stub: "M.Load",
		},
		"an interface literal's assertion keeps an override that hides the method": {
			src:  []string{"type Base struct{}\nfunc (b Base) Load(n int) {}\ntype Sub struct{ Base }\nfunc (s Sub) Load() {}\nfunc main() { var x any = Sub{}; if l, ok := x.(interface{ Load(int) }); ok { l.Load(1) } }"},
			keep: "Base.Load Sub.Load", stub: "Sub.Load",
		},
		"an unmarked interface keeps an override that hides the method": {
			src:  []string{"type loader interface{ Load(int) }\ntype Base struct{}\nfunc (b Base) Load(n int) {}\ntype Sub struct{ Base }\nfunc (s Sub) Load() {}\nfunc main() { var x any = Sub{}; if l, ok := x.(loader); ok { l.Load(1) } }"},
			keep: "Base.Load Sub.Load", stub: "Sub.Load",
		},
		"what a std interface may ask for at run time": {
			src:  []string{"import \"io\"\ntype W struct{}\nfunc (w W) WriteTo(d io.Writer) (int64, error) { return 0, nil }\ntype V struct{}\ntype Str string\nfunc (v V) WriteTo(d Str) {}\ntype P struct{}\nfunc (p P) WriteTo() {}\nfunc main() { _ = W{}; _ = V{}; P{}.WriteTo() }"},
			keep: "W.WriteTo P.WriteTo", drop: "V.WriteTo",
		},
		"an alias in a std interface's signature": {
			src:  []string{"type N = int\ntype W struct{}\nfunc (w W) Seek(o int64, n N) (int64, error) { return 0, nil }\ntype P struct{}\nfunc (p P) Seek() {}\nfunc main() { _ = W{}; P{}.Seek() }"},
			keep: "W.Seek",
		},
		"a std type's own method, on a variable and a parameter": {
			src:  []string{"import (\"sync\"; \"sync/atomic\")\nvar seq atomic.Int64\ntype C struct{}\nfunc (c C) Wait() {}\nfunc (c C) Load() {}\nfunc f(wg *sync.WaitGroup) { wg.Wait() }\nfunc main() { _ = C{}; seq.Load(); f(&sync.WaitGroup{}) }"},
			keep: "C f", drop: "C.Wait C.Load",
		},
		"a std interface can hold one of ours": {
			src:  []string{"import \"sync\"\ntype C struct{}\nfunc (c C) Lock() {}\nfunc (c C) Unlock() {}\nfunc f(l sync.Locker) { l.Lock() }\nfunc main() { f(C{}) }"},
			keep: "C.Lock C.Unlock",
		},
		"a parameter named as a std package": {
			src:  []string{"type C struct{}\nfunc (c C) Wait() {}\ntype pk struct{ WaitGroup C }\nfunc f(sync pk) { sync.WaitGroup.Wait() }\nfunc main() { f(pk{}) }"},
			keep: "C.Wait",
		},
		"a std type's method on a field, one struct declares": {
			src:  []string{"import \"sync/atomic\"\ntype C struct{}\nfunc (c C) Load() {}\ntype T struct{ state atomic.Pointer[C] }\nfunc main() { t := &T{}; t.state.Load() }"},
			keep: "C T", drop: "C.Load",
		},
		"a field of the name that holds one of ours, visited later": {
			src:  []string{"import \"sync/atomic\"\ntype C struct{}\nfunc (c C) Load() {}\ntype T struct{ state atomic.Int64 }\nfunc g(u *U) { u.state.Load() }\nfunc main() { t := &T{}; t.state.Load(); g(&U{}) }\ntype U struct{ state C }"},
			keep: "C.Load",
		},
		"a field of the name in a later batch": {
			src:  []string{"import \"sync/atomic\"\ntype C struct{}\nfunc (c C) Load() {}\ntype T struct{ state atomic.Int64 }\nfunc main() { t := &T{}; t.state.Load(); g() }", "type U struct{ state C }\nfunc g() { u := &U{}; u.state.Load() }"},
			keep: "C.Load",
		},
		"a field of the name in a literal struct type": {
			src:  []string{"import \"sync/atomic\"\ntype C struct{}\nfunc (c C) Load() {}\ntype T struct{ state atomic.Int64 }\nfunc main() { t := &T{}; t.state.Load(); var u struct{ state C }; u.state.Load() }"},
			keep: "C.Load",
		},
		"an embedded field of the name": {
			src:  []string{"import \"sync/atomic\"\ntype C struct{}\nfunc (c *C) Load() {}\ntype T struct{ C atomic.Int64 }\ntype U struct{ *C }\nfunc main() { t := &T{}; t.C.Load(); u := &U{&C{}}; u.C.Load() }"},
			keep: "C.Load",
		},
		"a field of a std struct": {
			src:  []string{"import \"database/sql\"\ntype C struct{}\nfunc (c C) Load() {}\nfunc main() { var n sql.Null[C]; n.V.Load() }"},
			keep: "C.Load",
		},
		"a field of a later batch's struct": {
			src:  []string{"type C struct{}\nfunc (c C) Load() {}\nfunc main() { var l later; l.state.Load() }", "type later struct{ state C }"},
			keep: "C.Load",
		},
		"a dynamic wrapper's call": {
			src:  []string{marshal + "func (m *M) DynLoad(args ...any) any { return m.Load(args[0]) }\nfunc rbDynLoad(x any, args ...any) any { return x.(interface{ DynLoad(args ...any) any }).DynLoad(args...) }\nfunc main() { rbDynLoad(&M{}, 1) }"},
			keep: "M.DynLoad M.Load",
		},
	} {
		t.Run(name, func(t *testing.T) {
			p, fset := newPruner(nil), token.NewFileSet()
			var files []*ast.File
			for _, src := range c.src {
				f, err := parser.ParseFile(fset, "main.go", "package main\n"+src, 0)
				if err != nil {
					t.Fatal(err)
				}
				files = append(files, f)
				p.add(f.Decls)
				p.run()
			}
			kept, _ := keptDecls(p)
			for _, n := range strings.Fields(c.keep) {
				if !slices.Contains(kept, n) {
					t.Errorf("%s was dropped", n)
				}
			}
			for _, n := range strings.Fields(c.drop) {
				if slices.Contains(kept, n) {
					t.Errorf("%s was kept", n)
				}
			}
			stubs := make([]string, 0, len(p.stubs))
			for d := range p.stubs {
				stubs = append(stubs, recvName(d.Recv.List[0].Type)+"."+d.Name.Name)
			}
			slices.Sort(stubs)
			if got := strings.Join(stubs, " "); got != c.stub {
				t.Errorf("stubs %q, want %q", got, c.stub)
			}
			for _, f := range files {
				p.sweep(f)
			}
			conf := types.Config{Importer: std}
			_, err := conf.Check("main", fset, files, nil)
			if err != nil {
				t.Errorf("the pruned program does not compile: %v", err)
			}
		})
	}
}
