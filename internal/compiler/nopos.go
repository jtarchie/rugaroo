package compiler

import (
	"fmt"
	"go/ast"
	goparser "go/parser"
	"go/token"
	"strings"
)

// noPos clears the positions go/parser gave a node: placed into a synthetic file, they would read as its first line.
func noPos(n ast.Node) {
	ast.Inspect(n, func(n ast.Node) bool {
		noPosExpr(n)
		noPosStmt(n)
		return true
	})
}

// spread keeps a call's ... valid without a real position.
func spread(p token.Pos) token.Pos {
	if p.IsValid() {
		return 1
	}
	return token.NoPos
}

func noPosExpr(n ast.Node) {
	switch x := n.(type) {
	case *ast.Ident:
		x.NamePos = token.NoPos
	case *ast.BasicLit:
		x.ValuePos, x.ValueEnd = token.NoPos, token.NoPos
	case *ast.CallExpr:
		x.Lparen, x.Rparen, x.Ellipsis = token.NoPos, token.NoPos, spread(x.Ellipsis)
	case *ast.IndexExpr:
		x.Lbrack, x.Rbrack = token.NoPos, token.NoPos
	case *ast.IndexListExpr:
		x.Lbrack, x.Rbrack = token.NoPos, token.NoPos
	case *ast.SliceExpr:
		x.Lbrack, x.Rbrack = token.NoPos, token.NoPos
	case *ast.TypeAssertExpr:
		x.Lparen, x.Rparen = token.NoPos, token.NoPos
	case *ast.StarExpr:
		x.Star = token.NoPos
	case *ast.UnaryExpr:
		x.OpPos = token.NoPos
	case *ast.BinaryExpr:
		x.OpPos = token.NoPos
	case *ast.ParenExpr:
		x.Lparen, x.Rparen = token.NoPos, token.NoPos
	case *ast.KeyValueExpr:
		x.Colon = token.NoPos
	case *ast.CompositeLit:
		x.Lbrace, x.Rbrace = token.NoPos, token.NoPos
	case *ast.FuncType:
		x.Func = token.NoPos
	case *ast.FieldList:
		x.Opening, x.Closing = token.NoPos, token.NoPos
	case *ast.ArrayType:
		x.Lbrack = token.NoPos
	case *ast.MapType:
		x.Map = token.NoPos
	case *ast.ChanType:
		x.Begin, x.Arrow = token.NoPos, token.NoPos
	case *ast.InterfaceType:
		x.Interface = token.NoPos
	case *ast.StructType:
		x.Struct = token.NoPos
	case *ast.Ellipsis:
		x.Ellipsis = token.NoPos
	case *ast.BlockStmt:
		x.Lbrace, x.Rbrace = token.NoPos, token.NoPos
	}
}

func noPosStmt(n ast.Node) {
	switch s := n.(type) {
	case *ast.AssignStmt:
		s.TokPos = token.NoPos
	case *ast.ReturnStmt:
		s.Return = token.NoPos
	case *ast.IfStmt:
		s.If = token.NoPos
	case *ast.ForStmt:
		s.For = token.NoPos
	case *ast.RangeStmt:
		s.For, s.TokPos, s.Range = token.NoPos, token.NoPos, token.NoPos
	case *ast.SwitchStmt:
		s.Switch = token.NoPos
	case *ast.TypeSwitchStmt:
		s.Switch = token.NoPos
	case *ast.CaseClause:
		s.Case, s.Colon = token.NoPos, token.NoPos
	case *ast.DeferStmt:
		s.Defer = token.NoPos
	case *ast.GoStmt:
		s.Go = token.NoPos
	case *ast.BranchStmt:
		s.TokPos = token.NoPos
	case *ast.IncDecStmt:
		s.TokPos = token.NoPos
	case *ast.GenDecl:
		s.TokPos, s.Lparen, s.Rparen = token.NoPos, token.NoPos, token.NoPos
	case *ast.LabeledStmt:
		s.Colon = token.NoPos
	case *ast.EmptyStmt:
		s.Semicolon = token.NoPos
	case *ast.SendStmt:
		s.Arrow = token.NoPos
	}
}

// cloner copies a placed tree whole, since built trees share nodes, and gives each unplaced token the position before it: the pruner and inliners read Pos and End as a parse sets them.
type cloner struct {
	cur    token.Pos
	leaf   bool
	parsed map[string]ast.Expr // a text leaf's expression, nil when it is not one
}

