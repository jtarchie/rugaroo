package compiler

import (
	"go/ast"
	"go/token"
	"slices"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// ---- literals

// genSplatArray is a literal with `*xs` among its elements: the elements
// appended in order, each splatted Array's spread in its place.
func (f *fctx) genSplatArray(n *parser.ArrayNode, elemT, hint Type) expr {
	parts := make([]expr, len(n.Elements))
	var ts []Type
	for i, el := range n.Elements {
		mark := f.buf.Len()
		if sp, ok := el.(*parser.SplatNode); ok {
			var want Type
			if hint != nil {
				want = TClass{C: f.c.classes["Array"], Args: []Type{hint}}
			}
			parts[i] = f.genExpr(sp.Expression, want)
			ac, ok := parts[i].typ.(TClass)
			if !ok || ac.C.RubyName != "Array" {
				parts[i] = f.splatToArray(el, sp, parts[i])
				ac = parts[i].typ.(TClass)
			}
			ts = append(ts, ac.Args[0])
		} else {
			parts[i] = f.genOperand(el, hint)
			ts = append(ts, parts[i].typ)
		}
		f.pinExprs(mark, parts[:i])
	}
	if elemT == nil {
		elemT = joinOrAny(ts)
	}
	at := TClass{C: f.c.classes["Array"], Args: []Type{elemT}}
	out := f.newTmp()
	f.emitStmt(&ast.AssignStmt{Lhs: []ast.Expr{goExpr(out)}, Tok: token.DEFINE, Rhs: []ast.Expr{&ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: &ast.IndexExpr{X: ast.NewIdent("Array"), Index: f.c.goTypeX(elemT)}, Elts: []ast.Expr{}}}}})
	for i, el := range n.Elements {
		if _, ok := el.(*parser.SplatNode); ok {
			if pt := parts[i].typ.(TClass).Args[0]; f.c.goType(pt) != f.c.goType(elemT) && !isAny(pt) {
				// `[f, parent, *siblings]`: Formula elements into an Array[Formula?] convert one by one, as a lone element would
				x := f.newTmp()
				f.emitStmt(&ast.RangeStmt{Key: leaf("_"), Value: goExpr(x), Tok: token.DEFINE, X: selX(&ast.ParenExpr{X: xOf(parts[i])}, "s"), Body: &ast.BlockStmt{}})
				f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{selX(goExpr(out), "s")}, Tok: token.ASSIGN, Rhs: []ast.Expr{goCall("append", "", selX(goExpr(out), "s"), f.coerce(el, expr{x: goExpr(x), typ: pt}, elemT))}})
				f.closeBlock()
				continue
			}
			f.emitStmt(&ast.AssignStmt{Lhs: []ast.Expr{selX(goExpr(out), "s")}, Tok: token.ASSIGN, Rhs: []ast.Expr{spreadCall(leaf("append"), selX(goExpr(out), "s"), selX(&ast.ParenExpr{X: f.coerce(el, parts[i], at)}, "s"))}})
			continue
		}
		f.emitStmt(&ast.AssignStmt{Lhs: []ast.Expr{selX(goExpr(out), "s")}, Tok: token.ASSIGN, Rhs: []ast.Expr{goCall("append", "", selX(goExpr(out), "s"), f.coerce(el, parts[i], elemT))}})
	}
	return expr{x: goExpr(out), typ: at}
}

