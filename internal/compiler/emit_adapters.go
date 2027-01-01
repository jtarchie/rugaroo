package compiler

import (
	"fmt"
	"go/ast"
	"go/token"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// forwarderEnv is the signature environment for a forwarder of cls.
func (c *Compiler) forwarderEnv(cls *Class, e entry) map[string]Type {
	env := composeEnv(e.Env, nil)
	env["Self"] = c.selfTypeFor(e, cls)
	cls.containerEnv(env)
	return env
}

// needsForwarder reports an entry of cls that its Go method set must answer with a forwarder: not its own direct
// method, nor promoted from an embedded Hash, nor an attr (promoted through embedding), and one wantsForwarder keeps.
func (c *Compiler) needsForwarder(cls *Class, e entry) bool {
	switch {
	case e.Owner == cls && c.isDirectMethod(e.M):
		return false
	case e.Owner != cls && cls.containerOwned(e.Owner):
		return false // a typed call is intercepted in callCode
	case e.M.Kind == kindAttrReader || e.M.Kind == kindAttrWriter:
		return false // never touches virtual self
	}
	return c.wantsForwarder(cls, e)
}

// emitContainerRec has a container that holds an object of cls, a container's subclass with its own inspect or ==, ask
// that: `[params].inspect` reaches the elements through _InspectRec and _EqRec, which the embedded container answers
// (decision 614).
func (c *Compiler) emitContainerRec(cls *Class, recv string) {
	c.emitOwnEach(cls, recv)
	if !cls.copiesContainer() || cls.File == nil || cls.File.isPrelude() {
		return
	}
	for _, r := range []struct{ name, rec, params, arg, want string }{
		{"inspect", "_InspectRec", "_ any", "", "() String"},
		{"==", "_EqRec", "other any, _ any", "other", "(other any) Boolean"},
	} {
		e := cls.lookup(r.name)
		if e == nil || e.M.File == nil || e.M.File.isPrelude() || e.M.Private {
			continue
		}
		ps, ret := c.sig(e.M, c.forwarderEnv(cls, *e))
		if strings.Contains(ps, ",") || !strings.HasSuffix(r.want, " "+ret) || r.arg != "" && !strings.HasSuffix(ps, " any") {
			continue
		}
		c.decl(c.funcOf("(self "+recv+")", r.rec, "", r.params, ret, retX(argsCall(methodCall(id("self"), e.M.GoName), r.arg))), true, "")
	}
}

// emitStructRec has a Struct or Data class whose members may lead back to it pass on, in a container's inspect, what is
// being inspected (`s.a = [s]`): its generated inspect with the set, or the program's own inspect without (decision 638).
func (c *Compiler) emitStructRec(cls *Class, recv string) {
	rec, e := cls.lookup("__inspect_rec"), cls.lookup("inspect")
	if rec == nil || e == nil || rec.Owner.value == nil || e.M.Private {
		return
	}
	body := ast.Expr(goCall(freeFuncName(rec.M), c.forwardTypeArgs(*rec, cls), id("self"), id("seen")))
	made := false
	if e.Owner == rec.Owner && e.M.Node != nil {
		call, ok := soleStmt(e.M.Node.Body).(*parser.CallNode)
		made = ok && call.Name == "__inspect"
	}
	if !made {
		if ps, ret := c.sig(e.M, c.forwarderEnv(cls, *e)); ps != "" || ret != "String" {
			return
		}
		body = methodCall(id("self"), e.M.GoName)
	}
	c.decl(c.funcOf("(self "+recv+")", "_InspectRec", "", "seen any", "String", retX(body)), true, "")
}

// emitForwarders emits, for a concrete class, a Go method per inherited or
// included public non-generic method so the class satisfies its interface.
func (c *Compiler) emitForwarders(cls *Class) {
	if cls.IsModule || cls.universal {
		return
	}
	recv := c.recvType(cls)
	for _, e := range c.publicEntries(cls) {
		m := e.M
		if !c.needsForwarder(cls, e) {
			continue
		}
		env := c.forwarderEnv(cls, e)
		ps, ret := c.sig(m, env)
		targs := c.forwardTypeArgs(e, cls)
		body := flatLeafOpt(argsCall(goCall(freeFuncName(m), targs, id("self")), c.argNames(m)), m.Ret, env)
		st := ast.Stmt(retX(body))
		if ret == "" {
			st = exprS(body)
		}
		c.declTight(c.funcOf("(self "+recv+")", m.GoName, "", ps, ret, st), true)
	}
	c.emitContainerRec(cls, recv)
	c.emitStructRec(cls, recv)
	c.emitBridges(cls, recv)
	for _, e := range c.publicEntries(cls) {
		if c.emitProtoOpt(cls, e, recv) {
			continue
		}
		c.emitLooseShown(e, recv)
		if e.M.seqRest {
			env := c.forwarderEnv(cls, e)
			name, ps, ret := c.seqAdapterSig(e.M, env)
			args, spread := c.seqArgs(e.M)
			c.declTight(c.funcOf("(self "+recv+")", name, "", ps, ret, retX(callSpread(selX(id("self"), e.M.GoName), args, spread))), true)
			continue
		}
		if !e.M.seqAdapter {
			continue
		}
		env := c.forwarderEnv(cls, e)
		name, ps, ret := c.seqAdapterSig(e.M, env)
		if c.slotSeqAdapter(cls, e, env, recv) {
			continue
		}
		seq := "rbSeq"
		if len(e.M.Block.Params) == 2 {
			seq = "rbSeq2"
		}
		if !isVoid(e.M.Block.Ret) && len(e.M.Block.Params) == 1 { // `each { |x| ... }` whose block value is ignored: drop it
			elem := c.goType(subst(e.M.Block.Params[0], env))
			args, spread := c.seqArgs(e.M)
			wrapped := c.ignoredBlockValue(e.M, elem, env)
			if i := slices.IndexFunc(args, func(a ast.Expr) bool { x, ok := a.(*ast.Ident); return ok && x.Name == "blk" }); i >= 0 {
				args[i] = wrapped
			} else if !strings.Contains(c.argNames(e.M), "blk") {
				args = append(nonNil(args), wrapped)
			}
			c.declTight(c.funcOf("(self "+recv+")", name, "", ps, ret, retX(goCall(seq, "", seqLit("(blk func("+elem+"))", c.blkCall(cls, e, args, spread))))), false)
			continue
		}
		args, spread := c.seqArgs(e.M)
		c.declTight(c.funcOf("(self "+recv+")", name, "", ps, ret, retX(goCall(seq, "", seqLit("(blk "+c.blockGoType(e.M.Block, env)+")", c.blkCall(cls, e, args, spread))))), false)
	}
	for _, e := range c.publicEntries(cls) {
		for _, s := range shadowedIn(cls, e.M) {
			ps, ret := c.sig(s.e.M, c.slotEnv(s))
			c.funcTight(c.funcHead("(self "+recv+")", s.e.M.GoName, "", ps, ret), c.adapterBody(cls, e, s))
		}
	}
	if c.includerCalls(cls, "class") {
		// a module's `self.class`; a class object's class is Class (a module's, Module)
		k := cls
		switch {
		case cls.metaOf != nil && cls.metaOf.IsModule:
			k = c.classes["Module"]
		case cls.metaOf != nil:
			k = c.classes["Class"]
		}
		c.declTight(c.funcOf("(self "+recv+")", "_ClassObj", "", "", c.goType(TClass{C: c.classes["Class"]}), retX(goExpr(classVar(k)))), true)
	}
	c.out.WriteString("\n")
	c.emitEqAdapter(cls, recv)
	c.emitCmpAdapter(cls, recv)
	c.emitCmpAny(cls, recv)
}

// shadowedIn is the slots m answers in cls, one per Go name. A module's method collects those of every class that
// includes it (tzinfo's WithOffset#strftime over Time's and over Timestamp's), so where two share a name, cls's own
// ancestor's is kept.
func shadowedIn(cls *Class, m *Method) []slot {
	if len(m.shadowed) < 2 {
		return m.shadowed
	}
	at := map[string]int{}
	var out []slot
	anc := cls.ancestors()
	for _, s := range m.shadowed {
		i, seen := at[s.e.M.GoName]
		switch {
		case !seen:
			at[s.e.M.GoName] = len(out)
			out = append(out, s)
		case slices.Contains(anc, s.e.Owner) && !slices.Contains(anc, out[i].e.Owner):
			out[i] = s
		}
	}
	return out
}

// emitProtoOpt is `ToS() String` (or Inspect) for the runtime over a to_s whose parameters are all optional: the
// method with every default left to it (decision 444).
func (c *Compiler) emitProtoOpt(cls *Class, e entry, recv string) bool {
	if !e.M.protoOpt {
		return false
	}
	name := strings.TrimSuffix(e.M.GoName, "_opt")
	if slices.ContainsFunc(shadowedIn(cls, e.M), func(s slot) bool { return s.e.M.GoName == name }) {
		return true // the adapter of the slot it overrides (a Set subclass's `inspect(*args)`) is that method
	}
	if slices.ContainsFunc(e.M.Params, func(p Param) bool { return p.Rest || p.Keyword || p.KwRest }) { // slop's `to_s(**opts)`: as an untyped call with no arguments
		lit := funcLit("() any")
		lit.Body = &ast.BlockStmt{List: textStmts("\tvar args []any\n" + c.dynWrapperBody(cls, &e))}
		run := callOf(lit)
		c.declTight(c.funcOf("(self "+recv+")", name, "", "", "String", retX(goCall("rbAs", "[String]", run, strLit("String")))), true)
		return true
	}
	env := c.forwarderEnv(cls, e)
	args := make([]ast.Expr, 0, 2+len(e.M.Params))
	args = append(args, id("self"), intLit("0"))
	for _, p := range e.M.Params {
		args = append(args, goZero(c.goType(subst(p.Type, env))))
	}
	call := ast.Expr(callOf(ast.NewIdent(freeFuncName(e.M)+c.forwardTypeArgs(e, cls)), args...))
	c.declTight(c.funcOf("(self "+recv+")", name, "", "", "String", retX(goCall("rbAs", "[String]", goCall("any", "", call), strLit("String")))), true)
	return true
}

// emitCmpAdapter: Comparable_Self and rbCmp need Op_cmp(T) Integer, so a nil <=> (Float's NaN) raises there, as MRI's rb_cmpint.
func (c *Compiler) emitCmpAdapter(cls *Class, recv string) {
	e := cls.lookup("<=>")
	if e == nil || e.M.GoName != "cmpNil" || len(e.M.Params) != 1 || !c.wantsForwarder(cls, *e) || cls.containerOwned(e.Owner) {
		return
	}
	arg := c.argNames(e.M)
	// Comparable's slot is `Op_cmp(Self)`; a wider parameter (Sorbet's `other: BasicObject`) still takes a Self
	call := ast.Expr(callOf(selX(ast.NewIdent("self"), "cmpNil"), goExpr(arg)))
	if strings.Contains(recv, "[") {
		// a generic type's cmpNil forwarder is pruned unless an interface declares the name (isGenericForwarder), and none does: call the free func
		call = callOf(ast.NewIdent(freeFuncName(e.M)+c.forwardTypeArgs(*e, cls)), ast.NewIdent("self"), goExpr(arg))
	}
	r := id("r")
	c.decl(c.funcOf("(self "+recv+")", "Op_cmp", "", arg+" "+c.goType(c.cmpIncluder(cls)), "Integer",
		ifThen(define(xs(r), call), selX(r, "ok"), retX(selX(r, "v"))),
		panicX(goCall("rbCmpErr", "", id("self"), id(arg)))), false, "")
}

// emitCmpAny gives Comparable#== the class's own `<=>` for an object of another class, which MRI calls too: the call,
// where its parameter takes the object, else the NoMethodError of a body that starts by asking the other for a method it
// does not have (`n <=> other.n`). A body that looks at the other first (`return unless other.is_a?(Card)`) gets
// neither: such a `<=>` answers nil, so the two are not equal (decision 501).
func (c *Compiler) emitCmpAny(cls *Class, recv string) {
	eq, e := cls.lookup("=="), cls.lookup("<=>")
	if !cls.isStruct() || cls.metaOf != nil || eq == nil || eq.M.Owner != c.classes["Comparable"] || e == nil || e.M.File == nil || e.M.File.isPrelude() ||
		e.M.Node == nil || e.M.Private || e.M.generic() || len(e.M.Params) != 1 || e.M.Ret == nil {
		return
	}
	o := id("o")
	var body []ast.Stmt
	r := ast.Expr(methodCall(id("self"), e.M.GoName, o))
	switch {
	case isAny(e.M.Params[0].Type) && isClass(e.M.Ret, "Integer"):
		body = []ast.Stmt{retX(binX(r, token.EQL, intLit("0")))}
	case isAny(e.M.Params[0].Type) && isOpt(e.M.Ret) && isClass(stripOpt(e.M.Ret), "Integer"):
		body = []ast.Stmt{define(xs(id("r")), r), retX(goCall("Boolean", "", binX(selX(id("r"), "ok"), token.LAND, binX(selX(id("r"), "v"), token.EQL, intLit("0")))))}
	case isAny(e.M.Params[0].Type) && isAny(e.M.Ret):
		body = []ast.Stmt{retX(goCall("rbEq", "[any]", r, goCall("Integer", "", intLit("0"))))}
	default:
		name := c.firstAsked(e.M)
		if name == "" {
			return
		}
		var answer []ast.Expr // the other classes with that method, or a method_missing: not equal, as with no _CmpAny (decision 664)
		for _, k := range c.classList {
			mm := k.lookup("method_missing")
			if !k.IsModule && !k.universal && !slices.Contains(k.ancestors(), cls) && !slices.Contains(cls.ancestors(), k) &&
				(k.lookup(name) != nil || k.File != nil && !k.File.isPrelude() && mm != nil && !mm.Owner.universal) {
				answer = append(answer, intLit(strconv.Itoa(c.classID(k))))
			}
		}
		if len(answer) > 0 {
			body = append(body, &ast.SwitchStmt{Tag: goCall("rbClassID", "", o), Body: &ast.BlockStmt{List: []ast.Stmt{caseOf(answer, retX(id("false"))), caseOf(nil)}}})
		}
		body = append(body, panicX(goCall("rbNoMethod", "", strLit(name), o, id("false"))))
	}
	c.decl(c.funcOf("(self "+recv+")", "_CmpAny", "", "o any", "Boolean", body...), false, "")
}

// firstAsked is the method m's body calls on its parameter before it can do anything else with it, "" when it may.
func (c *Compiler) firstAsked(m *Method) string {
	param := m.Params[0].Name
	name, stop := "", false
	var walk func(n parser.Node)
	walk = func(n parser.Node) {
		if n == nil || name != "" || stop {
			return
		}
		switch x := n.(type) {
		case *parser.StatementsNode, *parser.ParenthesesNode, *parser.ArrayNode, *parser.ReturnNode, *parser.ArgumentsNode, *parser.LocalVariableWriteNode,
			*parser.SelfNode, *parser.InstanceVariableReadNode, *parser.ConstantReadNode, *parser.IntegerNode, *parser.StringNode, *parser.SymbolNode, *parser.NilNode:
			for _, ch := range n.CompactChildNodes() {
				walk(ch)
			}
		case *parser.CallNode:
			if r, ok := x.Receiver.(*parser.LocalVariableReadNode); ok && r.Name == param {
				if !x.IsSAFE_NAVIGATION() && !c.universalHas(x.Name) {
					name = x.Name
				}
				stop = true
				return
			}
			if x.Receiver != nil {
				walk(x.Receiver)
			}
			if x.IsSAFE_NAVIGATION() || x.Block != nil {
				stop = true
			}
			if x.Arguments != nil {
				walk(x.Arguments)
			}
		default: // the parameter itself, or a branch
			stop = true
		}
	}
	walk(m.Node.Body)
	return name
}

// cmpIncluder is the type the Op_cmp adapter takes for cls: the topmost superclass that has Comparable (whose Self
// binds there) or the adapter itself, so each subclass answers the one Op_cmp slot.
func (c *Compiler) cmpIncluder(cls *Class) Type {
	cmp := c.classes["Comparable"]
	k := cls
	for sup := k.Super; sup != nil && !sup.universal; sup = k.Super {
		if e := sup.lookup("<=>"); !slices.Contains(sup.ancestors(), cmp) && (e == nil || e.M.GoName != "cmpNil") {
			break
		}
		k = sup
	}
	if k.metaOf != nil || !k.isStruct() {
		return c.selfTypeFor(entry{Owner: k, Entry: k}, k)
	}
	return TClass{C: k}
}

// emitEqAdapter lets rbEq (include?, Array#==, == on untyped or T?) reach
// a == typed on its argument, Op_eq(VecI), which Go cannot also declare as
// Op_eq(any): _EqAny asserts the class and answers false for anything else.
func (c *Compiler) emitEqAdapter(cls *Class, recv string) {
	e := cls.lookup("==")
	if !cls.isStruct() || e == nil || e.M.Private || e.M.generic() || len(e.M.Params) != 1 || cls.containerOwned(e.Owner) {
		return
	}
	env := composeEnv(e.Env, nil)
	env["Self"] = c.selfTypeFor(*e, cls)
	t, ok := subst(e.M.Params[0].Type, env).(TClass)
	r, isCls := subst(e.M.Ret, env).(TClass)
	if !ok || !isCls || r.C != c.classes["Boolean"] || c.goType(t) == "any" {
		return // ponytail: T? or union params keep identity; assert via rbOptArg to widen
	}
	o, okv := id("o"), id("ok")
	c.decl(c.funcOf("(self "+recv+")", "_EqAny", "", "o any", "Boolean",
		ifThen(define(xs(o, okv), &ast.TypeAssertExpr{X: o, Type: typeX(c.goType(t))}), okv, retX(methodCall(id("self"), e.M.GoName, o))),
		retX(id("false"))), false, "")
}

// slotEnv binds the type variables of slot s's signature, Self included.
func (c *Compiler) slotEnv(s slot) map[string]Type {
	env := composeEnv(s.e.Env, nil)
	env["Self"] = c.selfTypeFor(s.e, s.in)
	s.in.containerEnv(env) // a Set subclass's slot of Set's own: E is untyped
	return env
}

// slotKey is slot s's Go signature without parameter names.
func (c *Compiler) slotKey(s slot) string {
	m := *s.e.M
	m.Params = make([]Param, len(s.e.M.Params))
	for i, p := range s.e.M.Params {
		m.Params[i] = Param{Name: "_", Type: p.Type, Rest: p.Rest}
	}
	ps, ret := c.sig(&m, c.slotEnv(s))
	return "(" + ps + ") " + ret
}

// sigText renders slot s's signature, block aside, in RBS for messages.
func (c *Compiler) sigText(s slot) string {
	env := c.slotEnv(s)
	ps := make([]string, len(s.e.M.Params))
	for i, p := range s.e.M.Params {
		ps[i] = subst(p.Type, env).String()
		if p.Rest {
			ps[i] = "*" + ps[i]
		}
	}
	ret := "untyped" // a return inferred later (decision 36)
	if s.e.M.Ret != nil {
		ret = subst(s.e.M.Ret, env).String()
	}
	return "(" + strings.Join(ps, ", ") + ") -> " + ret
}

// arity is the argument count range m takes; max is -1 with a rest param.
func arity(m *Method) (req, maxArgs int) {
	for _, p := range m.Params {
		switch {
		case p.Rest:
			return req, -1
		case p.Default == nil:
			req++
		}
		maxArgs++
	}
	return req, maxArgs
}

// paramAt is the parameter taking positional argument i.
func paramAt(m *Method, i int) Param {
	for j, p := range m.Params {
		if p.Rest || j == i {
			return p
		}
	}
	panic("paramAt: out of range")
}

// adapts reports whether an adapter can hand a from where a to is expected:
// the same Go type, through untyped, or up a struct hierarchy (down, with a
// type assertion, for arguments).
func (c *Compiler) adapts(from, to Type, arg bool) bool {
	switch {
	case isVoid(to) && !arg:
		return true
	case isNil(from) && holdsNil(to) && !arg: // `-> nil` over a nilable result
		return true
	case !arg && isOpt(to) && !isOpt(from) && c.adapts(from, to.(TOpt).Elem, false): // `-> T` over `-> T?`
		return true
	case !arg && isOpt(to) && isOpt(from) && c.adapts(from.(TOpt).Elem, to.(TOpt).Elem, false): // `-> Sub?` over `-> Parent?` (decision 404)
		return true
	case !arg && widerResult(from, to): // `-> Array[Sub]` over `-> Array[Parent]`: the adapter returns a converted copy (decision 404)
		return true
	case !arg && keepsSubclass(from, to): // a Hash subclass over a Hash: the adapter answers the Hash it embeds (decision 606)
		return true
	case isVoid(from):
		return false
	case c.goType(from) == c.goType(to) || isAny(to) || c.goType(to) == "any": // a union is Go any: any value boxes into it
		return true
	case isAny(from):
		_, ok := to.(TClass)
		_, opt := to.(TOpt)
		return ok || opt
	}
	fc, ok1 := from.(TClass)
	tc, ok2 := to.(TClass)
	if !ok1 || !ok2 || !fc.C.isStruct() || !tc.C.isStruct() {
		return false
	}
	return fc.C.isSubclassOf(tc.C) || arg && tc.C.isSubclassOf(fc.C)
}

// widerResult reports a converting result (Array, Hash) of a narrower instantiation than to's, as coerce converts it.
func widerResult(from, to Type) bool {
	tc, ok := to.(TClass)
	return ok && converts(tc) && widerInstance(from, tc)
}

// keptCopy is a Hash subclass's `def merge(o, &blk) = super`, which answers the subclass: nothing calls it through the
// container, whose methods are plain funcs, so its block needs no adapter.
func (c *Compiler) keptCopy(own, s slot) bool {
	cls, m := own.in, own.e.M
	return cls != nil && !cls.family && mergesHeld(cls, &s.e) && m.Block != nil && m.Ret != nil &&
		keepsSubclass(subst(m.Ret, c.slotEnv(own)), subst(s.e.M.Ret, c.slotEnv(s)))
}

// checkAdaptable rejects an override whose class cannot answer slot s of an
// ancestor's interface through an adapter.
func (c *Compiler) checkAdaptable(own, s slot) {
	m, sm := own.e.M, s.e.M
	if c.kernelFnShadow(m, sm) {
		return
	}
	fail := func(why string) {
		c.errorAt(m.srcPos, "%s: %s overrides %s: %s, but %s; give it the parent's signature or another name",
			m, c.sigText(own), sm, c.sigText(s), why)
	}
	if c.keptCopy(own, s) {
		return
	}
	if (m.Block != nil || sm.Block != nil) && !c.sameIterator(own, s) && !ignoresSlotBlock(m, sm) {
		fail("a block-taking override must keep the signature")
	}
	if restSlot(own.e.M, sm) { // Object#to_json(*args) answered by `to_json(options = nil)`: by argument count
		elem := subst(sm.Params[0].Type, c.slotEnv(s))
		for _, p := range m.Params {
			if to := subst(p.Type, c.slotEnv(own)); !c.adapts(elem, to, true) {
				fail(fmt.Sprintf("its rest elements cannot pass a %s as a %s", elem, to))
			}
		}
		from, to := subst(m.Ret, c.slotEnv(own)), subst(sm.Ret, c.slotEnv(s))
		if from == nil {
			from = TAny{} // the override's return is not inferred yet
		}
		if !c.adapts(from, to, false) {
			fail(fmt.Sprintf("its %s result cannot stand in for %s", from, to))
		}
		return
	}
	for _, p := range sm.Params {
		if p.Rest && !sameRest(m, sm) {
			fail("an override of a rest-parameter method must keep the signature")
		}
	}
	if kwSlot(m, sm) {
		c.checkKwAdaptable(own, s, fail)
		return
	}
	req, maxArgs := arity(m)
	if n := len(sm.Params); n < req || maxArgs >= 0 && n > maxArgs {
		return // the adapter raises ArgumentError, as MRI would (or checks the count passed, when the slot counts it: fewerParams)
	}
	env, oenv := c.slotEnv(s), c.slotEnv(own)
	// a gem's Hash[String, untyped] over Hash[String, String]: the adapter converts a copy (rbAs, decision 172)
	gemConv := func(from, to Type) bool {
		tc, ok := to.(TClass)
		return c.gemFile(m.File) && ok && converts(tc) && sameButUntyped(from, to)
	}
	for i, p := range sm.Params {
		from, to := subst(p.Type, env), subst(paramAt(m, i).Type, oenv)
		if !c.adapts(from, to, true) && !gemConv(from, to) {
			fail(fmt.Sprintf("argument %d cannot pass a %s as a %s", i+1, from, to))
		}
	}
	from, to := subst(m.Ret, oenv), subst(sm.Ret, env)
	if from == nil && m.shownAny { // a to_s's own type, not inferred yet; emitLooseShown's adapter answers a String (decision 619)
		from = TAny{}
	}
	if !c.adapts(from, to, false) && !gemConv(from, to) {
		fail(fmt.Sprintf("its %s result cannot stand in for %s", from, to))
	}
}

// kwSlot reports an override and a slot that both take keywords: the adapter passes them by name (decision 241).
func kwSlot(m, sm *Method) bool {
	kw := func(p Param) bool { return p.Keyword || p.KwRest }
	return slices.ContainsFunc(m.Params, kw) && slices.ContainsFunc(sm.Params, kw) && m.Block == nil && sm.Block == nil
}

// ignoresSlotBlock reports an override without a block over a slot whose block is optional: as MRI's, a block passed to
// a method that never yields is ignored (BlockNode#lambda? over Node's matcher).
func ignoresSlotBlock(m, sm *Method) bool {
	return m.Block == nil && sm.Block != nil && sm.Block.Optional && !sm.Iterator && !m.Iterator
}

// fewerParams reports an override taking fewer positional parameters than a slot that counts what a call passed
// (rbArgc, decision 8): the adapter checks that count and passes the leading ones; the slot's keywords are not passed
// on. ponytail: keywords a call did pass should raise ArgumentError, as MRI's; they are dropped.
func fewerParams(m, sm *Method) bool {
	if !sm.calleeDefaults || m.Block != nil || slices.ContainsFunc(m.Params, func(p Param) bool { return p.Rest || p.Keyword || p.KwRest || p.Post }) {
		return false
	}
	_, maxArgs := arity(m)
	return maxArgs >= 0 && len(sm.Params) > maxArgs
}

// positionals is m's leading positional parameters (no rest, keywords or post).
func positionals(m *Method) []Param {
	var out []Param
	for _, p := range m.Params {
		if p.Rest || p.Keyword || p.KwRest || p.Post {
			break
		}
		out = append(out, p)
	}
	return out
}

// checkKwAdaptable checks a keyword slot: the positionals pair up by place, the slot's keywords the override takes by
// name; one the override lacks goes to its **rest, or the slot cannot be answered; an override keyword the slot lacks
// comes from the slot's **rest, or is defaulted (decision 241).
func (c *Compiler) checkKwAdaptable(own, s slot, fail func(string)) {
	m, sm := own.e.M, s.e.M
	env, oenv := c.slotEnv(s), c.slotEnv(own)
	pos, spos := positionals(m), positionals(sm)
	if len(spos) > len(pos) || slices.ContainsFunc(m.Params, func(p Param) bool { return p.Rest || p.Post }) {
		fail("its positional parameters do not line up")
	}
	for i, p := range spos {
		if from, to := subst(p.Type, env), subst(pos[i].Type, oenv); !c.adapts(from, to, true) {
			fail(fmt.Sprintf("argument %d cannot pass a %s as a %s", i+1, from, to))
		}
	}
	for i := len(spos); i < len(pos); i++ {
		if pos[i].Default == nil {
			fail(fmt.Sprintf("its argument %d is required", i+1))
		}
	}
	ownRest := slices.ContainsFunc(m.Params, func(p Param) bool { return p.KwRest })
	for _, p := range sm.Params {
		if !p.Keyword || p.KwRest {
			continue
		}
		i := slices.IndexFunc(m.Params, func(q Param) bool { return q.Keyword && !q.KwRest && q.Name == p.Name })
		switch {
		case i >= 0:
			if from, to := subst(p.Type, env), subst(m.Params[i].Type, oenv); !c.adapts(from, to, true) && !c.gemFile(m.File) {
				fail(fmt.Sprintf("keyword %s cannot pass a %s as a %s", p.Name, from, to))
			}
		case !ownRest:
			fail("it takes no keyword " + p.Name)
		}
	}
	from, to := subst(m.Ret, oenv), subst(sm.Ret, env)
	if !c.adapts(from, to, false) && !c.gemFile(m.File) {
		fail(fmt.Sprintf("its %s result cannot stand in for %s", from, to))
	}
}

// kwAdapterArgs is a keyword slot's call of the override: the slot's positionals, its keywords by name, and its
// **rest splatted, from which the override's own keywords are taken (decision 241).
func kwAdapterArgs(sm *Method, env map[string]Type) []parser.Node {
	var args []parser.Node
	kh := &parser.KeywordHashNode{}
	for i, p := range sm.Params {
		a := &exprNode{e: expr{x: goExpr(goParamName(sm.Params, i)), typ: subst(p.Type, env)}}
		switch {
		case p.KwRest:
			kh.Elements = append(kh.Elements, &parser.AssocSplatNode{Value: a})
		case p.Keyword:
			kh.Elements = append(kh.Elements, &parser.AssocNode{Key: &parser.SymbolNode{Unescaped: parser.RubyString{Value: p.Name}}, Value: a})
		default:
			args = append(args, a)
		}
	}
	if len(kh.Elements) > 0 {
		args = append(args, kh)
	}
	return args
}

// seqDropped counts the trailing nil-defaulted params an `each` seq adapter leaves out, so it answers Enumerable's
// `each()` slot (concurrent-ruby's `each(head = nil)`); it passes nil for them. When the callee runs its own defaults
// (rbArgc), every trailing optional param is left out and runs its default (prime's `each(ubound = nil, generator =
// EratosthenesGenerator.new)`, decision 410).
func seqDropped(m *Method) int {
	if m.Name != "each" {
		return 0
	}
	k := 0
	for i := len(m.Params) - 1; i >= 0; i-- {
		p := m.Params[i]
		if p.Rest && i == len(m.Params)-1 && (m.seqAdapter || m.seqRest) { // `each(*args, &block)` forwarding to a container (regexp_parser's Subexpression): the slot passes none
			k++
			continue
		}
		if p.Keyword || p.Rest || p.Default == nil {
			break
		}
		if _, isNil := p.Default.(*parser.NilNode); !isNil && !m.calleeDefaults {
			if _, ok := goLiteralDefault(p.Default); !ok && !emptyContainerDefault(p.Default) { // `each(which = :all)` (matrix's): a literal is passed as written; `each(opts = {})` (regexp_parser's MatchLength) a fresh container
				break
			}
		}
		k++
	}
	return k
}

// seqArgs is argNames(m) with the params seqDropped leaves out passed as nil: a value-optional's zero (`ubound = nil`
// that a call typed Integer is an rbOpt[Integer], prime's each, decision 410), else Go's nil.
func (c *Compiler) seqArgs(m *Method) ([]ast.Expr, bool) {
	as := strings.Split(c.argNames(m), ", ")
	set := map[int]ast.Expr{}
	dropped := seqDropped(m)
	for _, p := range m.Params[len(m.Params)-dropped:] {
		if p.Rest { // a dropped rest: the Go variadic gets no arguments
			as = slices.DeleteFunc(as, func(a string) bool { return a == "rest_..." })
			continue
		}
		if i := slices.Index(as, goLocalName(p.Name)); i >= 0 {
			set[i] = id("nil")
			if t := c.goType(p.Type); m.calleeDefaults {
				set[i] = callOf(&ast.IndexExpr{X: id("rbZero"), Index: typeX(t)}) // the callee runs the default: rbArgc says it was not passed
			} else if lit, ok := goLiteralDefault(p.Default); ok {
				set[i] = lit
				if strings.HasPrefix(t, "*") {
					set[i] = callOf(id("Ref"), lit) // `which = :all` typed Symbol?
				}
			} else if emptyContainerDefault(p.Default) {
				set[i] = emptyContainerCode(p.Default, t)
			} else if strings.HasPrefix(t, "rbOpt[") {
				set[i] = &ast.CompositeLit{Type: typeX(t)}
			}
		}
	}
	if m.calleeDefaults && len(as) > 0 && as[0] == "rbArgc" {
		set[0] = intLit(strconv.Itoa(len(m.Params) - dropped))
	}
	out := make([]ast.Expr, len(as))
	spread := false
	for i, a := range as {
		switch x, ok := set[i]; {
		case ok:
			out[i] = x
		case a == "rest_...":
			out[i], spread = id("rest_"), true
		default:
			out[i] = goExpr(a)
		}
	}
	return out, spread
}

// callArgs is fun(args...), its last argument spread when spread.
func callSpread(fun ast.Expr, args []ast.Expr, spread bool) *ast.CallExpr {
	call := callOf(fun, args...)
	if spread {
		call.Ellipsis = 1
	}
	return call
}

// sameIterator reports two iterators yielding the same Go types: an adapter returns the override's sequence.
func (c *Compiler) sameIterator(own, s slot) bool {
	m, sm := own.e.M, s.e.M
	if !m.Iterator || !sm.Iterator || len(m.Block.Params) != len(sm.Block.Params) {
		return false
	}
	if c.iterGoType(m.Block, c.slotEnv(own)) == c.iterGoType(sm.Block, c.slotEnv(s)) {
		return true
	}
	return len(sm.Block.Params) == 1 && c.goType(subst(sm.Block.Params[0], c.slotEnv(s))) == "any" // elements boxed (iterAdapterBody)
}

// iterAdapterBody answers an iterator slot whose elements are untyped with an override yielding typed ones.
func (c *Compiler) iterAdapterBody(cls *Class, e entry, s slot) ast.Stmt {
	env, oenv := c.slotEnv(s), c.forwarderEnv(cls, e)
	args := make([]ast.Expr, 0, len(e.M.Params))
	for i, p := range e.M.Params {
		if i >= len(s.e.M.Params) { // `each(*arg)` answering `each`: the slot passes nothing for the rest (ruby/spec's EachCounter)
			if p.Rest {
				continue
			}
			panic(compileError{msg: fmt.Sprintf("%s#%s takes %d parameters where %s#%s's iterator takes %d", cls.RubyName, e.M.Name, len(e.M.Params), s.e.Owner.RubyName, s.e.M.Name, len(s.e.M.Params))})
		}
		from, to := c.goType(subst(s.e.M.Params[i].Type, env)), c.goType(subst(p.Type, oenv))
		a := goExpr(goParamName(s.e.M.Params, i))
		if from != to && to != "any" {
			a = callOf(&ast.IndexExpr{X: ast.NewIdent("rbAs"), Index: goExpr(to)}, callOf(ast.NewIdent("any"), a), strLit(to))
		}
		args = append(args, a)
	}
	elem, x := "any", goExpr("x")
	if len(s.e.M.Block.Params) == 1 && len(e.M.Block.Params) == 1 { // the slot's element type: typed when the parent's yields are
		elem = c.goType(subst(s.e.M.Block.Params[0], env))
		if own := c.goType(subst(e.M.Block.Params[0], oenv)); own != elem && elem != "any" {
			x = callOf(&ast.IndexExpr{X: ast.NewIdent("rbAs"), Index: goExpr(elem)}, callOf(ast.NewIdent("any"), ast.NewIdent("x")), strLit(elem))
		}
	}
	loop := &ast.RangeStmt{Key: id("x"), Tok: token.DEFINE, X: c.blkCall(cls, e, args, false), Body: &ast.BlockStmt{List: []ast.Stmt{
		ifThen(nil, notX(goCall("y", "", x)), &ast.ReturnStmt{}),
	}}}
	return retX(blockLit("(y func("+elem+") bool)", loop))
}

// passArgc is "rbArgc" when an adapter from slot to own passes all n arguments it names, both with callee-side defaults:
// the slot's own count, so the override runs its defaults for what the caller left out (decision 444).
func passArgc(slot, own *Method, n int) string {
	if slot.calleeDefaults && own.calleeDefaults && n == len(slot.Params) && len(own.Params) == n {
		return "rbArgc"
	}
	return ""
}

// kwAdapterBody is adapterBody for a slot whose keywords e takes too (kwSlot).
func (c *Compiler) kwAdapterBody(f *fctx, cls *Class, e entry, s slot) methodBody {
	env := c.slotEnv(s)
	recv := expr{x: ast.NewIdent("self"), typ: TClass{C: cls}}
	res := f.callEntry(&parser.NilNode{}, &e, recv, kwAdapterArgs(s.e.M, env), nil)
	f.adapterReturn(e.M, res, subst(s.e.M.Ret, env))
	return bodyOf(f)
}

// bodyFctx is the context of a body the compiler writes itself, in cls: a slot's adapter or a super bridge.
func (c *Compiler) bodyFctx(file *File, cls *Class, lex []*Class) *fctx {
	f := c.newFctx(file, cls, nil)
	f.lex = lex
	f.locals = map[localKey]*localInfo{}
	f.scope = &scope{vars: map[string]*local{}}
	f.pass = 2
	f.indent = 1
	return f
}

// adapterReturn answers a slot's ret with res, what its override m gave.
func (f *fctx) adapterReturn(m *Method, res expr, ret Type) {
	switch {
	case f.c.unreadResult(m, res.typ, ret):
		f.unreadReturn(res, ret)
	case !isVoid(ret):
		f.returnStmt(f.coerce(&parser.NilNode{}, res, ret))
	case !noGo(res.x):
		f.exprStmt(nodeOf(res))
	}
}

// arityCheck raises MRI's ArgumentError unless given is a count from req to maxArgs.
func arityCheck(given ast.Expr, req, maxArgs int) ast.Expr {
	return goCall("rbArity", "", given, intLit(strconv.Itoa(req)), intLit(strconv.Itoa(maxArgs)))
}

// arityMiss ends a body with that ArgumentError, given being no count the callee takes.
func (f *fctx) arityMiss(given ast.Expr, req, maxArgs int) methodBody {
	f.exprStmt(arityCheck(given, req, maxArgs))
	f.emitStmtIn("\t", panicX(strLit("unreachable")))
	return bodyOf(f)
}

// adapterBody answers slot s of an ancestor's interface with cls's method e
// (checked by checkAdaptable): an argument count e cannot take raises MRI's
// ArgumentError, anything else converts across the two signatures.
func (c *Compiler) adapterBody(cls *Class, e entry, s slot) methodBody {
	if s.dyn {
		return c.dynAdapterBody(cls, e, s)
	}
	if s.raise {
		req, maxArgs := arity(e.M)
		given := len(positionals(s.e.M))
		if given >= req && (maxArgs < 0 || given <= maxArgs) {
			given = -1 // the counts agree, the types do not: MRI's TypeError would come from the body; say what rugaroo knows
		}
		if given >= 0 {
			return nodesBody(exprS(arityCheck(intLit(strconv.Itoa(given)), req, maxArgs)), panicX(strLit("unreachable")))
		}
		return nodesBody(panicX(goCall("NewTypeError", "", goCall("Ref", "", goCall("String", "", strLit(fmt.Sprintf("%s: %s overrides %s with another signature", cls.RubyName, e.M, s.e.M)))))))
	}
	file := cls.File
	if e.M.File != nil {
		file = e.M.File
	}
	f := c.bodyFctx(file, cls, e.M.Scope)
	f.adapter = true
	if restSlot(e.M, s.e.M) {
		return c.restAdapterBody(f, cls, e, s)
	}
	if e.M.Iterator && s.e.M.Iterator {
		return nodesBody(c.iterAdapterBody(cls, e, s))
	}
	if kwSlot(e.M, s.e.M) {
		return c.kwAdapterBody(f, cls, e, s)
	}
	n := len(s.e.M.Params)
	if req, maxArgs := arity(e.M); n < req || maxArgs >= 0 && n > maxArgs {
		if fewerParams(e.M, s.e.M) { // `def lambda?` over a matcher's `lambda?(node = self, **defaults, &block)`: what the call passed decides (rubocop-ast)
			f.exprStmt(arityCheck(ast.NewIdent("rbArgc"), req, maxArgs))
			n = maxArgs
		} else {
			return f.arityMiss(intLit(strconv.Itoa(n)), req, maxArgs)
		}
	}
	recv := expr{x: ast.NewIdent("self"), typ: TClass{C: cls}}
	env, oenv := c.slotEnv(s), composeEnv(e.Env, nil)
	oenv["Self"] = recv.typ
	args := make([]parser.Node, n)
	for i, p := range s.e.M.Params[:n] {
		a := expr{x: goExpr(goParamName(s.e.M.Params, i)), typ: subst(p.Type, env)}
		to := subst(paramAt(e.M, i).Type, oenv)
		if tc, ok := to.(TClass); ok && tc.C.isStruct() && !c.adapts(a.typ, to, false) {
			a = expr{x: &ast.TypeAssertExpr{X: xOf(a), Type: goExpr(c.goType(to))}, typ: to} // narrower: assert
		}
		args[i] = &exprNode{e: a}
	}
	if sameRest(e.M, s.e.M) {
		at := TClass{C: c.classes["Array"], Args: []Type{subst(s.e.M.Params[0].Type, env)}}
		rest := &ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: goExpr(strings.TrimPrefix(c.goType(at), "*")), Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("s"), Value: ast.NewIdent("rest_")}}}}
		args = []parser.Node{&parser.SplatNode{Expression: &exprNode{e: expr{x: rest, typ: at}}}}
	}
	f.argcPass = passArgc(s.e.M, e.M, n)
	res := f.callEntry(&parser.NilNode{}, &e, recv, args, nil)
	f.argcPass = ""
	ret := subst(s.e.M.Ret, env)
	if !isVoid(ret) && c.gemFile(e.M.File) && isAny(res.typ) && !isAny(ret) {
		// a gem override's untyped value under a typed slot: what fits, else the slot's zero (its last statement is
		// often an ivar assignment the caller ignores: rubocop's Ext::RegexpNode#assign_properties(*) sets @parsed_tree
		// where Parser's answers the location); a typed mismatch is checkAdaptable's error instead
		f.returnStmt(c.asOrZero(ret, xOf(res)))
	} else {
		f.adapterReturn(e.M, res, ret)
	}
	return bodyOf(f)
}

