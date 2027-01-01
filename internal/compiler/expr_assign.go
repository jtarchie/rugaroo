package compiler

import (
	"cmp"
	"go/ast"
	"go/token"
	"slices"
	"strconv"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// genOrAssign renders `x ||= value` for a target whose current value is cur.
// The value is evaluated only when x is nil (or falsy, for untyped/bool).
func (f *fctx) genOrAssign(n parser.Node, cur expr, value parser.Node, written ...func(expr)) expr {
	return f.genOrAssignTo(n, cur, nil, value, written...)
}

// genOrAssignTo is genOrAssign; iv is the target when it is an instance variable.
func (f *fctx) genOrAssignTo(n parser.Node, cur expr, iv *Ivar, value parser.Node, written ...func(expr)) expr {
	elem := stripOpt(cur.typ)
	var cond ast.Expr
	var want Type
	switch {
	case isAny(elem):
		cond, want = &ast.UnaryExpr{Op: token.NOT, X: f.truthy(n, cur)}, TAny{}
	case isOpt(cur.typ) && isClass(elem, "Boolean"):
		cond, want = &ast.UnaryExpr{Op: token.NOT, X: optTruthy(cur.x, cur.typ)}, cur.typ
	case isOpt(cur.typ):
		cond, want = optIsNil(cur.x, cur.typ), cur.typ
	case isClass(cur.typ, "Boolean"):
		cond, want = &ast.UnaryExpr{Op: token.NOT, X: cur.x}, cur.typ
	case unionFalsy(cur.typ): // a union holding nil or false (decision 150)
		cond, want = &ast.UnaryExpr{Op: token.NOT, X: callOf(ast.NewIdent("rbTruthy"), cur.x)}, cur.typ
	default:
		// never nil or false: Ruby leaves it alone and skips the value
		return expr{x: cur.x, typ: cur.typ, done: true}
	}
	f.openIf(nil, cond)
	f.indent++
	saved := f.enterBlock()
	v := f.genExpr(value, elem)
	if v.noreturn { // `x ||= raise(...)`
		f.exprStmt(nodeOf(v))
	} else {
		to := cur.x
		if iv != nil { // only the write asks whether self is frozen
			v, to = f.checkFrozen(n, v, iv)
		}
		f.assignTo(to, f.coerce(value, v, want))
		for _, w := range written {
			w(f.justSet(expr{x: cur.x, typ: want}, v))
		}
	}
	f.leaveBlock(saved)
	f.indent--
	f.closeBlock()
	if v.noreturn && !isOpt(cur.typ) {
		return expr{x: cur.x, typ: cur.typ, done: true}
	}
	return f.settled(cur, v) // set or already truthy: its nil member is gone (decision 241)
}

// justSet is cur right after `cur = v`, for the writer: v's own member of a union, which a parameter typed by its calls may be.
func (f *fctx) justSet(cur, v expr) expr {
	if u, ok := cur.typ.(TUnion); ok {
		if _, ok := v.typ.(TClass); ok && !isAny(v.typ) && !isNil(v.typ) && slices.ContainsFunc(u.Members, func(m Type) bool { return typeEq(m, v.typ) }) {
			return expr{x: &ast.TypeAssertExpr{X: xOf(cur), Type: f.c.goTypeX(v.typ)}, typ: v.typ, done: true}
		}
	}
	return f.settled(cur, v)
}

// settled is cur after `cur ||= v`: without its nil when v is never nil.
func (f *fctx) settled(cur, v expr) expr {
	if isOpt(cur.typ) && !isAny(stripOpt(cur.typ)) && !isOpt(v.typ) && !isNil(v.typ) {
		return withDeref(cur.x, cur.typ, expr{typ: stripOpt(cur.typ), done: true})
	}
	return f.unionSet(cur, v)
}

// unionSet is cur once v is stored in it: a union without its nil member when v is never nil.
func (f *fctx) unionSet(cur, v expr) expr {
	if u, ok := cur.typ.(TUnion); ok && !isOpt(v.typ) && !isNil(v.typ) && !unionFalsy(v.typ) && slices.ContainsFunc(u.Members, isNil) {
		rest := unionOf(slices.DeleteFunc(slices.Clone(u.Members), isNil)...)
		if isUnion(rest) {
			return expr{x: cur.x, typ: rest, done: true}
		}
		if _, ok := rest.(TClass); ok && !slices.ContainsFunc(u.Members, func(m Type) bool { return isClass(m, "Boolean") }) {
			return expr{x: &ast.TypeAssertExpr{X: xOf(cur), Type: f.c.goTypeX(rest)}, typ: rest, done: true}
		}
	}
	return expr{x: cur.x, typ: cur.typ, done: true}
}

// writeNilRead is `recv.x ||= v` (or `recv[k] ||= v`) whose reader answers only nil: the read runs, then the write always does.
func (f *fctx) writeNilRead(n parser.Node, cur expr, value parser.Node, write func(expr)) expr {
	f.emitExprStmt(n, cur)
	v := f.valueOf(f.genExpr(value, nil))
	if v.noreturn {
		return v
	}
	v.x = f.pinX(v.x)
	write(v)
	return expr{x: v.x, typ: v.typ, lit: v.lit, done: true}
}

func (f *fctx) genOrAssignLocal(n *parser.LocalVariableOrWriteNode) expr {
	if f.visibleLocal(n.Name) == nil && f.sameScopeLocal(n.Name) == nil { // one assigned in a branch before is not new (`a, b = x if c`, decision 248)
		// a new local starts out nil, so this is a plain assignment
		v := f.genExpr(n.Value, nil)
		if f.c.env.why() && isAny(v.typ) {
			f.setAnyOrigin(n.Name, f.untypedWhy(n.Value, 1).pre("||= from: "))
		}
		return f.assignLocal(n, n.Name, v, nil)
	}
	v := f.readLocal(&parser.LocalVariableReadNode{Name: n.Name, Location: n.Location})
	if v.base != nil {
		return expr{x: goExpr(v.goName), typ: v.typ, done: true} // narrowed: already set
	}
	if isNil(v.typ) { // only ever nil so far (`x = nil; x ||= v`): an assignment, which widens x to T?
		return f.assignLocal(n, n.Name, f.genExpr(n.Value, nil), nil)
	}
	mark := f.buf.Len()
	e := f.genOrAssign(n, expr{x: goExpr(v.goName), typ: v.typ}, n.Value)
	f.noteNilFlow(n.Name, n.Value)
	if info := f.localInfo(n.Name); info != nil {
		if f.buf.Len() == mark && info.reads > 0 {
			info.reads-- // never nil or false: no Go reads it here
		}
		if !isAncestorBlock(info.declBlock, f.block) {
			info.hoist = true
		}
	}
	if isOpt(v.typ) && !isOpt(e.typ) && (!f.lenient() || !f.mayBeNil(n.Value)) {
		f.applyNarrow([]narrowInfo{{local: v, typ: e.typ}}) // non-nil from here on
	}
	if nw, ok := f.narrowUnion(v, func(m Type) bool { return !isNil(m) }); ok && !isNil(e.typ) && !f.mayBeNil(n.Value) {
		f.applyNarrow([]narrowInfo{nw}) // a union's nil is gone from here on (decision 150)
		return expr{x: nw.code, typ: nw.typ, done: true}
	}
	return e
}

// mayBeNil: in gem code a `x ||= value` whose value is untyped or optional leaves x possibly nil (rubocop's `root ||=
// yield` before `root ||= if ...`: the second was compiled away as dead; decision 444). It probes the value again, so
// user code, whose values are typed, keeps the plain rule.
func (f *fctx) mayBeNil(n parser.Node) bool {
	var t Type
	if catchCompileError(func() { t = f.probeType(n, nil) }) != nil || t == nil {
		return true
	}
	u, isU := t.(TUnion)
	return isAny(t) || isOpt(t) || isNil(t) || isVoid(t) || isU && slices.ContainsFunc(u.Members, isNil)
}

func (f *fctx) genOrAssignIvar(n *parser.InstanceVariableOrWriteNode) expr {
	if e, ok := f.genReboundIvar(n); ok {
		return e
	}
	f.noMemberIvar(n, n.Name)
	iv := f.c.findIvar(f.owner, n.Name)
	if iv != nil && !f.discover && f.writesFrozen() { // `@x || (@x = v)`: only the write asks whether self is frozen
		w := &parser.InstanceVariableWriteNode{Name: n.Name, NameLoc: n.NameLoc, Value: n.Value, Location: n.Location}
		return f.genExpr(&parser.OrNode{Left: &parser.InstanceVariableReadNode{Name: n.Name, Location: n.NameLoc}, Right: w, Location: n.Location}, nil)
	}
	if iv == nil && f.discover {
		// first seen through ||=: it starts out nil
		var t Type
		if a := f.f.trailingAnnotation(n); a != "" {
			t = f.parseTypeAnn(n, a) // `@x ||= [] #: Array[T]` declares the ivar's type
		} else {
			var v expr
			f.probe(func() { v = f.genExpr(n.Value, nil) })
			t = v.typ
		}
		if !isOpt(t) && !isAny(t) && !isClass(t, "Boolean") && !isNil(t) {
			t = TOpt{Elem: t}
		}
		iv = f.ivar(n, n.Name, t)
	}
	if iv == nil {
		iv = f.ivar(n, n.Name, nil)
	}
	f.unnarrow(ivarNarrowKey(n.Name))
	if k, g := classOf(iv.Type), f.c.goType(iv.Type); k != nil && f.lenient() && !f.discover && !isOpt(iv.Type) && (g == k.ifaceName() || strings.HasPrefix(g, "*")) {
		// a gem's ivar typed by its only assignment is still nil until then (bindata's `@factory ||= @obj_class.new`)
		code := f.ivarCode(iv)
		f.openIf(nil, &ast.BinaryExpr{X: code, Op: token.EQL, Y: leaf("nil")})
		f.indent++
		saved := f.enterBlock()
		v, to := f.checkFrozen(n, f.genExpr(n.Value, iv.Type), iv)
		f.assignTo(to, f.coerceSite("ivar "+iv.Name, n.Value, v, iv.Type))
		f.leaveBlock(saved)
		f.indent--
		f.closeBlock()
		f.markIvar(iv)
		return expr{x: code, typ: iv.Type, done: true}
	}
	e := f.genOrAssignTo(n, expr{x: f.ivarCode(iv), typ: iv.Type}, iv, n.Value)
	f.markIvar(iv) // set or already truthy, so assigned either way
	if isOpt(iv.Type) && !isAny(stripOpt(iv.Type)) && !isOpt(e.typ) {
		f.narrowIvar(iv) // non-nil from here on (decision 148)
	}
	return e
}

func (f *fctx) genOrWrite(n parser.Node) expr {
	switch n := n.(type) {
	case *parser.LocalVariableOrWriteNode:
		return f.genOrAssignLocal(n)
	case *parser.InstanceVariableOrWriteNode:
		return f.genOrAssignIvar(n)
	case *parser.IndexOrWriteNode:
		return f.genIndexOrWrite(n)
	case *parser.CallAndWriteNode:
		return f.genAndAssignAttr(n)
	case *parser.IndexAndWriteNode:
		return f.genIndexAndWrite(n)
	case *parser.InstanceVariableAndWriteNode: // `@x &&= v` is `@x && (@x = v)`
		w := &parser.InstanceVariableWriteNode{Name: n.Name, NameLoc: n.NameLoc, Value: n.Value, Location: n.Location}
		return f.genExpr(&parser.AndNode{Left: &parser.InstanceVariableReadNode{Name: n.Name, Location: n.NameLoc}, Right: w, Location: n.Location}, nil)
	case *parser.LocalVariableAndWriteNode: // `x &&= v` is `x && (x = v)`
		w := &parser.LocalVariableWriteNode{Name: n.Name, Depth: n.Depth, NameLoc: n.NameLoc, Value: n.Value, Location: n.Location}
		return f.genExpr(&parser.AndNode{Left: &parser.LocalVariableReadNode{Name: n.Name, Depth: n.Depth, Location: n.NameLoc}, Right: w, Location: n.Location}, nil)
	}
	return f.genOrAssignAttr(n.(*parser.CallOrWriteNode))
}

func (f *fctx) genOpWrite(n parser.Node) expr {
	if n, ok := n.(*parser.IndexOperatorWriteNode); ok {
		return f.genIndexOpWrite(n)
	}
	return f.genOpAssignAttr(n.(*parser.CallOperatorWriteNode))
}

// genSafeWrite is `recv&.x += v` and its kin: write on a recv that is not nil, else nil without running v.
func (f *fctx) genSafeWrite(n, recv parser.Node, write func(expr) expr) expr {
	r := f.genExpr(recv, nil)
	if isNil(r.typ) || isClass(r.typ, "NilClass") {
		f.discard(f.valueOf(r))
		return expr{x: leaf("nil"), typ: TNil{}, lit: true}
	}
	return f.safeOn(n, r, write)
}

// genOpAssignAttr: `recv.x += v` is recv.x=(recv.x + v), and its value is the new one, not the writer's result.
func (f *fctx) genOpAssignAttr(n *parser.CallOperatorWriteNode) expr {
	if n.IsSAFE_NAVIGATION() {
		return f.genSafeWrite(n, n.Receiver, func(recv expr) expr {
			return f.genOpAssignAttr(&parser.CallOperatorWriteNode{Location: n.Location, Receiver: &exprNode{Node: n.Receiver, e: recv}, ReadName: n.ReadName, WriteName: n.WriteName, BinaryOperator: n.BinaryOperator, Value: n.Value})
		})
	}
	defer f.orderOperands(n)()
	recv := f.attrRecv(n.Receiver, n.ReadName)
	cur := f.holdLeft(n, attrRead(n.Receiver, n.ReadName), f.genMethodCall(n, recv, n.ReadName, nil, nil), n.Value)
	val := f.strFreshWrap(n, f.genOp(n, cur, n.BinaryOperator, n.Value))
	val.x = f.pinX(val.x)
	if f.nilGuarded[n] && isOpt(recv.typ) { // the reader's guard already raised on nil: the writer's receiver is not nil
		recv = withDeref(recv.x, recv.typ, expr{typ: stripOpt(recv.typ)})
	}
	f.callWriter(n, recv, n.WriteName, val)
	return expr{x: val.x, typ: val.typ, lit: val.lit, done: true}
}

// readGuarded is recv for the write of an `h[k] ||= v` whose read n guarded: that guard already raised on nil.
func (f *fctx) readGuarded(n parser.Node, recv expr) expr {
	if f.nilGuarded[n] && isOpt(recv.typ) {
		return withDeref(recv.x, recv.typ, expr{typ: stripOpt(recv.typ), bin: recv.bin, binDeps: recv.binDeps, enc: recv.enc})
	}
	return recv
}

// genOrAssignAttr: Ruby's `recv.x || recv.x = v`, so the writer runs only when the reader is nil/false.
func (f *fctx) genOrAssignAttr(n *parser.CallOrWriteNode) expr {
	if n.IsSAFE_NAVIGATION() {
		return f.genSafeWrite(n, n.Receiver, func(recv expr) expr {
			return f.genOrAssignAttr(&parser.CallOrWriteNode{Location: n.Location, Receiver: &exprNode{Node: n.Receiver, e: recv}, ReadName: n.ReadName, WriteName: n.WriteName, Value: n.Value})
		})
	}
	defer f.orderOperands(n)()
	recv := f.attrRecv(n.Receiver, n.ReadName)
	cur := f.genMethodCall(n, recv, n.ReadName, nil, nil)
	if f.nilGuarded[n] && isOpt(recv.typ) { // as in genOpAssignAttr
		recv = withDeref(recv.x, recv.typ, expr{typ: stripOpt(recv.typ)})
	}
	write := func(v expr) { f.callWriter(n, recv, n.WriteName, v) }
	switch {
	case isNil(cur.typ) || isVoid(cur.typ):
		return f.writeNilRead(n, cur, n.Value, write)
	case f.truthyQuiet(cur) == nil:
		return cur // never nil or false: the writer never runs
	}
	tmp := f.newTmp()
	f.define(goExpr(tmp), nodeOf(cur))
	return f.genOrAssign(n, expr{x: goExpr(tmp), typ: cur.typ}, n.Value, write)
}

// noGo reports x writes no Go: nil, or an empty leaf.
func noGo(x ast.Expr) bool {
	id, ok := x.(*ast.Ident)
	return x == nil || ok && id.Name == ""
}

// isNilIdent reports x is Go's nil.
func isNilIdent(x ast.Expr) bool {
	id, ok := x.(*ast.Ident)
	return ok && id.Name == "nil"
}

// genAndAssign is `t &&= v` on the reader's value: the writer runs with v only when it is truthy, and the value is the
// temporary that holds it.
func (f *fctx) genAndAssign(n parser.Node, read expr, value parser.Node, write func(expr)) expr {
	if isNil(read.typ) || isVoid(read.typ) { // never truthy: only the read runs
		f.emitExprStmt(n, read)
		return expr{x: leaf("nil"), typ: TNil{}, lit: true, done: true}
	}
	cur := expr{x: goExpr(f.newTmp()), typ: read.typ}
	f.define(cur.x, nodeOf(read))
	elem := stripOpt(cur.typ)
	var cond ast.Expr
	switch {
	case isAny(elem):
		cond = f.truthy(n, cur)
	case isOpt(cur.typ) && isClass(elem, "Boolean"):
		cond = optTruthy(cur.x, cur.typ)
	case isOpt(cur.typ):
		cond = &ast.UnaryExpr{Op: token.NOT, X: &ast.ParenExpr{X: optIsNil(cur.x, cur.typ)}}
	case isClass(cur.typ, "Boolean"):
		cond = cur.x
	case unionFalsy(cur.typ):
		cond = callOf(ast.NewIdent("rbTruthy"), cur.x)
	}
	if !noGo(cond) {
		f.openIf(nil, cond)
		f.indent++
	}
	saved := f.enterBlock()
	v := f.genExpr(value, elem)
	if v.noreturn {
		f.exprStmt(nodeOf(v))
	} else {
		f.assignTo(cur.x, f.coerce(value, v, cur.typ))
		write(f.justSet(cur, v))
	}
	f.leaveBlock(saved)
	if !noGo(cond) {
		f.indent--
		f.closeBlock()
	}
	return expr{x: cur.x, typ: cur.typ, done: true}
}

// genAndAssignAttr: Ruby's `recv.x && recv.x = v`, with recv evaluated once.
func (f *fctx) genAndAssignAttr(n *parser.CallAndWriteNode) expr {
	if n.IsSAFE_NAVIGATION() {
		return f.genSafeWrite(n, n.Receiver, func(recv expr) expr {
			return f.genAndAssignAttr(&parser.CallAndWriteNode{Location: n.Location, Receiver: &exprNode{Node: n.Receiver, e: recv}, ReadName: n.ReadName, WriteName: n.WriteName, Value: n.Value})
		})
	}
	defer f.orderOperands(n)()
	recv := f.attrRecv(n.Receiver, n.ReadName)
	cur := f.genMethodCall(n, recv, n.ReadName, nil, nil)
	if f.nilGuarded[n] && isOpt(recv.typ) { // as in genOpAssignAttr
		recv = withDeref(recv.x, recv.typ, expr{typ: stripOpt(recv.typ)})
	}
	return f.genAndAssign(n, cur, n.Value, func(v expr) { f.callWriter(n, recv, n.WriteName, v) })
}

// genIndexAndWrite: `h[k] &&= v` is `h[k] && h[k] = v`, with h and k evaluated once.
func (f *fctx) genIndexAndWrite(n *parser.IndexAndWriteNode) expr {
	f.noteIndexWrite(n.Receiver, n.Arguments, n.Value)
	defer f.orderOperands(n)()
	recv, as := f.indexOperands(n, n.Receiver, n.Arguments, n.Block)
	f.floatIndexWrite(n, n.Receiver, recv, as, n.Value)
	cur := f.genMethodCall(n, recv, "[]", as, nil)
	return f.genAndAssign(n, cur, n.Value, func(v expr) {
		f.emitExprStmt(n, f.genMethodCall(n, recv, "[]=", append(slices.Clone(as), &exprNode{Node: n.Value, e: v}), nil))
	})
}

// indexOperands evaluates an index assignment's receiver and arguments
// once, for both its `[]` read and its `[]=` write.
func (f *fctx) indexOperands(n, rn parser.Node, args *parser.ArgumentsNode, block *parser.BlockArgumentNode) (expr, []parser.Node) {
	if block != nil {
		f.errorf(n, "a block argument in an index assignment is not supported")
	}
	recv := f.attrRecv(rn, "[]")
	var as []parser.Node
	if args != nil {
		for _, a := range args.Arguments {
			e := f.valueOf(f.genExpr(a, nil))
			if !isSimpleX(e.x) {
				tmp := f.newTmp()
				f.define(goExpr(tmp), f.materialize(e))
				e.x = goExpr(tmp)
			}
			as = append(as, &exprNode{Node: a, e: e})
		}
	}
	return recv, as
}

// genIndexOrWrite: `h[k] ||= v` is `h[k] || h[k] = v`, with h and k evaluated once.
func (f *fctx) genIndexOrWrite(n *parser.IndexOrWriteNode) expr {
	f.noteIndexWrite(n.Receiver, n.Arguments, n.Value)
	defer f.orderOperands(n)()
	recv, as := f.indexOperands(n, n.Receiver, n.Arguments, n.Block)
	f.floatIndexWrite(n, n.Receiver, recv, as, n.Value)
	cur := f.genMethodCall(n, recv, "[]", as, nil)
	recv = f.readGuarded(n, recv)
	write := func(v expr) {
		if isOpt(v.typ) && !isAny(stripOpt(v.typ)) {
			v = withDeref(v.x, v.typ, expr{typ: stripOpt(v.typ)}) // just assigned: not nil
		}
		f.emitExprStmt(n, f.genMethodCall(n, recv, "[]=", append(slices.Clone(as), &exprNode{Node: n.Value, e: v}), nil))
	}
	switch {
	case isNil(cur.typ) || isVoid(cur.typ):
		return f.writeNilRead(n, cur, n.Value, write)
	case f.truthyQuiet(cur) == nil:
		return cur // never nil or false: the writer never runs
	}
	tmp := f.newTmp()
	f.define(goExpr(tmp), nodeOf(cur))
	return f.genOrAssign(n, expr{x: goExpr(tmp), typ: cur.typ}, n.Value, write)
}

// genIndexOpWrite: `a[i] += v` is `a[i] = a[i] + v`, with a and i evaluated once; its value is the new one.
func (f *fctx) genIndexOpWrite(n *parser.IndexOperatorWriteNode) expr {
	f.noteIndexWrite(n.Receiver, n.Arguments, nil)
	defer f.orderOperands(n)()
	recv, as := f.indexOperands(n, n.Receiver, n.Arguments, n.Block)
	unfused := func() expr {
		cur := f.holdLeft(n, attrRead(n.Receiver, "[]"), f.genMethodCall(n, recv, "[]", as, nil), n.Value)
		val := f.genOp(n, cur, n.BinaryOperator, n.Value)
		val.x = f.pinX(val.x)
		stored := val
		if f.overDefault(n.Receiver, val.typ) {
			stored = withNode(f.coerceToAny(val), TAny{})
		}
		f.emitExprStmt(n, f.genMethodCall(n, f.readGuarded(n, recv), "[]=", append(slices.Clone(as), &exprNode{Node: n.Value, e: stored}), nil))
		return expr{x: val.x, typ: val.typ, lit: val.lit, done: true}
	}
	if at, ok := recv.typ.(TClass); ok && at.C == f.c.classes["Array"] && len(as) == 1 && (isClass(at.Args[0], "Integer") || isClass(at.Args[0], "Float")) &&
		isClass(stripOpt(as[0].(*exprNode).e.typ), "Integer") && f.fuseResult(n, at.Args[0], n.BinaryOperator, n.Value) {
		return f.genFusedElem(n, recv, at.Args[0], as[0].(*exprNode).e, n.BinaryOperator, n.Value, unfused)
	}
	if ht, ok := f.fuseHash(recv.typ); ok && len(as) == 1 && f.fuseResult(n, ht.Args[1], n.BinaryOperator, n.Value) {
		return f.genFusedSlot(n, recv, ht, as[0].(*exprNode).e, n.BinaryOperator, n.Value, unfused) // the receiver and key evaluate once either way
	}
	return unfused()
}

// attrRecv: the reader and the writer share one evaluation of the receiver.
func (f *fctx) attrRecv(rn parser.Node, name string) expr {
	if isSelf(rn) {
		f.unnarrow(attrNarrowKey(name))
	}
	recv := f.valueOf(f.genExpr(rn, nil))
	recv.x = f.pinX(recv.x)
	return recv
}

func (f *fctx) callWriter(n parser.Node, recv expr, name string, val expr) {
	f.emitExprStmt(n, f.genMethodCall(n, recv, name, []parser.Node{&exprNode{e: val}}, nil))
}

// genMultiWrite renders `a, b = x, y`, `a, b = tuple`, and with splat or
// nested targets `a, *rest, z = arr` and `a, (b, c) = x`.
func (f *fctx) genMultiWrite(n *parser.MultiWriteNode) expr {
	defer f.orderOperands(n)()
	if arr, ok := n.Value.(*parser.ArrayNode); ok && n.Rest == nil && len(n.Rights) == 0 && len(arr.Elements) == len(n.Lefts) && !slices.ContainsFunc(arr.Elements, isSplat) {
		for i, v := range f.multiLiteral(arr, n.Lefts) {
			f.noteTargetWhy(arr.Elements[i], v)
			if lv, ok := n.Lefts[i].(*parser.LocalVariableTargetNode); ok {
				f.noteNilFlow(lv.Name, arr.Elements[i])
			}
			f.assignTarget(n.Lefts[i], v)
		}
		f.targetWhy = why{}
		return expr{x: nil, typ: TVoid{}, stmt: true, done: true}
	}
	v := f.genExpr(n.Value, nil)
	f.noteAnyTargets(n.Value, v, n.Lefts)
	f.noteTargetWhy(n.Value, v)
	defer func() { f.targetWhy = why{} }()
	if isNil(v.typ) { // `q, a = nil`: no value to hold (Go has no `x := nil`)
		f.destructureInto(n, v, n.Lefts, n.Rest, n.Rights)
		return expr{x: nil, typ: TVoid{}, stmt: true, done: true}
	}
	tmp := f.newTmp()
	if v.lit { // typed: a literal (`a, b = 1`) is an Integer, not Go's int
		f.varDecl(tmp, f.c.goType(v.typ), nodeOf(v))
	} else {
		f.define(goExpr(tmp), nodeOf(v))
	}
	saved, savedProv := f.destructuring, f.mwProvisional
	f.destructuring = f.discover && f.lenient() && f.storageDestructure(n.Value)
	f.mwProvisional = v.provisional || isUnknown(v.typ) // a value not known yet: so are its parts
	f.destructureInto(n, expr{x: goExpr(tmp), typ: v.typ}, n.Lefts, n.Rest, n.Rights)
	f.destructuring, f.mwProvisional = saved, savedProv
	if len(n.Lefts) == 0 && len(n.Rights) == 0 && isBareRest(n.Rest) { // `(*) = x` reads nothing of x
		f.discardStmt(goIdentOr(tmp))
	}
	return expr{x: goExpr(tmp), typ: v.typ, stmt: true, done: true} // the value of `a, = x` is x, as a condition (`(a, = x) && ...`) reads it
}

// destructureOpt is `a, b = pair_or_nil` (decision 222).
func (f *fctx) destructureOpt(n parser.Node, v expr, t TOpt, lefts []parser.Node, rest parser.Node, trail int) {
	lead := len(lefts)
	if c, isObj := t.Elem.(TClass); isObj && f.lenient() && rest == nil && trail == 0 && lead > 0 && c.C.RubyName != "Array" && c.C.lookup("to_ary") == nil {
		// a gem's `filename, line = caller_locations.first`: the object (or nil) alone, the rest nil (decision 364)
		f.assignTarget(lefts[0], v)
		for _, l := range lefts[1:] {
			f.assignTarget(l, expr{x: leaf("nil"), typ: TNil{}})
		}
		return
	}
	if c, isObj := t.Elem.(TClass); isObj && rest != nil && trail == 0 && lead > 0 && c.C.RubyName != "Array" && c.C.lookup("to_ary") == nil {
		// `a, *b = int_or_nil`: one value, so a takes it and b is empty
		f.assignTarget(lefts[0], v)
		for _, l := range lefts[1:] {
			f.assignTarget(l, expr{x: leaf("nil"), typ: TNil{}})
		}
		if sp, ok := rest.(*parser.SplatNode); ok && sp.Expression != nil {
			f.assignTarget(sp.Expression, expr{x: arrayLit("any", nil), typ: TClass{C: f.c.classes["Array"], Args: []Type{TAny{}}}})
		}
		return
	}
	tt, ok := t.Elem.(TTuple)
	if !ok || rest != nil && !isBareRest(rest) || trail > 0 || lead > len(tt.Elems) && !f.lenient() || rest == nil && lead < len(tt.Elems) {
		f.errorf(n, "cannot destructure %s", v.typ)
	}
	// `tag, digest = h.find { }`: nil destructures into nils, as Ruby's to_ary-less nil does (decision 222); `a, = pair_or_nil`
	// keeps the leading fields (decision 241)
	vars := make([]string, lead)
	for i := range lead {
		vars[i] = f.newTmp()
		if i < len(tt.Elems) {
			f.varDecl(vars[i], f.c.goType(optOf(tt.Elems[i])), nil)
		}
	}
	f.openIf(nil, &ast.BinaryExpr{X: xOf(v), Op: token.NEQ, Y: leaf("nil")})
	for i := range min(lead, len(tt.Elems)) {
		et := tt.Elems[i]
		f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{goExpr(vars[i])}, Tok: token.ASSIGN, Rhs: []ast.Expr{f.coerce(n, expr{x: selX(xOf(v), "F"+strconv.Itoa(i)), typ: et}, optOf(et))}})
	}
	f.closeBlock()
	for i, l := range lefts {
		if i >= len(tt.Elems) {
			f.assignTarget(l, expr{x: leaf("nil"), typ: TNil{}})
			continue
		}
		f.assignTarget(l, flatOpt(expr{x: goExpr(vars[i]), typ: optOf(tt.Elems[i])}))
	}
}

