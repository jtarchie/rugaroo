package compiler

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"

	"github.com/rugaroo-ruby/rugaroo/internal/rbs"
)

// markCalleeDefaults: only a literal default means the same at the call site; defs along an ancestor chain share one Go signature, so the mark spreads (universal free funcs take `any` and need not match).
func (c *Compiler) markCalleeDefaults() {
	names := map[string]bool{}
	for _, m := range c.topDefList {
		m.calleeDefaults = m.Kind == kindDef && scopedDefault(m)
	}
	for _, cls := range c.classList {
		for _, m := range cls.MethodList {
			if !cls.universal && (m.Kind == kindDef && scopedDefault(m) || protoOptShape(m)) {
				m.calleeDefaults = true
				names[m.Name] = true
			}
		}
	}
	c.markOtherDefaults(names)
	c.spreadCalleeDefaults(names)
	for _, cls := range c.classList {
		if cls.metaOf == nil {
			continue
		}
		if m, init := cls.Methods["new"], cls.metaOf.lookup("initialize"); m != nil && m.Kind == kindSynth && init != nil {
			m.calleeDefaults = init.M.calleeDefaults
		}
	}
}

// spreadCalleeDefaults gives callee-side defaults to every def of a marked name an ancestor or descendant also defines,
// until nothing changes: they share one Go signature (decision 444's override defaults).
func (c *Compiler) spreadCalleeDefaults(names map[string]bool) {
	for changed := len(names) > 0; changed; {
		changed = false
		for _, cls := range c.classList {
			if cls.universal {
				continue
			}
			for _, anc := range cls.allAncestors() {
				for name, m := range cls.Methods { // the class's own names that are marked: names is far larger than one class's methods
					if !names[name] {
						continue
					}
					a := anc.Methods[name]
					if anc.universal || a == nil || m.Kind != kindDef || a.Kind != kindDef || m.calleeDefaults == a.calleeDefaults ||
						a.File != nil && a.File.isPrelude() || m.File != nil && m.File.isPrelude() { // the prelude's Go helpers call its own (NewTypeError(msg)): its signatures are fixed
						continue
					}
					m.calleeDefaults, a.calleeDefaults, changed = true, true, true
				}
			}
		}
	}
}

// markOtherDefaults marks an override whose literal default is another than its ancestor's, and that ancestor: the call
// site would fill the ancestor's (decision 444).
func (c *Compiler) markOtherDefaults(names map[string]bool) {
	for _, cls := range c.classList {
		if cls.universal {
			continue
		}
		for _, anc := range cls.allAncestors() {
			if anc.universal {
				continue
			}
			for name, m := range cls.Methods {
				if a := anc.Methods[name]; a != nil && m.Kind == kindDef && a.Kind == kindDef && !names[name] && otherDefaults(m, a) {
					m.calleeDefaults, a.calleeDefaults = true, true
					names[name] = true
				}
			}
		}
	}
}

// overriddenSelfRet: a gem method answering self or a copy that a subclass overrides may answer another class there
// (rubocop-ast's Node#updated builds the node class its new type names), so callers get the declaring class, not the
// receiver's own (decision 444).
func (c *Compiler) overriddenSelfRet(m *Method, ret Type) bool {
	tv, ok := ret.(TVar)
	return ok && tv.Name == "Self" && c.gemFile(m.File) && m.Owner != nil && !m.Owner.IsModule && m.Owner.isStruct() &&
		len(m.Owner.TypeParams) == 0 && m.inherited == nil && m.Owner.descendantDefines(m.Name, true)
}

// otherDefaults reports two user or gem defs of one name whose optional parameters, by position, spell different defaults.
func otherDefaults(m, a *Method) bool {
	if m.Node == nil || a.Node == nil || m.Node.Parameters == nil || a.Node.Parameters == nil || m.File == nil || a.File == nil || m.File.isPrelude() || a.File.isPrelude() {
		return false
	}
	mo, ao := m.Node.Parameters.Optionals, a.Node.Parameters.Optionals
	if len(mo) != len(ao) || len(m.Node.Parameters.Requireds) != len(a.Node.Parameters.Requireds) {
		return false
	}
	for i := range mo {
		x, ok1 := mo[i].(*parser.OptionalParameterNode)
		y, ok2 := ao[i].(*parser.OptionalParameterNode)
		if ok1 && ok2 && m.File.text(x.Value.GetLocation()) != a.File.text(y.Value.GetLocation()) {
			return true
		}
	}
	return false
}

// scopedDefault reports whether some default of m is not a plain literal.
func scopedDefault(m *Method) bool {
	for _, p := range m.Params {
		if p.Default != nil && !literalDefault(p.Default) {
			return true
		}
	}
	return false
}

// literalDefault reports whether a default means the same in any scope.
func literalDefault(n parser.Node) bool {
	switch n := n.(type) {
	case *parser.RegularExpressionNode:
		return true
	case *parser.ArrayNode:
		for _, e := range n.Elements {
			if !literalDefault(e) {
				return false
			}
		}
		return true
	case *parser.HashNode:
		for _, e := range n.Elements {
			if a, ok := e.(*parser.AssocNode); !ok || !literalDefault(a.Key) || !literalDefault(a.Value) {
				return false
			}
		}
		return true
	}
	return isLiteral(n)
}

// nilCmpSig types a nilCmp `<=>` as (Owner) -> Integer?: MRI's nil for incomparable, which Comparable raises through emitCmpAdapter (decision 206).
func (c *Compiler) nilCmpSig(m *Method) {
	if m.sig == nil && m.sigText == "" && c.nilCmp(m) {
		m.sigText = "(" + m.Owner.RubyName + ") -> Integer?"
	}
}

// nilCmp: an unannotated user `<=>` that may answer nil, on a class that has Comparable or a subclass including it.
func (c *Compiler) nilCmp(m *Method) bool {
	if m.Name != "<=>" || m.Owner == nil || m.Owner.IsModule || m.File == nil || m.File.isPrelude() || c.gemFile(m.File) {
		return false
	}
	def := m.Node
	if def == nil || def.Body == nil || def.Parameters == nil || len(def.Parameters.Requireds) != 1 || len(def.Parameters.Optionals) > 0 || !anyNode(def.Body, func(n parser.Node) bool { _, isNil := n.(*parser.NilNode); return isNil }) {
		return false
	}
	return c.comparableBelow(m.Owner)
}

// comparableBelow: cls or a subclass includes Comparable.
func (c *Compiler) comparableBelow(cls *Class) bool {
	if slices.Contains(cls.ancestors(), c.classes["Comparable"]) {
		return true
	}
	return slices.ContainsFunc(cls.Subclasses, c.comparableBelow)
}

// nameCmpNil gives a `<=>` returning Integer? the Go name cmpNil: Op_cmp is
// the Integer one Comparable and rbCmp call (emitCmpAdapter).
func nameCmpNil(m *Method) {
	if r, ok := m.Ret.(TOpt); ok && m.Name == "<=>" && isClass(r.Elem, "Integer") {
		m.GoName = "cmpNil"
	}
}

func (c *Compiler) resolveMethod(m *Method) {
	if m.resolved {
		return
	}
	m.resolved = true
	if m.Kind == kindSynth {
		c.resolveSynth(m)
		return
	}
	f := m.File
	if m.sig == nil && m.sigText == "" && isForwardAll(m.Node) {
		c.resolveForwarding(m)
		return
	}
	if m.sig == nil && m.sigText == "" {
		if sig := c.ancestorSig(m); sig != nil { // a signature a superclass declares for a method only its subclasses define (decision 470)
			m.sig, m.declared = sig, true
		}
	}
	c.nilCmpSig(m)
	unsigned := m.sig == nil && m.sigText == ""
	if unsigned {
		// unannotated override inherits the parent's signature
		if !typesInclude(m) && c.inheritSignature(m) {
			return
		}
		m.sigText, m.inferRet = c.paramSig(m)
	}
	if m.sig == nil {
		sig, err := rbs.ParseMethodType(m.sigText)
		if err != nil {
			c.errorf(f, m.Node, "%v", err)
		}
		if unsigned {
			c.instanceBlocks(m, sig)
		}
		m.sig = sig
	}
	sc := typeScope{class: m.Owner, lex: m.Scope, methodTPs: m.sig.TypeParams, srcPos: srcPos{f, m.Line}}
	m.TypeParams = m.sig.TypeParams
	var rest []Param // Ruby puts *rest before the keywords; it goes last, the Go variadic
	for i, p := range m.sig.Params {
		prm := Param{Name: p.Name, Rest: p.Kind == rbs.ParamRest, Keyword: p.Kind == rbs.ParamKeyword || p.Kind == rbs.ParamKwRest, KwRest: p.Kind == rbs.ParamKwRest}
		if want := gradualParam(p.Type); want != nil {
			prm.Type, prm.Want = TAny{}, c.resolveType(want, sc)
		} else {
			prm.Type = c.resolveType(p.Type, sc)
		}
		if pp, ok := m.pendingIdx[i]; ok && p.Kind != rbs.ParamKwRest {
			c.resolvePending(m, &prm, pp)
		}
		if p.Kind == rbs.ParamKwRest {
			prm.Type = TClass{C: c.classes["Hash"], Args: []Type{TClass{C: c.classes["Symbol"]}, prm.Type}}
		}
		if p.Kind == rbs.ParamRest {
			rest = append(rest, prm)
			continue
		}
		m.Params = append(m.Params, prm)
	}
	m.Params = append(m.Params, rest...)
	passed := c.resolveBlock(m, sc, unsigned)
	m.Ret = c.resolveType(m.sig.Return, sc)
	m.retUnion = c.retUnionOf(m, sc)
	_, m.noReturn = m.sig.Return.(rbs.Bot)
	if m.selfText != "" {
		st, err := rbs.ParseType(m.selfText)
		if err != nil {
			c.errorf(f, m.Node, "@self: %v", err)
		}
		if len(m.TypeParams) == 0 {
			c.errorf(f, m.Node, "@self needs type parameters for the receiver to bind")
		}
		m.SelfType = c.resolveType(st, sc)
	}
	if c.hintedRet(m) {
		m.hintRet = m.Ret
	}
	if m.inferRet || m.hintRet != nil {
		m.inferRet = true
		m.Ret = nil
	}
	c.finishBlock(m, passed)
	c.openIfRead(m)
	c.bindParamNames(m)
	c.distrustSigParams(m)
}

