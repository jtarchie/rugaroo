package compiler

import (
	"go/ast"
	"go/token"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

func (f *fctx) genIf(n parser.Node, pred parser.Node, then parser.Node, els parser.Node, negate bool, t tail) {
	isA, folded := f.foldedIsA(pred)
	folded = folded && isA == negate                                          // only a branch that cannot run is dropped: one that always runs keeps its if, so the code after it stays reachable for go vet
	if f.c.absentGuard(f.f, pred, f.lex) || f.cannotRespond(pred) || folded { // the guarded branch names what no file defines: it cannot run (decision 167)
		if lv, ok := pred.(*parser.CallNode); ok && folded {
			if r, local := lv.Receiver.(*parser.LocalVariableReadNode); local {
				f.discardStmt(goIdentOr(f.readLocal(r).goName)) // a local only the dropped test read: Go still wants it used
			}
		}
		taken := els
		if negate && !folded {
			taken = then
		}
		switch e := taken.(type) {
		case *parser.ElseNode:
			f.genStmts(e.Statements, t)
		case *parser.IfNode:
			f.genIf(e, e.Predicate, e.Statements, e.Subsequent, false, t)
		default:
			f.genStmts(taken, t)
		}
		return
	}
	elseNarrow := f.elseNarrowing(pred)
	cond, narrow := f.condX(pred)
	if elseNarrow == nil { // `unless (x = e).nil?`: x exists only now that the condition is compiled
		elseNarrow = f.elseNarrowing(pred)
	}
	f.applyNarrow(f.callNarrowing(pred)) // the condition ran before either branch: a local it called a method on is not nil (decision 357)
	if negate {
		if inner, ok := notOk(cond); ok {
			cond = inner // `unless x.nil?` of an rbOpt: staticcheck's SA4013 rejects `!(!x.ok)` (decision 396)
		} else {
			cond = &ast.UnaryExpr{Op: token.NOT, X: &ast.ParenExpr{X: cond}}
		}
		narrow, elseNarrow = elseNarrow, narrow
	}
	f.openIf(nil, cond)
	saved := f.enterBlock()
	f.indent++
	f.applyNarrow(narrow)
	f.c.markSureTake(pred, !negate, then)
	tThen := t
	if els == nil && f.predicateTail(t) {
		tThen.optArm = true // no else: the whole `if` is a `T?`, so this side is its truthiness (decision 567)
	}
	failed := f.genBranch(then, tThen)
	var join []narrowInfo
	if els == nil {
		join = f.joinNarrowing(elseNarrow)
	}
	f.indent--
	f.leaveBranch(saved, then)
	defer f.applyNarrow(join)
	switch e := els.(type) {
	case nil:
		if t.kind != tailNone {
			f.elseBlock()
			saved := f.enterBlock()
			f.indent++
			f.emptyTail(n, t)
			f.indent--
			f.leaveBlock(saved)
		}
		f.closeBlock()
	case *parser.ElseNode:
		f.elseBlock()
		saved := f.enterBlock()
		f.indent++
		f.applyNarrow(elseNarrow)
		f.c.markSureTake(pred, negate, e.Statements)
		err := f.genBranch(e.Statements, t)
		if err != nil && failed != nil && t.kind == tailAssign && f.inBranch > 0 {
			panic(*failed) // `x = if a then ... else ... end` with no arm that compiles: the branch around it raises, as an assignment nothing reads would not lint
		}
		f.indent--
		f.leaveBranch(saved, e.Statements)
		f.closeBlock()
	case *parser.IfNode:
		saved := f.enterBlock()
		f.indent++
		f.applyNarrow(elseNarrow)
		body := f.capture(func() { f.genIf(e, e.Predicate, e.Statements, e.Subsequent, false, t) })
		f.indent--
		f.leaveBlock(saved)
		if _, ok := elseIfChain(body.String(), f.indent+1); ok && e.Subsequent == nil { // gocritic's elseif; a longer chain would be its ifElseChain
			f.elseIf(body)
			return
		}
		f.elseBlock()
		f.buf.add(body)
		f.closeBlock()
	default:
		f.c.unsupported(f.f, els)
	}
}

// joinNarrowing keeps what skipping a body proves about an ivar when the body ends with the same view (`unless @x; @x = v; end`): @x is non-nil on both paths (decision 148).
func (f *fctx) joinNarrowing(skipped []narrowInfo) []narrowInfo {
	var out []narrowInfo
	for _, nw := range skipped {
		if !isIvarNarrowKey(nw.local.name) {
			continue
		}
		if v := f.scope.lookup(nw.local.name); v != nil && v.base != nil && typeEq(v.typ, nw.typ) {
			out = append(out, nw)
		}
	}
	return out
}

// leaveBranch: a branch that re-narrows a local it reassigned (`t = y; break if t.nil?`) leaves it non-nil on every path past it (decision 357).
func (f *fctx) leaveBranch(saved string, body parser.Node) {
	sc := f.scope
	st, _ := body.(*parser.StatementsNode)
	if len(sc.killed) == 0 || st == nil {
		f.leaveBlock(saved)
		return
	}
	ends := terminates(st)
	jumps := anyNode(st, func(x parser.Node) bool {
		switch x.(type) {
		case *parser.BreakNode, *parser.NextNode, *parser.RedoNode, *parser.RetryNode:
			return true
		}
		return false
	})
	var loop *scope // a break or next reaches code after the loop, where views outside it must stay dropped
	if len(f.loops) > 0 {
		loop = f.loops[len(f.loops)-1].scope
	}
	if len(st.Body) > 0 && !ends { // genStmts narrows after every statement but the last
		last := st.Body[len(st.Body)-1]
		f.applyNarrow(f.guardNarrowing(last))
		f.applyNarrow(f.callNarrowing(last))
	}
	kept := sc.killed[:0]
	for _, k := range sc.killed {
		now := sc.vars[k.name]
		again := ends || now != nil && now.base != nil && now.base.goName == k.view.base.goName && typeEq(now.typ, k.view.typ)
		if again && k.sc.vars[k.name] == k.repl && (!jumps || loop == nil || insideScope(k.sc, loop)) {
			k.sc.vars[k.name] = k.view
			continue
		}
		kept = append(kept, k)
	}
	sc.killed = kept
	f.leaveBlock(saved)
}

// insideScope reports whether sc lies strictly inside outer.
func insideScope(sc, outer *scope) bool {
	for p := sc; p != nil; p = p.parent {
		if p.parent == outer {
			return true
		}
	}
	return false
}

// localScope is the body whose blocks may write the local name: the block being generated when every write is in it (the
// local is the block's own), else the method's.
func (f *fctx) localScope(body parser.Node, name string) parser.Node {
	if f.bodyStmts == nil || f.isParam(name) {
		return body
	}
	in := f.bodyStmts.GetLocation()
	outside := walkNode(body, func(x parser.Node) (bool, bool) {
		at := x.GetLocation().StartOffset
		return writtenLocal(x) == name && (at < in.StartOffset || at >= in.StartOffset+in.Length), true
	})
	if outside {
		return body
	}
	return f.bodyStmts
}

// callNarrowing: a T? local that survived a nil-raising call n always runs is non-nil after it, since MRI raised otherwise (decision 357).
func (f *fctx) callNarrowing(n parser.Node) []narrowInfo {
	var ns []narrowInfo
	seen := map[string]bool{}
	var body parser.Node
	if f.m != nil && f.m.Node != nil {
		body = f.m.Node.Body
	} else {
		body = f.bodyStmts
	}
	var walk func(x parser.Node)
	walk = func(x parser.Node) {
		switch x := x.(type) {
		case *parser.CallNode:
			walk(x.Receiver)
			if x.Arguments != nil {
				for _, a := range x.Arguments.Arguments {
					walk(a)
				}
			}
			lv, ok := x.Receiver.(*parser.LocalVariableReadNode)
			if !ok || !f.nilGuarded[x] || seen[lv.Name] {
				return
			}
			seen[lv.Name] = true
			v := f.narrowLocal(lv.Name)
			if v == nil || v.base != nil || !isOpt(v.typ) || isAny(stripOpt(v.typ)) || assignsLocal(n, lv.Name) || body != nil && f.c.blockWritesLocal(f.localScope(body, lv.Name), lv.Name, f.isParam(lv.Name)) {
				return
			}
			ns = append(ns, narrowInfo{local: v, typ: stripOpt(v.typ)})
		case *parser.AndNode:
			walk(x.Left)
		case *parser.OrNode:
			walk(x.Left)
		case *parser.ParenthesesNode:
			walk(x.Body)
		case *parser.StatementsNode:
			for _, s := range x.Body {
				walk(s)
			}
		case *parser.IfNode:
			walk(x.Predicate)
		case *parser.UnlessNode:
			walk(x.Predicate)
		case *parser.LocalVariableWriteNode:
			walk(x.Value)
		case *parser.InstanceVariableWriteNode:
			walk(x.Value)
		case *parser.ReturnNode:
			if x.Arguments != nil {
				for _, a := range x.Arguments.Arguments {
					walk(a)
				}
			}
		}
	}
	walk(n)
	return ns
}

// assignsLocal reports whether n assigns local name in any form.
func assignsLocal(n parser.Node, name string) bool {
	return anyNode(n, func(x parser.Node) bool { return writtenLocal(x) == name })
}

// Narrowed ivars/attr readers share scope.vars with locals under ":" keys no identifier can spell.
func ivarNarrowKey(ivar string) string { return "ivar:" + ivar } // ivar keeps its "@"
func attrNarrowKey(name string) string { return "attr:" + name } // name has no "@" or "="
func isIvarNarrowKey(key string) bool  { return strings.HasPrefix(key, "ivar:") }

// isSelfViewKey: an attribute reader's view reads its ivar, so it is lost where the ivar's is (decision 148).
func isSelfViewKey(key string) bool { return isIvarNarrowKey(key) || strings.HasPrefix(key, "attr:") }

type narrowInfo struct {
	local    *local
	typ      Type
	code     ast.Expr // Go expression for the narrowed view; nil means deref
	view     ast.Expr // see expr.view
	assigned bool     // see local.assigned
	contains bool     // see local.contains
	isStr    bool     // see local.isStr
}

// applyNarrow shadows narrowed locals in the current scope.
func (f *fctx) applyNarrow(ns []narrowInfo) {
	for _, nw := range ns {
		base := nw.local
		if base.base != nil {
			base = base.base
		}
		node := nw.code
		if node == nil {
			node = derefOpt(goIdentOr(nw.local.goName), nw.local.typ)
		}
		f.scope.vars[nw.local.name] = &local{name: nw.local.name, goName: goRender(node), node: node, typ: nw.typ, base: base, view: nw.view, assigned: nw.assigned, contains: nw.contains, isStr: nw.isStr}
	}
}

// unnarrow forgets every narrowed view of a local after it is reassigned:
// the new value may be nil or another class again.
func (f *fctx) unnarrow(name string) {
	info := f.localInfo(name)
	hoisted := info != nil && !info.noHoist && info.typ != nil && info.declPass == f.pass && isAncestorBlock(info.declRuby, f.rbScope)
	for sc := f.scope; sc != nil; sc = sc.parent {
		if v := sc.vars[name]; v != nil && v.base != nil {
			delete(sc.vars, name)
			if !hoisted && (sc.parent == nil || sc.parent.lookup(name) == nil) { // the view replaced a parameter here (`param ||= x`): it stays
				sc.vars[name] = v.base
			}
			if sc != f.scope {
				f.scope.killed = append(f.scope.killed, killedView{sc: sc, name: name, view: v, repl: sc.vars[name]})
			}
		}
	}
}

// quits reports a branch that never falls out of its end: one that terminates, or ends in Kernel's exit or abort, after
// which Go still wants a return (terminates is about that).
func (c *Compiler) quits(st *parser.StatementsNode) bool {
	if terminates(st) {
		return true
	}
	if st == nil || len(st.Body) == 0 {
		return false
	}
	n, ok := st.Body[len(st.Body)-1].(*parser.CallNode)
	return ok && kernelRecv(n) && (n.Name == "exit" || n.Name == "abort") && !c.userDefines(n.Name)
}

// guardNarrowing is what an early-exit guard proves about the statements
// after it: `return x unless cond` narrows like `if cond`, and
// `return if x.nil?` narrows x to non-nil.
func (f *fctx) guardNarrowing(s parser.Node) []narrowInfo {
	var ns []narrowInfo
	switch s := s.(type) {
	case *parser.UnlessNode:
		if s.ElseClause == nil && f.c.quits(s.Statements) {
			f.probe(func() { _, ns = f.condX(s.Predicate) })
		}
	case *parser.IfNode:
		if s.Subsequent != nil || !f.c.quits(s.Statements) {
			return nil
		}
		call, ok := s.Predicate.(*parser.CallNode)
		if !ok || call.Arguments != nil || (call.Name != "nil?" && call.Name != "!") {
			return f.elseNarrowing(s.Predicate) // `return x.size if x.is_a?(String)`: the rest has the other members
		}
		if lv, ok := call.Receiver.(*parser.LocalVariableReadNode); ok {
			if v := f.narrowLocal(lv.Name); v != nil && isOpt(v.typ) {
				ns = []narrowInfo{{local: v, typ: v.typ.(TOpt).Elem}}
			}
		}
		if w := parenWrite(call.Receiver); w != nil && call.Name == "nil?" { // `return if (data = build).nil?` (decision 249)
			if v := f.narrowLocal(w.Name); v != nil && isOpt(v.typ) {
				ns = []narrowInfo{{local: v, typ: v.typ.(TOpt).Elem}}
			}
		}
		if iv, ok := call.Receiver.(*parser.InstanceVariableReadNode); ok && f.owner != nil {
			if v := f.ivarLocal(iv); v != nil && v.base == nil && isOpt(v.typ) && !isAny(stripOpt(v.typ)) {
				ns = []narrowInfo{{local: v, typ: v.typ.(TOpt).Elem}}
			}
		}
		if ns == nil {
			return f.elseNarrowing(s.Predicate) // a union: `return if x.nil?` drops nil, `return if !x.is_a?(C)` keeps the C members
		}
	}
	return ns
}

// narrowUnion narrows a union-typed local to the members keep holds
// (decision 150). The narrowed view stays the local's any while it is a
// union, asserts the Go type when one class is left, and opens a T? box
// when one class and nil are. False when nothing is ruled out, or nothing
// (or only nil) is left.
func (f *fctx) narrowUnion(v *local, keep func(Type) bool) (narrowInfo, bool) {
	if v == nil {
		return narrowInfo{}, false
	}
	u, ok := v.typ.(TUnion)
	if !ok {
		return narrowInfo{}, false
	}
	var rest []Type
	for _, m := range u.Members {
		if keep(m) {
			rest = append(rest, m)
		}
	}
	if len(rest) == len(u.Members) || len(rest) == 0 {
		return narrowInfo{}, false
	}
	to := unionOf(rest...)
	switch to := to.(type) {
	case TStrBuf: // a union never holds a mutable String (code U): left unnarrowed, coerce refuses it
		return narrowInfo{}, false
	case TUnion:
		return narrowInfo{local: v, typ: to, code: goExpr(v.goName)}, true
	case TNil:
		return narrowInfo{}, false
	case TOpt:
		return narrowInfo{local: v, typ: to, code: f.c.optOf(to.Elem, goExpr(v.goName))}, true
	case TAny, TClass, TFunc, TTuple, TVar, TVoid:
	}
	return narrowInfo{local: v, typ: to, code: assertX(goExpr(v.goName), f.c.goType(to))}, true
}

// elseNarrowing is what a condition's being false proves about union-typed
// locals (decision 150): `x.is_a?(C)` false drops the members that are a C,
// `x.nil?` false drops nil, a falsy `x` leaves nil (and false), `!c` false
// is c true, and `a || b` false is both false.
func (f *fctx) elseNarrowing(n parser.Node) []narrowInfo {
	n = f.classEqqAsIsA(n)
	localOf := func(r parser.Node) *local {
		if lv, ok := r.(*parser.LocalVariableReadNode); ok {
			return f.narrowLocal(lv.Name) // also one assigned in an earlier branch or loop body, as readLocal finds it
		}
		if w := parenWrite(r); w != nil { // `unless (x = e).nil?`: the local the test just wrote (decision 249's, in an else)
			return f.narrowLocal(w.Name)
		}
		if r == nil {
			return nil
		}
		return f.attrLocal(r)
	}
	one := func(v *local, keep func(Type) bool) []narrowInfo {
		if v == nil {
			return nil
		}
		if nw, ok := f.narrowUnion(v, keep); ok {
			return []narrowInfo{nw}
		}
		return nil
	}
	switch n := n.(type) {
	case *parser.ParenthesesNode:
		if st := soleStmt(n.Body); st != nil {
			return f.elseNarrowing(st)
		}
	case *parser.OrNode:
		left := f.elseNarrowing(n.Left)
		f.push()
		f.applyNarrow(left)
		right := f.elseNarrowing(n.Right) // from the types the left side's falsity left
		f.pop()
		return append(left, right...)
	case *parser.LocalVariableReadNode, *parser.InstanceVariableReadNode:
		return one(localOf(n), func(m Type) bool { return isNil(m) || isClass(m, "Boolean") })
	case *parser.CallNode:
		switch {
		case n.Name == "!" && n.Arguments == nil && n.Receiver != nil:
			var nw []narrowInfo
			f.probe(func() { _, nw = f.condX(n.Receiver) })
			return nw
		case n.Name == "nil?" && n.Arguments == nil:
			if v := localOf(n.Receiver); v != nil && isOpt(v.typ) && v.base == nil && !isAny(stripOpt(v.typ)) { // `return c unless c.nil?`
				return []narrowInfo{{local: v, typ: v.typ.(TOpt).Elem}}
			}
			return one(localOf(n.Receiver), func(m Type) bool { return !isNil(m) })
		case isIsA(n) && n.Name != "instance_of?":
			cls := f.classRef(n.Arguments.Arguments[0])
			if cls == nil {
				return nil
			}
			return one(localOf(n.Receiver), func(m Type) bool { mc := classOf(m); return mc == nil || !mc.isSubclassOf(cls) })
		}
	}
	return nil
}

// classEqqAsIsA reads `Array === o` on a local as `o.is_a?(Array)`, the same test for a class, which narrows o for
// the branch (decision 244).
func (f *fctx) classEqqAsIsA(n parser.Node) parser.Node {
	call, ok := n.(*parser.CallNode)
	if !ok || call.Name != "===" || call.Receiver == nil || len(callArgs(call)) != 1 || f.classRef(call.Receiver) == nil {
		return n
	}
	if _, lv := callArgs(call)[0].(*parser.LocalVariableReadNode); !lv || ownEqq(f.classRef(call.Receiver)) != nil {
		return n
	}
	return &parser.CallNode{Location: call.Location, Receiver: callArgs(call)[0], Name: "is_a?",
		Arguments: &parser.ArgumentsNode{Location: call.Location, Arguments: []parser.Node{call.Receiver}}}
}

// genCond renders a Ruby truthiness test as a Go bool expression.
// foldedIsA decides `x.is_a?(C)` on a variable from its static type: the branch it rules out is not compiled, so its impossible values never reach inference (decision 404).
func (f *fctx) foldedIsA(pred parser.Node) (value, ok bool) {
	call, isCall := pred.(*parser.CallNode)
	if !isCall || !isIsA(call) {
		return false, false
	}
	switch call.Receiver.(type) {
	case *parser.LocalVariableReadNode, *parser.InstanceVariableReadNode:
	default:
		return false, false
	}
	cls := f.classRef(call.Arguments.Arguments[0])
	if cls == nil || cls.IsModule || cls.universal || slices.Contains([]string{"TrueClass", "FalseClass", "NilClass"}, cls.RubyName) {
		return false, false
	}
	t := f.probeType(call.Receiver, nil)
	if tc, isClass := t.(TClass); isClass && !isAbstract(t) && tc.C.RubyName != "Bignum" && tc.C.isSubclassOf(cls) {
		return true, true
	}
	return false, cannotBeA(t, cls)
}

// cannotBeA: t, a concrete class or a union (or T?) of them, holds nothing that is or could be a cls, so `is_a?(cls)` is false (decision 404).
func cannotBeA(t Type, cls *Class) bool {
	if cls == nil || cls.IsModule || cls.universal || slices.Contains([]string{"TrueClass", "FalseClass", "NilClass"}, cls.RubyName) {
		return false
	}
	members := []Type{stripOpt(t)}
	if u, ok := members[0].(TUnion); ok {
		members = u.Members
	}
	classes := 0
	for _, mem := range members {
		if isNil(mem) {
			continue
		}
		mt, ok := mem.(TClass)
		if !ok || isAbstract(mt) || mt.C.RubyName == "Bignum" || mt.C.isSubclassOf(cls) || cls.isSubclassOf(mt.C) {
			return false
		}
		classes++
	}
	return classes > 0 // a bare nil may be a provisional type, an ivar's initial write before its others are seen
}

func (f *fctx) condX(n parser.Node) (ast.Expr, []narrowInfo) {
	n = f.classEqqAsIsA(n)
	switch n := n.(type) {
	case *parser.ParenthesesNode:
		if st := soleStmt(n.Body); st != nil {
			c, nw := f.condX(st)
			return &ast.ParenExpr{X: c}, nw
		}
	case *parser.AndNode:
		l, nl := f.condX(n.Left)
		var r ast.Expr
		var nr []narrowInfo
		f.push()
		f.applyNarrow(nl)
		f.applyNarrow(f.callNarrowing(n.Left)) // the left ran first: a local it called a guarded method on is not nil
		stmts := f.capture(func() { r, nr = f.condX(n.Right) })
		f.pop()
		if stmts.Len() == 0 {
			return binX(l, token.LAND, r), append(nl, nr...)
		}
		// the right side needs statements: run them only if the left holds. A local it assigns
		// lives past the Go if (the branch reads it), so it is declared at the function's top
		for _, w := range condWrites(n) {
			if info := f.localInfo(w); info != nil {
				info.hoist = true
			}
		}
		tmp := f.newTmp()
		f.define(goExpr(tmp), leaf("false"))
		f.openIf(nil, l)
		f.buf.add(stmts)
		f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{goExpr(tmp)}, Tok: token.ASSIGN, Rhs: []ast.Expr{r}})
		f.closeBlock()
		return ast.NewIdent(tmp), append(nl, nr...) // tmp holds only when both sides did
	case *parser.OrNode:
		lFalse := f.elseNarrowing(n.Left)
		l, _ := f.condX(n.Left)
		var r ast.Expr
		f.push()
		f.applyNarrow(lFalse) // `h.nil? || h.zero?`: the right runs only when the left was false
		f.applyNarrow(f.callNarrowing(n.Left))
		stmts := f.capture(func() { r, _ = f.condX(n.Right) })
		f.pop()
		if stmts.Len() == 0 {
			return binX(l, token.LOR, r), nil
		}
		for _, w := range condWrites(n) { // as for &&: `next if k.nil? || (blk = h[k]).nil?` then reads blk
			if info := f.localInfo(w); info != nil {
				info.hoist = true
			}
		}
		tmp := f.newTmp()
		f.define(goExpr(tmp), leaf("true"))
		f.openIf(nil, notCond(l))
		f.buf.add(stmts)
		f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{goExpr(tmp)}, Tok: token.ASSIGN, Rhs: []ast.Expr{r}})
		f.closeBlock()
		return ast.NewIdent(tmp), nil
	case *parser.CallNode:
		if c, nw, ok := f.genCondCall(n); ok {
			return c, nw
		}
	case *parser.LocalVariableReadNode:
		if f.requiredBlock(n) {
			return ast.NewIdent("true"), nil // `HOOKS << block if block` of a block the signature requires (decision 648)
		}
		v := f.readLocal(n)
		if isOpt(v.typ) && !isAny(v.typ.(TOpt).Elem) {
			return optTruthy(goExpr(v.goName), v.typ), []narrowInfo{{local: v, typ: v.typ.(TOpt).Elem}}
		}
		if nw, ok := f.narrowUnion(v, func(m Type) bool { return !isNil(m) }); ok {
			return f.truthy(n, expr{x: goExpr(v.goName), typ: v.typ}), []narrowInfo{nw}
		}
	case *parser.MatchPredicateNode:
		return f.condMatchPredicate(n)
	case *parser.LocalVariableWriteNode:
		// `if (x = h[k])` / `while (job = q.pop)`: assign, then test and narrow x like a read
		f.genStmt(n, tail{})
		return f.condX(&parser.LocalVariableReadNode{Name: n.Name, Depth: n.Depth, Location: n.Location})
	}
	if call, ok := n.(*parser.CallNode); ok && isIsA(call) {
		if lv, ok := call.Receiver.(*parser.LocalVariableReadNode); ok {
			return f.narrowIsA(call, f.readLocal(lv))
		}
		if v := f.attrLocal(call.Receiver); v != nil {
			return f.narrowIsA(call, v)
		}
	}
	if v := f.attrLocal(n); v != nil && v.base == nil && isOpt(v.typ) && !isAny(v.typ.(TOpt).Elem) {
		return optTruthy(goExpr(v.goName), v.typ), []narrowInfo{{local: v, typ: v.typ.(TOpt).Elem}}
	}
	if v := f.attrLocal(n); v != nil {
		if nw, ok := f.narrowUnion(v, func(m Type) bool { return !isNil(m) }); ok {
			return f.truthy(n, expr{x: goExpr(v.goName), typ: v.typ}), []narrowInfo{nw}
		}
	}
	e := f.genExpr(n, nil)
	return f.truthy(n, e), nil
}

