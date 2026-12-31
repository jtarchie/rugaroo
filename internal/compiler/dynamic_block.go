package compiler

import (
	"fmt"
	"go/ast"
	"go/token"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// dynBlockable reports a block-taking method a dynamic call with a block reaches (decision 243): only names some gem
// call site sends with a block get such wrappers, and not blocks bound to another self.
func (c *Compiler) dynBlockable(name string, m *Method) bool {
	// ponytail: Kernel's (`tap`, `then`, `open`) would get a wrapper on every class (+5,000 functions in brew); a class's
	// own override still gets one
	if m.Owner != nil && m.Owner.universal {
		return false
	}
	// an optional block's method called dynamically without one (matrix's `r.column(0)`) takes nil for it (decision 414)
	// so does a Hash or Array subclass's own (Rack::Headers#update, merge! by alias): left out, the container it embeds would answer (decision 606)
	own := m.Owner != nil && m.Owner.copiesContainer() && m.File != nil && !m.File.isPrelude()
	return (c.dynBlockNames[name] || c.dynBlockAll || (m.Block.Optional || own) && !m.Iterator) && (!m.Block.Rest || anyRestBlock(m.Block))
}

// anyRestBlock is a gem's unannotated `&block`, `(*untyped) -> untyped`: the dynamic call's rbBlockArg as it is.
func anyRestBlock(b *BlockSig) bool {
	return b.Rest && len(b.Params) == 1 && isAny(b.Params[0]) && isAny(b.Ret)
}

// dynBlockArg is the block a dynamic call passes as its last argument (rbBlockArg), as the method's typed block: each
// value boxed in, its result asserted out; nil when the call passed none and the block is optional (decision 243).
func (c *Compiler) dynBlockArg(f *fctx, m *Method, env map[string]Type) parser.Node {
	if anyRestBlock(m.Block) && m.Block.Self != nil { // `[self: C]`: only a bound rbBlockArg runs on the self it is given (decision 281)
		self := subst(m.Block.Self, env)
		f.varDecl("blkFn_", "func("+c.goType(self)+", ...any) any", nil)
		call := spreadCall(selX(leaf("blk_"), "fn"), callOf(id("rbBoundArgs"), id("blk_"), id("self_"), id("xs_")))
		call.Args[0].(*ast.CallExpr).Ellipsis = 1
		f.emitTree(ifThen(nil, binX(leaf("blk_"), token.NEQ, leaf("nil")), &ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("blkFn_")}, Tok: token.ASSIGN,
			Rhs: []ast.Expr{lineLit("(self_ "+c.goType(self)+", xs_ ...any) any", retX(call))}}))
		return &parser.BlockArgumentNode{Expression: &exprNode{e: expr{x: ast.NewIdent("blkFn_"), typ: TFunc{Params: []Type{TAny{}}, Rest: true, Ret: TAny{}, Self: self}}}}
	}
	if anyRestBlock(m.Block) { // the call's block as it is, a nil Proc when it gave none
		f.varDecl("blkFn_", "func(...any) any", nil)
		f.openIf(nil, &ast.BinaryExpr{X: leaf("blk_"), Op: token.NEQ, Y: leaf("nil")})
		f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("blkFn_")}, Tok: token.ASSIGN, Rhs: []ast.Expr{selX(leaf("blk_"), "fn")}})
		f.closeBlock()
		ft := TFunc{Params: []Type{TAny{}}, Rest: true, Ret: TAny{}}
		return &parser.BlockArgumentNode{Expression: &exprNode{e: expr{x: ast.NewIdent("blkFn_"), typ: ft}}}
	}
	params := make([]string, len(m.Block.Params))
	vals := make([]ast.Expr, len(m.Block.Params))
	ps := make([]Type, len(m.Block.Params))
	for i, p := range m.Block.Params {
		ps[i] = subst(p, env)
		params[i] = fmt.Sprintf("a%d_ %s", i, c.goType(ps[i]))
		vals[i] = id(fmt.Sprintf("a%d_", i))
	}
	ret := subst(m.Block.Ret, env)
	call := callOf(selX(leaf("blk_"), "fn"), vals...)
	var self Type
	if m.Block.Self != nil { // a bound block takes self first; only a bound rbBlockArg runs on it (decision 281)
		self = subst(m.Block.Self, env)
		params = append([]string{"self_ " + c.goType(self)}, params...)
		call = spreadCall(selX(leaf("blk_"), "fn"), callOf(id("rbBoundArgs"), append(xs(id("blk_"), id("self_")), vals...)...))
	}
	body := exprS(call)
	sig := "func(" + strings.Join(params, ", ") + ")"
	switch {
	case isVoid(ret):
	case isAny(ret):
		sig += " any"
		body = retX(call)
	case isClass(ret, "Boolean") && m.File != nil && m.File.isPrelude(): // `x.count { nil }`: a condition, so any value will do
		sig += " Boolean"
		body = retX(goCall("rbBlockCond", "", call))
	default:
		sig += " " + c.goType(ret)
		body = retX(callOf(&ast.IndexExpr{X: id("rbAs"), Index: typeX(c.goType(ret))}, call, strLit(ret.String())))
	}
	ft := TFunc{Params: ps, Ret: ret, Proc: true, Self: self}
	f.define(ast.NewIdent("blkFn_"), funcLit(strings.TrimPrefix(sig, "func")))
	f.emitStmtIn("\t", &ast.IfStmt{Init: nil, Cond: &ast.BinaryExpr{X: leaf("blk_"), Op: token.EQL, Y: leaf("nil")}, Body: &ast.BlockStmt{}})
	f.emitStmtIn("\t\t", &ast.ExprStmt{X: goCall("panic", "", goCall("NewLocalJumpError", "", goCall("Ref", "", goCall("String", "", strLit("no block given (yield)")))))})
	f.closeBlock()
	f.emitStmtIn("\t", body)
	f.closeBlock()
	if m.Block.Optional { // the method sees no block, as `block_given?` does
		f.emitTree(ifThen(nil, binX(leaf("blk_"), token.EQL, leaf("nil")), &ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("blkFn_")}, Tok: token.ASSIGN, Rhs: []ast.Expr{leaf("nil")}}))
	}
	f.assignTo(leaf("_"), ast.NewIdent("blkFn_"))
	if m.Block.Optional && !m.Iterator && self == nil { // as it is: a Proc wrapped around it would never be nil (decision 307)
		return &parser.BlockArgumentNode{Expression: &exprNode{e: expr{x: ast.NewIdent("blkFn_"), typ: TFunc{Params: ps, Ret: ret}}}}
	}
	return &parser.BlockArgumentNode{Expression: &exprNode{e: expr{x: &ast.ParenExpr{X: &ast.UnaryExpr{Op: token.AND, X: ast.NewIdent("blkFn_")}}, typ: ft}}} // a Proc value is boxed: .call derefs it
}

