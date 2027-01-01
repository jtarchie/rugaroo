package compiler

import (
	"fmt"
	"go/ast"
	goparser "go/parser"
	"go/scanner"
	"go/token"
	"maps"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"

	"github.com/rugaroo-ruby/rugaroo/internal/rbs"
)

// closed returns subst(t, env) if it has no unbound method type vars.
func closed(t Type, env map[string]Type) Type {
	s := subst(t, env)
	var vars []string
	freeVars(s, &vars)
	for _, v := range vars {
		if _, ok := env[v]; !ok {
			return nil
		}
	}
	return s
}

// nilableFetch reroutes Hash#fetch and Array#fetch whose default may be nil: MRI returns that nil, so the result is V?
// (decisions 12, 665).
func (f *fctx) nilableFetch(m *Method, recvT Type, args []parser.Node, block parser.Node) *entry {
	if m.Name != "fetch" || m.Owner == nil || m.Owner.RubyName != "Hash" && m.Owner.RubyName != "Array" || len(args) != 2 || block != nil {
		return nil
	}
	var d expr
	f.probe(func() { d = f.genExpr(args[1], nil) })
	if !isNil(d.typ) && !isOpt(d.typ) && !isAny(d.typ) {
		return nil
	}
	if m.Owner.RubyName == "Array" {
		return f.overloadOwner(m, recvT).lookup("__nilable_fetch")
	}
	return f.overloadOwner(m, recvT).lookup("__fetch_opt")
}

// unusedBlock is a block given to a method that never yields: MRI ignores it (decision 364), but a core method's block
// form the prelude lacks (`xs.uniq(&:name)`) is an error, not a silently different answer.
func (f *fctx) unusedBlock(n parser.Node, m *Method) {
	switch {
	case m.File == nil || m.File.isPrelude():
		f.errorf(n, "%s does not take a block", m.Name)
	case f.pass == 2 && !f.lenient():
		f.c.warn(f.f, n, "%s never yields: its block is ignored, as MRI does", m.Name)
	}
}

// paramlessBlock reports a call whose block literal takes nothing (`Hash.new { 5 }`): it binds no type parameter.
func paramlessBlock(n parser.Node) bool {
	c, ok := n.(*parser.CallNode)
	if !ok {
		return false
	}
	b, ok := c.Block.(*parser.BlockNode)
	return ok && b.Parameters == nil
}

// blocklessCall reports a call with no block at all (no literal, no `&blk`): nothing can bind a type parameter the block names.
func blocklessCall(n parser.Node) bool {
	c, ok := n.(*parser.CallNode)
	return ok && c.Block == nil
}

// paramlessBlockEnv binds, for a block that takes nothing, the type parameters only its parameters name (`Hash.new { 5 }`'s
// K): untyped, as an empty container's (decision 192); what the block returns still binds the rest.
func (f *fctx) paramlessBlockEnv(n parser.Node, m *Method, env map[string]Type) {
	if !paramlessBlock(n) || containerOf(m) == "" || f.f == nil || f.f.isPrelude() {
		return
	}
	if body := n.(*parser.CallNode).Block.(*parser.BlockNode).Body; body != nil { //nolint:forcetypeassert // paramlessBlock
		if st, ok := body.(*parser.StatementsNode); ok {
			var e expr
			if catchCompileError(func() {
				f.probe(func() { e = f.genExpr(&parser.BeginNode{Location: st.Location, Statements: st}, nil) })
			}) == nil {
				unify(m.Block.Ret, e.typ, env) // what the block returns binds V
			}
		}
	}
	for _, tp := range m.TypeParams {
		if _, ok := env[tp]; !ok {
			env[tp] = TAny{}
		}
	}
}

// defaultOfUnion binds the V of a `Hash.new(0)` expected to hold values of several classes before its default does: the
// default is one of them (overDefault).
func (f *fctx) defaultOfUnion(n parser.Node, m *Method, env map[string]Type) {
	if m.Name != "new" || n != f.retHintNode || containerOf(m) != "Hash" {
		return
	}
	if h, ok := stripOpt(f.retHint).(TClass); ok && len(h.Args) == 2 && isUnion(h.Args[1]) {
		unify(m.Ret, h, env)
	}
}

// bindTypeParams checks every type parameter of m is bound, first
// unifying m's return type with the call's expected type, if any
// (`SizedQueue.new(2) #: SizedQueue[Integer]`).
func (f *fctx) bindTypeParams(n parser.Node, m *Method, env map[string]Type) {
	if n == f.retHintNode && f.retHint != nil {
		unify(m.Ret, f.retHint, env)
	}
	for _, tp := range m.TypeParams {
		if _, ok := env[tp]; !ok {
			if f.c.pruneGems && f.c.gemFile(f.f) { // a gem's `Set[]` is a Set[untyped] (decision 169)
				env[tp] = TAny{}
				continue
			}
			if owner := containerOf(m); owner != "" && (m.Block == nil || paramlessBlock(n) || blocklessCall(n)) && f.f != nil && !f.f.isPrelude() { // a block with parameters was typed with it already
				// an empty core container nothing types: untyped elements, its calls dynamic (decision 192)
				f.warn(n, "%s's %s is untyped: nothing in the program gives it a type (annotate `#: %s[...]` for static calls; decision 192)", m, tp, owner)
				env[tp] = TAny{}
				continue
			}
			f.errorf(n, "cannot infer type parameter %s of %s", tp, m)
		}
	}
}

// callEntry calls e; in gem code, a call the static signature cannot take falls back to a run-time dispatch (genDynCall).
func (f *fctx) callEntry(n parser.Node, e *entry, recv expr, args []parser.Node, block parser.Node) expr {
	if b, ok := block.(*parser.BlockNode); ok && e.M.Block != nil && e.M.Block.Self != nil {
		if self := blockSelfAt(e.M, recv.typ); !typeEq(self, e.M.Block.Self) {
			saved, savedArm := f.instBlock, f.armBlock
			f.instBlock = instBlock{b, self}
			if ps := f.c.blockParamsAt(e.M, recv.typ); ps != nil {
				f.armBlock = armBlock{b, ps}
			}
			defer func() { f.instBlock, f.armBlock = saved, savedArm }()
		}
	}
	if e.M.Name == "compare_by_identity" && e.M.File != nil && e.M.File.isPrelude() && !f.f.isPrelude() {
		f.checkIdentityKeys(n, recv)
	}
	if block == nil && heldByClass(n, recv.typ, e.M.Name) {
		return f.genDynCall(n, recv, e.M.Name, args)
	}
	if sub := heldMaker(recv.typ, e.M.Name); sub != nil {
		base := sub.embedder().Super
		switch init := sub.lookup("initialize"); {
		case e.M.Name == "open" && block != nil: // the core class's own open would yield, and close, its own object
			f.errorf(n, "%s.open with a block is not supported for a subclass of %s: use %s.new and close it in an ensure", sub.RubyName, base.RubyName, sub.RubyName)
		case base.RubyName != "Thread":
			return f.heldMade(n, sub, f.callEntryAny(n, e, recv, args, block))
		case init != nil && init.Owner == sub:
			f.errorf(n, "%s.%s is not supported where %s defines initialize, which it does not run: use %s.new", sub.RubyName, e.M.Name, sub.RubyName, sub.RubyName)
		default: // a running thread writes its result into the object it was started on
			return f.genNew(n, sub, args, nil, nil, block)
		}
	}
	if rc, ok := recv.typ.(TClass); ok && mergesHeld(rc.C, e) {
		if e.M.Name == "^" { // a subclass's starts from the argument, the core class's from self
			sub := *e
			sub.M = e.Owner.lookup("__xor_sub").M
			e = &sub
		}
		r := f.newTmp()
		f.define(goExpr(r), f.materialize(recv))
		recv.x, recv.view = goExpr(r), nil
		return f.heldMerge(n, rc, goExpr(r), f.callEntryAny(n, e, recv, args, block))
	}
	if r, ok := f.heldSelf(n, e, recv, args, block); ok {
		return r
	}
	if rc, ok := recv.typ.(TClass); ok && !f.lenient() && rc.C.hashBase && rc.C.metaOf == nil && e.Owner == rc.C.embedder().Super && e.Owner.RubyName == "Set" && (e.M.Name == "classify" || e.M.Name == "divide") {
		f.errorf(n, "%s of a %s is not supported: each group is a %s in Ruby and would be a plain Set here; call it on a copy, `Set.new(...)` (decision 632)", e.M.Name, rc.C.RubyName, rc.C.RubyName)
	}
	if unnamedClass(recv.typ, e.M.Name) {
		return expr{x: goCall("rbOwnName", "", nodeOf(f.callEntryAny(n, e, recv, args, block))), typ: TOpt{Elem: TClass{C: f.c.classes["String"]}}}
	}
	return f.instanceResult(e, recv, f.callEntryAny(n, e, recv, args, block))
}

// unnamedClass reports `k.name` on the class object of a Class.new, Struct.new, ... that no constant names: nil in MRI,
// unless set_temporary_name gave it one or k holds a subclass that has one (decision 638).
func unnamedClass(recv Type, name string) bool {
	rc, ok := recv.(TClass)
	if !ok || name != "name" || rc.C.metaOf == nil || !strings.HasPrefix(rc.C.metaOf.Display, "#<") {
		return false
	}
	e := rc.C.lookup(name)
	return e != nil && e.M.Kind == kindSynth
}

// heldMerges are Hash's and Set's own methods that answer a dup of the receiver, changed.
var heldMerges = map[string]map[string]bool{
	"Hash": {"merge": true, "compact": true, "__merge_0": true, "__merge_2": true, "__merge_3": true, "__merge_block": true, "__merge_2_block": true},
	"Set":  {"|": true, "+": true, "union": true, "&": true, "intersection": true, "-": true, "difference": true, "^": true, "flatten": true},
}

// mergesHeld reports e as one of heldMerges, called on a subclass k: MRI answers an object of k.
func mergesHeld(k *Class, e *entry) bool {
	return k != nil && k.hashBase && k.metaOf == nil && k.embedder().Super != nil && e.Owner == k.embedder().Super && heldMerges[e.Owner.RubyName][e.M.Name]
}

// selfOrNil: core methods that answer the receiver when they changed it, else nil.
var selfOrNil = setOf("select!", "filter!", "reject!", "compact!", "uniq!", "flatten!", "add?", "delete?")

// answersSelf reports e as one of selfOrNil, called on a subclass k: what it answers is the object, not the container k embeds.
func answersSelf(k *Class, e *entry) bool {
	name := strings.TrimSuffix(strings.TrimPrefix(e.M.Name, "__"), "_block")
	return k != nil && k.hashBase && k.metaOf == nil && k.embedder().Super != nil && e.Owner == k.embedder().Super && isOpt(e.M.Ret) && selfOrNil[name]
}

// heldSelf is such a call's value: recv, or nil where the core method answered nil.
func (f *fctx) heldSelf(n parser.Node, e *entry, recv expr, args []parser.Node, block parser.Node) (expr, bool) {
	rc, ok := recv.typ.(TClass)
	if !ok || !answersSelf(rc.C, e) {
		return expr{}, false
	}
	self := f.newTmp()
	f.define(goExpr(self), f.materialize(recv))
	recv.x, recv.view = goExpr(self), nil
	made := f.callEntryAny(n, e, recv, args, block)
	r, out, t := f.newTmp(), f.newTmp(), optOf(recv.typ)
	f.define(goExpr(r), xOf(made))
	f.varDecl(out, f.c.goType(t), nil)
	f.openIf(nil, optNotNil(goExpr(r), made.typ))
	f.indent++
	f.assignTo(goExpr(out), f.coerce(n, recv, t))
	f.indent--
	f.closeBlock()
	return expr{x: goExpr(out), typ: t}, true
}

// heldMerge is a dup of recv, an object of a Hash subclass, holding the Hash its merge or compact made.
func (f *fctx) heldMerge(n parser.Node, rc TClass, recv ast.Expr, made expr) expr {
	inner, ok := containerInst(rc)
	if !ok {
		return made
	}
	o, v := f.newTmp(), f.newTmp()
	f.define(goExpr(v), f.coerce(n, made, inner))
	if rc.C.family { // an interface, which leaves _Dup out
		recv = &ast.TypeAssertExpr{X: goCall("any", "", recv), Type: goExpr("interface{ _Dup() any }")}
	}
	f.define(goExpr(o), &ast.TypeAssertExpr{X: methodCall(recv, "_Dup"), Type: f.c.goTypeX(rc)})
	f.exprStmt(goCall("rbMoveInto", "", embeddedSuper(rc.C, goExpr(o)), goExpr(v)))
	return expr{x: goExpr(o), typ: rc}
}

