package compiler

import (
	"fmt"
	"go/ast"
	"go/token"
	"slices"
	"strconv"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"

	"github.com/rugaroo-ruby/rugaroo/internal/rbs"
)

// concreteSelf is the class an escaped block's self is bound to at t: a
// struct method's `self` is the generic Self, but its class is what
// instance_eval/call/yield actually bind (decision 164).
func (f *fctx) concreteSelf(t Type) Type {
	if v, ok := t.(TVar); ok && v.Name == "Self" && f.owner != nil {
		return TClass{C: f.owner}
	}
	return t
}

// blockSelf resolves the self type an escaped block carries as its leading Go
// param, from inference (decision 164): instance_eval records the receiver,
// Proc#call and yield the lexical self. It marks the block escaped.
func (f *fctx) blockSelf(n parser.Node) Type {
	b := f.blockSig
	if b.Self != nil && b.SelfPending == "" { // the signature's `[self: C]`
		return b.Self
	}
	if b.SelfPending == "" {
		b.SelfPending = selfKey(f.m)
		f.c.notePending(b.SelfPending)
	}
	t, how := f.c.pendingType(b.SelfPending, f.f)
	switch how {
	case pendTyped:
		b.Self = t
	case pendRound, pendGem: // a gem's stored block nothing in the program calls: any self (decision 172)
		b.Self = TAny{}
	case pendNone:
		ce := catchCompileError(func() {
			f.errorf(n, "the block &%s is stored but never called, so its self type is unknown (no instance_eval, call or yield gives it one; decision 164)", f.m.BlockParam)
		})
		ce.untyped = true
		panic(*ce)
	}
	return b.Self
}

// blockSelfAt is the self of a block given to m on recv: m's `[self: C]`, and for `[self: instance]` of a class method, or
// of a module the class extends, the class it is called on, so a route block in `class App < Sinatra::Base` sees App's own methods (decision 603).
func blockSelfAt(m *Method, recv Type) Type {
	self := m.Block.Self
	rc, ok := recv.(TClass)
	if !ok || m.sig == nil || m.sig.Block == nil || m.Owner == nil || rc.C.metaOf == nil {
		return self
	}
	if _, inst := m.sig.Block.Self.(rbs.Instance); !inst {
		return self
	}
	if m.Owner.metaOf != nil && !rc.C.metaOf.isSubclassOf(m.Owner.metaOf) || m.Owner.metaOf == nil && (!m.Owner.IsModule || !rc.C.isSubclassOf(m.Owner)) {
		return self // neither a class method nor an extended module's
	}
	return TClass{C: rc.C.metaOf}
}

// blockParamsAt are the types a `[self: instance]` block given to m on recv takes: m's own, but a class the `inherited`
// hook rebuilt for recv is recv's (App.route's request is an App::RodaRequest, with the methods App's plugins added to
// it; decision 612). nil when none is.
func (c *Compiler) blockParamsAt(m *Method, recv Type) []Type {
	self, ok := blockSelfAt(m, recv).(TClass)
	if !ok || typeEq(self, m.Block.Self) {
		return nil
	}
	out, own := slices.Clone(m.Block.Params), false
	for i, p := range out {
		if t := c.hookClassFor(self.C, p); !typeEq(t, p) {
			out[i], own = t, true
		}
	}
	if !own {
		return nil
	}
	return out
}

