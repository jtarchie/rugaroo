package compiler

import (
	"fmt"
	"go/ast"
	"go/token"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// ---- calls on nilable, tuple and untyped receivers

func (f *fctx) optCall(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) expr {
	switch name {
	case "to_s", "inspect":
		if len(args) > 0 { // `n.to_s(2)`: the value's own, where nil's takes none
			return f.genMethodCall(n, f.nilGuard(n, recv, name), name, args, block)
		}
	}
	switch name {
	case "nil?":
		return expr{x: goCall("Boolean", "", optIsNil(recv.x, recv.typ)), typ: f.cls("Boolean")}
	case "to_s":
		return expr{x: goCall("rbToS", "", f.c.optAny(xOf(recv), recv.typ)), typ: f.cls("String")}
	case "inspect":
		return expr{x: goCall("rbInspect", "", f.c.optAny(xOf(recv), recv.typ)), typ: f.cls("String")}
	case "to_json":
		return expr{x: goCall("rbToJson", "", append([]ast.Expr{f.c.optAny(recv.x, recv.typ)}, f.jsonArgs(args)...)...), typ: f.cls("String")}
	case "==", "equal?":
		if len(args) != 1 {
			f.errorf(n, "%s takes one argument", name)
		}
		if _, isNil := args[0].(*parser.NilNode); isNil && name == "==" && f.c.identityEqBelow(recv.typ.(TOpt).Elem) {
			return expr{x: goCall("Boolean", "", optIsNil(recv.x, recv.typ)), typ: f.cls("Boolean")} // decision 488
		}
		a := f.genExpr(args[0], nil)
		if name == "==" && f.plainOptEq(recv.typ, a.typ) { // `flags[i] == 1`: no boxing into rbEq (decision 387)
			if valOpt(recv.typ) {
				return expr{x: goCall("Boolean", "", goCall("rbOptEqV", "", xOf(recv), xOf(a))), typ: f.cls("Boolean")}
			}
			return expr{x: goCall("Boolean", "", goCall("rbOptEq", "", xOf(recv), xOf(a))), typ: f.cls("Boolean")}
		}
		arg := f.coerce(args[0], a, TAny{})
		if name == "equal?" {
			return expr{x: goCall("Boolean", "", goCall("rbIdentical", "", f.c.optAny(xOf(recv), recv.typ), arg)), typ: f.cls("Boolean")}
		}
		return expr{x: callOf(&ast.IndexExpr{X: ast.NewIdent("rbEq"), Index: leaf("any")}, f.c.optAny(xOf(recv), recv.typ), arg), typ: f.cls("Boolean")}
	case "!":
		if isClass(recv.typ.(TOpt).Elem, "Boolean") {
			return expr{x: goCall("Boolean", "", &ast.UnaryExpr{Op: token.NOT, X: optTruthy(recv.x, recv.typ)}), typ: f.cls("Boolean")}
		}
		return expr{x: goCall("Boolean", "", optIsNil(recv.x, recv.typ)), typ: f.cls("Boolean")}
	case "to_i", "to_f", "to_a", "to_h", "=~":
		if e, ok := f.nilClassCall(n, recv, name, args, block); ok {
			return e
		}
	case "!~": // Kernel#!~ is !(x =~ y), so nil !~ y is true (kramdown's `@src.pre_match[-1, 1] !~ /\s/` at the start)
		if e, ok := f.nilClassCall(n, recv, "=~", args, nil); ok {
			return expr{x: goCall("Boolean", "", &ast.UnaryExpr{Op: token.NOT, X: &ast.ParenExpr{X: optTruthy(e.x, e.typ)}}), typ: f.cls("Boolean")}
		}
	case "freeze", "frozen?", "dup", "clone": // nil's own: frozen already, its dup/clone itself (Homebrew's Resource#freeze, Downloadable#initialize_dup)
		if len(args) == 0 && block == nil {
			return f.nilFreeze(n, recv, name)
		}
	}
	if e, ok := f.nilClassArm(n, recv, name, args, block); ok {
		return e
	}
	return f.genMethodCall(n, f.nilGuard(n, recv, name), name, args, block)
}

// nilClassArm is a call on a T? receiver whose method NilClass defines too (a program's own `class NilClass; def m`):
// nil takes NilClass's, a value T's, as Ruby dispatches on the object (decision 186).
func (f *fctx) nilClassArm(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) (expr, bool) {
	nc := f.c.classes["NilClass"]
	if nc == nil || nc.lookup(name) == nil || nc.lookup(name).M.File == nil || nc.lookup(name).M.File.isPrelude() {
		return expr{}, false
	}
	elem := recv.typ.(TOpt).Elem
	rt := f.newTmp()
	f.varDecl(rt, f.c.goType(recv.typ), nodeOf(recv)) // typed: `$!` outside a rescue is the literal nil
	nt := f.cls("NilClass")
	nilRecv, valRecv := expr{x: callOf(&ast.ParenExpr{X: &ast.StarExpr{X: goExpr(nc.Name)}}, leaf("nil")), typ: nt}, withDeref(goExpr(rt), recv.typ, expr{typ: elem}) // a typed nil: its methods still run
	var nilE, valE expr
	f.probe(func() {
		nilE = f.genMethodCall(n, nilRecv, name, args, block)
		valE = f.genMethodCall(n, valRecv, name, args, block)
	})
	if isClass(stripOpt(nilE.typ), "NilClass") { // `nil.presence` returning self: nil, not the NilClass receiver (decision 252)
		nilE.typ = TNil{}
	}
	void := isVoid(nilE.typ) && isVoid(valE.typ)
	t, ok := join(nilE.typ, valE.typ)
	if !ok {
		t = TAny{}
	}
	out := ""
	if !void {
		out = f.newTmp()
		f.varDecl(out, f.c.goType(t), nil)
	}
	arm := func(r expr) {
		e := f.genMethodCall(n, r, name, args, block)
		switch {
		case void:
			f.emitExprStmt(n, e)
		case isClass(stripOpt(e.typ), "NilClass"):
			f.emitExprStmt(n, e)
			f.assignTo(goExpr(out), f.coerce(n, expr{x: leaf("nil"), typ: TNil{}}, t))
		default:
			f.assignTo(goExpr(out), f.coerce(n, e, t))
		}
	}
	f.openIf(nil, optIsNil(goExpr(rt), recv.typ))
	f.arm(func() { arm(nilRecv) })
	f.elseBlock()
	f.arm(func() { arm(valRecv) })
	f.closeBlock()
	if void {
		return expr{x: nil, typ: TVoid{}, stmt: true}, true
	}
	return expr{x: goExpr(out), typ: t}, true
}

// nilAnswers reports the methods nil answers itself (universalCall); any
// other call on a union's nil raises NoMethodError, as on a nil T?.
func nilAnswers(name string) bool {
	return untypedIntrinsics[name] || name == "eql?" || nilConversions[name] != ""
}

// unionCall is a call on a union (decision 150): a Go type switch with one
// arm per member, each the typed call on that member, so no dispatcher and
// no boxed arguments. The arms' results join into the call's type (a union
// again when they have no common class). A member without the method is a
// compile error; nil, when a member, answers what nil answers and otherwise
// raises NoMethodError, as a nil T? does (decision 20).
func (f *fctx) unionCall(n parser.Node, recv expr, u TUnion, name string, args []parser.Node, block parser.Node) expr {
	nilOwn := f.reopenedMarker("NilClass", name) != nil
	raises := func(m Type) bool { return isNil(m) && !nilAnswers(name) && !nilOwn }
	if slices.ContainsFunc(u.Members, raises) {
		f.warn(n, "%s called on %s, which may be nil (raises NoMethodError on nil)", name, u)
	}
	// The arguments once, before the switch: generated in every arm they cost
	// members^depth for nested union arithmetic, and a local they assign
	// would be declared only in the arm's scope.
	if f.lenient() && slices.ContainsFunc(u.Members, func(m Type) bool { // gem code: a member without the method dispatches at run time
		mc, ok := m.(TClass)
		return ok && f.resolve(mc, name) == nil
	}) {
		return f.genMethodCall(n, expr{x: recv.x, typ: TAny{}}, name, args, block)
	}
	args = f.pinArgs(args, len(args))
	if call, ok := n.(*parser.CallNode); ok && call.Block != nil && call.Arguments != nil && slices.ContainsFunc(args, func(a parser.Node) bool { _, pinned := a.(*exprNode); return pinned }) {
		c := *call // a block's loop reads its arguments from the call
		c.Arguments = &parser.ArgumentsNode{Location: call.Arguments.Location, Arguments: args}
		n = &c
	}
	nilRaises := ""
	if slices.ContainsFunc(u.Members, raises) {
		nilRaises = name
	}
	return f.unionSwitch(n, recv.x, u, func(m Type, code string) (expr, bool) {
		if raises(m) {
			f.exprStmt(noMethod(name, leaf("nil")))
			return expr{}, false
		}
		if isNil(m) && nilOwn { // the program's own NilClass method (decision 186)
			return f.genMethodCall(n, expr{x: callOf(&ast.ParenExpr{X: &ast.StarExpr{X: ast.NewIdent("NilClass")}}, leaf("nil")), typ: f.cls("NilClass")}, name, args, block), true
		}
		if _, tuple := m.(TTuple); tuple && f.lenient() {
			// a gem's mixed literal held in a union (`Node.new(:send, [left, right, :name])` beside `[1]`): the Array
			// it is in Ruby, so `children.each { }` runs on it as on the other member (decision 444)
			return f.genMethodCall(n, expr{x: methodCall(goExpr(code), "_ToAny"), typ: TClass{C: f.c.classes["Array"], Args: []Type{TAny{}}}}, name, args, block), true
		}
		return f.genMethodCall(n, expr{x: goExpr(code), typ: m}, name, args, block), true
	}, func(m Type, msg string) string { return fmt.Sprintf("%s (a member of %s)", msg, u) }, f.unionRecvRaise(name), nilRaises)
}

// pinArgs evaluates args[:upto] that are not pure into temps, in order, so
// a type switch's arms reuse their values. A literal (its type follows the
// parameter), a block, a splat or keywords is left to each arm.
func (f *fctx) pinArgs(args []parser.Node, upto int) []parser.Node {
	out := slices.Clone(args)
	for j := range upto {
		switch args[j].(type) {
		case *parser.SplatNode, *parser.KeywordHashNode, *parser.BlockArgumentNode, *parser.ForwardingArgumentsNode,
			*parser.ArrayNode, *parser.HashNode, *parser.LambdaNode:
			continue
		}
		if pureNode(args[j]) {
			continue
		}
		e := f.genExpr(args[j], nil)
		if isNil(e.typ) && !e.noreturn { // the call has run: generated again in the arm, it would run twice
			out[j] = &exprNode{Node: args[j], e: f.voidAsNil(e)}
			continue
		}
		if isVoid(e.typ) {
			continue // a void call has no value to pin; dispatch reports it
		}
		tmp := f.newTmp()
		f.define(goExpr(tmp), f.materialize(e))
		out[j] = &exprNode{Node: args[j], e: expr{x: goExpr(tmp), typ: e.typ}}
	}
	return out
}

// unionSwitch emits `switch v := subj.(type)` over u's members (decision
// 150). arm generates a member's value from its Go value (nil for nil), or
// emits a statement that never completes and reports false. The arms' types
// join into the result: a temp, or nothing when every arm is void. A member
// whose arm does not compile is an error, worded by fail.
func (f *fctx) unionSwitch(n parser.Node, subj ast.Expr, u TUnion, arm func(m Type, code string) (expr, bool), fail func(m Type, msg string) string, raise unionRaise, nilRaises string) expr {
	sw := f.newTmp()
	code := func(m Type) string {
		if isNil(m) {
			return "nil"
		}
		return sw
	}
	var res Type
	bad := map[int]string{}    // a gem's member no arm compiles for: a run-time TypeError (decision 172)
	failed := map[int]string{} // the arms bad may raise in, by their error
	var took []Type
	for i, m := range u.Members {
		var t Type
		var err *compileError
		f.probe(func() {
			err = f.try(func() {
				if e, ok := arm(m, code(m)); ok {
					t = e.typ
				}
			})
		})
		switch {
		case err != nil && (f.lenient() || raise != nil):
			failed[i] = fail(m, err.msg)
		case err != nil:
			f.errorf(n, "%s", fail(m, err.msg))
		case t == nil:
		case res == nil:
			took = append(took, m)
			res = t
		default:
			took = append(took, m)
			res = joinUnion(res, t)
		}
	}
	f.unionRaises(n, u, sw, failed, took, raise, bad)
	if res == nil && len(bad) > 0 { // every arm raises: still a value for whatever reads it
		res = TAny{}
	}
	if res == nil {
		res = TVoid{}
	}
	tmp := ""
	if !isVoid(res) && !isNil(res) { // arms that all answer nil only run: nil has no Go value for a temp to hold
		tmp = f.newTmp()
		goT := f.c.goType(res)
		if strings.TrimLeft(goT, "*") == "" { // arms answering nil or void (`pipe&.puts` on an IO or a channel): no Go type of their own
			goT = "any"
		}
		f.varDecl(tmp, goT, nil)
	}
	f.openTypeSwitch(sw, subj)
	f.switches++
	for i, m := range u.Members {
		if !f.memberClause(m, nilRaises) {
			continue
		}
		if stmt, ok := bad[i]; ok {
			f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{leaf("_")}, Tok: token.ASSIGN, Rhs: []ast.Expr{goExpr(sw)}})
			f.emitStmtIn("\t", &ast.ExprStmt{X: goExpr(stmt)})
			continue
		}
		f.arm(func() {
			e, ok := arm(m, code(m))
			switch {
			case !ok:
			case tmp == "" || e.noreturn || noGo(e.x) || isVoid(e.typ) && !isNil(e.typ): // a void arm where another is untyped: run, and nil
				f.emitExprStmt(n, e)
			default:
				f.assignTo(goExpr(tmp), f.coerce(n, e, res))
			}
		})
	}
	f.unionDefault(sw, u, nilRaises)
	f.switches--
	f.closeBlock()
	switch {
	case isNil(res):
		return expr{x: leaf("nil"), typ: TNil{}, done: true}
	case tmp == "":
		return expr{typ: TVoid{}, done: true}
	}
	return expr{x: goExpr(tmp), typ: res}
}

