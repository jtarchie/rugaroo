package compiler

import (
	"go/ast"
	"go/token"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// genSuperNode is `super(...)` or a bare `super`, which forwards the method's arguments.
func (f *fctx) genSuperNode(n parser.Node) expr {
	if s, ok := n.(*parser.SuperNode); ok {
		return f.genSuper(n, s.Arguments, false)
	}
	return f.genSuper(n, nil, true)
}

// includedSuper: inheritedSig prefers a superclass's def for the signature (decision 206); super itself goes to a
// module the class includes first, as MRI's ancestors put it before the superclass (rubocop's SpecialGlobalVars
// #on_new_investigation over RequireLibrary's, which sets @required_libs and calls super on; decision 444). nil keeps e.
func (f *fctx) includedSuper(e *entry) *entry {
	m := f.m
	if m.Owner == nil || m.Owner.IsModule || m.superTarget != nil || m.structDef != nil || e == nil || e.Owner.IsModule {
		return nil
	}
	for i := len(m.Owner.Includes) - 1; i >= 0; i-- {
		inc := m.Owner.Includes[i]
		if inc.Mod == nil || inc.Mod.File == nil || inc.Mod.File.isPrelude() || len(inc.Mod.TypeParams) > 0 {
			continue
		}
		if me := inc.Mod.lookup(m.Name); me != nil && me.M.Node != nil && !me.M.File.isPrelude() {
			return &entry{M: me.M, Owner: me.Owner, Env: composeEnv(me.Env, map[string]Type{}), Entry: m.Owner}
		}
	}
	return nil
}

// superEntry is the method super calls: the inherited signature's, a module the class includes first, or for an alias
// the original name's.
func (f *fctx) superEntry() *entry {
	e := f.c.superSig(f.m)
	if me := f.includedSuper(e); me != nil {
		return me
	}
	if e == nil {
		return f.aliasSuper()
	}
	return e
}

// superSig is the inherited method a super in m calls: of m's name, or of the one an alias's forwarder stands for.
func (c *Compiler) superSig(m *Method) *entry {
	if m.superOf == "" {
		return c.inheritedSig(m)
	}
	old := *m
	old.Name = m.superOf
	return c.inheritedSig(&old)
}

// aliasSuper: `alias on_csend on_send`, the copy's super is on_send's, as MRI's (rubocop's IndentationWidth; decision 444).
func (f *fctx) aliasSuper() *entry {
	if f.m.aliasOf == "" {
		return nil
	}
	orig := *f.m
	orig.Name = f.m.aliasOf
	return f.c.inheritedSig(&orig)
}

// superRespondTo is super in a respond_to? override: Object's, the class's own methods by name at run time (decision 241).
func (f *fctx) superRespondTo(n parser.Node, args *parser.ArgumentsNode, forwarding bool) expr {
	var sargs []parser.Node
	if forwarding || args == nil {
		for _, p := range f.m.Params {
			var arg parser.Node = &parser.LocalVariableReadNode{Name: p.Name, Location: n.GetLocation()}
			if p.Rest {
				arg = &parser.SplatNode{Expression: arg, Location: n.GetLocation()}
			}
			sargs = append(sargs, arg)
		}
	} else {
		sargs = args.Arguments
	}
	sargs = f.splitRespondArgs(sargs)
	if len(sargs) == 0 || len(sargs) > 2 {
		f.errorf(n, "super in respond_to? needs the method name")
	}
	return f.genRespondByTable(n, expr{x: goExpr(f.selfCode), typ: f.selfType}, sargs)
}

func (f *fctx) genSuper(n parser.Node, args *parser.ArgumentsNode, forwarding bool) expr {
	if f.m == nil || f.owner == nil {
		f.errorf(n, "super outside a method")
	}
	e := f.superEntry()
	if e != nil {
		e = f.superCountOverload(e, f.superArgs(n, args, forwarding))
		if !e.M.solving || e.M.slotOwn == nil {
			f.c.inferRet(e.M)
		}
	}
	if e == nil && f.m.superBridge {
		// the target depends on the includer: its bridge calls it (superBridges)
		env := map[string]Type{"Self": f.selfType}
		codes, _ := f.genArgs(n, f.c.bridgeShape(f.m), env, f.superArgs(n, args, forwarding), nil)
		if f.m.Block != nil {
			codes = append(codes, f.superBlock(n, f.m, env))
		}
		ret := subst(f.m.Ret, env)
		if f.m.Ret == nil && f.m.inferring { // while the method's own return is still being inferred, the super value is untyped (bindata's `v, p, q = super(...)`)
			ret = TAny{}
		}
		return expr{x: methodCall(goExpr(f.selfCode), bridgeName(f.m), codes...), typ: ret}
	}
	if e == nil {
		return f.superNoParent(n, args, forwarding)
	}
	if isSynthNew(e) && f.owner.metaOf != nil { // Class#new under a parent's synthesized one (elftools' ELFStruct.new)
		return f.superNew(n, f.superArgs(n, args, forwarding))
	}
	if e.Owner.GoType != "" {
		if r, ok := f.superValueInit(n, args, forwarding); ok && f.m.Name == "initialize" {
			return r
		}
		return f.genContainerSuper(n, e, args, forwarding)
	}
	if f.owner.containerOwned(e.Owner) {
		return f.heldModuleSuper(n, e, f.superArgs(n, args, forwarding))
	}
	sargs := f.superArgs(n, args, forwarding)
	if e.M.valueGen && (e.M.Name == "initialize" || e.M.Name == "__struct_initialize") && len(sargs) == 1 {
		// keywords into the generated initialize (decision 549): a literal list maps to members now, a ** splat at run time
		if _, isKw := sargs[0].(*parser.KeywordHashNode); isKw {
			if kwHasSplat(sargs) {
				if kwe := e.Owner.lookup("__kw_initialize"); kwe != nil {
					e = kwe
				}
			} else if vr := e.Owner.valueRoot(); vr != nil {
				sargs = f.keywordMembers(n, vr, sargs)
			}
		}
	}
	sargs = f.sysSuperArgs(n, e, sargs)
	env := map[string]Type{}
	for k, v := range e.Env {
		env[k] = v
	}
	env["Self"] = f.selfType
	codes, restIdx := f.genArgs(n, e.M, env, sargs, nil)
	if e.M.Block != nil {
		blk := f.superBlock(n, e.M, env)
		if e.M.Iterator {
			return f.superLoop(e, f.superModuleCall(e, codes), blk)
		}
		if restIdx >= 0 {
			codes = slices.Insert(codes, restIdx, blk)
		} else {
			codes = append(codes, blk)
		}
	}
	return f.slotSuper(n, e.M, withNode(f.superModuleCall(e, codes), subst(e.M.Ret, env)))
}

// superLoop is super to a parent that is a Go iterator: a loop over it calls blk, as the parent's yield would.
func (f *fctx) superLoop(e *entry, seq, blk ast.Expr) expr {
	fn := f.newTmp()
	f.define(goExpr(fn), blk)
	loop := &ast.RangeStmt{Tok: token.DEFINE, X: seq}
	vars := make([]ast.Expr, len(e.M.Block.Params))
	for i := range vars {
		vars[i] = ast.NewIdent(f.newTmp())
	}
	if len(vars) > 0 {
		loop.Key = vars[0]
	}
	if len(vars) > 1 {
		loop.Value = vars[1]
	}
	if len(vars) == 0 {
		loop.Tok = token.ILLEGAL
	}
	loop.Body = &ast.BlockStmt{}
	f.emitStmt(loop)
	f.emitStmtIn("\t", &ast.ExprStmt{X: callOf(goExpr(fn), vars...)})
	f.closeBlock()
	return expr{x: nil, typ: TVoid{}, stmt: true, done: true}
}

// sysSuperArgs is what an Errno subclass's own initialize passes to super: MRI's text goes first there (decision 370).
func (f *fctx) sysSuperArgs(n parser.Node, e *entry, args []parser.Node) []parser.Node {
	if f.m.Name == "initialize" && e.M.File.isPrelude() && !f.f.isPrelude() && len(args) <= 2 {
		if ec := f.c.errnoClass(f.owner); ec != nil {
			return f.sysMessageArgs(n, ec, args)
		}
	}
	return args
}

// heldModuleSuper is `super` into a method the container has from a module (Array's Enumerable#first): a call on the
// embedded container.
func (f *fctx) heldModuleSuper(n parser.Node, e *entry, args []parser.Node) expr {
	base := f.owner.embedder().Super
	held := TClass{C: base, Args: anyTypes(len(base.TypeParams))}
	if len(f.owner.TypeParams) > 0 {
		held.Args[len(held.Args)-1] = TVar{Name: f.owner.TypeParams[0]}
	}
	block := superBlockNode(n)
	if block == nil && f.blockSig != nil && e.M.Block != nil { // super passes the method's own block on
		if f.m.BlockParam == "" {
			f.errorf(n, "super to %s passes this method's block on: name it (&block)", e.M.Name)
		}
		loc := n.GetLocation()
		block = &parser.BlockArgumentNode{Location: loc, Expression: &parser.LocalVariableReadNode{Location: loc, Name: f.m.BlockParam}}
	}
	return f.callEntry(n, e, expr{x: embeddedSuper(f.owner, goExpr(f.selfCode)), typ: held}, args, block)
}

// superBlockNode is the block written on a super call.
func superBlockNode(n parser.Node) parser.Node {
	switch s := n.(type) {
	case *parser.SuperNode:
		return s.Block
	case *parser.ForwardingSuperNode:
		if s.Block != nil {
			return s.Block
		}
	}
	return nil
}

// superNoParent is super where no parent method is in the closed world: Object's and Class's own (initialize, the
// hooks, respond_to?, method_missing), Class#new, else the compile error.
func (f *fctx) superNoParent(n parser.Node, args *parser.ArgumentsNode, forwarding bool) expr {
	switch f.m.Name {
	case "initialize":
		if e, ok := f.superValueInit(n, args, forwarding); ok {
			return e
		}
		return expr{x: nil, typ: TVoid{}, stmt: true}
	case "respond_to_missing?": // Object's answers false
		return expr{x: goCall("Boolean", "", leaf("false")), typ: f.cls("Boolean")}
	case "is_a?", "kind_of?", "instance_of?":
		if all := f.superArgs(n, args, forwarding); len(all) == 1 && f.m.Name != "instance_of?" {
			self := expr{x: goExpr(f.selfCode), typ: f.selfType, classObj: f.selfClassObj}
			return expr{x: goCall("Boolean", "", goCall("rbIsInstanceOf", "", f.coerce(n, f.genExpr(all[0], nil), TAny{}), f.coerce(n, self, TAny{}))), typ: f.cls("Boolean")}
		}
	case "respond_to?":
		return f.superRespondTo(n, args, forwarding)
	case "inherited", "initialize_dup", "initialize_clone", "initialize_copy", "included", "extended", "prepended", "method_added":
		// Class's and Object's hooks do nothing (decision 232; initialize_copy's copy is done by then, decision 414): an
		// override's super reaches no method, so no slot
		return expr{x: nil, typ: TVoid{}, stmt: true}
	case "method_missing": // Object's raises NoMethodError for the name
		all := f.superArgs(n, args, forwarding)
		if len(all) == 0 {
			f.errorf(n, "super in method_missing needs the method name")
		}
		name := all[0]
		sym := f.coerce(name, f.genExpr(name, f.cls("Symbol")), f.cls("Symbol"))
		// the rest are NoMethodError#args (decision 370)
		at := TClass{C: f.c.classes["Array"], Args: []Type{TAny{}}}
		var loc parser.Location
		switch s := n.(type) {
		case *parser.ForwardingSuperNode:
			loc = s.Location
		case *parser.SuperNode:
			loc = s.Location
		}
		elems := all[1:]
		kh, _ := lastNode(elems).(*parser.KeywordHashNode)
		if kh != nil {
			elems = elems[:len(elems)-1]
		}
		rest := &parser.ArrayNode{Location: loc, Elements: elems}
		arr := f.coerce(rest, f.genExpr(rest, at), at)
		if kh != nil { // keywords are one trailing Hash, none when `**kw` is empty, as MRI passes them
			arr = &ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: &ast.IndexExpr{X: ast.NewIdent("Array"), Index: leaf("any")}, Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("s"), Value: spreadCall(leaf("append"), selX(&ast.ParenExpr{X: arr}, "s"), callOf(ast.NewIdent("rbKwArgs"), f.coerce(kh, f.genExpr(kh, nil), TAny{})))}}}}
		}
		return expr{x: goCall("panic", "", goCall("rbNoMethodArgs", "", goCall("string", "", sym), goExpr(f.selfCode), arr)), typ: TVoid{}, stmt: true, noreturn: true}
	}
	if f.m.isClassNew() {
		return f.superNew(n, f.superArgs(n, args, forwarding))
	}
	if o := f.owner; o != nil && !o.IsModule && o.valueRoot() == nil && slices.Contains(o.allAncestors(), f.c.classes["Struct"]) {
		// `class Base < Struct` with no members: Base.new makes classes, never an instance, so only the copy in each of those runs (decision 624)
		msg := "rugaroo: super in " + o.RubyName + "#" + f.m.Name + " without struct members"
		return expr{x: goCall("panic", "", goCall("NewNotImplementedError", "", goCall("Ref", "", goCall("String", "", strLit(msg))))), typ: TVoid{}, stmt: true, noreturn: true}
	}
	if e, ok := f.strObjSuper(n, f.superArgs(n, args, forwarding)); ok {
		return e
	}
	f.errorf(n, "super: no parent method %s", f.m.Name)
	return expr{}
}

