package compiler

import (
	"fmt"
	"go/ast"
	"go/token"
	"regexp"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// includerIvar: a gem module's ivar its includer's class assigns (elftools' Dynamic reading Segment's
// @offset_from_vma), one field, reached by name (decision 324).
func (f *fctx) includerIvar(name string) bool {
	return f.owner != nil && f.owner.IsModule && f.lenient() && f.c.findIvar(f.owner, name) == nil && f.c.includerClassWrites(f.owner, name)
}

// descendantIvar is a gem class's read of an ivar it never has but a subclass does, itself or through a module it
// includes: kramdown's Parser::Base#add_text(text, tree = @tree), where Parser::Kramdown gets @tree from Html::Parser.
// Read by name, nil on an object without it, as MRI's (decision 330).
func (f *fctx) descendantIvar(name string) bool {
	if f.owner == nil || f.owner.IsModule || !f.owner.isStruct() || !f.lenient() || f.c.findIvar(f.owner, name) != nil {
		return false
	}
	for _, k := range f.c.classList {
		if k != f.owner && !k.IsModule && k.isStruct() && k.isSubclassOf(f.owner) && f.c.findIvar(k, name) != nil {
			return true
		}
	}
	return false
}

// genIvarWrite is an @x assignment: the value converted to the ivar's type, declaring it during discovery.
func (f *fctx) genIvarWrite(n *parser.InstanceVariableWriteNode) expr {
	if e, ok := f.recEmptyIvarWrite(n); ok {
		return e
	}
	return f.genIvarWrite1(n)
}

func (f *fctx) genIvarWrite1(n *parser.InstanceVariableWriteNode) expr {
	if f.includerIvar(n.Name) {
		return f.genIncluderIvarWrite(n)
	}
	var exp, ann Type
	if t := f.f.trailingAnnotation(n); t != "" && !isLetFlag(n.Name) {
		ann = f.c.strIvarType(f.owner, n.Name, f.parseTypeAnn(n, t))
		exp = ann
	} else if iv := f.c.findIvar(f.owner, n.Name); iv != nil {
		_, reset := n.Value.(*parser.NilNode)
		f.widenNilReset(reset, iv)
		exp = iv.Type
	} else if f.discover {
		exp = f.openType(n.Value) // `@a = Array.new(n, nil)` is open as `@a = []` is
	}
	written := f.genExpr(n.Value, exp)
	written = f.mixedIvarValue(n, written, ann, exp)
	f.strIvarStore(n, n.Name, written.typ)
	f.aliasProcs(exp, written.typ) // `@xfrm = @emit_a`, later `@xfrm = @emit_b`: one slot's lambdas are typed alike
	val, decl := f.ivarWriteValue(n, written, ann)
	if decl == nil {
		return val
	}
	f.unnarrow(attrNarrowKey(strings.TrimPrefix(n.Name, "@")))
	f.noteLoopWrite(ivarNarrowKey(n.Name), val.typ)
	f.unnarrow(ivarNarrowKey(n.Name))
	iv := f.writtenIvar(n, decl)
	if f.discover && ann == nil && isEmptyLit(n.Value) {
		iv.open = true
	}
	if !fitsValue(val, iv.Type) && f.lenient() && isUnion(val.typ) { // a gem's union into a narrower ivar converts where it lands, as untyped does (decision 320): Homebrew's `@name = owner.name` of a Formula | Cask
		val = expr{x: val.x, typ: TAny{}}
	}
	if !fitsValue(val, iv.Type) && f.discover && f.lenient() && !isVoid(val.typ) && (iv.Owner != f.owner || isClassObj(val.typ) && isClassObj(iv.Type)) || f.discover && f.lenient() && f.untypedParamOver(n.Value, val, iv) {
		// a gem subclass storing another class in its parent's ivar (liquid's Raw: a String @body over Block's BlockBody,
		// decision 331), or a class's own of an unrelated class (net-ftp's NullSocket placeholder, then a Socket, decision 416)
		f.c.noteIvar(iv, f.posOf(n), "two writes disagree: this write stores "+typeString(val.typ)+" in an ivar declared "+typeString(iv.Type)+" (decisions 331, 416, 458)", untypedRoot{})
		iv.Type = TAny{}
	}
	if !fitsValue(val, iv.Type) && f.lenient() && sameButUntyped(val.typ, stripOpt(iv.Type)) { // so does a gem's Array[untyped] (Homebrew's `@deps = graph.tsort_with_cycles { ... } - [@cask]`, decision 374)
		val = withNode(f.coerce(n, val, stripOpt(iv.Type)), stripOpt(iv.Type))
	}
	if ann == nil {
		f.joinIvar(iv, val, n.Value)
	}
	f.widenGemIvar(n, iv, val)
	if !fitsValue(val, iv.Type) && (!f.lenient() || !isAny(val.typ)) { // a gem's `@v = T.let(v, T.untyped)` converts where it lands (decision 225)
		f.errorf(n, "cannot assign %s to %s, which is %s%s", val.typ, n.Name, iv.Type, noJoinReason(iv, val.typ))
	}
	val, to := f.checkFrozen(n, val, iv)
	code := f.ivarCode(iv)
	f.storing++
	saved := f.openStore
	f.openStore = f.openIvarStore(n, iv)
	f.assignTo(to, f.coerceSite("ivar "+iv.Name, n, val, iv.Type))
	f.openStore = saved
	f.storing--
	f.markIvar(iv)
	return f.ivarWritten(n, iv, val, code)
}

// widenGemIvar makes a gem's ivar hold one more write's type, as a user's (joinIvar), else untyped: a Symbol the gem
// stores and the Float the program's `obj.x = 3.5` does (decision 645).
func (f *fctx) widenGemIvar(n parser.Node, iv *Ivar, val expr) {
	if !f.discover || !f.lenient() || fitsIvar(val, iv.Type) || isAny(val.typ) || isVoid(val.typ) {
		return
	}
	t := val.typ
	if j, ok := join(iv.Type, t); ok && !isAny(j) {
		iv.Type = j
		return
	}
	f.c.noteIvar(iv, f.posOf(n), "two writes disagree: this write stores "+typeString(t)+" in an ivar declared "+typeString(iv.Type)+" (decision 645)", untypedRoot{})
	iv.Type = TAny{}
}

// fitsIvar is fitsValue, except that a T? fits an ivar of a class only where T does: fits leaves a T? to its caller's nil
// check, which let a String? into an ivar first given a placeholder Module (addressable's `@v = NONE`, decision 663).
func fitsIvar(val expr, to Type) bool {
	return fitsValue(val, to) && (!isOpt(val.typ) || fits(stripOpt(val.typ), stripOpt(to)))
}

// untypedParamOver: an untyped gem param's class is unknown, so the ivar can't keep its placeholder's (net-ftp @sock, decision 458).
func (f *fctx) untypedParamOver(v parser.Node, val expr, iv *Ivar) bool {
	if tc, ok := stripOpt(iv.Type).(TClass); ok && isAny(val.typ) && !val.provisional && tc.C.metaOf != nil && strings.HasPrefix(tc.C.metaOf.Name, anonPrefix) {
		return true // `@v = NONE`, a bare Module.new: a marker, never what the ivar holds (decision 663)
	}
	r, ok := v.(*parser.LocalVariableReadNode)
	return ok && isAny(val.typ) && isClassObj(iv.Type) && f.m != nil &&
		slices.ContainsFunc(f.m.Params, func(p Param) bool { return p.Name == r.Name })
}

// joinIvar widens a user ivar its first write declared to the join of its writes, as a local is (decisions 15, 150);
// an open `[]`/`{}` one is typed by refineIvars instead.
func (f *fctx) joinIvar(iv *Ivar, val expr, value parser.Node) {
	if !f.discover || f.lenient() || !iv.joins || iv.open || val.provisional || isAny(val.typ) || isVoid(val.typ) {
		return
	}
	if t, ok := untypedOver(stripOpt(iv.Type), val.typ, true, isContainerLit(value)); ok { // `@list = list` after `@list = [2, 5]`: fits only through a copy that raises on a Symbol (decision 536)
		if isOpt(iv.Type) {
			t = optOf(t)
		}
		iv.Type = t
		return
	}
	if f.m != nil && f.m.valueGen && f.m.attrWriter && (isNil(val.typ) || isOpt(val.typ)) { // `pt.x = nil`: a member typed from its uses may be nil (decision 358)
		iv.Type = optOf(iv.Type)
	}
	if fitsIvar(val, iv.Type) {
		return
	}
	if j, ok := join(iv.Type, val.typ); ok && !isAny(j) { // else the write's own error says why (noJoinReason)
		iv.Type = j
	}
}

// noJoinReason is why a user ivar cannot be the union of two of its writes (decision 150).
func noJoinReason(iv *Ivar, t Type) string {
	switch {
	case !iv.joins:
		return ""
	case isModuleType(stripOpt(t)) || isModuleType(stripOpt(iv.Type)):
		return ": a module is no union member (decision 385)"
	case classOf(stripOpt(t)) != nil && classOf(stripOpt(t)) == classOf(stripOpt(iv.Type)):
		return ": two instantiations of one generic class are one Go type, so no union holds both (decision 150)"
	}
	return ""
}

// isClassObj is an instance of a class (not a value class, module or container): an object an ivar may be replaced by.
func isClassObj(t Type) bool {
	c, ok := stripOpt(t).(TClass)
	return ok && c.C.GoType == "" && !c.C.IsModule && !c.C.universal && len(c.Args) == 0
}

// widenNilReset makes a gem's ivar T? when a method resets it to nil (getoptlong's terminate: `@canonical_names = nil`
// after `Hash.new` in initialize), as MRI holds nil after it (decision 410). A program's own ivar keeps its type.
func (f *fctx) widenNilReset(reset bool, iv *Ivar) {
	if !reset || !f.discover || !f.lenient() || iv.Owner != f.owner {
		return
	}
	if !isOpt(iv.Type) && !isAny(iv.Type) && !isNil(iv.Type) {
		was := iv.Type
		iv.Type = TOpt{Elem: was}
		f.c.widenAttrs(iv, was)
	}
}

// widenAttrs gives a gem's declared accessors of iv its type once a nil widened it from was: `attr_accessor size:
// Integer` over an initialize that sets `@size = nil` (decision 648).
func (c *Compiler) widenAttrs(iv *Ivar, was Type) {
	name := strings.TrimPrefix(iv.Name, "@")
	if m := iv.Owner.Methods[name]; m != nil && m.Kind == kindAttrReader && m.Ret != nil && typeEq(m.Ret, was) {
		m.Ret = iv.Type
	}
	if m := iv.Owner.Methods[name+"="]; m != nil && m.Kind == kindAttrWriter && len(m.Params) == 1 && typeEq(m.Params[0].Type, was) {
		m.Params[0].Type = iv.Type
	}
}

// ivarWritten is an ivar write's value: what was assigned, as narrow as the write shows it.
func (f *fctx) ivarWritten(n *parser.InstanceVariableWriteNode, iv *Ivar, val expr, code ast.Expr) expr {
	// the value is what was assigned: `@x = 1` is an Integer even when @x is Integer?
	if isOpt(iv.Type) && !isAny(stripOpt(iv.Type)) && !isOpt(val.typ) && !isNil(val.typ) && !isAny(val.typ) {
		f.narrowIvar(iv) // and reads after it, until a call through self (decision 148)
		return withDeref(code, iv.Type, expr{typ: stripOpt(iv.Type), done: true})
	}
	if isAny(iv.Type) && immediateLit(n.Value) { // `@a = @b = 0` with @b untyped: @a takes 0's Integer, not @b's untyped (decision 394)
		return expr{x: val.x, typ: val.typ, lit: val.lit, done: true} // still a literal: the next untyped store boxes it (liquid's `@a = @b = @c = 0`)
	}
	return expr{x: code, typ: iv.Type, done: true}
}

// immediateLit: generating an immediate's literal again yields the same object, as reading it back would.
func immediateLit(n parser.Node) bool {
	switch n.(type) {
	case *parser.IntegerNode, *parser.FloatNode, *parser.SymbolNode, *parser.TrueNode, *parser.FalseNode:
		return true
	}
	return false
}

// ivarWriteValue is the value an ivar write stores and the type it declares; a nil type: the write declares nothing.
func (f *fctx) ivarWriteValue(n *parser.InstanceVariableWriteNode, val expr, ann Type) (expr, Type) {
	val = notKnownYet(val) // it declares nothing this round
	switch {
	case ann != nil:
		return f.annotatedIvarValue(n, val, ann)
	case val.provisional, f.awaitedWriterParam(n, val):
		return f.provisionalIvarValue(n, val)
	case f.discover && f.uncalledWriter(n):
		return val, nil // declares nothing: the ivar's other writes do, and the parameter then takes their type (decision 445)
	}
	return val, val.typ
}

// uncalledWriter: an unannotated attr writer no call types writes its parameter; discovery notes the ivar so the
// parameter can take the ivar's type from its other writes, or untyped when there are none (decision 445).
func (f *fctx) uncalledWriter(n *parser.InstanceVariableWriteNode) bool {
	if f.m == nil || !f.m.attrWriter || len(f.m.Params) != 1 || !f.m.Params[0].UncalledWriter {
		return false
	}
	known := f.lenient() || f.m.Params[0].NilWriter // a gem's is marked only when the solve saw nothing reach it (decision 644)
	if _, ok := n.Value.(*parser.LocalVariableReadNode); !ok || !known && f.c.writerReachable(f.m.Name) {
		return false
	}
	if iv := f.c.findIvar(f.owner, n.Name); iv != nil && f.m.valueGen && f.m.Params[0].NilWriter {
		iv.Type = optOf(iv.Type)
	}
	if f.c.uncalledWriters == nil {
		f.c.uncalledWriters = map[*Method]ivarKey{}
	}
	f.c.uncalledWriters[f.m] = ivarKey{f.owner, n.Name}
	return true
}

// awaitedWriterParam: a solving pass's attr writer write of a still-awaited param is bottom, so `l.x += n` callers can type it (decision 394).
func (f *fctx) awaitedWriterParam(n *parser.InstanceVariableWriteNode, val expr) bool {
	if !f.c.round || f.m == nil || !f.m.attrWriter || len(f.m.Params) != 1 || !isAny(val.typ) {
		return false
	}
	p := f.m.Params[0]
	_, ok := n.Value.(*parser.LocalVariableReadNode)
	return ok && p.Pending != "" && isAny(p.Type)
}

// provisionalIvarValue is bottom until converged (decision 383): a round's provisional value neither declares an ivar
// (discovery leaves it to its other writes; nil decl) nor widens one (cast to its type, as 358 does for a local).
func (f *fctx) provisionalIvarValue(n *parser.InstanceVariableWriteNode, val expr) (expr, Type) {
	iv := f.c.findIvar(f.owner, n.Name)
	switch {
	case iv != nil:
		return expr{x: f.coerceSite("ivar "+iv.Name, n, val, iv.Type), typ: iv.Type}, iv.Type
	case f.discover:
		if k := (ivarKey{f.owner, n.Name}); !f.c.ivarReadFirst[k] && f.m != nil && setsFirst(f.m, n) {
			if f.c.ivarInitFirst == nil {
				f.c.ivarInitFirst = map[ivarKey]bool{}
			}
			f.c.ivarInitFirst[k] = true
		}
		return val, nil
	}
	return val, val.typ
}

// setsFirst: m is an initialize that always runs the ivar write n, before anything could read the ivar: n is one of
// its own statements, and nothing up to it returns or calls a method of self.
func setsFirst(m *Method, n *parser.InstanceVariableWriteNode) bool {
	if m.Name != "initialize" || m.Node == nil {
		return false
	}
	body, _ := m.Node.Body.(*parser.StatementsNode)
	for body != nil && len(body.Body) == 1 { // `def initialize(v) = (@v = v)`
		p, ok := body.Body[0].(*parser.ParenthesesNode)
		if !ok {
			break
		}
		body, _ = p.Body.(*parser.StatementsNode)
	}
	if body == nil {
		return false
	}
	var leaves func(parser.Node) bool
	leaves = func(n parser.Node) bool {
		switch n := n.(type) {
		case *parser.ReturnNode, *parser.SuperNode, *parser.ForwardingSuperNode, *parser.YieldNode, *parser.SelfNode:
			return true
		case *parser.CallNode:
			if n.Receiver == nil {
				return true
			}
		}
		return slices.ContainsFunc(n.CompactChildNodes(), leaves)
	}
	for _, st := range body.Body {
		if leaves(st) {
			return false
		}
		if st == parser.Node(n) {
			return true
		}
	}
	return false
}

// genIvarRead is an @x read: narrowed, an includer's by name, nil before discovery types it, else the field.
func (f *fctx) genIvarRead(n *parser.InstanceVariableReadNode) expr {
	if v := f.scope.lookup(ivarNarrowKey(n.Name)); v != nil { // narrowed (decision 148)
		return expr{x: goExpr(v.goName), typ: v.typ}
	}
	if f.includerIvar(n.Name) || !f.discover && f.descendantIvar(n.Name) {
		return f.namedIvarRead(n, n.Name, goCall("rbIvarGet", "", goExpr(f.selfCode), goCall("Symbol", "", strLit(n.Name))))
	}
	if f.readsUnassigned(n.Name) {
		return expr{x: leaf("nil"), typ: TNil{}}
	}
	iv := f.ivar(n, n.Name, nil)
	return withNode(ivarPath(goIdentOr(f.selfCode), iv), iv.Type)
}

// genIncluderIvarWrite is a module's write of an ivar its includer's class keeps: set by name.
func (f *fctx) genIncluderIvarWrite(n *parser.InstanceVariableWriteNode) expr {
	v := f.genExpr(n.Value, nil)
	tmp := f.newTmp()
	f.varDecl(tmp, "any", f.coerce(n.Value, v, TAny{}))
	f.exprStmt(goCall("rbIvarSet", "", goExpr(f.selfCode), goCall("Symbol", "", strLit(n.Name)), goExpr(tmp)))
	return expr{x: goExpr(tmp), typ: TAny{}, done: true}
}

// genIvarExpr handles @x reads and writes (and hands @@x to genClassVarExpr).
func (f *fctx) genIvarExpr(n parser.Node) expr {
	if e, ok := f.genReboundIvar(n); ok {
		return e
	}
	switch n := n.(type) {
	case *parser.ClassVariableReadNode, *parser.ClassVariableWriteNode, *parser.ClassVariableOperatorWriteNode, *parser.ClassVariableOrWriteNode, *parser.ClassVariableAndWriteNode:
		return f.genClassVarExpr(n)
	case *parser.InstanceVariableReadNode:
		f.noMemberIvar(n, n.Name)
		e := f.genIvarRead(n)
		if f.lenient() && e.encoding() == "" && isClass(stripOpt(e.typ), "String") {
			if enc := f.gemIvarEnc(n.Name); enc != "" {
				return e.withEnc(enc)
			}
		}
		return e
	case *parser.InstanceVariableWriteNode:
		if f.owner == nil || !f.c.isData(f.owner) { // a Data's raises FrozenError, whatever the name
			f.noMemberIvar(n, n.Name)
		}
		return f.genIvarWrite(n)
	case *parser.InstanceVariableOperatorWriteNode:
		f.noMemberIvar(n, n.Name)
		iv := f.ivar(n, n.Name, nil)
		code := f.ivarCode(iv)
		cur := expr{x: code, typ: iv.Type}
		if v := f.scope.lookup(ivarNarrowKey(n.Name)); v != nil { // narrowed: @x is non-nil here (decision 148)
			cur = expr{x: goExpr(v.goName), typ: v.typ}
		}
		cur = f.holdLeft(n, &parser.InstanceVariableReadNode{Name: n.Name}, cur, n.Value)
		val := f.genOp(n, cur, n.BinaryOperator, n.Value)
		if n.BinaryOperator != "<<" {
			val = f.strFreshWrap(n, val) // `@s += x` is a new String: the analysis's fresh site when @s is mutable
		}
		f.noteLoopWrite(ivarNarrowKey(n.Name), val.typ)
		f.unnarrow(ivarNarrowKey(n.Name))
		f.joinIvar(iv, val, nil) // the stored value is the operator's result, never a literal
		val, to := f.checkFrozen(n, val, iv)
		f.assignTo(to, f.coerceSite("ivar "+iv.Name, n, val, iv.Type))
		f.markIvar(iv)
		if isOpt(iv.Type) && !isAny(stripOpt(iv.Type)) && !isOpt(val.typ) && !isNil(val.typ) && !isAny(val.typ) {
			f.narrowIvar(iv)
			return withDeref(code, iv.Type, expr{typ: stripOpt(iv.Type), done: true})
		}
		return expr{x: code, typ: iv.Type, done: true}
	}
	f.c.unsupported(f.f, n)
	return expr{}
}

// genClassVarExpr handles @@x: a package variable of the class whose body
// first assigned it, shared by its subclasses (and a module's includers).
func (f *fctx) genClassVarExpr(n parser.Node) expr {
	switch n := n.(type) {
	case *parser.ClassVariableReadNode:
		if f.lookupClassVar(n.Name) == nil && !f.lenient() { // nothing assigns it: MRI's NameError where the read runs (decision 364)
			if f.pass == 2 {
				f.c.warn(f.f, n, "uninitialized class variable %s: raises NameError if this line runs", n.Name)
			}
			owner := "Object"
			if len(f.lex) > 0 {
				owner = f.lex[len(f.lex)-1].RubyName
			}
			msg := fmt.Sprintf("uninitialized class variable %s in %s", n.Name, owner)
			return expr{x: goCall("panic", "", goCall("NewNameError", "", goCall("Ref", "", goCall("String", "", strLit(msg))))), typ: TVoid{}, stmt: true, noreturn: true}
		}
		k := f.classVar(n, n.Name)
		return f.classVarRead(k, n.Name)
	case *parser.ClassVariableWriteNode:
		k := f.classVar(n, n.Name)
		t := f.c.constType(k)
		val := f.genExpr(n.Value, t)
		f.assignTo(goExpr(k.GoName), f.coerce(n, val, t))
		f.classVarSet(k)
		return expr{x: goExpr(k.GoName), typ: t, done: true}
	case *parser.ClassVariableOperatorWriteNode:
		k := f.classVar(n, n.Name)
		t := f.c.constType(k)
		val := f.genOp(n, f.holdLeft(n, &parser.ClassVariableReadNode{Name: n.Name}, f.classVarRead(k, n.Name), n.Value), n.BinaryOperator, n.Value)
		f.assignTo(goExpr(k.GoName), f.coerce(n, val, t))
		return expr{x: goExpr(k.GoName), typ: t, done: true}
	case *parser.ClassVariableAndWriteNode: // `@@x &&= v` is `@@x && (@@x = v)`
		w := &parser.ClassVariableWriteNode{Name: n.Name, NameLoc: n.NameLoc, Value: n.Value, Location: n.Location}
		return f.genExpr(&parser.AndNode{Left: &parser.ClassVariableReadNode{Name: n.Name, Location: n.NameLoc}, Right: w, Location: n.Location}, nil)
	case *parser.ClassVariableOrWriteNode:
		k := f.classVar(n, n.Name)
		t := f.c.constType(k)
		if !k.inMethod {
			return f.genOrAssign(n, expr{x: goExpr(k.GoName), typ: t}, n.Value)
		}
		return f.orAssignGuarded(n, k, n.Value)
	}
	f.c.unsupported(f.f, n)
	return expr{}
}

// orAssignGuarded is `x ||= v` of a variable with a set flag: unset reads as nil, so it is assigned then, as MRI's does
// (or when it holds nil or false).
func (f *fctx) orAssignGuarded(n parser.Node, k *Const, value parser.Node) expr {
	t := f.c.constType(k)
	cond := ast.Expr(&ast.UnaryExpr{Op: token.NOT, X: constSet(k)})
	if c := f.truthyQuiet(expr{x: goExpr(k.GoName), typ: t}); !noGo(c) {
		cond = &ast.BinaryExpr{X: cond, Op: token.LOR, Y: &ast.UnaryExpr{Op: token.NOT, X: &ast.ParenExpr{X: c}}}
	}
	f.openIf(nil, cond)
	f.indent++
	val := f.genExpr(value, t)
	f.assignTo(goExpr(k.GoName), f.coerce(n, val, t))
	f.assignTo(constSet(k), leaf("true"))
	f.indent--
	f.closeBlock()
	return expr{x: goExpr(k.GoName), typ: t, done: true}
}

// globalSet marks a written global's set flag, when it has one.
func (f *fctx) globalSet(k *Const) {
	if k.guarded {
		f.assignTo(constSet(k), leaf("true"))
	}
}

// classVarRead reads a class variable; one first assigned in a method checks its set flag.
func (f *fctx) classVarRead(k *Const, name string) expr {
	t := f.c.constType(k)
	if !k.inMethod {
		return expr{x: goExpr(k.GoName), typ: t}
	}
	owner := strings.TrimSuffix(k.RubyName, "::"+name)
	return expr{x: goCall("rbClassVarRead", "", constSet(k), goExpr(k.GoName), strLit(name), strLit(owner)), typ: t}
}

func (f *fctx) classVarSet(k *Const) {
	if k.inMethod {
		f.assignTo(constSet(k), leaf("true"))
	}
}

// classVar finds @@name from the code's class: its own, an ancestor's, or an included module's.
func (f *fctx) classVar(n parser.Node, name string) *Const {
	if k := f.lookupClassVar(name); k != nil {
		return k
	}
	f.errorf(n, "uninitialized class variable %s (rugaroo needs its first assignment in a class or module body)", name)
	return nil
}

func (f *fctx) lookupClassVar(name string) *Const { return f.c.classVarFrom(f.owner, f.lex, name) }

// classVarFrom is @@name as cls's code, written inside lex, reads it.
func (c *Compiler) classVarFrom(cls *Class, lex []*Class, name string) *Const {
	if cls != nil && cls.metaOf != nil {
		cls = cls.metaOf
	}
	if cls == nil {
		return nil
	}
	for _, a := range cls.ancestors() {
		if k := a.cvars[name]; k != nil {
			return k
		}
	}
	// Ruby looks @@x up from the lexical class: a module's method copied into its includer or prepender reads the
	// module's (decision 241)
	if len(lex) > 0 {
		for _, a := range lex[len(lex)-1].ancestors() {
			if k := a.cvars[name]; k != nil {
				return k
			}
		}
	}
	return nil
}

// ---- ivars

func (f *fctx) ivar(n parser.Node, name string, assigned Type) *Ivar {
	if f.owner == nil && f.c.topWhy != "" {
		f.errorf(n, "instance variables are only supported in struct classes and modules%s", f.c.topWhy)
	}
	if f.owner == nil || f.owner.universal || !f.owner.isStruct() && !f.owner.IsModule && !f.owner.hashBase {
		f.errorf(n, "instance variables are only supported in struct classes and modules")
	}
	if iv := f.owner.scratchIvars[name]; iv != nil {
		return iv
	}
	iv := f.c.findIvar(f.owner, name)
	if iv == nil {
		if p := f.untypedIvar(n, name, assigned); p != nil {
			return p
		}
	}
	f.nilableOnUntyped(iv, assigned)
	if iv == nil && f.owner.IsModule && f.lenient() { // gem code: an undeclared module ivar is untyped (decision 172)
		iv = f.c.declareIvar(f.owner, name, TAny{}, f.f, f.f.line(n.GetLocation().StartOffset))
	}
	declares := f.discover && assigned != nil && !isNil(assigned) && !isVoid(assigned) // decision 317: a module's own assignment declares it
	if iv == nil && f.owner.IsModule && !declares {
		f.errorf(n, "instance variable %s of module %s needs a type: `# @rbs %s: T` in the module body (decision 147)", name, f.owner.RubyName, name)
	}
	if iv == nil {
		if iv := f.nilIvar(name, assigned); iv != nil {
			return iv
		}
		if f.discover && assigned != nil && isNil(assigned) { // only ever nil: untyped after discovery (decision 169 for gems, 183 for user code)
			f.c.gemNilIvars = append(f.c.gemNilIvars, gemNilIvar{cls: f.owner, name: name, srcPos: srcPos{f.f, f.f.line(n.GetLocation().StartOffset)}})
		}
		if f.discover && assigned != nil && !isNil(assigned) && !isVoid(assigned) {
			assigned = subst(assigned, map[string]Type{"Self": TClass{C: f.owner}}) // `@me = self` in a generic body: the field holds the owner
			if f.c.ivarReadFirst[ivarKey{f.owner, name}] || f.c.mayBeUnset(f.owner, name) {
				assigned = optOf(assigned)
			}
			iv := f.c.declareIvar(f.owner, name, assigned, f.f, f.f.line(n.GetLocation().StartOffset))
			iv.joins = !f.lenient()
			f.noteIvarWrite(iv, n, assigned)
			return iv
		}
		if f.c.unknownNow() {
			// every write so far stored a value not known yet: the ivar is not known yet either, not an error. It is
			// not declared, so the round that types a write declares it (docs/research/inference-2026-11.md)
			return &Ivar{Name: name, Type: TAny{Unknown: true}, Owner: f.owner}
		}
		f.errorf(n, "instance variable %s has no known type; assign it in initialize or add `# @rbs %s: T`", name, name)
	}
	return iv
}

// writtenIvar is the ivar n writes a decl value to, noting whether the value was read out of storage (decision 392).
func (f *fctx) writtenIvar(n *parser.InstanceVariableWriteNode, decl Type) *Ivar {
	f.storageWrite = f.discover && isAny(decl) && f.lenient() && f.storageRead(n.Value)
	defer func() { f.storageWrite = false }()
	return f.ivar(n, n.Name, decl)
}

// untypedIvar is a gem ivar discovery has so far seen written only untyped values read back out of storage (an
// element of an untyped container: `@tree, @src = *@stack.pop`, `@tree = opts[:tree]`): a stand-in, untyped, that
// reads and writes but declares nothing, so a typed write anywhere in the class declares it whatever the method
// order, and the stored values convert where they land (decision 225). Any other untyped value (a method's untyped
// return: liquid's `@name = Expression.parse(m)`, which may be a VariableLookup) declares it untyped, as the first
// write always did; one only storage wrote is declared untyped after discovery (decision 392).
func (f *fctx) untypedIvar(n parser.Node, name string, assigned Type) *Ivar {
	if !f.discover || !f.lenient() || f.owner.IsModule || !f.owner.isStruct() {
		return nil
	}
	stored := assigned != nil && isAny(assigned) && f.storageWrite
	if p := f.c.pendingIvar(f.owner, name); p != nil && (assigned == nil || isNil(assigned) || stored) {
		return p
	}
	if !stored {
		return nil
	}
	if f.c.untypedIvars == nil {
		f.c.untypedIvars = map[ivarKey]*pendingIvar{}
	}
	p := &pendingIvar{iv: &Ivar{Name: name, Type: TAny{}, Owner: f.owner}, srcPos: srcPos{f.f, f.f.line(n.GetLocation().StartOffset)}}
	f.c.untypedIvars[ivarKey{f.owner, name}] = p
	return p.iv
}

// storageRead is a value read back out of a container (decision 392): an element (`h[k]`, `a.pop`, `a.last`, ...)
// of an untyped value or an Array or Hash.
func (f *fctx) storageRead(n parser.Node) bool {
	c, ok := n.(*parser.CallNode)
	if !ok || c.Receiver == nil {
		return false
	}
	if !storageCall(c) {
		return false
	}
	t := stripOpt(f.probeType(c.Receiver, nil))
	if k, ok := t.(TClass); ok {
		return k.C.RubyName == "Array" || k.C.RubyName == "Hash"
	}
	return isAny(t) || isNil(t) // nil: an ivar discovery has not typed yet
}

// storageCall is a call that reads an element of its receiver.
func storageCall(n parser.Node) bool {
	c, ok := n.(*parser.CallNode)
	if !ok || c.Receiver == nil {
		return false
	}
	switch c.Name {
	case "[]", "fetch", "dig", "pop", "shift", "first", "last", "delete":
		return true
	}
	return false
}

// storageDestructure is a multiple assignment's value whose fields are read back out of storage: a held Array
// (`a, b = env`, `*env`) or a storageRead (`a, b = *@stack.pop`).
func (f *fctx) storageDestructure(n parser.Node) bool {
	if a, ok := n.(*parser.ArrayNode); ok && len(a.Elements) == 1 {
		n = a.Elements[0]
	}
	if s, ok := n.(*parser.SplatNode); ok {
		n = s.Expression
	}
	switch n.(type) {
	case *parser.LocalVariableReadNode, *parser.InstanceVariableReadNode:
		return true
	}
	return f.storageRead(n)
}

// nilIvar notes a discovery-time `@x = nil` where @x has no type yet (decision 182): a subclass that typed it first
// gives it up to this class, nilable; otherwise a later subclass assignment declares it here.
func (f *fctx) nilIvar(name string, assigned Type) *Ivar {
	if !f.discover || assigned == nil || !isNil(assigned) || !f.owner.isStruct() {
		return nil
	}
	if f.c.nilIvars == nil {
		f.c.nilIvars = map[ivarKey]bool{}
	}
	f.c.nilIvars[ivarKey{f.owner, name}] = true
	return f.c.subclassIvar(f.owner, name)
}

func (f *fctx) ivarCode(iv *Ivar) ast.Expr { return ivarPath(goExpr(f.selfCode), iv) }

// readsUnassigned is a discovery read of an ivar no assignment has typed
// yet (`unless @x; @x = ...`): it reads nil, and the ivar is declared T? by
// the write that follows, since MRI's reads nil there (decision 148).
func (f *fctx) readsUnassigned(name string) bool {
	if !f.discover || f.owner == nil || f.c.findIvar(f.owner, name) != nil || f.c.pendingIvar(f.owner, name) != nil { // a module's too (decision 317)
		return false
	}
	if w := f.c.initWritesOf(f.owner); f.m != nil && w.ivars[name] && !w.runs[f.m.Name] {
		return true // initialize wrote it before this method could run (decision 394): nil here is discovery's order, not MRI's
	}
	if f.owner.RubyName == mainClass && f.c.topIvars != nil { // known from the order of main's statements (decision 667)
		return true
	}
	if f.c.ivarReadFirst == nil {
		f.c.ivarReadFirst = map[ivarKey]bool{}
	}
	f.c.ivarReadFirst[ivarKey{f.owner, name}] = true
	return true
}

// narrowIvar reads iv as non-nil from here on in this scope (decision 148).
func (f *fctx) narrowIvar(iv *Ivar) {
	v := &local{name: ivarNarrowKey(iv.Name), goName: goRender(f.ivarCode(iv)), typ: iv.Type}
	f.applyNarrow([]narrowInfo{{local: v, typ: stripOpt(iv.Type)}})
}

// ivarLocal is @x as a local genCond can narrow, like attrLocal's readers.
func (f *fctx) ivarLocal(n *parser.InstanceVariableReadNode) *local {
	if v := f.scope.lookup(ivarNarrowKey(n.Name)); v != nil {
		return v
	}
	if f.readsUnassigned(n.Name) {
		return nil // genIvarExpr's nil
	}
	iv := f.ivar(n, n.Name, nil)
	return &local{name: ivarNarrowKey(n.Name), goName: goRender(f.ivarCode(iv)), typ: iv.Type}
}

// afterCall forgets narrowed ivars once a call through self ran a method
// the program defines, which may have reassigned them; prelude methods and
// attribute readers leave self's ivars alone (decision 148).
func (f *fctx) afterCall(n *parser.CallNode) {
	if f.hasNarrowedIvar() && f.callDropsIvars(n) {
		f.unnarrowIvars()
	}
}

// callDropsIvars reports whether call n goes through self to a method the program defines (decision 148).
func (f *fctx) callDropsIvars(n *parser.CallNode) bool {
	if n.Receiver != nil && !isSelf(n.Receiver) {
		return false
	}
	var m *Method
	if f.owner != nil {
		if e := f.owner.lookup(n.Name); e != nil {
			m = e.M
		}
	}
	if m == nil {
		m = f.c.topDefs[n.Name]
	}
	if m == nil {
		return f.c.programDefines(n.Name) // a module's call to its includer's method; `class`, `raise` are no one's
	}
	return (m.File == nil || !m.File.isPrelude()) && m.Kind != kindAttrReader && !ivarLeaf(m)
}

// ivarLeaf: a def whose body writes no ivar and runs nothing that could (no self call, yield, super, send or Proc call) leaves self's ivars as they were.
func ivarLeaf(m *Method) bool {
	if m.Node == nil || m.Node.Body == nil || m.Node.Parameters != nil && m.Node.Parameters.Block != nil {
		return false
	}
	return !anyNode(m.Node.Body, func(x parser.Node) bool {
		if _, write := ivarUse(x); write {
			return true
		}
		switch x := x.(type) {
		case *parser.YieldNode, *parser.SuperNode, *parser.ForwardingSuperNode, *parser.BlockArgumentNode, *parser.XStringNode:
			return true
		case *parser.CallNode:
			return x.Receiver == nil || isSelf(x.Receiver) || strings.Contains(x.Name, "instance_variable") || x.Name == "send" || x.Name == "__send__" || x.Name == "call" || x.Name == "public_send" || strings.HasSuffix(x.Name, "eval")
		}
		return false
	})
}

// programDefines reports whether a class or module of the program (not the prelude) defines name.
func (c *Compiler) programDefines(name string) bool {
	if c.programNames == nil {
		c.programNames = map[string]bool{}
		for _, cls := range c.classes {
			for _, m := range cls.MethodList {
				if m.File == nil || !m.File.isPrelude() {
					c.programNames[m.Name] = true
				}
			}
		}
	}
	return c.programNames[name]
}

func (f *fctx) hasNarrowedIvar() bool {
	for sc := f.scope; sc != nil; sc = sc.parent {
		for name, v := range sc.vars {
			if v.base != nil && isSelfViewKey(name) {
				return true
			}
		}
	}
	return false
}

func (f *fctx) unnarrowIvars() {
	for key := range f.loopWrites { // a loop being probed: whatever it narrowed the ivar to may not hold
		if isSelfViewKey(key) {
			f.noteLoopWrite(key, TAny{})
		}
	}
	for sc := f.scope; sc != nil; sc = sc.parent {
		for name, v := range sc.vars {
			if v.base != nil && isSelfViewKey(name) {
				delete(sc.vars, name)
			}
		}
	}
}

// isBlockParam reports whether n reads the method's own &block parameter.
func (f *fctx) isBlockParam(n parser.Node) bool {
	lv, ok := n.(*parser.LocalVariableReadNode)
	if !ok || f.m == nil || f.m.BlockParam == "" || lv.Name != f.m.BlockParam {
		return false
	}
	v := f.scope.lookup(lv.Name)
	return v == nil || v.goName == optBlockGo || v.base != nil && v.base.goName == optBlockGo
}

// blockParamValue reads the method's own &block as a Proc value, marking the
// block escaped so it takes `self` as a leading Go param (decision 164).
func (f *fctx) blockParamValue(n parser.Node) expr {
	b := f.blockSig
	if b == nil {
		f.errorf(n, "the block parameter &%s has no block signature", f.m.BlockParam)
	}
	return expr{x: goCall("Ref", "", leaf("blk")), typ: TFunc{Params: b.Params, Ret: b.Ret, Proc: true, Rest: b.Rest, Self: f.blockSelf(n), SelfPending: b.SelfPending, Src: b.Src}}
}

// genLocalRead reads a local, or the method's own &block as a Proc value when
// it is stored (decision 164).
func (f *fctx) genLocalRead(n *parser.LocalVariableReadNode) expr {
	if f.isBlockParam(n) && f.m != nil && f.m.Block != nil && !f.m.Block.Optional && !f.m.Iterator {
		return f.blockParamValue(n)
	}
	if slices.Contains(f.selfInit, n.Name) && f.visibleLocal(n.Name) == nil && f.sameScopeLocal(n.Name) == nil {
		return expr{x: leaf("nil"), typ: TNil{}, lit: true}
	}
	v := f.readLocal(n)
	if f.pass == 1 && v.base == nil && isNil(v.typ) {
		key := f.localKey(n.Name)
		if t := f.laterTyped[key]; t != nil {
			return expr{x: goExpr(v.goName), typ: t}
		}
		if f.nilReads != nil {
			f.nilReads[key] = true
		}
	}
	if f.pass == 2 && v.base == nil && isNil(v.typ) { // a local only ever nil: nil itself, whatever reads it (#309)
		return expr{x: leaf("nil"), typ: TNil{}, lit: true}
	}
	out := expr{x: goExpr(v.goName), typ: v.typ, view: v.view}
	if v.node != nil {
		out.x = v.node
	}
	if info := v.owner(); binCarrier(v.typ) && info != nil {
		if enc, ok := info.encBetween(n.Location.StartOffset); ok && n.Location.Length > 0 {
			out = out.withEnc(enc)
		} else if before := n.Location.StartOffset < info.encAt && n.Location.Length > 0; before && info.wasBin || !before && info.isBin(nil) {
			out.bin, out.binDeps = true, []*localInfo{info}
		} else if !before && isClass(stripOpt(v.typ), "String") {
			out.enc = info.enc
		}
	}
	return out
}

// attrLocal treats a receiver-less call of self's attribute reader as a
// local for narrowing: readers are pure, so `if resource.is_a?(Array)`
// may narrow `resource` for the branch, like Ruby programmers expect.
func (f *fctx) attrLocal(n parser.Node) *local {
	if iv, ok := n.(*parser.InstanceVariableReadNode); ok {
		return f.ivarLocal(iv)
	}
	call, ok := n.(*parser.CallNode)
	if !ok || call.Receiver != nil || call.Arguments != nil || call.Block != nil || f.owner == nil {
		return nil
	}
	if v := f.scope.lookup(attrNarrowKey(call.Name)); v != nil {
		return v
	}
	e := f.owner.lookup(call.Name)
	if e == nil || e.M.Kind != kindAttrReader {
		return nil
	}
	x := f.genExpr(call, nil)
	return &local{name: attrNarrowKey(call.Name), goName: x.src(), typ: x.typ}
}

// narrowString reads a String? local that was just assigned a String as String for the rest of its branch.
func (f *fctx) narrowString(name string) {
	v := f.visibleLocal(name)
	if v == nil || v.base != nil && typeEq(v.typ, f.cls("String")) { // assignLocal kept it narrowed
		return
	}
	t := v.typ
	if info := f.localInfo(name); info != nil && info.typ != nil && f.pass == 2 {
		t = info.typ // the Go variable's type is the join (rack's param is also a Symbol)
	}
	str := f.cls("String")
	switch {
	case f.c.goType(t) == "any":
		f.applyNarrow([]narrowInfo{{local: v, typ: str, code: assertX(goExpr(v.goName), f.c.goType(str))}})
	case isOpt(t) && isClass(t.(TOpt).Elem, "String"):
		f.applyNarrow([]narrowInfo{{local: v, typ: str}})
	}
}

// genIvarsEval is a gem's `child.instance_eval do @x = v; ... end` on an untyped receiver (an inherited hook seeding a
// subclass's class-level ivars): each write is rbIvarSet on the receiver, as instance_variable_set (decision 172).
func (f *fctx) genIvarsEval(b *parser.BlockNode, recv expr) (expr, bool) {
	st, ok := b.Body.(*parser.StatementsNode)
	if !f.lenient() || !isAny(recv.typ) || !ok || len(st.Body) == 0 {
		return expr{}, false
	}
	for _, x := range st.Body {
		if _, ok := x.(*parser.InstanceVariableWriteNode); !ok {
			return expr{}, false
		}
	}
	tmp := f.newTmp()
	f.define(goExpr(tmp), nodeOf(recv))
	last := expr{x: leaf("nil"), typ: TNil{}, lit: true}
	for _, x := range st.Body {
		w := x.(*parser.InstanceVariableWriteNode) //nolint:forcetypeassert // checked above
		v := f.genExpr(w.Value, nil)
		val := f.newTmp()
		f.varDecl(val, "any", f.coerce(w.Value, v, TAny{}))
		f.exprStmt(goCall("rbIvarSet", "", goExpr(tmp), goCall("Symbol", "", strLit(w.Name)), goExpr(val)))
		last = expr{x: goExpr(val), typ: TAny{}}
	}
	return last, true
}

// annotatedIvarValue is `@x = v #: T` (or T.let): v as T, and T as the ivar's declared type.
func (f *fctx) annotatedIvarValue(n parser.Node, val expr, ann Type) (expr, Type) {
	ann = adoptBind(ann, val.typ)
	val = f.unionToAnn(n, val, ann)
	if isAny(val.typ) && !isAny(ann) { // `@args = T.let(untyped, Args)`: converted, not just relabeled
		val = withNode(f.coerce(n, val, ann), ann)
	}
	if tc, ok := ann.(TClass); ok && !typeEq(val.typ, ann) { // `@input = T.let(Array(input), T::Array[String])`: a converted copy
		if code, ok := f.lenientClass(n, val, tc); ok {
			val = expr{x: code, typ: ann}
		}
	}
	if o, ok := val.typ.(TOpt); ok && !isOpt(ann) && typeEq(o.Elem, ann) { // `@name = T.let(name, String)` of a String?
		if !f.lenient() && f.nilAt(n) {
			return expr{x: xOf(f.nilUnwrap(n, val, ann)), typ: ann}, ann
		}
		if !f.lenient() {
			f.nilErrorf(n, "possibly-nil %s where %s is expected; check it first (`if x`, `x ||= ...`, `return unless x`)", val.typ, ann)
		}
		val = expr{x: goCall("rbMust", "", xOf(val), strLit(ann.String())), typ: ann} // nil raises, as sorbet-runtime's T.let does (decision 172)
	}
	if (isAny(ann) || isUnion(ann)) && !isAny(val.typ) && !isUnion(val.typ) && !isNil(val.typ) && !isVoid(val.typ) { // `@s = "x" #: untyped`: a String in the any, not Go's string
		val = withNode(f.coerce(n, val, ann), ann)
	}
	if o, ok := ann.(TOpt); ok && !isOpt(val.typ) && !isNil(val.typ) && !isAny(val.typ) {
		val.typ = o.Elem // a T into a T? ivar: coerce wraps it
	} else {
		val.typ = ann
	}
	return val, ann // `@x = [] #: Array[T]` declares the ivar's type
}

// unionToAnn converts, rather than relabels, a union value written to an annotated ivar: a union is Go any.
func (f *fctx) unionToAnn(n parser.Node, val expr, ann Type) expr {
	if isUnion(val.typ) && !isUnion(ann) {
		return withNode(f.coerce(n, val, ann), ann)
	}
	return val
}

// byValueType is a type Go holds by value, with no nil of its own: a non-struct, immutable class (Symbol, String, Integer).
func byValueType(t Type) bool {
	cl, ok := t.(TClass)
	return ok && !cl.C.isStruct() && !cl.C.mutable() && !cl.C.IsModule
}

// nilableOnUntyped makes a gem ivar of a value type nilable when discovery assigns it an untyped value, which may be nil
// (kramdown's `@tree, @text_type = @stack.pop`): a Symbol field cannot hold it (decision 330).
func (f *fctx) nilableOnUntyped(iv *Ivar, assigned Type) {
	if iv != nil && f.discover && f.lenient() && isAny(assigned) && byValueType(iv.Type) {
		iv.Type = optOf(iv.Type)
	}
}

// sendCall is a send-family call by a computed name: `obj.send(name, v)`, which may reach any writer.
var sendCall = regexp.MustCompile(`\b(?:send|public_send|__send__)\s*\(?\s*[^:\s)]`)

// assignTo matches a call of attr writer name in Ruby text: `x.attr = v`, `x.attr ||= v`.
func assignTo(name string) *regexp.Regexp {
	attr := regexp.QuoteMeta(strings.TrimSuffix(name, "="))
	return regexp.MustCompile(`\.\s*` + attr + `\s*(?:\|\||&&|\*\*|<<|>>|[-+*/%|&^])?=(?:[^=~>]|$)`)
}

// writerReachable: an untyped receiver's `obj.x = v` (or `x ||=`, `x +=`), a `:x=` Symbol or a send by a computed
// name may reach writer name in a program file, so a writer no typed call types stays untyped (decision 445).
func (c *Compiler) writerReachable(name string) bool {
	if r, ok := c.writerReach[name]; ok {
		return r
	}
	if c.writerReach == nil {
		c.writerReach = map[string]bool{}
	}
	assign := assignTo(name)
	r := c.symbolLiterals()[name]
	for _, f := range c.allCode() {
		if r {
			break
		}
		r = assign.Match(f.Src) || sendCall.Match(f.Src)
	}
	c.writerReach[name] = r
	return r
}
