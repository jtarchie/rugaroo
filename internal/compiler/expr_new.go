package compiler

import (
	"go/ast"
	"go/token"
	"maps"
	"slices"
	"strconv"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// genAnonClass is a Class.new/Module.new literal: the class declared for it
// (decision 145). An unnamed Class.new runs Super.inherited each time it is
// evaluated, as MRI's; a named one's hook runs where its constant is
// assigned (collectNamedAnon).
func (f *fctx) genAnonClass(n *parser.CallNode, cls *Class, expected Type) expr {
	if cls.isPerRun {
		return f.genPerRunClass(n, cls)
	}
	if f.c.unnamedAnon[n] {
		if h := f.c.hookCall(classHook{name: "inherited", cls: cls, node: n}); h != nil {
			f.genStmt(h, tail{})
		}
	}
	return f.genExpr(&parser.ConstantReadNode{Name: cls.RubyName, Location: n.Location}, expected)
}

// useGenNew is true when `Foo.new` is the direct Go constructor (genNew)
// rather than a call to a class method: no metaclass, a synthesized new the
// call's arity does not overload, a bare Hash.new (its args/block go to
// Hash.self.new / __new_block, decision 5), or a bare generic `.new`.
func (f *fctx) useGenNew(cls *Class, n *parser.CallNode) bool {
	if n.Name != "new" {
		return false
	}
	if cls.hashBase {
		return true // the generated NewX builds the embedded Hash or Array; genNew runs the subclass's own initialize on it
	}
	if cls.meta == nil {
		return true
	}
	if isSynthNew(cls.meta.lookup("new")) && !f.newOverloaded(cls, n) {
		return true
	}
	if sce := f.c.classes["SystemCallError"]; sce != nil && cls.isSubclassOf(sce) && !f.f.isPrelude() && (cls == sce && n.Block == nil && len(callArgs(n)) > 0 || cls != sce && len(callArgs(n)) <= 2) {
		return true // sysErrorArgs' and sysErrorNew's, not the class object's new
	}
	if cls == f.c.classes["Hash"] && n.Arguments == nil && n.Block == nil {
		return true
	}
	if len(cls.TypeParams) > 0 && n.Arguments == nil && (n.Block == nil || cls.meta.lookup("new") == nil) {
		return true
	}
	return false
}

// newOverloaded is true when initialize cannot take the call's argument count
// and the class defines decision 12's `self.__new_<count>` (TCPServer.new(port)).
func (f *fctx) newOverloaded(cls *Class, n *parser.CallNode) bool {
	args := callArgs(n)
	if cls.meta == nil || cls.meta.lookup("__new_"+strconv.Itoa(len(args))) == nil {
		return false
	}
	init := cls.lookup("initialize")
	if init == nil {
		return true
	}
	rest := slices.ContainsFunc(init.M.Params, func(p Param) bool { return p.Rest })
	return len(args) < requiredArgs(init.M) || !rest && len(args) > len(init.M.Params)
}

// newInit is the initialize `cls.new` runs, nil for a family's when only its container has one: the constructor builds
// the empty container.
func (f *fctx) newInit(n parser.Node, cls *Class, given int) *entry {
	init := cls.lookup("initialize")
	if init == nil || !cls.family || !cls.containerOwned(init.Owner) {
		return init
	}
	if given > 0 {
		f.errorf(n, "%s.new with arguments is not supported", cls.Name)
	}
	return nil
}

func (f *fctx) checkPrivateNew(n parser.Node, cls *Class) {
	if c, ok := n.(*parser.CallNode); ok && c.Receiver != nil && !f.insideClass(cls) {
		for k := cls; k != nil; k = k.Super {
			if k.privateNew {
				f.errorf(n, "private method 'new' called for class %s", cls.RubyName)
			}
		}
	}
}

// refuseProcSubclass: a Proc is a Go func, which a struct cannot be, so is_a?(Proc) and call would miss it (decision 632).
func (f *fctx) refuseProcSubclass(n parser.Node, cls *Class) {
	if proc := f.c.classes["Proc"]; cls != proc && cls.isSubclassOf(proc) {
		f.errorf(n, "%s.new is not supported: a subclass of Proc has no Go func to call", cls.RubyName)
	}
}

func (f *fctx) genNew(n parser.Node, cls *Class, args []parser.Node, exprs []expr, expected Type, block parser.Node) expr {
	if err, bad := f.c.badClasses[cls]; bad {
		panic(err)
	}
	f.checkPrivateNew(n, cls)
	f.refuseProcSubclass(n, cls)
	if e, ok := f.sysErrorNew(n, cls, args, exprs, block); ok {
		return e
	}
	if a, ok := f.sysErrorArgs(n, cls, args, exprs, block); ok {
		args = a
	}
	switch {
	case cls.IsModule:
		f.errorf(n, "cannot instantiate module %s", cls.Name)
	case cls.universal:
		f.errorf(n, "%s.new is not supported", cls.Name)
	case cls.GoType != "":
		return f.genGoTypeNew(n, cls, args, exprs, expected, block)
	}
	if exprs == nil {
		e, own, twin := f.memberNew(n, cls, args, expected)
		if twin {
			return e
		}
		args = own
	}
	if cls.coreBuilt() && len(exprs) == 0 {
		return f.genCoreBuilt(n, cls, args, block)
	}
	init := f.newInit(n, cls, len(args)+len(exprs))
	if len(exprs) == 0 && cls.family && (init == nil || cls.containerOwned(init.Owner)) && f.containerFamilyNew(cls, args, block) {
		return f.genContainerBuilt(n, cls, args, block)
	}
	if cls.isTemplate() {
		if inst := f.newInstance(n, cls, init, args, exprs, expected); inst != nil {
			return f.genNew(n, inst, args, exprs, expected, block)
		}
		if et, ok := expected.(TClass); ok && et.C == cls { // an open X.new in pass 1, or an instance the restart will have
			return expr{x: leaf("nil"), typ: et}
		}
	}
	var codes []ast.Expr
	if init != nil {
		env := map[string]Type{}
		for k, v := range init.Env {
			env[k] = v
		}
		env["Self"] = TClass{C: cls}
		var restIdx int
		codes, restIdx = f.genArgs(n, init.M, env, args, exprs)
		if init.M.Block != nil {
			blkCode := goExpr("nil")
			switch {
			case block != nil:
				f.inferYielder(n, init.M, env, block)
				blkCode = f.genClosure(n, block, init.M.Block, env)
				if f.c.asksOwnBlock(init.M) {
					blkCode = f.informedBlock(block, blkCode)
				}
			case !init.M.Block.Optional:
				f.errorf(n, "%s.new requires a block", cls.RubyName)
			}
			if restIdx >= 0 { // Go's variadic rest is last: the block goes before it (`X.new(a, *rest, &block)`)
				codes = slices.Insert(codes, restIdx, blkCode)
			} else {
				codes = append(codes, blkCode)
			}
		}
	} else if len(args) > 0 || len(exprs) > 0 {
		f.errorf(n, "%s.new takes no arguments", cls.Name)
	}
	return expr{x: callOf(goExpr(cls.ctorName()), codes...), typ: TClass{C: cls}, ctor: true}
}

// memberNew maps the arguments of a Struct's or Data's `new`: keywords to the generated initialize's positions, and
// positions to the names a Data class's own keyword initialize takes. twin: a splat, which a generated class method maps
// at run time (`**h` __kw_new, decision 549; `*a` __pos_new).
func (f *fctx) memberNew(n parser.Node, cls *Class, args []parser.Node, expected Type) (e expr, own []parser.Node, twin bool) {
	vr := cls.valueRoot()
	if vr == nil {
		return expr{}, args, false
	}
	call := func(name string) (expr, []parser.Node, bool) {
		loc := n.GetLocation()
		return f.genExpr(&parser.CallNode{Location: loc, Receiver: &parser.ConstantReadNode{Name: cls.RubyName, Location: loc}, Name: name, Arguments: &parser.ArgumentsNode{Location: loc, Arguments: args}}, expected), nil, true
	}
	if generatedInit(cls) {
		if kwHasSplat(args) && !f.inValueGen() {
			return call("__kw_new")
		}
		return expr{}, f.keywordMembers(n, vr, args), false
	}
	kw, splat, ok := dataKeywords(cls, args)
	if splat {
		return call("__pos_new")
	}
	if ok {
		return expr{}, kw, false
	}
	if vr.value.kind == valueData && !kwHasSplat(args) && len(args) > max(len(vr.value.members), 1) {
		f.errorf(n, "%s.new: wrong number of arguments (given %d, expected %s)", cls.RubyName, len(args), memberArity(vr))
	}
	return expr{}, args, false
}

// goTypeNewType is the type a blockless `X.new` of a @go_type class builds: the expected one, X itself, an untyped
// core container (decision 192), or a compile error; a Hash subclass's V defaults to untyped.
func (f *fctx) goTypeNewType(n parser.Node, cls *Class, expected Type) TClass {
	var t TClass
	switch et, ok := expected.(TClass); {
	case ok && et.C == cls:
		t = et
	case cls.hashBase || len(cls.TypeParams) == 0:
		t = TClass{C: cls}
	case untypedContainers[cls.RubyName] && !f.f.isPrelude():
		f.warn(n, "%s.new's element types are untyped: nothing in the program gives them a type (annotate `#: %s[...]` for static calls; decision 192)", cls.Name, cls.Name)
		t = TClass{C: cls}
		for range cls.TypeParams {
			t.Args = append(t.Args, TAny{})
		}
	default:
		f.errorf(n, "%s.new needs a type annotation (`#: %s[...]`)", cls.Name, cls.Name)
	}
	if cls.hashBase {
		for len(t.Args) < len(cls.TypeParams) { // a Hash subclass's V defaults to untyped
			t.Args = append(t.Args, TAny{})
		}
	}
	return t
}

// generatedInit reports a Struct/Data whose initialize is the generated one: a block's own `def initialize(amount:)`
// takes the keywords itself.
func generatedInit(cls *Class) bool {
	init := cls.lookup("initialize")
	return init == nil || init.M.valueGen
}

// kwHasSplat is whether a call's only argument is a keyword list holding a `**splat` (decision 549).
func kwHasSplat(args []parser.Node) bool {
	if len(args) != 1 {
		return false
	}
	kw, ok := args[0].(*parser.KeywordHashNode)
	return ok && slices.ContainsFunc(kw.Elements, func(el parser.Node) bool { _, s := el.(*parser.AssocSplatNode); return s })
}

// keywordMembers turns `Point.new(x: 1, y: 2)` into positional arguments
// in member order. Missing members are an error for Data and nil for a
// Struct.
func (f *fctx) keywordMembers(n parser.Node, vr *Class, args []parser.Node) []parser.Node {
	if vr.value.kwInit && len(args) > 0 && !f.inValueGen() { // the generated twins build the positional call themselves
		if _, kw := args[0].(*parser.KeywordHashNode); !kw || len(args) > 1 {
			f.errorf(n, "wrong number of arguments (given %d, expected 0): %s takes keywords (keyword_init: true)", len(args), vr.RubyName)
		}
	}
	if len(args) != 1 {
		return args
	}
	kw, ok := args[0].(*parser.KeywordHashNode)
	if !ok {
		return args
	}
	byName, order, bad := kwMap(kw)
	if bad != nil {
		return args // a splat or a Hash argument, not keywords
	}
	out := make([]parser.Node, len(vr.value.members))
	for i, m := range vr.value.members {
		v, ok := byName[m]
		switch {
		case ok:
			delete(byName, m)
		case vr.value.kind == valueData:
			f.errorf(n, "missing keyword: :%s", m)
		default:
			v = &parser.NilNode{Location: n.GetLocation()}
		}
		out[i] = v
	}
	for _, k := range order {
		if _, left := byName[k]; left {
			f.errorf(n, "unknown keyword: :%s", k)
		}
	}
	return out
}

// kwMap: a keyword hash by name plus source order (a map ranges randomly); bad is the first non-symbol pair, else nil.
func kwMap(kw *parser.KeywordHashNode) (byName map[string]parser.Node, order []string, bad parser.Node) {
	byName = map[string]parser.Node{}
	for _, el := range kw.Elements {
		a, ok := el.(*parser.AssocNode)
		if !ok {
			return nil, nil, el
		}
		sym, isSym := a.Key.(*parser.SymbolNode)
		if !isSym {
			return nil, nil, el
		}
		if _, dup := byName[sym.Unescaped.Value]; !dup {
			order = append(order, sym.Unescaped.Value)
		}
		byName[sym.Unescaped.Value] = a.Value
	}
	return byName, order, nil
}

// genDataWith compiles `value.with(k: v)`: a copy with some members
// replaced, made by the receiver's own class.
func (f *fctx) genDataWith(n parser.Node, recv expr, args []parser.Node) (expr, bool) {
	var cls *Class
	switch t := recv.typ.(type) {
	case TStrBuf:
		panic(strBufUnhandled("genDataWith"))
	case TClass:
		cls = t.C
	case TVar:
		if t.Name == "Self" {
			cls = f.owner
		}
	case TAny, TFunc, TNil, TOpt, TTuple, TUnion, TVoid: // no class known here: not a Data value's with
	}
	if cls == nil || cls.valueRoot() == nil || cls.valueRoot().value.kind != valueData {
		return expr{}, false
	}
	if len(args) == 0 {
		return recv, true // MRI: `with` without keywords is the receiver
	}
	vr := cls.valueRoot()
	byName := map[string]parser.Node{}
	var order []string
	if len(args) == 1 {
		kw, ok := args[0].(*parser.KeywordHashNode)
		if !ok {
			f.errorf(n, "with takes keyword arguments")
		}
		var bad parser.Node
		if byName, order, bad = kwMap(kw); bad != nil {
			f.errorf(bad, "with takes keyword arguments")
		}
	} else if len(args) > 1 {
		f.errorf(n, "with takes keyword arguments")
	}
	recv.x = f.pinX(recv.x)
	nodes := make([]parser.Node, len(vr.value.members))
	for i, m := range vr.value.members {
		v, ok := byName[m]
		if !ok {
			v = &withMember{recv: recv, name: m}
		}
		delete(byName, m)
		nodes[i] = v
	}
	for _, k := range order {
		if _, left := byName[k]; left {
			f.errorf(n, "unknown keyword: :%s", k)
		}
	}
	private := false
	for k := cls; k != nil; k = k.Super {
		private = private || k.privateNew // __with's self.class.new runs inside the class, where a private new is callable
	}
	if cls.leaf() && !private && (cls.meta == nil || isSynthNew(cls.meta.lookup("new"))) {
		if !slices.ContainsFunc(nodes, func(x parser.Node) bool { _, ok := x.(*withMember); return ok }) {
			f.discard(recv) // every member given: the receiver is still evaluated
		}
		if !generatedInit(cls) && defTakesKeywords(cls.lookup("initialize").M.Node) { // the class's own `initialize(max:, wait: 1)` gets every member by name, as MRI's with passes them (decision 624)
			kw := &parser.KeywordHashNode{Location: n.GetLocation()}
			for i, m := range vr.value.members {
				kw.Elements = append(kw.Elements, &parser.AssocNode{Location: n.GetLocation(), Key: &parser.SymbolNode{Location: n.GetLocation(), Unescaped: parser.RubyString{Value: m}}, Value: nodes[i]})
			}
			nodes = []parser.Node{kw}
		}
		return f.genNew(n, cls, nodes, nil, nil, nil), true // no subclass: self.class.new is the constructor, not a _ClassOf() lookup
	}
	return f.genMethodCall(n, recv, "__with", nodes, nil), true
}

// withMember is an argument node for `with` reading the receiver's member.
type withMember struct {
	parser.Node
	recv expr
	name string
}

func (w *withMember) GetLocation() parser.Location { return parser.Location{} }

// instanceClass is the class type of a receiver, self in a family's method (its interface, TVar Self) included.
func (f *fctx) instanceClass(t Type) (TClass, bool) {
	if tv, ok := t.(TVar); ok && tv.Name == "Self" && f.owner != nil && f.owner.family {
		return TClass{C: f.owner}, true
	}
	tc, ok := t.(TClass)
	return tc, ok
}

// containerCallCode is callCode on a subclass of a core class (decision 202): an inherited method runs on the
// embedded base, a middle subclass's own method on its embedded struct.
func (f *fctx) containerCallX(e *entry, recv expr, args []ast.Expr, env map[string]Type) (ast.Expr, bool) {
	m := e.M
	if rc, ok := f.instanceClass(recv.typ); ok && rc.C.hashBase && !rc.C.family && m.Owner == rc.C.Super && !rc.C.Super.mutable() {
		// a value base's method (Pathname's) on the embedded value, called as the base calls it
		innerEnv := composeEnv(env, nil)
		innerEnv["Self"] = TClass{C: rc.C.Super}
		return f.callX(e, expr{x: embeddedSuper(rc.C, recv.x), typ: TClass{C: rc.C.Super}}, args, innerEnv), true
	}
	if rc, ok := f.instanceClass(recv.typ); ok && rc.C.hashBase && !rc.C.family && m.Owner == rc.C.Super && rc.C.Super.hashBase {
		// Concurrent::Set < CRubySet < ::Set: the middle class's own method is a Go method on the embedded struct
		return methodCall(embeddedSuper(rc.C, recv.x), m.GoName, args...), true
	}
	if rc, ok := f.instanceClass(recv.typ); ok && rc.C.hashBase && m.Owner == rc.C.embedder().Super {
		// an inherited Hash (or Array) method runs on the embedded Hash[any, V] (Array[E])
		targs := f.c.containerTargs(rc.C, rc.Args)
		call := func(base ast.Expr) ast.Expr { return freeCall(freeFuncName(m), targs, base, args) }
		if f.c.isDirectMethod(m) { // a non-generic base's own Go method (Thread#name, Time#-): no free func exists
			call = func(base ast.Expr) ast.Expr { return methodCall(base, m.GoName, args...) }
		}
		if tv, ok := m.Ret.(TVar); ok && tv.Name == "Self" { // `-> self` (Set#add): the subclass object, not its embedded base
			t := f.c.goType(recv.typ)
			return callOf(lineLit("(r "+t+") "+t, exprS(call(embeddedSuper(rc.C, ast.NewIdent("r")))), retX(id("r"))), xOf(recv)), true
		}
		return call(embeddedSuper(rc.C, recv.x)), true
	}
	if rc, ok := f.instanceClass(recv.typ); ok && rc.C.hashBase && m.Owner != rc.C && rc.C.containerOwned(m.Owner) {
		// one the container has from a module (Array's Enumerable): called on the embedded container too
		base := rc.C.embedder().Super
		inner := TClass{C: base}
		if base.RubyName == "Hash" && !rc.C.family {
			inner.Args = append([]Type{TAny{}}, rc.Args...)
		} else {
			for range base.TypeParams {
				inner.Args = append(inner.Args, TAny{})
			}
		}
		innerEnv := composeEnv(env, nil)
		innerEnv["Self"] = inner
		binds := map[string]Type{}
		rc.C.containerEnv(binds)
		if base.RubyName == "Hash" && len(rc.Args) > 0 {
			binds["V"] = rc.Args[0]
		}
		for k, v := range innerEnv { // Enumerable's E is Hash's [K, V]: bind those inside it
			innerEnv[k] = subst(v, binds)
		}
		maps.Copy(innerEnv, binds)
		if elem := innerEnv["E"]; elem != nil && rc.C.throughOwnEach(m) {
			inner = TClass{C: f.c.classes["Enumerator"], Args: []Type{elem}}
			innerEnv["Self"] = inner
			seq := goCall("rbEnumOf", "["+f.c.goType(elem)+"]", methodCall(recv.x, "Each"), id("nil"), strLit("each"), id("nil"), id("nil"))
			return f.callX(e, expr{x: seq, typ: inner}, args, innerEnv), true
		}
		return f.callX(e, expr{x: embeddedSuper(rc.C, recv.x), typ: inner}, args, innerEnv), true
	}
	return nil, false
}

// genGoTypeNew is `new` on a @go_type class: its Go constructor, or for a subclass of one (decision 202) the embedded
// base built and its own initialize run.
func (f *fctx) genGoTypeNew(n parser.Node, cls *Class, args []parser.Node, exprs []expr, expected Type, block parser.Node) expr {
	init := cls.lookup("initialize")
	ownInit := init != nil && init.Owner == cls
	baseStarts := init != nil && init.Owner == cls.Super && init.M.Block != nil // Thread's: starts on the embedded base (decision 239)
	// a container subclass's initialize runs on the generated empty one
	if cls.hashBase && (ownInit || baseStarts) {
		t := f.goTypeNewType(n, cls, expected)
		tmp := f.newTmp()
		targs := ""
		if len(t.Args) > 0 {
			targs = "[" + f.c.goTypes(t.Args) + "]"
		}
		f.define(goExpr(tmp), goCall(cls.ctorName()+targs, ""))
		obj := expr{x: goExpr(tmp), typ: t}
		prev := f.implicitCall
		f.implicitCall = true // new calls the private initialize
		init := f.callEntry(n, init, obj, args, block)
		f.implicitCall = prev
		if !noGo(init.x) {
			f.exprStmt(nodeOf(init))
		}
		return obj
	}
	if sup := cls.Super; cls.hashBase && len(exprs) == 0 && len(args) > 0 && !sup.mutable() && sup.meta != nil && (init == nil || init.Owner == sup) {
		// `Name.new("bob")` on a String (Pathname) subclass: the base's own new builds the embedded value
		tmp := f.newTmp()
		f.define(goExpr(tmp), callOf(goExpr(cls.ctorName())))
		built := f.genMethodCall(n, expr{x: goExpr(classVar(sup)), typ: TClass{C: sup.meta}, classObj: true}, "new", args, block)
		f.emitStmt(&ast.AssignStmt{Lhs: []ast.Expr{selX(goExpr(tmp), superField(sup))}, Tok: token.ASSIGN, Rhs: []ast.Expr{f.coerce(n, built, TClass{C: sup})}})
		return expr{x: goExpr(tmp), typ: TClass{C: cls}}
	}
	if sup := cls.Super; cls.hashBase && !cls.family && (sup.RubyName == "Hash" || sup.RubyName == "Array" && block != nil) && len(exprs) == 0 && (len(args) > 0 || block != nil) { // `Opts.new(0)`, `Opts.new { |h, k| ... }`, `List.new(3) { |i| ... }`: the base's own new builds the embedded one, default and all
		if t := f.goTypeNewType(n, cls, expected); allAny(t.Args) {
			tmp := f.newTmp()
			f.define(goExpr(tmp), callOf(goExpr(cls.ctorName()+anyArgs(len(t.Args)))))
			name, base := sup.RubyName, TClass{C: sup, Args: anyTypes(len(sup.TypeParams))}
			call := &parser.CallNode{Location: n.GetLocation(), Receiver: &parser.ConstantPathNode{Location: n.GetLocation(), Name: &name}, Name: "new", Arguments: &parser.ArgumentsNode{Location: n.GetLocation(), Arguments: args}, Block: block}
			f.exprStmt(goCall("rbMoveInto", "", embeddedSuper(cls, goExpr(tmp)), f.coerce(n, f.genExpr(call, base), base)))
			return expr{x: goExpr(tmp), typ: t}
		}
	}
	if block != nil && cls.copiesContainer() {
		f.errorf(n, "%s.new with a block is not supported", cls.Name)
	}
	if f.buildsMutableBase(cls, init, args, exprs, block) {
		return f.genCoreBuilt(n, cls, args, block)
	}
	if len(args) > 0 || len(exprs) > 0 {
		f.errorf(n, "%s.new with arguments is not supported", cls.Name)
	}
	t := f.goTypeNewType(n, cls, expected)
	targs := ""
	if len(t.Args) > 0 {
		targs = "[" + f.c.goTypes(t.Args) + "]"
	}
	return expr{x: goCall(cls.ctorName()+targs, ""), typ: t}
}

// coreBuilt: a class of a String or StringIO family without an initialize of its own, whose core class's new builds what the object embeds (decision 632).
func (cls *Class) coreBuilt() bool {
	init := cls.lookup("initialize")
	return cls.valueFamily() && (init == nil || cls.containerOwned(init.Owner))
}

// genCoreBuilt is the new of a subclass whose embedded core value the core class's own new builds.
func (f *fctx) genCoreBuilt(n parser.Node, cls *Class, args []parser.Node, block parser.Node) expr {
	tmp := f.newTmp()
	f.define(goExpr(tmp), callOf(goExpr(cls.ctorName())))
	f.emitStmt(f.moveBase(n, cls, goExpr(tmp), args, block))
	return expr{x: goExpr(tmp), typ: TClass{C: cls}, ctor: cls.family}
}

// containerFamilyNew: `new` with contents on a class of a Set or Hash family that has no initialize of its own.
func (f *fctx) containerFamilyNew(cls *Class, args []parser.Node, block parser.Node) bool {
	base := cls.embedder().Super
	return (base.RubyName == "Set" || base.RubyName == "Hash") && (len(args) > 0 || block != nil)
}

// genContainerBuilt is that `new`: the core class's own new builds what the object embeds.
func (f *fctx) genContainerBuilt(n parser.Node, cls *Class, args []parser.Node, block parser.Node) expr {
	tmp := f.newTmp()
	f.define(goExpr(tmp), callOf(goExpr(cls.ctorName())))
	inner, _ := containerInst(TClass{C: cls})
	f.fillContainer(n, cls, goExpr(tmp), inner, args, block)
	return expr{x: goExpr(tmp), typ: TClass{C: cls}, ctor: true}
}

// fillContainer moves what the Set's or Hash's own new builds from args and block into self, an object of cls.
func (f *fctx) fillContainer(n parser.Node, cls *Class, self ast.Expr, inner TClass, args []parser.Node, block parser.Node) {
	loc := n.GetLocation()
	recv := expr{x: goExpr(classVar(inner.C)), typ: TClass{C: inner.C.meta}, classObj: true}
	call := &parser.CallNode{Location: loc, Name: "new", Block: block, Arguments: &parser.ArgumentsNode{Location: loc, Arguments: args},
		Receiver: &exprNode{Node: &parser.ConstantReadNode{Location: loc, Name: inner.C.RubyName}, e: recv}}
	move := "rbMoveInto"
	if inner.C.RubyName == "Hash" {
		move = "rbHashInit" // Hash#initialize sets the default alone: what initialize stored before its super stays (hashie's Mash)
	}
	f.exprStmt(goCall(move, "", embeddedSuper(cls, self), f.coerce(n, f.genExpr(call, inner), inner)))
}

// buildsMutableBase reports a subclass without its own initialize of a base held by pointer (StringIO, Time, Regexp, an
// Enumerator with its block), whose zero Go value is no usable object: the base's own new builds it (decision 632).
func (f *fctx) buildsMutableBase(cls *Class, init *entry, args []parser.Node, exprs []expr, block parser.Node) bool {
	sup := cls.Super
	if !cls.hashBase || cls.family || len(exprs) > 0 || !sup.mutable() || sup.meta == nil || sup.meta.lookup("new") == nil || init != nil && init.Owner != sup {
		return false
	}
	return len(sup.TypeParams) == 0 || len(cls.TypeParams) == 0 && len(args) > 0 && block == nil
}

// moveBase puts what the core class's own new answers into self, an object of cls, which embeds it.
func (f *fctx) moveBase(n parser.Node, cls *Class, self ast.Expr, args []parser.Node, block parser.Node) ast.Stmt {
	base := cls.embedder().Super
	built := f.genMethodCall(n, expr{x: goExpr(classVar(base)), typ: TClass{C: base.meta}, classObj: true}, "new", args, block)
	x := f.coerce(n, built, TClass{C: base, Args: anyTypes(len(base.TypeParams))})
	if base.mutable() {
		return &ast.ExprStmt{X: goCall("rbMoveInto", "", embeddedSuper(cls, self), x)}
	}
	return &ast.AssignStmt{Lhs: []ast.Expr{embeddedSuper(cls, self)}, Tok: token.ASSIGN, Rhs: []ast.Expr{x}}
}

// inheritedSelfNew is a gem class method's `new(...)` on self where a subclass defines its own initialize
// (concurrent-ruby's BlockedPromise.new_blocked_by1 called on ChainPromise): the class self is at run time builds the
// object, with that class's initialize, as MRI does (decision 253).
func (f *fctx) inheritedSelfNew(n *parser.CallNode) (expr, bool) {
	if n.Name != "new" || !f.lenient() || n.Receiver != nil && !isSelf(n.Receiver) || f.owner == nil || f.owner.metaOf == nil ||
		!f.owner.metaOf.isStruct() || !f.owner.metaOf.descendantDefines("initialize", true) {
		return expr{}, false
	}
	self := withNode(f.coerce(n, expr{x: goExpr(f.selfCode), typ: f.selfType}, TAny{}), TAny{})
	if n.Block != nil {
		return f.universalBlockCall(n, self, "new", callArgs(n), n.Block), true
	}
	return f.genDynCall(n, self, "new", callArgs(n)), true
}

// genPerRunClass evaluates a Class.new literal whose block runs statements: a fresh class object, Super.inherited
// told of it, then its block's statements (`rugaroo_class_body`) run with it as self and the enclosing locals they read
// (decision 259).
func (f *fctx) genPerRunClass(n *parser.CallNode, cls *Class) expr {
	k := f.newTmp()
	f.emitStmt(&ast.AssignStmt{Lhs: []ast.Expr{goExpr(k)}, Tok: token.DEFINE, Rhs: []ast.Expr{&ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: goExpr(cls.meta.Name), Elts: []ast.Expr{}}}}})
	obj := &exprNode{Node: n, e: expr{x: goExpr(k), typ: TClass{C: cls.meta}}}
	if h, ok := f.c.hookCall(classHook{name: "inherited", cls: cls, node: n}).(*parser.CallNode); ok {
		h.Arguments = &parser.ArgumentsNode{Arguments: []parser.Node{obj}}
		f.genStmt(h, tail{})
	}
	if cls.isRunClass {
		return expr{x: goExpr(k), typ: TClass{C: cls.meta}} // no block
	}
	args := make([]parser.Node, 0, len(cls.perRun))
	for _, name := range cls.perRun {
		args = append(args, &parser.LocalVariableReadNode{Name: name, Location: n.Location})
	}
	f.genStmt(&parser.CallNode{Location: n.Location, Receiver: obj, Name: anonBodyName, Arguments: &parser.ArgumentsNode{Arguments: args}}, tail{})
	return expr{x: goExpr(k), typ: TClass{C: cls.meta}}
}

