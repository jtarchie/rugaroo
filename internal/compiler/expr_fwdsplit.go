package compiler

import (
	"go/ast"
	"go/token"
	"strconv"

	"github.com/jtarchie/go-ruby-prism/parser"
)

// Decision 556: a user method's optional or untyped `&block` forwarded to a core method with a `__name_block` twin
// goes to the blockless form when it is absent, and a trailing `*xs` picks a numbered `__name_N` version by length.

// genFwdSplit compiles `t.max(*a, &b)` in a def whose `&b` may be absent: a split on `b == nil`, each side the static
// call, and a switch on len(a) over the argument counts the callee's versions take.
func (f *fctx) genFwdSplit(n *parser.CallNode) (expr, bool) {
	if n.Receiver == nil || f.lenient() || f.fwdSplit {
		return expr{}, false
	}
	if e, ok := f.genSplatSwitch(n); ok {
		return e, true
	}
	if f.m == nil || f.m.Block == nil || !f.m.Block.Optional && !f.m.Block.Untyped {
		return expr{}, false
	}
	return f.genNilBlockSplit(n)
}

// ownBlockArg reports a call whose block is the method's own `&block`.
func (f *fctx) ownBlockArg(n *parser.CallNode) bool {
	ba, ok := n.Block.(*parser.BlockArgumentNode)
	return ok && f.isBlockParam(ba.Expression)
}

// hasNumbered reports a receiver (or a union member) whose class has a `__name_N` version of the called method.
func (f *fctx) hasNumbered(t Type, name string) bool {
	if u, ok := t.(TUnion); ok {
		for _, m := range u.Members {
			if !isNil(m) && f.hasNumbered(m, name) {
				return true
			}
		}
		return false
	}
	e := f.resolve(t, name)
	if e == nil {
		return false
	}
	owner := f.overloadOwner(e.M, t)
	if owner == nil {
		return false
	}
	return owner.lookup("__"+overloadBase(e.M.Name)+"_1") != nil
}

func (f *fctx) genSplatSwitch(n *parser.CallNode) (expr, bool) {
	args := callArgs(n)
	if len(args) != 1 || !isSplat(args[0]) {
		return expr{}, false
	}
	var rt Type
	f.probe(func() { rt = f.genExpr(n.Receiver, nil).typ })
	if !f.hasNumbered(rt, n.Name) {
		return expr{}, false
	}
	inner := args[0].(*parser.SplatNode).Expression //nolint:forcetypeassert // isSplat
	var st Type
	f.probe(func() { st = f.genExpr(inner, nil).typ }) // decline before emitting anything for a non-Array splat
	if at, ok := st.(TClass); !ok || at.C.RubyName != "Array" || len(at.Args) != 1 {
		return expr{}, false
	}
	xs := f.genExpr(inner, nil)
	at, ok := xs.typ.(TClass)
	if !ok || at.C.RubyName != "Array" || len(at.Args) != 1 {
		return expr{}, false
	}
	pin := func(e expr) *exprNode {
		tmp := f.newTmp()
		if goBareLit(e.src()) { // `"I".downcase(*o)`: an untyped Go constant would stay a Go string
			f.varDecl(tmp, f.c.goType(e.typ), nodeOf(e))
		} else {
			f.define(goExpr(tmp), nodeOf(e))
		}
		return &exprNode{Node: n, e: expr{x: goExpr(tmp), typ: e.typ}}
	}
	xn, recv := pin(xs), pin(f.valueOf(f.genExpr(n.Receiver, nil)))
	arm := func(k int) parser.Node {
		c := &parser.CallNode{Location: n.Location, Receiver: recv, Name: n.Name, Block: n.Block}
		if _, untyped := at.Args[0].(TAny); k == 1 && untyped && (n.Name == "find" || n.Name == "detect") {
			c.Name = "__find_dyn" // an untyped ifnone lambda may answer any class (decision 566)
		}
		if k > 0 {
			idx := make([]parser.Node, k)
			for i := range k {
				idx[i] = &exprNode{Node: n, e: expr{x: goCall("rbSplatElem", "", xOf(xn.e), intLit(strconv.Itoa(i))), typ: at.Args[0]}}
			}
			c.Arguments = &parser.ArgumentsNode{Location: n.Location, Arguments: idx}
		}
		return c
	}
	var types []Type
	var arities []int
	for k := range 3 {
		var e expr
		if f.attempt(func() { f.probe(func() { e = f.genExpr(arm(k), nil) }) }) == nil {
			types, arities = append(types, e.typ), append(arities, k)
		}
	}
	if len(arities) < 2 {
		return expr{}, false
	}
	t := types[0]
	for _, u := range types[1:] {
		if j, ok := join(t, u); ok {
			t = j
		} else {
			t = TAny{}
		}
	}
	out := f.newTmp()
	f.varDecl(out, f.c.goType(t), nil)
	f.openSwitch(nil, goCall("len", "", selX(xOf(xn.e), "s")))
	for _, k := range arities {
		f.caseClause(intLit(strconv.Itoa(k)))
		f.indent++
		f.assignTo(goExpr(out), f.coerceX(n, f.genExpr(arm(k), nil), t))
		f.indent--
	}
	f.caseClause(nil)
	f.emitStmtIn("\t", &ast.ExprStmt{X: goCall("panic", "", goCall("NewArgumentError", "", goCall("Ref", "", goCall("String", "", methodCall(ast.NewIdent("fmt"), "Sprintf", &ast.BasicLit{Kind: token.STRING, Value: "\"wrong number of arguments (given %d, expected " + strconv.Itoa(arities[0]) + ".." + strconv.Itoa(arities[len(arities)-1]) + ")\""}, goCall("len", "", selX(xOf(xn.e), "s")))))))})
	f.closeBlock()
	return expr{x: goExpr(out), typ: t}, true
}

func (f *fctx) genNilBlockSplit(n *parser.CallNode) (expr, bool) {
	if !f.ownBlockArg(n) {
		return expr{}, false
	}
	f.fwdOverload = false
	var with expr
	f.fwdSplit = true
	err := f.attempt(func() { f.probe(func() { with = f.genExpr(n, nil) }) })
	f.fwdSplit = false
	if err != nil || !f.fwdOverload {
		return expr{}, false
	}
	f.fwdOverload = false
	without := *n
	without.Block = nil
	var wo expr
	if f.attempt(func() { f.probe(func() { wo = f.genExpr(&without, nil) }) }) != nil {
		return expr{}, false
	}
	var t Type
	if j, ok := join(with.typ, wo.typ); ok {
		t = j
	} else {
		t = TAny{}
	}
	out := f.newTmp()
	f.varDecl(out, f.c.goType(t), nil)
	f.openIf(nil, &ast.BinaryExpr{X: ast.NewIdent("blk"), Op: token.EQL, Y: ast.NewIdent("nil")})
	f.indent++
	f.assignTo(goExpr(out), f.coerceX(n, f.genExpr(&without, nil), t))
	f.indent--
	f.elseBlock()
	f.indent++
	f.fwdSplit = true
	f.assignTo(goExpr(out), f.coerceX(n, f.genExpr(n, nil), t))
	f.fwdSplit = false
	f.indent--
	f.closeBlock()
	return expr{x: goExpr(out), typ: t}, true
}
