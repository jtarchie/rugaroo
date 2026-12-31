package compiler

import (
	"slices"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// Kernel#p's value (decision 38): its argument, an Array of several, nil for none. The prelude's p only prints, so a `p x`
// nothing reads costs nothing; a call whose value is read holds the arguments in temporaries, prints them, and is them.

// kernelP is Kernel#p's entry in a method set, or false for a p the program defines.
func kernelP(e *entry) bool {
	return e != nil && e.M.Name == "p" && e.M.Owner != nil && e.M.Owner.RubyName == "Kernel"
}

// printedOf is e, or for Kernel#p the method that also answers what it printed: what a Method object or a dynamic call runs.
func printedOf(e *entry) *entry {
	if !kernelP(e) {
		return e
	}
	if v := e.M.Owner.lookup("__printed"); v != nil {
		return &entry{M: v.M, Owner: e.Owner, Env: e.Env, Entry: e.Entry}
	}
	return e
}

// pDynamic reports arguments only the run can count: a splat, or keywords, which are one Hash.
func pDynamic(args []parser.Node) bool {
	return slices.ContainsFunc(args, func(a parser.Node) bool {
		switch a.(type) {
		case *parser.SplatNode, *parser.KeywordHashNode, *parser.ForwardingArgumentsNode:
			return true
		}
		return false
	})
}

// pValue is a call of p whose value is read.
func (f *fctx) pValue(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) (expr, bool) {
	if name != "p" || len(args) == 0 || block != nil || f.unread == n || f.c.topDefs["p"] != nil {
		return expr{}, false
	}
	if _, self := recv.typ.(TVar); !kernelP(f.resolve(recv.typ, "p")) && (!self || f.owner.lookup("p") != nil) { // a module's self: its own class has no Kernel
		return expr{}, false
	}
	if pDynamic(args) {
		return f.genMethodCall(n, recv, "__printed", args, nil), true
	}
	held := make([]parser.Node, len(args))
	for i, a := range args {
		x := f.valueOf(f.genExpr(a, nil))
		if x.noreturn {
			return x, true
		}
		if isVoid(x.typ) || isNil(x.typ) {
			f.emitExprStmt(a, x)
			held[i] = &exprNode{Node: a, e: expr{x: leaf("nil"), typ: TNil{}}}
			continue
		}
		t := f.newTmp()
		f.define(goExpr(t), typedConst(nodeOf(x), f.c.goTypeX(x.typ)))
		x.x, x.lit, x.view, x.done = goExpr(t), false, nil, false
		held[i] = &exprNode{Node: a, e: x}
	}
	saved := f.unread
	f.unread = n
	f.emitExprStmt(n, f.genMethodCall(n, recv, name, held, nil))
	f.unread = saved
	if len(held) > 1 {
		return f.genExpr(&parser.ArrayNode{Location: n.GetLocation(), Elements: held}, nil), true
	}
	v := held[0].(*exprNode).e //nolint:forcetypeassert // built above
	v.done = true
	return v, true
}

// pRet is the type of a call of p whose value is read.
func (g *typeGraph) pRet(m *Method, n *parser.CallNode, t Type) Type {
	args := callArgs(n)
	if n.Name != "p" || len(args) == 0 || n.Block != nil || g.c.topDefs["p"] != nil {
		return t
	}
	self := g.self(m)
	if n.Receiver != nil && !isSelf(n.Receiver) {
		self = g.eval(m, n.Receiver)
	}
	if cls := classOf(self); cls != nil && !kernelP(cls.lookup("p")) {
		return t
	}
	if pDynamic(args) {
		return TAny{}
	}
	if len(args) == 1 {
		return g.eval(m, args[0])
	}
	return g.eval(m, &parser.ArrayNode{Location: n.Location, Elements: args})
}

// unreadTail reports a tail whose value nothing reads: a statement's, a method's that answers nothing, or that of a method
// whose return type is being inferred and whose result no call reads (decision 625's walk): `def show(x) = p(x)`.
func (f *fctx) unreadTail(t tail) bool {
	switch {
	case t.kind == tailNone:
		return true
	case t.kind != tailReturn:
		return false
	case t.typ != nil:
		return isVoid(t.typ) || isNil(t.typ)
	}
	return f.closures == 0 && f.m != nil && f.m.inferRet && !f.c.overrideRead(methodName(f.m))
}

// methodName is the name m is called by.
func methodName(m *Method) string {
	if m.Owner == nil {
		return m.Name
	}
	return slotName(m)
}