// splatToArray is `*x` of a non-Array inside an Array literal (decision 241): Ruby spreads x.to_a when x answers
// to_a (a tuple, MatchData, Hash, Range), nothing for nil, and x itself otherwise (`[*"a"]` is `["a"]`).
func (f *fctx) splatToArray(el parser.Node, sp *parser.SplatNode, e expr) expr {
	if isAny(e.typ) { // `tags = [*tags]` of an untyped tags: spread as MRI would at run time
		return expr{x: &ast.ParenExpr{X: &ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: &ast.IndexExpr{X: ast.NewIdent("Array"), Index: leaf("any")}, Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("s"), Value: goCall("rbSplatObj", "", xOf(e))}}}}}, typ: TClass{C: f.c.classes["Array"], Args: []Type{TAny{}}}}
	}
	spread := func(v expr) expr {
		if c, ok := v.typ.(TClass); ok && f.c.isDelegator(c.C) { // its object's to_a, at run time (Homebrew's LazyObject)
			return expr{x: &ast.ParenExpr{X: &ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: &ast.IndexExpr{X: ast.NewIdent("Array"), Index: leaf("any")}, Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("s"), Value: goCall("rbSplatObj", "", f.coerce(sp, v, TAny{}))}}}}}, typ: TClass{C: f.c.classes["Array"], Args: []Type{TAny{}}}}
		}
		if c, ok := v.typ.(TClass); ok && c.C.lookup("to_a") == nil {
			return expr{x: &ast.ParenExpr{X: &ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: &ast.IndexExpr{X: ast.NewIdent("Array"), Index: f.c.goTypeX(v.typ)}, Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("s"), Value: &ast.CompositeLit{Type: &ast.ArrayType{Elt: f.c.goTypeX(v.typ)}, Elts: []ast.Expr{xOf(v)}}}}}}}, typ: TClass{C: f.c.classes["Array"], Args: []Type{v.typ}}}
		}
		a := f.genMethodCall(el, v, "to_a", nil, nil)
		if !isClass(a.typ, "Array") && f.lenient() && !isVoid(a.typ) { // a gem to_a that answers an Array or a tuple (a union): spread at run time
			return expr{x: &ast.ParenExpr{X: &ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: &ast.IndexExpr{X: ast.NewIdent("Array"), Index: leaf("any")}, Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("s"), Value: goCall("rbSplatAny", "", f.coerce(sp, a, TAny{}))}}}}}, typ: TClass{C: f.c.classes["Array"], Args: []Type{TAny{}}}}
		}
		if !isClass(a.typ, "Array") {
			f.errorf(el, "*%s inside an array literal: %s#to_a is %s, not an Array", f.f.text(sp.Expression.GetLocation()), v.typ, a.typ)
		}
		return a
	}
	if u, ok := e.typ.(TUnion); ok { // a type switch: each member spreads as itself would, nil as nothing
		member := func(m Type, code string) expr {
			if isClass(m, "Array") {
				return expr{x: goExpr(code), typ: m}
			}
			return spread(expr{x: goExpr(code), typ: m})
		}
		var et Type
		for _, m := range u.Members {
			if isNil(m) {
				continue
			}
			var a expr
			f.probe(func() { a = member(m, "x") })
			if et == nil {
				et = a.typ.(TClass).Args[0]
			} else {
				et = joinUnion(et, a.typ.(TClass).Args[0])
			}
		}
		at := TClass{C: f.c.classes["Array"], Args: []Type{et}}
		out, sw := f.newTmp(), f.newTmp()
		f.emitStmt(&ast.AssignStmt{Lhs: []ast.Expr{goExpr(out)}, Tok: token.DEFINE, Rhs: []ast.Expr{&ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: &ast.IndexExpr{X: ast.NewIdent("Array"), Index: f.c.goTypeX(et)}, Elts: []ast.Expr{}}}}})
		f.openTypeSwitch(sw, nodeOf(e))
		seen := map[string]bool{}
		for _, m := range u.Members {
			if isNil(m) || seen[f.c.goType(m)] {
				continue
			}
			seen[f.c.goType(m)] = true
			f.caseClause(goIdentOr(f.c.goType(m)))
			f.indent++
			a := member(m, sw)
			f.emitStmt(&ast.AssignStmt{Lhs: []ast.Expr{selX(goExpr(out), "s")}, Tok: token.ASSIGN, Rhs: []ast.Expr{spreadCall(leaf("append"), selX(goExpr(out), "s"), selX(&ast.ParenExpr{X: f.coerce(el, a, at)}, "s"))}})
			f.indent--
		}
		if slices.ContainsFunc(u.Members, isNil) {
			f.caseClause(leaf("nil")) // nil spreads as nothing
		}
		f.unionMiss(sw, u)
		f.closeBlock()
		return expr{x: goExpr(out), typ: at}
	}
	o, ok := e.typ.(TOpt)
	if !ok {
		return spread(e)
	}
	rt := f.newTmp()
	inner := withDeref(goExpr(rt), o, expr{typ: o.Elem})
	var probe expr
	f.probe(func() { probe = spread(inner) })
	out := f.newTmp()
	f.emitStmt(&ast.AssignStmt{Lhs: []ast.Expr{goExpr(out)}, Tok: token.DEFINE, Rhs: []ast.Expr{&ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: &ast.IndexExpr{X: ast.NewIdent("Array"), Index: f.c.goTypeX(probe.typ.(TClass).Args[0])}, Elts: []ast.Expr{}}}}})
	f.openIf(&ast.AssignStmt{Lhs: []ast.Expr{goIdentOr(rt)}, Tok: token.DEFINE, Rhs: []ast.Expr{headInit(e.x)}}, optNotNil(goExpr(rt), o))
	f.indent++
	f.assignTo(goExpr(out), xOf(spread(inner)))
	f.indent--
	f.closeBlock()
	return expr{x: goExpr(out), typ: probe.typ}
}

