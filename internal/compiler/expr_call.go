package compiler

import (
	"fmt"
	"go/ast"
	"go/token"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// ---- calls

// stringMutators are MRI's in-place String methods without a bang, which rugaroo's immutable Strings lack.
var stringMutators = map[string]bool{"<<": true, "concat": true, "append_as_bytes": true, "[]=": true, "insert": true, "prepend": true, "replace": true, "clear": true, "setbyte": true}

const noEval = "rugaroo compiles the program ahead of time and the binary has no interpreter, so code cannot be built at run time"

// whyUndefined raises the undefined-method error with its reason when the method is one rugaroo leaves out on purpose.
func (f *fctx) whyUndefined(n parser.Node, t TClass, recv expr, name string) {
	if plain := strings.TrimSuffix(name, "!"); t.C.RubyName == "String" && plain != name && t.C.lookup(plain) != nil {
		f.errorf(n, "undefined method %s for String: Strings are immutable in rugaroo, so assign the result of %s instead (decision 136)", name, plain)
	}
	if t.C.RubyName == "String" && stringMutators[name] {
		f.errorf(n, "undefined method %s for String: Strings are immutable in rugaroo; build a new one (s += x, s = s.sub(...)), write into a StringIO (decision 58), or append to (decision 382) or setbyte (decision 395) a String local nothing else holds", name)
	}
	if name == "eval" {
		f.errorf(n, "undefined method eval for %s: %s", recv.typ, noEval)
	}
}

// genKernelIntrinsic handles the receiverless calls the compiler builds itself.
func (f *fctx) genKernelIntrinsic(n *parser.CallNode, expected Type) (expr, bool) { //nolint:cyclop // one case per intrinsic
	switch n.Name {
	case "raise", "fail":
		return f.genRaise(n), true
	case "require_relative", "require":
		return f.genInMethodRequire(n), true
	case "__method__", "__callee__":
		if n.Arguments != nil || n.Block != nil {
			return expr{}, false
		}
		return f.genMethodName(n), true
	case omittedArg:
		i, ok := callArgs(n)[0].(*parser.IntegerNode)
		if !ok || f.m == nil {
			return expr{}, false
		}
		return withNode(goExpr(fmt.Sprintf("Boolean(rbArgc <= %d)", i.Value)), f.cls("Boolean")), true
	case "__dir__":
		if n.Arguments != nil || n.Block != nil {
			return expr{}, false
		}
		return expr{x: callOf(goExpr(f.c.sourceDirVar(f.f.Name))), typ: f.cls("String")}, true
	case "lambda", "proc":
		if bn, ok := n.Block.(*parser.BlockNode); ok && n.Arguments == nil {
			return f.genLambda(n, bn, bn.Parameters, expected), true
		}
		if ba, ok := n.Block.(*parser.BlockArgumentNode); ok && n.Arguments == nil {
			if sym, ok := ba.Expression.(*parser.SymbolNode); ok {
				bn := symLambda(sym, ba.Location)
				return f.genLambda(n, bn, bn.Parameters, expected), true
			}
		}
		if e, ok := f.procBlockArgCall(n, expected); ok {
			return e, true
		}
		f.errorf(n, "%s needs a literal block", n.Name)
	case "block_given?":
		if n.Arguments != nil || n.Block != nil {
			break
		}
		switch {
		case f.m.optionalBlockLocal() != "":
			c, _ := f.condX(n)
			return expr{x: goCall("Boolean", "", c), typ: f.cls("Boolean")}, true
		case f.m != nil && f.m.Block != nil: // a required block (or an iterator's loop body) is always there
			return expr{x: goCall("Boolean", "", leaf("true")), typ: f.cls("Boolean")}, true
		}
		return expr{x: goCall("Boolean", "", leaf("false")), typ: f.cls("Boolean")}, true
	case allocateCall:
		if f.owner == nil || f.owner.metaOf == nil || !f.owner.metaOf.isRunClass {
			return expr{}, false
		}
		return f.genRunAllocate(n), true
	case "alias_method":
		if f.c.dmSites[n] {
			return f.definedName(n, callArgs(n), expected), true // boot made its alias (decision 330)
		}
		return f.genSelfAlias(n, expected)
	case "private", "public", "protected":
		return f.genVisibility(n, expected)
	case "define_method", "define_singleton_method":
		if f.c.dmSites[n] { // boot made its methods defs (decision 198)
			return f.definedName(n, callArgs(n), expected), true
		}
		if rec := f.c.smSites[n]; rec != nil {
			return f.genExpr(rec, expected), true
		}
		f.errorf(n, "%s is not supported", n.Name)
	case "send", "__send__", "public_send":
		if len(callArgs(n)) == 0 {
			f.errorf(n, "%s needs a method name", n.Name)
		}
		return f.genSend(n, expr{x: goExpr(f.selfCode), typ: f.selfType, classObj: f.selfClassObj}, n.Name, callArgs(n), n.Block), true // `send(:x)` is self's
	case "binding", "method_missing":
		if f.ownBinding(n) {
			return expr{}, false
		}
		f.errorf(n, "%s is not supported", n.Name)
	}
	return expr{}, false
}

// definedName is the value of a define_method or alias_method boot already ran: the method's name, where a Symbol is wanted (a signature's
// `-> Symbol`; decision 651), else nil.
func (f *fctx) definedName(n *parser.CallNode, args []parser.Node, expected Type) expr {
	k := classOf(expected)
	if k == nil || k.RubyName != "Symbol" || len(args) == 0 || isSplat(args[0]) {
		return expr{x: leaf("nil"), typ: TNil{}, lit: true}
	}
	if _, ok := args[0].(*parser.SymbolNode); ok {
		return f.genExpr(args[0], expected)
	}
	return f.genExpr(&parser.CallNode{Location: n.Location, Receiver: args[0], Name: "to_sym"}, expected)
}

// genSelfAlias is a gem's `alias_method :x, :x`, which only quiets MRI's redefinition warning: its name.
func (f *fctx) genSelfAlias(n *parser.CallNode, expected Type) (expr, bool) {
	args := callArgs(n)
	if !f.lenient() || len(args) != 2 || !allLiteralNames(args) {
		return expr{}, false
	}
	a, _ := symbolName(args[0])
	if b, _ := symbolName(args[1]); a == "" || a != b {
		return expr{}, false
	}
	return f.genExpr(args[0], expected), true
}

// genVisibility is a gem's class method changing a method it just made (`define_method(meth, &block); private meth`):
// boot's record of that method has the visibility it ended with, and the call answers its arguments (decision 612).
func (f *fctx) genVisibility(n *parser.CallNode, expected Type) (expr, bool) {
	args := callArgs(n)
	if !f.lenient() || len(args) == 0 {
		return expr{}, false
	}
	if !allLiteralNames(args) {
		inClass := f.c.booted && f.m != nil && f.owner != nil && (f.owner.metaOf != nil || f.owner.IsModule)
		if !inClass || len(args) != 1 || isSplat(args[0]) || !f.ownVisibility(n.Name) {
			return expr{}, false
		}
		return f.genExpr(args[0], expected), true
	}
	if !f.c.evalDefines(args) { // the methods a string eval beside it made (decision 204)
		return expr{}, false
	}
	if len(args) == 1 {
		return f.genExpr(args[0], expected), true
	}
	e := f.genExpr(&parser.ArrayNode{Location: n.Location, Elements: args}, expected)
	tmp := f.newTmp()
	f.define(goExpr(tmp), nodeOf(e))
	f.assignTo(leaf("_"), goExpr(tmp)) // mostly a statement
	return expr{x: goExpr(tmp), typ: e.typ, done: true}, true
}

// ownVisibility reports that name (private, public) is Module's here, not a method of self's own.
func (f *fctx) ownVisibility(name string) bool {
	e := f.resolve(f.selfType, name)
	return e == nil || e.M.File != nil && e.M.File.isPrelude()
}

// ownBinding is a receiverless `binding` the class defines itself (rubocop-ast's NodePattern::Compiler keeps a Binding
// of its own as an attr_reader): an ordinary call, where Kernel#binding is unsupported.
func (f *fctx) ownBinding(n *parser.CallNode) bool {
	if n.Name != "binding" {
		return false
	}
	e := f.resolve(f.selfType, n.Name)
	return e != nil && e.M.File != nil && !e.M.File.isPrelude()
}

// genKernelCall compiles a receiverless call, or `Kernel.x` for one of Kernel's module functions, as a Kernel intrinsic when it is one (decision 139).
func (f *fctx) genKernelCall(n *parser.CallNode, expected Type) (expr, bool) {
	if n.Receiver == nil && f.owner == nil && f.m == nil && (n.Name == "public" || n.Name == "private") && n.Block == nil &&
		!slices.ContainsFunc(callArgs(n), func(a parser.Node) bool { _, sym := a.(*parser.SymbolNode); return !sym }) {
		// main's `public`/`private`: top-level defs are private methods of Object already, and rugaroo calls them only
		// receiverless, so a visibility switch there changes nothing it compiles (decision 364)
		return expr{x: leaf("nil"), typ: TNil{}, lit: true}, true
	}
	if n.Receiver == nil {
		return f.genKernelIntrinsic(n, expected)
	}
	if args := callArgs(n); isTopConst(n.Receiver, "Kernel") && n.Name == "methods" && len(args) == 1 && n.Block == nil {
		if _, no := args[0].(*parser.FalseNode); no { // `Kernel.methods(false)` (rubocop's KERNEL_METHODS): its module functions, MRI's list in MRI's order (decision 444)
			return expr{x: namesLit("Symbol", kernelMethodsMRI), typ: TClass{C: f.c.classes["Array"], Args: []Type{f.cls("Symbol")}}}, true
		}
	}
	runtimeRequire := n.Name == "require" && f.c.methodRequiresRuntime && !f.f.isPrelude() // `Kernel.require path` (decision ***)
	if !isTopConst(n.Receiver, "Kernel") || !kernelModuleNames[n.Name] && !runtimeRequire || n.Name == "require" && !runtimeRequire || n.Name == "require_relative" {
		return expr{}, false
	}
	t := f.probeType(n.Receiver, nil)
	if !kernelMeta(t) {
		return expr{}, false
	}
	bare := *n
	bare.Receiver = nil
	return f.genKernelIntrinsic(&bare, expected)
}

// genFrozenLiteral is `{...}.freeze` or `[...].freeze` where a type is expected: freeze answers its receiver, so the
// literal is built as that type (Homebrew's `T.let({ alpine: ->(query) { ... } }.freeze, T::Hash[Symbol, T.proc...])`
// types each lambda's parameter).
func (f *fctx) genFrozenLiteral(n *parser.CallNode, expected Type) (expr, bool) {
	if n.Name != "freeze" || expected == nil || n.Block != nil || len(callArgs(n)) > 0 {
		return expr{}, false
	}
	switch n.Receiver.(type) {
	case *parser.HashNode, *parser.ArrayNode:
	default:
		return expr{}, false
	}
	lit := f.genExpr(n.Receiver, expected)
	frozen := *n
	frozen.Receiver = &exprNode{Node: n.Receiver, e: lit}
	return f.genCall(&frozen, nil), true
}

func (f *fctx) genCall(n *parser.CallNode, expected Type) expr {
	if e, ok := f.recAbsent(n); ok {
		return e
	}
	defer f.orderOperands(n)()
	e := f.genCall0(n, expected)
	if t := f.recRead(n); t != nil && !typeEq(e.typ, t) && (isAny(stripOpt(e.typ)) || e.nilable) {
		// a record's field (infer_record.go): the untyped value read, converted to what every source put there
		return withNode(f.coerce(n, e, t), t)
	}
	if t := f.caughtType(n); t != nil && isAny(e.typ) {
		return withNode(f.coerce(n, e, t), t)
	}
	return e
}

func (f *fctx) genCall0(n *parser.CallNode, expected Type) expr {
	defer f.afterCall(n) // after the arguments, which still read narrowed ivars
	n = f.eachBang(f.arrayOfToA(f.strRead(f.indexNew(f.encRewrite(n)))))
	if e, ok := f.strCall(&n); ok {
		return e
	}
	if e, ok := f.genFusedIndexAssign(n); ok {
		return e
	}
	if e, ok := f.hoistedStrCall(n); ok {
		return e
	}
	if e, ok := f.genCallRewrite(n, expected); ok {
		return e
	}
	if e, ok := f.genFrozenLiteral(n, expected); ok {
		return e
	}
	if e, ok := f.mapFlatten(n, expected); ok {
		return e
	}
	if e, ok := f.deepCopy(n); ok {
		return e
	}
	if e, ok := f.lenientCall(n); ok {
		return e
	}
	if e, ok := f.genCallForm(n, expected); ok {
		return e
	}
	if strings.HasSuffix(n.Name, "=") && (n.Receiver == nil || isSelf(n.Receiver)) {
		f.unnarrow(attrNarrowKey(strings.TrimSuffix(n.Name, "=")))
	}
	if e, ok := f.genERBCall(n); ok {
		return e
	}
	if err, ok := f.c.anonErrors[n]; ok {
		panic(err)
	}
	if e, ok := f.genClassLiteral(n, expected); ok {
		return e
	}
	if cls := f.classRef(classMakerRecv(n)); cls != nil {
		if err, bad := f.c.badClasses[cls]; bad {
			panic(err)
		}
		if e, ok := f.genSpecialClassCall(n, cls, expected); ok {
			return e
		}
		// Direct constructor unless Foo defines self.new; Hash is the one @go_type class with a Go constructor (NewHash).
		// A generic @go_type class's own self.new takes arguments; bare `.new` is its annotated zero value.
		if f.useGenNew(cls, n) {
			return f.genNew(n, cls, callArgs(n), nil, expected, n.Block)
		}
		if cls.meta == nil {
			f.errorf(n, "%s has no class methods", cls.RubyName)
		}
		recv := expr{x: goExpr(classVar(cls)), typ: TClass{C: cls.meta}, classObj: true}
		return f.genMethodCall(n, recv, n.Name, callArgs(n), n.Block)
	}
	if n.IsSAFE_NAVIGATION() {
		return f.genSafeNav(n)
	}
	var recv expr
	switch {
	case (n.Receiver == nil || isSelf(n.Receiver)) && f.dynSelfCall(n.Name):
		recv = expr{x: goCall("any", "", goExpr(f.selfCode)), typ: TAny{}}
	case n.Receiver == nil:
		recv = expr{x: goExpr(f.selfCode), typ: f.selfType, classObj: f.selfClassObj}
	default:
		recv = f.storeReceiver(n, expected)
	}
	if raisesFirst(recv) { // `Missing.record(x)`: the NameError comes first (decision 363)
		if n.Arguments != nil {
			f.useDefinedLocals(n.Arguments) // x's last write is not a wasted one
		}
		return recv
	}
	f.noteElems(n)
	n = f.boxOverDefault(n)
	n = f.tallyInto(n, recv.typ)
	f.widenIvarElem(n)
	if e, ok := f.genInstanceEval(n, recv); ok {
		return e
	}
	if v, ok := f.iterCallValue(n, recv); ok {
		return v
	}
	return f.looseShownRead(n, recv, func() expr { return f.genMethodCall(n, recv, n.Name, callArgs(n), n.Block) })
}

func (f *fctx) genSafeNav(n *parser.CallNode) expr {
	return f.genSafeNavWith(n, func(inner expr) expr { return f.genMethodCall(n, inner, n.Name, callArgs(n), n.Block) })
}

// genSafeNavWith is genSafeNav, call making the call on the rest of the receiver.
func (f *fctx) genSafeNavWith(n *parser.CallNode, call func(expr) expr) expr {
	recv := f.genExpr(n.Receiver, nil)
	if isNil(recv.typ) || isClass(recv.typ, "NilClass") { // always nil: MRI runs neither the arguments nor the block
		f.discard(f.valueOf(recv))
		if n.Arguments != nil {
			f.useDefinedLocals(n.Arguments)
		}
		if n.Block != nil {
			f.useDefinedLocals(n.Block)
		}
		return expr{x: leaf("nil"), typ: TNil{}, lit: true}
	}
	return f.safeOn(n, recv, call)
}

// safeOn is `recv&.` then what on answers for the rest of recv, nil when recv is nil.
func (f *fctx) safeOn(n parser.Node, recv expr, on func(expr) expr) expr {
	u, nilUnion := recv.typ.(TUnion)
	nilUnion = nilUnion && slices.ContainsFunc(u.Members, isNil)
	if !isOpt(recv.typ) && !isAny(recv.typ) && !nilUnion {
		return on(recv)
	}
	rt := f.newTmp()
	inner := expr{x: goExpr(rt), typ: recv.typ} // an untyped nil is nil too
	if o, ok := recv.typ.(TOpt); ok {
		inner = withDeref(goExpr(rt), o, expr{typ: o.Elem, bin: recv.bin, binDeps: recv.binDeps, enc: recv.enc})
	}
	if nilUnion { // `@url&.to_s` of a String | URL | nil: a union holds nil as Go's nil, and the call sees the rest
		inner = expr{x: goExpr(rt), typ: unionOf(slices.DeleteFunc(slices.Clone(u.Members), isNil)...)}
	}
	call := func() expr { return on(inner) }
	probe, once := f.genOperandOnce(call)
	if vt := stripOpt(probe.e.typ); isVoid(vt) || isNil(vt) { // also a union whose members' calls are void or nil (`error_pipe&.close`)
		f.openIf(&ast.AssignStmt{Lhs: []ast.Expr{goIdentOr(rt)}, Tok: token.DEFINE, Rhs: []ast.Expr{headInit(recv.x)}}, optNotNil(goExpr(rt), recv.typ))
		f.indent++
		e := f.operandAgain(probe, once, call)
		f.emitExprStmt(n, e)
		f.indent--
		f.closeBlock()
		return expr{x: nil, typ: TVoid{}, stmt: true}
	}
	resT := optOf(probe.e.typ)
	tmp := f.newTmp()
	f.varDecl(tmp, f.c.goType(resT), nil)
	f.openIf(&ast.AssignStmt{Lhs: []ast.Expr{goIdentOr(rt)}, Tok: token.DEFINE, Rhs: []ast.Expr{headInit(recv.x)}}, optNotNil(goExpr(rt), recv.typ))
	f.indent++
	e := f.operandAgain(probe, once, call)
	f.assignTo(goExpr(tmp), f.coerce(n, e, resT))
	f.indent--
	f.closeBlock()
	return expr{x: goExpr(tmp), typ: resT}
}

// resolve finds the method entry for name on a receiver type, or nil.
// Top-level defs are private methods on Object, so a receiver-less call
// anywhere can reach them.
func (f *fctx) resolve(recvT Type, name string) *entry {
	var e *entry
	switch t := recvT.(type) {
	case TStrBuf:
		return nil
	case TClass:
		e = t.C.lookup(name)
	case TVar:
		if t.Name == "Self" && f.owner != nil {
			e = f.owner.lookup(name)
		}
	case TAny, TFunc, TNil, TOpt, TTuple, TUnion, TVoid: // no class here to look in: only a top-level def can answer
	}
	if e == nil || f.c.topOverKernel(e, name) {
		if td := f.c.topDefs[name]; td != nil {
			e = &entry{M: td}
		}
	}
	if e != nil {
		f.c.inferRet(e.M)
	}
	return e
}

// raisesFirst is a receiver whose evaluation raises (a constant nothing defines, decision 363): the call is never made.
// isConstReadAny is rbConstRead[any], built as an index or held as one leaf.
func isConstReadAny(x ast.Expr) bool {
	if ix, ok := x.(*ast.IndexExpr); ok {
		return isIdent(ix.X, "rbConstRead") && isIdent(ix.Index, "any")
	}
	return isIdent(x, "rbConstRead[any]")
}

func raisesFirst(recv expr) bool {
	if recv.noreturn && recv.stmt {
		return true
	}
	c, ok := goX(recv).(*ast.CallExpr)
	r := ok && len(c.Args) > 2 && isConstReadAny(c.Fun) && isIdent(c.Args[0], "false") && isIdent(c.Args[1], "nil")
	return r
}

// coreEach is a core each-like iterator, whose value is its receiver (decision 365).
func coreEach(m *Method) bool {
	name := m.Name
	switch {
	case name == "__mod_block":
		name = "%"
	case strings.HasPrefix(name, "__step_"):
		name = "step"
	case strings.HasSuffix(name, "_view"): // `__each_cons_view` (decision 386)
		name = strings.TrimSuffix(strings.TrimPrefix(name, "__"), "_view")
	}
	return (eachReturnsSelf[name] || coreReturnsSelf[name]) && m.File != nil && m.File.isPrelude() && isVoid(m.Ret)
}

// topOverKernel reports a Kernel method a top-level def of the same name hides: the def is Object's, ahead of Kernel
// in every ancestry (decision 363).
func (c *Compiler) topOverKernel(e *entry, name string) bool {
	return e.Owner != nil && e.Owner.RubyName == "Kernel" && c.topDefs[name] != nil
}

// storeNames are the Hash and Array methods that put their arguments in the container: a gem's untyped value converted
// there could hold another class at run time, while a converted lookup key (`@nodes.delete(elem)`) only raises
// TypeError where MRI answers nil (ponytail).
var storeNames = map[string]bool{"<<": true, "push": true, "append": true, "unshift": true, "prepend": true, "insert": true, "[]=": true, "store": true, "fill": true, "concat": true, "replace": true, "merge!": true, "update": true}

// genMethodCall dispatches a call on an already-generated receiver.
func (f *fctx) genMethodCall(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) expr {
	block = f.c.spreadBlock(f.yieldRecv(recv.typ), name, args, block)
	name = f.c.calledName(f.f, recv.typ, n, name)
	if w := structIndexWriter(recv.typ, name, args); w != "" {
		name, args = w, args[1:]
	}
	if e, ok := f.pValue(n, recv, name, args, block); ok {
		return e
	}
	if e, ok := f.encCall(n, recv, name, args, block); ok {
		return e
	}
	if e, ok := f.lastMatchCall(n, recv, name, args, block); ok {
		return e
	}
	e := f.genMethodCall0(n, recv, name, args, block)
	if isUnknown(recv.typ) && isAny(e.typ) && f.c.unknownNow() {
		// whatever a value not known yet answers untyped is not known yet either: `@lexer.class.lex_en_start` while
		// @lexer waits for its type (an intrinsic like `class` answered a plain untyped value, which stuck)
		e.typ = TAny{Unknown: true}
	}
	return e
}

func (f *fctx) genMethodCall0(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) expr { //nolint:cyclop // one step per case
	if tc, ok := recv.typ.(TClass); ok && name == "===" && len(args) == 1 && block == nil && tc.C.lookup("===") == nil && tc.C.lookup("==") != nil && tc.C.lookup("method_missing") == nil && tc.C.lookup("__getobj__") == nil {
		// Object#===: a class without its own case equality compares with == (as `when` does, genWhenTest); one that
		// forwards what it lacks (method_missing, a Delegator) forwards this too
		name = "=="
	}
	f.noteBaseCall(n, recv.typ, name)
	f.strContainerCall(n, recv, name)
	if isStrBuf(recv.typ) && f.strOn() { // a call that is not written as one (`s += x`, a `when`): a read of the snapshot
		if strBufDeny[name] || strAppendFamily[name] || strSelfReturns[name] || block != nil || strRecvKept[fmt.Sprintf("%s/%d", name, len(args))] != "" || strRecvKept[name] != "" {
			f.strErrorf(n, "%s on a mutable String (decision 543) is not supported here; call it on a copy (`.dup`)", name)
		}
		recv = f.strSnap(recv)
	}
	if f.strViewPop > 0 {
		f.strViewPop--
		defer func() { f.strViewOK-- }()
	}
	if storeNames[name] && (isClass(recv.typ, "Hash") || isClass(recv.typ, "Array")) {
		f.storing++
		saved := f.openStore
		f.openStore = f.openCallStore(n, recv.typ, name, args)
		defer func() { f.storing--; f.openStore = saved }()
	}
	if name == "__getobj__" && len(args) == 0 && block == nil {
		return f.getobjCall(n, recv)
	}
	if name == "equal?" && len(args) == 1 {
		f.checkSameObject(n, recv, args[0])
	}
	if k := f.valueAnnRecv(recv); k != nil && slices.Contains(valueOps, name) {
		f.errorf(n, "%s on %s, a # @value class: its copies have no identity and cannot be changed (decision 441)", name, k.RubyName)
	}
	f.untypedCurry(n, recv, name)
	if e, ok := f.lenientLookup(n, recv, name, args, block); ok {
		return e
	}
	if e, ok := f.nilSpaceship(n, recv, name, args, block); ok {
		return e
	}
	if e, ok := f.gemCallValue(n, recv, name, args, block); ok {
		return e
	}
	if e, ok := f.moduleLabelCall(n, recv, name, args, block); ok {
		return e
	}
	return f.genMethodCall1(n, recv, name, args, block)
}

// checkSameObject refuses `a.equal?(b)` in the program's own code where a and b are the same container class with other
// element types. Each is its own Go type, so where Ruby holds one object the program holds a converted copy beside it,
// and the answer would be false whatever Ruby says (decision 526).
func (f *fctx) checkSameObject(n parser.Node, recv expr, arg parser.Node) {
	a, ok := stripOpt(recv.typ).(TClass)
	if !ok || len(a.Args) == 0 || !f.c.userFile(f.f) {
		return
	}
	b, ok := stripOpt(f.probeType(arg, nil)).(TClass)
	if ok && a.C == b.C && !typeEq(a, b) {
		f.errorf(n, "equal? compares %s with %s: of two element types, so one is a converted copy and never the other; give both one type (`#: T`)", a, b)
	}
}

// gemCallValue is a gem call whose value MRI decides when it runs (decision 444): `<=>` of Arrays, nil where two
// elements do not compare, and flat_map of a block that answers an Array or one value.
func (f *fctx) gemCallValue(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) (expr, bool) {
	if !f.lenient() {
		return expr{}, false
	}
	if name == "<=>" && len(args) == 1 && block == nil && f.lenient() && isClass(recv.typ, "Array") && f.resolve(recv.typ, "__cmp_try") != nil {
		return f.genMethodCall1(n, recv, "__cmp_try", args, nil), true // nil for elements that do not compare, which gem code reads (decision 444)
	}
	if name == "<=>" && len(args) == 1 && block == nil && f.lenient() && isAny(recv.typ) {
		// an untyped receiver that is an Array when it runs: the same nil (decision 444)
		r, a := f.newTmp(), f.newTmp()
		f.define(goExpr(r), nodeOf(recv))
		f.define(goExpr(a), f.coerce(args[0], f.genExpr(args[0], nil), TAny{}))
		rest := f.genMethodCall1(n, expr{x: goExpr(r), typ: TAny{}}, name, []parser.Node{&exprNode{Node: args[0], e: expr{x: goExpr(a), typ: TAny{}}}}, nil)
		test := define([]ast.Expr{id("x"), id("ok")}, assertX(goCall("rbUnbox", "", goExpr(r)), "Array_Any"))
		arr := retX(goCall("rbArrayCmpTryAny", "", methodCall(id("x"), "_ToAny"), goExpr(a)))
		code := lineLit("() any", ifThen(test, id("ok"), arr), retX(f.coerce(n, rest, TAny{})))
		return expr{x: callOf(code), typ: TAny{}}, true
	}
	if _, lit := block.(*parser.BlockNode); lit && name == "flat_map" && len(args) == 0 && f.lenient() && !f.heldAsAny(recv.typ) {
		// a gem block that answers an Array or one value, known when it runs (rubocop-ast's MlhsNode#assignments answers a
		// node or a nested list): the twin appends what is no Array, as MRI does (decision 444)
		var typed expr
		err := f.probeErr(func() { typed = f.genMethodCall1(n, recv, name, args, block) })
		if tc, ok := typed.typ.(TClass); err != nil || ok && len(tc.Args) == 1 && isAny(tc.Args[0]) {
			if f.resolve(recv.typ, "__flat_map_untyped") != nil {
				return f.genMethodCall1(n, recv, "__flat_map_untyped", args, block), true
			}
		}
	}
	return expr{}, false
}

// moduleLabelCall is `mod.deprecate_constant(:X)`, which warns only with Warning[:deprecated], off by default, and
// `mod.set_temporary_name(s)`, as direct calls: as methods of Module, a gem's call on an untyped module (Roda's and Sequel's
// helpers) put both on every class object, 1 in 10 functions of example 147 (decision 615).
func (f *fctx) moduleLabelCall(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) (expr, bool) {
	if name != "deprecate_constant" && (name != "set_temporary_name" || len(args) != 1) || len(args) == 0 || block != nil || slices.ContainsFunc(args, isSplat) {
		return expr{}, false
	}
	k := classOf(recv.typ)
	isMod := isAny(recv.typ) || k != nil && (k.metaOf != nil || k.RubyName == "Module" || k.RubyName == "Class")
	if !isMod || f.c.programTakes(name, len(args)) {
		return expr{}, false
	}
	call := []ast.Expr{f.coerce(n, recv, TAny{})}
	for _, a := range args {
		call = append(call, f.coerce(a, f.genExpr(a, nil), TAny{}))
	}
	fn := map[string]string{"deprecate_constant": "rbDeprecateConstant", "set_temporary_name": "rbSetTemporaryName"}[name]
	return expr{x: goCall(fn, "", call...), typ: TAny{}}, true
}

// programTakes reports whether a method of the program (not the prelude) called name takes argc arguments.
func (c *Compiler) programTakes(name string, argc int) bool {
	return c.programDefines(name) && slices.ContainsFunc(c.classList, func(cls *Class) bool {
		return slices.ContainsFunc(cls.MethodList, func(m *Method) bool {
			req, most := arity(m)
			return m.Name == name && (m.File == nil || !m.File.isPrelude()) && argc >= req && (most < 0 || argc <= most)
		})
	})
}

// getobjCall is `__getobj__`, typed by what the delegator wraps when delegateType knows it (decision 284).
func (f *fctx) getobjCall(n parser.Node, recv expr) expr {
	x := f.genMethodCall1(n, recv, "__getobj__", nil, nil)
	cls := classOf(recv.typ)
	if isSelfVar(recv.typ) {
		cls = f.owner
	}
	if dt := f.c.delegateType(cls); dt != nil && isAny(x.typ) {
		return withNode(f.coerce(n, x, dt), dt)
	}
	return x
}

// valueNewArgs is `klass.new(a: 1)` on a held Struct/Data class: keywords by member, as genNew's, or the twin that maps
// a splat at run time (decision 549).
func (f *fctx) valueNewArgs(n parser.Node, recv expr, args []parser.Node) (string, []parser.Node) {
	meta := f.metaOfType(recv.typ)
	if meta == nil || len(meta.metaOf.Subclasses) > 0 {
		return "new", args
	}
	if vr := meta.metaOf.valueRoot(); vr != nil && generatedInit(meta.metaOf) {
		if kwHasSplat(args) && !f.inValueGen() {
			return "__kw_new", args
		}
		return "new", f.keywordMembers(n, vr, args)
	}
	kw, splat, ok := dataKeywords(meta.metaOf, args)
	switch {
	case splat:
		return "__pos_new", args
	case ok:
		return "new", kw
	}
	return "new", args
}

func (f *fctx) genMethodCall1(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) expr {
	if _, ok := recv.typ.(TVoid); ok { // a void call's value is nil, as in Ruby: run it, then call on nil (decision 119)
		recv = f.voidAsNil(recv)
	}
	if e, ok := f.genIntrinsic(n, recv, name, args, block); ok {
		return e
	}
	if e, ok := f.sureTakeCall(n, recv, name, args, block); ok {
		return e
	}
	if x, ok := f.bignumFallback(recv, name); ok {
		return f.genMethodCall(n, x, name, args, block)
	}
	if e, ok := f.lenientMember(n, recv, name, args); ok {
		return e
	}
	if f.readsCoreVoid(n, recv, name, block) { // whichever override runs answers its own value
		return f.genDynCall(n, recv, name, args)
	}
	if name == "new" {
		name, args = f.valueNewArgs(n, recv, args)
	}
	if e, ok := f.classObjCall(n, recv, name, args, block); ok {
		return e
	}
	f.checkEncodingNames(n, recv, name, args)
	if recv.view != nil && block == nil {
		if e, ok := f.viewCall(n, recv, name, args); ok {
			return e
		}
	}
	if len(args) > 0 && !isUnion(recv.typ) && slices.ContainsFunc(args, f.readsUnionLocal) {
		// an argument over a union local may need unionArgCall: generated once
		// here, the failed dispatch and the retry reuse it instead of each
		// regenerating the subtree (exponential in its nesting otherwise)
		args = f.pinArgs(args, len(args))
	}
	if len(args) > 0 && !isUnion(recv.typ) && !allLiteral(args) {
		// a union argument the method does not take as it is: once per member (decision 150)
		var e expr
		err := f.attempt(func() { e = f.dispatch(n, recv, name, args, block) })
		if err == nil {
			return f.narrowRaises(name, args, e)
		}
		if e, ok := f.unionArgCall(n, recv, name, args, block); ok {
			return e
		}
		if f.lenient() && block == nil && f.unionArm == 0 { // gem code: matched per call at run time, as MRI does
			return f.genDynCall(n, recv, name, args)
		}
		panic(*err)
	}
	return f.narrowRaises(name, args, f.dispatch(n, recv, name, args, block))
}

// narrowRaises types `assert_raises(K) { }` and `_ { }.must_raise(K)` with
// one class literal as K, not Exception (decision 116, #37): the result is
// an exception the assertion checked is a K, so the Go type assertion
// cannot fail.
func (f *fctx) narrowRaises(name string, args []parser.Node, e expr) expr {
	want, ok := f.c.raisesType(name, args, e.typ, f.classRef)
	if !ok {
		return e
	}
	return expr{x: &ast.TypeAssertExpr{X: &ast.ParenExpr{X: xOf(e)}, Type: f.c.goTypeX(want)}, typ: want, assert: true}
}

// raisesType is narrowRaises' type: K for a call of name with the one argument K, a class below Exception that
// classRef names, whose result got is an Exception. The type graph gives the call the same type (decision 579).
func (c *Compiler) raisesType(name string, args []parser.Node, got Type, classRef func(parser.Node) *Class) (Type, bool) {
	if name != "assert_raises" && name != "must_raise" || len(args) != 1 {
		return nil, false
	}
	exc := c.classes["Exception"]
	if g, ok := got.(TClass); !ok || g.C != exc {
		return nil, false
	}
	cls := classRef(args[0])
	if cls == nil || cls == exc || !cls.isSubclassOf(exc) {
		return nil, false
	}
	return TClass{C: cls}, true
}

// genBareName is a receiverless, argumentless call that names a narrowed
// attribute, or a caller's local inside a template parsed on its own
// (decision 111).
func (f *fctx) genBareName(n *parser.CallNode, expected Type) (expr, bool) {
	if n.Receiver != nil || n.Arguments != nil || n.Block != nil {
		return expr{}, false
	}
	if v := f.scope.lookup(attrNarrowKey(n.Name)); v != nil {
		return expr{x: goExpr(v.goName), typ: v.typ}, true
	}
	if f.erbDepth > 0 && f.visibleLocal(n.Name) != nil {
		return f.genExpr(&parser.LocalVariableReadNode{Name: n.Name, Location: n.Location}, expected), true
	}
	return expr{}, false
}

// genSpecialClassCall is the class-method calls the compiler answers itself: Ractor.new (decision 103), ERB.new (decision 111) and URI.open (decision 134).
func (f *fctx) genSpecialClassCall(n *parser.CallNode, cls *Class, expected Type) (expr, bool) {
	switch {
	case cls.RubyName == "Ractor":
		return f.genRactorCall(n, cls)
	case cls.RubyName == "URI" && n.Name == "open":
		return f.genOpenURI(n, nil, "open", callArgs(n), n.Block), true
	case cls.RubyName == "ERB" && n.Name == "new":
		f.c.erbNewTemplate(f.f, n) // checked here; the object only marks the template
		return expr{x: goCall("NewERB", ""), typ: TClass{C: cls}, ctor: true}, true
	case n.Name == "new" && cls.RubyName == "Proc" && n.Block != nil:
		if bn, ok := n.Block.(*parser.BlockNode); ok && n.Arguments == nil { // Proc.new { } is proc { }
			return f.genLambda(n, bn, bn.Parameters, expected), true
		}
		if ba, ok := n.Block.(*parser.BlockArgumentNode); ok && n.Arguments == nil {
			if e, ok := f.procFromBlockArg(n, ba, expected); ok {
				return e, true
			}
		}
		f.errorf(n, "Proc.new needs a literal block or a Proc")
	case n.Name == "new" && cls.universal && !cls.IsModule:
		// a plain object, made to be unique: specs compare it by identity (#56)
		return f.plainObjectNew(n, cls, len(callArgs(n))), true
	case n.Name == "new" && cls.isSubclassOf(f.c.classes["BasicSocket"]) && cls.lookup("initialize") == nil:
		// a socket object is only made with its handle: BasicSocket/IPSocket/Socket.new would be a nil one (decision 135)
		if cls.isSubclassOf(f.c.classes["Socket"]) {
			f.errorf(n, "Socket.new is not supported (decision 135): raw sockets bind and connect to packed sockaddr Strings; use TCPSocket, TCPServer, UDPSocket, UNIXSocket or Socket.tcp")
		}
		f.errorf(n, "undefined method initialize for %s (decision 135): use TCPSocket, TCPServer, UDPSocket, UNIXSocket or Socket.tcp", cls.RubyName)
	}
	return expr{}, false
}

// viewCall sends a block-less call on a converted Array/Hash (expr.view)
// to the value itself, dynamically: the conversion is a copy unless the
// value already is Array[untyped], and Ruby's call would mutate the value.
// The result is typed as the typed call's. Calls that cannot be sent
// dynamically (blocks, generic methods) use the copy.
func (f *fctx) viewCall(n parser.Node, recv expr, name string, args []parser.Node) (expr, bool) {
	t, ok := recv.typ.(TClass)
	if !ok || !converts(t) {
		return expr{}, false
	}
	if e, private := f.c.dynEntry(t.C, name); e == nil || private {
		return expr{}, false
	}
	for _, a := range args {
		if _, ok := a.(*parser.SplatNode); ok {
			return expr{}, false
		}
	}
	var typed expr
	f.probe(func() { typed = f.dispatch(n, recv, name, args, nil) })
	f.c.noteDyn(name)
	codes := []ast.Expr{id("rbCall"), recv.view}
	for _, a := range args {
		codes = append(codes, f.coerce(a, f.genExpr(a, nil), TAny{}))
	}
	raw := expr{x: callOf(goExpr(rbDynFn(name)), codes...), typ: TAny{}}
	// The raw result stays the view: `x << 1 << 2` sends both to the value.
	return expr{x: f.coerce(n, raw, typed.typ), typ: typed.typ, view: raw.x}, true
}

// genIntrinsic compiles the methods the transpiler answers itself:
// class, with (Data), respond_to?, is_a?/kind_of?.
func (f *fctx) genIntrinsic(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) (expr, bool) {
	if e, ok, stop := f.intrinsicGate(n, recv, name, args, block); stop {
		return e, ok
	}
	if f.isOpenURIRecv(recv.typ, name) {
		return f.genOpenURI(n, &recv, name, args, block), true
	}
	if e, ok := f.rubyShapedCall(n, recv, name, args, block); ok {
		return e, true
	}
	if name == "class" && len(args) == 0 && block == nil {
		if e, ok := f.genClassOf(n, recv); ok {
			return e, true
		}
	}
	if name == "with" && block == nil {
		if e, ok := f.genDataWith(n, recv, args); ok {
			return e, true
		}
	}
	if name == "respond_to?" && block == nil && len(args) >= 1 {
		args = f.splitRespondArgs(args)
		e, ok := f.genRespondTo(n, recv, args)
		if !ok {
			e = f.genDynRespondTo(n, recv, args)
		}
		e.typ = f.c.universalType(name, min(len(args), 2)) // one type for the answer, the type graph's too
		return e, true
	}
	if (name == "send" || name == "__send__" || name == "public_send") && len(args) >= 1 && !f.ownSend(recv.typ, name) {
		return f.genSend(n, recv, name, args, block), true
	}
	if e, ok := f.genMethodObject(n, recv, name, args, block); ok {
		return e, true
	}
	if name == "is_a?" || name == "kind_of?" {
		if len(args) != 1 || block != nil {
			f.errorf(n, "%s takes one class", name)
		}
		check := f.isACheck(n, recv, args[0])
		return expr{x: goCall("Boolean", "", check), typ: f.c.universalType(name, 1), lit: isIdent(check, "true") || isIdent(check, "false")}, true
	}
	// `!=` is `!(==)` unless overridden: BasicObject#!= as a free func over any would bind == to identity.
	if name == "!=" {
		if e := f.resolve(recv.typ, name); e == nil || e.Owner == f.c.classes["BasicObject"] {
			eq := f.genMethodCall(n, recv, "==", args, block)
			return expr{x: goCall("Boolean", "", &ast.UnaryExpr{Op: token.NOT, X: &ast.ParenExpr{X: f.truthy(n, eq)}}), typ: f.cls("Boolean")}, true
		}
	}
	return expr{}, false
}

// ownSend is true when the receiver's class defines its own send (Ractor's, BasicSocket's), which shadows Kernel#send as in MRI.
func (f *fctx) ownSend(t Type, name string) bool {
	if name != "send" {
		return false
	}
	c := classOf(stripOpt(t)) // a Socket? is a Socket's send too
	return c != nil && c.lookup(name) != nil
}

// dispatch resolves a call by the receiver's static type.
func (f *fctx) dispatch(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) expr {
	switch t := recv.typ.(type) {
	case TStrBuf:
		f.strForeignCall(n, name)
	case TOpt:
		return f.optCall(n, recv, name, args, block)
	case TUnion:
		return f.unionCall(n, recv, t, name, args, block)
	case TTuple:
		return f.tupleCall(n, recv, name, args, block)
	case TFunc:
		if t.Proc {
			return f.procCall(n, recv, t, name, args, block)
		}
	case TClass:
		if e, ok := f.methodValueCall(n, recv, t, name, args, block); ok {
			return e
		}
		if call, ok := n.(*parser.CallNode); ok && strEditName(f.c, name) && f.c.isStrObj(t.C) && t.C.lookup(name) == nil { // `h[:k].sub!(a, b)`, past the nil check
			edit := &parser.CallNode{Location: call.Location, MessageLoc: call.MessageLoc, Name: name, Receiver: &exprNode{Node: call.Receiver, e: recv}, Block: block}
			if len(args) > 0 {
				edit.Arguments = &parser.ArgumentsNode{Location: call.Location, Arguments: args}
			}
			if e, ok := f.strObjBang(edit); ok {
				return e
			}
		}
		return f.classCall(n, t, recv, name, args, block)
	case TVar:
		if t.Name == "Self" && f.owner != nil {
			return f.selfCall(n, recv, name, args, block)
		}
		return f.universalCall(n, recv, name, args, block)
	case TAny, TNil:
		if isNil(recv.typ) && name == "methods" && len(args) == 0 && block == nil {
			// `nil.methods` (rubocop's NIL_METHODS, which its cops compare method names against): MRI's list in MRI's
			// order; rugaroo's NilClass defines other names (decision 444)
			f.discard(recv)
			return expr{x: namesLit("Symbol", nilMethodsMRI), typ: TClass{C: f.c.classes["Array"], Args: []Type{f.cls("Symbol")}}}
		}
		return f.universalCall(n, recv, name, args, block)
	case TVoid: // a void call's value is nil, as in Ruby: run it, then call on nil (`log(x).nil?`)
		return f.universalCall(n, f.voidAsNil(recv), name, args, block)
	}
	f.classMakerHint(n, recv, name)
	f.errorf(n, "undefined method %s for %s", name, recv.typ)
	return expr{}
}

// voidAsNil runs a void call as a statement and stands nil in for its value (decision 119).
func (f *fctx) voidAsNil(recv expr) expr {
	if !noGo(recv.x) && !recv.done {
		f.exprStmt(nodeOf(recv))
	}
	return expr{x: leaf("nil"), typ: TNil{}}
}

// partlyLoaded is a block-less call, in a gem method, on a gem class that may define the method in a file the
// traced run never loaded.
func (f *fctx) partlyLoaded(c *Class, block parser.Node) bool {
	return f.lenient() && f.m != nil && block == nil && c.isStruct() && c.File != nil && !c.File.isPrelude() && !c.universal
}

// classCall dispatches on a class-typed receiver.
func (f *fctx) classCall(n parser.Node, t TClass, recv expr, name string, args []parser.Node, block parser.Node) expr {
	args = f.yielderArgs(n, t, name, args)
	f.noteYielderFeed(recv, name, args)
	if t.C.RubyName == "String" || t.C.RubyName == "Symbol" {
		if list := affixList(name, args); list != nil && block == nil {
			return f.genMethodCall(n, recv, "__"+strings.TrimSuffix(name, "?")+"_any", []parser.Node{list}, nil)
		}
	}
	if e, ok := f.moduleCmp(t, recv, name, args, block); ok {
		return e
	}
	if isAbstract(t) && !srcIs(recv.x, f.selfCode) {
		return f.abstractCall(n, t, recv, name, args, block)
	}
	e := t.C.lookup(name)
	if (e == nil || f.c.topOverKernel(e, name)) && srcIs(recv.x, f.selfCode) {
		if td := f.c.topDefs[name]; td != nil {
			e = &entry{M: td}
		}
	}
	if e == nil {
		return f.undefinedCall(n, t, recv, name, args, block)
	}
	if f.lenient() && e.Owner != nil && e.Owner.universal && e.M.File != nil && e.M.File.isPrelude() && t.C.isStruct() && !t.C.universal && t.C.descendantDefines(name, false) {
		// Kernel's `then` on an AbstractEventFuture whose Event and Future define their own (concurrent-ruby's
		// `.future.then(*args, &task)`): the object's method, found at run time as MRI does (decision 253)
		anyRecv := withNode(f.coerce(n, recv, TAny{}), TAny{})
		if block != nil {
			return f.universalBlockCall(n, anyRecv, name, args, block)
		}
		return f.genDynCall(n, anyRecv, name, args)
	}
	if ba, ok := block.(*parser.BlockArgumentNode); ok && f.lenient() && e.M.Block == nil && !dynEnumNames[name] && e.M.File != nil && e.M.File.isPrelude() && f.isBlockParam(ba.Expression) {
		// a gem forwards the &block it may not have been given to a core method that takes none (Sequel's
		// `dataset.first(*args, &block)`): the dispatcher drops it (decision 640); dynEnumBlock's arms are typed calls that come back here
		return f.universalBlockCall(n, withNode(f.coerce(n, recv, TAny{}), TAny{}), name, args, block)
	}
	if x, ok := f.untypedCmpOp(n, t, recv, e, args, block); ok {
		return x
	}
	return f.numericMix(n, recv, e, args, block)
}

// subclassBeforeMissing is a call of a name cls leaves to its method_missing but a subclass defines (builder's XmlBase#tag!
// calls XmlMarkup's _start_tag): the object's class decides when it runs, method_missing still answering for those without it
// (decision 664). private: a call on self, which reaches a private one.
func (f *fctx) subclassBeforeMissing(n parser.Node, cls *Class, recv expr, name string, private bool, args []parser.Node, block parser.Node) (expr, bool) {
	if !cls.isStruct() || !cls.descendantDefines(name, private) {
		return expr{}, false
	}
	anyRecv := withNode(f.coerce(n, recv, TAny{}), TAny{})
	if block != nil {
		return f.universalBlockCall(n, anyRecv, name, args, block), true
	}
	saved := f.implicitCall
	f.implicitCall = private
	e := f.genDynCall(n, anyRecv, name, args)
	f.implicitCall = saved
	return e, true
}

// undefinedCall is a call of a name the receiver's class does not define: method_missing, a delegator's object, a class
// object's or a subclass's method found at run time, else the compile error.
func (f *fctx) undefinedCall(n parser.Node, t TClass, recv expr, name string, args []parser.Node, block parser.Node) expr {
	if mm := t.C.lookup("method_missing"); mm != nil {
		if e, ok := f.subclassBeforeMissing(n, t.C, recv, name, n != nil && srcIs(recv.x, f.selfCode), args, block); ok {
			return e
		}
		if srcIs(recv.x, f.selfCode) {
			f.missingCalls++
		}
		return f.callMissing(n, mm, recv, name, args, block)
	}
	if f.c.isDelegator(t.C) {
		return f.delegateCall(n, recv, name, args, block)
	}
	// a Module/Class-typed value is some class object, and a
	// struct-typed value may be a subclass defining the method:
	// either way the method is found at run time
	if (t.C.RubyName == "Module" || t.C.RubyName == "Class" || (t.C.isStruct() && t.C.descendantDefines(name, false))) && block == nil {
		return f.descendantCall(n, t.C, recv, name, args)
	}
	if classObj := t.C.RubyName == "Module" || t.C.RubyName == "Class"; f.lenient() && block != nil && (classObj || t.C.isStruct() && t.C.descendantDefines(name, false)) {
		// with a block too (rubocop-ast's `child.visit_all_descendants(&block)` on a child narrowed to ::AST::Node,
		// whose RuboCop subclass includes the method's module; decision 444), or some module's own (Roda's `plugin.configure(self, *args, &block)`)
		return f.universalBlockCall(n, withNode(f.coerce(n, recv, TAny{}), TAny{}), name, args, block)
	}
	if t.C.isStruct() && t.C.File != nil && f.c.gemFile(t.C.File) && t.C.descendantDefines("method_missing", false) {
		// a gem's base class whose subclass answers by method_missing (bindata's `Rec.read(s).len`, a Base by its type and a
		// Struct at run time): found at run time, or MRI's NoMethodError (decision 664)
		anyRecv := withNode(f.coerce(n, recv, TAny{}), TAny{})
		if block != nil {
			return f.universalBlockCall(n, anyRecv, name, args, block)
		}
		return f.genDynCall(n, anyRecv, name, args)
	}
	if f.strAppendRefused(n, t, name) {
		return recv
	}
	f.whyUndefined(n, t, recv, name)
	if f.partlyLoaded(t.C, block) { // a gem class whose methods are not all in the closed world (Cask::Cask when the traced run never loaded cask/cask.rb): found, or not, at run time
		return f.genDynCall(n, recv, name, args)
	}
	f.classMakerHint(n, recv, name)
	f.errorf(n, "undefined method %s for %s", name, recv.typ)
	return expr{}
}

// selfEntryCall is a call on self (Self) of its class's method e, through a `<=>` that takes untyped for a Comparable
// op (MacOSVersion's `self >= "27"`, decision 296).
func (f *fctx) selfEntryCall(n parser.Node, e *entry, recv expr, args []parser.Node, block parser.Node) expr {
	if x, ok := f.untypedCmpOp(n, TClass{C: f.owner}, recv, e, args, block); ok {
		return x
	}
	if e.Owner != nil && e.Owner.instanceParam && f.owner != nil && f.owner.metaOf != nil && isSelfVar(recv.typ) {
		recv.typ = TClass{C: f.owner} // a class method's self call of an extended module's method: `instance` is this class's (decision 404)
	}
	return f.callEntry(n, e, recv, args, block)
}

// untypedCmpOp is Comparable's `<`, `<=`, `>` or `>=` on a class whose own `<=>` takes untyped (Homebrew's
// `Version < "2.39"`): the argument goes to that `<=>` as it is, as MRI's Comparable passes it, and a nil result is
// MRI's ArgumentError; Comparable's own `(self)` signature would convert it first (decision 287).
func (f *fctx) untypedCmpOp(n parser.Node, t TClass, recv expr, e *entry, args []parser.Node, block parser.Node) (expr, bool) {
	switch e.M.Name {
	case "<", "<=", ">", ">=":
	default:
		return expr{}, false
	}
	if e.M.Owner != f.c.classes["Comparable"] || len(args) != 1 || block != nil || isNumeric(recv.typ) {
		return expr{}, false
	}
	ce := t.C.lookup("<=>")
	if ce == nil || ce.M.Owner == e.M.Owner || len(ce.M.Params) != 1 || !isAny(ce.M.Params[0].Type) {
		return expr{}, false
	}
	r := expr{x: f.pinX(recv.x), typ: recv.typ}
	a := f.genExpr(args[0], nil)
	a.x = f.pinX(f.coerce(args[0], a, TAny{}))
	a.typ = TAny{}
	c := f.genMethodCall(n, r, "<=>", []parser.Node{&exprNode{Node: args[0], e: a}}, nil)
	code := ast.Expr(callOf(ast.NewIdent("rbCmpOp"), f.coerce(n, c, TAny{}), strLit(e.M.Name), f.coerce(n, r, TAny{}), a.x))
	return expr{x: code, typ: f.cls("Boolean")}, true
}

// abstractCall: an Object or module value is Go any, so it dispatches as untyped.
func (f *fctx) abstractCall(n parser.Node, t TClass, recv expr, name string, args []parser.Node, block parser.Node) expr {
	d := f.universalCall(n, recv, name, args, block)
	// the declared result keeps the caller typed instead of cascading dynamic calls
	if e := t.C.lookup(name); e != nil && isAny(d.typ) {
		f.c.inferRet(e.M)
		env := composeEnv(e.Env, nil)
		env["Self"] = t // a module's `self` is the value itself, of the module's type
		ret := subst(e.M.Ret, env)
		if name == "<=>" && f.c.isNumericMod(t.C) {
			ret = optOf(f.cls("Integer")) // nil for an incomparable number (a Complex), unlike Comparable's own
		}
		if !isVoid(ret) && !mentionsVar(ret) {
			d = withNode(f.coerce(n, d, ret), ret)
		}
	}
	return d
}

// snake is a class name as a method-name part: `DateTime` → `date_time`.
func snake(s string) string {
	var b strings.Builder
	for i, r := range s {
		if unicode.IsUpper(r) {
			if i > 0 {
				b.WriteByte('_')
			}
			r = unicode.ToLower(r)
		}
		if r == ':' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// untypedContainers are the core containers whose element types fall back to untyped when nothing types them (decision 192).
var untypedContainers = map[string]bool{"Hash": true, "Array": true, "Set": true, "Queue": true, "SizedQueue": true, "Thread::Queue": true, "Thread::SizedQueue": true}

// containerOf is the core container whose (class) method m is, or "".
func containerOf(m *Method) string {
	k := m.Owner
	if k != nil && k.metaOf != nil {
		k = k.metaOf
	}
	if k != nil && untypedContainers[k.RubyName] {
		return k.RubyName
	}
	return ""
}

// intrinsicGate decides a call before the intrinsics: true/false/nil's reopened marker classes answer (before a
// program's Object#name, which Boolean would take), and a program's own override is called as MRI calls it.
func (f *fctx) intrinsicGate(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) (expr, bool, bool) {
	if e, ok := f.markerCall(n, recv, name, args, block); ok {
		return e, true, true
	}
	if e := f.resolve(recv.typ, name); e != nil && !e.M.File.isPrelude() {
		return expr{}, false, true
	}
	return expr{}, false, false
}

// genCallValue renders a call whose value is used. For an attribute write
// (`recv.x = v`, `recv[k] = v`) Ruby's value is v, whatever the setter
// returns, so v is evaluated once and named after the call.
func (f *fctx) genCallValue(n *parser.CallNode, expected Type) expr {
	f.noteWindowChain(n)
	f.noteZipChain(n)
	if r := f.loopRescue(n); r != nil {
		return f.lift(r, expected, func(t tail) { f.genStmt(r, t) })
	}
	if f.valuedLoop(n) {
		return f.lift(n, expected, func(t tail) { f.genStmt(n, t) })
	}
	if expected != nil && !isAny(expected) { // `puts xs.sum { }`: an untyped slot says nothing about the call's type parameters (decision 348)
		saved, savedNode := f.retHint, f.retHintNode
		f.retHint, f.retHintNode = expected, n
		defer func() { f.retHint, f.retHintNode = saved, savedNode }()
	}
	if expected != nil && isAny(expected) {
		saved := f.anyValue
		f.anyValue = n
		defer func() { f.anyValue = saved }()
	}
	args := callArgs(n)
	if !n.IsATTRIBUTE_WRITE() || len(args) == 0 {
		return f.genCall(n, expected)
	}
	if n.IsSAFE_NAVIGATION() { // the value again, or nil when the receiver is
		return f.genSafeNavWith(n, func(inner expr) expr {
			return f.assignedValue(n, args, func(args []parser.Node) expr { return f.genMethodCall(n, inner, n.Name, args, nil) })
		})
	}
	return f.assignedValue(n, args, func(args []parser.Node) expr {
		c, a := *n, *n.Arguments
		a.Arguments = args
		c.Arguments = &a
		return f.genCall(&c, expected)
	})
}

// assignedValue is the value of the attribute write that write renders over args: its last argument's.
func (f *fctx) assignedValue(n parser.Node, args []parser.Node, write func([]parser.Node) expr) expr {
	var val expr
	e := write(append(append([]parser.Node{}, args[:len(args)-1]...), &assignedArg{Node: args[len(args)-1], out: &val}))
	if val.typ == nil {
		return e // the setter never generated the value as an expression
	}
	f.emitExprStmt(n, e)
	if isNil(val.typ) {
		return expr{x: leaf("nil"), typ: TNil{}, lit: true}
	}
	if val.lit {
		val.x = callOf(f.c.goTypeX(val.typ), xOf(val))
	}
	return expr{x: val.x, typ: val.typ, classObj: val.classObj, done: true}
}

// assignedArg is an attribute write's value argument: it records the
// generated value (in a temp unless it is side-effect free) for genCallValue.
type assignedArg struct {
	parser.Node
	out *expr
}

func (f *fctx) genAssignedArg(n *assignedArg, expected Type) expr {
	e := f.genExpr(n.Node, expected)
	if !e.lit && !isVoid(e.typ) && !isSimpleX(e.x) && !isNilIdent(e.x) {
		tmp := f.newTmp()
		f.define(goExpr(tmp), nodeOf(e))
		e.x = goExpr(tmp)
	}
	*n.out = e
	return e
}

// kernelCall calls a private Kernel prelude method as a receiverless call
// on main would: what user syntax like backticks and $? stands for.
func (f *fctx) kernelCall(n parser.Node, name string, args []parser.Node) expr {
	f.implicitCall = true
	defer func() { f.implicitCall = false }()
	return f.genMethodCall(n, expr{x: ast.NewIdent("rb_main"), typ: f.cls("Object")}, name, args, nil)
}

// selfCall is a call on self typed Self: the owner's method, a top-level def, a Class method answered by the class
// object a module extends, method_missing, a delegator's object, a subclass's override, else Object's.
// anySelfIntrinsic: self in an Object reopening is any object, so to_s/inspect/== are its class's, not Kernel's.
func (f *fctx) anySelfIntrinsic(name string) bool {
	e := f.owner.lookup(name)
	return f.owner.universal && untypedIntrinsics[name] && e != nil && e.Owner.universal && e.M.File != nil && e.M.File.isPrelude()
}

func (f *fctx) selfCall(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) expr {
	if f.anySelfIntrinsic(name) {
		return f.universalCall(n, recv, name, args, block)
	}
	if e := f.owner.lookup(name); e != nil && !f.c.topOverKernel(e, name) {
		if x, ok := f.moduleSelfCmp(n, e, recv, name, args, block); ok {
			return x
		}
		return f.selfDefCall(n, e, recv, name, args, block, false)
	}
	if td := f.c.topDefs[name]; td != nil {
		return f.selfDefCall(n, &entry{M: td}, recv, name, args, block, true)
	}
	if x, ok := f.includerRootCall(n, recv, name, args, block); ok {
		return x
	}
	if f.owner.IsModule && (name == "<" || name == "<=" || name == ">" || name == ">=") && len(args) == 1 && block == nil &&
		!slices.ContainsFunc(f.owner.includers, func(k *Class) bool { return k.metaOf == nil }) {
		// a module only ever extended onto classes (regexp_parser's Shared::ClassMethods): self is a class object, and
		// `self < Sequence` is an ancestry test (decision 255), not a Module method every class object would answer
		a := f.genExpr(args[0], nil)
		code := callOf(id("rbModuleCmp"), f.coerce(nil, recv, TAny{}), f.coerce(args[0], a, TAny{}), id(strconv.FormatBool(name[0] == '>')), id(strconv.FormatBool(len(name) == 2)))
		return expr{x: code, typ: TOpt{Elem: f.cls("Boolean")}}
	}
	if f.owner.IsModule && f.lenient() && block == nil && f.c.classes["Class"].lookup(name) != nil {
		// a module extended onto classes calling a Class method on self (bindata's DSLMixin: `superclass.dsl_parser`):
		// the class object answers it, before the module's method_missing
		return f.genDynCall(n, recv, name, args)
	}
	if mm := f.owner.lookup("method_missing"); mm != nil {
		if e, ok := f.subclassBeforeMissing(n, f.owner, recv, name, true, args, block); ok {
			return e
		}
		f.missingCalls++
		return f.callMissing(n, mm, recv, name, args, block)
	}
	if f.c.isDelegator(f.owner) && f.c.classes["Object"].lookup(name) == nil {
		return f.delegateCall(n, recv, name, args, block)
	}
	if f.owner.isStruct() && f.owner.descendantDefines(name, false) && block == nil {
		return f.descendantCall(n, f.owner, recv, name, args)
	}
	if e := f.c.classes["Object"].lookup(name); e != nil {
		return f.callEntry(n, e, recv, args, block)
	}
	if !f.owner.IsModule && !untypedIntrinsics[name] && !descendantResponds(f.owner, name) {
		if name == "eval" {
			f.errorf(n, "undefined method eval for %s: %s", f.owner.displayName(), noEval)
		}
		f.errorf(n, "undefined method %s for %s", name, f.owner.displayName())
	}
	return f.universalCall(n, recv, name, args, block)
}

// moduleSelfCmp is `self < o` in a program's module over Comparable (a reopened Comparable's helper), where nothing says o is of
// self's type: self's own operator, found at run time, takes a Float beside an Integer and words its ArgumentError as MRI does (decision 629).
func (f *fctx) moduleSelfCmp(n parser.Node, e *entry, recv expr, name string, args []parser.Node, block parser.Node) (expr, bool) {
	switch name {
	case "<", "<=", ">", ">=", "<=>", "between?", "clamp":
	default:
		return expr{}, false
	}
	if !f.owner.IsModule || e.M.Owner != f.c.classes["Comparable"] || f.f == nil || f.f.isPrelude() || block != nil {
		return expr{}, false
	}
	typed := true
	done := make([]parser.Node, len(args))
	for i, n := range args {
		if _, ok := n.(*parser.SplatNode); ok {
			return expr{}, false
		}
		a := f.genExpr(n, nil)
		typed = typed && isSelfVar(a.typ)
		done[i] = &exprNode{Node: n, e: a}
	}
	if typed {
		return f.selfDefCall(n, e, recv, name, done, block, false), true
	}
	return f.genDynCall(n, recv, name, done), true
}

// selfDefCall is selfCall's call of the owner's method (or a top-level def, top): a Kernel function or top-level def a
// subclass defines dispatches on self first (decision 571).
func (f *fctx) selfDefCall(n parser.Node, e *entry, recv expr, name string, args []parser.Node, block parser.Node, top bool) expr {
	if x, ok := f.shadowedSelfCall(n, e, recv, name, args, block); ok {
		return x
	}
	if top {
		return f.callEntry(n, e, recv, args, block)
	}
	return f.selfEntryCall(n, e, recv, args, block)
}

// iteratorValue is an iterator call in value position: a gem's `loop do ... break ... end` as a block's last value
// (drb's main_loop) runs, then is nil (decisions 233, 416); anything else is an error.
// iterCallValue is an iterator call with a literal block in value position, which only gem code may use.
func (f *fctx) iterCallValue(n *parser.CallNode, recv expr) (expr, bool) {
	b, ok := n.Block.(*parser.BlockNode)
	if !ok {
		return expr{}, false
	}
	e := f.resolve(recv.typ, n.Name)
	if e != nil && n.Name == "zip" && e.M.File.isPrelude() {
		e = f.resolveIter(n, recv.typ)
	}
	switch {
	case e == nil || !e.M.Iterator:
		return expr{}, false
	case f.lenient() && (eachReturnsSelf[n.Name] || coreEach(e.M)) && e.M.File != nil && e.M.File.isPrelude() && n.Name != "loop":
		// a gem's `n.times do ... break false unless ok ... end && rest` (rubocop-ast's generated matchers): the receiver
		// when the loop ends, the break's value when one leaves it (decisions 417, 444)
		return f.brokenIterValue(n, recv), true
	case !coreEach(e.M) && f.lenient() && e.M.File != nil && !e.M.File.isPrelude() && !eachReturnsSelf[n.Name] && blockBreaksValue(b.Body) && !endsInEach(e.M):
		// a gem's own iterator: `@path = @config.traverse_directories_upwards(dir) do |d| ... break x if ... end`
		// (rubocop's gemspec_filepath) is the break's value, nil when the method runs to its end (decision 475)
		return f.brokenIterValue(n, recv), true
	case (n.Name == "cycle" || n.Name == "zip") && e.M.File != nil && e.M.File.isPrelude():
		// a core `cycle` or `zip` with a block runs, then is nil (decisions 566, 389)
		call := *n
		call.Receiver = &exprNode{Node: n.Receiver, e: recv}
		f.genStmt(&call, tail{})
		return expr{x: leaf("nil"), typ: TNil{}, lit: true}, true
	case !coreEach(e.M):
		return f.iteratorValue(n), true
	case f.lenient() && (blockBreaks(b.Body) || blockBreaksValue(b.Body)):
		return f.brokenIterValue(n, recv), true
	}
	return expr{}, false
}

// endsInEach is a method whose last statement is an each-like call with a block: its value on MRI is that call's
// receiver, which an iterator's value cannot give (decision 475).
func endsInEach(m *Method) bool {
	if m.Node == nil {
		return true
	}
	c, ok := lastStmt(m.Node.Body).(*parser.CallNode)
	return ok && c.Block != nil && eachReturnsSelf[c.Name]
}

// brokenIterValue is a gem's `return false if r.times do ... break if x == m ... end` (decision 417): the receiver, or
// nil when the block broke out, through genBrokenIterLoop; recv is already evaluated, so the loop reuses it.
func (f *fctx) brokenIterValue(n *parser.CallNode, recv expr) expr {
	tmp := f.newTmp()
	f.varDecl(tmp, "any", nil)
	call := *n
	call.Receiver = &exprNode{Node: n.Receiver, e: recv}
	f.iterBreakValue = true
	defer func() { f.iterBreakValue = false }() // an errorf recovered by probe must not leave it set for the next call
	if !f.genIterCall(&call, tail{kind: tailAssign, target: tmp, typ: TAny{}}) {
		f.errorf(n, "%s with a block is an iterator and can only be used as a statement", n.Name)
	}
	return expr{x: goExpr(tmp), typ: TAny{}}
}

func (f *fctx) iteratorValue(n *parser.CallNode) expr {
	if f.lenient() && n.Name == "loop" && kernelRecv(n) {
		f.genStmt(n, tail{})
		return expr{x: leaf("nil"), typ: TNil{}, lit: true}
	}
	f.errorf(n, "%s with a block is an iterator and can only be used as a statement", n.Name)
	return expr{}
}

// selfClassRecv is a call on `self.class` (another held String-subclass class keeps String's new, which Float() and the core take; decision 460).
func selfClassRecv(n parser.Node) bool {
	c, ok := n.(*parser.CallNode)
	if !ok {
		return false
	}
	r, ok := c.Receiver.(*parser.CallNode)
	return ok && r.Name == "class" && (r.Receiver == nil || isSelf(r.Receiver))
}

// plainObjectNew is Object.new / BasicObject.new: a unique plain object, an arity error for any argument (decision 144).
func (f *fctx) plainObjectNew(n parser.Node, cls *Class, nargs int) expr {
	if nargs > 0 {
		f.errorf(n, "wrong number of arguments (given %d, expected 0)", nargs)
	}
	return expr{x: &ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: goExpr(cls.Name), Elts: []ast.Expr{}}}, typ: TClass{C: cls}, ctor: true}
}

// classObjCall is a held class object's `new` of a Hash subclass (`klass.new` on a singleton(HashSubclass), as rack's
// `@params_class.new`) or `allocate`.
func (f *fctx) classObjCall(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) (expr, bool) {
	if meta := f.metaOfType(recv.typ); name == "new" && meta != nil && meta.metaOf.universal && !meta.metaOf.IsModule && block == nil {
		// singleton(Object|BasicObject) holds only that class (decision 144, #199)
		f.discardStmt(nodeOf(recv))
		return f.plainObjectNew(n, meta.metaOf, len(args)), true
	}
	if meta := f.metaOfType(recv.typ); name == "new" && meta != nil && meta.metaOf.hashBase && len(meta.metaOf.Subclasses) == 0 {
		f.discardStmt(nodeOf(recv))
		return f.genNew(n, meta.metaOf, args, nil, nil, block), true
	}
	if meta := f.metaOfType(recv.typ); name == "new" && meta != nil && meta.metaOf.family && len(meta.metaOf.Subclasses) > 0 {
		return f.familyNew(n, recv, meta.metaOf, args, block), true
	}
	if meta := f.metaOfType(recv.typ); name == "new" && meta != nil && !recv.classObj && selfClassRecv(n) && len(meta.metaOf.Subclasses) == 0 && meta.metaOf.Super == f.c.classes["String"] {
		// `self.class.new(text)` in a leaf String subclass (rainbow's Presenter#wrap_with_sgr) is its own constructor, not String's (decision 444)
		f.discardStmt(nodeOf(recv))
		return f.genNew(n, meta.metaOf, args, nil, nil, block), true
	}
	return f.genAllocate(n, recv, name, args, block)
}

// familyNew is `new` on a class object of a container family, as in a class method the family's classes inherit (#293): the
// constructor of the class it is at run time, one arm per class. A container's own `new` would build a plain one.
func (f *fctx) familyNew(n parser.Node, recv expr, cls *Class, args []parser.Node, block parser.Node) expr {
	self := f.newTmp()
	f.define(goExpr(self), goCall("any", "", xOf(recv)))
	args = f.pinArgs(args, len(args))
	return f.classArms(n, self, cls, func(k *Class) expr { return f.genNew(n, k, args, nil, nil, block) })
}

// classArms is the object made makes for the class self, a Go variable holding cls or one under it, is at run time: one arm per class.
func (f *fctx) classArms(n parser.Node, self string, cls *Class, made func(*Class) expr) expr {
	out := f.newTmp()
	typ := TClass{C: cls}
	f.varDecl(out, f.c.goType(typ), nil)
	var arms func(k *Class)
	build := func(k *Class) {
		f.assignTo(goExpr(out), f.coerce(n, made(k), typ))
	}
	open := 0
	arms = func(k *Class) {
		for _, sub := range k.Subclasses {
			if sub.meta == nil {
				continue
			}
			ok := f.newTmp()
			f.openIf(&ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("_"), goExpr(ok)}, Tok: token.DEFINE, Rhs: []ast.Expr{&ast.TypeAssertExpr{X: goExpr(self), Type: &ast.StarExpr{X: goExpr(sub.meta.Name)}}}}, goExpr(ok))
			f.arm(func() { build(sub) })
			f.elseBlock()
			f.indent++
			open++
			arms(sub)
		}
	}
	arms(cls)
	build(cls)
	for ; open > 0; open-- {
		f.indent--
		f.closeBlock()
	}
	return expr{x: goExpr(out), typ: typ}
}

