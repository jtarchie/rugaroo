package compiler

import (
	"go/ast"
	"go/token"

	"github.com/jtarchie/go-ruby-prism/parser"
)

// Fused `h[k] op= v` and `h[k] = (h[k] || d) op v` (decision 350): a hit updates the entry in place with one lookup; a miss keeps the unfused code for defaults, order and iteration errors.

// fuseOps on Integer and Float run no Ruby code but the operation itself.
var fuseOps = map[string]bool{"+": true, "-": true, "*": true, "/": true, "%": true}

// fuseHash: only the prelude's own Hash with an Integer, Float or String V, whose operators call no user code, so the slot cannot move under them.
func (f *fctx) fuseHash(t Type) (TClass, bool) {
	ht, ok := t.(TClass)
	if !ok || ht.C != f.c.classes["Hash"] || len(ht.Args) != 2 {
		return TClass{}, false
	}
	if v := ht.Args[1]; !isClass(v, "Integer") && !isClass(v, "Float") && !isClass(v, "String") {
		return TClass{}, false
	}
	for _, name := range []string{"[]", "[]="} {
		if e := ht.C.lookup(name); e == nil || e.M.Owner != ht.C || e.M.File == nil || !e.M.File.isPrelude() {
			return TClass{}, false
		}
	}
	return ht, true
}

// fusePure: n runs no Ruby code that could touch a Hash (an Integer's + with another class would call its coerce).
func (f *fctx) fusePure(n parser.Node) bool {
	switch n := n.(type) {
	case *parser.IntegerNode, *parser.FloatNode, *parser.SymbolNode, *parser.StringNode, *parser.NilNode, *parser.TrueNode,
		*parser.FalseNode, *parser.LocalVariableReadNode, *parser.InstanceVariableReadNode, *parser.ConstantReadNode:
		return true
	case *parser.ParenthesesNode:
		s, ok := n.Body.(*parser.StatementsNode)
		return ok && len(s.Body) == 1 && f.fusePure(s.Body[0])
	case *parser.CallNode:
		args := callArgs(n)
		if n.Name == "[]" {
			return f.fuseElemRead(n)
		}
		if n.Block != nil || n.Receiver == nil || !fuseOps[n.Name] || len(args) != 1 || n.IsSAFE_NAVIGATION() {
			return false
		}
		for _, o := range []parser.Node{n.Receiver, args[0]} {
			if !f.fusePure(o) {
				return false
			}
			var t Type
			f.probe(func() { t = f.genExpr(o, nil).typ })
			if !isClass(t, "Integer") && !isClass(t, "Float") {
				return false
			}
		}
		return true
	}
	return false
}

// fuseElemRead: `vals[j]` of an Array of Integers or Floats only reads (its nil past the end raises in the op, as unfused; decision 489).
func (f *fctx) fuseElemRead(n *parser.CallNode) bool {
	args := callArgs(n)
	if n.Block != nil || n.IsSAFE_NAVIGATION() || len(args) != 1 || !isHashVarRead(n.Receiver) || !f.fusePure(args[0]) {
		return false
	}
	var rt, it Type
	f.probe(func() { rt, it = f.genExpr(n.Receiver, nil).typ, f.genExpr(args[0], nil).typ })
	at, ok := rt.(TClass)
	if !ok || at.C != f.c.classes["Array"] || len(at.Args) != 1 || !isClass(at.Args[0], "Integer") && !isClass(at.Args[0], "Float") || !isClass(stripOpt(it), "Integer") {
		return false
	}
	e := at.C.lookup("[]")
	return e != nil && e.M.Owner == at.C && e.M.File != nil && e.M.File.isPrelude()
}