// newInstance is the instance a template's `X.new` builds (decision 308): the expected one, else the type arguments
// initialize's parameters bind from the call's arguments.
func (f *fctx) newInstance(n parser.Node, cls *Class, init *entry, args []parser.Node, exprs []expr, expected Type) *Class {
	at := srcPos{f.f, f.f.shownLine(n.GetLocation().StartOffset)}
	if cls.helperOf != nil { // a helper's instance is its outer instance's arguments (decision 311)
		if args := helperArgs(cls, f.owner); args != nil {
			return f.c.instOf(cls, args, at)
		}
	}
	switch et, ok := expected.(TClass); {
	case ok && et.C.template == cls:
		return et.C
	case ok && et.C == cls && len(et.Args) == len(cls.TypeParams) && f.pass == 1 && !slices.ContainsFunc(et.Args, func(a Type) bool { return !isAny(a) }):
		return nil // an open X.new: typed by later calls (decision 310)
	case ok && et.C == cls && len(et.Args) == len(cls.TypeParams): // an instance this pass lacks: the restart has it
		return f.c.instOf(cls, et.Args, at)
	}
	env := map[string]Type{}
	if init != nil {
		maps.Copy(env, init.Env)
		for _, p := range cls.TypeParams {
			delete(env, p)
		}
		f.probe(func() { f.genArgs(n, init.M, env, args, exprs) })
	}
	targs := make([]Type, len(cls.TypeParams))
	for i, p := range cls.TypeParams {
		t, ok := env[p]
		var vars []string
		if freeVars(t, &vars); (!ok || len(vars) > 0) && f.lenient() { // gem code: the erased instance (decision 310)
			f.warn(n, "%s.new's %s is untyped: nothing in the program binds it (decision 310)", cls.RubyName, p)
			t, ok, vars = TAny{}, true, nil
		}
		if !ok || len(vars) > 0 {
			f.errorf(n, "cannot infer type parameter %s of %s.new: annotate the result (`#: %s[...]`)", p, cls.RubyName, cls.RubyName)
		}
		targs[i] = t
	}
	return f.c.instOf(cls, targs, at)
}