func (f *fctx) genArray(n *parser.ArrayNode, expected Type) expr { //nolint:cyclop // one step per case
	// A literal is never nil, so an expected T? means T.
	expected = stripOpt(expected)
	if u, ok := expected.(TUnion); ok { // the member an Array literal can be: a tuple of its length, else an Array (decision 150)
		expected = f.literalMember(u, func(m Type) { f.genArray(n, m) }, func(m Type) bool { t, ok := m.(TTuple); return ok && len(t.Elems) == len(n.Elements) }, func(m Type) bool { return isClass(m, "Array") })
	}
	if tt, ok := expected.(TTuple); ok && len(tt.Elems) == len(n.Elements) {
		codes := make([]ast.Expr, len(n.Elements))
		for i, el := range n.Elements {
			mark := f.buf.Len()
			e := f.genOperand(el, tt.Elems[i])
			f.pinBeforeX(mark, codes[:i])
			codes[i] = f.coerce(el, e, tt.Elems[i])
		}
		return expr{x: &ast.CompositeLit{Type: f.c.goTypeX(tt), Elts: codes}, typ: tt}
	}
	var elemT Type
	if ec, ok := expected.(TClass); ok && ec.C.Name == "Array" {
		elemT = ec.Args[0]
	}
	hint := elemT
	if isAny(expected) {
		hint = TAny{} // a nested literal is untyped-expected too: an Array, not a tuple
		if (f.lenient() || f.looseLit) && len(n.Elements) > 0 {
			// a gem's literal into an untyped slot holds anything later (kramdown's `%w[template]` option default, which
			// its validator map!s to Symbols): Array[untyped], which rbConv still hands a typed reader (decision 330)
			elemT = TAny{}
		}
	}
	if elemT == nil && expected == nil && f.lenient() && nilSlotLiteral(n) {
		// a gem's `[[], [], [], nil]`: a nil beside Array literals is a slot filled later, with another class than its
		// neighbours' (rubocop's Team#investigate_fragment: `data[3] = corrector`), so the literal is an Array of
		// untyped, not of the Arrays it starts with (decision 444)
		elemT, hint = TAny{}, TAny{}
	}
	if slices.ContainsFunc(n.Elements, isSplat) {
		return f.genSplatArray(n, elemT, hint)
	}
	elems := make([]expr, len(n.Elements))
	for i, el := range n.Elements {
		mark := f.buf.Len()
		elems[i] = f.genOperand(el, hint)
		f.pinExprs(mark, elems[:i])
	}
	if elemT == nil && f.c.unknownNow() && slices.ContainsFunc(elems, func(e expr) bool { return isUnknown(e.typ) }) {
		// an element no round has typed yet: the literal's elements are not known yet either. Joined, it would drop
		// out (not-known-yet joins to whatever the other is, right for a slot over rounds and wrong for one literal's
		// elements): prism's `builder.integer([node.value, srange(node.location)])` typed the token
		// `Array[Range?]` in round 1, the state only goes up, and the Integer was converted to a Range at run time
		elemT = TAny{Unknown: true}
	}
	if elemT == nil {
		elemT = inferElemType(elems)
		// [Integer, String] with nothing expected is a tuple (a sort key, a
		// multiple-return); anywhere untyped is expected it is an Array.
		if f.c.pairRows && expected == nil && !isAny(elemT) {
			if t, ok := f.tupleLiteral(n, elems); ok {
				return t
			}
		}
		if isAny(elemT) && expected == nil && len(elems) > 0 {
			if t, ok := f.sharedLiteral(n, elems); ok { // something changes it as an Array (decision 656)
				elemT = t
			} else if t, ok := f.tupleLiteral(n, elems); ok {
				return t
			}
		}
	}
	codes := make([]ast.Expr, len(elems))
	for i, e := range elems {
		codes[i] = f.coerce(n.Elements[i], e, elemT)
	}
	t := TClass{C: f.c.classes["Array"], Args: []Type{elemT}}
	return expr{x: &ast.ParenExpr{X: arrayLit(f.c.goType(elemT), codes)}, typ: t}
}