// memberClause opens member m's case. A nil that only raises NoMethodError has none: unionDefault raises it, since go vet
// rejects a `case nil` it can prove dead (decision 603).
func (f *fctx) memberClause(m Type, nilRaises string) bool {
	switch {
	case !isNil(m):
		f.caseClause(goIdentOr(f.c.goType(m)))
	case nilRaises != "":
		return false
	default:
		f.caseClause(goIdentOr("nil"))
	}
	return true
}

// unionDefault is unionMiss for a call of the method nilRaises, which nil, a member, does not answer.
func (f *fctx) unionDefault(sw string, u Type, nilRaises string) {
	if nilRaises == "" {
		f.unionMiss(sw, u)
		return
	}
	f.caseClause(nil)
	f.emitStmtIn("\t", &ast.ExprStmt{X: goCall("panic", "", goCall("rbUnionMiss", "", strLit(nilRaises), goExpr(sw), strLit(u.String())))})
}

// unionMiss: an untyped container's element under a signature's union can be of no member; it raises as rbAs does, never the zero value (decision 526).
func (f *fctx) unionMiss(sw string, u Type) {
	f.caseClause(nil)
	f.emitStmtIn("\t", &ast.ExprStmt{X: goCall("panic", "", goCall("rbConvError", "", goExpr(sw), strLit(u.String())))})
}