// distrustSigParams leaves untyped a gem parameter its signature calls a Hash or an Array while the body calls a method
// on it that the class lacks: money's `normalize_formatting_rules: (Hash[Symbol, untyped] rules)` starts with
// `rules.pop`, as it is given the Array of a *rest (decision 663).
func (c *Compiler) distrustSigParams(m *Method) {
	if m.Kind != kindDef || m.Node == nil || m.Node.Body == nil || !c.gemFile(m.File) {
		return
	}
	for i, p := range m.Params {
		tc, ok := stripOpt(p.Type).(TClass)
		if !ok || p.Rest || p.KwRest || p.Pending != "" || tc.C != c.classes["Hash"] && tc.C != c.classes["Array"] {
			continue
		}
		if anyNode(m.Node.Body, func(n parser.Node) bool {
			call, ok := n.(*parser.CallNode)
			if !ok || tc.C.lookup(call.Name) != nil {
				return false
			}
			r, ok := call.Receiver.(*parser.LocalVariableReadNode)
			return ok && r.Name == p.Name && !slices.Contains(nilMethodsMRI, call.Name)
		}) {
			m.Params[i].Type = TAny{}
		} else if c.ownCallGives(m, i, tc.C) {
			m.Params[i].Type = TAny{}
		}
	}
}

// ownCallGives reports a call of m in its own class that passes, as argument i, an object of another class the gem's
// signatures name: money's `symbol_value_from: (Hash[Symbol, untyped] rules)` is called as `symbol_value_from(rules)`,
// whose reader is signed `attr_reader rules: FormattingRules` (decision 664).
func (c *Compiler) ownCallGives(m *Method, i int, want *Class) bool {
	if m.Owner == nil {
		return false
	}
	for _, from := range m.Owner.MethodList {
		if from == m || from.Node == nil || from.Node.Body == nil || from.File != m.File {
			continue
		}
		if anyNode(from.Node.Body, func(n parser.Node) bool {
			call, ok := n.(*parser.CallNode)
			if !ok || call.Name != m.Name || call.Receiver != nil && !isSelf(call.Receiver) || len(callArgs(call)) <= i {
				return false
			}
			arg, ok := callArgs(call)[i].(*parser.CallNode)
			if !ok || arg.Receiver != nil || arg.Arguments != nil || arg.Block != nil {
				return false
			}
			e := m.Owner.lookup(arg.Name)
			if e == nil || e.M == m || e.M.Kind != kindAttrReader && e.M.sig == nil && e.M.sigText == "" {
				return false
			}
			c.resolveMethod(e.M)
			got, ok := stripOpt(e.M.Ret).(TClass)
			return ok && !got.C.universal && !got.C.isSubclassOf(want)
		}) {
			return true
		}
	}
	return false
}

// resolveBlock types m's block: its signature's, or for a def without one what its super passes on, which it reports.
func (c *Compiler) resolveBlock(m *Method, sc typeScope, unsigned bool) bool {
	switch {
	case m.sig.Block != nil:
		m.Block = c.resolveBlockSig(m, sc)
		initializeBlockSelf(m)
	case unsigned && m.Block == nil:
		m.Block = c.superPassedBlock(m)
		return m.Block != nil
	}
	return false
}

// finishBlock decides how m takes its block: a gem's kept one untyped, and an iterator's as a range loop. One m only
// passes up (superPassedBlock) is a closure, as its parent takes it.
func (c *Compiler) finishBlock(m *Method, passed bool) {
	if m.Block != nil && m.Block.Self == nil && !m.Block.Untyped && c.gemFile(m.File) && keepsBlock(m) {
		m.Block = storedBlock(m) // a gem's signature leaves out the self a kept block runs with
	}
	if m.Block != nil && m.Block.Self == nil && m.Block.Untyped && !passed && c.gemFile(m.File) {
		m.Block.Self = c.evaledSelf(m, map[*Method]bool{})
	}
	c.typeStoredBlock(m.Block)
	if m.Block != nil && !passed {
		c.escapeEvaledBlock(m)
		m.Iterator = c.isIterator(m, m.Block)
	}
}

// initializeBlockSelf types the `self` an initialize's block takes as the class that defines it: `new` passes the block
// before a subclass's own type is known to it (rack's `Response#initialize: (...) ?{ (self) -> void } -> void`).
func initializeBlockSelf(m *Method) {
	if m.Name != "initialize" || m.Owner == nil || m.Owner.IsModule || len(m.Owner.TypeParams) > 0 {
		return
	}
	m.Block.Params = substAll(m.Block.Params, map[string]Type{"Self": TClass{C: m.Owner}})
}

// superPassedBlock is the block an unannotated def that takes none passes on all the same: `super` hands the caller's
// to the parent (`def initialize(*) = super` under `def initialize(status = 200) = yield(self)`). Nil when its parent
// takes none. An iterator's is called from a loop over it (superLoop), and an alias's super reaches the name it copies.
func (c *Compiler) superPassedBlock(m *Method) *BlockSig {
	if m.Kind != kindDef || m.Node == nil || m.Node.Body == nil || m.Node.Parameters != nil && m.Node.Parameters.Block != nil || m.File == nil || m.File.isPrelude() || !passesBlockUp(m.Node.Body) {
		return nil
	}
	e := c.sigParent(m)
	if e == nil && m.aliasOf != "" && m.Owner != nil && m.Owner.Super != nil {
		e = m.Owner.Super.lookup(m.aliasOf)
	}
	if e == nil || e.M == m || e.M.File == nil || e.M.File.isPrelude() {
		return nil
	}
	c.resolveMethod(e.M)
	if e.M.Block == nil || e.M.generic() {
		return nil
	}
	b := *e.M.Block
	b.Params, b.Ret = substAll(b.Params, e.Env), subst(b.Ret, e.Env)
	if b.Self != nil {
		b.Self = subst(b.Self, e.Env)
	}
	return &b
}

// passesBlockUp reports a super with no block of its own.
func passesBlockUp(body parser.Node) bool {
	return anyNode(body, func(x parser.Node) bool {
		switch x := x.(type) {
		case *parser.ForwardingSuperNode:
			return x.Block == nil
		case *parser.SuperNode:
			return x.Block == nil
		}
		return false
	})
}

// hintOr is ret, or the sidecar's hint when ret is untyped: a hint is a floor (`Array[untyped]` over a recursive walk's untyped).
func hintOr(m *Method, ret Type) Type {
	if m.hintRet != nil && isAny(ret) {
		return m.hintRet
	}
	return ret
}

// hintedRet reports a sidecar's `untyped` return the body types (decision 494); an override keeps the hint, its Go signature being its parent's.
func (c *Compiler) hintedRet(m *Method) bool {
	return m.advisoryRet && m.Kind == kindDef && m.Owner != nil && c.inheritedSig(m) == nil
}

// resolveBlockSig resolves m's block signature, typing from use the parameters that have no annotation.
func (c *Compiler) resolveBlockSig(m *Method, sc typeScope) *BlockSig {
	bs := &BlockSig{Ret: c.resolveType(m.sig.Block.Return, sc), Optional: m.sig.Block.Optional}
	if m.sig.Block.Self != nil { // `[self: C]`: a block the method rebinds self for, so it takes self (decision 164)
		bs.Self = c.resolveType(m.sig.Block.Self, sc)
	}
	for i, p := range m.sig.Block.Params {
		t := c.resolveType(p.Type, sc)
		if i < len(m.pendingBlock) {
			prm := Param{Type: t}
			c.resolvePending(m, &prm, m.pendingBlock[i])
			t = prm.Type
			bs.Pending = append(bs.Pending, prm.Pending)
		}
		bs.Params = append(bs.Params, t)
		bs.Rest = bs.Rest || p.Kind == rbs.ParamRest // `{ (*T) -> R }`: a Go variadic, as a lambda's rest (decision 152)
	}
	return bs
}