// checkIdentityKeys refuses compare_by_identity on a Hash or Set of Strings or tuples, Go values that cannot tell one
// object from an equal one; a key only the run knows raises there (rbIdentKey, decision 444).
func (f *fctx) checkIdentityKeys(n parser.Node, recv expr) {
	rc, ok := stripOpt(recv.typ).(TClass)
	if !ok || len(rc.Args) == 0 {
		return
	}
	key := stripOpt(rc.Args[0])
	if _, tuple := key.(TTuple); tuple || isClass(key, "String") {
		panic(compileError{pos: srcPos{f.f, f.f.shownLine(n.GetLocation().StartOffset)}, proof: true, msg: fmt.Sprintf("compare_by_identity on %s is not supported: a %s is a value here, so two equal ones cannot be told apart; key by an object, a Symbol or an Integer", rc, key)})
	}
}

// heldMakers are the core class methods other than new that MRI answers with an object of the class they are called on.
var heldMakers = map[string]map[string]bool{
	"Array":    {"[]": true},
	"Hash":     {"[]": true},
	"Set":      {"[]": true},
	"Regexp":   {"compile": true},
	"StringIO": {"open": true, "__open_enum": true},
	"Thread":   {"start": true, "fork": true},
	"Time":     setOf(strings.Fields("at now utc gm local mktime parse iso8601 xmlschema httpdate rfc2822 rfc822 strptime")...),
}

// heldMaker is the program's subclass of a core class that `recv.name(...)` makes an object of (`MyTime.at(0)`), where the core method itself answers the core class; nil otherwise.
func heldMaker(recv Type, name string) *Class {
	rc, ok := recv.(TClass)
	if !ok || rc.C.metaOf == nil || !rc.C.metaOf.hashBase || len(rc.C.metaOf.TypeParams) > 0 && rc.C.metaOf.embedder().Super.RubyName != "Hash" {
		return nil
	}
	k := rc.C.metaOf
	if i := strings.LastIndexByte(name, '_'); strings.HasPrefix(name, "__") && i > 2 { // `__at_float`, an overload of at (decision 12)
		name = name[2:i]
	}
	e := rc.C.lookup(name)
	if e == nil || e.Owner == nil || e.Owner.metaOf != k.embedder().Super || !heldMakers[e.Owner.metaOf.RubyName][name] {
		return nil
	}
	return k
}

// heldByClass reports `k.at(0)` on a variable holding Time, or another core class heldMakers names, in a program that
// subclasses it: k may be the subclass, so the class decides when it runs (tzinfo's new_time(klass = Time); decision 664).
func heldByClass(n parser.Node, recv Type, name string) bool {
	rc, ok := stripOpt(recv).(TClass)
	call, isCall := n.(*parser.CallNode)
	if !ok || !isCall || rc.C.metaOf == nil || rc.C.metaOf.hashBase || !heldMakers[rc.C.metaOf.RubyName][name] || call.Receiver == nil || isConstNode(call.Receiver) {
		return false
	}
	return slices.ContainsFunc(rc.C.metaOf.Subclasses, func(k *Class) bool { return k.hashBase && k.metaOf == nil })
}

// heldMade is a new object of k holding the core value made for it; as in MRI, k's initialize does not run.
func (f *fctx) heldMade(n parser.Node, k *Class, made expr) expr {
	base := k.embedder().Super
	for _, iv := range k.IvarList {
		if t := iv.Type; t != nil && !isAny(t) && !isOpt(t) && !isNil(t) && !unionFalsy(t) {
			f.errorf(n, "%s of a %s is not supported where the class has %s, a %s: Ruby makes the object without running initialize, so it is nil; use %s.new, or give %s the type %s?", base.RubyName, k.RubyName, iv.Name, t, k.RubyName, iv.Name, t)
		}
	}
	o, v := f.newTmp(), f.newTmp()
	f.define(goExpr(v), f.coerce(n, made, TClass{C: base, Args: anyTypes(len(base.TypeParams))}))
	f.define(goExpr(o), addr(&ast.CompositeLit{Type: goExpr(k.Name + anyArgs(len(k.TypeParams)))}))
	f.exprStmt(goCall("rbMoveInto", "", embeddedSuper(k, goExpr(o)), goExpr(v)))
	return expr{x: goExpr(o), typ: TClass{C: k, Args: anyTypes(len(k.TypeParams))}}
}

// instanceResult: `-> instance` is the receiver's class at the call, for a superclass's class method or an extended module's (decision 404).
func (f *fctx) instanceResult(e *entry, recv expr, r expr) expr {
	if e.M.Owner == nil {
		return r
	}
	inst, opt := instanceRet(e.M)
	rc, ok := recv.typ.(TClass)
	if !inst || !ok || rc.C.metaOf == nil {
		return r
	}
	switch {
	case e.M.Owner.metaOf != nil: // a class method: narrowed on a subclass only
		if rc.C.metaOf == e.M.Owner.metaOf || !rc.C.metaOf.isSubclassOf(e.M.Owner.metaOf) {
			return r
		}
	case !e.M.Owner.IsModule || !rc.C.isSubclassOf(e.M.Owner) || exactInstance(e, recv) != nil: // an extended module's method: the extender's, already so on the constant
		return r
	}
	want := TClass{C: rc.C.metaOf}
	g, boxed := f.c.goType(want), f.coerceToAny(r)
	if opt {
		return expr{x: callOf(lineLit("() "+g, define(xs(id("v"), id("_")), assertX(callOf(id("any"), boxed), g)), retX(id("v")))), typ: TOpt{Elem: want}}
	}
	return expr{x: &ast.TypeAssertExpr{X: goCall("any", "", boxed), Type: goExpr(g)}, typ: want}
}

// selfInstance: in a module only classes extend, a class method's `-> instance` called on self is the extender's instance, the body's Instance.
func (f *fctx) selfInstance(e *entry, x expr) (expr, bool) {
	inst, opt := instanceRet(e.M)
	if f.owner == nil || !f.owner.instanceParam || e.Owner == nil || e.Owner.metaOf == nil || !inst {
		return expr{}, false
	}
	boxed := f.coerceToAny(x)
	if opt {
		t := TOpt{Elem: TVar{Name: instanceTP}}
		code := lineLit("() "+f.c.goType(t), define([]ast.Expr{id("v"), id("ok")}, assertX(goCall("any", "", boxed), instanceTP)),
			ifThen(nil, &ast.UnaryExpr{Op: token.NOT, X: id("ok")}, retX(id("nil"))), retX(&ast.UnaryExpr{Op: token.AND, X: id("v")}))
		return expr{x: callOf(code), typ: t}, true
	}
	return expr{x: &ast.TypeAssertExpr{X: goCall("any", "", boxed), Type: goExpr(instanceTP)}, typ: TVar{Name: instanceTP}}, true
}

func (f *fctx) callEntryAny(n parser.Node, e *entry, recv expr, args []parser.Node, block parser.Node) expr {
	if f.lenient() && block == nil && len(args) > 0 && f.unionArm == 0 && !slices.ContainsFunc(args, f.readsUnionLocal) { // a union argument: unionArgCall first
		// gem code: arguments the static signature cannot take (a splat, a computed keyword) are matched per call at run time, as MRI does
		if f.probing() { // output is discarded: no dry run needed
			var r expr
			err := f.try(func() { r = f.callEntry0(n, e, recv, args, block) })
			if err != nil {
				return f.genDynCall(n, recv, e.M.Name, args)
			}
			return r
		}
		err := f.try(func() { f.probe(func() { f.callEntry0(n, e, recv, args, block) }) })
		if err != nil {
			return f.genDynCall(n, recv, e.M.Name, args)
		}
	}
	return f.callEntry0(n, e, recv, args, block)
}

// elemWriters are the Array methods that store their last argument as an element.
var elemWriters = map[string]bool{"[]=": true, "<<": true, "push": true, "unshift": true}

// widenIvarElem: discovery seeing a gem store a value its ivar's element type does not hold (eigenvalue_decomposition's
// `@d = Array.new(n, 0)`, then `@d[i] = Math.sqrt(x)`) makes that element untyped, at the depth the `[]` reads reach
// (`@v[i][j] = 0.5`), as MRI's Array holds anything (decision 414). Discovery accepts a Float where an Integer is
// expected (pass 2 rejects it), so the value is checked here, not by the call failing.
func (f *fctx) widenIvarElem(n *parser.CallNode) {
	args := callArgs(n)
	if !f.discover || !f.lenient() || f.owner == nil || !elemWriters[n.Name] || len(args) == 0 || n.Block != nil {
		return
	}
	depth, r := 0, n.Receiver
	for {
		c, ok := r.(*parser.CallNode)
		if !ok || c.Name != "[]" || c.Receiver == nil {
			break
		}
		depth, r = depth+1, c.Receiver
	}
	rd, ok := r.(*parser.InstanceVariableReadNode)
	if !ok {
		return
	}
	iv := f.c.findIvar(f.owner, rd.Name)
	if iv == nil || iv.open {
		return
	}
	elem, ok := elemAt(iv.Type, depth)
	if !ok {
		return
	}
	v := f.probeType(args[len(args)-1], nil) // an untyped value may be any class, as eigenvalue_decomposition's Floats from @v are
	if v == nil || !isAny(v) && fitsValue(expr{typ: v}, elem) && (!isClass(v, "Float") || !isClass(elem, "Integer")) {
		return
	}
	if t, ok := untypedElemAt(iv.Type, depth); ok {
		iv.Type = t
	}
}

// elemAt is the Array element type depth `[]` reads into t reach, through T? wrappers.
func elemAt(t Type, depth int) (Type, bool) {
	tc, ok := stripOpt(t).(TClass)
	if !ok || tc.C.RubyName != "Array" || len(tc.Args) != 1 || isAny(tc.Args[0]) {
		return nil, false
	}
	if depth == 0 {
		return tc.Args[0], true
	}
	return elemAt(tc.Args[0], depth-1)
}

// untypedElemAt is t with its Array element at depth (through T? wrappers) untyped; false when t has no Array there.
func untypedElemAt(t Type, depth int) (Type, bool) {
	if o, ok := t.(TOpt); ok {
		e, ok := untypedElemAt(o.Elem, depth)
		return TOpt{Elem: e}, ok
	}
	tc, ok := t.(TClass)
	if !ok || tc.C.RubyName != "Array" || len(tc.Args) != 1 || isAny(tc.Args[0]) {
		return t, false
	}
	elem := Type(TAny{})
	if depth > 0 {
		if elem, ok = untypedElemAt(tc.Args[0], depth-1); !ok {
			return t, false
		}
	}
	return TClass{C: tc.C, Args: []Type{elem}}, true
}

func isSplat(a parser.Node) bool {
	_, ok := a.(*parser.SplatNode)
	return ok
}

// callEntry0 calls e; a call to a `bot` method is noreturn, and Go must
// see its panic to know the statement list ends there.
func (f *fctx) callEntry0(n parser.Node, e *entry, recv expr, args []parser.Node, block parser.Node) expr {
	if r, ok := f.gemCallShortcut(n, e, recv, args, block); ok {
		return r
	}
	if block == nil {
		if r, ok := f.mtLiteral(n, e, recv, args); ok {
			return r
		}
	}
	r := f.callMethod(n, e, recv, args, block)
	if e.M.noReturn && !r.noreturn {
		r = expr{x: leaf(r.src() + "\npanic(\"rugaroo: unreachable\")"), typ: TVoid{}, stmt: true, noreturn: true} // two statements: goExpr's parse would fail
	}
	return r
}

// receiverEnv binds the type variables a call to e on recv starts from: the receiver's class arguments and Self.
func receiverEnv(e *entry, recv expr) map[string]Type {
	env := map[string]Type{}
	if rt, ok := recv.typ.(TClass); ok {
		classEnv := map[string]Type{}
		for i, p := range rt.C.TypeParams {
			if i < len(rt.Args) {
				classEnv[p] = rt.Args[i]
				if isNil(rt.Args[i]) { // a Hash[nil, V] is Go's *Hash[any, V], so its key is not the call's argument's type (thor's `groups.delete(nil)`, decision 665)
					classEnv[p] = TAny{}
				}
			}
		}
		env = composeEnv(e.Env, classEnv)
		rt.C.containerEnv(env) // also a Hash def aliased into the subclass (linkAliases), which keeps Hash's K
	} else {
		for k, v := range e.Env {
			env[k] = v
		}
	}
	env["Self"] = recv.typ
	if e.Owner != nil && e.Owner.IsModule && e.Entry != nil && !e.Entry.IsModule && !slices.Contains(e.Entry.ancestors(), e.Owner) {
		env["Self"] = TClass{C: e.Entry} // a subclass's include bound at the superclass whose <=> answers it (stubImplementer)
	}
	if k := cmpDefiner(e, recv.typ); k != nil {
		env["Self"] = TClass{C: k}
	}
	if rc := classOf(recv.typ); rc != nil && rc.hashBase && !rc.copiesContainer() && e.Owner != nil && e.Owner.IsModule && e.Entry == rc.embedder().Super && !typeEq(e.M.Ret, TVar{Name: "Self"}) {
		env["Self"] = TClass{C: e.Entry} // `MyString.new("a") < "b"`: String's Comparable, on the String it embeds (decision 632)
	}
	if t := exactInstance(e, recv); t != nil {
		env[instanceTP] = t
	}
	return env
}