// genAllocate is Class#allocate on a struct class: the object without initialize, as Marshal.load makes one (net-ftp's
// specs, decision 416); its ivars must read nil (or false, as falsy) unset: an Integer's would read 0.
func (f *fctx) genAllocate(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) (expr, bool) {
	meta := f.metaOfType(recv.typ)
	if name != "allocate" || meta == nil || len(args) != 0 || block != nil || !meta.metaOf.isStruct() || meta.metaOf.lookup("allocate") != nil {
		return expr{}, false
	}
	made := func(k *Class) expr {
		f.checkAllocates(n, k)
		return expr{x: &ast.ParenExpr{X: &ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: goExpr(k.Name), Elts: []ast.Expr{}}}}, typ: TClass{C: k}}
	}
	if len(meta.metaOf.Subclasses) > 0 && !recv.classObj { // `allocate` in a class method its subclasses inherit (tzinfo's Timestamp.new!; decision 664)
		self := f.newTmp()
		f.define(goExpr(self), goCall("any", "", xOf(recv)))
		return f.classArms(n, self, meta.metaOf, made), true
	}
	f.discardStmt(nodeOf(recv))
	return made(meta.metaOf), true
}

// checkAllocates refuses a class with an ivar that would not read nil (or false, as falsy) before initialize.
func (f *fctx) checkAllocates(n parser.Node, cls *Class) {
	for _, iv := range f.c.ivarOrder(cls) {
		if g := f.c.goType(iv.Type); g != "any" && !strings.HasPrefix(g, "*") && !strings.HasSuffix(g, "I") && g != "Boolean" && !strings.HasPrefix(g, "rbOpt[") {
			f.errorf(n, "%s.allocate: %s is %s, which would read as its zero value, not nil, before initialize", cls.RubyName, iv.Name, iv.Type)
		}
	}
}