// unreadResult reports a gem override whose result cannot stand in for its slot's, of a name no call reads the result of: net-http-persistent's
// store_connection ends in `@enqueued += 1` where connection_pool's ends in a push (decision 624).
func (c *Compiler) unreadResult(m *Method, from, ret Type) bool {
	return !isVoid(ret) && c.gemFile(m.File) && !isAny(from) && !c.adapts(from, ret, false) && !c.resultRead(m.Name)
}

// resultRead reports that some file, gems included, may read the result of a call to name: a call that is no statement of its own, a super in a
// def of the name, or the name as a Symbol (send, method).
func (c *Compiler) resultRead(name string) bool {
	if c.readResults == nil {
		c.readResults = map[string]int{}
		for _, f := range c.allCode() {
			callsUsed(f.Root, c.readResults)
			walkNode(f.Root, func(x parser.Node) (bool, bool) {
				switch x := x.(type) {
				case *parser.SymbolNode:
					c.readResults[x.Unescaped.Value] = 1
				case *parser.DefNode:
					if x.Body != nil && walkNode(x.Body, func(y parser.Node) (bool, bool) {
						switch y.(type) {
						case *parser.SuperNode, *parser.ForwardingSuperNode:
							return true, false
						}
						return false, true
					}) {
						c.readResults[x.Name] = 1
					}
				}
				return false, true
			})
		}
	}
	return c.readResults[name] > 0
}