// superBlock is the block `super` passes to m (decision 223): its own literal, else the current method's block, which
// Ruby's super passes on implicitly, else nil when m's block is optional.
func (f *fctx) superBlock(n parser.Node, m *Method, env map[string]Type) ast.Expr {
	var lit parser.Node
	switch s := n.(type) {
	case *parser.SuperNode:
		lit = s.Block
	case *parser.ForwardingSuperNode:
		if s.Block != nil {
			lit = s.Block
		}
	}
	if b, ok := lit.(*parser.BlockNode); ok {
		return f.blockArg(n, m, env, b)
	}
	if ba, ok := lit.(*parser.BlockArgumentNode); ok && !f.isBlockParam(ba.Expression) {
		return f.blockArg(n, m, env, ba) // `super(&:<=)`, `super(&proc)`: as a call's &expr
	}
	if f.iterator {
		f.errorf(n, "super from an iterator (its block returns void) is not supported: Go cannot pass a yield on")
	}
	if f.blockSig != nil {
		return f.forwardClosure(n, m.Block, env)
	}
	if !m.Block.Optional {
		f.errorf(n, "super to %s needs a block, and this method has none to pass on", m.Name)
	}
	return leaf("nil")
}

// superModuleCall is the static call `super` makes to e. When e is a module body whose constraint names Self (`def
// wait = self`), this class's own override returns its interface, so a generic Self param cannot satisfy it (have
// Wait() DelayI, want Wait() Self): the call names the class interface, and a Self result converts back (decision 217).
func (f *fctx) superModuleCall(e *entry, codes []ast.Expr) ast.Expr {
	o := f.owner
	if mentionsVar(e.M.Ret) && !isSelfVar(e.M.Ret) || !f.c.needsIfaceSelf(o, e.Owner) {
		return staticCall(e.M, "", goIdentOr(f.selfCode), codes)
	}
	x := staticCall(e.M, "["+ifaceSelf(o, e)+"]", goIdentOr(f.selfCode), codes)
	if isSelfVar(e.M.Ret) {
		x = goCall("rbAs", "[Self]", x, strLit("self")) // a call, so it stands as a statement too
	}
	return x
}

