package compiler

import (
	"go/ast"
	"go/token"
	"slices"
	"strings"
)

// placer: synthetic lines make go/printer keep each //line at column 1, before the statement it maps.
type placer struct {
	file     *token.File
	line     int
	comments []*ast.CommentGroup
	width    int
	offs     []int
}

// lineWidth outlasts a line's printed text; long bodies narrow it to stay under go/printer's 1<<30 comment sentinel.
const lineWidth = 1 << 20

func newPlacer(fset *token.FileSet, lines int) *placer { return newPlacerIn(fset, "", lines) }

func newPlacerIn(fset *token.FileSet, name string, lines int) *placer {
	return placeIn(fset, name, lines, nil)
}

// placeIn reuses offs for the line table, which the caller must replace (trimLines) before reusing offs again.
func placeIn(fset *token.FileSet, name string, lines int, offs []int) *placer {
	width := min(lineWidth, (1<<30-1)/(lines+1))
	f := fset.AddFile(name, -1, lines*width)
	offs = slices.Grow(offs[:0], lines)[:lines]
	for i := range offs {
		offs[i] = i * width
	}
	f.SetLines(offs)
	return &placer{file: f, width: width, offs: offs}
}

// trimLines gives the file a table of the lines placed: a run's budget overestimates them, and the FileSet keeps every table to the end.
func (p *placer) trimLines() {
	p.file.SetLines(slices.Clone(p.offs[:p.line+1]))
}

// here is the start of the current line: a header's { after what its expressions printed.
func (p *placer) here() token.Pos { return p.file.LineStart(p.line) }

func (p *placer) next() token.Pos {
	p.line++
	return p.file.LineStart(p.line)
}

// block places b's statements on their lines and its closing brace on the line after them.
func (p *placer) block(b *ast.BlockStmt, open token.Pos) *ast.BlockStmt {
	c := *b
	c.Lbrace = open
	c.List = p.list(b.List)
	c.Rbrace = p.next()
	return &c
}

func (p *placer) list(list []ast.Stmt) []ast.Stmt {
	out := make([]ast.Stmt, 0, len(list))
	for _, s := range list {
		if cm, ok := s.(*commentStmt); ok {
			p.comments = append(p.comments, &ast.CommentGroup{List: []*ast.Comment{{Slash: p.next(), Text: cm.text}}})
			continue
		}
		out = append(out, p.stmt(s))
	}
	return out
}