// genOperand is genExpr for one of several operands. A call that only answers nil has no Go value and runs as a
// statement: here, before the caller pins, and not when the value is converted, which would put it ahead of the
// operands to its left (decision 98).
func (f *fctx) genOperand(n parser.Node, want Type) expr {
	e := f.genExpr(n, want)
	if _, call := e.x.(*ast.CallExpr); call && isNil(e.typ) && !e.noreturn && !e.done {
		return f.voidAsNil(e)
	}
	return e
}

// pinBeforeX keeps Ruby's left-to-right evaluation when generating an
// operand emitted statements (a hoisted temporary, `x&.y`) after earlier
// operands were generated as plain Go expressions: those earlier codes
// are evaluated into temporaries placed before the new statements.
// Constants need no pinning.
func (f *fctx) pinBeforeX(mark int, xs []ast.Expr) {
	if !f.emittedSince(mark) {
		return
	}
	f.insertAt(mark, func() {
		for i, x := range xs {
			if c := x; pinnableX(c) {
				t := f.newTmp()
				f.define(goExpr(t), c)
				xs[i] = &ast.Ident{Name: t}
			}
		}
	})
}

// pinExprs is pinBefore for operands not yet coerced.
func (f *fctx) pinExprs(mark int, es []expr) {
	if !f.emittedSince(mark) {
		return
	}
	f.insertAt(mark, func() {
		for i, e := range es {
			if !e.lit && !isVoid(e.typ) && pinnableX(e.x) {
				t := f.newTmp()
				f.define(goExpr(t), nodeOf(e))
				es[i].x, es[i].view = ast.NewIdent(t), nil
			}
		}
	})
}

// emittedSince reports whether statements (not just //line directives)
// were written to the buffer after mark.
func (f *fctx) emittedSince(mark int) bool { return f.buf.emittedSince(mark) }

// insertAt runs gen with its output placed at mark instead of the end.
func (f *fctx) insertAt(mark int, gen func()) {
	saved := f.buf
	f.buf = &stmtList{}
	gen()
	saved.insert(mark, f.buf)
	f.buf = saved
}

// inferElemType picks the element type of an unannotated array literal.
// Ruby's `[]` is untyped; so is ours.
// unknownIfAny is t, or not-known-yet when a round has not typed one of the literal's parts ts yet: joined, that part
// would drop out of the literal's type (genArray).
func (f *fctx) unknownIfAny(t Type, ts []Type) Type {
	if f.c.unknownNow() && slices.ContainsFunc(ts, isUnknown) {
		return TAny{Unknown: true}
	}
	return t
}