// condWrites names the locals a condition assigns at its own level (`(w = x) && ...`), not in a block.
func condWrites(n parser.Node) []string {
	var out []string
	walkNode(n, func(x parser.Node) (bool, bool) {
		switch x := x.(type) {
		case *parser.BlockNode, *parser.LambdaNode:
			return false, false
		case *parser.LocalVariableWriteNode:
			out = append(out, x.Name)
		}
		return false, true
	})
	return out
}

// genCondCall is genCond for the calls it reads directly: block_given?
// (narrowing an optional block), !x and x.nil?.
func (f *fctx) genCondCall(n *parser.CallNode) (ast.Expr, []narrowInfo, bool) {
	if name := f.m.optionalBlockLocal(); name != "" && n.Name == "block_given?" && kernelRecv(n) && n.Arguments == nil {
		c, nw := f.condX(&parser.LocalVariableReadNode{Name: name, Location: n.Location}) // narrows the block to present
		return c, nw, true
	}
	if n.Name == "!" && n.Arguments == nil && n.Receiver != nil {
		nw := f.elseNarrowing(n.Receiver)
		c, _ := f.condX(n.Receiver)
		if nw == nil { // `if !(x = e).nil?`: x exists only now
			nw = f.elseNarrowing(n.Receiver)
		}
		if inner, ok := notOk(c); ok {
			return inner, nw, true // `!x.nil?` of an rbOpt: staticcheck's SA4013 rejects `!(!x.ok)` (decision 396)
		}
		return &ast.UnaryExpr{Op: token.NOT, X: &ast.ParenExpr{X: c}}, nw, true
	}
	if n.Name == "nil?" && n.Arguments == nil && n.Receiver != nil {
		// typed first: a receiver this does not read is generated again by the call, so emitting it here would run it twice
		switch t := f.probeType(n.Receiver, nil); {
		case isOpt(t) || isAny(t):
			e := f.genExpr(n.Receiver, nil)
			return optIsNil(e.x, e.typ), nil, true
		case f.lenient() && classOf(t) != nil && strings.HasPrefix(f.c.goType(t), "*"): // nil itself, which in an any it would not be (lenientCall)
			return isNilX(&ast.ParenExpr{X: f.genExpr(n.Receiver, nil).x}), nil, true
		case f.lenientObject(t):
			return isNilX(goCall("any", "", f.genExpr(n.Receiver, nil).x)), nil, true
		}
	}
	return nil, nil, false
}

