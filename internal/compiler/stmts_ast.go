package compiler

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/printer"
	"go/token"
	"os"
	"strings"
	"time"
)

// toAST leaves comment-only items (//line) out: the printer switch places them by position.
func (s *stmtList) toAST() ([]ast.Stmt, error) {
	var out []ast.Stmt
	var cc *ast.CaseClause
	var lbl *ast.LabeledStmt
	var lead []string
	put := func(st ast.Stmt) {
		if lbl != nil { // the label, already placed, takes the statement after it; comments between ride before it
			if cm, ok := st.(*commentStmt); ok {
				lead = append(lead, cm.text)
				return
			}
			if len(lead) > 0 {
				st = &leadStmt{Stmt: st, lead: lead}
			}
			lbl.Stmt, lbl, lead = st, nil, nil
			return
		}
		if cc != nil {
			cc.Body = append(cc.Body, st)
			return
		}
		out = append(out, st)
	}
	for _, it := range s.items {
		if it.node == nil {
			if commentOnly(it.text) {
				for l := range strings.SplitSeq(strings.TrimSpace(it.textOf()), "\n") {
					if l = strings.TrimSpace(l); l != "" {
						put(&commentStmt{text: l})
					}
				}
				continue
			}
			return nil, fmt.Errorf("text item %q", strings.TrimSpace(it.textOf()))
		}
		st, err := it.filled()
		if err != nil {
			return nil, err
		}
		if note := it.noteOf(); note != "" {
			st = &notedStmt{Stmt: st, note: "// " + note}
		}
		switch st := st.(type) {
		case *ast.CaseClause:
			c := *st
			cc = &c
			out = append(out, cc)
		case *ast.LabeledStmt:
			l := *st
			put(&l)
			lbl = &l
		default:
			put(st)
		}
	}
	for _, l := range lead { // a label last in its list keeps its empty statement
		out = append(out, &commentStmt{text: l})
	}
	return out, nil
}

// commentOnly: every line of text is blank or a comment.
func commentOnly(text string) bool {
	for l := range strings.SplitSeq(text, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "//") {
			return false
		}
	}
	return true
}

// filled is the item's node with its block and segments' blocks put in place; the node itself is not changed.
func (it *stmtItem) filled() (ast.Stmt, error) {
	if it.body == nil {
		return it.node, nil
	}
	body, err := blockOf(it.body)
	if err != nil {
		return nil, err
	}
	switch st := it.node.(type) {
	case *ast.IfStmt:
		c := *st
		c.Body = body
		return &c, it.elseOf(&c)
	case *ast.ForStmt:
		c := *st
		c.Body = body
		return &c, it.plainClose()
	case *ast.RangeStmt:
		c := *st
		c.Body = body
		return &c, it.plainClose()
	case *ast.SwitchStmt:
		c := *st
		c.Body = body
		return &c, it.plainClose()
	case *ast.TypeSwitchStmt:
		c := *st
		c.Body = body
		return &c, it.plainClose()
	case *ast.BlockStmt:
		return body, it.plainClose()
	}
	st, ok := fillOpen(it.node, body).(ast.Stmt)
	if !ok || st == it.node {
		return nil, fmt.Errorf("opener %q holds no open func literal", strings.TrimSpace(it.textOf()))
	}
	return st, nil
}

func blockOf(l *stmtList) (*ast.BlockStmt, error) {
	list, err := l.toAST()
	return &ast.BlockStmt{List: list, Lbrace: builtBlock}, err
}

// builtBlock marks a block toAST filled from the tree (Lbrace is set again when it is placed): its statements go on lines of their own.
const builtBlock = token.Pos(-1)

// commentStmt stands in a statement list for a comment line until placement turns it into a comment.
type commentStmt struct {
	ast.EmptyStmt
	text string
}

// leadStmt is a label's statement with the comment lines between the label and it.
type leadStmt struct {
	ast.Stmt
	lead []string
}

// notedStmt is a statement with a comment after it on its line.
type notedStmt struct {
	ast.Stmt
	note string
}

// plainClose: the block ends at its first segment, a bare closer.
func (it *stmtItem) plainClose() error {
	if segs := it.segsOf(); len(segs) != 1 || segs[0].body != nil {
		return fmt.Errorf("block %q closes with %d segments", strings.TrimSpace(it.textOf()), len(segs))
	}
	return nil
}

// elseOf hangs the item's } else { segments on c.
func (it *stmtItem) elseOf(c *ast.IfStmt) error {
	cur := c
	for _, sg := range it.segsOf() {
		switch {
		case sg.body == nil:
			return nil
		case sg.kind == segElse:
			b, err := blockOf(sg.body)
			if err != nil {
				return err
			}
			cur.Else = b
		case sg.node != nil:
			in, ok := sg.node.(*ast.IfStmt)
			b, err := blockOf(sg.body)
			if !ok || err != nil {
				return fmt.Errorf("an else if segment: %w", err)
			}
			c := *in
			c.Body = b
			cur.Else = &c
			cur = &c
		default:
			return fmt.Errorf("segment kind %d", sg.kind)
		}
	}
	return nil
}

