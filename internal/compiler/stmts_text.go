package compiler

import (
	"go/ast"
	goparser "go/parser"
	"go/token"
	"strings"
)

// textConv turns parsed statements into the built form: no positions, comments as commentStmt, notedStmt and leadStmt.
type textConv struct {
	file     *token.File
	comments []*ast.Comment
	ci       int
}

// textStmts is a statement list written as Go text (a wrapper body the dynamic code still analyses as text) as nodes.
func textStmts(text string) []ast.Stmt {
	fset := token.NewFileSet()
	f, err := goparser.ParseFile(fset, "", "package p\nfunc _() {\n"+text+"}\n", goparser.ParseComments|goparser.SkipObjectResolution)
	if err != nil {
		panic("rugaroo: textStmts: " + err.Error() + "\n" + text)
	}
	t := &textConv{file: fset.File(f.Pos())}
	for _, g := range f.Comments {
		t.comments = append(t.comments, g.List...)
	}
	body := f.Decls[0].(*ast.FuncDecl).Body
	return t.list(body.List, body.Rbrace)
}

func (t *textConv) next(before token.Pos) *ast.Comment {
	if t.ci < len(t.comments) && t.comments[t.ci].Pos() < before {
		t.ci++
		return t.comments[t.ci-1]
	}
	return nil
}

// noteAt takes the comment that follows pos on its line.
func (t *textConv) noteAt(pos token.Pos) string {
	if t.ci < len(t.comments) && t.line(t.comments[t.ci].Pos()) == t.line(pos) {
		t.ci++
		return t.comments[t.ci-1].Text
	}
	return ""
}

func (t *textConv) list(stmts []ast.Stmt, end token.Pos) []ast.Stmt {
	out := make([]ast.Stmt, 0, len(stmts))
	for _, s := range stmts {
		for c := t.next(s.Pos()); c != nil; c = t.next(s.Pos()) {
			out = append(out, &commentStmt{text: c.Text})
		}
		out = append(out, t.stmt(s))
	}
	for c := t.next(end); c != nil; c = t.next(end) {
		out = append(out, &commentStmt{text: c.Text})
	}
	return out
}

func (t *textConv) block(b *ast.BlockStmt) *ast.BlockStmt {
	return &ast.BlockStmt{List: t.list(b.List, b.Rbrace)}
}

// clauses converts a switch body: a comment on a case's own line is its note.
func (t *textConv) clauses(b *ast.BlockStmt) *ast.BlockStmt {
	out := make([]ast.Stmt, 0, len(b.List))
	for i, s := range b.List {
		cc, ok := s.(*ast.CaseClause)
		if !ok {
			panic("rugaroo: textStmts: a switch clause that is not a case")
		}
		end := b.Rbrace
		if i+1 < len(b.List) {
			end = b.List[i+1].Pos()
		}
		for _, x := range cc.List {
			t.clean(x)
		}
		note := t.noteAt(cc.Colon)
		var st ast.Stmt = &ast.CaseClause{List: cc.List, Body: t.list(cc.Body, end)}
		if note != "" {
			st = &notedStmt{Stmt: st, note: note}
		}
		out = append(out, st)
	}
	return &ast.BlockStmt{List: out}
}

// opt is a header's statement (an init, a post): the comment after it on the line is the header's note, not its own.
func (t *textConv) opt(s ast.Stmt) ast.Stmt {
	if s != nil {
		t.clean(s)
	}
	return s
}