// gradualParam returns T for a `T | untyped` parameter type, else nil.
func gradualParam(t rbs.Type) rbs.Type {
	u, ok := t.(rbs.Union)
	if !ok || len(u.Elems) != 2 {
		return nil
	}
	if _, ok := u.Elems[1].(rbs.Untyped); !ok {
		return nil
	}
	return u.Elems[0]
}

// overrideYieldShape is the block a gem's non-yielding def takes because an override below it yields (decision 233):
// concurrent-ruby's AbstractLockableObject#synchronize only raises, and MutexLockableObject's yields, which an
// override's inherited signature must then allow.
func (c *Compiler) overrideYieldShape(m *Method) (int, bool, *Method, bool) {
	if m.Owner == nil || m.File == nil || !c.gemFile(m.File) {
		return 0, false, nil, false
	}
	if ps := m.Node.Parameters; ps != nil && ps.Block != nil && amperParam(ps).Name != nil {
		// `def post(*args, &task)` keeps its block as a value (concurrent-ruby's ExecutorService#post): any arity reaches
		// it, so it stays (*untyped) -> untyped, not an override's yield shape, which RubyExecutorService#post inherited and
		// so passed the posted block one of its two values (decision 257)
		return 0, false, nil, false
	}
	if k := m.Owner; !k.IsModule && len(k.Subclasses) == 0 && len(k.TypeParams) == 0 && !k.isTemplate() { // nothing is below it, as with most of rubocop's cops
		return 0, false, nil, false
	}
	for _, cls := range c.classList {
		o := cls.Methods[m.Name]
		if cls == m.Owner || o == nil || o == m || o.Node == nil || !cls.isSubclassOf(m.Owner) || !sameParamShape(o, m) {
			continue // an override of another arity is not the slot's shape: the iterator adapter would index params it lacks
		}
		if n, optional, ok := c.yieldShape(o); ok {
			return n, optional, o, true
		}
	}
	return 0, false, nil, false
}

// paramSig builds a def's signature from rbs-inline's per-parameter form
// (`# @rbs x: T`, `# @rbs *xs: T`, `# @rbs return: T`). Without a return
// annotation the return type is inferred from the body (inferRet). A def
// with no parameters needs no annotation at all.
func (c *Compiler) paramSig(m *Method) (string, bool) {
	ann := m.File.annotations(m.Line)
	names, defaults, rest := c.defParams(m, m.Node.Parameters)
	var ps []string
	// a parameter with no annotation is typed from use (decision 146): untyped here, resolvePending types it
	generic, tps := c.genericParams(m, names)
	pa := func(name string) string {
		t := ann[name+":"]
		if len(t) == 0 {
			t = generic[name] // its calls disagree: each call's own type (decision 503)
		}
		if len(t) > 0 {
			return t[0]
		}
		if m.pendingIdx == nil {
			m.pendingIdx = map[int]pendingParam{}
		}
		m.pendingIdx[len(ps)] = pendingParam{key: paramKey(m, name), name: name}
		if c.gemFile(m.File) {
			if c.gemParams == nil {
				c.gemParams = map[pendingKey]bool{}
			}
			c.gemParams[paramKey(m, name)] = true
		}
		if c.gemFile(m.File) && (onlyInterpolated(m.Node.Body, name) || typeTested(m.Node.Body, name)) {
			if c.interpOnly == nil {
				c.interpOnly = map[pendingKey]bool{}
			}
			c.interpOnly[paramKey(m, name)] = true
		}
		return "untyped"
	}
	for i, n := range names {
		t := pa(n)
		if defaults[i] != nil {
			t = "?" + t
		}
		ps = append(ps, t)
	}
	if rest != "" {
		ps = append(ps, "*"+pa("*"+strings.TrimPrefix(rest, anonRest)))
	}
	for _, k := range c.defKeywords(m, m.Node.Parameters) {
		switch {
		case k.rest:
			kt := "untyped" // an unannotated **opts: its values untyped, as an unannotated parameter's (decision 183)
			if t := ann["**"+strings.TrimPrefix(k.name, anonKwrest)+":"]; len(t) > 0 {
				kt = t[0]
			}
			ps = append(ps, "**"+kt+" "+k.name)
		case k.def != nil:
			ps = append(ps, "?"+k.name+": "+pa(k.name))
		default:
			ps = append(ps, k.name+": "+pa(k.name))
		}
	}
	sig := typeParamList(tps) + "(" + strings.Join(ps, ", ") + ") "
	n, optional, ok := c.yieldShape(m)
	from := m // the def whose yields decide the block's value
	if !ok {
		var o *Method
		n, optional, o, ok = c.overrideYieldShape(m)
		from = o
	}
	if ok { // a def that yields takes a block typed by what it yields (decision 146)
		bps := make([]string, n)
		for i := range bps {
			bps[i] = "untyped"
			m.pendingBlock = append(m.pendingBlock, pendingParam{key: yieldKey(m, i), name: "yield's argument " + strconv.Itoa(i+1)})
		}
		splat := c.anyCountYields(from)
		if splat { // `yield(*xs)`: the block takes the elements, `{ (*T) -> R }` (decision 363)
			bps[0] = "*untyped"
			if !splatYields(from.Node.Body) { // `yield x` here and `yield x, i` there: no one type
				m.pendingBlock = nil
			}
		}
		ret := "void"
		// a gem method's tail yield is its value (`if owned? then yield else @lock.synchronize { yield } end`, decision 226;
		// liquid's `result = with_profiling(context) { ... }`, decision 331): a gem block's `return` unwinds through the
		// closure (decision 247), so Cuba's `on` returning from inside `try`'s block still works.
		wrapper := c.pruneGems && from.File != nil && c.gemFile(from.File)
		if yieldValueUsed(from.Node.Body, wrapper || splat || c.callValueUsed(m.Name, true), c.ampBlockDefs(), c.blockAnswerers()) { // a *rest block is never a Go iterator: a tail yield is the method's value
			ret = "untyped"
		}
		sig += map[bool]string{true: "?", false: ""}[optional] + "{ (" + strings.Join(bps, ", ") + ") -> " + ret + " } "
	}
	sig += "-> "
	if r := ann["return:"]; len(r) > 0 {
		return sig + r[0], false
	}
	if m.Name == "initialize" { // new answers the object; initialize's value is never seen (`def initialize = @x = y`)
		return sig + "void", false
	}
	return sig + "untyped", true
}

// inheritsRet: an override answers what its slot does, unless its gem parent only answers nil, a placeholder (rubocop-ast's
// Node#receiver under MethodDispatchNode's): then it infers its own value, and typeAbstracts widens the parent to it.
func (c *Compiler) inheritsRet(m *Method) bool {
	abstract := m.inherited != nil && m.inherited.advisoryRet && m.inherited.Node != nil && onlyRaises(m.inherited.Node) // a sidecar's untyped hint on a stub that only raises types no override
	return m.inherited != nil && !m.retTentative && m.voidRet == nil && !c.looseShown(m) && !overridesInstance(m) && !abstract && (!c.gemFile(m.File) || !onlyLiteral(m.inherited.Node))
}

// overridesInstance: m overrides a method of an extended module, whose `instance` is another class in each extender
// (decision 404), so m infers its own return.
func overridesInstance(m *Method) bool {
	return m.inherited != nil && m.inherited.Owner != nil && m.inherited.Owner != m.Owner && slices.Contains(m.inherited.Owner.TypeParams, instanceTP)
}