// destructureLenient assigns a tuple's first fields to the targets, nil past its end, as Ruby's multiple assignment.
func (f *fctx) destructureLenient(v expr, t TTuple, lefts []parser.Node) {
	for i, l := range lefts {
		if i < len(t.Elems) {
			f.assignTarget(l, expr{x: selX(xOf(v), "F"+strconv.Itoa(i)), typ: t.Elems[i]})
		} else {
			f.assignTarget(l, expr{x: leaf("nil"), typ: TNil{}})
		}
	}
}

// destructureInto assigns tuple or Array v (held in a temporary) to the
// leading targets, a `*rest` target and the trailing ones, as Ruby: an
// Array gives each target its element or nil, rest the middle.
// destructureTuple is destructureInto of a tuple: each target takes its field, a splat the middle ones as an Array.
func (f *fctx) destructureTuple(n parser.Node, v expr, t TTuple, lefts []parser.Node, rest, restT parser.Node, rights []parser.Node) {
	lead, trail, m := len(lefts), len(rights), len(t.Elems)
	if rest == nil && trail == 0 && m != lead && f.lenient() { // `a, b, c = four`: the first fields, then nil (decision 233)
		f.destructureLenient(v, t, lefts)
		return
	}
	if rest == nil && m != lead || rest != nil && m < lead+trail {
		f.errorf(n, "%d targets for a %d-tuple", lead+trail, m)
	}
	for i, l := range lefts {
		f.assignTarget(l, expr{x: selX(xOf(v), "F"+strconv.Itoa(i)), typ: t.Elems[i]})
	}
	if restT != nil {
		midTs := t.Elems[lead : m-trail]
		et := joinOrAny(midTs)
		parts := make([]ast.Expr, len(midTs))
		for i, mt := range midTs {
			parts[i] = f.coerce(n, expr{x: selX(xOf(v), "F"+strconv.Itoa(lead+i)), typ: mt}, et)
		}
		f.assignTarget(restT, expr{x: arrayLit(f.c.goType(et), parts), typ: TClass{C: f.c.classes["Array"], Args: []Type{et}}})
	}
	for j, r := range rights {
		f.assignTarget(r, expr{x: selX(xOf(v), "F"+strconv.Itoa(m-trail+j)), typ: t.Elems[m-trail+j]})
	}
}

