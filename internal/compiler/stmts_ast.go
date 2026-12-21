package compiler

import (
	"bytes"
	"fmt"
	"go/ast"
	goparser "go/parser"
	"go/printer"
	"go/token"
	"os"
	"strings"
)

// toAST leaves comment-only items (//line) out: the printer switch places them by position.
func (s *stmtList) toAST() ([]ast.Stmt, error) {
	var out []ast.Stmt
	var cc *ast.CaseClause
	var lbl *ast.LabeledStmt
	put := func(st ast.Stmt) {
		if lbl != nil { // the label, already placed, takes the statement after it
			lbl.Stmt, lbl = st, nil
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
				continue
			}
			return nil, fmt.Errorf("text item %q", strings.TrimSpace(it.text))
		}
		st, err := it.filled()
		if err != nil {
			return nil, err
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
func (it stmtItem) filled() (ast.Stmt, error) {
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
		return nil, fmt.Errorf("opener %q holds no open func literal", strings.TrimSpace(it.text))
	}
	return st, nil
}

func blockOf(l *stmtList) (*ast.BlockStmt, error) {
	list, err := l.toAST()
	return &ast.BlockStmt{List: list}, err
}

// plainClose: the block ends at its first segment, a bare closer.
func (it stmtItem) plainClose() error {
	if len(it.segs) != 1 || it.segs[0].body != nil {
		return fmt.Errorf("block %q closes with %d segments", strings.TrimSpace(it.text), len(it.segs))
	}
	return nil
}

// elseOf hangs the item's } else { segments on c.
func (it stmtItem) elseOf(c *ast.IfStmt) error {
	cur := c
	for _, sg := range it.segs {
		t := strings.TrimSpace(sg.text)
		switch {
		case sg.body == nil:
			return nil
		case t == "} else {":
			b, err := blockOf(sg.body)
			if err != nil {
				return err
			}
			cur.Else = b
		case sg.node != nil:
			in, ok := sg.node.(*ast.IfStmt)
			b, err := blockOf(sg.body)
			if !ok || err != nil {
				return fmt.Errorf("segment %q: %w", t, err)
			}
			c := *in
			c.Body = b
			cur.Else = &c
			cur = &c
		default:
			return fmt.Errorf("segment %q", t)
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
	if bad := unprintable(list); bad != "" {
		fmt.Fprintf(os.Stderr, "astcheck %s: unprintable %s\n", name, bad)
		return
	}
	var b bytes.Buffer
	_ = printer.Fprint(&b, token.NewFileSet(), &ast.BlockStmt{List: list})
	got, want := canonBody(b.String()), canonBody("{\n"+text+"\n}")
	if strings.HasPrefix(got, "PARSE ERROR") {
		fmt.Fprintf(os.Stderr, "astcheck %s: printed body does not parse: %s\n%s\n", name, got, b.String())
		return
	}
	if got == want {
		fmt.Fprintf(os.Stderr, "astcheck %s: ok\n", name)
		return
	}
	gl, wl := strings.Split(got, "\n"), strings.Split(want, "\n")
	for i := range min(len(gl), len(wl)) {
		if gl[i] != wl[i] {
			fmt.Fprintf(os.Stderr, "astcheck %s: differs\n  got:  %s\n  want: %s\n", name, strings.TrimSpace(gl[i]), strings.TrimSpace(wl[i]))
			return
		}
	}
	fmt.Fprintf(os.Stderr, "astcheck %s: differs in length %d vs %d\n", name, len(gl), len(wl))
}

// canonBody reparses a block without comments and prints it, so spacing and comments do not count.
func canonBody(block string) string {
	f, err := goparser.ParseFile(token.NewFileSet(), "", "package p\nfunc _() "+block, goparser.SkipObjectResolution)
	if err != nil {
		return "PARSE ERROR: " + err.Error()
	}
	var b bytes.Buffer
	_ = printer.Fprint(&b, token.NewFileSet(), f.Decls[0].(*ast.FuncDecl).Body)
	return b.String()
}

// unprintable names the first statement go/printer panics on: a nil in an expression list.
func unprintable(list []ast.Stmt) (bad string) {
	for _, s := range list {
		func() {
			defer func() {
				if recover() != nil {
					bad = fmt.Sprintf("%T %s", s, goRenderStmt(s))
				}
			}()
			var b bytes.Buffer
			_ = printer.Fprint(&b, token.NewFileSet(), s)
		}()
		if bad != "" {
			return bad
		}
	}
	return ""
}