// text is a leaf the placer left as text, parsed as the index of _[leaf]: Go text written in one piece prints as the parse of it would.
func (c *cloner) text(s string) ast.Expr {
	if x, ok := c.parsed[s]; ok {
		return x
	}
	var x ast.Expr
	if !strings.Contains(s, "\n") && !strings.Contains(s, "/") {
		ix, err := goparser.ParseExpr("_[" + s + "]") // a type argument list is one leaf too
		switch ix.(type) {
		case *ast.IndexListExpr, *ast.IndexExpr:
			if err == nil {
				noPos(ix)
				x = ix
			}
		}
	}
	c.parsed[s] = x
	return x
}

func (c *cloner) at(p *token.Pos) {
	if p.IsValid() {
		c.cur = *p
		return
	}
	*p = c.cur
}

func (c *cloner) id(x *ast.Ident) *ast.Ident {
	if x == nil {
		return nil
	}
	if !token.IsIdentifier(x.Name) {
		c.leaf = true
	}
	n := &ast.Ident{NamePos: x.NamePos, Name: x.Name}
	c.at(&n.NamePos)
	return n
}

func (c *cloner) ids(xs []*ast.Ident) []*ast.Ident {
	if xs == nil {
		return nil
	}
	out := make([]*ast.Ident, len(xs))
	for i, x := range xs {
		out[i] = c.id(x)
	}
	return out
}

func (c *cloner) xs(xs []ast.Expr) []ast.Expr {
	if xs == nil {
		return nil
	}
	out := make([]ast.Expr, len(xs))
	for i, x := range xs {
		out[i] = c.x(x)
	}
	return out
}

func (c *cloner) lit(x *ast.BasicLit) *ast.BasicLit {
	if x == nil {
		return nil
	}
	n := *x
	c.at(&n.ValuePos)
	return &n
}

func (c *cloner) fields(fl *ast.FieldList) *ast.FieldList {
	if fl == nil {
		return nil
	}
	n := *fl
	c.at(&n.Opening)
	if fl.List != nil {
		n.List = make([]*ast.Field, len(fl.List))
		for i, f := range fl.List {
			g := *f
			g.Names = c.ids(f.Names)
			g.Type = c.x(f.Type)
			g.Tag = c.lit(f.Tag)
			n.List[i] = &g
		}
	}
	c.at(&n.Closing)
	return &n
}

func (c *cloner) funcType(t *ast.FuncType) *ast.FuncType {
	if t == nil {
		return nil
	}
	n := *t
	c.at(&n.Func)
	n.TypeParams = c.fields(t.TypeParams)
	n.Params = c.fields(t.Params)
	n.Results = c.fields(t.Results)
	return &n
}

func (c *cloner) x(x ast.Expr) ast.Expr {
	switch x := x.(type) {
	case nil:
		return nil
	case *ast.Ident:
		if !token.IsIdentifier(x.Name) {
			if r, ok := c.text(x.Name).(*ast.IndexExpr); ok {
				pos := x.NamePos
				c.at(&pos)
				return c.x(r.Index)
			}
		}
		return c.id(x)
	case *ast.BasicLit:
		return c.lit(x)
	case *ast.CallExpr:
		n := *x
		n.Fun = c.x(x.Fun)
		c.at(&n.Lparen)
		n.Args = c.xs(x.Args)
		if n.Ellipsis.IsValid() {
			c.at(&n.Ellipsis)
		}
		c.at(&n.Rparen)
		return &n
	case *ast.SelectorExpr:
		n := *x
		n.X = c.x(x.X)
		n.Sel = c.id(x.Sel)
		return &n
	case *ast.CompositeLit:
		n := *x
		n.Type = c.x(x.Type)
		c.at(&n.Lbrace)
		n.Elts = c.xs(x.Elts)
		c.at(&n.Rbrace)
		return &n
	case *ast.FuncLit:
		n := *x
		n.Type = c.funcType(x.Type)
		n.Body = c.block(x.Body)
		return &n
	case *ast.ParenExpr:
		n := *x
		c.at(&n.Lparen)
		n.X = c.x(x.X)
		c.at(&n.Rparen)
		return &n
	case *ast.IndexExpr:
		if id, ok := x.Index.(*ast.Ident); ok && !token.IsIdentifier(id.Name) {
			if il, ok := c.text(id.Name).(*ast.IndexListExpr); ok {
				n := &ast.IndexListExpr{X: c.x(x.X), Lbrack: x.Lbrack}
				c.at(&n.Lbrack)
				n.Indices = c.xs(il.Indices)
				n.Rbrack = x.Rbrack
				c.at(&n.Rbrack)
				return n
			}
		}
		n := *x
		n.X = c.x(x.X)
		c.at(&n.Lbrack)
		n.Index = c.x(x.Index)
		c.at(&n.Rbrack)
		return &n
	case *ast.IndexListExpr:
		n := *x
		n.X = c.x(x.X)
		c.at(&n.Lbrack)
		n.Indices = c.xs(x.Indices)
		c.at(&n.Rbrack)
		return &n
	}
	return c.xMore(x)
}