// unreadReturn calls the override and returns the slot's zero, which nothing reads.
func (f *fctx) unreadReturn(res expr, ret Type) {
	switch {
	case noGo(res.x):
	case isVoid(res.typ):
		f.exprStmt(nodeOf(res))
	default:
		f.discardStmt(xOf(res))
	}
	f.returnStmt(&ast.StarExpr{X: goCall("new", "", goExpr(f.c.goType(ret)))})
}

// sameRest reports two methods of only `*args`, alike but for the return: the adapter passes them on.
func sameRest(m, sm *Method) bool {
	one := func(m *Method) bool { return len(m.Params) == 1 && m.Params[0].Rest && m.Block == nil }
	return one(m) && one(sm) && typeEq(m.Params[0].Type, sm.Params[0].Type)
}

// restSlot reports a slot of only `*args` that m, with positional parameters alone, answers by argument count.
func restSlot(m, sm *Method) bool {
	if len(sm.Params) != 1 || !sm.Params[0].Rest || m.Block != nil || sm.Block != nil || m.kwMask() || m.calleeDefaults {
		return false
	}
	return !slices.ContainsFunc(m.Params, func(p Param) bool { return p.Rest || p.Keyword || p.KwRest || p.Post })
}

// restAdapterBody calls m with as many of rest_'s elements as were passed, or raises MRI's ArgumentError.
func (c *Compiler) restAdapterBody(f *fctx, cls *Class, e entry, s slot) methodBody {
	recv := expr{x: ast.NewIdent("self"), typ: TClass{C: cls}}
	env := c.slotEnv(s)
	elem := subst(s.e.M.Params[0].Type, env)
	ret := subst(s.e.M.Ret, env)
	req, maxArgs := arity(e.M)
	for k := req; k <= maxArgs; k++ {
		args := make([]parser.Node, k)
		for i := range k {
			args[i] = &exprNode{e: expr{x: &ast.IndexExpr{X: ast.NewIdent("rest_"), Index: intLit(strconv.Itoa(i))}, typ: elem}}
		}
		f.openIf(nil, &ast.BinaryExpr{X: goCall("len", "", ast.NewIdent("rest_")), Op: token.EQL, Y: intLit(strconv.Itoa(k))})
		f.indent++
		f.adapterReturn(e.M, f.callEntry(&parser.NilNode{}, &e, recv, args, nil), ret)
		if isVoid(ret) {
			f.bareReturn()
		}
		f.indent--
		f.closeBlock()
	}
	return f.arityMiss(goCall("len", "", ast.NewIdent("rest_")), req, maxArgs)
}