// fillOpen copies n along the path to the func literal whose body is openBody, giving it body.
func fillOpen(n ast.Node, body *ast.BlockStmt) ast.Node {
	switch n := n.(type) {
	case *ast.FuncLit:
		if n.Body == openBody {
			c := *n
			c.Body = body
			return &c
		}
	case *ast.CallExpr:
		c := *n
		if f := fillOpen(n.Fun, body); f != n.Fun {
			c.Fun = f.(ast.Expr)
			return &c
		}
		for i, a := range n.Args {
			if f := fillOpen(a, body); f != a {
				c.Args = append([]ast.Expr(nil), n.Args...)
				c.Args[i] = f.(ast.Expr)
				return &c
			}
		}
	case *ast.ExprStmt:
		if f := fillOpen(n.X, body); f != n.X {
			return &ast.ExprStmt{X: f.(ast.Expr)}
		}
	case *ast.DeferStmt:
		if f := fillOpen(n.Call, body); f != n.Call {
			return &ast.DeferStmt{Call: f.(*ast.CallExpr)}
		}
	case *ast.ReturnStmt:
		for i, r := range n.Results {
			if f := fillOpen(r, body); f != r {
				c := *n
				c.Results = append([]ast.Expr(nil), n.Results...)
				c.Results[i] = f.(ast.Expr)
				return &c
			}
		}
	case *ast.AssignStmt:
		for i, r := range n.Rhs {
			if f := fillOpen(r, body); f != r {
				c := *n
				c.Rhs = append([]ast.Expr(nil), n.Rhs...)
				c.Rhs[i] = f.(ast.Expr)
				return &c
			}
		}
	}
	return n
}

// astCheck (RUGAROO_AST_CHECK=1): both sides reparsed without comments, so only a different tree differs.
func (c *Compiler) astCheck(f *fctx, m *Method, text string) {
	if !c.env.ASTCheck || f.probing() {
		return
	}
	name := m.String()
	list, err := f.buf.root().toAST()
	if err != nil {
		fmt.Fprintf(os.Stderr, "astcheck %s: %v\n", name, err)
		return
	}
	start := time.Now()
	got, err := printBody(list, 2*strings.Count(text, "\n")+8)
	if d := time.Since(start); d > 200*time.Millisecond {
		fmt.Fprintf(os.Stderr, "astcheck %s: slow %v for %d lines\n", name, d, strings.Count(text, "\n"))
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "astcheck %s: %v\n", name, err)
		return
	}
	want, err := gofmtBody(text)
	if err != nil {
		fmt.Fprintf(os.Stderr, "astcheck %s: the text does not parse: %v\n", name, err)
		return
	}
	g, ferr := format.Source([]byte(got))
	if ferr == nil { // text leaves (`a + b` held whole) only normalize on a parse, as the file's gofmt does
		got = string(g)
	}
	if got == want {
		fmt.Fprintf(os.Stderr, "astcheck %s: ok\n", name)
		return
	}
	if os.Getenv("RUGAROO_AST_CHECK") == "all" {
		for _, s := range list {
			ast.Inspect(s, func(n ast.Node) bool {
				if e, ok := n.(*ast.EmptyStmt); ok {
					fmt.Fprintf(os.Stderr, "EMPTY %+v\n", *e)
				}
				if b, ok := n.(*ast.BlockStmt); ok {
					for _, x := range b.List {
						fmt.Fprintf(os.Stderr, "  %T", x)
					}
					fmt.Fprintln(os.Stderr)
				}
				_, cm := n.(*commentStmt)
				return !cm
			})
		}
		fmt.Fprintf(os.Stderr, "astcheck %s:\n--- got\n%s--- want\n%s", name, got, want)
	}
	gl, wl := strings.Split(got, "\n"), strings.Split(want, "\n")
	for i := range min(len(gl), len(wl)) {
		if gl[i] != wl[i] {
			fmt.Fprintf(os.Stderr, "astcheck %s: differs at line %d\n  got:  %q\n  want: %q\n", name, i+1, gl[i], wl[i])
			return
		}
	}
	fmt.Fprintf(os.Stderr, "astcheck %s: differs in length %d vs %d\n", name, len(gl), len(wl))
}

// printBody prints a body's statements, placed, as gofmt formats a function holding them.
func printBody(list []ast.Stmt, lines int) (string, error) {
	return printFunc(&ast.FuncDecl{Name: ast.NewIdent("_"), Type: &ast.FuncType{Params: &ast.FieldList{}}}, list, lines)
}

// printFunc prints head with body list as package p's one declaration, //line comments placed at column 1.
func printFunc(head *ast.FuncDecl, list []ast.Stmt, lines int) (string, error) {
	fset := token.NewFileSet()
	p := newPlacer(fset, lines)
	pkg := p.next()
	file := &ast.File{Package: pkg, Name: &ast.Ident{Name: "p", NamePos: pkg}, Decls: []ast.Decl{p.funcDecl(head, list)}, Comments: p.comments}
	var b bytes.Buffer
	err := gofmtConfig.Fprint(&b, fset, file)
	if err != nil {
		return "", fmt.Errorf("printing the body: %w", err)
	}
	return b.String(), nil
}

// funcDecl places head on the next line and its body list after it.
func (p *placer) funcDecl(head *ast.FuncDecl, list []ast.Stmt) *ast.FuncDecl {
	fpos := p.next()
	body := p.block(&ast.BlockStmt{List: list}, fpos)
	fn, ft, name := dup(p.own, head), dup(p.own, head.Type), dup(p.own, head.Name)
	name.NamePos, ft.Func = fpos, fpos
	fn.Name, fn.Type, fn.Body = name, ft, body
	return fn
}

// gofmtConfig is the printer configuration gofmt uses.
var gofmtConfig = printer.Config{Mode: printer.UseSpaces | printer.TabIndent, Tabwidth: 8}

// gofmtBody is the text codegen wrote, as gofmt formats a function holding it.
func gofmtBody(text string) (string, error) {
	out, err := format.Source([]byte("package p\n\nfunc _() {\n" + text + "}\n"))
	return string(out), err
}