// optTruthy tests a T? value: non-nil, and not false for a Boolean?.
func optTruthy(code ast.Expr, t Type) ast.Expr {
	if isClass(stripOpt(t), "Boolean") {
		return goCall("rbTruthyOpt", "", code)
	}
	return optNotNil(code, t)
}

func (f *fctx) truthy(n parser.Node, e expr) ast.Expr {
	switch {
	case isClass(e.typ, "Boolean"):
		// genCond's other results (rbIsA, `!= nil`, temps) are Go bool; mixing in Boolean fails go build
		return goCall("bool", "", xOf(e))
	case isOpt(e.typ):
		return optTruthy(e.x, e.typ)
	case isNil(e.typ) || isVoid(e.typ):
		if !e.lit && !noGo(e.x) && !isNilIdent(e.x) { // `puts "x" if log_it` with log_it typed nil: the call still runs (decision 334)
			f.emitExprStmt(n, e)
		}
		return leaf("false")
	case isAny(e.typ), unionFalsy(e.typ):
		return goCall("rbTruthy", "", xOf(e))
	}
	if iv, ok := n.(*parser.InstanceVariableReadNode); ok && f.scope.lookup(ivarNarrowKey(iv.Name)) != nil {
		return leaf("true") // narrowed (decision 148): the check is the program's, not a mistake
	}
	if lv, ok := n.(*parser.LocalVariableReadNode); ok && lv.Name == lastLineLocal {
		return leaf("true") // `~ /re/`'s own check of $_ (decision 446), not the program's
	}
	if f.lenient() {
		// a gem's object may hold nil its type does not say (Homebrew's `if (inheritance = @sandbox_inheritance)`, an IO
		// attr_writer's ivar never set): tested at run time, where Go can compare it to nil (decision 257)
		if c, ok := e.typ.(TClass); ok && (c.C.isStruct() && c.C.metaOf == nil && !c.C.universal && !c.C.byValue || strings.HasPrefix(f.c.goType(e.typ), "*")) {
			return &ast.BinaryExpr{X: &ast.ParenExpr{X: xOf(e)}, Op: token.NEQ, Y: leaf("nil")}
		}
	}
	f.warn(n, "condition of type %s is always true", e.typ)
	// value types (Integer, String) can't be compared to nil; keep the evaluation and the local's use
	f.discardStmt(nodeOf(e))
	return leaf("true")
}