// seqAdapterSig renders the iter.Seq adapter a closure override of an
// iterator answers to under the iterator's Go name (decision 4).
func (c *Compiler) seqAdapterSig(m *Method, env map[string]Type) (name, params, ret string) {
	it := *m
	it.Iterator = true
	it.Params = m.Params[:len(m.Params)-seqDropped(m)]
	it.calleeDefaults = m.calleeDefaults && slices.ContainsFunc(it.Params, func(p Param) bool { return p.Default != nil }) // the adapter passes the count, its callers do not
	params, ret = c.sig(&it, env)
	return methodGoName(m.File, m.Name), params, ret
}

// sigMentions reports whether m's parameters, block or return name cls, which
// the free func types as Self: bound to *C, they would not match the
// forwarder's CI (a `self?` return is **C where *CI is wanted).
// ponytail: matches by rendered name, so a same-named class elsewhere also opts out; walk the Type if that costs a hot method.
func sigMentions(m *Method, cls *Class) bool {
	sig := fmt.Sprint(m.Params, m.Block, m.Ret)
	return strings.Contains(sig, cls.RubyName) || strings.Contains(sig, "Self")
}

// forwardTypeArgs renders explicit type args for a forwarder call.
func (c *Compiler) forwardTypeArgs(e entry, cls *Class) string {
	var args []string
	switch {
	case e.Owner.GoType != "", c.plainSelf(e.M):
	case e.Owner == cls && cls.isStruct() && len(cls.TypeParams) == 0 && !sigMentions(e.M, cls):
		// the class's own method: Self is *C, so the body's self._C() and
		// self-calls are direct calls Go can inline, not interface calls
		args = append(args, c.recvType(cls))
	case cls.isStruct() && e.Owner.universal && len(cls.TypeParams) == 0 && !sigMentions(e.M, cls):
		args = append(args, "any") // Self is any: one instantiation for every class, where *C was a dictionary wrapper per class (decision 208)
	case cls.isStruct() && e.Owner.IsModule && !e.Owner.universal && len(cls.TypeParams) == 0 && !sigMentions(e.M, cls) && !c.constraintNamesSelf(e.Owner):
		// the constraint itself, one instantiation for every includer; an includer's own CI is a GC shape per class (decision 208)
		tps := make([]string, 0, len(e.Owner.TypeParams))
		for _, p := range e.Owner.TypeParams {
			tps = append(tps, c.goType(e.Env[p]))
		}
		args = append(args, e.Owner.selfName()+"[any"+comma(strings.Join(tps, ", "))+"]")
	case cls.isStruct() && !e.Owner.universal:
		// Self matches the forwarder's `self` (CI), else *C fails Comparable_Self[*C] and `(self)` args don't pass
		args = append(args, c.goType(c.selfTypeFor(e, cls)))
	default:
		args = append(args, c.recvType(cls))
	}
	for _, p := range e.Owner.TypeParams {
		args = append(args, c.goType(e.Env[p]))
	}
	if len(args) == 0 {
		return ""
	}
	return "[" + strings.Join(args, ", ") + "]"
}