// attempt runs gen as it is emitted, unless it fails to compile: then what
// it emitted is dropped, as probe would, and the error returned. Only the
// failing path copies the output.
func (f *fctx) attempt(gen func()) *compileError {
	buf, mark, warned := f.buf, f.buf.Len(), len(f.c.Warnings)
	err := f.try(gen)
	if err != nil {
		buf.truncate(mark)
		f.buf = buf
		f.c.dropWarnings(warned) // and forget them, so the retry may warn again
	}
	return err
}

// unionArgCall is a call whose argument is a union the method does not
// take as it is (decision 150): a type switch on that argument, calling
// with each member, so a typed parameter or a class twin (`__split_regexp`)
// is picked per member. The receiver and the arguments before it are
// evaluated first, as Ruby does; false when no argument is a union.
func (f *fctx) unionArgCall(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) (expr, bool) {
	at := -1
	var u TUnion
	for i, a := range args {
		switch a.(type) {
		case *parser.SplatNode, *parser.KeywordHashNode, *parser.BlockArgumentNode, *parser.ForwardingArgumentsNode:
			return expr{}, false
		}
		t := f.probeType(a, nil)
		if tu, ok := t.(TUnion); ok {
			at, u = i, tu
			break
		}
	}
	if at < 0 {
		return expr{}, false
	}
	if f.lenient() && !slices.ContainsFunc(u.Members, func(m Type) bool { // no member takes it: the caller's dynamic call
		var err *compileError
		f.probe(func() {
			err = f.try(func() {
				margs := slices.Clone(args)
				margs[at] = &exprNode{Node: args[at], e: expr{x: ast.NewIdent("x"), typ: m}}
				f.unionArm++
				defer func() { f.unionArm-- }()
				f.genMethodCall(n, recv, name, margs, block)
			})
		})
		return err == nil
	}) {
		return expr{}, false
	}
	if !isSimpleX(recv.x) {
		tmp := f.newTmp()
		f.define(goExpr(tmp), f.materialize(recv))
		recv.x = goExpr(tmp)
	}
	nargs := f.pinArgs(args, at)
	a := f.genExpr(args[at], nil)
	return f.unionSwitch(n, a.x, u, func(m Type, code string) (expr, bool) {
		margs := slices.Clone(nargs)
		margs[at] = &exprNode{Node: args[at], e: f.floatArm(recv, name, at, u, expr{x: goExpr(code), typ: m})}
		f.unionArm++
		defer func() { f.unionArm-- }()
		return f.genMethodCall(n, recv, name, margs, block), true
	}, func(m Type, msg string) string {
		return fmt.Sprintf("%s (argument %d is %s, and %s is a member; narrow it first)", msg, at+1, u, m)
	}, f.unionArgRaise(recv, name), ""), true
}