// cmpDefiner is the superclass whose own `<=>` takes that superclass, when a Comparable method is called on a subclass's
// object: Go has the one Op_cmp(BaseI), so Comparable's Self is the superclass there.
func cmpDefiner(e *entry, recv Type) *Class {
	rc := classOf(recv)
	if e.Owner == nil || e.Owner.RubyName != "Comparable" || rc == nil || rc.IsModule || !rc.isStruct() || len(rc.TypeParams) > 0 {
		return nil
	}
	cmp := rc.lookup("<=>")
	if cmp == nil || cmp.Owner == rc || cmp.Owner.IsModule || cmp.Owner.universal || !cmp.Owner.isStruct() || len(cmp.M.Params) != 1 {
		return nil
	}
	p := cmp.M.Params[0].Type
	if k, ok := p.(TClass); ok && k.C == cmp.Owner || typeEq(p, TVar{Name: "Self"}) {
		return cmp.Owner
	}
	return nil
}

// exactInstance is what `instance` is in an extended module's method called on a class object: its class, where the method found is the one that runs.
func exactInstance(e *entry, recv expr) Type {
	rc, ok := recv.typ.(TClass)
	if !ok || e.Owner == nil || !e.Owner.instanceParam || rc.C.metaOf == nil || e.M.Owner != e.Owner || e.M.Kind != kindDef || e.M.generic() {
		return nil
	}
	if !recv.classObj && overriddenBelow(rc.C, e.M) {
		return nil
	}
	return TClass{C: rc.C.metaOf}
}

// overriddenBelow reports a subclass of cls whose own m is another method.
func overriddenBelow(cls *Class, m *Method) bool {
	for _, k := range cls.Subclasses {
		if e := k.lookup(m.Name); e == nil || e.M != m || overriddenBelow(k, m) {
			return true
		}
	}
	return false
}

// callEnv is receiverEnv plus what the method's `@self` binds (decision 92).
func (f *fctx) callEnv(n parser.Node, e *entry, recv expr) map[string]Type {
	m := e.M
	env := receiverEnv(e, recv)
	if m.SelfType != nil && !unify(m.SelfType, recv.typ, env) {
		f.errorf(n, "%s needs a receiver of type %s, not %s", m.Name, m.SelfType, recv.typ)
	}
	return env
}

// checkVisibility rejects at compile time what MRI's NoMethodError would: a private method with a receiver, a protected one from outside its owner's family.
func (f *fctx) checkVisibility(n parser.Node, m *Method, recv expr) {
	if srcIs(recv.x, f.selfCode) || f.implicitCall {
		return
	}
	if c, ok := n.(*parser.CallNode); ok && hookNames[m.Name] {
		if _, made := c.Receiver.(*exprNode); made { // hookCall's: Ruby calls a hook whatever its visibility
			return
		}
	}
	if m.Private && !kernelModuleFunction(m, recv.typ) {
		f.errorf(n, "private method %s called on %s", m.Name, recv.typ)
	}
	if m.Protected && (f.owner == nil || !f.owner.isSubclassOf(m.Owner)) {
		f.errorf(n, "protected method %s called on %s", m.Name, recv.typ)
	}
}

// MRI's Kernel.singleton_methods; the rest of Kernel's private methods (pp, initialize_copy) stay private on Kernel too.
var kernelModuleNames = func() map[string]bool {
	out := map[string]bool{}
	for _, s := range strings.Fields("Array Complex Float Hash Integer Pathname Rational String URI __callee__ __dir__ __method__ ` abort at_exit autoload autoload? binding block_given? caller caller_locations catch eval exec exit exit! fail fork format gets global_variables iterator? lambda load local_variables loop open p print printf proc putc puts raise rand readline readlines require require_relative select set_trace_func sleep spawn sprintf srand syscall system test throw trace_var trap untrace_var warn") {
		out[s] = true
	}
	return out
}()

func kernelMeta(t Type) bool {
	c, ok := t.(TClass)
	return ok && c.C.metaOf != nil && c.C.metaOf.RubyName == "Kernel"
}

// isTopConst is a syntactic guess (`Kernel`, `::Kernel`) for passes with no scope to resolve it in; genCall checks the type.
func isTopConst(n parser.Node, name string) bool {
	switch r := n.(type) {
	case *parser.ConstantReadNode:
		return r.Name == name
	case *parser.ConstantPathNode:
		return r.Parent == nil && r.Name != nil && *r.Name == name
	}
	return false
}

// kernelRecv: a receiverless call, or one on Kernel, the module function form.
func kernelRecv(n *parser.CallNode) bool {
	return n.Receiver == nil || isTopConst(n.Receiver, "Kernel")
}

// `Kernel.puts`: module_function makes these public on Kernel itself (decision 139).
func kernelModuleFunction(m *Method, recv Type) bool {
	if !kernelMeta(recv) || m.Owner == nil || m.Owner.RubyName != "Kernel" {
		return false
	}
	if m.gemKernelFn || kernelModuleNames[m.Name] {
		return true
	}
	for pub := range kernelModuleNames { // an overload twin (`__Integer_string`, decision 12) stands in for its public method
		if strings.HasPrefix(m.Name, "__"+overloadBase(pub)+"_") {
			return true
		}
	}
	return false
}

// callMethod is callMethod0 with binary Strings (decision 352): a `@binary` method's String result is binary.
func (f *fctx) callMethod(n parser.Node, e *entry, recv expr, args []parser.Node, block parser.Node) expr {
	f.binNoted = strKey{}
	e = f.encCopyFor(n, e)
	out := f.callMethod0(n, e, recv, args, block)
	f.noteForceEncoding(e.M, recv, args)
	f.noteBinFact(n, e.M, args, recv, out)
	if b := e.M.binary; (b == 1 || b == 2 && recv.bin) && binCarrier(out.typ) && !readAll(e.M, args) {
		out.bin = true
		if b == 2 {
			out.binDeps = recv.binDeps
		}
	}
	if isClass(stripOpt(out.typ), "String") && !out.bin {
		out = f.encResult(n, e.M, recv, args, block, out)
	}
	if recv.bin && e.M.Name == "+" && isClass(out.typ, "String") && len(args) == 1 { // bin + bin, or + ASCII text: binary, as MRI
		var a expr
		f.probe(func() { a = f.genExpr(args[0], nil) })
		if s, ok := args[0].(*parser.StringNode); a.bin || ok && isASCII(s.Unescaped.Value) {
			out.bin, out.binDeps = true, append(slices.Clone(recv.binDeps), a.binDeps...)
		}
	}
	return out
}

// noteForceEncoding: `s.force_encoding(enc)` of anything but a literal BINARY may make the binary String it was read
// from text (MRI changes it in place), so those locals are text in every read (decision 352).
func (f *fctx) noteForceEncoding(m *Method, recv expr, args []parser.Node) {
	if m.Name != "force_encoding" || !recv.bin || f.pass >= 2 || len(args) == 1 && f.encArg(args[0]) == encBinary {
		return
	}
	todo := slices.Clone(recv.binDeps) // and what those were read from: `y = x; y.force_encoding("UTF-8")` retags x's String too
	for len(todo) > 0 {
		d := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if !d.text {
			d.text = true
			todo = append(todo, d.binDeps...)
		}
	}
}

// binCarrier: the types the binary flag rides on, a String or the MatchData of a binary match (decision 352).
func binCarrier(t Type) bool {
	t = stripOpt(t)
	return isClass(t, "String") || isClass(t, "MatchData")
}

// readAll is `io.read(nil)`: the whole stream in the external encoding (UTF-8), not read(n)'s binary bytes.
func readAll(m *Method, args []parser.Node) bool {
	if m.Name != "__read_1" || len(args) != 1 {
		return false
	}
	_, ok := args[0].(*parser.NilNode)
	return ok
}

// binRegexpTwins are the Regexp methods whose String argument, when binary, takes a `__bin_*` twin.
var binRegexpTwins = map[string]bool{"=~": true, "match": true, "match?": true, "===": true}

// binTwin is m's `__bin_<name>` on a binary receiver, or a Regexp's on a binary argument (decision 352). It runs
// after overload picks a twin (decision 12), so `__gsub_block` has `__bin_gsub_block`.
func (f *fctx) binTwin(m *Method, recv expr, args []parser.Node) *entry {
	c, ok := recv.typ.(TClass)
	if !ok || strings.HasPrefix(m.Name, "__bin_") {
		return nil
	}
	base := "__bin_" + overloadBase(m.Name)
	if strings.HasPrefix(m.Name, "__") {
		base = "__bin_" + m.Name[2:]
	}
	switch {
	case recv.bin && c.C.RubyName == "String":
	case m.Name == "p" && m.Owner != nil && m.Owner.RubyName == "Kernel" && len(args) == 1:
		var a expr
		f.probe(func() { a = f.genExpr(args[0], nil) })
		if !a.bin {
			return nil
		}
		return c.C.lookup(base)
	case c.C.RubyName == "Regexp" && len(args) == 1 && binRegexpTwins[m.Name]:
		var a expr
		f.probe(func() { a = f.genExpr(args[0], nil) })
		if !a.bin {
			return nil
		}
		return c.C.lookup(base)
	default:
		return nil
	}
	if e := c.C.lookup(base); e != nil && len(args) >= requiredArgs(e.M) && len(args) <= len(e.M.Params) {
		return e
	}
	return nil
}

// callTwin is the twin a call takes instead of e: a reused window's (decision 386), its overload (decision 12), or a binary String's (decision 352).
func (f *fctx) callTwin(n parser.Node, e *entry, recv expr, args []parser.Node, block parser.Node) *entry {
	if o := f.windowViewEnum(n, e, recv.typ, block); o != nil {
		return o
	}
	if o := f.zipViewEnum(n, e, recv.typ, block); o != nil {
		return o
	}
	if o := f.fiddleTwinCall(e, recv, args, block); o != nil {
		return o
	}
	f.curBlock = block
	o := f.overload(e, recv.typ, args)
	f.curBlock = nil
	if o == nil {
		o = f.binTwin(e.M, recv, args)
	}
	return o
}

// gemIterValue is a gem's iterator call used as a value (`ENGLISH_VARS.each_value(&:freeze).freeze`, rubocop's
// SpecialGlobalVars): the loop runs as a statement, and its value is what the statement form answers, the receiver for a
// core each (decision 444).
func (f *fctx) gemIterValue(n parser.Node, m *Method, recv expr, block parser.Node) (expr, bool) {
	cn, ok := n.(*parser.CallNode)
	if !ok || !m.Iterator || block == nil || !f.lenient() || f.iterAsValue {
		return expr{}, false
	}
	tmp := f.newTmp()
	f.varDecl(tmp, "any", nil)
	call := *cn
	call.Receiver = &exprNode{Node: cn.Receiver, e: recv}
	if ba, ok := call.Block.(*parser.BlockArgumentNode); ok && !f.isBlockParam(ba.Expression) { // `&:freeze`, as genCallStmt lowers it
		if sym, ok := ba.Expression.(*parser.SymbolNode); ok {
			call.Block = symbolBlock(ba, sym.Unescaped.Value, len(m.Block.Params))
		}
	}
	f.iterAsValue = true
	ok = f.genIterCall(&call, tail{kind: tailAssign, target: tmp, typ: TAny{}})
	f.iterAsValue = false
	return expr{x: goExpr(tmp), typ: TAny{}}, ok
}

// holdsNilableArray reports an Array with an Array? among its elements or theirs: `[[1], nil]`.
func holdsNilableArray(t Type) bool {
	tc, ok := t.(TClass)
	if !ok || tc.C.RubyName != "Array" || len(tc.Args) != 1 {
		return false
	}
	el := stripOpt(tc.Args[0])
	return isOpt(tc.Args[0]) && isClass(el, "Array") || holdsNilableArray(el)
}

// chooserTwins are the forms Array#permutation and its siblings take for a count and no block.
var chooserTwins = setOf("combination", "__permutation_1", "repeated_combination", "repeated_permutation")

// enumAsGiven is `xs.each_cons(1.5)` without a block in user code: the count is read as 1, and inspect shows what was
// given (decision 646).
func (f *fctx) enumAsGiven(n parser.Node, o *entry, recv expr, args []parser.Node) (expr, bool) {
	if f.asGiven || len(args) != 1 || !strings.HasSuffix(o.M.Name, "_enum") && !chooserTwins[o.M.Name] || f.lenient() || f.f == nil || f.f.isPrelude() || isSplat(args[0]) {
		return expr{}, false
	}
	call, ok := n.(*parser.CallNode)
	if t := f.probeType(args[0], nil); !ok || !isClass(t, "Float") && !isAny(t) {
		return expr{}, false
	}
	self := f.valueOf(recv)
	self.x = f.pinX(self.x)
	given := f.valueOf(f.genExpr(args[0], nil))
	if _, lit := args[0].(*parser.FloatNode); !lit { // `-2.5` pinned would be a Go float64
		given.x = f.pinX(given.x)
	}
	as := []parser.Node{&exprNode{Node: args[0], e: given}}
	f.asGiven = true
	defer func() { f.asGiven = false }()
	made := f.callEntry(n, o, self, as, nil)
	return f.enumNamed(made, self, call.Name, as), true
}