func (f *fctx) destructureInto(n parser.Node, v expr, lefts []parser.Node, rest parser.Node, rights []parser.Node) {
	lead, trail := len(lefts), len(rights)
	var restT parser.Node // the rest's target; nil for a bare `*`
	switch r := rest.(type) {
	case nil, *parser.ImplicitRestNode: // `a, = xs` drops the rest
	case *parser.SplatNode:
		restT = r.Expression
	default:
		f.errorf(rest, "unsupported rest target %s", nodeType(rest))
	}
	switch t := v.typ.(type) {
	case TStrBuf: // `a, b = buf`: a String has no to_ary, so it is the first target's (decision 543)
		one := TClass{C: f.c.classes["Array"], Args: []Type{t}}
		f.destructureInto(n, expr{x: &ast.ParenExpr{X: &ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: &ast.IndexExpr{X: ast.NewIdent("Array"), Index: &ast.StarExpr{X: ast.NewIdent("StrBuf")}}, Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("s"), Value: &ast.CompositeLit{Type: &ast.ArrayType{Elt: &ast.StarExpr{X: ast.NewIdent("StrBuf")}}, Elts: []ast.Expr{xOf(v)}}}}}}}, typ: one}, lefts, rest, rights)
	case TTuple:
		f.destructureTuple(n, v, t, lefts, rest, restT, rights)
	case TOpt:
		if restT != nil && lead+trail == 0 { // `*a = xs_or_nil`: nil is one value, [nil], which a typed Array cannot hold
			f.destructureInto(n, f.toAry(withNode(f.coerce(n, v, TAny{}), TAny{})), lefts, rest, rights)
			return
		}
		if a, ok := f.optArrayOrEmpty(v); ok {
			f.destructureInto(n, a, lefts, rest, rights)
			return
		}
		f.destructureOpt(n, v, t, lefts, rest, trail)
	case TClass:
		if t.C.RubyName != "Array" {
			f.destructureOne(n, v, t, lefts, rest, rights)
			return
		}
		et := f.c.goType(t.Args[0])
		for i, l := range lefts {
			f.assignTarget(l, genericOpt(expr{x: callOf(&ast.IndexExpr{X: ast.NewIdent("Array_Op_idx"), Index: goExpr(et)}, xOf(v), intLit(strconv.Itoa(i))), typ: TOpt{Elem: t.Args[0]}}))
		}
		if restT != nil {
			f.assignTarget(restT, expr{x: goCall("rbMidSplat", "", xOf(v), intLit(strconv.Itoa(lead)), intLit(strconv.Itoa(trail))), typ: v.typ})
		}
		for j, r := range rights {
			f.assignTarget(r, genericOpt(expr{x: goCall("rbTrailIdx", "", xOf(v), intLit(strconv.Itoa(lead)), intLit(strconv.Itoa(trail)), intLit(strconv.Itoa(j))), typ: TOpt{Elem: t.Args[0]}}))
		}
	case TAny: // MRI's implicit to_ary: an Array splits, anything else is the first target
		f.destructureInto(n, f.toAry(v), lefts, rest, rights)
	case TUnion:
		f.destructureUnionOrSplit(n, v, t, lefts, rest, rights, trail)
	case TNil: // `q, a = nil`: every target nil, a rest an empty Array (decision 244), or [nil] when it is the only target
		for _, l := range append(slices.Clone(lefts), rights...) {
			f.assignTarget(l, expr{x: leaf("nil"), typ: TNil{}})
		}
		if restT != nil {
			elts := []ast.Expr{}
			if lead+trail == 0 {
				elts = append(elts, leaf("nil"))
			}
			f.assignTarget(restT, expr{x: arrayLit("any", elts), typ: TClass{C: f.c.classes["Array"], Args: []Type{TAny{}}}})
		}
	case TFunc, TVar, TVoid: // only tuples and Arrays split
		f.errorf(n, "cannot destructure %s", v.typ)
	}
}