// inferRet: a dry run joins the body's returns; provisional until ivar discovery finishes (discoverIvars clears it).
func (c *Compiler) inferRet(m *Method) {
	if !m.inferRet || m.Ret != nil {
		return
	}
	if c.inferFromRoot(m) {
		return
	}
	m.slotOwn, m.ownRet = nil, false
	if m.inferring && c.pruneGems && c.gemFile(m.File) { // a gem's recursion (bindata's `superclass.dsl_parser`): untyped at the inner call, the outer run types the rest
		m.Ret, m.retWhy = hintOr(m, TAny{}), "recursive"
		if m.Owner != nil && m.Owner.copiesContainer() && onlyAnswersSelf(m.Node) { // IndifferentHash#merge!, whose values are converted by IndifferentHash.[], which calls it
			self := TClass{C: m.Owner}
			for _, p := range m.Owner.TypeParams {
				self.Args = append(self.Args, TVar{Name: p})
			}
			m.Ret, m.retWhy = self, ""
			return
		}
		return
	}
	if m.inferring {
		m.recursed = true
		c.errorf(m.File, m.Node, "method %s is recursive; annotate its return type (`# @rbs return: T`)", m.Name)
	}
	m.inferring = true
	m.recursed = false
	c.retStack = append(c.retStack, m)
	defer func() { m.inferring = false; c.retStack = c.retStack[:len(c.retStack)-1] }()
	inherits := c.inheritsRet(m)
	if inherits {
		c.inferRet(m.inherited)
		inherits = !c.nilHook(m.inherited)
	}
	if inherits {
		m.Ret = m.inherited.Ret
		if m.Kind != kindDef || !c.gemFile(m.File) || !namesStruct(m.Ret) && !m.inherited.openedRet {
			return
		}
	}
	nw := len(c.Warnings)
	var f *fctx
	var ts []Type
	run := func(drop bool) {
		f = c.newFctx(m.File, m.Owner, m)
		ts = nil
		c.walkReturns(f, drop, &ts)
	}
	err := catchCompileError(func() { run(false) })
	if err != nil && m.recursed {
		err = catchCompileError(func() { c.inferRecursive(m, run, &ts) })
	}
	if err != nil && m.Ret != nil { // the inherited return stands
		c.dropWarnings(nw)
		return
	}
	if err != nil {
		c.retFailed(m, nw, err)
		return
	}
	c.dropWarnings(nw) // emitMethod warns for real
	var ret Type = TNil{}
	if len(ts) == 0 && c.pruneGems && c.gemFile(m.File) && endsInRaise(m.Node.Body) {
		// a gem's abstract `def synchronize; raise NotImplementedError; end`: what overrides return, whose
		// inherited signature this is (decision 233)
		ret, m.retWhy = TAny{}, "abstract (raises)"
	}
	ret = c.joinBody(m, ts, ret)
	if m.Ret != nil {
		m.keepOwnRet(ts, ret, m.inherited != nil && m.inherited.openedRet)
		return
	}
	if isAny(ret) && m.retWhy == "" {
		f.noteUntypedRet(m)
	}
	if c.overriddenSelfRet(m, ret) {
		ret = TClass{C: m.Owner}
	}
	if c.solveSlot(m, ret, len(ts) == 0) {
		return
	}
	if m.openedRet = c.openRet(m, ret); m.openedRet {
		ret, m.retWhy = TAny{}, "an override answers another class than "+typeString(ret)
	}
	ret = hintOr(m, ret)
	ret = c.tentativeRet(m, ret)
	m.Ret = ret
}

// walkReturns generates f's method in a dry run, its output unused, for the types it returns.
func (c *Compiler) walkReturns(f *fctx, drop bool, ts *[]Type) {
	f.retVar = "ret_"
	f.ret = nil // inferRecursive's candidate types the recursive calls only: a return wider than it widens the join, not fails (decision 355)
	f.dropFailing = drop
	if c.unwindsReturn(f.m) {
		f.retTok = "rbRetTok_" // a block's return is a returned value too (decision 247)
	}
	f.retTypes = ts
	f.genBody(f.m.Node.Body, c.paramLocals(f.m), tail{kind: tailReturn, types: ts}, nil)
}

// openRet reports a gem method returning the class ret whose overrides, as the type graph has them, answer another.
func (c *Compiler) openRet(m *Method, ret Type) bool {
	if m == nil || c.infer == nil || classOf(stripOpt(ret)) == nil {
		return false
	}
	t, ok := c.infer.OverrideRets[walkKey(m)]
	if !namesStruct(ret) {
		return ok && c.holdsSubclass(c.rehome(t), classOf(stripOpt(ret)))
	}
	return ok && (isAny(t) || !fits(stripOpt(c.rehome(t)), stripOpt(ret)))
}

// holdsSubclass: t is, or may be, a program's subclass of the core class base, which a slot of base would drop: thor's
// Options#parse answers a HashWithIndifferentAccess where Arguments#parse answers a Hash (decision 665).
func (c *Compiler) holdsSubclass(t Type, base *Class) bool {
	if u, ok := stripOpt(t).(TUnion); ok {
		return slices.ContainsFunc(u.Members, func(m Type) bool { return c.holdsSubclass(m, base) })
	}
	k := classOf(stripOpt(t))
	return k != nil && k != base && heldAs(k, base)
}

// keepOwnRet: a gem override of an inferred class return answers that class unless its body is known not to: Sequel's
// Function#* returns a Function where NumericMethods' returns a NumericExpression.
func (m *Method) keepOwnRet(ts []Type, ret Type, open bool) {
	if !slices.ContainsFunc(ts, holdsAny) && (open && isAny(m.Ret) && namesStruct(ret) || !fits(ret, m.Ret)) {
		m.Ret, m.retWhy = ret, "own return: does not fit the inherited "+typeString(m.Ret)
	}
}

// noteUntypedRet says why m's body, just walked by f, is untyped.
func (f *fctx) noteUntypedRet(m *Method) {
	m.retWhy = "body's value is untyped"
	if b, ok := m.Node.Body.(*parser.StatementsNode); ok && f.c.env.why() && len(b.Body) > 0 {
		last := why{text: "?"}
		_ = catchCompileError(func() { last = f.untypedWhy(b.Body[len(b.Body)-1], 1) })
		m.retWhy += ": " + last.text
		m.retRoot = last.root
	}
}

// namesStruct reports a struct class's C or C?.
func namesStruct(t Type) bool {
	k := classOf(stripOpt(t))
	return t != nil && k != nil && k.isStruct() && !k.universal && k.metaOf == nil
}

// joinReturns joins a method's return types, starting from ret when there are none.
func (c *Compiler) joinReturns(m *Method, ts []Type, ret Type) Type {
	for i, t := range ts {
		if isVoid(t) {
			t = TNil{}
		}
		if i == 0 {
			ret = t
			continue
		}
		j, ok := joinRet(ret, t)
		if !ok && c.pruneGems && c.gemFile(m.File) { // a gem's method returning an Enumerator or self: untyped (decision 172)
			j, ok = TAny{}, true
			m.retWhy = "returns both " + typeString(ret) + " and " + typeString(t)
		}
		if !ok && m.Owner != nil && m.Owner.GoType != "" && (mentionsVar(ret) || mentionsVar(t)) { // a reopened core container's `r.nil? ? :none : r`: an element type variable has no union slot, so untyped (decision 568); a user generic class keeps the annotate error
			j, ok = TAny{}, true
		}
		if k := m.Owner; !ok && k != nil && !k.IsModule && !k.universal && len(k.TypeParams) == 0 { // `return to_enum(:each) unless block_given?` and self: self's class has a union slot, Self none (decision 637)
			env := map[string]Type{"Self": TClass{C: k}}
			if j, ok = join(subst(ret, env), subst(t, env)); ok && isAny(j) {
				ok = false
			}
		}
		if !ok && m.retTentative { // returns the join cannot unite (`{}` and a Hash[String, String]): the inherited return, as before decision 564
			ret = m.inheritedRet
			break
		}
		if !ok {
			c.errorf(m.File, m.Node, "method %s returns both %s and %s; annotate its return type (`# @rbs return: T`)", m.Name, ret, t)
		}
		ret = j
	}
	if !c.userFile(m.File) {
		return ret
	}
	return eraseUnknown(ret) // emptyRet's
}

// emptyRet is t, the type of the returned value n, its elements not known yet where n is a literal `[]` or `{}`: nothing
// else holds that container, so it takes the type of what the other paths return (joinRet). Not in a gem, whose returns
// of two container types are untyped (decision 172).
func (f *fctx) emptyRet(n parser.Node, t Type) Type {
	k, ok := t.(TClass)
	if !ok || n == nil || f.lenient() || !isEmptyBrackets(n) || !allAny(k.Args) {
		return t
	}
	return TClass{C: k.C, Args: slices.Repeat([]Type{tgUnknown}, len(k.Args))}
}

// joinRet is join for two returned values, where an emptyRet is the other's container (decision 629).
func joinRet(a, b Type) (Type, bool) {
	ka, ok1 := stripOpt(a).(TClass)
	kb, ok2 := stripOpt(b).(TClass)
	if !ok1 || !ok2 || ka.C != kb.C || len(ka.Args) == 0 || len(ka.Args) != len(kb.Args) {
		return join(a, b)
	}
	var j Type
	switch {
	case isUnknown(ka.Args[0]):
		j = kb
	case isUnknown(kb.Args[0]):
		j = ka
	default:
		return join(a, b)
	}
	if isOpt(a) || isOpt(b) {
		j = optOf(j)
	}
	return j, true
}

// retFailed answers inferRet for a body that did not compile, or re-panics its error.
func (c *Compiler) retFailed(m *Method, nw int, err *compileError) {
	switch {
	case m.retTentative: // a body that does not infer alone (recursion through a helper): the inherited return, as before (decision 564)
		c.dropWarnings(nw)
		m.Ret, m.ownRet = m.inheritedRet, false
	case m.voidRet != nil:
		c.dropWarnings(nw)
		c.widenVoid(m)
	case c.round: // a body its still-untyped parameters break returns untyped in the solving pass
		c.dropWarnings(nw)
		m.Ret, m.retWhy = c.awaited(pendRound), "body fails with its parameters untyped (inference round)"
	default:
		panic(*err)
	}
}