func (f *fctx) callMethod0(n parser.Node, e *entry, recv expr, args []parser.Node, block parser.Node) expr {
	m := e.M
	f.c.inferRet(m)
	if o := f.nilableFetch(m, recv.typ, args, block); o != nil {
		return f.callEntry(n, o, recv, args, block)
	}
	if r, ok := f.mixedFetch(n, m, recv, args, block); ok {
		return r
	}
	if r, ok := f.gemCallForm(n, e, recv, args, block); ok {
		return r
	}
	if r, ok := f.indexAny(n, m, recv, args, block); ok {
		return r
	}
	o := f.callTwin(n, e, recv, args, block)
	if o == nil && (m.Name == "flatten" || m.Name == "flatten!") && !f.lenient() && f.f != nil && !f.f.isPrelude() && isClass(recv.typ, "Array") && holdsNilableArray(recv.typ) {
		f.errorf(n, "%s of an Array whose Arrays may be nil (%s) is not supported: its answer has no type; annotate it `Array[untyped]`", m.Name, recv.typ)
	}
	if r, ok := f.runTimeHash(n, e, recv, args, block); ok {
		return r
	}
	if r, ok := f.runTimeTwin(n, e, o, recv, args, block); ok {
		return r
	}
	if o != nil {
		if r, ok := f.enumAsGiven(n, o, recv, args); ok {
			return r
		}
		return f.callEntry(n, o, recv, args, block)
	}
	if chooserTwins[m.Name] && block == nil {
		if r, ok := f.enumAsGiven(n, e, recv, args); ok {
			return r
		}
	}
	env := f.callEnv(n, e, recv)
	f.checkVisibility(n, m, recv)
	recv = f.leafRecvSelf(recv, m)
	var armT Type // the `.rbs` overload arm this call takes (decision 12), picked before the merged parameters check the arguments
	if len(m.arms) > 0 {
		saved := f.armBlock
		armT, f.armBlock = f.callArm(n, m, args, block)
		defer func() { f.armBlock = saved }()
	}
	f.nilRecv = recv.typ
	f.defaultOfUnion(n, m, env)
	codes, restIdx := f.genArgs(n, m, env, args, nil)
	f.outArgs(n, m, args, codes)
	if m.Block != nil && m.Iterator && block == nil && !m.Block.Optional {
		if r, ok := f.iterEnum(n, e, recv, codes, env); ok {
			return r
		}
	}
	var fl *flagRet
	if m.Block != nil {
		if r, ok := f.gemIterValue(n, m, recv, block); ok {
			return r
		}
		if m.Iterator {
			f.errorf(n, "%s is an iterator (its block returns void); call it as a statement with a block", m.Name)
		}
		// Bind type params from the expected type before the block's closure,
		// whose parameter types may name them (`Hash.new { |h, k| }`).
		if n == f.retHintNode && f.retHint != nil {
			unify(m.Ret, f.retHint, env)
		}
		if b, ok := block.(*parser.BlockNode); ok && f.f.kwBlocks[b] && yieldsKeywords(m) {
			f.errorf(n, "the block's keyword parameters would take %s's yielded keywords: not supported (decision 369)", m.Name)
		}
		f.paramlessBlockEnv(n, m, env)
		var blkCode ast.Expr
		blkCode, fl = f.blockArgFlag(n, m, env, block)
		if restIdx >= 0 {
			codes = slices.Insert(codes, restIdx, blkCode)
		} else {
			codes = append(codes, blkCode)
		}
	} else if block != nil {
		f.unusedBlock(n, m)
	}
	f.bindTypeParams(n, m, env)
	f.valOptNils(m, codes, restIdx, env)
	ret := subst(m.Ret, env)
	out := withNode(flatCall(f.callX(e, recv, codes, env), m, env), ret)
	if fl != nil {
		out = f.flagTwinCall(fl, out)
	}
	out = f.blocklessReturn(n, m, block, env, out)
	if m.Name == "const_get" && m.Owner.RubyName == "Module" {
		if t := f.constGetType(recv, args); t != nil {
			if isOpt(t) {
				// the constant table holds T? as T or nil (see Opt)
				out.x = f.coerce(n, expr{x: out.x, typ: TAny{}}, t)
			} else {
				out.x, out.assert = assertX(out.x, f.c.goType(t)), true
			}
			out.typ = t
		}
	}
	out = f.narrowNew(m, recv, out)
	if f.c.selfReturnAsserts(e, recv.typ) {
		out.x, out.assert = assertX(out.x, f.c.goType(recv.typ)), true
	} else if f.c.selfVarReturns(e, recv.typ) {
		out.x, out.assert = assertX(goCall("any", "", out.x), "Self"), true
	} else if o, ok := e.M.Ret.(TOpt); ok && typeEq(o.Elem, TVar{Name: "Self"}) && isSelfVar(recv.typ) && e.Owner != nil && !e.M.Owner.universal && isInterfaceCall(out.x) {
		// `-> self?` too (concurrent-ruby's Future#set calling execute): the interface method answers its class's interface, nil in it (decision 664)
		out.x = goCall("OptOf", "[Self]", goCall("any", "", out.x), strLit("Self"))
	}
	if armT != nil {
		return f.narrowToArm(n, flatOpt(out), subst(armT, env))
	}
	return flatOpt(out)
}

// narrowNew: `klass.new` returns the hierarchy's root type; narrow to the class the receiver is statically known to be.
func (f *fctx) narrowNew(m *Method, recv, out expr) expr {
	if m.Kind != kindSynth || m.Name != "new" {
		return out
	}
	if meta := f.metaOfType(recv.typ); meta != nil && meta.metaOf != meta.metaOf.root() {
		out.typ = TClass{C: meta.metaOf}
		out.x, out.assert = assertX(out.x, f.c.goType(out.typ)), true
	}
	return out
}

// flatOpt collapses a nested optional result: a generic E? instantiated
// with E = T? is a Go **T, and with E = untyped a *any, but Ruby has one nil.
func flatOpt(e expr) expr {
	o, ok := e.typ.(TOpt)
	switch {
	case !ok:
	case isAny(o.Elem):
		return withX(goCall("Opt", "", nodeOf(e)), expr{typ: flatOptType(e.typ), nilable: true})
	case isUnion(o.Elem): // E? with E = A | B: the box opens into the union, nil a member (decision 150)
		return withNode(goCall("Opt", "", nodeOf(e)), flatOptType(e.typ))
	case isOpt(o.Elem): // E? with E = T?: Go's *(T?), opened to T? whatever T? is (a box, a leaf's *C, an interface)
		return expr{x: goCall("rbFlatNil", "", xOf(e)), typ: flatOptType(e.typ)}
	}
	return e
}

// flatOptType is the type a call's result has once flatOpt opened it: `E?` with E untyped is untyped, with E = A | B
// that union with nil a member, with E = T? it is T?. The type graph gives a call the same (decision 579).
func flatOptType(t Type) Type {
	o, ok := t.(TOpt)
	switch {
	case !ok:
	case isAny(o.Elem), isOpt(o.Elem):
		return o.Elem
	case isUnion(o.Elem):
		return optOf(o.Elem)
	}
	return t
}

// newBySubclass is `klass.new(v)` where klass is a class or one of its subclasses and some subclass's new takes other Go
// parameter types (Homebrew's Version::Token.create: StringToken.new(String), NumericToken.new(String | Integer)): one
// interface assertion cannot name both, so a type switch picks the class and converts each argument to its new's
// parameter (decision 290). Positional parameters only; anything else keeps the single assertion.
func (f *fctx) newBySubclass(m *Method, recv expr, args []ast.Expr, env map[string]Type, ret string) (ast.Expr, bool) {
	if f.exactMeta && isIdent(recv.x, "self") { // a class object's own wrapper: self is that class, never a subclass
		return nil, false
	}
	if m.calleeDefaults || m.kwMask() || m.Block != nil || len(args) != len(m.Params) || slices.ContainsFunc(m.Params, func(p Param) bool { return p.Rest || p.Keyword || p.KwRest }) {
		return nil, false
	}
	type arm struct {
		meta *Class
		m    *Method
	}
	var arms []arm
	queue := []*Class{m.Owner.metaOf}
	for len(queue) > 0 {
		k := queue[0]
		queue = queue[1:]
		queue = append(queue, k.Subclasses...)
		if k.meta == nil {
			continue
		}
		e := k.meta.lookup("new")
		if e == nil || e.M == m || len(e.M.Params) != len(m.Params) || e.M.calleeDefaults || e.M.kwMask() || e.M.Block != nil ||
			slices.ContainsFunc(e.M.Params, func(p Param) bool { return p.Rest || p.Keyword || p.KwRest }) {
			continue
		}
		arms = append(arms, arm{k.meta, e.M})
	}
	if len(arms) == 0 {
		return nil, false
	}
	pinned := make([]ast.Expr, len(args))
	var body, cases []ast.Stmt
	for i, a := range args {
		name := fmt.Sprintf("a%d", i)
		pinned[i] = id(name)
		body = append(body, &ast.DeclStmt{Decl: varDeclOf(name, typeX(f.c.goType(subst(m.Params[i].Type, env))), a)})
	}
	body = append(body, define([]ast.Expr{id("r")}, goCall("any", "", xOf(recv))))
	for _, a := range arms {
		conv := make([]ast.Expr, len(pinned))
		for i, p := range a.m.Params {
			base := subst(m.Params[i].Type, env)
			if typeEq(base, p.Type) {
				conv[i] = pinned[i]
				continue
			}
			// the subclass may take less than the base (String where String? is): checked when this class is the one
			boxed := f.coerce(nil, expr{x: pinned[i], typ: base}, TAny{})
			conv[i] = f.coerce(nil, expr{x: boxed, typ: TAny{}}, p.Type)
		}
		cases = append(cases, caseOf(xs(typeX("*"+a.meta.Name)), retX(methodCall(id("c"), "New", conv...))))
	}
	ps, _ := f.c.sig(m, env)
	body = append(body, typeSwitch("c", id("r"), cases...), retX(methodCall(assertX(id("r"), "interface{ New("+ps+") "+ret+" }"), "New", pinned...)))
	return callOf(blockLit("() "+ret, body...)), true
}

// callX is the call of entry e on recv.
func (f *fctx) callX(e *entry, recv expr, args []ast.Expr, env map[string]Type) ast.Expr {
	m := e.M
	recv.x = f.materialize(recv)
	if m.Owner == nil {
		return &ast.CallExpr{Fun: leaf(m.GoName), Args: args}
	}
	if x, ok := f.containerCallX(e, recv, args, env); ok {
		return x
	}
	if newByAssert(m, recv) {
		// `new` on a class object of unknown exact class: assert for it.
		ps, ret := f.c.sig(m, env)
		if code, ok := f.newBySubclass(m, recv, args, env, ret); ok {
			return code
		}
		return methodCall(&ast.TypeAssertExpr{X: goCall("any", "", nodeOf(recv)), Type: leaf("interface{ New(" + ps + ") " + ret + " }")}, "New", args...)
	}
	selfRecv := f.nilSelf(recv, m)
	if x, ok := f.directCall(e, selfRecv, recv, args, env); ok {
		return x
	}
	// A primitive's non-direct method is called by its free func, never its forwarder, so the pruner drops unused forwarders (decision 86).
	direct := f.c.isDirectMethod(m)
	free := f.staticDef == m || m.generic() || (staticPrivate(m) && !direct) || (m.Owner.GoType == "" && !f.hasForwarder(recv.typ, e)) || (m.Owner.GoType != "" && !direct) ||
		m.Owner.universal && mentionsSelf(m.Ret) || // an interface declares `-> self` as `any`; the free func returns Self
		f.leafCall(recv)
	if !free && f.plainCalls && isIdent(recv.x, "self") && f.owner != nil && !direct {
		if x, ok := f.wrapperSelfCall(e, args); ok {
			return x
		}
	}
	if !free && m.Name == "initialize" && !inInterface(m) {
		// an overridden private initialize dispatches (decision 253) but is never an interface slot: through an
		// interface-typed receiver (SystemCallErrorI) it is the free func
		t := f.methodExprType(m, recv)
		free = t != "" && !strings.HasPrefix(t, "(")
	}
	if !free {
		if t := f.methodExprType(m, recv); t != "" {
			return methodCall(leaf(t), m.GoName, append([]ast.Expr{nodeOf(recv)}, args...)...)
		}
		return methodCall(nodeOf(recv), m.GoName, args...)
	}
	if tv, ok := recv.typ.(TVar); ok && tv.Name == "Self" && f.c.plainSelf(m) && f.m != nil && !f.c.plainSelf(f.m) && isIdent(selfRecv.x, "self") && strings.HasPrefix(m.Owner.objType(), "*") && f.owner != nil && !f.owner.IsModule && f.owner.isSubclassOf(m.Owner) {
		// a class nothing subclasses takes its pointer, and self here is a type parameter: a body that answers self (decision 664)
		selfRecv.x = &ast.TypeAssertExpr{X: goCall("any", "", nodeOf(selfRecv)), Type: goExpr(m.Owner.objType())}
	}
	return staticCall(m, f.typeArgs(m, recv.typ, env), nodeOf(selfRecv), args)
}