// allLiteral reports arguments that are all literals, which are never unions.
func allLiteral(args []parser.Node) bool {
	return !slices.ContainsFunc(args, func(a parser.Node) bool {
		_, re := a.(*parser.RegularExpressionNode)
		return !re && !isLiteral(a)
	})
}

// pureNode reports a node whose value is the same however often, and
// whenever, it is generated: evaluating it inside each arm keeps Ruby's order.
func pureNode(n parser.Node) bool {
	switch n.(type) {
	case *parser.LocalVariableReadNode, *parser.InstanceVariableReadNode, *parser.SelfNode, *parser.NilNode,
		*parser.TrueNode, *parser.FalseNode, *parser.IntegerNode, *parser.FloatNode, *parser.StringNode,
		*parser.SymbolNode, *parser.ConstantReadNode, *parser.ConstantPathNode, *parser.RegularExpressionNode:
		return true
	}
	return false
}

// literalMember is the member of u a literal takes as its expected type:
// of the members each preference holds for, in turn, the first gen compiles
// with; nil (nothing expected, so the literal types itself) when none does.
func (f *fctx) literalMember(u TUnion, gen func(Type), prefs ...func(Type) bool) Type {
	for _, pref := range prefs {
		for _, m := range u.Members {
			if !pref(m) {
				continue
			}
			var err *compileError
			f.probe(func() { err = f.try(func() { gen(m) }) })
			if err == nil {
				return m
			}
		}
	}
	return nil
}