func (c *cloner) xMore(x ast.Expr) ast.Expr {
	switch x := x.(type) {
	case *ast.SliceExpr:
		n := *x
		n.X = c.x(x.X)
		c.at(&n.Lbrack)
		n.Low, n.High, n.Max = c.x(x.Low), c.x(x.High), c.x(x.Max)
		c.at(&n.Rbrack)
		return &n
	case *ast.TypeAssertExpr:
		n := *x
		n.X = c.x(x.X)
		c.at(&n.Lparen)
		n.Type = c.x(x.Type)
		c.at(&n.Rparen)
		return &n
	case *ast.StarExpr:
		n := *x
		c.at(&n.Star)
		n.X = c.x(x.X)
		return &n
	case *ast.UnaryExpr:
		n := *x
		c.at(&n.OpPos)
		n.X = c.x(x.X)
		return &n
	case *ast.BinaryExpr:
		n := *x
		n.X = c.x(x.X)
		c.at(&n.OpPos)
		n.Y = c.x(x.Y)
		return &n
	case *ast.KeyValueExpr:
		n := *x
		n.Key = c.x(x.Key)
		c.at(&n.Colon)
		n.Value = c.x(x.Value)
		return &n
	}
	return c.typ(x)
}

func (c *cloner) typ(x ast.Expr) ast.Expr {
	switch x := x.(type) {
	case *ast.ArrayType:
		n := *x
		c.at(&n.Lbrack)
		n.Len = c.x(x.Len)
		n.Elt = c.x(x.Elt)
		return &n
	case *ast.StructType:
		n := *x
		c.at(&n.Struct)
		n.Fields = c.fields(x.Fields)
		return &n
	case *ast.FuncType:
		return c.funcType(x)
	case *ast.InterfaceType:
		n := *x
		c.at(&n.Interface)
		n.Methods = c.fields(x.Methods)
		return &n
	case *ast.MapType:
		n := *x
		c.at(&n.Map)
		n.Key = c.x(x.Key)
		n.Value = c.x(x.Value)
		return &n
	case *ast.ChanType:
		n := *x
		c.at(&n.Begin)
		n.Value = c.x(x.Value)
		return &n
	case *ast.Ellipsis:
		n := *x
		c.at(&n.Ellipsis)
		n.Elt = c.x(x.Elt)
		return &n
	}
	panic(fmt.Sprintf("rugaroo: cloning %T", x))
}

func (c *cloner) block(b *ast.BlockStmt) *ast.BlockStmt {
	if b == nil {
		return nil
	}
	n := *b
	c.at(&n.Lbrace)
	n.List = c.stmts(b.List)
	c.at(&n.Rbrace)
	return &n
}

func (c *cloner) stmts(list []ast.Stmt) []ast.Stmt {
	if list == nil {
		return nil
	}
	out := make([]ast.Stmt, len(list))
	for i, s := range list {
		out[i] = c.stmt(s)
	}
	return out
}