// coreEachValue is a core each-like iterator's value in value position (`f(xs.each { })`, `xs.send(:each) { }`): its
// receiver, as MRI's each answers self (decision 365); the call runs as the iterator statement on the pinned receiver.
func (f *fctx) coreEachValue(n parser.Node, m *Method, recv expr, block parser.Node) (expr, bool) {
	c, ok := n.(*parser.CallNode)
	if !ok || f.lenient() || !m.Iterator || block == nil || !coreEach(m) {
		return expr{}, false
	}
	tmp := f.newTmp()
	pinned := *c
	pinned.Receiver = &exprNode{Node: c.Receiver, e: expr{x: goExpr(tmp), typ: recv.typ}}
	if a := callArgs(c); (c.Name == "send" || c.Name == "public_send" || c.Name == "__send__") && len(a) > 0 { // `xs.send(:each) { }`: the call it names
		pinned.Name = m.Name
		pinned.Arguments = &parser.ArgumentsNode{Location: c.Location, Arguments: a[1:]}
	}
	iter := false
	f.probe(func() { iter = f.genIterCall(&pinned, tail{}) }) // a form genIterCall does not take keeps callMethod0's error
	if !iter {
		return expr{}, false
	}
	f.define(goExpr(tmp), f.materialize(recv))
	val := f.eachValue(m, expr{x: goExpr(tmp), typ: recv.typ})
	if !f.breaksNil(&pinned) {
		f.genIterCall(&pinned, tail{})
		return val, true
	}
	res, bt, typ := f.brokenResult(val.typ) // nil when the block breaks
	f.iterBroke = bt
	f.genIterCall(&pinned, tail{})
	f.iterBroke = nil
	f.assignTo(goExpr(res), f.coerce(n, val, typ))
	if bt.used {
		f.label(bt.label)
	}
	return expr{x: goExpr(res), typ: typ}, true
}

// eachValue is what the core each-like iterator m answers once it ran on recv, a temp: recv, but an Enumerator's source
// (`xs.each_char.each { }` is xs), or nil where the signature says nil (Pathname#each_line).
func (f *fctx) eachValue(m *Method, recv expr) expr {
	if m.sig != nil {
		if _, null := m.sig.Return.(rbs.Nil); null {
			return expr{x: leaf("nil"), typ: TNil{}, lit: true}
		}
	}
	if tc, ok := recv.typ.(TClass); ok {
		switch x := xOf(recv); tc.C.RubyName {
		case "Enumerator": // the iteration's own value, as StopIteration#result; Enumerable's others answer the Enumerator
			switch m.Name {
			case "each_entry", "reverse_each", "each_slice", "each_cons":
				return recv
			}
			return expr{x: goCall("rbEachValue", "", selX(x, "res"), selX(x, "recv")), typ: TAny{}}
		case "Enumerator::Lazy":
			return expr{x: goCall("rbLazyResult", "", selX(x, "src"), selX(x, "meth")), typ: TAny{}}
		}
	}
	return recv
}

// nilSelf is recv as an Object free func's `self any`: nil itself, not a typed nil pointer (decision 362).
func (f *fctx) nilSelf(recv expr, m *Method) expr {
	if m.Owner.universal && isClass(recv.typ, "NilClass") && f.c.plainSelf(m) {
		recv.x = goCall("rbNilAny", "", xOf(recv))
	}
	return recv
}

// wrapperSelfCall is a wrapper body's self call: the owner's free func over its interface (any for Kernel), so no
// forwarder is selected (decision 209).
func (f *fctx) wrapperSelfCall(e *entry, args []ast.Expr) (ast.Expr, bool) {
	m := e.M
	targ := "any"
	if !m.Owner.universal {
		targ = f.c.ownerIface(f.owner, e)
	}
	switch {
	case targ != "" && f.c.plainSelf(m):
		return freeCall(freeFuncName(m), "", leaf("self"), args), true
	case targ != "":
		return freeCall(freeFuncName(m), "["+targ+"]", leaf("self"), args), true
	}
	return nil, false
}

// dispatchCall renders a call that bypasses Go method dispatch (dispatch.go): a direct call or an rbSend_ type switch,
// for a dispatchable method on a struct-typed receiver. Not for the method a Method object binds (staticDef: MRI runs
// that definition, not an override) nor for a Dyn wrapper body's self call (its owner's free func, decision 209).
func (f *fctx) dispatchCall(e *entry, recv expr, args []ast.Expr) (ast.Expr, bool) {
	if code, ok := f.intOpCode(e.M, recv, args); ok { // not a dispatch, but the same early exit (decision 381)
		return code, true
	}
	if f.staticDef == e.M || f.plainCalls && isIdent(recv.x, "self") || staticPrivate(e.M) {
		return nil, false // a private method nothing overrides is its free func already, a module's over the caller's Self
	}
	owner := f.staticStruct(recv)
	if owner == nil || !f.c.dispatchable(e.Owner, e.M) {
		return nil, false
	}
	if owner.IsModule && !owner.universal && !e.Owner.universal && e.Owner != owner && e.Owner.IsModule {
		// self in a module body reaching a module it includes: everything that includes this module includes that
		// one, so self is one of its includers, asserted to its constraint (decision 234)
		mod := ast.Expr(&ast.IndexExpr{X: goExpr(e.Owner.selfName()), Index: ast.NewIdent("any" + comma(strings.Join(f.c.moduleCallArgs(e), ", ")))})
		return f.c.sendCall(e, &ast.TypeAssertExpr{X: goCall("any", "", xOf(recv)), Type: mod}, args), true
	}
	if owner.IsModule && !owner.universal && !e.Owner.universal && e.Owner != owner {
		return nil, false // self in a module body reaching another class's method: that is the constraint's
	}
	return f.c.sendCall(e, xOf(recv), args), true
}

// staticStruct is the non-generic struct class a receiver is statically known to be an instance of (a subclass at run
// time), or nil: a class-typed value, or self in a struct class body.
func (f *fctx) staticStruct(recv expr) *Class {
	switch t := recv.typ.(type) {
	case TStrBuf:
		panic(strBufUnhandled("staticStruct"))
	case TClass:
		if t.C.isStruct() && len(t.C.TypeParams) == 0 && !t.C.hashBase && !t.C.universal {
			return t.C
		}
	case TVar:
		if t.Name == "Self" && f.owner != nil && (f.owner.isStruct() && len(f.owner.TypeParams) == 0 || f.owner.IsModule) {
			return f.owner // a struct class's body, or a module's: self is some includer, a universal name dispatches over all
		}
	case TAny, TFunc, TNil, TOpt, TTuple, TUnion, TVoid:
	}
	return nil
}

// methodExprType is the Go type a call on a receiver of static type t is written as a method expression of
// (`String.Upcase(s)`, `FooI.Bar(x)`), so the pruner keeps the method on that type and its implementers alone
// instead of on every class with the name (decision 122); "" keeps the plain `x.M()` form: a generic class, a
// module constraint (no method expressions on type parameters), or a struct's Dyn wrapper body, which shared
// arms compare textually.
func (f *fctx) methodExprType(m *Method, recv expr) string {
	if f.plainCalls {
		return ""
	}
	switch t := recv.typ.(type) {
	case TStrBuf:
		panic(strBufUnhandled("methodExprType"))
	case TClass:
		if t.C.universal || t.C.IsModule || len(t.C.TypeParams) > 0 {
			return ""
		}
		if t.C.metaOf != nil && m.Name == "new" { // `new` is not in a metaclass's interface (its signature is the class's own); a class object is the concrete *Foo_Meta
			return "(*" + t.C.Name + ")"
		}
		if gt := f.c.goType(t); strings.HasPrefix(gt, "*") {
			return "(" + gt + ")"
		} else {
			return gt
		}
	case TVar:
		if t.Name == "Self" && f.owner != nil && f.owner.isStruct() && !f.owner.universal && !f.owner.IsModule && len(f.owner.TypeParams) == 0 {
			return f.owner.ifaceName()
		}
	case TAny, TFunc, TNil, TOpt, TTuple, TUnion, TVoid:
	}
	return ""
}

// typeArgs are explicit because Go would infer from argument Go types (untyped const, *Foo, *Foo_Meta), not the Ruby binding.
func (f *fctx) typeArgs(m *Method, recvT Type, env map[string]Type) string {
	ts := []Type{}
	if m.Owner.GoType == "" && !f.c.plainSelf(m) {
		if s, ok := env["Self"].(TClass); ok && m.Owner.IsModule && classOf(recvT) != nil && classOf(recvT) != s.C && classOf(recvT).isSubclassOf(s.C) {
			recvT = s // bound at the superclass whose <=> answers the module (stubImplementer)
		}
		ts = append(ts, recvT)
	}
	for _, p := range m.Owner.TypeParams {
		ts = append(ts, env[p])
	}
	for _, p := range m.TypeParams {
		ts = append(ts, env[p])
		if o, ok := env[p].(TOpt); ok && isClassValue(o.Elem) { // the generic body's rbAs[U] boxes into it at run time
			if f.c.optConv == nil {
				f.c.optConv = map[string]bool{}
			}
			f.c.optConv[f.c.goType(o.Elem)] = true
		}
	}
	if len(ts) == 0 {
		return ""
	}
	gs := make([]string, len(ts))
	for i, t := range ts {
		if t == nil {
			return "" // unbound: leave it to Go's inference
		}
		if gs[i] = f.c.goType(t); gs[i] == "" {
			return ""
		}
	}
	return "[" + strings.Join(gs, ", ") + "]"
}

// hasForwarder reports whether the receiver's Go type carries a method for e.
func (f *fctx) hasForwarder(recvT Type, e *entry) bool {
	if e.Owner == nil || staticPrivate(e.M) || e.M.generic() {
		return false
	}
	switch t := recvT.(type) {
	case TStrBuf:
		panic(strBufUnhandled("hasForwarder"))
	case TClass:
		if t.C.universal || t.C.IsModule {
			return false
		}
		return f.c.wantsForwarder(t.C, *e)
	case TVar:
		if t.Name != "Self" || f.owner == nil || f.owner.universal {
			return false
		}
		if f.owner.isStruct() {
			return true
		}
		if f.owner.IsModule {
			return f.c.selfCalls(f.owner)[e.M.Name]
		}
		return e.Owner == f.owner
	case TAny, TFunc, TNil, TOpt, TTuple, TUnion, TVoid: // no Go method set to forward to
	}
	return false
}

// selfReturnAsserts reports whether a `-> self` call on a struct value needs a Go type assertion: an inherited
// forwarder returns the defining class's interface. A universal method's is its typed free func (callCode).
func (c *Compiler) selfReturnAsserts(e *entry, recvT Type) bool {
	v, ok := e.M.Ret.(TVar)
	if !ok || v.Name != "Self" || e.Owner == nil || e.M.Owner.universal {
		return false
	}
	rc, ok := recvT.(TClass)
	return ok && rc.C.isStruct() && e.Entry != rc.C && !rc.C.leaf() // a leaf's generic call is instantiated with *C: it returns *C (decision 359)
}

// isInterfaceCall reports x as `CI.Name(self, ...)`, a call written as an interface's method expression.
func isInterfaceCall(x ast.Expr) bool {
	call, ok := ast.Unparen(x).(*ast.CallExpr)
	if !ok {
		return false
	}
	_, ok = call.Fun.(*ast.SelectorExpr)
	return ok
}

// selfVarReturns reports whether a `-> self` call on self in a generic method body (MacOSVersion#strip_patch calling
// Version#major_minor) needs asserting back to Self: the Go interface method returns its class's interface.
func (c *Compiler) selfVarReturns(e *entry, recvT Type) bool {
	v, ok := e.M.Ret.(TVar)
	return ok && v.Name == "Self" && isSelfVar(recvT) && e.Owner != nil && !e.M.Owner.universal
}