// joinUnion is join, falling back to the union where join finds no common
// class (or gives untyped for Integer and Float) (decision 150).
func joinUnion(a, b Type) Type {
	if isAny(a) || isAny(b) {
		return TAny{}
	}
	if j, ok := join(a, b); ok && !isAny(j) {
		return j
	}
	return unionOf(a, b)
}

// nilGuard emits Ruby's NoMethodError for a call on a nil T? receiver and
// returns the receiver dereferenced to T.
func (f *fctx) nilGuard(n parser.Node, recv expr, name string) expr {
	elem := recv.typ.(TOpt).Elem
	f.warn(n, "%s called on possibly-nil %s (raises NoMethodError on nil)", name, elem)
	f.nilGuarded[n] = true
	code := f.pinX(recv.x)
	f.openIf(nil, optIsNil(code, recv.typ))
	f.emitStmtIn("\t", &ast.ExprStmt{X: noMethod(name, leaf("nil"))})
	f.closeBlock()
	return withDeref(code, recv.typ, expr{typ: elem, bin: recv.bin, binDeps: recv.binDeps, enc: recv.enc})
}

// nilFreeze is freeze/frozen?/dup/clone on a T?: nil's own answers (itself, true, itself), T's otherwise.
func (f *fctx) nilFreeze(n parser.Node, recv expr, name string) expr {
	rt := f.pinX(recv.x)
	inner := withDeref(rt, recv.typ, expr{typ: recv.typ.(TOpt).Elem})
	if name == "frozen?" {
		var e expr
		body := f.capture(func() { e = f.genMethodCall(n, inner, name, nil, nil) })
		if body.Len() != 0 { // the call needs statements: it cannot sit in one expression
			return f.nilGuard(n, recv, name)
		}
		return expr{x: goCall("Boolean", "", &ast.BinaryExpr{X: optIsNil(rt, recv.typ), Op: token.LOR, Y: goCall("bool", "", xOf(e))}), typ: f.cls("Boolean")}
	}
	if name == "dup" || name == "clone" { // a copy of T, or nil
		out := f.newTmp()
		f.varDecl(out, f.c.goType(recv.typ), nil)
		f.openIf(nil, optNotNil(rt, recv.typ))
		f.indent++
		e := f.genMethodCall(n, inner, name, nil, nil)
		f.assignTo(goExpr(out), f.coerce(n, e, recv.typ))
		f.indent--
		f.closeBlock()
		return expr{x: goExpr(out), typ: recv.typ}
	}
	f.openIf(nil, optNotNil(rt, recv.typ))
	f.indent++
	f.discard(f.genMethodCall(n, inner, name, nil, nil))
	f.indent--
	f.closeBlock()
	return expr{x: rt, typ: recv.typ}
}