// inferRecursive: as spinel does, a recursive call's unknown value drops out of the first join, then the join is iterated to a fixpoint (decision 355).
func (c *Compiler) inferRecursive(m *Method, run func(drop bool), ts *[]Type) {
	run(true)
	untyped := func() {
		c.errorf(m.File, m.Node, "method %s is recursive and no path returns a typed value without recursing; annotate its return type (`# @rbs return: T`)", m.Name)
	}
	ret := joinReturns(nil, *ts)
	guess := ret == nil || isAny(ret)
	if guess { // what the type graph solved, else nil: no path returns at all, so there is no value to be wrong about
		ret = c.graphRet(m, ret)
		if ret == nil {
			untyped()
		}
	}
	var fresh []*Method
	for _, x := range c.inferredMethods() {
		if x != m && x.Ret == nil {
			fresh = append(fresh, x)
		}
	}
	defer func() { m.Ret = nil }()
	for range 4 {
		m.Ret = ret
		for _, x := range fresh { // a cycle's other methods typed themselves against the last candidate (a 3-cycle kept a stale nil)
			x.Ret = nil
		}
		err := catchCompileError(func() { run(false) })
		if err != nil && guess {
			untyped()
		}
		if err != nil {
			panic(*err)
		}
		next := joinReturns(ret, *ts)
		if typeString(next) == typeString(ret) {
			return
		}
		ret = next
	}
	c.errorf(m.File, m.Node, "method %s is recursive and its return type does not settle (last %s); annotate it (`# @rbs return: T`)", m.Name, ret)
}

// graphRet is the first candidate for a recursive method whose returns that do not recurse join to ret, nil or untyped:
// the type graph's answer, nil where no path returns without recursing, nothing (nil) where the graph has none.
func (c *Compiler) graphRet(m *Method, ret Type) Type {
	if !c.userFile(m.File) { // a gem's stays untyped
		return nil
	}
	if c.infer != nil {
		if t, ok := c.infer.Rets[walkKey(m)]; ok {
			return c.rehome(t)
		}
	}
	if ret == nil {
		return TNil{}
	}
	return nil
}

// joinReturns leaves out a type that does not join: inferRet's final join reports it.
func joinReturns(ret Type, ts []Type) Type {
	for _, t := range ts {
		if isVoid(t) {
			t = TNil{}
		}
		if ret == nil {
			ret = t
		} else if j, ok := joinRet(ret, t); ok {
			ret = j
		}
	}
	return ret
}

// protocolSig is the signature Ruby's hook protocol gives an unannotated respond_to_missing? or method_missing, by its
// parameter shape; "" for any other def.
func protocolSig(n *parser.DefNode) string {
	ps := n.Parameters
	if ps == nil || len(ps.Keywords) > 0 || ps.KeywordRest != nil || ps.Block != nil || len(ps.Posts) > 0 {
		return ""
	}
	switch {
	case n.Name == "respond_to_missing?" && len(ps.Requireds) == 2 && len(ps.Optionals) == 0 && ps.Rest == nil:
		return "(Symbol, bool) -> bool"
	case n.Name == "respond_to_missing?" && len(ps.Requireds) == 1 && len(ps.Optionals) == 1 && ps.Rest == nil:
		return "(Symbol, ?bool) -> bool"
	case n.Name == "method_missing" && len(ps.Requireds) == 1 && len(ps.Optionals) == 0 && ps.Rest != nil:
		return "(Symbol, *untyped) -> untyped"
	}
	return ""
}

// superPassesLocals: every super in body is a zsuper or passes only locals (each maybe splatted), so the parameters
// mean what the parent's do.
func superPassesLocals(body parser.Node) bool {
	return !anyNode(body, func(x parser.Node) bool {
		sup, ok := x.(*parser.SuperNode)
		if !ok {
			return false // a zsuper is a ForwardingSuperNode: every parameter passed on
		}
		if sup.Arguments == nil || len(sup.Arguments.Arguments) == 0 {
			return true // `super()`: the parent gets none of these parameters, so their types are this def's own (FormatterSet < Array's `initialize(options = {})`)
		}
		for _, a := range sup.Arguments.Arguments {
			if sp, ok := a.(*parser.SplatNode); ok {
				if sp.Expression == nil { // super(*)
					continue
				}
				a = sp.Expression
			}
			if _, ok := a.(*parser.LocalVariableReadNode); !ok {
				return true
			}
		}
		return false
	})
}

// testsTypedParam reports a parameter whose class m's body tests where parent gives it a type: m takes other classes too.
func (c *Compiler) testsTypedParam(m, parent *Method) bool {
	names, _, _ := c.defParams(m, m.Node.Parameters)
	for i, p := range parent.Params {
		if i < len(names) && !isAny(p.Type) && !p.Rest && !p.Keyword && !p.KwRest && typeTested(m.Node.Body, names[i]) {
			return true
		}
	}
	return false
}

// ancestorSig is the signature a sig file gives m's name on a superclass that does not define the method itself: an
// abstract declaration, as rubocop's Cop::Base documents `on_send(node)` and every cop defines it (decision 470).
// A superclass that defines the method is inheritSignature's case. Gem code only, and only a single overload that
// fits the def's parameters, as a method's own sig-file entry must (decision 427).
func (c *Compiler) ancestorSig(m *Method) *rbs.MethodType {
	if m.Owner == nil || m.Node == nil || m.File == nil || !c.gemFile(m.File) {
		return nil
	}
	for s := m.Owner.Super; s != nil; s = s.Super {
		if s.Methods[m.Name] != nil {
			return nil
		}
		if sd := c.sigMethod(s, m.Name); sd != nil {
			if len(sd.Overloads) == 1 && sigFitsDef(sd.Overloads[0], m.Node.Parameters) {
				return sd.Overloads[0]
			}
			return nil
		}
	}
	return nil
}

// inheritSignature copies the signature of the method m overrides, if any.
func (c *Compiler) inheritSignature(m *Method) bool { //nolint:cyclop,gocognit // each check is a reason not to inherit
	if m.Owner == nil {
		return false
	}
	e := c.sigParent(m)
	if e == nil {
		return false
	}
	c.resolveMethod(e.M)
	if m.Owner.hashBase { // `class Headers < Hash; def fetch_values(*a)`: Hash's (*K) is the embedded container's, whose keys are untyped
		env := maps.Clone(e.Env)
		if env == nil {
			env = map[string]Type{}
		}
		m.Owner.containerEnv(env)
		e = &entry{M: e.M, Owner: e.Owner, Env: env, Entry: e.Entry}
	}
	if !c.sameParamShape(m, e.M) { // `def initialize = super(4)`: its own parameters, typed as any def's (decision 146)
		return false
	}
	if m.Name == "initialize" && m.Node != nil && !superPassesLocals(m.Node.Body) {
		return false // `def initialize(executor) = super(Event.new(executor))`: same shape, other meaning (decision 286)
	}
	if m.Name == "initialize" && m.Node != nil && e.M.File != nil && e.M.File.isPrelude() && !containsSuper(m.Node.Body) {
		return false // rouge's ClosedState < StandardError, whose `initialize(state)` keeps the state and calls no super: its parameters are its own (decision 665)
	}
	if m.Name == "initialize" && m.Node != nil && c.gemFile(m.File) && c.testsTypedParam(m, e.M) {
		return false // Sequel::NoMatchingRow's `initialize(msg = nil)`, given the Dataset or a message, over Exception's String?
	}
	if m.Name == "initialize" && m.Node != nil && c.strLooseOn && !m.File.isPrelude() && !c.gemFile(m.File) && e.M.File != nil && e.M.File.isPrelude() {
		return false // Exception's String? would copy the mutable String its caller holds untyped (decision 619)
	}
	if e.M.Block != nil && m.Node != nil && !e.M.Block.Rest {
		if n, ok := yieldArity(m.Node.Body); ok && n != len(e.M.Block.Params) {
			return false // Matrix#each_with_index yields e, row, col over Enumerable's (E, Integer): its own block (decision 412)
		}
	}
	m.inherited = e.M
	m.TypeParams = e.M.TypeParams
	for _, p := range e.M.Params {
		m.Params = append(m.Params, Param{Name: p.Name, Type: c.hookParam(m, subst(p.Type, e.Env)), Default: p.Default, Rest: p.Rest, Keyword: p.Keyword, KwRest: p.KwRest, Post: p.Post, Want: subst(p.Want, e.Env), Pending: p.Pending})
	}
	if m.Node != nil && m.Node.Parameters != nil {
		// its own defaults, not the parent's: rubocop-ast's `updated(type = nil, children = nil, properties = {})` over
		// AST::Node's `properties=nil` reads `properties[:location]` (decision 444)
		var own []parser.Node
		for range m.Node.Parameters.Requireds {
			own = append(own, nil)
		}
		for _, o := range m.Node.Parameters.Optionals {
			if op, ok := o.(*parser.OptionalParameterNode); ok {
				own = append(own, op.Value)
			} else {
				own = append(own, nil)
			}
		}
		i := 0
		for k := range m.Params {
			if p := &m.Params[k]; !p.Rest && !p.Keyword && !p.KwRest {
				if i < len(own) && own[i] != nil && p.Default != nil {
					p.Default = own[i]
				}
				i++
			}
		}
	}
	if e.M.Block != nil && !c.ignoresOwnBlock(m) {
		// all of the parent's block: a dropped Rest made concurrent-ruby's ThenPromise#initialize take one value of the
		// (*untyped) block its parent takes, losing then_on's other arguments (decision 256)
		b := *e.M.Block
		b.Params, b.Ret = substAll(e.M.Block.Params, e.Env), subst(e.M.Block.Ret, e.Env)
		if b.Self != nil {
			b.Self = subst(b.Self, e.Env)
		}
		m.Block = &b
	}
	c.inheritRet(m, e)
	// decision 4 holds for the override's own body: a rescue around yield makes it a closure
	m.Iterator = e.M.Iterator && (m.Kind != kindDef || !containsRescueClause(m.Node.Body) && !passesBlockUp(m.Node.Body))
	if !m.inferRet { // over a core or gem method
		c.openIfRead(m)
	}
	c.bindParamNames(m)
	return true
}