// constraintNamesSelf reports a module whose Self constraint has a method typed by Self (Comparable_Self's
// Op_cmp(other Self)): only the includer's own interface satisfies it.
func (c *Compiler) constraintNamesSelf(owner *Class) bool {
	if v, ok := c.selfTyped[owner]; ok {
		return v
	}
	pending := c.pendingSigs
	saved := c.out
	c.out = strings.Builder{}    // ponytail: renders the constraint to read it; saved restores into the same address, so Builder's copy check holds
	c.renderingConstraint = true // every self-called name, dispatched or not: dispatchable asks this, so it must not ask back
	nodeOut := c.nodeOut
	c.nodeOut = false // read as text below
	c.emitModuleInterface(owner)
	c.nodeOut = nodeOut
	c.renderingConstraint = false
	decl := c.out.String()
	c.out = saved
	_, body, _ := strings.Cut(decl, "_Self[Self any")
	_, body, _ = strings.Cut(body, "{")
	v := selfWord.MatchString(body)
	if c.pendingSigs == pending { // a return still being inferred (`wait`'s `self`, asked about from inside wait) may name Self yet
		c.selfTyped[owner] = v
	}
	return v
}

var selfWord = regexp.MustCompile(`\bSelf\b`)

// blkCall calls the closure form of a seq-adapted method: a Go method, or on a @go_type subclass (whose own methods
// are free funcs, decision 202) its free func.
func (c *Compiler) blkCall(cls *Class, e entry, args []ast.Expr, spread bool) ast.Expr {
	if cls.GoType != "" && e.Owner == cls && !c.isDirectMethod(e.M) {
		return callSpread(ast.NewIdent(freeFuncName(e.M)+c.forwardTypeArgs(e, cls)), append([]ast.Expr{id("self")}, args...), spread)
	}
	return callSpread(&ast.SelectorExpr{X: ast.NewIdent("self"), Sel: ast.NewIdent(e.M.GoName)}, args, spread)
}