// nilClassCall: nil answers to_i/=~/... itself (0, nil), not NoMethodError, when T's method's type can hold that answer.
func (f *fctx) nilClassCall(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) (expr, bool) {
	if (name == "=~") != (len(args) == 1) || len(args) > 1 {
		return expr{}, false
	}
	if name != "to_h" { // only to_h's block does anything, and nil's to_h does not run it
		block = nil
	}
	rt := f.newTmp()
	inner := withDeref(goExpr(rt), recv.typ, expr{typ: recv.typ.(TOpt).Elem})
	call := func() expr { return f.genMethodCall(n, inner, name, args, block) }
	probe, once := f.genOperandOnce(call)
	t := probe.e.typ
	var zero ast.Expr // "" is Go's zero value
	switch {
	case name == "to_i" && isClass(t, "Integer"), name == "to_f" && isClass(t, "Float"),
		name == "=~" && (isOpt(t) || isAny(t)):
	case name == "to_a" && isClass(t, "Array"):
		zero = &ast.ParenExpr{X: &ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: &ast.IndexExpr{X: ast.NewIdent("Array"), Index: f.c.goTypeX(t.(TClass).Args[0])}}}}
	case name == "to_h" && isClass(t, "Hash"):
		a := t.(TClass).Args
		zero = callOf(&ast.IndexListExpr{X: ast.NewIdent("NewHash"), Indices: []ast.Expr{f.c.goTypeX(a[0]), f.c.goTypeX(a[1])}})
	default:
		return expr{}, false
	}
	// ponytail: =~'s argument is only evaluated when the receiver is non-nil; hoist it if a side-effecting pattern ever matters
	tmp := f.newTmp()
	f.varDecl(tmp, f.c.goType(t), nil)
	f.openIf(&ast.AssignStmt{Lhs: []ast.Expr{goIdentOr(rt)}, Tok: token.DEFINE, Rhs: []ast.Expr{headInit(recv.x)}}, optNotNil(goExpr(rt), recv.typ))
	f.indent++
	e := f.operandAgain(probe, once, call)
	f.assignTo(goExpr(tmp), f.coerce(n, e, t))
	f.indent--
	if zero != nil {
		f.elseBlock()
		f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{goExpr(tmp)}, Tok: token.ASSIGN, Rhs: []ast.Expr{zero}})
	}
	f.closeBlock()
	return expr{x: goExpr(tmp), typ: t}, true
}