// openTemplate is the template of an `X.new` whose arguments cannot bind every type parameter: an open literal, typed
// by what later calls on its local pass (decision 310).
func (f *fctx) openTemplate(n parser.Node) *Class {
	call, ok := n.(*parser.CallNode)
	if !ok || call.Name != "new" || call.Receiver == nil {
		return nil
	}
	cls := f.classRef(call.Receiver)
	if cls == nil || !cls.isTemplate() {
		return nil
	}
	var bound []string
	if init := cls.lookup("initialize"); init != nil && len(callArgs(call)) > 0 {
		for _, p := range init.M.Params {
			freeVars(subst(p.Type, init.Env), &bound)
		}
	}
	for _, tp := range cls.TypeParams {
		if !slices.Contains(bound, tp) {
			return cls
		}
	}
	return nil
}

// noteTemplateArgs records what a call on an open generic local binds the template's parameters to, by unifying each
// positional argument with the parameter it meets.
func (f *fctx) noteTemplateArgs(n *parser.CallNode, tmpl *Class, info *localInfo) {
	e := tmpl.lookup(n.Name)
	if e == nil {
		return
	}
	if info.targs == nil {
		info.targs = make([][]Type, len(tmpl.TypeParams))
	}
	params := positionals(e.M)
	var argTypes []Type
	for i, a := range callArgs(n) {
		if _, splat := a.(*parser.SplatNode); splat || i >= len(params) {
			break
		}
		if _, kw := a.(*parser.KeywordHashNode); kw {
			break
		}
		argTypes = append(argTypes, f.probeType(a, nil))
	}
	for i, p := range params {
		at := Type(nil)
		if i < len(argTypes) {
			at = argTypes[i]
		} else if d, isRead := p.Default.(*parser.LocalVariableReadNode); isRead { // `priority = elem`: the default is that argument
			if k := slices.IndexFunc(params[:i], func(q Param) bool { return q.Name == d.Name }); k >= 0 && k < len(argTypes) {
				at = argTypes[k]
			}
		}
		if at == nil {
			continue
		}
		env := map[string]Type{}
		unify(subst(p.Type, e.Env), at, env)
		for j, tp := range tmpl.TypeParams {
			if t, ok := env[tp]; ok {
				info.targs[j] = append(info.targs[j], t)
			}
		}
	}
}