func (t *textConv) stmt(s ast.Stmt) ast.Stmt {
	switch s := s.(type) {
	case *ast.BlockStmt:
		return t.block(s)
	case *ast.IfStmt:
		c := &ast.IfStmt{Init: t.opt(s.Init), Cond: s.Cond}
		t.clean(s.Cond)
		note := t.noteAt(s.Body.Lbrace)
		c.Body = t.block(s.Body)
		if s.Else != nil {
			c.Else = t.stmt(s.Else)
		}
		if note != "" {
			return &notedStmt{Stmt: c, note: note}
		}
		return c
	case *ast.ForStmt:
		c := &ast.ForStmt{Init: t.opt(s.Init), Cond: s.Cond, Post: t.opt(s.Post)}
		if s.Cond != nil {
			t.clean(s.Cond)
		}
		c.Body = t.block(s.Body)
		return c
	case *ast.RangeStmt:
		c := &ast.RangeStmt{Key: s.Key, Value: s.Value, Tok: s.Tok, X: s.X}
		for _, x := range []ast.Expr{s.Key, s.Value, s.X} {
			if x != nil {
				t.clean(x)
			}
		}
		c.Body = t.block(s.Body)
		return c
	case *ast.SwitchStmt:
		c := &ast.SwitchStmt{Init: t.opt(s.Init), Tag: s.Tag}
		if s.Tag != nil {
			t.clean(s.Tag)
		}
		c.Body = t.clauses(s.Body)
		return c
	case *ast.TypeSwitchStmt:
		c := &ast.TypeSwitchStmt{Init: t.opt(s.Init), Assign: t.opt(s.Assign)}
		c.Body = t.clauses(s.Body)
		return c
	case *ast.LabeledStmt:
		t.clean(s.Label)
		var lead []string
		for c := t.next(s.Stmt.Pos()); c != nil; c = t.next(s.Stmt.Pos()) {
			lead = append(lead, c.Text)
		}
		st := t.stmt(s.Stmt)
		if lead != nil {
			st = &leadStmt{Stmt: st, lead: lead}
		}
		return &ast.LabeledStmt{Label: s.Label, Stmt: st}
	}
	end := s.End()
	t.clean(s)
	if note := t.noteAt(end); note != "" {
		return &notedStmt{Stmt: s, note: note}
	}
	return s
}

// clean drops n's positions; a func literal over several lines has its body converted, its statements one per line.
func (t *textConv) clean(n ast.Node) {
	ast.Inspect(n, func(x ast.Node) bool {
		fl, ok := x.(*ast.FuncLit)
		if ok && t.line(fl.Body.Lbrace) != t.line(fl.Body.Rbrace) {
			noPos(fl.Type)
			fl.Body = &ast.BlockStmt{Lbrace: builtBlock, List: t.list(fl.Body.List, fl.Body.Rbrace)}
			return false
		}
		if x != nil {
			noPosExpr(x)
			noPosStmt(x)
		}
		return true
	})
}

// leafX is an expression still written as text as nodes, nil when it is not one expression or would print on other lines.
func leafX(text string) ast.Expr {
	if xs := leafXs(text); len(xs) == 1 {
		return xs[0]
	}
	return nil
}

// leafXs is leafX for a comma-separated list.
func leafXs(text string) []ast.Expr {
	fset := token.NewFileSet()
	f, err := goparser.ParseFile(fset, "", "package p\nfunc _() {\n_ = "+text+"\n}\n", goparser.ParseComments|goparser.SkipObjectResolution)
	if err != nil {
		return nil
	}
	body := f.Decls[0].(*ast.FuncDecl).Body
	if len(body.List) != 1 {
		return nil
	}
	as, ok := body.List[0].(*ast.AssignStmt)
	if !ok || len(as.Lhs) != 1 {
		return nil
	}
	t := &textConv{file: fset.File(f.Pos())}
	for _, g := range f.Comments {
		t.comments = append(t.comments, g.List...)
	}
	lines := 0
	ast.Inspect(as, func(n ast.Node) bool {
		fl, ok := n.(*ast.FuncLit)
		if ok && t.line(fl.Body.Lbrace) != t.line(fl.Body.Rbrace) {
			lines += t.line(fl.Body.Rbrace) - t.line(fl.Body.Lbrace)
			return false
		}
		return true
	})
	if lines != strings.Count(text, "\n") {
		return nil
	}
	for _, x := range as.Rhs {
		t.clean(x)
	}
	if t.ci != len(t.comments) {
		return nil
	}
	return as.Rhs
}

// line is pos's line in the text, whatever //line comments it holds.
func (t *textConv) line(pos token.Pos) int { return t.file.PositionFor(pos, false).Line }

// textBody is a body written as text with its nodes.
func textBody(text string) methodBody {
	return methodBody{list: textStmts(text), text: text, lines: 2*strings.Count(text, "\n") + 8}
}