func (p *placer) stmt(s ast.Stmt) ast.Stmt {
	if n, ok := s.(*notedStmt); ok {
		st := p.stmt(n.Stmt)
		p.comments = append(p.comments, &ast.CommentGroup{List: []*ast.Comment{{Slash: p.file.LineStart(p.lineOf(st)) + token.Pos(p.width) - 1, Text: n.note}}})
		return st
	}
	at := p.next()
	switch s := s.(type) {
	case *ast.IfStmt:
		c := *s
		c.If = at
		c.Init, c.Cond = p.inner(s.Init), p.expr(s.Cond)
		c.Body = p.block(s.Body, p.here())
		switch e := s.Else.(type) {
		case *ast.BlockStmt:
			c.Else = p.block(e, c.Body.Rbrace)
		case *ast.IfStmt:
			p.line-- // } else if: the else's if starts on the then block's closing line
			c.Else = p.stmt(e)
		}
		return &c
	case *ast.ForStmt:
		c := *s
		c.For, c.Init, c.Post = at, p.inner(s.Init), p.inner(s.Post)
		if s.Cond != nil {
			c.Cond = p.expr(s.Cond)
		}
		c.Body = p.block(s.Body, p.here())
		return &c
	case *ast.RangeStmt:
		c := *s
		c.For = at
		c.X = p.expr(s.X)
		c.Body = p.block(s.Body, p.here())
		return &c
	case *ast.SwitchStmt:
		c := *s
		c.Switch, c.Init = at, p.inner(s.Init)
		if s.Tag != nil {
			c.Tag = p.expr(s.Tag)
		}
		c.Body = p.block(s.Body, p.here())
		return &c
	case *ast.TypeSwitchStmt:
		c := *s
		c.Switch, c.Init, c.Assign = at, p.inner(s.Init), p.inner(s.Assign)
		c.Body = p.block(s.Body, p.here())
		return &c
	case *ast.CaseClause:
		c := *s
		c.Case, c.Colon = at, at
		if s.Colon == multiLine { // one listed value per line, the first beside case
			c.List = make([]ast.Expr, len(s.List))
			for i, x := range s.List {
				if i > 0 {
					at = p.next()
				}
				c.List[i] = leftAt(x, at)
			}
			c.Colon = at
			c.Body = p.list(s.Body)
			return &c
		}
		if s.List != nil { // an empty non-nil list prints case : instead of default:
			c.List = p.exprs(s.List)
			for i, x := range c.List {
				c.List[i] = oneLineType(x, at)
			}
		}
		c.Body = p.list(s.Body)
		return &c
	case *ast.BlockStmt:
		return p.block(s, at)
	case *ast.LabeledStmt:
		c := *s
		l := *s.Label
		l.NamePos = at
		c.Label, c.Colon = &l, at
		st := s.Stmt
		if ls, ok := st.(*leadStmt); ok {
			for _, t := range ls.lead {
				p.comments = append(p.comments, &ast.CommentGroup{List: []*ast.Comment{{Slash: p.next(), Text: t}}})
			}
			st = ls.Stmt
			c.Stmt = st
		}
		if _, empty := st.(*ast.EmptyStmt); !empty {
			c.Stmt = p.stmt(st)
		}
		return &c
	}
	return p.simple(s, at)
}

// lineOf is the synthetic line a placed statement starts on.
func (p *placer) lineOf(s ast.Stmt) int { return p.file.Line(s.Pos()) }

// inner is an if, for or switch header's own statement: on the header's line, with func literal bodies placed.
func (p *placer) inner(s ast.Stmt) ast.Stmt {
	if s == nil {
		return nil
	}
	return p.simpleAt(s, token.NoPos)
}

func (p *placer) simple(s ast.Stmt, at token.Pos) ast.Stmt { return p.simpleAt(s, at) }

// simpleAt copies s with its first token at at (NoPos: left as it is) and its expressions' built func bodies placed.
func (p *placer) simpleAt(s ast.Stmt, at token.Pos) ast.Stmt {
	switch s := s.(type) {
	case *ast.AssignStmt:
		c := *s
		c.Lhs = p.exprs(s.Lhs)
		c.Rhs = p.exprs(s.Rhs)
		if at.IsValid() {
			c.Lhs[0] = leftAt(c.Lhs[0], at)
		}
		return &c
	case *ast.ExprStmt:
		x := p.expr(s.X)
		if at.IsValid() {
			x = leftAt(x, at)
		}
		return &ast.ExprStmt{X: x}
	case *ast.ReturnStmt:
		c := *s
		c.Return = at
		c.Results = p.exprs(s.Results)
		return &c
	case *ast.IfStmt: // inside a func literal written on one line
		c := *s
		c.If = at
		if s.Init != nil {
			c.Init = p.simpleAt(s.Init, token.NoPos)
		}
		c.Cond = p.expr(s.Cond)
		c.Body = p.simpleAt(s.Body, token.NoPos).(*ast.BlockStmt)
		if s.Else != nil {
			c.Else = p.simpleAt(s.Else, token.NoPos)
		}
		return &c
	case *ast.BlockStmt:
		c := *s
		c.List = make([]ast.Stmt, len(s.List))
		for i, st := range s.List {
			c.List[i] = p.simpleAt(st, token.NoPos)
		}
		return &c
	case *ast.DeferStmt:
		return &ast.DeferStmt{Defer: at, Call: p.expr(s.Call).(*ast.CallExpr)}
	case *ast.GoStmt:
		return &ast.GoStmt{Go: at, Call: p.expr(s.Call).(*ast.CallExpr)}
	case *ast.IncDecStmt:
		c := *s
		if at.IsValid() {
			c.X = leftAt(s.X, at)
		}
		return &c
	case *ast.BranchStmt:
		c := *s
		c.TokPos = at
		return &c
	case *ast.DeclStmt:
		g := *s.Decl.(*ast.GenDecl)
		g.TokPos = at
		specs := make([]ast.Spec, len(g.Specs))
		for i, sp := range g.Specs {
			if v, ok := sp.(*ast.ValueSpec); ok {
				vc := *v
				vc.Values = p.exprs(v.Values)
				sp = &vc
			}
			specs[i] = sp
		}
		g.Specs = specs
		return &ast.DeclStmt{Decl: &g}
	case *ast.EmptyStmt:
		c := *s
		c.Semicolon = at
		return &c
	}
	return s
}

