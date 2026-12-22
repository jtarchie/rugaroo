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
	own      bool // the tree is a copy the placer edits in place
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
	c := dup(p.own, b)
	c.Lbrace = open
	c.List = p.list(b.List)
	c.Rbrace = p.next()
	return c
}

func (p *placer) list(list []ast.Stmt) []ast.Stmt {
	out := list[:0] // dropping comments only shortens it
	if !p.own {
		out = make([]ast.Stmt, 0, len(list))
	}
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
		c := dup(p.own, s)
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
		return c
	case *ast.ForStmt:
		c := dup(p.own, s)
		c.For, c.Init, c.Post = at, p.inner(s.Init), p.inner(s.Post)
		if s.Cond != nil {
			c.Cond = p.expr(s.Cond)
		}
		c.Body = p.block(s.Body, p.here())
		return c
	case *ast.RangeStmt:
		c := dup(p.own, s)
		c.For = at
		c.X = p.expr(s.X)
		c.Body = p.block(s.Body, p.here())
		return c
	case *ast.SwitchStmt:
		c := dup(p.own, s)
		c.Switch, c.Init = at, p.inner(s.Init)
		if s.Tag != nil {
			c.Tag = p.expr(s.Tag)
		}
		c.Body = p.block(s.Body, p.here())
		return c
	case *ast.TypeSwitchStmt:
		c := dup(p.own, s)
		c.Switch, c.Init, c.Assign = at, p.inner(s.Init), p.inner(s.Assign)
		c.Body = p.block(s.Body, p.here())
		return c
	case *ast.CaseClause:
		multi, list := s.Colon == multiLine, s.List
		c := dup(p.own, s)
		c.Case, c.Colon = at, at
		if multi { // one listed value per line, the first beside case
			c.List = make([]ast.Expr, len(list))
			for i, x := range list {
				if i > 0 {
					at = p.next()
				}
				c.List[i] = p.leftAt(x, at)
			}
			c.Colon = at
			c.Body = p.list(s.Body)
			return c
		}
		if list != nil { // an empty non-nil list prints case : instead of default:
			c.List = p.exprs(list)
			for i, x := range c.List {
				c.List[i] = p.oneLineType(x, at)
			}
		}
		c.Body = p.list(s.Body)
		return c
	case *ast.BlockStmt:
		return p.block(s, at)
	case *ast.LabeledStmt:
		c := dup(p.own, s)
		l := dup(p.own, s.Label)
		l.NamePos = at
		c.Label, c.Colon = l, at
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
		return c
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
		c := dup(p.own, s)
		c.Lhs = p.exprs(s.Lhs)
		c.Rhs = p.exprs(s.Rhs)
		if at.IsValid() {
			c.Lhs[0] = p.leftAt(c.Lhs[0], at)
		}
		return c
	case *ast.ExprStmt:
		x := p.expr(s.X)
		if at.IsValid() {
			x = p.leftAt(x, at)
		}
		c := dup(p.own, s)
		c.X = x
		return c
	case *ast.ReturnStmt:
		c := dup(p.own, s)
		c.Return = at
		c.Results = p.exprs(s.Results)
		return c
	case *ast.IfStmt: // inside a func literal written on one line
		c := dup(p.own, s)
		c.If = at
		if s.Init != nil {
			c.Init = p.simpleAt(s.Init, token.NoPos)
		}
		c.Cond = p.expr(s.Cond)
		c.Body = p.simpleAt(s.Body, token.NoPos).(*ast.BlockStmt)
		if s.Else != nil {
			c.Else = p.simpleAt(s.Else, token.NoPos)
		}
		return c
	case *ast.BlockStmt:
		list := s.List
		if !p.own {
			list = make([]ast.Stmt, len(s.List))
		}
		for i, st := range s.List {
			list[i] = p.simpleAt(st, token.NoPos)
		}
		c := dup(p.own, s)
		c.List = list
		return c
	case *ast.DeferStmt:
		c := dup(p.own, s)
		c.Defer, c.Call = at, p.expr(s.Call).(*ast.CallExpr)
		return c
	case *ast.GoStmt:
		c := dup(p.own, s)
		c.Go, c.Call = at, p.expr(s.Call).(*ast.CallExpr)
		return c
	case *ast.IncDecStmt:
		c := dup(p.own, s)
		if at.IsValid() {
			c.X = p.leftAt(s.X, at)
		}
		return c
	case *ast.BranchStmt:
		c := dup(p.own, s)
		c.TokPos = at
		return c
	case *ast.DeclStmt:
		g := dup(p.own, s.Decl.(*ast.GenDecl))
		g.TokPos = at
		specs := g.Specs
		if !p.own {
			specs = make([]ast.Spec, len(g.Specs))
		}
		for i, sp := range g.Specs {
			if v, ok := sp.(*ast.ValueSpec); ok {
				vc := dup(p.own, v)
				vc.Values = p.exprs(v.Values)
				sp = vc
			}
			specs[i] = sp
		}
		g.Specs = specs
		c := dup(p.own, s)
		c.Decl = g
		return c
	case *ast.EmptyStmt:
		c := dup(p.own, s)
		c.Semicolon = at
		return c
	}
	return s
}