// genInMethodRequire is a require in a method body: resolved at run time against what was compiled (decision 197),
// else a no-op for a library the prelude has, and a compile error for a file rugaroo would have to load.
func (f *fctx) genInMethodRequire(n *parser.CallNode) expr {
	if f.c.methodRequiresRuntime && !f.f.isPrelude() {
		return f.genRuntimeRequire(n)
	}
	switch {
	case f.c.gemFile(f.f) && f.c.nestedRequired[f.c.nestedTarget(f.f, n)]:
		return f.genRuntimeRequire(n) // compiled in with the file that names it (loadNestedRequires)
	case f.c.gemFile(f.f) && slices.ContainsFunc(f.c.computedRequires, func(s computedSite) bool { return s.call == n }):
		return f.genRuntimeRequire(n) // of a file boot loaded (loadComputedRequires)
	case f.c.gemFile(f.f) && len(f.c.bootLoaded) > 0 && f.c.nestedTarget(f.f, n) != "":
		return f.genRuntimeRequire(n) // a file boot never loaded (the other arm of Roda's `if Rack.release >= '3'`): MRI's LoadError where it runs
	case f.c.missingLib(f.f, n):
		return f.genRuntimeRequire(n) // an optional gem that is not installed (tzinfo's `require 'tzinfo/data'`): MRI's LoadError where it runs (decision 664)
	case n.Name == "require_relative" && !f.f.isPrelude():
		f.errorf(n, "require_relative must be a top-level statement: rugaroo loads files at compile time")
	case n.Name == "require" && f.c.findRequire(f.f, n) != "":
		f.errorf(n, "require of a file on the -I path must be a top-level statement: rugaroo loads files at compile time")
	}
	return expr{x: nil, stmt: true, typ: TVoid{}}
}

// bindUntyped binds each of m's type parameters ts name that nothing bound yet to untyped.
func bindUntyped(m *Method, env map[string]Type, ts ...Type) {
	var vs []string
	for _, t := range ts {
		freeVars(t, &vs)
	}
	for _, v := range vs {
		if _, bound := env[v]; !bound && slices.Contains(m.TypeParams, v) {
			env[v] = TAny{}
		}
	}
}

// isClassValue: a concrete class type (no type variables, not Object's any), whose T? is a pointer to its Go type.
func isClassValue(t Type) bool {
	c, ok := t.(TClass)
	return ok && !c.C.universal && !mentionsVar(t)
}

// blocklessReturn converts a call's untyped result to the gem sig's `U | String` without the members only the
// absent block could bind (decision 321): `popen_read(cmd)` is a String where `popen_read(cmd) { |io| ... }` is not.
func (f *fctx) blocklessReturn(n parser.Node, m *Method, block parser.Node, env map[string]Type, out expr) expr {
	if t, ok := f.c.guardedEnum(m, out.typ); ok && block == nil {
		if isOpt(out.typ) {
			return withNode(derefOpt(f.materialize(out), out.typ), t)
		}
		return withNode(rbAsCall(f.c.goType(t), f.materialize(out), t.String()), t)
	}
	if t, ok := f.c.guardedSelf(m, out.typ, env); ok && block != nil {
		return withNode(rbAsCall(f.c.goType(t), f.materialize(out), t.String()), t)
	}
	if m.retUnion == nil || !isAny(out.typ) || block != nil || m.Block == nil {
		return out
	}
	var blockVars []string
	freeVars(TFunc{Params: m.Block.Params, Ret: m.Block.Ret}, &blockVars)
	t := subst(dropVars(m.retUnion, blockVars), env)
	if isAny(t) || mentionsVar(t) {
		return out
	}
	return withNode(f.coerce(n, out, t), t)
}

// dropVars removes from a union return type (retUnion) the method type variables in vars, those only a block the
// call did not pass could bind (decision 321): Sorbet's `.returns(T.any(T.type_parameter(:U), String))` is String
// when no block is given.
func dropVars(t Type, vars []string) Type {
	u, ok := t.(TUnion)
	if !ok {
		return t
	}
	var keep []Type
	for _, m := range u.Members {
		if v, isVar := stripOpt(m).(TVar); isVar && slices.Contains(vars, v.Name) {
			continue
		}
		keep = append(keep, m)
	}
	if len(keep) == 0 {
		return TAny{}
	}
	return unionOf(keep...)
}

// foldInt is an Integer expression of literals only (`(1 << 64) - 1`), computed exactly.
func (f *fctx) foldInt(n parser.Node) (*big.Int, bool) {
	return f.foldIntPow(n, f.intMode() == "promote")
}

// foldIntPow is foldInt, folding a power too when pow is set.
func (f *fctx) foldIntPow(n parser.Node, pow bool) (*big.Int, bool) {
	switch n := n.(type) {
	case *parser.IntegerNode:
		v, ok := new(big.Int).SetString(strings.ReplaceAll(f.f.text(n.Location), "_", ""), 0)
		return v, ok
	case *parser.ParenthesesNode:
		if st := soleStmt(n.Body); st != nil {
			return f.foldIntPow(st, pow)
		}
	case *parser.CallNode:
		if n.Receiver == nil || n.Block != nil {
			return nil, false
		}
		a, ok := f.foldIntPow(n.Receiver, pow)
		if !ok {
			return nil, false
		}
		args := callArgs(n)
		if n.Name == "-@" && len(args) == 0 {
			return new(big.Int).Neg(a), true
		}
		if len(args) != 1 {
			return nil, false
		}
		b, ok := f.foldIntPow(args[0], pow)
		if !ok {
			return nil, false
		}
		switch n.Name {
		case "+":
			return new(big.Int).Add(a, b), true
		case "-":
			return new(big.Int).Sub(a, b), true
		case "*":
			return new(big.Int).Mul(a, b), true
		case "/":
			if b.Sign() != 0 { // Ruby's division floors
				q, r := new(big.Int).QuoRem(a, b, new(big.Int))
				if r.Sign() != 0 && r.Sign() != b.Sign() {
					q.Sub(q, big.NewInt(1))
				}
				return q, true
			}
		case "**":
			if pow && b.Sign() >= 0 && b.IsInt64() && b.Int64() < 1024 {
				return new(big.Int).Exp(a, b, nil), true
			}
		case "<<":
			if b.Sign() >= 0 && b.IsInt64() && b.Int64() < 1024 {
				return new(big.Int).Lsh(a, uint(b.Int64())), true //nolint:gosec // 0 <= b < 1024, checked above
			}
		}
	}
	return nil, false
}

// newSigsDiffer reports whether a subclass's new has another Go signature than m's.
func (f *fctx) newSigsDiffer(m *Method) bool {
	ps, _ := f.c.sig(m, nil)
	queue := slices.Clone(m.Owner.metaOf.Subclasses)
	for len(queue) > 0 {
		k := queue[0]
		queue = append(queue[1:], k.Subclasses...)
		if k.meta == nil {
			continue
		}
		// any other Go shape: keywords, a rest, or another count (rubocop's RedundantCopDisableDirective#initialize takes a
		// third argument, and Base#ready's `self.class.new(config, options)` asserted the two-argument New; decision 444)
		if e := k.meta.lookup("new"); e != nil && e.M != m {
			if qs, _ := f.c.sig(e.M, nil); qs != ps {
				return true
			}
		}
	}
	return false
}

// gemCallShortcut is a gem's call that decision 324 compiles otherwise: a `new` over subclasses of another keyword
// shape (dispatched at run time), unpack's wrapping twin, literal Integer arithmetic folded, a wrapping `<<`.
func (f *fctx) gemCallShortcut(n parser.Node, e *entry, recv expr, args []parser.Node, block parser.Node) (expr, bool) {
	if f.lenient() && f.m != nil && e.M.Name == "new" && e.M.Owner != nil && e.M.Owner.metaOf != nil && !recv.classObj && f.newSigsDiffer(e.M) {
		// a gem's `klass.new(h, s, *args, **kw)` over subclasses whose initialize takes other keywords (elftools'
		// Section.create): dispatched on the class object at run time (decision 324)
		return f.genDynCall(n, recv, "new", args), true
	}
	if f.lenient() && block == nil && (e.M.Name == "unpack" || e.M.Name == "unpack1") && e.M.Owner == f.c.classes["String"] {
		if lit, ok := firstStringArg(args); ok && e.M.Name == "unpack" && unpackIntsRe.MatchString(lit) {
			if w := f.c.classes["String"].lookup("__unpack_ints"); w != nil { // starred integer directives: Array[Integer] (decision 465)
				return f.callMethod(n, w, recv, args, block), true
			}
		}
		if w := literalTwin(e.M, f.c.classes["String"], args, f.f); w != nil && w.M.Name == "__unpack1_digits" { // digits are a String, which does not wrap
			return f.callMethod(n, w, recv, args, block), true
		}
		if w := f.c.classes["String"].lookup("__" + e.M.Name + "_wrap"); w != nil { // a gem's 64-bit fields wrap (decision 324)
			return f.callMethod(n, w, recv, args, block), true
		}
	}
	if f.lenient() && block == nil && e.M.Owner == f.c.classes["Integer"] {
		return f.gemIntegerCall(n, e, recv, args)
	}
	if call, ok := n.(*parser.CallNode); ok && call.Name == "**" && e.M.Name == "**" && f.intMode() == "promote" && e.M.Owner == f.c.classes["Integer"] {
		if v, ok := f.foldInt(n); ok && v.IsInt64() { // `10 ** 12` under promote: a constant that fits stays an Integer (decision 372)
			return expr{x: goCall("Integer", "", goExpr(v.String())), typ: f.cls("Integer"), lit: true}, true
		}
	}
	return expr{}, false
}

// gemIntegerCall is a gem's Integer arithmetic: literals folded exactly and saturated to int64, `<<` mod 2**64, as
// Go's shift (decision 324).
func (f *fctx) gemIntegerCall(n parser.Node, e *entry, recv expr, args []parser.Node) (expr, bool) {
	call, isCall := n.(*parser.CallNode)
	if isCall && call.Name == e.M.Name { // not case's `when 0`, which hands its === the literal
		if v, ok := f.foldIntPow(n, true); ok && v.IsInt64() { // `((2**64) / 2) - 1`: only the parts overflow; a power that is itself too big still raises
			return expr{x: goCall("Integer", "", goExpr(v.String())), typ: f.cls("Integer"), lit: true}, true
		}
		if v, ok := f.foldInt(n); ok {
			f.warn(n, "Integer %s does not fit in 64 bits (no Bignum); using the nearest", v)
			bound := ast.Expr(callOf(leaf("Integer"), &ast.BasicLit{Kind: token.INT, Value: "9223372036854775807"})) // math.MaxInt64 spelled out: a gem local named math would shadow the package
			if v.Sign() < 0 {
				bound = callOf(leaf("Integer"), &ast.UnaryExpr{Op: token.SUB, X: &ast.BasicLit{Kind: token.INT, Value: "9223372036854775808"}})
			}
			return expr{x: bound, typ: f.cls("Integer"), lit: true}, true
		}
	}
	if e.M.Name == "<<" && len(args) == 1 && !isSplat(args[0]) {
		a := f.genExpr(args[0], f.cls("Integer"))
		return expr{x: goCall("rbIntShlWrap", "", f.coerce(n, recv, f.cls("Integer")), f.coerce(args[0], a, f.cls("Integer"))), typ: f.cls("Integer")}, true
	}
	return expr{}, false
}

// untypedTwinArg: a gem's call whose first argument is untyped, of a method with decision-12 twins by class
// (`sub`'s `__sub_regexp`): the dispatcher picks the twin by the argument's run-time class (dynClassOverloads).
func (f *fctx) untypedTwinArg(e *entry, recvT Type, args []parser.Node, block parser.Node) bool {
	m := e.M
	rc, ok := recvT.(TClass)
	if !f.lenient() || block != nil || len(args) == 0 || !ok || strings.HasPrefix(m.Name, "__") || !classTwins(m.Name) {
		return false
	}
	prefix := "__" + overloadBase(m.Name) + "_"
	twin := slices.ContainsFunc(rc.C.methodSet(), func(x entry) bool {
		rest := strings.TrimPrefix(x.M.Name, prefix)
		// `__tcp_enum` is the block-less form (net-ftp's `Socket.tcp(host, port)`, decision 416), `__delete_block` the one with a block, `__concat_many` the one for other counts and `__values_at_any` indexAny's, not by-class twins
		if rest == x.M.Name || rest == "" || rest[0] == '_' || rest == "enum" || rest == "many" || x.M.Name == "__values_at_any" || rest[0] >= '0' && rest[0] <= '9' || x.M.Block != nil {
			return false
		}
		f.c.resolveMethod(x.M) // its parameters, which nothing may have asked for yet
		return len(x.M.Params) == len(m.Params) || len(args) > len(m.Params) && len(args) >= requiredArgs(x.M) && len(args) <= len(x.M.Params)
	})
	if !twin || rc.C.lookup(prefix+"dyn") != nil { // `__at_dyn` asks the class itself (decision 610)
		return false
	}
	if f.c.resolveMethod(m); len(m.Params) > 0 && isAny(m.Params[0].Type) {
		return false // the method itself takes anything (`Set.new(untyped)`, whose twins are for typed arguments; decision 444)
	}
	var a expr
	f.probe(func() { a = f.genExpr(args[0], nil) })
	_, union := a.typ.(TUnion) // a gem's `Integer | Regexp | String`, as classOverload reads it (decision 648)
	return isAny(a.typ) || union && !lookupOwners[m.Owner.RubyName]
}

