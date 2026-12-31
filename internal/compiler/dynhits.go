package compiler

import (
	"fmt"
	"go/ast"
	goparser "go/parser"
	"go/token"
	"slices"
	"strconv"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// RUGAROO_DYN_COUNT is a measurement build: the site key matches RUGAROO_UNTYPED_REPORT's site lines so the two join, and nothing is emitted when unset. RUGAROO_DYN_COUNT=types also counts the Go type of each receiver, what an inference rule at that site would have to say (scripts/untyped-profile joins the two).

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
	count := []ast.Stmt{&ast.IncDecStmt{X: &ast.IndexExpr{X: hits, Index: idv}, Tok: token.INC}, retX(v)}
	if c.env.DynTypes {
		c.decl(varDeclOf("rbDyn_types", typeX("map[int]map[string]uint64"), nil), true, "")
		c.decl(varDeclOf("rbDyn_typesMu", typeX("sync.Mutex"), nil), true, "")
		count = parsedBody(dynTypesCount)
	}
	c.decl(c.funcOf("", "rbDyn_hit", "", "id int, v any", "any", count...), false, "")
	keys := make([]ast.Expr, len(c.dynHitKeys))
	for i, k := range c.dynHitKeys {
		keys[i] = strLit(k)
	}
	c.decl(varDeclOf("rbDyn_hitSites", nil, linesLit(&ast.ArrayType{Len: &ast.Ellipsis{}, Elt: id("string")}, keys)), false, "")
	app := func(x ast.Expr) ast.Stmt { return assign(xs(b), goCall("append", "", b, x)) }
	path := id("path")
	var types []ast.Stmt
	if c.env.DynTypes {
		types = parsedBody(dynTypesWrite)
	}
	stop := blockLit("()",
		define(xs(path), goCall("os.Getenv", "", strLit("RUGAROO_DYN_HITS"))),
		ifThen(nil, &ast.BinaryExpr{X: path, Op: token.EQL, Y: strLit("")}, &ast.ReturnStmt{}),
		&ast.DeclStmt{Decl: &ast.GenDecl{Tok: token.VAR, Specs: []ast.Spec{&ast.ValueSpec{Names: []*ast.Ident{b}, Type: typeX("[]byte")}}}},
		&ast.RangeStmt{Key: idv, Value: site, Tok: token.DEFINE, X: id("rbDyn_hitSites"), Body: &ast.BlockStmt{List: []ast.Stmt{
			ifThen(define(xs(n), &ast.IndexExpr{X: hits, Index: idv}), &ast.BinaryExpr{X: n, Op: token.GTR, Y: intLit("0")}, slices.Concat([]ast.Stmt{
				assign(xs(b), goCall("strconv.AppendInt", "", b, goCall("int64", "", idv), intLit("10"))),
				app(goExpr("' '")),
				assign(xs(b), goCall("strconv.AppendUint", "", b, n, intLit("10"))),
				app(goExpr("' '")),
				assign(xs(b), spreadCall(id("append"), b, site)),
			}, types, []ast.Stmt{app(goExpr(`'\n'`))})...),
		}}},
		assign(xs(id("_")), goCall("os.WriteFile", "", path, b, intLit("0o644"))))
	c.decl(varDeclOf("_", nil, callOf(blockLit("() bool", assign(xs(id("rbProfileStop")), stop), retX(id("true"))))), false, "")
}

// The lock keeps a threaded program's map writes legal; %T is the type any inferred slot would have.
const dynTypesCount = `rbDyn_typesMu.Lock()
	defer rbDyn_typesMu.Unlock()
	rbDyn_hits[id]++
	if rbDyn_types == nil {
		rbDyn_types = map[int]map[string]uint64{}
	}
	if rbDyn_types[id] == nil {
		rbDyn_types[id] = map[string]uint64{}
	}
	rbDyn_types[id][fmt.Sprintf("%T", v)]++
	return v`

// Each type follows the site as "\ttype=count": a Go type may hold spaces and commas, never a tab.
const dynTypesWrite = `for t, k := range rbDyn_types[id] {
		b = append(b, "\t"+t+"="...)
		b = strconv.AppendUint(b, k, 10)
	}`

// parsedBody is the statements of a fixed Go text.
func parsedBody(src string) []ast.Stmt {
	f, err := goparser.ParseFile(token.NewFileSet(), "", "package p\nfunc _() {\n"+src+"\n}\n", goparser.SkipObjectResolution)
	if err != nil {
		panic(fmt.Sprintf("rugaroo: %v in %q", err, src))
	}
	fd, _ := f.Decls[0].(*ast.FuncDecl)
	noPos(fd)
	return fd.Body.List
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