// forwardIter passes the method's own block on to an iterator:
// `list.each(&block)` re-yields every value (or calls the closure with it).
func (f *fctx) forwardIter(n parser.Node, call ast.Expr, yields []Type) {
	if f.blockSig == nil {
		f.errorf(n, "a block is forwarded from a method that takes none")
	}
	vars := make([]string, len(yields))
	for i := range yields {
		vars[i] = f.newTmp()
	}
	list := strings.Join(vars, ", ")
	args := make([]ast.Expr, len(vars))
	for i, v := range vars {
		args[i] = id(v)
	}
	var tt TTuple
	if len(yields) == 1 {
		tt, _ = yields[0].(TTuple)
	}
	// A proc auto-splats a lone yielded tuple, like bindBlockParams for a literal block.
	switch {
	case len(f.blockSig.Params) > 1 && len(tt.Elems) == len(f.blockSig.Params):
		args = make([]ast.Expr, len(tt.Elems))
		for i := range args {
			args[i] = selX(id(list), "F"+strconv.Itoa(i))
		}
	case f.blockSig.Rest && len(f.blockSig.Params) == 1 && !f.iterator:
		// a named `&block` takes any number of values (rubocop's each_redundant_disable(&block) into a method yielding
		// two; decision 444)
		for i, v := range vars {
			args[i] = f.coerce(n, expr{x: goExpr(v), typ: yields[i]}, f.blockSig.Params[0])
		}
	case len(yields) != len(f.blockSig.Params):
		f.errorf(n, "the forwarded block takes %d values but %d are yielded", len(f.blockSig.Params), len(yields))
	default:
		for i, v := range vars { // a Hash subclass's untyped keys into a block typed String
			args[i] = f.coerce(n, expr{x: goExpr(v), typ: yields[i]}, f.blockSig.Params[i])
		}
	}
	guard := !f.iterator && f.m != nil && f.m.Block != nil && (f.m.Block.Optional || f.m.Block.Untyped)
	if guard { // `generator.each(&block)` called without one (prime's Prime.each(20)): no block, so nothing is yielded (decision 410)
		f.openIf(nil, &ast.BinaryExpr{X: leaf("blk"), Op: token.NEQ, Y: leaf("nil")})
	}
	f.emitStmt(rangeOver(rangeVars(list), call))
	if f.iterator {
		f.emitStmtIn("\t", &ast.IfStmt{Init: nil, Cond: &ast.UnaryExpr{Op: token.NOT, X: goCall("yield", "", args...)}, Body: &ast.BlockStmt{}})
		f.emitStmtIn("\t\t", &ast.ReturnStmt{})
		f.closeBlock()
	} else {
		f.emitStmtIn("\t", &ast.ExprStmt{X: goCall("blk", "", args...)})
	}
	f.closeBlock()
	if guard {
		f.closeBlock()
	}
}

// forwardClosure passes the method's own block on to a closure-taking
// method: `list.map(&block)`.
func (f *fctx) forwardClosure(n parser.Node, sig *BlockSig, env map[string]Type) ast.Expr {
	f.noteForwardedBlock(n, sig, env)
	code := f.forwardClosureCode(n, sig, env)
	if !isIdent(code, "blk") && f.m != nil && f.m.Block != nil && (f.m.Block.Optional || f.m.Block.Untyped) {
		return callOf(ast.NewIdent("rbIfBlk"), &ast.BinaryExpr{X: leaf("blk"), Op: token.NEQ, Y: leaf("nil")}, code) // an adapter over a missing block is no block (bindata's `write(io, &block)`)
	}
	return code
}

func (f *fctx) forwardClosureCode(n parser.Node, sig *BlockSig, env map[string]Type) ast.Expr {
	if f.iterator {
		f.errorf(n, "this method's block is an iterator (it yields); it can only be passed on to another iterator")
	}
	untypedFwd := f.untypedForward()
	if code, ok := f.arityAdapter(n, sig, env, untypedFwd); ok {
		return code
	}
	for i, p := range sig.Params {
		unify(p, f.blockSig.Params[i], env)
	}
	if isVoid(sig.Ret) && !isNil(sig.Ret) && !isVoid(f.blockSig.Ret) && f.lenient() && sig.Self == nil && f.blockSig.Self == nil {
		// a value block where the callee's is void (concurrent-ruby's ns_execute passing &task to fallback_action): its
		// value dropped
		if sig.Rest && len(sig.Params) == 1 && !typeEq(subst(sig.Params[0], env), f.blockSig.Params[0]) { // both `(*T)`, of two element types (decision 497)
			return f.restBlockAdapter(n, sig, env)
		}
		return f.blockAdapter(nil, sig, env, nil, nil, sig.Ret)
	}
	if tv, ok := sig.Ret.(TVar); ok && env[tv.Name] == nil && isVoid(f.blockSig.Ret) && !isNil(f.blockSig.Ret) {
		// a void block where the callee's returns X (`return super if block_given?` in Homebrew's Cask#tap over
		// Kernel#tap): X is untyped, the block's value nil
		env[tv.Name] = TAny{}
		return f.blockAdapter(n, sig, env, nil, nil, TAny{})
	}
	if sig.Self != nil && f.blockSig.Self != nil && sig.Rest == f.blockSig.Rest && !typeEq(subst(sig.Self, env), f.blockSig.Self) {
		return f.selfBlockAdapter(sig, env)
	}
	unify(sig.Ret, f.blockSig.Ret, env)
	f.untypedRetVars(sig, env)
	if (f.lenient() || untypedFwd) && sig.Self == nil && f.blockSig.Self == nil && !sig.Rest && (f.paramTypesDiffer(sig, env) || f.retTypesDiffer(sig, env)) {
		// the callee yields another type than this block takes (rubocop's `each_ancestor(&block)` handing its block,
		// typed by its callers, to `scan_ancestors`, which yields an untyped local): Go func types are invariant, so each
		// value is converted as an argument is (decision 484)
		return f.blockAdapter(n, sig, env, nil, nil, subst(sig.Ret, env))
	}
	return id("blk")
}