// dynCallBlock takes a dynamic call's block off its arguments (decision 243): the method's block, or dropped when it
// takes none, as MRI ignores it (decision 251).
func (c *Compiler) dynCallBlock(f *fctx, m *Method, env map[string]Type) parser.Node {
	if m.Block == nil && m.Kind == kindSynth && m.Name == "new" && m.Owner.metaOf != nil {
		// a synthesized new takes initialize's block (concurrent-ruby's `new(delayed, 1, *args, &block)` built at run
		// time, decision 255): a block dropped here left BlockedTaskPromise's @Task nil
		if init := m.Owner.metaOf.lookup("initialize"); init != nil && init.M.Block != nil {
			f.emitStmt(&ast.AssignStmt{Lhs: []ast.Expr{leaf("blk_"), leaf("args")}, Tok: token.DEFINE, Rhs: []ast.Expr{goCall("rbPopBlock", "", leaf("args"))}})
			return c.dynBlockArg(f, init.M, env)
		}
	}
	if m.Block != nil {
		f.emitStmt(&ast.AssignStmt{Lhs: []ast.Expr{leaf("blk_"), leaf("args")}, Tok: token.DEFINE, Rhs: []ast.Expr{goCall("rbPopBlock", "", leaf("args"))}})
		return c.dynBlockArg(f, m, env)
	}
	if c.dynBlockNames[m.Name] || c.dynBlockAll { // a computed send with a block may reach any name (Homebrew's cask stanzas)
		f.emitStmt(&ast.AssignStmt{Lhs: []ast.Expr{leaf("_"), leaf("args")}, Tok: token.ASSIGN, Rhs: []ast.Expr{goCall("rbPopBlock", "", leaf("args"))}})
	}
	return nil
}