// needsIfaceSelf reports a module whose constraint only cls's interface satisfies: it names Self, and an inherited
// method answering self answers that interface, not cls's own pointer.
func (c *Compiler) needsIfaceSelf(cls, mod *Class) bool {
	return mod.IsModule && !mod.universal && len(mod.TypeParams) == 0 && !cls.IsModule && cls.isStruct() && len(cls.TypeParams) == 0 && c.constraintNamesSelf(mod)
}

// ifaceSelf is the interface e's module is instantiated at in cls: the class that includes it, whose interface the
// methods cls inherits answer.
func ifaceSelf(cls *Class, e *entry) string {
	if e.Entry != nil && e.Entry.isStruct() && !e.Entry.IsModule {
		return e.Entry.ifaceName()
	}
	return cls.ifaceName()
}

// superArgs is what `super` passes: its arguments, or for a zsuper the
// current params re-read as locals, so genArgs coerces them to the
// parent's types and fills the parent's remaining defaults.
func (f *fctx) superArgs(n parser.Node, args *parser.ArgumentsNode, forwarding bool) []parser.Node {
	if !forwarding {
		if args == nil {
			return nil
		}
		return args.Arguments
	}
	var an []parser.Node
	var kws []parser.Node // zsuper passes keywords on by name
	loc := n.(*parser.ForwardingSuperNode).Location
	var posts []parser.Node // Ruby passes them after *rest, which Params keeps last
	for _, p := range f.m.Params {
		var a parser.Node = &parser.LocalVariableReadNode{Name: p.Name, Location: loc}
		switch {
		case p.Post:
			posts = append(posts, a)
			continue
		case p.KwRest:
			kws = append(kws, &parser.AssocSplatNode{Value: a, Location: loc})
			continue
		case p.Keyword:
			key := &parser.SymbolNode{Location: loc, Unescaped: parser.RubyString{Value: p.Name}}
			kws = append(kws, &parser.AssocNode{Key: key, Value: a, Location: loc})
			continue
		case p.Rest:
			a = &parser.SplatNode{Expression: a, Location: loc}
		}
		an = append(an, a)
	}
	an = append(an, posts...)
	if len(kws) > 0 {
		an = append(an, &parser.KeywordHashNode{Elements: kws, Location: loc})
	}
	return an
}

