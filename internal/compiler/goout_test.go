package compiler

import (
	"bytes"
	"go/ast"
	"go/format"
	goparser "go/parser"
	"go/token"
	"strconv"
	"strings"
	"testing"
)

// Units parsed apart must print and resolve as one parse of their text, or the pruner and printer would see another program (decision 587).
func TestGoOutMatchesOneParse(t *testing.T) {
	defer func(b int) { goOutBatch = b }(goOutBatch)
	goOutBatch = 1
	src := compileOne(t, "class Pt\n  attr_reader :x\n  def initialize(x) = @x = x\n  def strings = [x.to_s].join(\",\")\nend\nputs Pt.new(3).strings\n")
	var o goOut
	var unit strings.Builder
	directive := "" // a //line right after a blank line goes with the decl under it, as emitMethod writes them
	prevBlank, pkg := false, false
	for line := range strings.Lines(src) {
		pkg = pkg || strings.HasPrefix(line, "package ")
		if prevBlank && strings.HasPrefix(line, "//line ") {
			directive = line
			continue
		}
		decl := strings.HasPrefix(line, "func ") || strings.HasPrefix(line, "type ") || strings.HasPrefix(line, "var ") || strings.HasPrefix(line, "const ")
		if decl && (prevBlank || directive != "") && pkg {
			o.add(unit.String())
			unit.Reset()
		}
		unit.WriteString(directive + line)
		directive, prevBlank = "", line == "\n"
	}
	o.add(unit.String())
	if len(o.units) < 10 {
		t.Fatalf("only %d units: the split found no declarations", len(o.units))
	}
	fsA, fsB := token.NewFileSet(), token.NewFileSet()
	a, err := goparser.ParseFile(fsA, "main.go", src, goparser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	b, err := o.file(fsB)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	err = format.Node(&buf, fsA, a)
	if err != nil {
		t.Fatal(err)
	}
	pb, err := printChunks(fsB, b, func(p token.Pos) int { return o.vline(fsB, p) })
	if err != nil {
		t.Fatal(err)
	}
	if pa := buf.String(); pa != string(pb) {
		t.Fatalf("printed output differs:\n%s", firstDiff(pa, string(pb)))
	}
	res := func(f *ast.File, where func(token.Pos) string) []string {
		var out []string
		ast.Inspect(f, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok {
				at := "unresolved"
				if id.Obj != nil {
					at = where(id.Obj.Pos())
				}
				out = append(out, id.Name+"@"+where(id.Pos())+"->"+at)
			}
			return true
		})
		return out
	}
	ra := res(a, func(p token.Pos) string {
		return strconv.Itoa(fsA.PositionFor(p, false).Line) + ":" + strconv.Itoa(fsA.PositionFor(p, false).Column)
	})
	rb := res(b, func(p token.Pos) string {
		return strconv.Itoa(o.vline(fsB, p)) + ":" + strconv.Itoa(fsB.PositionFor(p, false).Column)
	})
	if len(ra) != len(rb) {
		t.Fatalf("%d idents, want %d", len(rb), len(ra))
	}
	for i := range ra {
		if ra[i] != rb[i] {
			t.Fatalf("ident %d resolves as %s, want %s", i, rb[i], ra[i])
		}
	}
}

// A unit can end in a //line its method then emitted nothing under: one parse makes it part of the next decl's doc, which pruning drops with it.
func TestGoOutDanglingDirective(t *testing.T) {
	defer func(b int) { goOutBatch = b }(goOutBatch)
	goOutBatch = 1
	units := []string{"// header\n\npackage main\n\nfunc a() {}\n\n", "//line x.rb:1\n", "//line y.rb:2\nfunc b() {}\n"}
	var o goOut
	for _, u := range units {
		o.add(u)
	}
	f, err := o.file(token.NewFileSet())
	if err != nil {
		t.Fatal(err)
	}
	b := f.Decls[1].(*ast.FuncDecl)
	if b.Doc == nil || len(b.Doc.List) != 2 {
		t.Fatalf("b's doc %v, want both directives", b.Doc)
	}
	if len(f.Comments) != 2 {
		t.Fatalf("%d comment groups, want the header and b's doc", len(f.Comments))
	}
}

func firstDiff(a, b string) string {
	al, bl := strings.Split(a, "\n"), strings.Split(b, "\n")
	for i := range min(len(al), len(bl)) {
		if al[i] != bl[i] {
			return "want: " + al[i] + "\ngot:  " + bl[i]
		}
	}
	return "lengths differ"
}

// Node units must print and resolve as their text would: the pruner reads Doc, Pos, End and Ident.Obj (stage 7c, decision 587).
func TestGoOutNodeUnits(t *testing.T) {
	t.Parallel()
	build := func(asText bool) (*token.FileSet, *ast.File, *goOut) {
		var o goOut
		nodes := []*nodeUnit{
			{decl: funcOf("", "b", "", "x T", "", exprS(goCall("c", "[T, int]", id("x"))))},
			{decl: varDeclOf("v", leaf("Tuple2[T, int]"), nil), oneLine: true},
			{decl: funcOf("(self T)", "M", "", "", "int", retX(id("v"))), oneLine: true, tight: true},
		}
		o.add("// header\n\npackage main\n\ntype T int\n\n//line x.rb:1\n")
		for i, n := range nodes {
			o.add("//line y.rb:" + strconv.Itoa(i+1) + "\n")
			if asText {
				o.add(n.text())
			} else {
				o.units = append(o.units, goUnit{node: n})
			}
			if !n.tight {
				o.add("\n")
			}
		}
		o.add("func c[A, B any](A) {}\n")
		fset := token.NewFileSet()
		f, err := o.file(fset)
		if err != nil {
			t.Fatal(err)
		}
		return fset, f, &o
	}
	show := func(fset *token.FileSet, f *ast.File, o *goOut) string {
		out, err := printChunks(fset, f, func(p token.Pos) int { return o.vline(fset, p) })
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		b.Write(out)
		for _, d := range f.Decls {
			if d.End() <= declStart(d) {
				b.WriteString("bad span\n")
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if x, ok := n.(*ast.Ident); ok {
				at := "-"
				if x.Obj != nil {
					at = strconv.Itoa(o.vline(fset, x.Obj.Pos()))
				}
				b.WriteString(x.Name + "->" + at + "\n")
			}
			return true
		})
		return b.String()
	}
	want, got := show(build(true)), show(build(false))
	if got != want {
		t.Fatalf("nodes differ from their text:\n%s", firstDiff(want, got))
	}
	_, f, _ := build(false)
	if b := f.Decls[1].(*ast.FuncDecl); b.Doc == nil || len(b.Doc.List) != 2 {
		t.Fatalf("b's doc %v, want both directives", b.Doc)
	}
}