// optArrayOrEmpty is an Array? as the Array it destructures as: nil is an empty one, every target nil (decision 369).
func (f *fctx) optArrayOrEmpty(v expr) (expr, bool) {
	c, ok := stripOpt(v.typ).(TClass)
	if !ok || !isOpt(v.typ) || c.C.RubyName != "Array" {
		return expr{}, false
	}
	tmp := f.newTmp()
	f.emitStmt(&ast.AssignStmt{Lhs: []ast.Expr{goExpr(tmp)}, Tok: token.DEFINE, Rhs: []ast.Expr{emptyLit(f.c.goType(c))}})
	f.openIf(&ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("p")}, Tok: token.DEFINE, Rhs: []ast.Expr{f.materialize(v)}}, &ast.BinaryExpr{X: ast.NewIdent("p"), Op: token.NEQ, Y: leaf("nil")})
	f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{goExpr(tmp)}, Tok: token.ASSIGN, Rhs: []ast.Expr{derefOpt(ast.NewIdent("p"), v.typ)}})
	f.closeBlock()
	return expr{x: goExpr(tmp), typ: c}, true
}

// destructureOne is `a, b = x` of an object with no to_ary: x is the first target alone, as a one-element Array (decision 364).
// One with to_ary splits what it answers (matrix's `v, d, v_inv = eigensystem`, decision 414).
func (f *fctx) destructureOne(n parser.Node, v expr, t TClass, lefts []parser.Node, rest parser.Node, rights []parser.Node) {
	if t.C.lookup("to_ary") != nil {
		a := f.valueOf(f.genMethodCall(n, v, "to_ary", nil, nil))
		if c, ok := stripOpt(a.typ).(TClass); ok && c.C.RubyName != "Array" || isVoid(a.typ) {
			f.errorf(n, "cannot destructure %s: its to_ary answers %s", v.typ, a.typ)
		}
		tmp := f.newTmp()
		f.define(goExpr(tmp), nodeOf(a))
		if ac, ok := a.typ.(TClass); ok && f.lenient() && rest == nil && len(rights) == 0 && len(ac.Args) == 1 && isInterfaceObj(ac.Args[0]) {
			// a gem's `v, d, v_inv = eigensystem` of Matrix values: each target its element, nil past the end, as a gem's T? is
			// its T (decision 172); a *MatrixI would not be the receiver later calls take
			for i, l := range lefts {
				f.assignTarget(l, expr{x: selX(callOf(&ast.IndexExpr{X: ast.NewIdent("rbArrAt"), Index: f.c.goTypeX(ac.Args[0])}, goExpr(tmp), intLit(strconv.Itoa(i))), "v"), typ: ac.Args[0]})
			}
			return
		}
		f.destructureInto(n, expr{x: goExpr(tmp), typ: a.typ}, lefts, rest, rights)
		return
	}
	gt := f.c.goType(t)
	one := TClass{C: f.c.classes["Array"], Args: []Type{t}}
	f.destructureInto(n, expr{x: &ast.ParenExpr{X: &ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: &ast.IndexExpr{X: ast.NewIdent("Array"), Index: goExpr(gt)}, Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("s"), Value: &ast.CompositeLit{Type: &ast.ArrayType{Elt: goExpr(gt)}, Elts: []ast.Expr{xOf(v)}}}}}}}, typ: one}, lefts, rest, rights)
}