// genContainerSuper is `super` into a core class's method from its subclass (decision 202): the method on the
// embedded base.
func (f *fctx) genContainerSuper(n parser.Node, e *entry, args *parser.ArgumentsNode, forwarding bool) expr {
	if f.owner == nil || !f.owner.hashBase || e.Owner != f.owner.embedder().Super {
		f.errorf(n, "super into a primitive class method is not supported")
	}
	if e.Owner.RubyName == "Set" && (e.M.Name == "inspect" || e.M.Name == "to_s") { // `#<St: {1}>`: the embedded Set does not know its class (addSetNames)
		named := *e
		named.M = e.Owner.lookup("__inspect_as").M
		e = &named
		name := f.genExpr(&parser.CallNode{Location: n.GetLocation(), Name: "to_s", Receiver: &parser.CallNode{Location: n.GetLocation(), Name: "class", Receiver: &parser.SelfNode{Location: n.GetLocation()}}}, nil)
		args, forwarding = &parser.ArgumentsNode{Location: n.GetLocation(), Arguments: []parser.Node{&exprNode{Node: n, e: name}}}, false
	}
	env := map[string]Type{}
	for k, v := range e.Env {
		env[k] = v
	}
	env["Self"] = f.selfType
	f.owner.containerEnv(env)
	targs := ""
	if st, ok := f.selfType.(TClass); ok {
		for i, p := range st.C.TypeParams {
			if i < len(st.Args) {
				env[p] = st.Args[i]
			}
		}
		targs = f.c.containerTargs(f.owner, st.Args)
	}
	codes, restIdx := f.genArgs(n, e.M, env, f.superArgs(n, args, forwarding), nil)
	withBlock := func(m *Method) []ast.Expr { // the block goes before a rest parameter's values
		at := len(codes)
		if restIdx >= 0 {
			at = restIdx
		}
		return slices.Insert(slices.Clone(codes), at, f.superBlock(n, m, env))
	}
	if e.M.Iterator {
		seq := callOf(ast.NewIdent(freeFuncName(e.M)+targs), append([]ast.Expr{embeddedSuper(f.owner, goExpr(f.selfCode))}, codes...)...)
		return f.superLoop(e, seq, f.superBlock(n, e.M, env))
	}
	if e.M.Block != nil { // Thread#initialize's block (decisions 223, 239)
		codes = withBlock(e.M)
	}
	call := ast.Expr(callOf(ast.NewIdent(freeFuncName(e.M)+targs), append([]ast.Expr{embeddedSuper(f.owner, goExpr(f.selfCode))}, codes...)...))
	if f.c.isDirectMethod(e.M) { // a non-generic base's own Go method: no free func exists
		call = callOf(&ast.SelectorExpr{X: embeddedSuper(f.owner, goExpr(f.selfCode)), Sel: ast.NewIdent(e.M.GoName)}, codes...)
	}
	if tw := f.superBlockForm(n, e); tw != nil { // `super(other)` in a merge! given a block passes it on: the parent's block form when there is one (decision 603)
		with := callOf(ast.NewIdent(freeFuncName(tw.M)+targs), append([]ast.Expr{embeddedSuper(f.owner, goExpr(f.selfCode))}, withBlock(tw.M)...)...)
		base := TClass{C: f.owner.embedder().Super}
		for _, p := range base.C.TypeParams {
			base.Args = append(base.Args, env[p])
		}
		ret := maps.Clone(env)
		ret["Self"] = base
		call = callOf(lineLit("() "+f.c.goType(subst(e.M.Ret, ret)), ifThen(nil, &ast.BinaryExpr{X: leaf("blk"), Op: token.NEQ, Y: leaf("nil")}, retX(with)), retX(call)))
	}
	if tv, ok := e.M.Ret.(TVar); ok && tv.Name == "Self" { // `super` into Set#<<: the subclass object, not its embedded base
		t := f.c.goType(f.selfType)
		return expr{x: callOf(lineLit("() "+t, exprS(call), retX(goExpr(f.selfCode)))), typ: f.selfType}
	}
	if st, ok := f.selfType.(TClass); ok && mergesHeld(st.C, e) {
		return f.heldMerge(n, st, goExpr(f.selfCode), expr{x: call, typ: subst(e.M.Ret, env)})
	}
	return expr{x: call, typ: subst(e.M.Ret, env)}
}