// hookParam is inherited parameter type t for a method boot's define_method made: a class the `inherited` hook rebuilt
// for m's own class is that one. The block given to App.route takes an App::RodaRequest, with the methods App's plugins
// added to it, where the method it overrides says Roda::RodaRequest (decision 612).
func (c *Compiler) hookParam(m *Method, t Type) Type {
	if !m.bootMade {
		return t
	}
	return c.hookClassFor(m.Owner, t)
}

// hookClassFor is the class the `inherited` hook built for owner from t, t itself when it built none.
func (c *Compiler) hookClassFor(owner *Class, t Type) Type {
	tc, ok := t.(TClass)
	if !ok {
		return t
	}
	k := c.classes[owner.RubyName+"::"+tc.C.RubyName[strings.LastIndexByte(tc.C.RubyName, ':')+1:]]
	if k == nil || !k.hookBuilt || !k.isSubclassOf(tc.C) {
		return t
	}
	return TClass{C: k}
}

// inheritRet gives m its parent's return, or leaves a def's to inferRet: the inherited return stands only if the
// body's returns fit it (decision 564).
func (c *Compiler) inheritRet(m *Method, e *entry) {
	if m.Name == "initialize" && e.M.valueGen { // a Struct's own `super; freeze`: new answers the object, whatever this one's last value is
		m.Ret, m.inferRet = TVoid{}, false
		return
	}
	r := subst(e.M.Ret, e.Env)
	if c.looseShown(m) { // a String would be a copy of the mutable String its body may answer
		m.Ret = TAny{}
		return
	}
	if r != nil && !isAny(r) && !isVoid(r) && m.Kind == kindDef && m.Node != nil && !e.M.inferRet && (!c.gemFile(m.File) || makesContainer(m, r)) && c.inheritsRet(m) {
		m.inheritedRet, m.retTentative, m.inferRet = r, true, true
		return
	}
	m.Ret = r
	m.inferRet = e.M.inferRet // the parent's inferred type, once it has one (inferRet)
}

// sigRet is m's return when a signature fixes it: its own, or an override's inherited one that its body has not
// (yet) been found to leave (decision 564), so the type graph reads it as it did when the return was inherited.
func sigRet(m *Method) (Type, bool) {
	if m.retTentative && !m.ownRet {
		return m.inheritedRet, true
	}
	return m.Ret, !m.inferRet && m.Ret != nil
}

// tentativeRet is the return of a def whose inherited return is tentative: the inherited one when the body's join
// fits it, else the join (relinkOverrides then gives it its own Go name).
func (c *Compiler) tentativeRet(m *Method, ret Type) Type {
	if m.voidRet != nil { // decision 630
		m.ownRet = m.inherited != nil && !isNil(ret)
		return ret
	}
	if !m.retTentative {
		return ret
	}
	toFloat := isClass(ret, "Integer") && isClass(stripOpt(m.inheritedRet), "Float") // a literal converts, as it did when the return was inherited
	m.ownRet = !toFloat && !fits(ret, m.inheritedRet) || keepsSubclass(ret, m.inheritedRet) || isSelfVar(m.inheritedRet) && !isSelfVar(ret) && classOf(ret) != m.Owner
	if !m.ownRet {
		return m.inheritedRet
	}
	m.retWhy = "own return: does not fit the inherited " + typeString(m.inheritedRet) + " (decision 564)"
	return ret
}

// onlyAnswersSelf is a def whose last statement is self and which returns nothing else early.
func onlyAnswersSelf(def *parser.DefNode) bool {
	body, ok := def.Body.(*parser.StatementsNode)
	if !ok || len(body.Body) == 0 {
		return false
	}
	if _, self := body.Body[len(body.Body)-1].(*parser.SelfNode); !self {
		return false
	}
	return !anyNode(body, func(n parser.Node) bool { _, ret := n.(*parser.ReturnNode); return ret })
}

// makesContainer is an override in a container's subclass (or its class method) of a method answering that container:
// `def self.[](*args) = new.merge!(...)` of a Hash subclass answers its own class, not Hash.[]'s Hash (decision 606).
func makesContainer(m *Method, r Type) bool {
	cls := m.Owner
	if cls != nil && cls.metaOf != nil {
		cls = cls.metaOf
	}
	if isSelfVar(r) { // Hash#to_hash answers self, and thor's to_hash of its own Hash a plain one (decision 665)
		return cls != nil && cls == m.Owner && cls.copiesContainer()
	}
	rc, ok := r.(TClass)
	return ok && cls != nil && cls.copiesContainer() && !rc.C.family && cls.isSubclassOf(rc.C)
}

// keepsSubclass: ret is a container's subclass where the inherited return is the container, whose slot would drop it.
func keepsSubclass(ret, inherited Type) bool {
	rc, ok := ret.(TClass)
	ic, isClass := inherited.(TClass)
	return ok && isClass && rc.C != ic.C && rc.C.copiesContainer() && !ic.C.family && rc.C.isSubclassOf(ic.C)
}

// yieldArity is how many values every yield in body passes (not counting a nested def's), false when there is none,
// they disagree, or one splats.
func yieldArity(body parser.Node) (int, bool) {
	n, found, ok := 0, false, true
	walkNode(body, func(x parser.Node) (bool, bool) {
		switch y := x.(type) {
		case *parser.DefNode, *parser.ClassNode, *parser.ModuleNode, *parser.SingletonClassNode:
			return false, false
		case *parser.YieldNode:
			k := 0
			if y.Arguments != nil {
				for _, a := range y.Arguments.Arguments {
					if isSplat(a) {
						ok = false
					}
				}
				k = len(y.Arguments.Arguments)
			}
			if found && k != n {
				ok = false
			}
			n, found = k, true
		}
		return false, true
	})
	return n, found && ok
}

// ignoresOwnBlock: a gem override whose body never yields, asks block_given?, names its block, or reaches a super that
// passes it on (a zsuper, or super without a block of its own) takes none, though its parent does: liquid's
// Document#parse calls `super do |tag, params| ... end` over BlockBody#parse's yield (decision 331). In user code a
// block-taking override keeps its parent's signature (it is an error otherwise).
func (c *Compiler) ignoresOwnBlock(m *Method) bool {
	if m.Kind != kindDef || m.Node == nil || m.Node.Body == nil || m.BlockParam != "" || m.File == nil || !c.gemFile(m.File) {
		return false
	}
	return !anyNode(m.Node.Body, func(x parser.Node) bool {
		switch x := x.(type) {
		case *parser.YieldNode, *parser.BlockArgumentNode:
			return true
		case *parser.ForwardingSuperNode: // `super do ... end`, no parentheses: a block of its own, else the method's
			return x.Block == nil
		case *parser.SuperNode:
			return x.Block == nil
		case *parser.CallNode:
			return x.Receiver == nil && (x.Name == "block_given?" || x.Name == "iterator?")
		}
		return false
	})
}

// isIterator decides whether a block-taking method compiles to a Go
// iterator (its block call sites become `for range` loops) or takes the
// block as a closure. Iterators: the block and the method both return
// nothing, the block is only ever yielded to (a %x{} leaf must build an
// iterator itself; one that stores or calls `blk` takes a closure), and
// nothing rescues around the yield, since Go forbids a range function from
// recovering a panic raised in the loop body.
func (c *Compiler) isIterator(m *Method, bs *BlockSig) bool {
	if !isVoid(bs.Ret) || m.sig.Block.Optional || len(bs.Params) > 2 || bs.Rest || bs.Self != nil {
		return false // a range func yields at most two values, none variadic; other blocks are closures
	}
	if _, ok := m.Ret.(TVoid); !ok && m.Ret != nil && !isNil(m.Ret) {
		return false
	}
	if m.Ret == nil && c.gemFile(m.File) && endsInValue(m.Node) {
		return false
	}
	if m.Kind == kindPrimitive {
		x := m.Node.Body.(*parser.StatementsNode).Body[0].(*parser.XStringNode)
		return strings.Contains(x.Unescaped.Value, "func(yield ")
	}
	// a super that hands the block on needs one to hand: an iterator has only a yield (decision 663)
	if e := c.forwardParent(m); e != nil && e.M.Block != nil && m.Kind == kindDef && passesBlockUp(m.Node.Body) {
		return false
	}
	return m.Kind != kindDef || !containsRescueClause(m.Node.Body) && (!c.gemFile(m.File) || !keepsBlock(m))
}