// kernelMethodsMRI is `Kernel.methods(false)` on the MRI release .mri-version names; regenerate with
// `ruby -e 'print Kernel.methods(false).join(" ")'` on a Ruby upgrade.
var kernelMethodsMRI = strings.Fields("sleep trap Integer load require require_relative autoload autoload? syscall open printf print putc puts readline sprintf format String Array Hash binding readlines p Float local_variables Rational loop Complex warn gets exec exit! proc lambda caller caller_locations raise fail global_variables __method__ __callee__ __dir__ system test abort spawn eval iterator? block_given? catch throw set_trace_func fork Pathname exit ` select trace_var untrace_var at_exit rand srand")

// nilMethodsMRI is `nil.methods` on the MRI release .mri-version names; regenerate with
// `ruby -e 'print nil.methods.join(" ")'` on a Ruby upgrade.
var nilMethodsMRI = strings.Fields("to_h to_c & === =~ inspect rationalize to_a to_s to_i to_f to_r nil? | ^ enum_for singleton_class dup itself methods singleton_methods protected_methods private_methods public_methods instance_variables instance_variable_get instance_variable_set instance_variable_defined? remove_instance_variable instance_of? kind_of? is_a? display class frozen? then yield_self public_send extend clone <=> !~ eql? respond_to? method public_method singleton_method hash freeze object_id define_singleton_method send tap to_enum ! equal? __send__ == != __id__ instance_exec instance_eval")