func (c *cloner) stmt(s ast.Stmt) ast.Stmt {
	switch s := s.(type) {
	case nil:
		return nil
	case *ast.ExprStmt:
		return &ast.ExprStmt{X: c.x(s.X)}
	case *ast.AssignStmt:
		n := *s
		n.Lhs = c.xs(s.Lhs)
		c.at(&n.TokPos)
		n.Rhs = c.xs(s.Rhs)
		return &n
	case *ast.ReturnStmt:
		n := *s
		c.at(&n.Return)
		n.Results = c.xs(s.Results)
		return &n
	case *ast.BlockStmt:
		return c.block(s)
	case *ast.IfStmt:
		n := *s
		c.at(&n.If)
		n.Init = c.stmt(s.Init)
		n.Cond = c.x(s.Cond)
		n.Body = c.block(s.Body)
		n.Else = c.stmt(s.Else)
		return &n
	case *ast.CaseClause:
		n := *s
		c.at(&n.Case)
		n.List = c.xs(s.List)
		c.at(&n.Colon)
		n.Body = c.stmts(s.Body)
		return &n
	case *ast.SwitchStmt:
		n := *s
		c.at(&n.Switch)
		n.Init = c.stmt(s.Init)
		n.Tag = c.x(s.Tag)
		n.Body = c.block(s.Body)
		return &n
	case *ast.TypeSwitchStmt:
		n := *s
		c.at(&n.Switch)
		n.Init = c.stmt(s.Init)
		n.Assign = c.stmt(s.Assign)
		n.Body = c.block(s.Body)
		return &n
	case *ast.ForStmt:
		n := *s
		c.at(&n.For)
		n.Init = c.stmt(s.Init)
		n.Cond = c.x(s.Cond)
		n.Post = c.stmt(s.Post)
		n.Body = c.block(s.Body)
		return &n
	case *ast.RangeStmt:
		n := *s
		c.at(&n.For)
		n.Key, n.Value = c.x(s.Key), c.x(s.Value)
		if n.Key != nil {
			c.at(&n.TokPos)
		}
		c.at(&n.Range)
		n.X = c.x(s.X)
		n.Body = c.block(s.Body)
		return &n
	case *ast.DeclStmt:
		return &ast.DeclStmt{Decl: c.decl(s.Decl)}
	}
	return c.stmtMore(s)
}

func (c *cloner) stmtMore(s ast.Stmt) ast.Stmt {
	switch s := s.(type) {
	case *ast.IncDecStmt:
		n := *s
		n.X = c.x(s.X)
		c.at(&n.TokPos)
		return &n
	case *ast.BranchStmt:
		n := *s
		c.at(&n.TokPos)
		n.Label = c.id(s.Label)
		return &n
	case *ast.LabeledStmt:
		n := *s
		n.Label = c.id(s.Label)
		c.at(&n.Colon)
		n.Stmt = c.stmt(s.Stmt)
		return &n
	case *ast.DeferStmt:
		n := *s
		c.at(&n.Defer)
		n.Call = c.x(s.Call).(*ast.CallExpr)
		return &n
	case *ast.GoStmt:
		n := *s
		c.at(&n.Go)
		n.Call = c.x(s.Call).(*ast.CallExpr)
		return &n
	case *ast.EmptyStmt:
		n := *s
		c.at(&n.Semicolon)
		return &n
	case *ast.SendStmt:
		n := *s
		n.Chan = c.x(s.Chan)
		c.at(&n.Arrow)
		n.Value = c.x(s.Value)
		return &n
	case *ast.SelectStmt:
		n := *s
		c.at(&n.Select)
		n.Body = c.block(s.Body)
		return &n
	case *ast.CommClause:
		n := *s
		c.at(&n.Case)
		n.Comm = c.stmt(s.Comm)
		c.at(&n.Colon)
		n.Body = c.stmts(s.Body)
		return &n
	}
	panic(fmt.Sprintf("rugaroo: cloning %T", s))
}

func (c *cloner) decl(d ast.Decl) ast.Decl {
	switch d := d.(type) {
	case *ast.FuncDecl:
		n := *d
		c.cur = d.Type.Func // the func keyword comes before the receiver
		n.Recv = c.fields(d.Recv)
		n.Name = c.id(d.Name)
		n.Type = c.funcType(d.Type)
		n.Body = c.block(d.Body)
		return &n
	case *ast.GenDecl:
		n := *d
		c.at(&n.TokPos)
		if n.Lparen.IsValid() {
			c.at(&n.Lparen)
		}
		n.Specs = make([]ast.Spec, len(d.Specs))
		for i, s := range d.Specs {
			switch s := s.(type) {
			case *ast.ValueSpec:
				v := *s
				v.Names = c.ids(s.Names)
				v.Type = c.x(s.Type)
				v.Values = c.xs(s.Values)
				n.Specs[i] = &v
			case *ast.TypeSpec:
				t := *s
				t.Name = c.id(s.Name)
				t.TypeParams = c.fields(s.TypeParams)
				t.Type = c.x(s.Type)
				n.Specs[i] = &t
			case *ast.ImportSpec:
				m := *s
				m.Name = c.id(s.Name)
				m.Path = c.lit(s.Path)
				n.Specs[i] = &m
			}
		}
		if n.Rparen.IsValid() {
			c.at(&n.Rparen)
		}
		return &n
	}
	panic(fmt.Sprintf("rugaroo: cloning %T", d))
}
