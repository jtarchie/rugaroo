package compiler

import (
	"fmt"
	"go/ast"
	"go/token"
	"strconv"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// RUGAROO_DYN_COUNT is a measurement build: the site key matches RUGAROO_UNTYPED_REPORT's site lines so the two join, and nothing is emitted when unset.

// ponytail: plain `rbDyn_hits[id]++` loses increments when goroutines race on a site; atomic adds if a threaded program needs exact counts (never a lock).
func (f *fctx) dynHit(n parser.Node, what string, recv ast.Expr) ast.Expr {
	c := f.c
	if !c.env.DynCount || f.pass != 2 {
		return recv
	}
	key := f.posOf(n).String() + " " + what
	id, ok := c.dynHitIDs[key]
	if !ok {
		if c.dynHitIDs == nil {
			c.dynHitIDs = map[string]int{}
		}
		id = len(c.dynHitKeys)
		c.dynHitIDs[key] = id
		c.dynHitKeys = append(c.dynHitKeys, key)
	}
	return goCall("rbDyn_hit", "", intLit(strconv.Itoa(id)), recv)
}

// The write at exit rides on rbProfileStop, the one hook rbFinish calls after at_exit, so the prelude stays untouched; a -profile-out build sets it too and the two do not combine.
func (c *Compiler) emitDynHits() {
	hits, idv, v, b, n, site := id("rbDyn_hits"), id("id"), id("v"), id("b"), id("n"), id("site")
	c.decl(varDeclOf("rbDyn_hits", &ast.ArrayType{Len: intLit(strconv.Itoa(max(len(c.dynHitKeys), 1))), Elt: id("uint64")}, nil), true, "")
	c.decl(c.funcOf("", "rbDyn_hit", "", "id int, v any", "any", &ast.IncDecStmt{X: &ast.IndexExpr{X: hits, Index: idv}, Tok: token.INC}, retX(v)), false, "")
	keys := make([]ast.Expr, len(c.dynHitKeys))
	for i, k := range c.dynHitKeys {
		keys[i] = strLit(k)
	}
	c.decl(varDeclOf("rbDyn_hitSites", nil, linesLit(&ast.ArrayType{Len: &ast.Ellipsis{}, Elt: id("string")}, keys)), false, "")
	app := func(x ast.Expr) ast.Stmt { return assign(xs(b), goCall("append", "", b, x)) }
	path := id("path")
	stop := blockLit("()",
		define(xs(path), goCall("os.Getenv", "", strLit("RUGAROO_DYN_HITS"))),
		ifThen(nil, &ast.BinaryExpr{X: path, Op: token.EQL, Y: strLit("")}, &ast.ReturnStmt{}),
		&ast.DeclStmt{Decl: &ast.GenDecl{Tok: token.VAR, Specs: []ast.Spec{&ast.ValueSpec{Names: []*ast.Ident{b}, Type: typeX("[]byte")}}}},
		&ast.RangeStmt{Key: idv, Value: site, Tok: token.DEFINE, X: id("rbDyn_hitSites"), Body: &ast.BlockStmt{List: []ast.Stmt{
			ifThen(define(xs(n), &ast.IndexExpr{X: hits, Index: idv}), &ast.BinaryExpr{X: n, Op: token.GTR, Y: intLit("0")},
				assign(xs(b), goCall("strconv.AppendInt", "", b, goCall("int64", "", idv), intLit("10"))),
				app(goExpr("' '")),
				assign(xs(b), goCall("strconv.AppendUint", "", b, n, intLit("10"))),
				app(goExpr("' '")),
				assign(xs(b), spreadCall(id("append"), b, site)),
				app(goExpr(`'\n'`))),
		}}},
		assign(xs(id("_")), goCall("os.WriteFile", "", path, b, intLit("0o644"))))
	c.decl(varDeclOf("_", nil, callOf(blockLit("() bool", assign(xs(id("rbProfileStop")), stop), retX(id("true"))))), false, "")
}

// kwShape is a dynamic call's keyword shape for its RUGAROO_DYN_COUNT key: " kw=N" for N literal keywords, " kwsplat" when a **h is among them, "" for none.
func kwShape(args []parser.Node) string {
	for _, a := range args {
		kh, ok := a.(*parser.KeywordHashNode)
		if !ok {
			continue
		}
		for _, el := range kh.Elements {
			if _, sp := el.(*parser.AssocSplatNode); sp {
				return " kwsplat"
			}
		}
		return fmt.Sprintf(" kw=%d", len(kh.Elements))
	}
	return ""
}