// refineTemplate is an open generic local's instance: each parameter the join of its typed evidence; nil if one has none.
func (f *fctx) refineTemplate(li *localInfo) Type {
	tc, ok := li.typ.(TClass)
	if !ok || !li.open || !tc.C.isTemplate() || li.targs == nil {
		return nil
	}
	args := make([]Type, len(li.targs))
	for i, ts := range li.targs {
		typed := slices.DeleteFunc(slices.Clone(ts), holdsAny)
		if len(typed) == 0 {
			return nil
		}
		args[i] = typed[0]
		for _, t := range typed[1:] { // as a parameter's uses join (decision 146): a union where classes differ
			args[i] = joinUnion(args[i], t)
		}
	}
	return f.c.classType(tc.C, args, tc.C.srcPos)
}

// errnoClass is the Errno class a SystemCallError class is or inherits from (`class Gone < Errno::ENOENT`), whose errno
// and text it has; nil for SystemCallError itself and for any other class.
func (c *Compiler) errnoClass(cls *Class) *Class {
	sce := c.classes["SystemCallError"]
	if sce == nil || !cls.isSubclassOf(sce) {
		return nil
	}
	for cls != sce && (cls.File == nil || !cls.File.isPrelude()) {
		cls = cls.Super
	}
	if cls == sce {
		return nil
	}
	return cls
}