// paramTypesDiffer reports a callee block (sig) one of whose values is another Go type than the forwarded block takes.
func (f *fctx) paramTypesDiffer(sig *BlockSig, env map[string]Type) bool {
	for i, p := range sig.Params {
		if f.c.goType(subst(p, env)) != f.c.goType(f.blockSig.Params[i]) {
			return true
		}
	}
	return false
}

// untypedRetVars: a block typed by its forwards answers untyped (decision 500), so what the callee's result still
// leaves unbound (`flat_map(&block)`'s U) is untyped too.
func (f *fctx) untypedRetVars(sig *BlockSig, env map[string]Type) {
	if !f.lenient() || !isAny(f.blockSig.Ret) {
		return
	}
	var vars []string
	freeVars(sig.Ret, &vars)
	for _, v := range vars {
		if _, bound := env[v]; !bound && v != "Self" {
			env[v] = TAny{}
		}
	}
}

// retTypesDiffer reports a callee block whose result is another Go type than the forwarded block answers
// (`comments.find(&block)` wants a Boolean of a block that answers untyped): the adapter converts it, a condition's
// by truthiness.
func (f *fctx) retTypesDiffer(sig *BlockSig, env map[string]Type) bool {
	ret := subst(sig.Ret, env)
	if isVoid(ret) || isVoid(f.blockSig.Ret) {
		return false
	}
	var vars []string
	freeVars(sig.Ret, &vars)
	for _, v := range vars {
		if env[v] == nil { // still to be bound; a bound one may be this class's own (a Hash subclass's V)
			return false
		}
	}
	return f.c.goType(ret) != f.c.goType(f.blockSig.Ret)
}

// selfBlockAdapter passes this method's bound block (`T.proc.bind(Resource::Patch)`) on to a callee whose block binds
// a superclass (`T.proc.bind(Resource)`): Go func types are invariant, and the self the callee binds is this object,
// so the adapter asserts it back down (Homebrew's Resource::Patch#initialize; decision 290).
func (f *fctx) selfBlockAdapter(sig *BlockSig, env map[string]Type) ast.Expr {
	return f.blockAdapter(nil, sig, env, []string{"s " + f.c.goType(subst(sig.Self, env))},
		[]ast.Expr{rbAsCall(f.c.goType(f.blockSig.Self), id("s"), f.blockSig.Self.String())}, f.adapterRet(sig, env, f.lenient()))
}

// blockAdapter is a func of sig's shape that calls the method's own block and answers ret. params and args lead (a bound
// self); each value of sig follows, converted: one too many is dropped, a missing one is zero, a variadic block takes
// them all, and a rest both have is passed on as it came.
func (f *fctx) blockAdapter(n parser.Node, sig *BlockSig, env map[string]Type, params []string, args []ast.Expr, ret Type) ast.Expr {
	wants := f.blockSig.Params
	if f.blockSig.Rest && !sig.Rest {
		wants = slices.Repeat(wants[len(wants)-1:], len(sig.Params))
	}
	rest := -1
	if f.blockSig.Rest && sig.Rest && len(wants) == len(sig.Params) {
		rest = len(wants) - 1
	}
	for i, p := range sig.Params {
		t, dots := subst(p, env), ""
		v := ast.Expr(id("p" + strconv.Itoa(i)))
		if i == rest {
			dots = "..."
		} else if i < len(wants) {
			v = f.coerce(n, expr{x: v, typ: t}, wants[i])
		}
		params = append(params, fmt.Sprintf("p%d %s%s", i, dots, f.c.goType(t)))
		if i < len(wants) {
			args = append(args, v)
		}
	}
	for _, t := range wants[min(len(sig.Params), len(wants)):] {
		args = append(args, goZero(f.c.goType(t)))
	}
	call := ast.Expr(callOf(id("blk"), args...))
	if rest >= 0 {
		call = spreadCall(id("blk"), args...)
	}
	return f.adapterFunc(params, call, ret, f.blockSig.Ret)
}

