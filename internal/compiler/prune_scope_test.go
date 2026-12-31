package compiler

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strings"
	"testing"
)

// prunedDecls is what the pruner keeps of the batches: "X" for a func, type or value, "T.m" for a method; and the
// type-switch cases it drops.
func prunedDecls(t *testing.T, batches ...string) (kept, deadCases []string) {
	t.Helper()
	p := newPruner(map[string]bool{"LAZY": true})
	fset := token.NewFileSet()
	for _, src := range batches {
		f, err := parser.ParseFile(fset, "main.go", "package main\n"+src, 0)
		if err != nil {
			t.Fatal(err)
		}
		p.add(f.Decls)
		p.run()
	}
	return keptDecls(p)
}

func keptDecls(p *pruner) (kept, deadCases []string) {
	for n := range p.kept {
		switch n := n.(type) {
		case *ast.FuncDecl:
			name := n.Name.Name
			if n.Recv != nil {
				name = recvName(n.Recv.List[0].Type) + "." + name
			}
			kept = append(kept, name)
		case *ast.TypeSpec:
			kept = append(kept, n.Name.Name)
		case *ast.ValueSpec:
			for _, id := range n.Names {
				kept = append(kept, id.Name)
			}
		}
	}
	for cc := range p.pending {
		var names []string
		for _, e := range cc.List {
			ast.Inspect(e, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok {
					names = append(names, id.Name)
				}
				return true
			})
		}
		deadCases = append(deadCases, strings.Join(names, "."))
	}
	return kept, deadCases
}