func (p *placer) exprs(xs []ast.Expr) []ast.Expr {
	if xs == nil { // the printer writes = for a non-nil empty Values
		return nil
	}
	inPlace := p.own // until a leaf expands into several, which would overwrite what is not read yet
	out := xs[:0]
	if !inPlace {
		out = make([]ast.Expr, 0, len(xs))
	}
	for _, x := range xs {
		if id, ok := x.(*ast.Ident); ok && !token.IsIdentifier(id.Name) {
			if list := leafXs(id.Name); len(list) > 1 {
				if inPlace {
					out, inPlace = slices.Clone(out), false
				}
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
		c := dup(p.own, x)
		if x.Body == nil || x.Body.Lbrace != builtBlock { // built whole, one line: header and braces on the current line
			at := p.file.LineStart(p.line)
			t := dup(p.own, x.Type)
			t.Func = at
			b := dup(p.own, x.Body)
			b.Lbrace, b.Rbrace = at, at
			list := x.Body.List
			if !p.own {
				list = make([]ast.Stmt, len(x.Body.List))
			}
			for i, s := range x.Body.List { // a nested literal needs its header on this line too, or it breaks and so does this one
				list[i] = p.simpleAt(s, token.NoPos)
			}
			b.List = list
			c.Type, c.Body = t, b
			return c
		}
		c.Body = p.block(x.Body, p.file.LineStart(p.line))
		return c
	case *ast.CallExpr:
		c := dup(p.own, x)
		c.Fun = p.expr(x.Fun)
		if n := len(x.Args); n > 0 && !x.Ellipsis.IsValid() { // a spread still written as text
			if id, ok := x.Args[n-1].(*ast.Ident); ok && strings.HasSuffix(id.Name, "...") {
				if list := leafXs(strings.TrimSuffix(id.Name, "...")); list != nil {
					c.Args = append(p.exprs(x.Args[:n-1]), p.exprs(list)...)
					c.Ellipsis = p.here()
					return c
				}
			}
		}
		c.Args = p.exprs(x.Args)
		if x.Ellipsis.IsValid() { // spreadCall's marker position 1 would read as the file's first line; after the arguments' lines
			c.Ellipsis = p.here()
		}
		return c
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
		c := dup(p.own, x)
		c.X = p.expr(x.X)
		return c
	case *ast.ParenExpr:
		c := dup(p.own, x)
		c.X = p.expr(x.X)
		return c
	case *ast.UnaryExpr:
		c := dup(p.own, x)
		c.X = p.expr(x.X)
		return c
	}
	return p.exprMore(x)
}

func (p *placer) exprMore(x ast.Expr) ast.Expr {
	switch x := x.(type) {
	case *ast.TypeAssertExpr:
		c := dup(p.own, x)
		c.X = p.expr(x.X)
		if x.Type != nil {
			c.Type = p.oneLineType(x.Type, p.here())
		}
		return c
	case *ast.SelectorExpr:
		c := dup(p.own, x)
		c.X = p.expr(x.X)
		return c
	case *ast.BinaryExpr:
		c := dup(p.own, x)
		c.X, c.Y = p.expr(x.X), p.expr(x.Y)
		return c
	case *ast.KeyValueExpr:
		c := dup(p.own, x)
		c.Value = p.expr(x.Value)
		return c
	case *ast.CompositeLit:
		multi, elts := x.Lbrace == multiLine, x.Elts
		c := dup(p.own, x)
		if !multi {
			c.Elts = p.exprs(elts)
			return c
		}
		c.Lbrace = p.here()
		c.Elts = make([]ast.Expr, len(elts))
		for i, e := range elts {
			at := p.next()
			c.Elts[i] = p.leftAt(p.expr(e), at)
		}
		c.Rbrace = p.next()
		return c
	case *ast.StarExpr:
		c := dup(p.own, x)
		c.X = p.expr(x.X)
		return c
	case *ast.SliceExpr:
		c := dup(p.own, x)
		c.X = p.expr(x.X)
		return c
	case *ast.IndexListExpr:
		c := dup(p.own, x)
		c.X = p.expr(x.X)
		return c
	}
	return x
}

// leftAt copies x along its leftmost path, giving the first token position at.
func (p *placer) leftAt(x ast.Expr, at token.Pos) ast.Expr {
	switch x := x.(type) {
	case *ast.Ident:
		c := dup(p.own, x)
		c.NamePos = at
		return c
	case *ast.BasicLit:
		c := dup(p.own, x)
		c.ValuePos = at
		return c
	case *ast.CallExpr:
		c := dup(p.own, x)
		c.Fun = p.leftAt(x.Fun, at)
		return c
	case *ast.SelectorExpr:
		c := dup(p.own, x)
		c.X = p.leftAt(x.X, at)
		return c
	case *ast.IndexExpr:
		c := dup(p.own, x)
		c.X = p.leftAt(x.X, at)
		return c
	case *ast.IndexListExpr:
		c := dup(p.own, x)
		c.X = p.leftAt(x.X, at)
		return c
	case *ast.SliceExpr:
		c := dup(p.own, x)
		c.X = p.leftAt(x.X, at)
		return c
	case *ast.TypeAssertExpr:
		c := dup(p.own, x)
		c.X = p.leftAt(x.X, at)
		return c
	case *ast.BinaryExpr:
		c := dup(p.own, x)
		c.X = p.leftAt(x.X, at)
		return c
	case *ast.KeyValueExpr:
		c := dup(p.own, x)
		c.Key = p.leftAt(x.Key, at)
		return c
	case *ast.ParenExpr:
		c := dup(p.own, x)
		c.Lparen = at
		return c
	case *ast.StarExpr:
		c := dup(p.own, x)
		c.Star = at
		return c
	case *ast.UnaryExpr:
		c := dup(p.own, x)
		c.OpPos = at
		return c
	case *ast.CompositeLit:
		c := dup(p.own, x)
		if x.Type != nil {
			c.Type = p.leftAt(x.Type, at)
		} else {
			c.Lbrace = at
		}
		return c
	case *ast.FuncLit:
		c := dup(p.own, x)
		t := dup(p.own, x.Type)
		t.Func = at
		c.Type = t
		return c
	case *ast.ArrayType:
		c := dup(p.own, x)
		c.Lbrack = at
		return c
	case *ast.MapType:
		c := dup(p.own, x)
		c.Map = at
		return c
	}
	return x
}

// oneLineType copies a built interface or struct type with its braces on line at: NoPos braces print one member per line.
func (p *placer) oneLineType(x ast.Expr, at token.Pos) ast.Expr {
	switch t := x.(type) {
	case *ast.InterfaceType:
		if !t.Methods.Opening.IsValid() {
			c, m := dup(p.own, t), dup(p.own, t.Methods)
			m.Opening, m.Closing = at, at
			c.Methods = m
			return c
		}
	case *ast.StructType:
		if !t.Fields.Opening.IsValid() {
			c, f := dup(p.own, t), dup(p.own, t.Fields)
			f.Opening, f.Closing = at, at
			c.Fields = f
			return c
		}
	}
	return x
}