// isInterfaceObj is a class whose objects are a Go interface (nil holds nil): not a value class, leaf or module.
func isInterfaceObj(t Type) bool {
	c, ok := t.(TClass)
	return ok && c.C.GoType == "" && !c.C.universal && !c.C.IsModule && strings.HasSuffix(c.C.objType(), "I")
}

// destructureUnionOrSplit is destructureUnion, or in gem code with a rest or trailing targets (`type, *aliases = type`
// of a Symbol or an Array of them, rubocop-ast's def_callback) a split at run time, as an untyped value's, the targets
// untyped (decision 444).
func (f *fctx) destructureUnionOrSplit(n parser.Node, v expr, u TUnion, lefts []parser.Node, rest parser.Node, rights []parser.Node, trail int) {
	if (trail > 0 || rest != nil && !isBareRest(rest)) && f.lenient() {
		f.destructureInto(n, f.toAry(withNode(f.coerce(n, v, TAny{}), TAny{})), lefts, rest, rights)
		return
	}
	f.destructureUnion(n, v, u, lefts, rest, trail)
}

// destructureUnion is `a, b = x` of a union (decision 241): a type switch gives each target what x's member gives it
// (a tuple's field, an Array's element, a non-Array the first target alone, nil the rest), typed as their join.
func (f *fctx) destructureUnion(n parser.Node, v expr, u TUnion, lefts []parser.Node, rest parser.Node, trail int) {
	if trail > 0 || rest != nil && !isBareRest(rest) {
		f.errorf(n, "cannot destructure %s with a rest target", v.typ)
	}
	field := func(m Type, i int, code string) expr {
		switch mt := m.(type) {
		case TNil:
		case TTuple:
			if i < len(mt.Elems) {
				return expr{x: selX(goExpr(code), "F"+strconv.Itoa(i)), typ: mt.Elems[i]}
			}
		case TClass:
			if mt.C.RubyName == "Array" {
				return genericOpt(expr{x: callOf(&ast.IndexExpr{X: ast.NewIdent("Array_Op_idx"), Index: f.c.goTypeX(mt.Args[0])}, goExpr(code), intLit(strconv.Itoa(i))), typ: TOpt{Elem: mt.Args[0]}})
			}
			if i == 0 {
				return expr{x: goExpr(code), typ: m}
			}
		default:
			f.errorf(n, "cannot destructure %s (member %s)", u, m)
		}
		return expr{x: leaf("nil"), typ: TNil{}}
	}
	ts := make([]Type, len(lefts))
	for i := range lefts {
		for _, m := range u.Members {
			t := field(m, i, "x").typ
			if ts[i] == nil {
				ts[i] = t
			} else {
				ts[i] = joinUnion(ts[i], t)
			}
		}
		if isNil(ts[i]) {
			ts[i] = TAny{}
		}
	}
	vars := make([]string, len(lefts))
	for i := range lefts {
		vars[i] = f.newTmp()
		f.varDecl(vars[i], f.c.goType(ts[i]), nil)
	}
	sw := f.newTmp()
	f.openTypeSwitch(sw, nodeOf(v))
	seen := map[string]bool{} // members of one Go type (two tuples of untyped fields) are one case
	for _, m := range u.Members {
		goT := "nil"
		if !isNil(m) {
			goT = f.c.goType(m)
		}
		if seen[goT] {
			continue
		}
		seen[goT] = true
		f.caseClause(goIdentOr(goT))
		f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{leaf("_")}, Tok: token.ASSIGN, Rhs: []ast.Expr{goExpr(sw)}})
		for i := range lefts {
			if e := field(m, i, sw); !isNil(e.typ) {
				f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{goExpr(vars[i])}, Tok: token.ASSIGN, Rhs: []ast.Expr{f.coerce(n, e, ts[i])}})
			}
		}
	}
	f.unionMiss(sw, u)
	f.closeBlock()
	for i, l := range lefts {
		f.assignTarget(l, flatOpt(expr{x: goExpr(vars[i]), typ: ts[i]}))
	}
}