// dynBlockTwin routes a dynamic call that brings a block to the class's `__<name>_block` twin, when the method itself
// takes none: kramdown's `el.value.gsub(/\A\n/) { ... }` on an untyped String is String#__gsub_block (decision 330).
func (c *Compiler) dynBlockTwin(f *fctx, e *entry, recv expr, env map[string]Type) {
	m, cls := e.M, classOf(recv.typ)
	if m.Block != nil || cls == nil || strings.HasPrefix(m.Name, "__") || !c.dynBlockNames[m.Name] && !c.dynBlockAll {
		return
	}
	tw := cls.lookup("__" + overloadBase(m.Name) + "_block")
	if tw != nil && tw.M.Owner != m.Owner && (m.File == nil || !m.File.isPrelude()) {
		return // a gem class's own method shadows an included module's twin: MRI ignores the block (MatchLength#max)
	}
	if tw == nil || tw.M.Block == nil || tw.M.generic() || tw.M.hasKeywords() ||
		slices.ContainsFunc(tw.M.Params, func(p Param) bool { return p.Rest || p.Default != nil }) {
		return
	}
	c.resolveMethod(tw.M)
	env = twinEnv(tw.M, env)
	f.openIf(&ast.ExprStmt{X: leaf("blk_, args := rbPopBlock(args)")}, &ast.BinaryExpr{X: leaf("blk_"), Op: token.NEQ, Y: leaf("nil")})
	f.indent++
	f.exprStmt(goCall("rbArity", "", argsLen, intLit(strconv.Itoa(len(tw.M.Params))), intLit(strconv.Itoa(len(tw.M.Params)))))
	blk := c.dynBlockArg(f, tw.M, env)
	nodes := make([]parser.Node, len(tw.M.Params))
	for i, p := range tw.M.Params {
		pt := subst(p.Type, env)
		nodes[i] = &exprNode{e: expr{x: c.dynArgOf(tw.M, p.Type, pt, i), typ: pt}}
	}
	res := f.callEntry(&parser.NilNode{}, tw, recv, nodes, blk)
	f.returnStmt(f.coerceX(&parser.NilNode{}, res, TAny{}))
	f.indent--
	f.closeBlock()
}

// twinEnv binds what the twin's signature names beyond the method's own env to untyped: an Enumerable includer with its
// own `max` reaches Enumerable#__max_block, whose `E` the class's env does not carry (regexp_parser's MatchLength).
func twinEnv(tw *Method, env map[string]Type) map[string]Type {
	var vars []string
	for _, p := range tw.Params {
		freeVars(p.Type, &vars)
	}
	for _, p := range tw.Block.Params {
		freeVars(p, &vars)
	}
	freeVars(tw.Block.Ret, &vars)
	out := maps.Clone(env)
	for _, v := range vars {
		if _, ok := out[v]; !ok && v != "Self" {
			if out == nil {
				out = map[string]Type{}
			}
			out[v] = TAny{}
		}
	}
	return out
}