func (p *placer) exprs(xs []ast.Expr) []ast.Expr {
	if xs == nil { // the printer writes = for a non-nil empty Values
		return nil
	}
	out := make([]ast.Expr, 0, len(xs))
	for _, x := range xs {
		if id, ok := x.(*ast.Ident); ok && !token.IsIdentifier(id.Name) {
			if list := leafXs(id.Name); len(list) > 1 {
				out = append(out, p.exprs(list)...)
				continue
			}
		}
		out = append(out, p.expr(x))
	}
	return out
}

// expr copies x along the paths to func literals whose bodies toAST built, placing those bodies.
func (p *placer) expr(x ast.Expr) ast.Expr {
	switch x := x.(type) {
	case *ast.FuncLit:
		c := *x
		if x.Body == nil || x.Body.Lbrace != builtBlock { // built whole, one line: header and braces on the current line
			at := p.file.LineStart(p.line)
			t := *x.Type
			t.Func = at
			b := *x.Body
			b.Lbrace, b.Rbrace = at, at
			b.List = make([]ast.Stmt, len(x.Body.List))
			for i, s := range x.Body.List { // a nested literal needs its header on this line too, or it breaks and so does this one
				b.List[i] = p.simpleAt(s, token.NoPos)
			}
			c.Type, c.Body = &t, &b
			return &c
		}
		c.Body = p.block(x.Body, p.file.LineStart(p.line))
		return &c
	case *ast.CallExpr:
		c := *x
		c.Fun = p.expr(x.Fun)
		if n := len(x.Args); n > 0 && !x.Ellipsis.IsValid() { // a spread still written as text
			if id, ok := x.Args[n-1].(*ast.Ident); ok && strings.HasSuffix(id.Name, "...") {
				if list := leafXs(strings.TrimSuffix(id.Name, "...")); list != nil {
					c.Args = append(p.exprs(x.Args[:n-1]), p.exprs(list)...)
					c.Ellipsis = p.here()
					return &c
				}
			}
		}
		c.Args = p.exprs(x.Args)
		if x.Ellipsis.IsValid() { // spreadCall's marker position 1 would read as the file's first line; after the arguments' lines
			c.Ellipsis = p.here()
		}
		return &c
	case *closureExpr:
		return p.expr(x.FuncLit)
	case *ast.Ident:
		if !token.IsIdentifier(x.Name) {
			if r := leafX(x.Name); r != nil {
				return p.expr(r)
			}
		}
		p.line += strings.Count(x.Name, "\n") // a closure still written as text: the printer counts its lines
		return x
	case *ast.IndexExpr:
		c := *x
		c.X = p.expr(x.X)
		return &c
	case *ast.ParenExpr:
		c := *x
		c.X = p.expr(x.X)
		return &c
	case *ast.UnaryExpr:
		c := *x
		c.X = p.expr(x.X)
		return &c
	}
	return p.exprMore(x)
}