// notCode is Go's negation of the bool expression c: `!(x)` for x, and x for `!(x)`, since staticcheck's SA4013 rejects
// `!(!(x))` (an until's, or `while !done`'s, break test).
func notCode(c ast.Expr) ast.Expr {
	if inner, ok := notParen(c); ok {
		return inner
	}
	return &ast.UnaryExpr{Op: token.NOT, X: &ast.ParenExpr{X: c}}
}

// notParen is x for c of the form !(x).
func notParen(c ast.Expr) (ast.Expr, bool) {
	if u, ok := c.(*ast.UnaryExpr); ok && u.Op == token.NOT {
		if p, ok := u.X.(*ast.ParenExpr); ok {
			return p.X, true
		}
	}
	return nil, false
}

// notOk is x.ok for c of the form !x.ok, x printed without a space or a logical operator, so dropping the ! needs no parentheses.
func notOk(c ast.Expr) (ast.Expr, bool) {
	if u, ok := c.(*ast.UnaryExpr); ok && u.Op == token.NOT {
		if s, ok := u.X.(*ast.SelectorExpr); ok && s.Sel.Name == "ok" && plainOperand(s.X) {
			return s, true
		}
	}
	return nil, false
}

// plainOperand reports whether x prints with no space, &, | or !.
func plainOperand(x ast.Expr) bool {
	switch x := x.(type) {
	case *ast.Ident:
		return !strings.ContainsAny(x.Name, " &|!")
	case *ast.BasicLit:
		return !strings.ContainsAny(x.Value, " &|!")
	case *ast.SelectorExpr:
		return plainOperand(x.X)
	case *ast.StarExpr:
		return plainOperand(x.X)
	case *ast.ParenExpr:
		return plainOperand(x.X)
	case *ast.UnaryExpr:
		return x.Op != token.NOT && x.Op != token.AND && plainOperand(x.X)
	case *ast.IndexExpr:
		return plainOperand(x.X) && plainOperand(x.Index)
	case *ast.TypeAssertExpr:
		return x.Type != nil && plainOperand(x.X) && plainOperand(x.Type)
	case *ast.ArrayType:
		return (x.Len == nil || plainOperand(x.Len)) && plainOperand(x.Elt)
	case *ast.CallExpr:
		return len(x.Args) <= 1 && plainOperand(x.Fun) && (len(x.Args) == 0 || plainOperand(x.Args[0]))
	}
	return false
}