// dynIterCall is a dynamic call with a block of an iterator method: a range over it, each yield into the call's block.
// MRI's value is the method's, often the block's (`synchronize { ... }`): the last block value stands in (decision 243).
func (c *Compiler) dynIterCall(f *fctx, e *entry, recv expr, env map[string]Type, nodes []parser.Node) {
	codes, _ := f.genArgs(&parser.NilNode{}, e.M, env, nodes, nil) // fills defaults and rbArgc as a typed call does
	vars := make([]string, len(e.M.Block.Params))
	for i := range vars {
		vars[i] = fmt.Sprintf("y%d_", i)
	}
	call := f.callCode(e, recv, codes, env)
	f.varDecl("last_", "any", nil)
	f.openIf(nil, &ast.BinaryExpr{X: leaf("blk_"), Op: token.EQL, Y: leaf("nil")})
	if len(vars) == 1 && e.M.File.isPrelude() && !mentionsVar(subst(e.M.Block.Params[0], env)) { // a prelude iterator without a block answers an Enumerator, as iterEnum's typed call does; not over a type variable, whose Enumerator would instantiate itself (Homebrew's `each_strongly_connected_component.to_a` on a TSort includer held untyped)
		f.emitStmtIn("\t", &ast.ReturnStmt{Results: []ast.Expr{goCall("rbEnumOf", "", call, goCall("any", "", leaf("self")), strLit(e.M.Name), leaf("nil"), leaf("nil"))}})
	} else {
		f.emitStmtIn("\t", &ast.ExprStmt{X: goCall("panic", "", goCall("NewLocalJumpError", "", goCall("Ref", "", goCall("String", "", strLit("no block given (yield)")))))})
	}
	f.closeBlock()
	f.emitStmt(rangeOver(vars, call))
	f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("last_")}, Tok: token.ASSIGN, Rhs: []ast.Expr{methodCall(leaf("blk_"), "fn", goExprs(vars)...)}})
	f.closeBlock()
	if (eachReturnsSelf[e.M.Name] || coreEach(e.M)) && e.M.File.isPrelude() { // a core each-like iterator answers its receiver (`n.times do ... end && rest`, rubocop-ast's generated matchers; decision 444)
		f.assignTo(leaf("_"), ast.NewIdent("last_"))
		if v := f.eachValue(e.M, expr{x: leaf("self"), typ: f.selfType}); isAny(v.typ) || isNil(v.typ) {
			f.returnStmt(nodeOf(v)) // an Enumerator's source, or nil
			return
		}
		f.returnStmt(goCall("any", "", leaf("self")))
		return
	}
	if e.M.Name == "cycle" && e.M.File.isPrelude() { // nil once the last turn is over
		f.assignTo(leaf("_"), ast.NewIdent("last_"))
		f.returnStmt(leaf("nil"))
		return
	}
	f.returnStmt(ast.NewIdent("last_"))
}

// sendBlockOK reports whether a user program's computed send of one of names with a block can run (decision 595):
// on each class the receiver may be, a name's method takes no block (MRI ignores it) or gets a Dyn wrapper that
// takes it. It marks the names as block-sent, so the wrappers exist; a name it refuses is the answer's second value.
func (c *Compiler) sendBlockOK(names []string, on []*Class) (bad string, ok bool) {
	if c.dynBlockNames == nil {
		c.dynBlockNames = map[string]bool{}
	}
	for _, name := range names {
		classes := on
		if classes == nil {
			classes = c.classList
		}
		for _, cls := range classes {
			if cls.IsModule && on == nil || cls.universal {
				continue
			}
			e := cls.lookup(name)
			if e == nil || e.M.Block == nil {
				continue
			}
			was := c.dynBlockNames[name]
			c.dynBlockNames[name] = true
			if e.M.generic() || !c.dynBlockable(name, e.M) {
				c.dynBlockNames[name] = was
				return name, false
			}
		}
		c.dynBlockNames[name] = true
	}
	return "", true
}