// keepsBlock reports a def that uses its &block as a value (`HOOKS << block`), not only by calling it or passing it on:
// a Go iterator has no block to keep (decision 648).
func keepsBlock(m *Method) bool {
	if m.Node == nil || m.Node.Body == nil || m.Node.Parameters == nil || m.Node.Parameters.Block == nil {
		return false
	}
	blk := amperParam(m.Node.Parameters).Name // m.BlockParam is bound later
	if blk == nil {
		return false
	}
	passed := map[parser.Node]bool{}
	return anyNode(m.Node.Body, func(n parser.Node) bool {
		switch n := n.(type) {
		case *parser.CallNode:
			if n.Name == "call" || n.Name == "nil?" {
				passed[n.Receiver] = true
			}
		case *parser.BlockArgumentNode:
			passed[n.Expression] = true
		case *parser.LocalVariableReadNode:
			return n.Name == *blk && !passed[n]
		}
		return false
	})
}

// storedBlock is the &block of a def that keeps it, as an unannotated def's is: any arguments, optional, typed from the
// calls of the Proc it becomes (decisions 183, 307).
func storedBlock(m *Method) *BlockSig {
	return &BlockSig{Params: []Type{TAny{}}, Rest: true, Ret: TAny{}, Optional: true, Untyped: true, Src: blockSrcAt(m.File, m.Node.Parameters.Block.GetLocation().StartOffset)}
}

// endsInValue reports a def whose last expression reads a variable or is a container or String literal, in any branch of
// an if: redis-client's build_transaction yields its transaction and then returns it, and its pipelined answers `[]` or
// the results, so callers want that value, which a Go iterator has no place for.
func endsInValue(d *parser.DefNode) bool {
	return d != nil && tailIsValue(d.Body)
}

func tailIsValue(n parser.Node) bool {
	switch n := n.(type) {
	case *parser.StatementsNode:
		return n != nil && len(n.Body) > 0 && tailIsValue(n.Body[len(n.Body)-1])
	case *parser.IfNode:
		return tailIsValue(n.Statements) || tailIsValue(n.Subsequent)
	case *parser.UnlessNode:
		return tailIsValue(n.Statements) || tailIsValue(n.ElseClause)
	case *parser.ElseNode:
		return n != nil && tailIsValue(n.Statements)
	case *parser.LocalVariableReadNode, *parser.InstanceVariableReadNode, *parser.ArrayNode, *parser.HashNode, *parser.StringNode, *parser.InterpolatedStringNode:
		return true
	}
	return false
}

// containsNestedYield reports a yield inside a block or lambda in n (not in a nested def).
func containsNestedYield(n parser.Node, inBlock bool) bool {
	switch n.(type) {
	case nil:
		return false
	case *parser.YieldNode:
		return inBlock
	case *parser.DefNode:
		return false
	case *parser.BlockNode, *parser.LambdaNode:
		inBlock = true
	}
	for _, ch := range n.CompactChildNodes() {
		if containsNestedYield(ch, inBlock) {
			return true
		}
	}
	return false
}

// overridesIterator reports whether m takes its block as a closure yet
// overrides an iterator, e.g. an `each` that rescues around yield under
// Enumerable's. Callers of the iterator (Enumerable's bodies, through its
// constraint) keep its Go name, now an iter.Seq adapter over the closure.
func (c *Compiler) overridesIterator(m *Method) bool {
	if m.Owner == nil || m.Block == nil || m.Iterator || !isVoid(m.Block.Ret) {
		return false
	}
	e := c.inheritedSig(m)
	if e == nil || e.M.Block == nil || len(e.M.Block.Params) != len(m.Block.Params) { // another block shape is another method, not the iterator's slot (decision 412)
		return false
	}
	return e.M.Iterator || c.overridesIterator(e.M)
}

// forwardParent is inheritedSig for a method that may be a top-level def.
func (c *Compiler) forwardParent(m *Method) *entry {
	if m.Owner == nil {
		return nil
	}
	return c.inheritedSig(m)
}

// sigParent is the method whose signature an unannotated m takes, if any: inheritedSig's, but a user def named like a
// Kernel function (`def self.rand(n) = :sub`) keeps its own (decision 571).
func (c *Compiler) sigParent(m *Method) *entry {
	e := c.inheritedSig(m)
	if e != nil && c.kernelFnShadow(m, e.M) {
		return nil
	}
	return e
}

// inheritedSig finds the method an unannotated def overrides: a superclass's own def before an included module's
// (regexp_parser's Subexpression#to_h refines Base#to_h, not Enumerable#to_h, whose untyped Hash would widen it;
// the module's slot gets its adapter, decision 206).
func (c *Compiler) inheritedSig(m *Method) *entry {
	cls := m.Owner
	if cls.Super != nil && m.superTarget == nil && m.structDef == nil {
		if e := cls.Super.lookup(m.Name); e != nil && !e.Owner.IsModule {
			return e
		}
	}
	for i := len(cls.Includes) - 1; i >= 0; i-- {
		inc := cls.Includes[i]
		if inc.Mod == nil {
			continue
		}
		if e := inc.Mod.lookup(m.Name); e != nil {
			env := map[string]Type{}
			for j, p := range inc.Mod.TypeParams {
				env[p] = inc.Args[j]
			}
			return &entry{M: e.M, Owner: e.Owner, Env: composeEnv(e.Env, env), Entry: cls}
		}
	}
	if g := m.superTarget; g != nil { // a prepended copy: super is the method it replaced (decision 199)
		return &entry{M: g, Owner: cls, Env: map[string]Type{}, Entry: cls}
	}
	if g := m.structDef; g != nil {
		return &entry{M: g, Owner: cls, Env: map[string]Type{}, Entry: cls}
	}
	if cls.Super != nil {
		return cls.Super.lookup(m.Name)
	}
	return nil
}

// bindParamNames matches RBS positional params to the def's parameter
// names and records literal defaults.
func (c *Compiler) bindParamNames(m *Method) {
	if m.Node == nil {
		return
	}
	names, defaults, rest := c.defParams(m, m.Node.Parameters)
	c.bindKeywords(m)
	nPos := 0
	for i := range m.Params {
		if m.Params[i].Keyword {
			continue
		}
		if m.Params[i].Rest {
			if rest == "" {
				c.errorf(m.File, m.Node, "signature has a rest param but def does not")
			}
			m.Params[i].Name = rest
			continue
		}
		if nPos >= len(names) {
			c.errorf(m.File, m.Node, "signature has %d positional params but def has %d", len(m.Params), len(names))
		}
		m.Params[i].Name = names[nPos]
		m.Params[i].Default = defaults[nPos]
		m.Params[i].Post = m.Node.Parameters != nil && nPos >= len(m.Node.Parameters.Requireds)+len(m.Node.Parameters.Optionals)
		nPos++
	}
	if nPos != len(names) {
		c.errorf(m.File, m.Node, "signature has %d positional params but def has %d", nPos, len(names))
	}
	if len(m.Params) > 0 {
		c.checkKeywordSig(m)
	}
	if rest != "" {
		found := false
		for _, p := range m.Params {
			found = found || p.Rest
		}
		if !found {
			c.errorf(m.File, m.Node, "def has a rest param but signature does not")
		}
	}
}

// bindKeywords matches the signature's keywords to the def's by name and takes their defaults.
func (c *Compiler) bindKeywords(m *Method) {
	ks := c.defKeywords(m, m.Node.Parameters)
	byName := map[string]defKeyword{}
	for _, k := range ks {
		byName[k.name] = k
	}
	seen := 0
	for i := range m.Params {
		p := &m.Params[i]
		if !p.Keyword {
			continue
		}
		if p.KwRest {
			var r *defKeyword
			for j := range ks {
				if ks[j].rest {
					r = &ks[j]
				}
			}
			if r == nil {
				c.errorf(m.File, m.Node, "signature has **%s but def has no ** parameter", p.Type)
			}
			p.Name = r.name
			seen++
			continue
		}
		k, ok := byName[p.Name]
		if !ok || k.rest {
			c.errorf(m.File, m.Node, "signature has keyword %s: but def does not", p.Name)
		}
		p.Default = k.def
		seen++
	}
	if seen != len(ks) {
		c.errorf(m.File, m.Node, "def has %d keyword parameters but its signature has %d: write them as `name: T` (`?name: T` with a default, `**T` for **opts)", len(ks), seen)
	}
}