// readsUnionLocal reports whether n reads a local whose type is a union (decision 150).
func (f *fctx) readsUnionLocal(n parser.Node) bool {
	if n == nil {
		return false
	}
	switch r := n.(type) {
	case *parser.LocalVariableReadNode:
		info := f.localInfo(r.Name)
		return info != nil && isUnion(stripOpt(info.typ))
	case *exprNode, *assignedArg, *withMember, *constInit, *loadFile:
		return false // the compiler's own nodes: already generated, and their embedded Node may be nil
	}
	return slices.ContainsFunc(n.CompactChildNodes(), f.readsUnionLocal)
}

// unionHasVar reports whether type variable name is a member of u.
func unionHasVar(u TUnion, name string) bool {
	return slices.ContainsFunc(u.Members, func(m Type) bool { mv, ok := m.(TVar); return ok && mv.Name == name })
}

// varToUnion is a generic value into a union: boxed when its variable is a member (U into `Array | String | U`,
// Homebrew's deep_remove_placeholders: a package-level checker cannot name U), else checked at run time, as untyped is.
func (f *fctx) varToUnion(n parser.Node, e expr, t TVar, to TUnion) ast.Expr {
	if unionHasVar(to, t.Name) {
		return callOf(leaf("any"), e.x)
	}
	return f.noteConv(n, goCall(f.c.unionFn(to), "", goCall("any", "", xOf(e))))
}

// plainOptEq: an Integer?, Float?, Symbol? or String? (decision 399) against a value of its own class, whose == (the prelude's) is Go's.
func (f *fctx) plainOptEq(recv, arg Type) bool {
	o, ok := recv.(TOpt)
	if !ok {
		return false
	}
	c, ok := o.Elem.(TClass)
	if !ok || !typeEq(c, arg) {
		return false
	}
	switch c.C.RubyName {
	case "Integer", "Float", "Symbol", "String":
	default:
		return false
	}
	eq := c.C.lookup("==")
	return eq != nil && eq.M.File != nil && eq.M.File.isPrelude() && (valOpt(recv) || f.c.goType(recv) == "*"+f.c.goType(c))
}

// identityEqBelow: every class an object of type t can be (t's class and, closed world, each class below it) has
// Object#== (identity), so `x == nil` on a t? is the nil test. A class whose own or inherited == is any other method
// (a program's, Comparable's, Delegator's) keeps the call, as MRI calls it with nil (decision 488).
func (c *Compiler) identityEqBelow(t Type) bool {
	tc, ok := t.(TClass)
	if !ok || tc.C == nil {
		return false
	}
	below := c.classesBelow(tc.C)
	if len(below) == 0 {
		return false
	}
	for k := range below {
		e := k.lookup("==")
		if e == nil || e.M.File == nil || !e.M.File.isPrelude() || !e.Owner.universal {
			return false
		}
	}
	return true
}