// adapterRet is sig's result for an adapter; `x.tap(&block)`'s X is bound by nothing at a forwarded block, so untyped (when untypedVar).
func (f *fctx) adapterRet(sig *BlockSig, env map[string]Type, untypedVar bool) Type {
	ret := subst(sig.Ret, env)
	if tv, ok := ret.(TVar); ok && tv.Name != "Self" && untypedVar {
		return TAny{}
	}
	return ret
}

// adapterFunc wraps call of the forwarded block: value dropped for a void ret, a zero for a void block, else coerced from blkRet.
func (f *fctx) adapterFunc(params []string, call ast.Expr, ret, blkRet Type) ast.Expr {
	head := "(" + strings.Join(params, ", ") + ")"
	switch {
	case isVoid(ret):
		return lineLit(head, exprS(call))
	case isVoid(blkRet):
		return lineLit(head+" "+f.c.goType(ret), exprS(call), retX(goZero(f.c.goType(ret))))
	}
	return lineLit(head+" "+f.c.goType(ret), retX(f.coerce(nil, expr{x: call, typ: blkRet}, ret)))
}

// restBlockFunc is a Dyn wrapper's block (dynBlockArg) for a `(*untyped) -> untyped` block: already that func, nil
// for none.
func restBlockFunc(b *parser.BlockArgumentNode, sig *BlockSig) (ast.Expr, bool) {
	en, ok := b.Expression.(*exprNode)
	if !ok || !anyRestBlock(sig) {
		return nil, false
	}
	if ft, ok := en.e.typ.(TFunc); !ok || ft.Proc || !ft.Rest {
		return nil, false
	}
	return reparsed(en.e), true
}

// restBlockAdapter passes the method's block where the callee's block differs in being variadic (gem code, decision
// 248): a variadic callee's values fill the block's parameters (missing ones nil), a variadic block takes the callee's.
func (f *fctx) restBlockAdapter(n parser.Node, sig *BlockSig, env map[string]Type) ast.Expr {
	if sig.Self != nil || f.blockSig.Self != nil {
		f.errorf(n, "a forwarded block with a bound self and a rest parameter on one side only is not supported")
	}
	if env != nil { // an untyped proc binds nothing: what the callee's block names beyond the call's env is untyped (`target.to_h(&block)`'s [A, B]; decision 444)
		var vars []string
		for _, p := range sig.Params {
			freeVars(p, &vars)
		}
		freeVars(sig.Ret, &vars)
		for _, v := range vars {
			if _, ok := env[v]; !ok && v != "Self" {
				env[v] = TAny{}
			}
		}
	}
	ret := f.adapterRet(sig, env, true) // its only caller is lenient
	if !sig.Rest {
		return f.blockAdapter(nil, sig, env, nil, nil, ret)
	}
	elem := subst(sig.Params[len(sig.Params)-1], env)
	args := make([]ast.Expr, len(f.blockSig.Params))
	for i, want := range f.blockSig.Params {
		args[i] = f.coerce(nil, expr{x: goCall("rbArgAt", "", ast.NewIdent("xs"), intLit(strconv.Itoa(i))), typ: elem}, want)
	}
	return f.adapterFunc([]string{"xs ..." + f.c.goType(elem)}, callOf(leaf("blk"), args...), ret, f.blockSig.Ret)
}

// procArityAdapter passes the method's block where the callee yields another count of values, as a Ruby proc
// tolerates: extra values dropped, missing ones nil (gem code, decision 172).
func (f *fctx) procArityAdapter(sig *BlockSig, env map[string]Type) ast.Expr {
	var params []string
	var args []ast.Expr
	switch { // `T.proc.bind(DSL)`: the self it is called with leads
	case sig.Self != nil && f.blockSig.Self != nil:
		params = append(params, "s_ "+f.c.goType(subst(sig.Self, env)))
		args = append(args, f.coerce(nil, expr{x: ast.NewIdent("s_"), typ: subst(sig.Self, env)}, f.blockSig.Self))
	case sig.Self != nil: // a closure keeps its own self
		params = append(params, "_ "+f.c.goType(subst(sig.Self, env)))
	case f.blockSig.Self != nil:
		args = append(args, goZero(f.c.goType(f.blockSig.Self)))
	}
	return f.blockAdapter(nil, sig, env, params, args, subst(sig.Ret, env))
}