// isBareRest is a multiple assignment's `a, = x` or `a, * = x`: a rest that keeps nothing.
func isBareRest(rest parser.Node) bool {
	switch r := rest.(type) {
	case *parser.ImplicitRestNode:
		return true
	case *parser.SplatNode:
		return r.Expression == nil
	}
	return false
}

// toAry wraps an untyped value as the Array[untyped] it destructures as.
func (f *fctx) toAry(v expr) expr {
	return expr{x: goCall("rbToAry", "", xOf(v)), typ: TClass{C: f.c.classes["Array"], Args: []Type{TAny{}}}}
}

// assignTarget writes v to one target of a multiple assignment.
func (f *fctx) assignTarget(target parser.Node, v expr) {
	switch t := target.(type) {
	case *parser.LocalVariableTargetNode:
		if strings.HasPrefix(t.Name, "_") && t.Depth == 0 {
			if info := f.localInfo(t.Name); info != nil && info.reads == 0 && !info.param {
				// a `_` slot of `a, _, _, b = tuple` nothing reads: Go's blank, so its fields' types never join into one local
				if !isNil(v.typ) {
					f.discardStmt(f.materialize(v))
				}
				return
			}
		}
		v.provisional = v.provisional || f.mwProvisional && isAny(v.typ)
		f.assignLocal(t, t.Name, v, nil)
	case *parser.InstanceVariableTargetNode:
		f.noMemberIvar(t, t.Name)
		f.storageWrite = f.destructuring
		iv := f.ivar(t, t.Name, v.typ)
		f.storageWrite = false
		f.widenNilReset(isNil(v.typ), iv)
		v, to := f.checkFrozen(t, v, iv)
		f.storing++ // a destructured store's conversion vetoes the ivar's typing as a plain one does (rubocop's `@options, paths = Options.new.parse(args)`; decision 444)
		code := f.coerceSite("ivar "+iv.Name, t, v, iv.Type)
		f.storing--
		f.assignTo(to, code)
		f.markIvar(iv)
	case *parser.MultiTargetNode:
		if isNil(v.typ) { // `(a, b), c = nil, 1`: no value to hold
			f.destructureInto(t, v, t.Lefts, t.Rest, t.Rights)
			return
		}
		if c, ok := stripOpt(v.typ).(TClass); ok && isOpt(v.typ) && c.C.RubyName != "Array" && c.C.lookup("to_ary") == nil {
			// `(a, b) = x` of an Integer?: x (nil or not) is the first target alone, as a one-element Array (decision 364)
			gt := f.c.goType(v.typ)
			one := expr{x: &ast.ParenExpr{X: &ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: &ast.IndexExpr{X: ast.NewIdent("Array"), Index: goExpr(gt)}, Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("s"), Value: &ast.CompositeLit{Type: &ast.ArrayType{Elt: goExpr(gt)}, Elts: []ast.Expr{f.materialize(v)}}}}}}}, typ: TClass{C: f.c.classes["Array"], Args: []Type{v.typ}}}
			f.destructureInto(t, one, t.Lefts, t.Rest, t.Rights)
			return
		}
		if a, ok := f.optArrayOrEmpty(v); ok {
			f.destructureInto(t, a, t.Lefts, t.Rest, t.Rights)
			return
		}
		if isOpt(v.typ) && f.nilAt(t) {
			v = f.nilUnwrap(t, v, stripOpt(v.typ))
		}
		if isOpt(v.typ) {
			f.nilErrorf(t, "nested destructuring of a possibly-nil %s is not supported", v.typ)
		}
		tmp := f.newTmp()
		f.define(goExpr(tmp), f.materialize(v))
		f.destructureInto(t, expr{x: goExpr(tmp), typ: v.typ}, t.Lefts, t.Rest, t.Rights)
	case *parser.IndexTargetNode: // `h[k], o.x = ...` write through []= and x=
		var args []parser.Node
		if t.Arguments != nil {
			args = slices.Clone(t.Arguments.Arguments)
		}
		f.assignCall(t, t.Receiver, "[]=", args, v)
	case *parser.CallTargetNode:
		f.assignCall(t, t.Receiver, t.Name, nil, v)
	case *parser.GlobalVariableTargetNode:
		name := t.Name
		if short, ok := englishGlobals[name]; ok {
			name = short
		}
		if g, ok := runtimeGlobals[name]; ok { // `@sep, $/ = $/, " "`: as genGlobalWrite
			f.assignTo(goExpr(g.goName), f.coerce(t, v, TOpt{Elem: f.cls(g.class)}))
			return
		}
		if k := f.c.globals[name]; k != nil {
			f.assignTo(goExpr(k.GoName), f.coerce(t, v, f.c.constType(k)))
			f.globalSet(k)
			return
		}
		if fn := map[string]string{"$stdout": "rbSetStdout", "$stderr": "rbSetStderr"}[name]; fn != "" { // `$stderr, old = out, $stderr`
			f.exprStmt(callOf(goExpr(fn), f.coerce(t, v, TAny{})))
			return
		}
		f.errorf(target, "global variable %s cannot be assigned in a multiple assignment", t.Name)
	default:
		f.errorf(target, "unsupported assignment target %s", nodeType(target))
	}
}