// sysErrorArgs is `Errno::X.new`, `Errno::X.new(msg)` and `Errno::X.new(msg, location)` written in a program: MRI's
// message, the error's text first (`Invalid argument @ location - msg`, rbSysMessage, decision 370). rugaroo's own raises
// build their messages whole, so only these calls compose one. A program's own initialize composes it where it calls
// super.
func (f *fctx) sysErrorArgs(n parser.Node, cls *Class, args []parser.Node, exprs []expr, block parser.Node) ([]parser.Node, bool) {
	ec := f.c.errnoClass(cls)
	c, ok := n.(*parser.CallNode)
	if !ok || f.f.isPrelude() || ec == nil || exprs != nil || block != nil || len(args) > 2 || c.Name != "new" || !f.c.coreInit(cls) {
		return nil, false
	}
	return f.sysMessageArgs(n, ec, args), true
}

// coreInit is whether cls has Exception's own initialize.
func (c *Compiler) coreInit(cls *Class) bool {
	init := cls.lookup("initialize")
	return init != nil && init.M.File.isPrelude()
}

func (f *fctx) sysMessageArgs(n parser.Node, ec *Class, args []parser.Node) []parser.Node {
	str := TOpt{Elem: f.cls("String")}
	msg := goExpr("nil")
	if len(args) > 0 {
		msg = f.coerce(args[0], f.genExpr(args[0], str), str)
	}
	if len(args) == 2 {
		loc := f.genMethodCall(args[1], f.genExpr(args[1], nil), "to_s", nil, nil)
		msg = callOf(ast.NewIdent("rbSysLocMessage"), f.coerce(args[1], loc, f.cls("String")), msg)
	}
	return []parser.Node{&exprNode{Node: n, e: expr{x: sysMessageCall(ec, msg), typ: str}}}
}