// slotSeqAdapter emits the iterator adapter of a gem's closure override typed apart from the inherited iterator it
// answers (`tsort_each_child(node)` yielding Strings, where TSort's Node is untyped): the slot's signature, converting
// across (decision 206). False when there is no such slot.
func (c *Compiler) slotSeqAdapter(cls *Class, e entry, env map[string]Type, recv string) bool {
	m := e.M
	if !c.gemFile(m.File) || len(m.Block.Params) != 1 || slices.ContainsFunc(m.Params, func(p Param) bool { return p.Rest || p.Keyword }) {
		return false
	}
	for _, s := range c.parentSlots(cls, m) {
		sm := s.e.M
		if !sm.Iterator || sm.Block == nil || len(sm.Block.Params) != 1 || len(sm.Params) != len(m.Params) {
			continue
		}
		senv := c.slotEnv(s)
		sps, sret := c.sig(sm, senv)
		_, ps, ret := c.seqAdapterSig(m, env)
		if sps == ps && sret == ret {
			return false
		}
		conv := func(code ast.Expr, from, to string) ast.Expr {
			if from == to || to == "any" {
				return code
			}
			return callOf(&ast.IndexExpr{X: id("rbAs"), Index: typeX(to)}, callOf(id("any"), code), strLit(to))
		}
		var args []ast.Expr
		for i, p := range m.Params {
			args = append(args, conv(goExpr(goParamName(sm.Params, i)), c.goType(subst(sm.Params[i].Type, senv)), c.goType(subst(p.Type, env))))
		}
		own, slotElem := c.goType(subst(m.Block.Params[0], env)), c.goType(subst(sm.Block.Params[0], senv))
		x := ast.Expr(id("x"))
		if m.Block.Rest { // `yield(k, self[k])` in a Hash subclass's each: the values are one element, as Hash#each's pair (rouge's InheritableHash)
			own, x = "..."+own, callOf(id("rbPackYield"), id("x"))
		}
		yield := exprS(callOf(id("y"), conv(x, strings.TrimPrefix(own, "..."), slotElem)))
		blk := lineLit("(x "+own+")", yield)
		if r := subst(m.Block.Ret, env); !isVoid(r) {
			blk = lineLit("(x "+own+") "+c.goType(r), yield, retX(&ast.StarExpr{X: callOf(id("new"), typeX(c.goType(r)))}))
		}
		args = append(args, blk)
		c.declTight(c.funcOf("(self "+recv+")", sm.GoName, "", sps, sret, retX(goCall("rbSeq", "", seqLit("(y func("+slotElem+"))", c.blkCall(cls, e, args, false))))), false)
		return true
	}
	return false
}