func inferElemType(elems []expr) Type {
	ts := make([]Type, len(elems))
	for i, e := range elems {
		ts[i] = e.typ
	}
	return joinOrAny(ts)
}

func (f *fctx) genHash(n parser.Node, elements []parser.Node, expected Type) expr {
	if u, ok := stripOpt(expected).(TUnion); ok { // a Hash literal is the union's Hash member it compiles to (decision 150)
		expected = f.literalMember(u, func(m Type) { f.genHash(n, elements, m) }, func(m Type) bool { return isClass(m, "Hash") })
	}
	var kT, vT Type
	if ec, ok := stripOpt(expected).(TClass); ok && ec.C.RubyName == "Hash" {
		kT, vT = ec.Args[0], ec.Args[1]
	} else if f.looseLit {
		kT, vT = TAny{}, TAny{}
	}
	type kv struct {
		k, v  expr
		splat parser.Node // `**h`: v is the Hash merged in
	}
	pairs := make([]kv, 0, len(elements))
	// Ruby runs the pairs left to right: when a later key or value emitted statements, the earlier ones (generated as
	// plain Go expressions) are pinned into temporaries first (decision 98), so they are tracked as a flat list.
	var done []expr
	late := false // a mutable String key: MRI copies it when the literal is built, after every later pair ran (decision 543, S4)
	ks, vs := make([]Type, 0, len(elements)), make([]Type, 0, len(elements))
	for _, el := range elements {
		if sp, ok := el.(*parser.AssocSplatNode); ok {
			var want Type
			if kT != nil {
				want = TClass{C: f.c.classes["Hash"], Args: []Type{kT, vT}}
			}
			mark := f.buf.Len()
			h := f.genExpr(sp.Value, want)
			f.pinExprs(mark, done)
			if f.lenient() && isAny(h.typ) { // a gem's `new(**formula_hash)` of an untyped Hash: converted where it lands (decision 249)
				anyHash := TClass{C: f.c.classes["Hash"], Args: []Type{TAny{}, TAny{}}}
				h = withNode(f.coerce(sp, h, anyHash), anyHash)
			}
			if ot, isO := h.typ.(TOpt); isO && f.lenient() && isClass(ot.Elem, "Hash") { // `**nil` passes no keywords
				tmp := f.newTmp()
				f.define(goExpr(tmp), nodeOf(h))
				typ := f.c.goType(ot.Elem)
				h = withNode(callOf(lineLit("() "+typ, ifThen(nil, optNotNil(goExpr(tmp), ot), retX(derefOpt(goExpr(tmp), ot))), retX(emptyLit(typ)))), ot.Elem)
			}
			ht, ok := h.typ.(TClass)
			if in, sub := containerInst(ht); ok && sub && in.C.RubyName == "Hash" { // `**my_hash` of a `class MyH < Hash`
				h, ht = expr{x: embeddedSuper(ht.C, h.x), typ: in}, in
			}
			if !ok || ht.C.RubyName != "Hash" {
				f.errorf(sp, "**%s must be a Hash, not %s", f.f.text(sp.Value.GetLocation()), h.typ)
			}
			ks, vs = append(ks, ht.Args[0]), append(vs, ht.Args[1])
			pairs = append(pairs, kv{v: h, splat: sp})
			done = append(done, h)
			continue
		}
		a, ok := el.(*parser.AssocNode)
		if !ok {
			f.c.unsupported(f.f, el)
		}
		mark := f.buf.Len()
		k := f.strLateKey(f.genExpr(a.Key, kT), a.Key, &late)
		f.pinExprs(mark, done)
		done = append(done, k)
		mark = f.buf.Len()
		v := f.strLatePin(f.genOperand(a.Value, vT), a.Value, late)
		f.pinExprs(mark, done)
		done = append(done, v)
		ks, vs = append(ks, f.strSnap(k).typ), append(vs, v.typ)
		pairs = append(pairs, kv{k: k, v: v})
	}
	for i, d := 0, 0; i < len(pairs); i++ { // the pinned codes
		if pairs[i].splat != nil {
			pairs[i].v, d = done[d], d+1
		} else {
			pairs[i].k, pairs[i].v, d = done[d], done[d+1], d+2
		}
	}
	if kT == nil {
		kT, vT = joinOrAny(ks), joinOrAny(vs)
		kT, vT = f.unknownIfAny(kT, ks), f.unknownIfAny(vT, vs)  // as genArray's
		if isAny(expected) && f.lenient() && len(elements) > 0 { // a gem's options bag into an untyped slot (kramdown's `opts = {indent: 0}`), as genArray's (decision 330)
			vT = TAny{}
		}
	}
	targs := "[" + f.c.goType(kT) + ", " + f.c.goType(vT) + "]"
	// Hash's methods are free funcs (decision 86): the last pair's call is outermost.
	code := ast.Expr(goCall("NewHash", targs))
	for _, p := range pairs {
		if p.splat != nil {
			code = callOf(id("rbHashSplat"), code, f.coerce(p.splat, p.v, TClass{C: f.c.classes["Hash"], Args: []Type{kT, vT}}))
			continue
		}
		code = goCall("Hash___Set", targs, code, f.coerce(n, f.strSnap(p.k), kT), f.coerce(n, p.v, vT))
	}
	return expr{x: code, typ: TClass{C: f.c.classes["Hash"], Args: []Type{kT, vT}}}
}