// runTimeHash is a program's `s.gsub(pat, by)` where by is untyped: a Hash maps each match, any other value is the
// replacement (decision 646).
func (f *fctx) runTimeHash(n parser.Node, e *entry, recv expr, args []parser.Node, block parser.Node) (expr, bool) {
	m := e.M
	if m.Name != "sub" && m.Name != "gsub" || len(args) != 2 || block != nil || !isClass(recv.typ, "String") || m.File == nil || !m.File.isPrelude() ||
		f.f == nil || f.f.isPrelude() || f.lenient() || slices.ContainsFunc(args, isSplat) {
		return expr{}, false
	}
	by := e.Owner.lookup("__" + m.Name + "_regexp_hash")
	var with expr
	f.probe(func() { with = f.genExpr(args[1], nil) })
	if by == nil || with.typ == nil || !isAny(with.typ) || isUnknown(with.typ) || isNilIdent(with.x) {
		return expr{}, false
	}
	pin := func(v expr) expr {
		t := expr{x: goExpr(f.newTmp()), typ: v.typ}
		f.define(t.x, f.materialize(v))
		return t
	}
	self := pin(recv)
	pat := pin(f.genExpr(args[0], nil))
	with = pin(f.genExpr(args[1], nil))
	res := expr{x: goExpr(f.newTmp()), typ: recv.typ}
	f.varDecl(goRender(res.x), f.c.goType(recv.typ), nil)
	call := func(to *entry, first, second expr) func() {
		return func() {
			as := []parser.Node{&exprNode{Node: args[0], e: first}, &exprNode{Node: args[1], e: second}}
			f.assignTo(res.x, f.coerce(n, f.callMethod(n, to, self, as, nil), recv.typ))
		}
	}
	f.openIf(nil, goCall("rbHashArg", "", xOf(with)))
	f.arm(call(by, expr{x: goCall("rbPattern", "", f.coerce(args[0], pat, TAny{})), typ: f.cls("Regexp")}, with))
	f.elseBlock()
	f.arm(func() { call(e, pat, expr{x: f.coerce(args[1], with, recv.typ), typ: recv.typ})() })
	f.closeBlock()
	return res, true
}

// runTimeTwin is a program's core call whose first argument is untyped (`s.sub(pat, "")`, pat a Regexp or a String): the
// argument's class picks between the method and its twins by class where the call stands, so the receiver stays typed and
// the result keeps its type. Twins that answer another type are left out: the call's type cannot depend on the run
// (`xs[u]` is an element, so a Range there raises; decision 642). count is e's twin by how many arguments there are.
func (f *fctx) runTimeTwin(n parser.Node, e, count *entry, recv expr, args []parser.Node, block parser.Node) (expr, bool) {
	m := e.M
	rc, ok := recv.typ.(TClass)
	if !ok || block != nil || len(args) == 0 || m.File == nil || !m.File.isPrelude() || f.f == nil || f.f.isPrelude() || f.lenient() ||
		strings.HasPrefix(m.Name, "__") || !classTwins(m.Name) || m.Block != nil || m.hasKeywords() {
		return expr{}, false
	}
	prefix, own := "__"+overloadBase(m.Name)+"_", e
	if count != nil {
		if count.M.Name != prefix+strconv.Itoa(len(args)) {
			return expr{}, false
		}
		own = count
	}
	twins := f.sameResultTwins(rc, own, prefix, len(args))
	if len(twins) == 0 {
		return expr{}, false
	}
	vals := make([]expr, len(args))
	for i, a := range args {
		if isSplat(a) {
			return expr{}, false
		}
		f.probe(func() { vals[i] = f.genExpr(a, nil) })
		if vals[i].typ == nil || isNil(vals[i].typ) || i == 0 && (!isAny(vals[i].typ) || isUnknown(vals[i].typ) || isNilIdent(vals[i].x)) {
			return expr{}, false
		}
	}
	self := expr{x: goExpr(f.newTmp()), typ: recv.typ}
	f.define(self.x, f.materialize(recv))
	nodes := make([]parser.Node, len(args))
	for i, a := range args {
		v := f.genExpr(a, nil)
		t := expr{x: goExpr(f.newTmp()), typ: v.typ}
		f.define(t.x, f.materialize(v))
		nodes[i] = &exprNode{Node: a, e: t}
	}
	env := f.callEnv(n, own, recv)
	ret := subst(own.M.Ret, env)
	if m.Name == "[]=" { // the assignment's value is what was assigned, not the twin's answer
		ret = TAny{}
	}
	res, x := f.newTmp(), f.newTmp()
	f.varDecl(res, f.c.goType(ret), nil)
	f.openTypeSwitch(x, goCall("rbUnbox", "", xOf(nodes[0].(*exprNode).e))) //nolint:forcetypeassert // made above
	f.indent++
	arm := func(head ast.Expr, to *entry, first expr) {
		f.indent--
		f.caseClause(head)
		f.indent++
		as := append([]parser.Node{&exprNode{Node: args[0], e: first}}, nodes[1:]...)
		f.assignTo(goExpr(res), f.coerce(n, f.callEntry(n, to, self, as, nil), ret))
	}
	for _, tw := range twins {
		t := tw.M.Params[0].Type.(TClass) //nolint:forcetypeassert // sameResultTwins
		if t.C.RubyName == "Array" {
			t = subst(t, f.callEnv(n, tw, recv)).(TClass) //nolint:forcetypeassert // an Array's is one
			arm(goExpr("Array_Any"), tw, expr{x: rbAsCall(f.c.goType(t), goExpr(x), t.String()), typ: t})
			continue
		}
		if takesIndexRange(tw.M, t) {
			arm(goExpr("Range_Any"), tw, expr{x: goCall("rbIndexRange", "", goExpr(x)), typ: t})
			continue
		}
		arm(f.c.goTypeX(t), tw, expr{x: goExpr(x), typ: t})
	}
	first := subst(own.M.Params[0].Type, env)
	given := nodes[0].(*exprNode).e //nolint:forcetypeassert // made above
	if readsInt(own.M, own.M.Params[0].Type) {
		given = expr{x: readInt(first, given.x), typ: first} // an index: a Float is cut (decision 610)
	}
	arm(nil, own, expr{x: f.coerce(args[0], given, first), typ: first})
	f.indent--
	f.closeBlock()
	return expr{x: goExpr(res), typ: ret}, true
}

// indexAny is a program's `xs[i]`, `slice`, `slice!` or `values_at` on an Array with an index whose class only the run
// knows: a Range there answers an Array, as in Ruby. An element's type would be wrong for that, so `xs[i]` is this only
// where its value is untyped anyway: nothing reads it, an untyped slot takes it (`p xs[i]`), or the elements are
// untyped (decision 642).
func (f *fctx) indexAny(n parser.Node, m *Method, recv expr, args []parser.Node, block parser.Node) (expr, bool) {
	rc, ok := recv.typ.(TClass)
	if !ok || rc.C != f.c.classes["Array"] || block != nil || len(args) == 0 || f.f == nil || f.f.isPrelude() || f.lenient() && m.Name != "values_at" || m.File == nil || !m.File.isPrelude() {
		return expr{}, false
	}
	var to string
	switch m.Name {
	case "[]", "slice":
		to = "__index_any"
	case "slice!":
		to = "__slice_any!"
	case "values_at":
		if slices.ContainsFunc(args, f.maybeRange) {
			return f.callEntry(n, rc.C.lookup("__values_at_any"), recv, args, nil), true
		}
		return expr{}, false
	default:
		return expr{}, false
	}
	if len(args) != 1 || isSplat(args[0]) || n != f.anyValue && n != f.unreadCall && !isAny(rc.Args[0]) || !isAny(f.ownType(args[0])) || isNilLit(args[0]) {
		return expr{}, false
	}
	return f.callEntry(n, rc.C.lookup(to), recv, args, nil), true
}

// maybeRange reports an argument that is a Range, or may be one: an untyped value, or a splat of them.
func (f *fctx) maybeRange(a parser.Node) bool {
	s, splat := a.(*parser.SplatNode)
	if splat {
		a = s.Expression
	}
	t := f.ownType(a)
	if splat {
		t = stripOpt(t)
		if isClass(t, "Range") {
			return false // its elements
		}
		c, ok := t.(TClass)
		if !ok || len(c.Args) != 1 {
			return isAny(t)
		}
		t = c.Args[0]
	}
	if u, ok := stripOpt(t).(TUnion); ok {
		return slices.ContainsFunc(u.Members, func(m Type) bool { return isClass(m, "Range") })
	}
	return isAny(t) || isClass(stripOpt(t), "Range")
}

// sameResultTwins lists e's twins by the class of the first argument that take argc arguments and answer what e answers.
func (f *fctx) sameResultTwins(rc TClass, e *entry, prefix string, argc int) []*entry {
	if f.c.resolveMethod(e.M); len(e.M.Params) == 0 || e.M.Params[0].Rest || rc.C.lookup(prefix+"dyn") != nil {
		return nil
	}
	if _, ok := stripOpt(e.M.Params[0].Type).(TClass); !ok || isAny(e.M.Params[0].Type) {
		return nil
	}
	var out []*entry
	for _, x := range rc.C.methodSet() {
		tw := x.M
		if !strings.HasPrefix(tw.Name, prefix) || strings.HasPrefix(tw.Name, prefix+"q_") || strings.HasPrefix(tw.Name, prefix+"bang_") || tw.generic() || tw.Block != nil {
			continue
		}
		f.c.resolveMethod(tw)
		if argc < requiredArgs(tw) || argc > len(tw.Params) || tw.Params[0].Rest || !typeEq(tw.Ret, e.M.Ret) && e.M.Name != "[]=" {
			continue
		}
		t, ok := tw.Params[0].Type.(TClass)
		if !ok || typeEq(t, e.M.Params[0].Type) || len(t.Args) > 0 && t.C.RubyName != "Array" && !takesIndexRange(tw, t) || tw.Name != prefix+twinName(t.C) {
			continue
		}
		out = append(out, f.resolve(rc, tw.Name))
	}
	return out
}

// nilKeyLookup is a gem's `h[k]` or `h.key?(k)` with k a K? where the Hash's K holds no nil (kramdown's
// `HTML_MARKDOWN_ATTR_MAP[attrs.delete('markdown')]`): MRI's nil key is a miss, so nil answers nil (or false).
func (f *fctx) nilKeyLookup(n parser.Node, e *entry, recv expr, args []parser.Node, block parser.Node) (expr, bool) {
	name := e.M.Name
	miss := map[string]string{"[]": "nil", "key?": "false", "has_key?": "false", "include?": "false", "member?": "false"}[name]
	if !f.lenient() || block != nil || len(args) != 1 || miss == "" || !isClass(recv.typ, "Hash") {
		return expr{}, false
	}
	kt := recv.typ.(TClass).Args[0]
	var a expr
	f.probe(func() { a = f.genExpr(args[0], nil) })
	o, ok := a.typ.(TOpt)
	if !ok || isOpt(kt) || isAny(kt) || !typeEq(o.Elem, kt) {
		return expr{}, false
	}
	k := f.newTmp()
	f.define(goExpr(k), xOf(f.genExpr(args[0], nil)))
	hit := f.callEntry(n, e, recv, []parser.Node{&exprNode{Node: args[0], e: withDeref(goExpr(k), a.typ, expr{typ: kt})}}, nil)
	res := f.newTmp()
	if miss == "false" {
		f.define(goExpr(res), goCall("Boolean", "", leaf("false")))
		f.emitTree(ifThen(nil, optNotNil(goExpr(k), a.typ), &ast.AssignStmt{Lhs: []ast.Expr{goExpr(res)}, Tok: token.ASSIGN, Rhs: []ast.Expr{f.coerce(n, hit, f.cls("Boolean"))}}))
		return expr{x: goExpr(res), typ: f.cls("Boolean")}, true
	}
	t := optOf(hit.typ)
	f.varDecl(res, f.c.goType(t), nil)
	f.emitTree(ifThen(nil, optNotNil(goExpr(k), a.typ), &ast.AssignStmt{Lhs: []ast.Expr{goExpr(res)}, Tok: token.ASSIGN, Rhs: []ast.Expr{f.coerce(n, hit, t)}}))
	return expr{x: goExpr(res), typ: t}, true
}

// gemCallForm is a gem's call a typed call cannot make as written (decision 330): a nil key into a nil-free Hash, or an
// untyped first argument to a method with by-class twins (kramdown's `result.sub!(indent_re, ”)`, a Regexp or a
// String at run time), which the dispatcher picks.
func (f *fctx) gemCallForm(n parser.Node, e *entry, recv expr, args []parser.Node, block parser.Node) (expr, bool) {
	if r, ok := f.coreEachValue(n, e.M, recv, block); ok { // user code's, not a gem form: here for callMethod0's size
		return r, true
	}
	if r, ok := f.nilKeyLookup(n, e, recv, args, block); ok {
		return r, true
	}
	if f.untypedTwinArg(e, recv.typ, args, block) {
		out := f.genDynCall(n, withNode(f.coerce(n, recv, TAny{}), TAny{}), e.M.Name, args)
		if t := f.twinsAnswer(e, recv.typ); t != nil && isAny(out.typ) {
			return expr{x: f.coerce(n, out, t), typ: t}, true
		}
		return out, true
	}
	return expr{}, false
}