// includerRootCall is a module's self call of a name it does not answer, which every includer resolves to one class's
// dispatchable method (includerRoot): that owner's free func or rbSend_ switch on self asserted to the owner's
// interface, as decision 234 does for a module it includes, instead of a run-time dispatch by name (decision 486). The
// value stays untyped, as the dynamic call's was, so inference sees the same program; a call the static signature
// cannot take (an argument of another type) stays dynamic, and so does a void one in user code, where Go would
// reject its value.
func (f *fctx) includerRootCall(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) (expr, bool) {
	if f.owner.instanceParam && name == "new" {
		// ponytail: the constructor is found by name at run time (each extender's takes its own arguments); a static call needs `New` in the constraint
		x := f.universalCall(n, recv, name, args, block)
		return expr{x: &ast.TypeAssertExpr{X: goCall("any", "", f.coerce(n, x, TAny{})), Type: goExpr(instanceTP)}, typ: TVar{Name: instanceTP}}, true
	}
	if !f.owner.IsModule || block != nil {
		return expr{}, false
	}
	e := f.c.includerRoot(f.owner, name)
	if e == nil || e.M.Iterator || !f.c.dispatchable(e.Owner, e.M) {
		return expr{}, false
	}
	f.c.inferRet(e.M) // one not inferred yet reads as void below, and the caller's own return would then come from a dynamic call
	if _, ret := f.c.sig(e.M, map[string]Type{}); ret == "" && !f.lenient() {
		return expr{}, false
	}
	self := expr{x: &ast.TypeAssertExpr{X: goCall("any", "", xOf(recv)), Type: goExpr(e.Owner.objType())}, typ: TClass{C: e.Owner}}
	if e.Owner.IsModule {
		// a sibling module every includer has (siblingModuleRoot): its body over its own constraint, which each of them
		// satisfies; typed as one includer, whose resolution of the name it is
		k := f.c.anIncluder(f.owner)
		if k == nil {
			return expr{}, false
		}
		e = k.lookup(name)
		self = expr{x: &ast.TypeAssertExpr{X: goCall("any", "", xOf(recv)), Type: &ast.IndexExpr{X: goExpr(e.Owner.selfName()), Index: leaf("any")}}, typ: TClass{C: k}}
	}
	call := func() expr {
		saved := f.implicitCall
		f.implicitCall = true // a receiver-less call in Ruby: private and protected methods answer it
		defer func() { f.implicitCall = saved }()
		return f.callEntry(n, e, self, args, nil)
	}
	var x expr
	if f.probing() { // output is discarded: one attempt, so nested self calls in its arguments stay linear (callEntryAny)
		err := f.try(func() { x = call() })
		if err != nil {
			return expr{}, false
		}
	} else {
		err := f.try(func() { f.probe(func() { call() }) })
		if err != nil {
			return expr{}, false
		}
		x = call()
	}
	if e.Owner.IsModule {
		// the sibling's body at its own constraint, whatever includer typed the call: an includer's own interface as
		// the type argument does not take the asserted value (rubocop's DocumentationComment calling Util#comment_line?)
		code, ok := atConstraint(x.src(), freeFuncName(e.M), e.Owner.selfName()+"[any]")
		if !ok {
			return expr{}, false
		}
		x.x = goExpr(code)
	}
	if isVoid(x.typ) || isAny(x.typ) {
		return x, true
	}
	if r, ok := f.selfInstance(e, x); ok {
		return r, true
	}
	return withNode(f.coerce(n, x, TAny{}), TAny{}), true
}

