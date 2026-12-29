package compiler

import (
	"go/ast"
	"go/token"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// countedLoopHead: Go does not inline a loop body past its budget into an iterator, so each element of times/upto/downto/(a..b).each was an indirect closure call (decision 387).
func (f *fctx) countedLoopHead(n *parser.CallNode, e *entry, recv expr, codes []string, names blockParams, goParams []string) (ast.Stmt, []ast.Stmt) {
	m := e.M
	if m.Owner == nil || m.File == nil || !m.File.isPrelude() || len(goParams) > 1 {
		return nil, nil
	}
	gp := "_"
	if len(goParams) == 1 {
		gp = goParams[0]
	}
	if h, pre := f.zipLoopHead(m, recv, codes, gp); h != nil {
		return h, pre
	}
	switch {
	case m.Owner == f.c.classes["Integer"] && m.Name == "times" && len(codes) == 0:
		n := f.newTmp()
		f.varDecl(n, "Integer", nodeOf(recv)) // typed: a literal receiver is Go's int, and Integer(x) of an Integer fails unconvert
		if gp == "_" {
			return rangeOver(nil, goExpr(n)), nil
		}
		return rangeOver([]string{gp}, goExpr(n)), nil // a range over an int copies: the block may assign its param
	case m.Owner == f.c.classes["Integer"] && (m.Name == "upto" || m.Name == "downto") && len(codes) == 1:
		if gp = f.countedVar(n, names, gp); gp == "" {
			return nil, nil
		}
		from, to := f.newTmp(), f.newTmp()
		f.emitStmt(&ast.DeclStmt{Decl: &ast.GenDecl{Tok: token.VAR, Specs: []ast.Spec{&ast.ValueSpec{Names: []*ast.Ident{ast.NewIdent(from), ast.NewIdent(to)}, Type: ast.NewIdent("Integer"), Values: []ast.Expr{xOf(recv), goExpr(codes[0])}}}}})
		if m.Name == "upto" { // gp >= from: past MaxInt gp++ wraps below it
			return countedFor(gp, goExpr(from), binX(binX(goExpr(gp), token.LEQ, goExpr(to)), token.LAND, binX(goExpr(gp), token.GEQ, goExpr(from))), token.INC), nil
		}
		return countedFor(gp, goExpr(from), binX(binX(goExpr(gp), token.GEQ, goExpr(to)), token.LAND, binX(goExpr(gp), token.LEQ, goExpr(from))), token.DEC), nil
	case m.Owner == f.c.classes["Range"] && m.Name == "each" && len(codes) == 0 && isClass(rangeElem(recv.typ), "Integer"):
		rn := rangeLiteral(n.Receiver)
		if rn == nil || rn.Left == nil || rn.Right == nil || !f.integerNode(rn.Right) {
			return nil, nil // endless, beginless, `1..Float::INFINITY` (prime's sieve: an inf flag, e unset) or a Range value: rbRangeEach knows its flags
		}
		if gp = f.countedVar(n, names, gp); gp == "" {
			return nil, nil
		}
		r, from, to := f.newTmp(), f.newTmp(), f.newTmp()
		f.define(goExpr(r), nodeOf(recv))
		f.emitStmt(&ast.AssignStmt{Lhs: []ast.Expr{goExpr(from), goExpr(to)}, Tok: token.DEFINE, Rhs: []ast.Expr{selX(goExpr(r), "b"), selX(goExpr(r), "e")}}) // locals, not the struct's fields: Go reloaded them every iteration
		if rn.IsEXCLUDE_END() {
			return countedFor(gp, goExpr(from), binX(goExpr(gp), token.LSS, goExpr(to)), token.INC), nil
		}
		return countedFor(gp, goExpr(from), binX(binX(goExpr(gp), token.LEQ, goExpr(to)), token.LAND, binX(goExpr(gp), token.GEQ, goExpr(from))), token.INC), nil
	}
	return nil, nil
}

// countedVar: a block that assigns its param keeps the iterator, as Ruby's next element ignores that write.
func (f *fctx) countedVar(n *parser.CallNode, names blockParams, gp string) string {
	if gp == "_" {
		return f.newTmp()
	}
	if blk, ok := n.Block.(*parser.BlockNode); !ok || len(names) != 1 || assignsLocal(blk.Body, names[0].Name) {
		return ""
	}
	return gp
}

func rangeElem(t Type) Type {
	if c, ok := t.(TClass); ok && c.C.RubyName == "Range" && len(c.Args) == 1 {
		return c.Args[0]
	}
	return nil
}

// rangeLiteral is n as a Range literal, through parentheses.
func rangeLiteral(n parser.Node) *parser.RangeNode {
	for {
		switch x := n.(type) {
		case *parser.RangeNode:
			return x
		case *parser.ParenthesesNode:
			s, ok := x.Body.(*parser.StatementsNode)
			if !ok || len(s.Body) != 1 {
				return nil
			}
			n = s.Body[0]
		default:
			return nil
		}
	}
}

// integerNode: n's value is an Integer (a range's end that the counted loop can compare against).
func (f *fctx) integerNode(n parser.Node) bool {
	var e expr
	f.probe(func() { e = f.genExpr(n, nil) })
	return isClass(e.typ, "Integer")
}

// countedFor is for gp := from; cond; gp++ (or gp--).
func countedFor(gp string, from ast.Expr, cond ast.Expr, inc token.Token) *ast.ForStmt {
	return &ast.ForStmt{
		Init: &ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent(gp)}, Tok: token.DEFINE, Rhs: []ast.Expr{from}},
		Cond: cond, Post: &ast.IncDecStmt{X: ast.NewIdent(gp), Tok: inc}, Body: &ast.BlockStmt{},
	}
}

// rangeOver is for k, v := range x; with no vars, for range x.
func rangeOver(vars []string, x ast.Expr) *ast.RangeStmt {
	s := &ast.RangeStmt{X: x, Body: &ast.BlockStmt{}}
	if len(vars) > 0 {
		s.Key, s.Tok = ast.NewIdent(vars[0]), token.DEFINE
	}
	if len(vars) > 1 {
		s.Value = ast.NewIdent(vars[1])
	}
	return s
}

// binX is x op y.
func binX(x ast.Expr, op token.Token, y ast.Expr) *ast.BinaryExpr {
	return &ast.BinaryExpr{X: x, Op: op, Y: y}
}

// rangeVars splits a range's "k, v" list; blank binds none.
func rangeVars(vars string) []string {
	if strings.TrimSpace(vars) == "" {
		return nil
	}
	return strings.Split(vars, ", ")
}