func (p *placer) exprMore(x ast.Expr) ast.Expr {
	switch x := x.(type) {
	case *ast.TypeAssertExpr:
		c := *x
		c.X = p.expr(x.X)
		if x.Type != nil {
			c.Type = oneLineType(x.Type, p.here())
		}
		return &c
	case *ast.SelectorExpr:
		c := *x
		c.X = p.expr(x.X)
		return &c
	case *ast.BinaryExpr:
		c := *x
		c.X, c.Y = p.expr(x.X), p.expr(x.Y)
		return &c
	case *ast.KeyValueExpr:
		c := *x
		c.Value = p.expr(x.Value)
		return &c
	case *ast.CompositeLit:
		c := *x
		if x.Lbrace != multiLine {
			c.Elts = p.exprs(x.Elts)
			return &c
		}
		c.Lbrace = p.here()
		c.Elts = make([]ast.Expr, len(x.Elts))
		for i, e := range x.Elts {
			at := p.next()
			c.Elts[i] = leftAt(p.expr(e), at)
		}
		c.Rbrace = p.next()
		return &c
	case *ast.StarExpr:
		c := *x
		c.X = p.expr(x.X)
		return &c
	case *ast.SliceExpr:
		c := *x
		c.X = p.expr(x.X)
		return &c
	case *ast.IndexListExpr:
		c := *x
		c.X = p.expr(x.X)
		return &c
	}
	return x
}

// leftAt copies x along its leftmost path, giving the first token position at.
func leftAt(x ast.Expr, at token.Pos) ast.Expr {
	switch x := x.(type) {
	case *ast.Ident:
		c := *x
		c.NamePos = at
		return &c
	case *ast.BasicLit:
		c := *x
		c.ValuePos = at
		return &c
	case *ast.CallExpr:
		c := *x
		c.Fun = leftAt(x.Fun, at)
		return &c
	case *ast.SelectorExpr:
		c := *x
		c.X = leftAt(x.X, at)
		return &c
	case *ast.IndexExpr:
		c := *x
		c.X = leftAt(x.X, at)
		return &c
	case *ast.IndexListExpr:
		c := *x
		c.X = leftAt(x.X, at)
		return &c
	case *ast.SliceExpr:
		c := *x
		c.X = leftAt(x.X, at)
		return &c
	case *ast.TypeAssertExpr:
		c := *x
		c.X = leftAt(x.X, at)
		return &c
	case *ast.BinaryExpr:
		c := *x
		c.X = leftAt(x.X, at)
		return &c
	case *ast.KeyValueExpr:
		c := *x
		c.Key = leftAt(x.Key, at)
		return &c
	case *ast.ParenExpr:
		c := *x
		c.Lparen = at
		return &c
	case *ast.StarExpr:
		c := *x
		c.Star = at
		return &c
	case *ast.UnaryExpr:
		c := *x
		c.OpPos = at
		return &c
	case *ast.CompositeLit:
		c := *x
		if x.Type != nil {
			c.Type = leftAt(x.Type, at)
		} else {
			c.Lbrace = at
		}
		return &c
	case *ast.FuncLit:
		c := *x
		t := *x.Type
		t.Func = at
		c.Type = &t
		return &c
	case *ast.ArrayType:
		c := *x
		c.Lbrack = at
		return &c
	case *ast.MapType:
		c := *x
		c.Map = at
		return &c
	}
	return x
}

// oneLineType copies a built interface or struct type with its braces on line at: NoPos braces print one member per line.
func oneLineType(x ast.Expr, at token.Pos) ast.Expr {
	switch t := x.(type) {
	case *ast.InterfaceType:
		if !t.Methods.Opening.IsValid() {
			c, m := *t, *t.Methods
			m.Opening, m.Closing = at, at
			c.Methods = &m
			return &c
		}
	case *ast.StructType:
		if !t.Fields.Opening.IsValid() {
			c, f := *t, *t.Fields
			f.Opening, f.Closing = at, at
			c.Fields = &f
			return &c
		}
	}
	return x
}