// fuseResult: `x op value` must be a V again (Integer + Float is a Float, which a V slot cannot hold).
func (f *fctx) fuseResult(n parser.Node, v Type, op string, value parser.Node) bool {
	if !fuseOps[op] || !f.fusePure(value) {
		return false
	}
	if isClass(v, "String") && op != "+" {
		return false
	}
	var rt Type
	f.probe(func() { rt = f.genOp(n, expr{x: ast.NewIdent("x"), typ: v}, op, value).typ })
	return rt != nil && typeEq(rt, v)
}

// genFusedSlot: the frozen check follows the new value, as in Ruby, where []= runs after it is computed.
func (f *fctx) genFusedSlot(n parser.Node, recv expr, ht TClass, key expr, op string, value parser.Node, miss func() expr) expr {
	v := ht.Args[1]
	res, slot := f.newTmp(), f.newTmp()
	f.varDecl(res, f.c.goType(v), nil)
	// K and V spelled out: Go cannot infer K from a String key and a Hash[untyped, V] (rubocop's `names[name] += 1`)
	f.openIf(&ast.AssignStmt{Lhs: []ast.Expr{goIdentOr(slot)}, Tok: token.DEFINE, Rhs: []ast.Expr{callOf(&ast.IndexListExpr{X: ast.NewIdent("rbHashSlot"), Indices: []ast.Expr{goExpr(f.c.goType(ht.Args[0])), goExpr(f.c.goType(v))}}, xOf(recv), f.coerceX(n, key, ht.Args[0]))}}, &ast.BinaryExpr{X: goExpr(slot), Op: token.NEQ, Y: ast.NewIdent("nil")})
	f.indent++
	saved := f.enterBlock()
	val := f.genOp(n, expr{x: &ast.ParenExpr{X: &ast.StarExpr{X: goExpr(slot)}}, typ: v}, op, value)
	f.assignTo(res, f.coerceX(n, val, v))
	f.exprStmt(methodCall(xOf(recv), "rbCheckFrozen"))
	f.emitStmt(&ast.AssignStmt{Lhs: []ast.Expr{&ast.StarExpr{X: goExpr(slot)}}, Tok: token.ASSIGN, Rhs: []ast.Expr{goExpr(res)}})
	f.leaveBlock(saved)
	f.indent--
	f.emit("} else {")
	f.indent++
	saved = f.enterBlock()
	m := miss()
	f.assignTo(res, f.coerceX(n, m, v))
	f.leaveBlock(saved)
	f.indent--
	f.emit("}")
	f.discardStmt(goIdentOr(res)) // a statement's value is unused: wastedassign would flag the miss arm's store
	return expr{x: goExpr(res), typ: v, done: true}
}

// genFusedElem is `a[i] op= v` of an Array of Integers or Floats at an Integer index within it: one bounds test, then
// the element read and written where it lies (a histogram's `counts[b] += 1`; decision 469). The read-then-write it
// replaces tests the index for the read, again for the write, and for a negative index each time. An index outside
// the Array (negative, or past the end: nil, or growth) takes that path, miss.
func (f *fctx) genFusedElem(n parser.Node, recv expr, elem Type, idx expr, op string, value parser.Node, miss func() expr) expr {
	res, i := f.newTmp(), f.newTmp()
	f.varDecl(res, f.c.goType(elem), nil)
	if isOpt(idx.typ) { // an Integer? index (`--nil-check=runtime`, a gem's): nil takes the miss path, which raises as before
		f.openIf(&ast.AssignStmt{Lhs: []ast.Expr{goIdentOr(i)}, Tok: token.DEFINE, Rhs: []ast.Expr{goIdentOr(headInit(idx.src()))}}, &ast.BinaryExpr{X: selX(goExpr(i), "ok"), Op: token.LAND, Y: &ast.BinaryExpr{X: goCall("uint64", "", selX(goExpr(i), "v")), Op: token.LSS, Y: goCall("uint64", "", goCall("len", "", selX(xOf(recv), "s")))}})
		i += ".v"
	} else {
		f.openIf(&ast.AssignStmt{Lhs: []ast.Expr{goIdentOr(i)}, Tok: token.DEFINE, Rhs: []ast.Expr{goIdentOr(headInit(idx.src()))}}, &ast.BinaryExpr{X: goCall("uint64", "", goExpr(i)), Op: token.LSS, Y: goCall("uint64", "", goCall("len", "", selX(xOf(recv), "s")))})
	}
	f.indent++
	saved := f.enterBlock()
	val := f.genOp(n, expr{x: &ast.IndexExpr{X: selX(xOf(recv), "s"), Index: goExpr(i)}, typ: elem}, op, value)
	f.assignTo(res, f.coerceX(n, val, elem))
	f.exprStmt(methodCall(xOf(recv), "rbCheckFrozen"))
	f.emitStmt(&ast.AssignStmt{Lhs: []ast.Expr{&ast.IndexExpr{X: selX(xOf(recv), "s"), Index: goExpr(i)}}, Tok: token.ASSIGN, Rhs: []ast.Expr{goExpr(res)}})
	f.leaveBlock(saved)
	f.indent--
	f.emit("} else {")
	f.indent++
	saved = f.enterBlock()
	m := miss()
	f.assignTo(res, f.coerceX(n, m, elem))
	f.leaveBlock(saved)
	f.indent--
	f.emit("}")
	f.discardStmt(goIdentOr(res)) // a statement's value is unused: wastedassign would flag the miss arm's store
	return expr{x: goExpr(res), typ: elem, done: true}
}