// superBlockForm is the `__<name>_block` form of a container's method that itself takes no block, for a super without
// one of its own in a method that may be given one.
func (f *fctx) superBlockForm(n parser.Node, e *entry) *entry {
	switch s := n.(type) {
	case *parser.SuperNode:
		if ba, ok := s.Block.(*parser.BlockArgumentNode); s.Block != nil && (!ok || !f.isBlockParam(ba.Expression)) { // `super(other, &blk)` passes the method's own on
			return nil
		}
	case *parser.ForwardingSuperNode:
		if s.Block != nil {
			return nil
		}
	}
	if e.M.Block != nil || f.blockSig == nil || f.iterator || f.m == nil || f.m.Block == nil || f.c.isDirectMethod(e.M) {
		return nil
	}
	tw := f.owner.embedder().Super.lookup("__" + overloadBase(e.M.Name) + "_block")
	if tw == nil || tw.Owner != e.Owner || tw.M.Block == nil || len(tw.M.Params) != len(e.M.Params) {
		return nil
	}
	return tw
}

// superValueInit is `super(path)` in initialize of a Pathname (String) subclass: the embedded base is Base.new(path).
func (f *fctx) superValueInit(n parser.Node, args *parser.ArgumentsNode, forwarding bool) (expr, bool) {
	o := f.owner
	if f.m.Name == "initialize" && o != nil && o.hashBase && o.Super.RubyName == "Range" && o.Super.meta != nil && len(f.superArgs(n, args, forwarding)) >= 2 {
		// `super(first, last)` in a Range subclass (rubocop's DirectiveRange): the embedded Range is Range.new's, its
		// bounds untyped as the subclass holds them (decision 444)
		rt := TClass{C: o.Super, Args: []Type{TAny{}}}
		base := expr{x: goExpr(classVar(o.Super)), typ: TClass{C: o.Super.meta}, classObj: true}
		sa := f.superArgs(n, args, forwarding)
		for i, a := range sa {
			if i < 2 {
				sa[i] = &exprNode{Node: a, e: withNode(f.coerce(a, f.genExpr(a, nil), TAny{}), TAny{})}
			}
		}
		built := f.genMethodCall(n, base, "new", sa, nil)
		return expr{x: goExpr(f.selfCode + "." + superField(o.Super) + " = *" + goRender(f.coerce(n, built, rt))), typ: TVoid{}, stmt: true}, true
	}
	if f.m.Name != "initialize" || o == nil || !o.hashBase {
		return expr{}, false
	}
	base := o.embedder().Super
	if e, ok := f.superContainerInit(n, f.superArgs(n, args, forwarding)); ok {
		return e, true
	}
	if base.meta == nil || len(base.TypeParams) > 0 || o.family && !o.valueFamily() || base.mutable() && (base.meta.lookup("new") == nil || base.lookup("initialize") != nil) {
		return expr{}, false
	}
	f.emitStmt(f.moveBase(n, o, goExpr(f.selfCode), f.superArgs(n, args, forwarding), nil))
	return expr{typ: TVoid{}, done: true}, true
}