// atConstraint rewrites the one call of the generic free func fn in code to instantiate it at cons: `fn[...](` becomes
// `fn[cons](`. false when code holds no such call, or more than one, or fn takes more than its Self.
func atConstraint(code, fn, cons string) (string, bool) {
	i := strings.Index(code, fn+"[")
	if i < 0 || strings.Count(code, fn+"[") != 1 || i > 0 && (code[i-1] == '_' || code[i-1] >= 'a' && code[i-1] <= 'z' || code[i-1] >= 'A' && code[i-1] <= 'Z' || code[i-1] >= '0' && code[i-1] <= '9') {
		return "", false
	}
	open := i + len(fn)
	depth := 0
	for j := open; j < len(code); j++ {
		switch code[j] {
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				if j+1 >= len(code) || code[j+1] != '(' || strings.Contains(code[open:j], ", ") {
					return "", false
				}
				return code[:open] + "[" + cons + "]" + code[j+1:], true
			}
		}
	}
	return "", false
}

// classMakerRecv is the receiver genCall0 resolves as a class: for new/define,
// the constant a literal receiver names (decision 555), else the receiver itself.
func classMakerRecv(n *parser.CallNode) parser.Node {
	if n.Name == "new" || n.Name == "define" {
		if r := classLiteralRecv(n.Receiver); r != nil {
			return r
		}
	}
	return n.Receiver
}