// checkKeywordSig: an optional keyword in the signature (`?b:`) must have a default in the def, and a required one none.
func (c *Compiler) checkKeywordSig(m *Method) {
	if m.sig == nil {
		return
	}
	for _, sp := range m.sig.Params {
		if sp.Kind != rbs.ParamKeyword {
			continue
		}
		for _, p := range m.Params {
			if p.Keyword && !p.KwRest && p.Name == sp.Name && sp.Optional != (p.Default != nil) {
				c.errorf(m.File, m.Node, "keyword %s: is optional in only one of the signature and the def", p.Name)
			}
		}
	}
}

// typeAbstracts gives a gem's inferred method whose body only raises (`def x = raise NotImplementedError`, the
// abstract-method idiom) its overriders' joined return type: it never returns, so the slot is theirs.
func (c *Compiler) typeAbstracts() {
	for _, k := range c.classList {
		for _, m := range k.MethodList {
			if !m.inferRet || m.slotOwn != nil || m.Kind != kindDef || !c.gemFile(m.File) || !onlyRaises(m.Node) && !onlyLiteral(m.Node) && !c.nilHook(m) {
				continue
			}
			if m.seqAdapter && c.untypeEach(m) {
				continue
			}
			ret := c.literalType(m.Node) // the parent's own answer (nil, or `def arity = 1`'s Integer) stays one
			if ret == nil && !onlyRaises(m.Node) {
				ret = TNil{}
			}
			for _, cls := range c.classList {
				if cls == k || !cls.isSubclassOf(k) && !slices.Contains(cls.ancestors(), k) {
					continue
				}
				e := cls.lookup(m.Name)
				if e == nil || e.M == m || e.M.Ret == nil {
					continue
				}
				if ret == nil {
					ret = e.M.Ret
				} else if j, ok := join(ret, e.M.Ret); ok {
					ret = j
				} else {
					ret = TAny{}
				}
			}
			if ret != nil {
				m.Ret = ret
			}
		}
	}
}

// untypeEach makes the return of m, an abstract `each(uri = nil, &block)` of an Enumerable, untyped with its overrides':
// each has a form that is an iterator, and the one taking a block has one Go name in every class, which no adapter splits
// (http-cookie's AbstractStore, whose stores answer self; decision 665).
func (c *Compiler) untypeEach(m *Method) bool {
	defs := c.slotDefs(m)
	if slices.ContainsFunc(defs, func(d *Method) bool { return !d.inferRet || !d.seqAdapter || !c.gemFile(d.File) }) {
		return false
	}
	for _, d := range defs {
		d.Ret, d.retWhy = TAny{}, "each of an abstract Enumerable"
	}
	return true
}

// nilHook reports a gem's inferred method that answers nil by more than a literal (chronic's `def this(pointer) =
// (raise "..." unless @now)`) and whose name something calls for its value: its overrides answer for themselves.
func (c *Compiler) nilHook(m *Method) bool {
	return m != nil && m.inferRet && m.Kind == kindDef && m.Node != nil && c.gemFile(m.File) && isNil(m.Ret) && c.overrideRead(slotName(m))
}

// onlyLiteral reports a def whose body is empty or one literal: a placeholder its overrides fill with other kinds
// (rubocop-ast's `def receiver; nil; end`, and NodePattern::Node's `def arity = 1` under Rest's `0..Float::INFINITY`).
func onlyLiteral(d *parser.DefNode) bool {
	return onlyNil(d) || isLiteral(soleStmt(d.Body))
}

// literalType is the type of a placeholder def's one literal (onlyLiteral): TNil for nil or an empty body.
func (c *Compiler) literalType(d *parser.DefNode) Type {
	switch soleStmt(d.Body).(type) {
	case *parser.IntegerNode:
		return TClass{C: c.classes["Integer"]}
	case *parser.FloatNode:
		return TClass{C: c.classes["Float"]}
	case *parser.TrueNode, *parser.FalseNode:
		return TClass{C: c.classes["Boolean"]}
	case *parser.SymbolNode:
		return TClass{C: c.classes["Symbol"]}
	case *parser.StringNode:
		return TClass{C: c.classes["String"]}
	}
	return TNil{}
}

// onlyNil reports a def whose body is empty or one `nil`: a placeholder its overrides fill (rubocop-ast's `def receiver; nil; end`).
func onlyNil(d *parser.DefNode) bool {
	if d == nil || d.Body == nil {
		return d != nil
	}
	_, isNil := soleStmt(d.Body).(*parser.NilNode)
	return isNil
}

// onlyRaises reports a def whose body is one raise.
func onlyRaises(d *parser.DefNode) bool {
	if d == nil || d.Body == nil {
		return false
	}
	call, ok := soleStmt(d.Body).(*parser.CallNode)
	return ok && call.Receiver == nil && (call.Name == "raise" || call.Name == "fail")
}

// endsInRaise: body's last statement is a raise (an abstract method's whole body).
func endsInRaise(body parser.Node) bool {
	st, ok := body.(*parser.StatementsNode)
	if !ok || len(st.Body) == 0 {
		return false
	}
	c, ok := st.Body[len(st.Body)-1].(*parser.CallNode)
	return ok && c.Receiver == nil && (c.Name == "raise" || c.Name == "fail")
}

// retUnionOf is a gem generic method's declared union return when it resolved to untyped (decision 321), else nil.
func (c *Compiler) retUnionOf(m *Method, sc typeScope) Type {
	u, ok := m.sig.Return.(rbs.Union)
	if !ok || !isAny(m.Ret) || len(m.TypeParams) == 0 || !c.gemFile(m.File) {
		return nil
	}
	return c.varUnion(u, sc, m.TypeParams)
}

// varUnion resolves a gem sig's union return whose members include the method's own type variables (Sorbet's
// `T.any(T.type_parameter(:U), String)`): the union as declared, for dropUnboundVars at each call (decision 321).
// nil when a member is anything else resolveUnion would refuse.
func (c *Compiler) varUnion(u rbs.Union, sc typeScope, params []string) Type {
	ms := make([]Type, 0, len(u.Elems))
	vars := 0
	for _, e := range u.Elems {
		t := c.resolveType(e, sc)
		switch m := stripOpt(t).(type) {
		case TVar:
			if !slices.Contains(params, m.Name) {
				return nil
			}
			vars++
		case TClass, TTuple, TFunc, TNil:
		default:
			return nil
		}
		if isAny(t) {
			return nil
		}
		ms = append(ms, t)
	}
	if vars == 0 || vars == len(ms) {
		return nil
	}
	return TUnion{Members: ms}
}

// protoOptShape reports a program's to_s or inspect that takes only optional parameters (the ast gem's
// `inspect(indent = 0)`, `alias to_s to_sexp`): the runtime's string conversion asserts a method of no arguments, so
// the class answers that through an adapter and its own method fills its defaults itself (decision 444).
func protoOptShape(m *Method) bool {
	if m.Name != "to_s" && m.Name != "inspect" || m.File == nil || m.File.isPrelude() || len(m.Params) == 0 || m.Block != nil || m.generic() {
		return false
	}
	return !slices.ContainsFunc(m.Params, func(p Param) bool { return p.Default == nil && !p.Rest && !p.KwRest })
}

// genericCandidates are the user parameters whose calls disagree after inference (decision 503): typed as a union, or
// with the union that broke their method's body. Only under RUGAROO_INFER_GENERIC.
func genericCandidates(opts *options) map[pendingKey]bool {
	if !opts.env.InferGeneric || opts.infer == nil {
		return nil
	}
	out := map[pendingKey]bool{}
	for k, t := range opts.infer.Types {
		if isUnion(t) || opts.infer.NoUnion[k] {
			out[k] = true
		}
	}
	for k := range opts.infer.NoUnion {
		out[k] = true
	}
	return out
}

// classNames is every class's Ruby name, so a type parameter's name names none.
func (c *Compiler) classNames() []string {
	out := make([]string, 0, len(c.classList))
	for _, cls := range c.classList {
		out = append(out, cls.RubyName)
	}
	return out
}

// genericParams are the type parameters decision 503 gives m's positional parameters, by name, and their list in order.
func (c *Compiler) genericParams(m *Method, names []string) (map[string][]string, []string) {
	if len(c.generic) == 0 || c.gemFile(m.File) {
		return nil, nil
	}
	out := map[string][]string{}
	var tps []string
	for _, name := range names {
		if !c.generic[paramKey(m, name)] {
			continue
		}
		tv := "T" + strconv.Itoa(len(tps))
		for slices.Contains(c.classNames(), tv) {
			tv += "_"
		}
		out[name] = []string{tv}
		tps = append(tps, tv)
	}
	return out, tps
}

// typeParamList is an RBS method type's `[A, B] ` prefix; "" for none.
func typeParamList(tps []string) string {
	if len(tps) == 0 {
		return ""
	}
	return "[" + strings.Join(tps, ", ") + "] "
}