// joinOrAny is the element type of an unannotated literal: the join of its
// parts, or untyped when they have none in common (Ruby's literals are
// heterogeneous; RBS would say `untyped` too).
func joinOrAny(ts []Type) Type {
	var out Type
	for _, t := range ts {
		if out == nil {
			out = t
			continue
		}
		j, ok := join(out, t)
		if !ok || isUnion(j) && !isUnion(out) && !isUnion(t) { // ponytail: a mixed literal stays a tuple or untyped; Array[A | B] needs decision 13's fall-back-to-untyped when the typed program fails
			return TAny{}
		}
		out = j
	}
	if out == nil || isNil(out) || isVoid(out) {
		return TAny{}
	}
	return out
}

// arrayLit is a Go *Array literal of elems; Array is a struct holding its slice (decision 96).
func arrayLit(elemGo string, elems []ast.Expr) ast.Expr {
	if len(elems) == 0 {
		return &ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: &ast.IndexExpr{X: ast.NewIdent("Array"), Index: goExpr(elemGo)}, Elts: []ast.Expr{}}}
	}
	return &ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: &ast.IndexExpr{X: ast.NewIdent("Array"), Index: goExpr(elemGo)}, Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("s"), Value: &ast.CompositeLit{Type: &ast.ArrayType{Elt: goExpr(elemGo)}, Elts: elems}}}}}
}

// namesLit is an Array[String] or Array[Symbol] (elem) literal of names.
func namesLit(elem string, names []string) ast.Expr {
	elems := make([]ast.Expr, len(names))
	for i, n := range names {
		elems[i] = strLit(n)
		if elem == "Symbol" {
			elems[i] = callOf(id("Symbol"), elems[i])
		}
	}
	return arrayLit(elem, elems)
}

// nilSlotLiteral is an Array literal of two or more elements, at least one a literal nil and every other one an
// Array literal: a record of accumulators with slots to fill.
func nilSlotLiteral(n *parser.ArrayNode) bool {
	nils, arrays := 0, 0
	for _, el := range n.Elements {
		switch el.(type) {
		case *parser.NilNode:
			nils++
		case *parser.ArrayNode:
			arrays++
		default:
			return false
		}
	}
	return nils > 0 && arrays > 0
}