// quoted reports whether x holds a string or rune literal.
func quoted(x ast.Expr) bool {
	switch x := x.(type) {
	case nil:
		return false
	case *ast.BasicLit:
		return x.Kind == token.STRING || x.Kind == token.CHAR
	case *ast.Ident:
		return strings.ContainsAny(x.Name, "\"`'")
	case *ast.SelectorExpr:
		return quoted(x.X)
	case *ast.StarExpr:
		return quoted(x.X)
	case *ast.ParenExpr:
		return quoted(x.X)
	case *ast.UnaryExpr:
		return quoted(x.X)
	case *ast.BinaryExpr:
		return quoted(x.X) || quoted(x.Y)
	case *ast.IndexExpr:
		return quoted(x.X) || quoted(x.Index)
	case *ast.TypeAssertExpr:
		return quoted(x.X) || quoted(x.Type)
	case *ast.CallExpr:
		return quoted(x.Fun) || slices.ContainsFunc(x.Args, quoted)
	}
	return strings.ContainsAny(goRender(x), "\"`'") // func literals and types: no tree walk here, as a closure's node is no go/ast type
}

// balancedParens reports whether s never closes more parentheses than it opened, and closes them all (string
// literals aside: a generated condition's quotes hold Ruby names, not parentheses that would unbalance it).
func balancedParens(s string) bool {
	depth := 0
	inStr := false
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case inStr && c == '\\':
			i++
		case c == '"':
			inStr = !inStr
		case inStr:
		case c == '(':
			depth++
		case c == ')':
			depth--
			if depth < 0 {
				return false
			}
		}
	}
	return depth == 0 && !inStr
}