// TestPruneScope: an identifier keeps a top-level declaration only where Go's scoping makes it that declaration
// (decision 49).
func TestPruneScope(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		src        []string // batches
		keep, drop string
		dead       string // type-switch cases dropped
	}{
		"a selected name": {
			src:  []string{"type Range struct{}\ntype File struct{}\ntype frame struct{ File int }\nvar wake sync.Map\nfunc main() { wake.Range(nil); var f frame; _ = f.File }"},
			keep: "wake frame", drop: "Range File",
		},
		"a selected name in an earlier batch": {
			src:  []string{"type frame struct{ File int }\nfunc main() { var f frame; _ = f.File }", "type File struct{}"},
			keep: "frame", drop: "File",
		},
		"a method's own name": {
			src:  []string{"type Range struct{}\ntype T struct{}\nfunc (t T) Range() {}\nfunc main() { T{}.Range() }"},
			keep: "T T.Range", drop: "Range",
		},
		"a method expression names its type": {
			src:  []string{"type T struct{}\ntype U struct{}\nfunc (t *T) Size() {}\nfunc (u *U) Size() {}\nfunc Size() {}\nfunc main() { (*T).Size(nil); _ = &U{} }"},
			keep: "T U T.Size", drop: "U.Size Size",
		},
		"a type parameter's method expression is not a type's of its name": {
			src:  []string{"type T struct{}\ntype U struct{}\nfunc (u U) Size() {}\nfunc size[T interface{ Size() }](v T) { T.Size(v) }\nfunc main() { size(U{}) }"},
			keep: "size U U.Size", drop: "T",
		},
		"a struct literal's keys": {
			src:  []string{"type File struct{}\ntype Line int\ntype frame struct{ File, Line int }\nfunc main() { _ = frame{File: 1}; _ = struct{ Line int }{Line: 2} }"},
			keep: "frame", drop: "File Line",
		},
		"a struct literal's keys, through a generic type, an alias and a defined type": {
			src:  []string{"type File struct{}\ntype box[T any] struct{ File T }\ntype same = box[int]\ntype other same\nfunc main() { _ = box[int]{File: 1}; _ = same{File: 1}; _ = other{File: 1} }"},
			keep: "box same other", drop: "File",
		},
		"a struct literal's values": {
			src:  []string{"type File struct{}\ntype Dir struct{}\ntype frame struct{ File, X any }\nfunc main() { _ = frame{File: File{}}; _ = frame{Dir{}, nil} }"},
			keep: "frame File Dir",
		},
		"a map's and an array's keys are expressions": {
			src:  []string{"const A = 1\nconst B = 2\nconst C = 3\ntype table map[int]int\nfunc main() { _ = map[int]int{A: 1}; _ = table{B: 1}; _ = [...]int{C: 1} }"},
			keep: "A B C table",
		},
		"a local map type named as a top-level struct": {
			src:  []string{"const A = 1\ntype T struct{ A int }\nfunc main() { type T map[int]int; _ = T{A: 1} }"},
			keep: "A", drop: "T",
		},
		"a literal whose type the syntax does not tell keeps its keys": {
			src:  []string{"const A = 1\nconst B = 2\nconst C = 3\ntype table map[int]int\nfunc main() { _ = []table{{A: 1}}; _ = url.Values{B: nil}; _ = later{C: 1} }", "type later map[int]int"},
			keep: "A B C table later",
		},
		"parameters, results, locals and a range's variables": {
			src:  []string{"func size() {}\nfunc file() {}\nfunc line() {}\nfunc a() {}\nfunc b() {}\nfunc f(size int) (file int) { line := size; for a := range line { _ = a }; var b int; return b }\nfunc main() { f(1) }"},
			keep: "f", drop: "size file line a b",
		},
		"a name is a local only inside its scope": {
			src:  []string{"func size() {}\nfunc file() int { return 1 }\nfunc main() { { size := 1; _ = size }; size(); file := file(); _ = file }"},
			keep: "size file",
		},
		"a type parameter and a local type": {
			src:  []string{"type E struct{}\ntype L struct{}\nfunc f[E any](e E) { type L []E; _ = L{e} }\nfunc main() { f(1) }"},
			keep: "f", drop: "E L",
		},
		"a label": {
			src:  []string{"type Loop struct{}\nfunc main() {\nLoop:\n\tfor { break Loop }\n}"},
			drop: "Loop",
		},
		"a field named as its type": {
			src:  []string{"type File struct{}\ntype Dir struct{}\ntype T struct { File *File; Dir int }\nfunc main() { _ = T{} }"},
			keep: "T File", drop: "Dir",
		},
		"an embedded field is its type": {
			src:  []string{"type Base struct{}\ntype Mixin interface{}\ntype T struct { *Base; Mixin }\nfunc main() { _ = T{} }"},
			keep: "T Base Mixin",
		},
		"a package, and a value of a package's name": {
			src:  []string{"type Now struct{}\ntype T struct{}\ntype U struct{}\nfunc (t T) Now() {}\nfunc (u U) Sleep() {}\nfunc f(time T) { time.Now() }\nfunc main() { time.Sleep(1); f(T{}); _ = U{} }"},
			keep: "f T T.Now U", drop: "Now U.Sleep",
		},
		"a type-switch case waits for its type": {
			src:  []string{"type A struct{}\ntype B struct{}\nfunc b() {}\nfunc f(x any) { switch x.(type) { case *A: case *B: b() } }\nfunc main() { f(&A{}) }"},
			keep: "f A", drop: "B b", dead: "B",
		},
		"a selected name does not wake a type-switch case": {
			src:  []string{"type File struct{}\ntype frame struct{ File int }\nfunc f(x any) { switch x.(type) { case *File: } }\nfunc main() { f(frame{}.File) }"},
			keep: "f frame", drop: "File", dead: "File",
		},
		"a package's type in a type-switch case does not wait for a class of its name": {
			src:  []string{"type File struct{}\nfunc open() {}\nfunc f(x any) { switch x.(type) { case *os.File: open() } }\nfunc main() { f(1) }"},
			keep: "f open", drop: "File",
		},
		"a type parameter in a type-switch case does not wait for a class of its name": {
			src:  []string{"type E struct{}\nfunc open() {}\nfunc f[E any](x any) { switch x.(type) { case []E: open() } }\nfunc main() { f[int](1) }"},
			keep: "f open", drop: "E",
		},
		"a prelude constant's assignment waits for its name": {
			src:  []string{"var LAZY any\nfunc make1() any { return nil }\ntype T struct{ LAZY int }\nfunc main() { LAZY = make1(); _ = T{LAZY: 1}.LAZY }"},
			keep: "T", drop: "LAZY make1",
		},
		"a prelude constant's assignment runs when its name is used": {
			src:  []string{"var LAZY any\nfunc make1() any { return nil }\nfunc main() { LAZY = make1(); _ = LAZY }"},
			keep: "LAZY make1",
		},
	} {
		t.Run(name, func(t *testing.T) {
			kept, dead := prunedDecls(t, c.src...)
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
			if got := strings.Join(dead, " "); got != c.dead {
				t.Errorf("dropped cases %q, want %q", got, c.dead)
			}
		})
	}
}