// twinsAnswer is the type a core method and every one of its twins answer, nil where they differ: `s[i]` is a String?
// whatever i is, so parser's `@source[start, length]` keeps its type where start is untyped.
func (f *fctx) twinsAnswer(e *entry, recvT Type) Type {
	rc, ok := recvT.(TClass)
	m := e.M
	if !ok || m.File == nil || !m.File.isPrelude() || m.generic() {
		return nil
	}
	if c, ok := stripOpt(m.Ret).(TClass); !ok || len(c.Args) > 0 || len(c.C.TypeParams) > 0 || c.C.IsModule || c.C.universal {
		return nil
	}
	prefix := "__" + overloadBase(m.Name) + "_"
	for _, x := range rc.C.methodSet() {
		name, ok := strings.CutPrefix(x.M.Name, prefix)
		if !ok || x.M.Block != nil {
			continue
		}
		f.c.resolveMethod(x.M)
		_, err := strconv.Atoi(name)
		if err != nil && (len(x.M.Params) == 0 || classOf(x.M.Params[0].Type) == nil || name != twinName(classOf(x.M.Params[0].Type))) {
			continue // `__idx_conv_message` is no form of `[]`
		}
		if !typeEq(x.M.Ret, m.Ret) {
			return nil
		}
	}
	return m.Ret
}

func isASCII(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return r >= utf8.RuneSelf })
}

// leafSelf is a generic body's Self value (self, a `self`-typed parameter) where leaf class cls's *C is wanted: one
// assertion, as Self is always *C there (decision 359).
func (f *fctx) leafSelf(e expr, cls *Class) expr {
	if !isSelfVar(e.typ) || cls == nil || !cls.leaf() || f.m == nil || f.c.plainSelf(f.m) {
		return e
	}
	e.x = &ast.TypeAssertExpr{X: goCall("any", "", xOf(e)), Type: &ast.StarExpr{X: goExpr(cls.Name)}}
	return e
}

// leafCall reports a receiver that is a leaf's object, typed so or self in its body: the method found is the one
// that runs, so the call is its free func, no forwarder (decision 359).
func (f *fctx) leafCall(recv expr) bool {
	return leafRecv(recv.typ) || isSelfVar(recv.typ) && f.owner != nil && f.owner.leaf()
}

// directCall is a call settled before the Go method or free func choice: a dispatcher, an operator body, a class constant's own method.
func (f *fctx) directCall(e *entry, selfRecv, recv expr, args []ast.Expr, env map[string]Type) (ast.Expr, bool) {
	if t := exactInstance(e, recv); t != nil {
		bound := &entry{M: e.M, Owner: e.Owner, Env: maps.Clone(e.Env), Entry: e.Entry}
		bound.Env[instanceTP] = t
		self := reparsed(selfRecv)
		if !recv.classObj { // a class object behind its interface: the constraint is asserted, as decision 234 does
			self = &ast.TypeAssertExpr{X: callOf(leaf("any"), self), Type: &ast.IndexExpr{X: goExpr(e.Owner.selfName()), Index: ast.NewIdent("any" + comma(strings.Join(f.c.moduleCallArgs(bound), ", ")))}}
		}
		return freeCall(freeFuncName(e.M), moduleSelfArgs(e.Owner, f.c.moduleCallArgs(bound)), self, args), true
	}
	listed := args
	if len(args) == 1 && noGo(args[0]) { // an empty argument list's text was no argument
		listed = nil
	}
	if code, ok := f.dispatchCall(e, selfRecv, listed); ok {
		return code, true
	}
	if x, ok := inlineOperator(e.M, recv, args); ok {
		return x, true
	}
	if exactMetaCall(recv, e.M) {
		return staticCall(e.M, f.typeArgs(e.M, recv.typ, env), nodeOf(selfRecv), args), true
	}
	return nil, false
}

// exactMetaCall: `Math.sqrt(x)` on the constant itself can only be Math's own singleton method, so its free func, which Go inlines, not a Math_MetaI call (decision 401).
func exactMetaCall(recv expr, m *Method) bool {
	c, ok := recv.typ.(TClass)
	return ok && recv.classObj && c.C.metaOf != nil && m.Owner == c.C && (m.Kind == kindDef || m.Kind == kindPrimitive) && !m.generic()
}

// goConstExpr reports Go code naming nothing but numbers and conversions, which Go evaluates as a constant.
func goConstExpr(code string) bool {
	var s scanner.Scanner
	fs := token.NewFileSet()
	s.Init(fs.AddFile("", -1, len(code)), []byte(code), nil, 0)
	for {
		_, tok, lit := s.Scan()
		switch {
		case tok == token.EOF:
			return true
		case tok == token.IDENT && lit != "Float" && lit != "Integer" && lit != "float64" && lit != "int64",
			tok != token.IDENT && !tok.IsLiteral() && !tok.IsOperator():
			return false
		}
	}
}

// goBareLit reports Go code that is one literal (`"I"`, `3`), an untyped constant until something types it.
// bareLitX is goBareLit(goRender(x)): only a literal or a text leaf renders as one token.
func bareLitX(x ast.Expr) bool {
	switch v := x.(type) {
	case *ast.BasicLit:
		return goBareLit(v.Value)
	case *ast.Ident:
		return !token.IsIdentifier(v.Name) && goBareLit(v.Name)
	}
	return false
}

func goBareLit(code string) bool {
	x, err := goparser.ParseExpr(code)
	_, ok := x.(*ast.BasicLit)
	return err == nil && ok
}

// goOperand parenthesizes code that is an operator expression.
func goOperand(code ast.Expr) ast.Expr {
	switch x := code.(type) {
	case *ast.BasicLit:
		if c := x.Value[0]; c != '-' && c != '+' { // a negative literal kept as one token parses as a unary minus
			return code
		}
	case *ast.Ident:
		if token.IsIdentifier(x.Name) {
			return code
		}
	}
	switch x, err := goparser.ParseExpr(goRender(code)); x.(type) {
	case *ast.Ident, *ast.BasicLit, *ast.CallExpr, *ast.SelectorExpr, *ast.ParenExpr, *ast.IndexExpr:
		if err == nil {
			return code
		}
	}
	return &ast.ParenExpr{X: code}
}

// leafRecv reports a receiver typed as a leaf class (decision 359).
func leafRecv(t Type) bool {
	c, ok := t.(TClass)
	return ok && c.C.leaf()
}

// leafRecvSelf is leafSelf for the receiver of m: only a plain func takes *C, a generic one takes Self as it is.
func (f *fctx) leafRecvSelf(recv expr, m *Method) expr {
	if !f.c.plainSelf(m) {
		return recv
	}
	return f.leafSelf(recv, m.Owner)
}

// flatCall is flatLeafOpt for a call of m: only when the code calls the generic func itself, since a forwarder method
// has opened its box already.
// valOptNils: `reduce(nil) { }` binds A to Integer? by the block, after its nil argument was coerced (decision 396).
func (f *fctx) valOptNils(m *Method, codes []ast.Expr, restIdx int, env map[string]Type) {
	for i, p := range m.Params {
		if i < len(codes) && (restIdx < 0 || i < restIdx) && isIdent(codes[i], "nil") && valOpt(subst(p.Type, env)) && !boxedValOpt(p.Type, env) {
			codes[i] = &ast.CompositeLit{Type: f.c.goTypeX(subst(p.Type, env)), Elts: []ast.Expr{}}
		}
	}
}

// genericOpt is flatOpt for code generic Go produced as *E: an Integer?/Float? is copied out to its rbOpt (decision 396).
func genericOpt(e expr) expr {
	if valOpt(e.typ) {
		e.x = goCall("rbOptFromPtr", "", xOf(e))
		return e
	}
	if o, ok := e.typ.(TOpt); ok {
		if nilObj(o.Elem) { // a leaf's C? is *C: Go's generic **C opened (decision 360; `a, b = tokens` of a Struct class, regexp_parser's Lexer)
			e.x = goCall("rbFlatNil", "", xOf(e))
			return e
		}
	}
	return flatOpt(e)
}

func flatCall(x ast.Expr, m *Method, env map[string]Type) ast.Expr {
	if m.Owner != nil {
		if id, ok := callee(x); !ok || id.Name != freeFuncName(m) && !strings.HasPrefix(id.Name, "rbSend_") {
			return x
		}
	}
	return flatLeafOpt(x, m.Ret, env)
}

// flatLeafOpt is a call's code with a generic V? result, V = *C a leaf's, opened from Go's **C to the *C its C? is
// (decision 360).
func flatLeafOpt(x ast.Expr, decl Type, env map[string]Type) ast.Expr {
	if boxedLeafOpt(decl, env) != nil {
		return goCall("rbFlatNil", "", x)
	}
	if boxedValOpt(decl, env) {
		if y, ok := renamed(x, "Array_Op_idx", "rbArrAt"); ok { // the hot read: built as an rbOpt, not a *E opened again
			return y
		}
		if y, ok := renamed(x, "Hash_Op_idx", "rbHashAt"); ok {
			return y
		}
		return goCall("rbOptFromPtr", "", x) // the copy: Array#[]'s pointer into its storage must not outlive a write (decision 396)
	}
	if t, ok := decl.(TClass); ok && t.C.RubyName == "Array" && len(t.Args) == 1 { // values_at's Array[E?]
		if c := boxedLeafOpt(t.Args[0], env); c != nil {
			return goCall("rbFlatArray", "", x)
		}
		if boxedValOpt(t.Args[0], env) {
			return goCall("rbOptArrayFrom", "", x)
		}
	}
	if t, ok := decl.(TClass); ok && len(t.Args) == 1 && (t.C.RubyName == "Array" || t.C.RubyName == "Enumerator") { // zip's [E, U?] pairs
		if p, ok := t.Args[0].(TTuple); ok && len(p.Elems) == 2 && !isOpt(p.Elems[0]) && boxedValOpt(p.Elems[1], env) {
			if y, ok := renamed(x, "Array___ZipViewEnum", "rbZipViewEnumVal"); ok { // its pairs built as rbOpt, no per-pair adapter
				return y
			}
			return goCall("rbZipVal"+t.C.RubyName, "", x) // ponytail: Lazy[[E, U?]] keeps the *U box
		}
		if p, ok := t.Args[0].(TTuple); ok && t.C.RubyName == "Array" {
			return openZip(x, p, env)
		}
	}
	if t, ok := decl.(TTuple); ok && len(t.Elems) == 2 { // minmax's [E?, E?] ponytail: other tuple and container shapes keep the boxes
		a, b := boxedLeafOpt(t.Elems[0], env), boxedLeafOpt(t.Elems[1], env)
		if a != nil && b != nil {
			return callOf(&ast.IndexListExpr{X: id("rbFlatPair"), Indices: []ast.Expr{a, b}}, x)
		}
		if boxedValOpt(t.Elems[0], env) && boxedValOpt(t.Elems[1], env) {
			return goCall("rbOptPairFrom", "", x)
		}
	}
	return x
}

// openZip is zip's Array of [E, U?] or [E, U?, V?] with each U? and V? opened to what it is once U and V are known.
func openZip(x ast.Expr, p TTuple, env map[string]Type) ast.Expr {
	switch len(p.Elems) {
	case 2:
		if zipOpener(p.Elems[1], env) == "rbFlatNil" {
			return callOf(id("rbZipAs"), x, id("rbFlatNil"))
		}
	case 3:
		switch u, v := zipOpener(p.Elems[1], env), zipOpener(p.Elems[2], env); {
		case u == "rbOptFromPtr" && v == u:
			return goCall("rbZip2ValArray", "", x)
		case u != "rbSame" || v != "rbSame":
			return callOf(id("rbZip2As"), x, id(u), id(v))
		}
	}
	return x
}

// zipOpener is the helper that turns a generic V? (Go's *V) into what V? is once V is known.
func zipOpener(decl Type, env map[string]Type) string {
	switch {
	case boxedValOpt(decl, env):
		return "rbOptFromPtr"
	case boxedLeafOpt(decl, env) != nil:
		return "rbFlatNil"
	}
	return "rbSame"
}

// firstStringArg is the value of a call's first argument when it is a String literal.
func firstStringArg(args []parser.Node) (string, bool) {
	if len(args) == 0 {
		return "", false
	}
	s, ok := args[0].(*parser.StringNode)
	if !ok {
		return "", false
	}
	return s.Unescaped.Value, true
}

// newByAssert is whether `new` on a class object of unknown exact class asserts for it: not a generic `new` (a free
// func only, no Go method) on a class with no subclasses, which is that class's own (#199).
func newByAssert(m *Method, recv expr) bool {
	if m.Owner.metaOf == nil || m.Name != "new" || recv.classObj {
		return false
	}
	return !m.generic() || len(m.Owner.metaOf.Subclasses) > 0
}