// superContainerInit is `super(items)`, `super(0)` or `super() { |h, k| ... }` in initialize of a Set or Hash subclass:
// what the core class's own new builds from them moves into self (decision 632). With nothing passed there is nothing to do.
func (f *fctx) superContainerInit(n parser.Node, args []parser.Node) (expr, bool) {
	block := f.superNewBlock(n)
	st, ok := f.selfType.(TClass)
	if !ok { // a family's self is a type variable, its container untyped
		st = TClass{C: f.owner}
	}
	if base := f.owner.embedder().Super; base.RubyName != "Set" && base.RubyName != "Hash" && (base.RubyName != "Array" || len(args) != 2) || len(args) == 0 && block == nil {
		return expr{}, false
	}
	inner, ok := containerInst(st)
	if !ok {
		return expr{}, false
	}
	if inner.C.RubyName != "Set" && len(args) > 0 && !superOwnBlock(n) {
		block = nil // `super(default)` passes initialize's block on, and Ruby takes no Hash.new(default) with one
	}
	f.fillContainer(n, f.owner, goExpr(f.selfCode), inner, args, block)
	return expr{typ: TVoid{}, done: true}, true
}

// superCountOverload is decision 568: a super whose argument count its target cannot take goes to the receiver
// class's `__<name>_<count>`, as a call does (decision 12): a reopened Array#first's bare super reaches
// Enumerable's `__first_0`.
func (f *fctx) superCountOverload(e *entry, sargs []parser.Node) *entry {
	m := e.M
	if e.Owner.GoType != "" || f.m.superTarget != nil || f.m.structDef != nil || strings.HasPrefix(m.Name, "__") {
		return e
	}
	if slices.ContainsFunc(sargs, isSplat) || slices.ContainsFunc(m.Params, func(p Param) bool { return p.Rest }) {
		return e
	}
	if len(sargs) >= requiredArgs(m) && len(sargs) <= len(m.Params) {
		return e
	}
	owner := f.overloadOwner(m, f.selfType)
	if owner == nil {
		return e
	}
	// the twin must sit beside the target: a receiver class's own twin (Range's `__first_0`) is the method the reopening replaced
	if o := owner.lookup("__" + overloadBase(m.Name) + "_" + strconv.Itoa(len(sargs))); o != nil && o.M.Owner == m.Owner {
		return o
	}
	return e
}