// ignoredBlockValue is the closure an iterator adapter hands a closure-taking each: it passes the value on and drops what
// the block returns. A `|*xs|` block packs several yielded values into one Array, as Enumerable's each does.
func (c *Compiler) ignoredBlockValue(m *Method, elem string, env map[string]Type) ast.Expr {
	bret := c.goType(subst(m.Block.Ret, env))
	if !m.Block.Rest {
		return lineLit("(x "+elem+") "+bret, exprS(callOf(id("blk"), id("x"))), retX(goZero(bret)))
	}
	pack := ast.Expr(&ast.IndexExpr{X: ast.NewIdent("x"), Index: &ast.BasicLit{Kind: token.INT, Value: "0"}}) // ponytail: a typed rest takes the first value; pack like the untyped one if a gem needs it
	if elem == "any" {
		pack = callOf(ast.NewIdent("rbPackYield"), ast.NewIdent("x"))
	}
	return lineLit("(x ..."+elem+") "+bret, exprS(callOf(id("blk"), pack)), retX(goZero(bret)))
}

// dynAdapterBody is a dynamic slot's body (decision 249): its arguments boxed, its block an rbBlockArg, the override
// called through the dispatcher, the result converted to the slot's return type (TypeError when it is not one).
func (c *Compiler) dynAdapterBody(cls *Class, e entry, s slot) methodBody {
	f := c.bodyFctx(cls.File, cls, nil)
	env := c.slotEnv(s)
	sm := s.e.M
	var vals []ast.Expr
	rest := ""
	for i, p := range sm.Params {
		t := subst(p.Type, env)
		if p.Rest {
			rest = t.String()
			f.define(ast.NewIdent("args_"), goCall("make", "", &ast.ArrayType{Elt: id("any")}, intLit("0"), &ast.BinaryExpr{X: intLit(strconv.Itoa(len(sm.Params))), Op: token.ADD, Y: callOf(id("len"), id("rest_"))}))
			continue
		}
		vals = append(vals, f.coerce(nil, expr{x: goExpr(goParamName(sm.Params, i)), typ: t}, TAny{}))
	}
	if rest == "" {
		f.define(ast.NewIdent("args_"), goCall("make", "", &ast.ArrayType{Elt: ast.NewIdent("any")}, intLit("0"), intLit(strconv.Itoa(len(sm.Params)+1))))
	}
	if len(vals) > 0 {
		f.assignTo(ast.NewIdent("args_"), goCall("append", "", slices.Concat([]ast.Expr{ast.NewIdent("args_")}, vals)...))
	}
	for _, p := range sm.Params {
		if p.Rest {
			f.emitStmt(&ast.RangeStmt{Key: ast.NewIdent("_"), Value: ast.NewIdent("x"), Tok: token.DEFINE, X: ast.NewIdent("rest_"), Body: &ast.BlockStmt{}})
			f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("args_")}, Tok: token.ASSIGN, Rhs: []ast.Expr{goCall("append", "", ast.NewIdent("args_"), f.coerce(nil, expr{x: ast.NewIdent("x"), typ: subst(p.Type, env)}, TAny{}))}})
			f.closeBlock()
		}
	}
	if sm.Block != nil {
		fn := ast.Expr(id("blk"))
		if !anyRestBlock(sm.Block) { // the slot's typed block as an untyped one: each value asserted in, its result boxed out
			bargs := make([]ast.Expr, len(sm.Block.Params))
			for i, p := range sm.Block.Params {
				bargs[i] = f.coerce(nil, expr{x: goCall("rbArgAt", "", ast.NewIdent("xs"), intLit(strconv.Itoa(i))), typ: TAny{}}, subst(p, env))
			}
			call := ast.Expr(callOf(ast.NewIdent("blk"), bargs...))
			if bret := subst(sm.Block.Ret, env); isVoid(bret) {
				fn = lineLit("(xs ...any) any", exprS(call), retX(id("nil")))
			} else {
				fn = lineLit("(xs ...any) any", retX(f.coerce(nil, expr{x: call, typ: bret}, TAny{})))
			}
		}
		f.openIf(nil, &ast.BinaryExpr{X: ast.NewIdent("blk"), Op: token.NEQ, Y: ast.NewIdent("nil")})
		f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("args_")}, Tok: token.ASSIGN, Rhs: []ast.Expr{goCall("append", "", ast.NewIdent("args_"), &ast.CompositeLit{Type: ast.NewIdent("rbBlockArg"), Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("fn"), Value: fn}}})}})
		f.closeBlock()
	}
	c.noteDyn(e.M.Name)
	call := ast.Expr(spreadCall(ast.NewIdent("rbDyn"+goMethodName(e.M.Name)), ast.NewIdent("rbFCall"), ast.NewIdent("self"), ast.NewIdent("args_"))) // a slot is self's own call: private methods answer
	ret := subst(sm.Ret, env)
	if isVoid(ret) {
		f.exprStmt(call)
	} else {
		f.returnStmt(f.coerce(nil, expr{x: call, typ: TAny{}}, ret))
	}
	return bodyOf(f)
}