// genFusedIndexAssign: k must be pure because Ruby evaluates it twice, here once.
func (f *fctx) genFusedIndexAssign(n *parser.CallNode) (expr, bool) {
	if n.Name != "[]=" || n.Block != nil || n.IsSAFE_NAVIGATION() || f.noFuse == n {
		return expr{}, false
	}
	args := callArgs(n)
	if len(args) != 2 || !isHashVarRead(n.Receiver) || !f.fusePure(args[0]) {
		return expr{}, false
	}
	val, ok := args[1].(*parser.CallNode)
	if !ok || val.Block != nil || val.Receiver == nil || len(callArgs(val)) != 1 {
		return expr{}, false
	}
	paren, ok := val.Receiver.(*parser.ParenthesesNode)
	if !ok {
		return expr{}, false
	}
	body, ok := paren.Body.(*parser.StatementsNode)
	if !ok || len(body.Body) != 1 {
		return expr{}, false
	}
	or, ok := body.Body[0].(*parser.OrNode)
	if !ok {
		return expr{}, false
	}
	read, ok := or.Left.(*parser.CallNode)
	if !ok || read.Name != "[]" || read.Block != nil || read.IsSAFE_NAVIGATION() || len(callArgs(read)) != 1 ||
		!isHashVarRead(read.Receiver) || f.f.text(read.Receiver.GetLocation()) != f.f.text(n.Receiver.GetLocation()) ||
		f.f.text(callArgs(read)[0].GetLocation()) != f.f.text(args[0].GetLocation()) {
		return expr{}, false
	}
	var rt Type
	f.probe(func() { rt = f.genExpr(n.Receiver, nil).typ })
	ht, ok := f.fuseHash(rt)
	if !ok || !f.fuseResult(val, ht.Args[1], val.Name, callArgs(val)[0]) {
		return expr{}, false
	}
	recv := f.valueOf(f.genExpr(n.Receiver, nil))
	recv.x = f.pinSimple(recv.src())
	key := f.valueOf(f.genExpr(args[0], nil))
	key.x = f.pinSimple(key.src())
	return f.genFusedSlot(val, recv, ht, key, val.Name, callArgs(val)[0], func() expr {
		f.noFuse = n
		defer func() { f.noFuse = nil }()
		return f.genExpr(n, nil)
	}), true
}

func isHashVarRead(n parser.Node) bool {
	switch n.(type) {
	case *parser.LocalVariableReadNode, *parser.InstanceVariableReadNode:
		return true
	}
	return false
}