// isClassNew: a class's own `def self.new`, or an alias of Class#new, whose super is Class#new.
func (m *Method) isClassNew() bool {
	return m.Owner != nil && m.Owner.metaOf != nil && (m.Name == "new" || m.aliasOf == "new")
}

// superNew is super into Class#new: a new object of the class self is, which only the run time knows, through that
// class's own initialize. A class with no subclass is its own constructor.
func (f *fctx) superNew(n parser.Node, args []parser.Node) expr {
	base := f.owner.metaOf
	block := f.superNewBlock(n)
	family := []*Class{base}
	for i := 0; i < len(family); i++ {
		family = append(family, family[i].Subclasses...)
	}
	perRun := slices.ContainsFunc(family, func(k *Class) bool { return k.isPerRun })
	if len(family) == 1 && !perRun {
		return f.genNew(n, base, args, nil, nil, block)
	}
	ret := TClass{C: base}
	out, cls := f.newTmp(), ""
	f.varDecl(out, f.c.goType(ret), nil)
	if perRun {
		cls = f.newTmp()
	}
	f.openTypeSwitch(cls, goCall("any", "", goExpr(f.selfCode)))
	for _, k := range family {
		if k.meta == nil || !k.isStruct() || k.isTemplate() {
			continue
		}
		f.caseClause(&ast.StarExpr{X: ast.NewIdent(k.meta.Name)})
		obj := f.genNew(n, k, args, nil, nil, block)
		if call, ok := obj.x.(*ast.CallExpr); ok && k.isPerRun { // the object remembers the class object it came from (decision 259)
			obj = withNode(callOf(ast.NewIdent("New"+k.Name+"In"), slices.Insert(slices.Clone(call.Args), 0, ast.Expr(ast.NewIdent(cls)))...), obj.typ)
		}
		f.assignTo(goExpr(out), f.coerce(n, obj, ret))
	}
	f.caseClause(nil) // a generic class's object: never a nil in its place
	f.exprStmt(goCall("panic", "", goCall("NewNotImplementedError", "", goCall("Ref", "", goCall("String", "", strLit("rugaroo: super into Class#new for a generic subclass"))))))
	f.closeBlock()
	return expr{x: goExpr(out), typ: ret}
}