// noteForwardedBlock records what a method's own unannotated &block is given when the method passes it on to one that
// yields (kramdown's `parse_raw_html(el, &block)` handing it to `handle_html_start_tag(line, &block)`, which yields an
// Element and two Booleans): each value the callee's block takes is a use of the stored block's parameter there, as a
// call of the Proc is (typeStoredBlock, decision 307), so the block literal a caller writes is typed (decision 500).
func (f *fctx) noteForwardedBlock(n parser.Node, sig *BlockSig, env map[string]Type) {
	b := f.blockSig
	if b == nil || !b.Src.storedBlock() || sig == nil || sig.Self != nil {
		return
	}
	if sig.Rest || len(sig.Params) == 0 || len(sig.Params) > maxStoredBlockArgs {
		f.noteUse(Param{Pending: b.Src.argc(maxStoredBlockArgs + 1)}, n, TNil{}) // any count: the block stays variadic
		return
	}
	for i, p := range sig.Params {
		t := subst(p, env)
		if mentionsVar(t) {
			t = TAny{}
		}
		f.noteUse(Param{Pending: b.Src.arg(i)}, n, t)
	}
	f.noteUse(Param{Pending: b.Src.argc(len(sig.Params))}, n, TNil{})
}

// evalsOwnBlock reports whether m's body passes its own named &block straight to instance_eval, class_eval or
// another selfEvals call (decision 164): that block escapes, with the receiver as its self.
func evalsOwnBlock(m *Method) bool {
	name := blockName(m)
	if name == "" || m.Node == nil || m.Node.Body == nil {
		return false
	}
	found := false
	var walk func(n parser.Node)
	walk = func(n parser.Node) {
		if n == nil || found {
			return
		}
		if _, ok := n.(*parser.DefNode); ok {
			return
		}
		if cn, ok := n.(*parser.CallNode); ok && selfEvals[cn.Name] {
			if ba, ok := cn.Block.(*parser.BlockArgumentNode); ok {
				if lr, ok := ba.Expression.(*parser.LocalVariableReadNode); ok && lr.Name == name {
					found = true
					return
				}
			}
		}
		for _, ch := range n.CompactChildNodes() {
			walk(ch)
		}
	}
	walk(m.Node.Body)
	return found
}

// escapeEvaledBlock marks a user def's &block that it instance_evals as escaped, before the signature is emitted
// (decision 164): the Go header, the body and the callers then agree on the leading self parameter.
func (c *Compiler) escapeEvaledBlock(m *Method) {
	b := m.Block
	if b == nil || b.Self != nil || b.SelfPending != "" || m.Kind != kindDef || m.File == nil || m.File.isPrelude() || c.gemFile(m.File) || !evalsOwnBlock(m) {
		return
	}
	key := selfKey(m)
	t, how := c.pendingType(key, m.File)
	switch how {
	case pendTyped:
		b.Self = t
	case pendRound:
		b.Self = TAny{}
	case pendGem, pendNone:
		return // no receiver type: blockSelf reports it
	}
	b.SelfPending = key
	c.notePending(key)
}

// untypedForward: the method's own &block is decision 183's untyped one (decision 556).
func (f *fctx) untypedForward() bool {
	return f.m != nil && f.m.Block != nil && f.m.Block.Untyped
}

// arityAdapter bridges a forwarded block whose count or rest differs from the callee's: in gem code, and for an
// untyped block in user code (decision 556); another count in user code is a compile error.
func (f *fctx) arityAdapter(n parser.Node, sig *BlockSig, env map[string]Type, untypedFwd bool) (ast.Expr, bool) {
	if sig.Rest != f.blockSig.Rest && (f.lenient() || untypedFwd) { // `&task` typed func(any) where the callee takes (*untyped) -> untyped, or back
		return f.restBlockAdapter(n, sig, env), true
	}
	if len(sig.Params) != len(f.blockSig.Params) {
		if f.lenient() || untypedFwd {
			return f.procArityAdapter(sig, env), true
		}
		f.errorf(n, "the forwarded block takes %d values but %d are passed", len(f.blockSig.Params), len(sig.Params))
	}
	return nil, false
}