// classMakerHint explains Struct.new/Data.define/Class.new/Module.new on a receiver that is not the constant (decision 555).
func (f *fctx) classMakerHint(n parser.Node, recv expr, name string) {
	t, ok := recv.typ.(TClass)
	if !ok || t.C == nil || t.C.metaOf == nil || (name != "new" && name != "define") {
		return
	}
	switch t.C.metaOf.RubyName {
	case "Data", "Struct", "Class", "Module":
		f.errorf(n, "%s.%s makes a class at compile time and needs the class constant (or a literal Array element) as its receiver (decision 555)", t.C.metaOf.RubyName, name)
	}
}

// genMethodName is `__method__`/`__callee__`: an alias's copy answers the alias for __callee__ and the name its body
// was defined under for __method__; a class body's is nil, typed as the Symbol? a def's is, so `@@m = __method__` has a type.
func (f *fctx) genMethodName(n *parser.CallNode) expr {
	sym := f.cls("Symbol")
	if f.m == nil {
		t := TOpt{Elem: sym}
		return expr{x: callOf(&ast.ParenExpr{X: f.c.goTypeX(t)}, leaf("nil")), typ: t} // typed: `Opt(nil)` could not infer its parameter
	}
	name := f.m.Name
	if n.Name == "__method__" && f.m.aliasOf != "" {
		name = f.m.aliasOf
	}
	return expr{x: goCall("Symbol", "", strLit(name)), typ: sym}
}