// elseIfChain is body, an elsif's code at indent, dedented one level when it is only an if chain; ok is false when other statements come with it.
func elseIfChain(body string, indent int) (string, bool) {
	tabs := strings.Repeat("\t", indent)
	lines := strings.Split(strings.TrimSuffix(body, "\n"), "\n")
	if !strings.HasPrefix(lines[0], tabs+"if ") {
		return "", false
	}
	for i, ln := range lines {
		if strings.HasPrefix(ln, "\t") {
			lines[i] = ln[1:]
		}
		if i > 0 && strings.HasPrefix(ln, tabs) && !strings.HasPrefix(ln, tabs+"\t") && (!strings.HasPrefix(ln, tabs+"}") || strings.HasPrefix(ln, tabs+"} else")) {
			return "", false
		}
	}
	return strings.TrimLeft(strings.Join(lines, "\n"), "\t"), true
}

// notCond negates a Go condition, unwrapping one that is already `!(...)` (staticcheck SA4013).
func notCond(c ast.Expr) ast.Expr {
	if inner, ok := notParen(c); ok && !quoted(inner) { // a literal could hold a paren
		return inner
	}
	return &ast.UnaryExpr{Op: token.NOT, X: &ast.ParenExpr{X: c}}
}

// narrowLocal: a write in a branch drops a hoisted local's view from scope.vars, and a guard after it must still find it (decision 357).
func (f *fctx) narrowLocal(name string) *local {
	if v := f.scope.lookup(name); v != nil {
		return v
	}
	return f.sameScopeLocal(name)
}

// elseIf hangs body's leading if on the open if as } else if, its blocks and segments moved over whole.
func (f *fctx) elseIf(body *stmtList) {
	it := body.items[0]
	f.buf = f.buf.pushSeg(segElseIf, it.node, f.indent)
	f.buf.add(it.body)
	for _, sg := range it.segsOf() {
		f.buf = f.buf.pushSeg(sg.kind, sg.node, f.indent)
		if sg.body != nil {
			f.buf.add(sg.body)
		}
	}
	f.buf.add(&stmtList{items: body.items[1:]})
}

// requiredBlock reports a read of the method's own block that its signature says is always given.
func (f *fctx) requiredBlock(n parser.Node) bool {
	return f.isBlockParam(n) && f.m.Block != nil && !f.m.Block.Optional && !f.m.Iterator
}