func sysMessageCall(ec *Class, msg ast.Expr) ast.Expr {
	return callOf(ast.NewIdent("rbSysMessage"), callOf(&ast.ParenExpr{X: &ast.StarExpr{X: goExpr(ec.Name)}}, leaf("nil")), msg)
}

// sysErrorNew is `SystemCallError.new(msg)`, `(errno)`, `(msg, errno)` and `(msg, errno, location)`: a String alone is a
// SystemCallError, an errno its Errno class's instance, chosen at run time (rbSysErrorNew), as in MRI.
func (f *fctx) sysErrorNew(n parser.Node, cls *Class, args []parser.Node, exprs []expr, block parser.Node) (expr, bool) {
	if sce := f.c.classes["SystemCallError"]; sce == nil || cls != sce || f.f.isPrelude() || block != nil || len(args)+len(exprs) == 0 || len(args) > 3 {
		return expr{}, false
	}
	for _, a := range args {
		exprs = append(exprs, f.genExpr(a, nil))
	}
	typ := TClass{C: cls}
	if t := exprs[0].typ; len(exprs) == 1 && (isNil(t) || isClass(stripOpt(t), "String")) {
		msg := f.coerce(n, exprs[0], TOpt{Elem: f.cls("String")})
		return expr{x: callOf(goExpr(cls.ctorName()), callOf(ast.NewIdent("rbSysUnknown"), msg)), typ: typ}, true
	}
	codes := make([]ast.Expr, len(exprs))
	for i, e := range exprs {
		codes[i] = f.coerce(n, e, TAny{})
	}
	return expr{x: callOf(ast.NewIdent("rbSysErrorNew"), codes...), typ: typ}, true
}

// inValueGen is whether the function being compiled is one of a Struct/Data's generated methods (valueClassSource).
func (f *fctx) inValueGen() bool {
	return f.m != nil && f.m.File != nil && f.m.File.valueGen
}