// superOwnBlock reports a super written with a block.
func superOwnBlock(n parser.Node) bool {
	switch s := n.(type) {
	case *parser.SuperNode:
		return s.Block != nil
	case *parser.ForwardingSuperNode:
		return s.Block != nil
	}
	return false
}

// superNewBlock is the block super passes on to initialize: its own, else the method's.
func (f *fctx) superNewBlock(n parser.Node) parser.Node {
	switch s := n.(type) {
	case *parser.SuperNode:
		if s.Block != nil {
			return s.Block
		}
	case *parser.ForwardingSuperNode:
		if s.Block != nil {
			return s.Block
		}
	}
	if f.m.BlockParam != "" {
		return &parser.BlockArgumentNode{Location: n.GetLocation(), Expression: &parser.LocalVariableReadNode{Location: n.GetLocation(), Name: f.m.BlockParam}}
	}
	return nil
}

// splitRespondArgs spells a gem's `respond_to?(*args)` as `respond_to?(args[0], args[1])`: nil is not "include private".
func (f *fctx) splitRespondArgs(args []parser.Node) []parser.Node {
	if len(args) != 1 || !f.lenient() {
		return args
	}
	sp, ok := args[0].(*parser.SplatNode)
	if !ok {
		return args
	}
	if _, isLocal := sp.Expression.(*parser.LocalVariableReadNode); !isLocal {
		return args
	}
	at := func(i string) parser.Node {
		return &parser.CallNode{Location: sp.Location, Receiver: sp.Expression, Name: "[]", Arguments: &parser.ArgumentsNode{Location: sp.Location,
			Arguments: []parser.Node{&exprNode{Node: sp, e: expr{x: intLit(i), typ: f.cls("Integer"), lit: true}}}}}
	}
	return []parser.Node{at("0"), at("1")}
}