// assignCall writes v through a setter call (recv.name(args..., v)), as a multiple assignment's call targets do.
// ponytail: MRI evaluates the receiver and index before the right-hand sides; here they run after them.
func (f *fctx) assignCall(t parser.Node, recv parser.Node, name string, args []parser.Node, v expr) {
	loc := t.GetLocation()
	val := &exprNode{Node: t, e: expr{x: f.materialize(v), typ: v.typ}}
	f.genStmt(&parser.CallNode{Location: loc, Receiver: recv, Name: name, MessageLoc: &loc,
		Arguments: &parser.ArgumentsNode{Location: loc, Arguments: append(args, val)}}, tail{})
}

// multiLiteral evaluates every right-hand side into a temporary before any
// target is written, so `a, b = b, a` swaps.
func (f *fctx) multiLiteral(arr *parser.ArrayNode, lefts []parser.Node) []expr {
	vals := make([]expr, 0, len(arr.Elements))
	for i, el := range arr.Elements {
		if _, lit := el.(*parser.NilNode); lit && f.targetType(lefts[i]) == nil {
			vals = append(vals, expr{x: leaf("nil"), typ: TNil{}}) // `name, arg = nil, ""` (getoptlong): the target is written nil, as `name = nil` is (decision 410)
			continue
		}
		e := f.genExpr(el, f.targetType(lefts[i]))
		if isNil(e.typ) {
			t := f.targetType(lefts[i])
			e = f.valueOf(e)
			if !e.noreturn { // a nil local's own slot may hold another type than the target's
				e.x, e.view = leaf("nil"), nil
			}
			if t == nil || !isOpt(t) && !isAny(t) { // a nil its target's type has no room for: the target's own write says so, or widens
				vals = append(vals, e)
				continue
			}
			e.typ = t
		}
		tmp := f.newTmp()
		code := f.materialize(e)
		if isNil(e.typ) || isNilIdent(code) {
			f.varDecl(tmp, f.c.goType(e.typ), nil)
		} else {
			f.define(goExpr(tmp), code)
		}
		vals = append(vals, expr{x: goExpr(tmp), typ: e.typ})
	}
	return vals
}

// runtimeGlobals are the special globals a program may set: the Go variable and the class of each, all nilable.
var runtimeGlobals = map[string]struct{ goName, class string }{
	"$VERBOSE": {"rbVerbose", "Boolean"}, "$/": {"rbRS", "String"}, "$;": {"rbFS", "String"}, "$,": {"rbOFS", "String"}, "$\\": {"rbORS", "String"},
}

// targetType is the current type of an assignment target, if it has one.
func (f *fctx) targetType(n parser.Node) Type {
	switch t := n.(type) {
	case *parser.LocalVariableTargetNode:
		if v := f.visibleLocal(t.Name); v != nil {
			if v.base != nil {
				return v.base.typ
			}
			return v.typ
		}
	case *parser.InstanceVariableTargetNode:
		if iv := f.c.findIvar(f.owner, t.Name); iv != nil {
			return iv.Type
		}
	case *parser.GlobalVariableTargetNode:
		name := cmp.Or(englishGlobals[t.Name], t.Name)
		if g, ok := runtimeGlobals[name]; ok {
			return TOpt{Elem: f.cls(g.class)}
		}
		if k := f.c.globals[name]; k != nil {
			return f.c.constType(k)
		}
	}
	return nil
}