// goLiteralDefault is a parameter default an adapter can pass as Go: a Symbol, Integer, String or boolean literal (matrix's
// `each(which = :all)`, decision 412); nil defaults pass nil, as before.
// emptyContainerDefault reports an `= {}` or `= []` default: the adapter passes a fresh one, as the callee would make.
func emptyContainerDefault(n parser.Node) bool {
	switch d := n.(type) {
	case *parser.HashNode:
		return len(d.Elements) == 0
	case *parser.ArrayNode:
		return len(d.Elements) == 0
	}
	return false
}

// emptyContainerCode is the Go expression for an empty container default of a parameter whose Go type is t
// (`*Hash[K, V]`, `*Array[E]`, or any: an untyped `opts = {}` is a Hash of untyped).
func emptyContainerCode(n parser.Node, t string) ast.Expr {
	if _, isHash := n.(*parser.HashNode); isHash {
		if strings.HasPrefix(t, "*Hash[") {
			return callOf(ast.NewIdent("NewHash" + strings.TrimPrefix(t, "*Hash")))
		}
		return callOf(&ast.IndexListExpr{X: ast.NewIdent("NewHash"), Indices: []ast.Expr{ast.NewIdent("any"), ast.NewIdent("any")}})
	}
	if strings.HasPrefix(t, "*Array[") {
		return callOf(ast.NewIdent("NewArray" + strings.TrimPrefix(t, "*Array")))
	}
	return callOf(&ast.IndexExpr{X: ast.NewIdent("NewArray"), Index: ast.NewIdent("any")})
}

func goLiteralDefault(n parser.Node) (ast.Expr, bool) {
	switch d := n.(type) {
	case *parser.SymbolNode:
		return callOf(id("Symbol"), strLit(d.Unescaped.Value)), true
	case *parser.IntegerNode:
		return callOf(id("Integer"), intLit(strconv.FormatInt(d.Value, 10))), true
	case *parser.StringNode:
		return callOf(id("String"), strLit(d.Unescaped.Value)), true
	case *parser.TrueNode:
		return callOf(id("Boolean"), id("true")), true
	case *parser.FalseNode:
		return callOf(id("Boolean"), id("false")), true
	}
	return nil, false
}

// seqLit is func sig { call } on one line, the closure rbSeq turns into an iterator.
func seqLit(sig string, call ast.Expr) *ast.FuncLit {
	ft, ok := goExpr("func" + sig).(*ast.FuncType)
	if !ok {
		panic("rugaroo: seqLit: not a signature: " + sig)
	}
	return &ast.FuncLit{Type: ft, Body: &ast.BlockStmt{List: []ast.Stmt{exprS(call)}}}
}

// asOrZero is an untyped x as t: what fits, else t's zero.
func (c *Compiler) asOrZero(t Type, x ast.Expr) ast.Expr {
	if o, ok := t.(TOpt); ok {
		if g := c.goType(o.Elem); c.goType(t) == "*"+g { // a class's *CI: the value itself is no pointer
			return callOf(&ast.IndexExpr{X: ast.NewIdent("rbAsOrNil"), Index: goExpr(g)}, x)
		}
	}
	return callOf(&ast.IndexExpr{X: ast.NewIdent("rbAsOrZero"), Index: goExpr(c.goType(t))}, x)
}
