package compiler

import (
	"go/ast"
	"go/token"
	"slices"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// truthyQuiet is a value's Ruby truthiness as Go, or "" when it is always true.
func (f *fctx) truthyQuiet(e expr) ast.Expr {
	switch {
	case isClass(e.typ, "Boolean"):
		return goCall("bool", "", xOf(e))
	case isOpt(e.typ):
		return optTruthy(e.x, e.typ)
	case isAny(e.typ), unionFalsy(e.typ):
		return goCall("rbTruthy", "", xOf(e))
	}
	return nil
}

// unionFalsy reports a union that may hold nil or false, so that only the
// run time knows its truthiness.
func unionFalsy(t Type) bool {
	u, ok := t.(TUnion)
	return ok && slices.ContainsFunc(u.Members, func(m Type) bool { return isNil(m) || isClass(m, "Boolean") })
}

// branchFit is, for branches whose types do not join, the first of them
// every branch compiles to when it is the expected type (a literal types
// itself from what is expected); none, and the join's error stands.
func (f *fctx) branchFit(types []Type, gen func(t tail), joinErr *compileError) Type {
	for _, cand := range types {
		if isVoid(cand) {
			continue
		}
		var err *compileError
		f.probe(func() { err = f.try(func() { gen(tail{kind: tailAssign, target: "_", typ: cand}) }) })
		if err == nil {
			return cand
		}
	}
	panic(*joinErr)
}

// lift turns a statement-shaped expression (if/case/begin) into a temp.
func (f *fctx) lift(n parser.Node, expected Type, gen func(t tail)) expr {
	var types []Type
	var lits []bool
	once := f.probing() // output is discarded here, so one pass both types the branches and declares their locals (decision 240)
	probe := tail{kind: tailAssign, target: "_", types: &types, lits: &lits, hint: expected}
	if once {
		gen(probe)
	} else {
		f.probe(func() { gen(probe) })
	}
	if f.c.round && slices.ContainsFunc(types, func(t Type) bool { return !holdsAny(t) && !isVoid(t) }) {
		// an inference round's untyped is not yet learned, as a use's is (joinUses): `@root = @root ? meld(@root, n) : n`
		// is the typed branch's, so the next round sees what it holds (decision 307)
		keep := types[:0]
		keepLits := lits[:0]
		for i, t := range types {
			if !holdsAny(t) {
				keep = append(keep, t)
				keepLits = append(keepLits, i < len(lits) && lits[i])
			}
		}
		types, lits = keep, keepLits
	}
	var typ Type
	err := catchCompileError(func() { typ = f.joinAllFrom(n, types, lits) })
	if err != nil {
		typ = f.branchFit(types, gen, err) // `c ? [2, 5] : list`: the literal takes list's Array[Integer?]
	}
	if typ == nil || isNil(typ) {
		if expected != nil && !isVoid(expected) {
			typ = expected
		} else if typ == nil {
			f.errorf(n, "cannot infer the type of this expression")
		}
	}
	if isVoid(typ) {
		if !once {
			gen(tail{})
		}
		if isNil(typ) { // every branch is nil (`if c then end`): the value is nil, not void
			return expr{x: leaf("nil"), typ: TNil{}, lit: true}
		}
		return expr{x: nil, typ: TVoid{}, stmt: true}
	}
	tmp := f.newTmp()
	f.varDecl(tmp, f.c.goType(typ), nil)
	if !once {
		gen(tail{kind: tailAssign, target: tmp, typ: typ})
	}
	return expr{x: goExpr(tmp), typ: typ}
}

func (f *fctx) joinAll(n parser.Node, types []Type) Type { return f.joinAllFrom(n, types, nil) }

// joinAllFrom is joinAll knowing which values were Array/Hash literals (lits, parallel to types; nil: unknown, each may be).
func (f *fctx) joinAllFrom(n parser.Node, types []Type, lits []bool) Type {
	var out Type
	outLit := true
	for i, t := range types {
		if isVoid(t) && !isNil(t) {
			continue
		}
		lit := lits == nil || i < len(lits) && lits[i]
		if out == nil {
			out, outLit = t, lit
			continue
		}
		f.aliasProcs(out, t)
		j, ok := join(out, t)
		if !ok && !f.lenient() { // `list.empty? ? [2, 5] : list` with list Array[untyped]: list's, not a checked copy into the literal's (decision 536)
			j, ok = untypedOver(out, t, outLit, lit)
		}
		if !ok && f.lenient() { // a gem's `dir.directory? ? dir.children : []`: the literal's untyped elements take the other's
			if k, ok2 := untypedContainerJoin(out, t, outLit, lit); ok2 {
				j, ok = k, true
			} else if f.c.openList(out) || f.c.openList(t) { // an Array[untyped] would be a copy of the list Ruby answers here (decision 658)
				j, ok = TAny{}, true
			} else if k, ok2 := untypedContainer(out, t); ok2 { // Array[Integer?] and Array[Complex]: Array[untyped], as MRI's holds both (decision 414)
				j, ok = k, true
			}
		}
		outLit = outLit && lit
		if !ok {
			f.errorf(n, "branches have incompatible types %s and %s", out, t)
		}
		out = j
	}
	return out
}

// untypedContainerJoin is a and b when they are the same container class and one's type arguments are all untyped:
// the typed one when the untyped one is a literal (aLit, bLit), which takes it; else the untyped one, whose elements may be
// any class (eigenvalue_decomposition's `imag == 0 ? Array.new(n) { @v[j][i] } : Array.new(n) { Complex(...) }`, decision 414).
func untypedContainerJoin(a, b Type, aLit, bLit bool) (Type, bool) {
	ca, ok1 := a.(TClass)
	cb, ok2 := b.(TClass)
	if !ok1 || !ok2 || ca.C != cb.C || len(ca.Args) == 0 || len(ca.Args) != len(cb.Args) {
		return nil, false
	}
	switch { // the typed one, unless it is no more typed (brew's `cond ? [x.soname, x.needed] : [nil, []]`, Array[Array?])
	case allAny(cb.Args) && !bLit:
		return b, true
	case allAny(ca.Args) && !aLit:
		return a, true
	case allAny(cb.Args):
		if slices.ContainsFunc(ca.Args, holdsAny) {
			return b, true
		}
		return a, true
	case allAny(ca.Args):
		if slices.ContainsFunc(cb.Args, holdsAny) {
			return a, true
		}
		return b, true
	}
	return nil, false
}

// untypedOver: a non-literal container of untyped elements beats its typed twin, whose checked copy would raise where MRI runs (decisions 414, 536).
func untypedOver(a, b Type, aLit, bLit bool) (Type, bool) {
	ca, ok1 := a.(TClass)
	cb, ok2 := b.(TClass)
	if !ok1 || !ok2 || ca.C != cb.C || len(ca.Args) == 0 || len(ca.Args) != len(cb.Args) {
		return nil, false
	}
	switch {
	case !bLit && coversUntyped(cb.Args, ca.Args):
		return b, true
	case !aLit && coversUntyped(ca.Args, cb.Args):
		return a, true
	}
	return nil, false
}

// coversUntyped: Hash[Symbol, untyped] over Hash[Symbol, Integer], each part untyped or the same, one strictly wider.
func coversUntyped(xs, ys []Type) bool {
	wider := false
	for i, x := range xs {
		switch {
		case isAny(x):
			wider = wider || !isAny(ys[i])
		case !typeEq(x, ys[i]):
			return false
		}
	}
	return wider
}

func allAny(ts []Type) bool { return !slices.ContainsFunc(ts, func(t Type) bool { return !isAny(t) }) }

// untypedContainer is the Array or Hash of untyped that holds a's and b's elements, when both are one of those classes.
func untypedContainer(a, b Type) (Type, bool) {
	ca, ok1 := a.(TClass)
	cb, ok2 := b.(TClass)
	if !ok1 || !ok2 || ca.C != cb.C || ca.C.RubyName != "Array" && ca.C.RubyName != "Hash" || len(ca.Args) != len(cb.Args) {
		return nil, false
	}
	args := make([]Type, len(ca.Args))
	for i := range args {
		args[i] = TAny{}
	}
	return TClass{C: ca.C, Args: args}, true
}

// ---- operators, and/or

func (f *fctx) genOp(n parser.Node, left expr, op string, right parser.Node) expr {
	e := f.genMethodCall(n, left, op, []parser.Node{right}, nil)
	if op != "<<" && f.c.strLooseOn && isOpWrite(n) { // `h[k] += x` is a new String, which may be a mutable one held untyped (decision 619)
		var done bool
		if e, done = f.looseStr(n, e); !done && isAny(e.typ) && f.looseOn() && !f.lenient() { // its receiver came from where the walk does not follow (`t.name += x` on a Struct)
			e.x = goCall("rbStrShare", "", xOf(e))
		}
	}
	return e
}

func (f *fctx) genOr(n *parser.OrNode) expr {
	l := f.genExpr(n.Left, nil)
	if isNil(l.typ) { // `nil || x` is x
		f.valueOf(l)
		return f.genExpr(n.Right, nil)
	}
	if u, ok := l.typ.(TUnion); ok {
		return f.genUnionOr(n, l, u)
	}
	lElem := stripOpt(l.typ)
	r, once := f.genOperandOnce(func() expr { return f.orRight(n, lElem) })
	boolL := isClass(l.typ, "Boolean")
	if boolL && isClass(r.e.typ, "Boolean") {
		rc, stmts := r.e, r.stmts
		if !once {
			stmts = f.capture(func() { rc = f.genRight(n.Left, n.Right, l.typ) })
		}
		if stmts.Len() == 0 {
			return expr{x: &ast.ParenExpr{X: &ast.BinaryExpr{X: xOf(l), Op: token.LOR, Y: xOf(rc)}}, typ: l.typ, lit: l.lit && rc.lit} // `true || false` is still an untyped Go constant
		}
		tmp := f.newTmp()
		f.define(goExpr(tmp), f.materialize(l))
		f.openIf(nil, &ast.UnaryExpr{Op: token.NOT, X: goExpr(tmp)})
		f.buf.add(stmts)
		f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{goExpr(tmp)}, Tok: token.ASSIGN, Rhs: []ast.Expr{xOf(rc)}})
		f.closeBlock()
		return expr{x: goExpr(tmp), typ: l.typ}
	}
	untyped := isAny(lElem)
	if iv, ok := n.Left.(*parser.InstanceVariableReadNode); ok && !isOpt(l.typ) && f.scope.lookup(ivarNarrowKey(iv.Name)) != nil {
		return l // narrowed non-nil (decision 148): MRI never runs the right side either
	}
	if !isOpt(l.typ) && !untyped && !boolL {
		if f.lenient() { // a gem's defensive `x or raise(...)`: MRI never runs the right side either (decision 172)
			return l
		}
		if f.nilRuntime() { // the program took MRI's nil semantics: a defensive default is dead code, not an error (decision 404)
			f.warn(n, "`||` on a non-nilable %s is always the left side", l.typ)
			return l
		}
		f.errorf(n, "`||` on a non-nilable %s is always the left side", l.typ)
	}
	// Ruby: the left when it is truthy, else the right; types that share
	// nothing make an untyped result.
	var typ Type
	switch {
	case r.e.noreturn: // `x || raise(...)`
		typ = lElem
	case untyped:
		typ = TAny{}
	default:
		j, ok := join(lElem, r.e.typ)
		if !ok {
			j = TAny{}
		}
		typ = j
	}
	tmp, lt := f.newTmp(), f.newTmp()
	f.varDecl(tmp, f.c.goType(typ), nil)
	switch {
	case untyped:
		f.openIf(&ast.AssignStmt{Lhs: []ast.Expr{goIdentOr(lt)}, Tok: token.DEFINE, Rhs: []ast.Expr{headInit(f.coerce(n, l, TAny{}))}}, goCall("rbTruthy", "", goExpr(lt)))
		f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{goExpr(tmp)}, Tok: token.ASSIGN, Rhs: []ast.Expr{goExpr(lt)}})
	case boolL:
		f.openIf(&ast.AssignStmt{Lhs: []ast.Expr{goIdentOr(lt)}, Tok: token.DEFINE, Rhs: []ast.Expr{headInit(f.materialize(l))}}, goIdentOr(lt))
		f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{goExpr(tmp)}, Tok: token.ASSIGN, Rhs: []ast.Expr{f.coerce(n, expr{x: goExpr(lt), typ: l.typ}, typ)}})
	default:
		f.openIf(&ast.AssignStmt{Lhs: []ast.Expr{goIdentOr(lt)}, Tok: token.DEFINE, Rhs: []ast.Expr{headInit(l.x)}}, optTruthy(goExpr(lt), l.typ))
		f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{goExpr(tmp)}, Tok: token.ASSIGN, Rhs: []ast.Expr{f.coerce(n, withDeref(goExpr(lt), l.typ, expr{typ: lElem}), typ)}})
	}
	return f.orElse(n, tmp, typ, lElem, r, once)
}

// genUnionOr is `l || r` on a union l (decision 150): l when truthy (its
// members but nil), else r, typed as their join.
func (f *fctx) genUnionOr(n *parser.OrNode, l expr, u TUnion) expr {
	if !unionFalsy(u) {
		if f.lenient() {
			return l
		}
		if f.nilRuntime() {
			f.warn(n, "`||` on %s, which is never nil or false, is always the left side", u)
			return l
		}
		f.errorf(n, "`||` on %s, which is never nil or false, is always the left side", u)
	}
	lElem := unionOf(slices.DeleteFunc(slices.Clone(u.Members), isNil)...)
	r, once := f.genOperandOnce(func() expr { return f.orRight(n, lElem) })
	typ := lElem
	if !r.e.noreturn {
		typ = joinUnion(lElem, r.e.typ)
	}
	tmp, lt := f.newTmp(), f.newTmp()
	f.varDecl(tmp, f.c.goType(typ), nil)
	f.openIf(&ast.AssignStmt{Lhs: []ast.Expr{goIdentOr(lt)}, Tok: token.DEFINE, Rhs: []ast.Expr{headInit(l.x)}}, goCall("rbTruthy", "", goExpr(lt)))
	f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{goExpr(tmp)}, Tok: token.ASSIGN, Rhs: []ast.Expr{f.coerce(n, expr{x: goExpr(lt), typ: TAny{}}, typ)}}) // a member, so the check passes
	return f.orElse(n, tmp, typ, lElem, r, once)
}

// orElse ends n's if on its left side with the right side, stored in tmp too.
func (f *fctx) orElse(n *parser.OrNode, tmp string, typ, lElem Type, r operand, once bool) expr {
	f.elseBlock()
	f.indent++
	re := f.operandAgain(r, once, func() expr { return f.orRight(n, lElem) })
	switch {
	case re.noreturn && isIdent(re.x, ""): // a jump, already a statement
	case re.noreturn:
		f.exprStmt(nodeOf(re))
	default:
		f.assignTo(goExpr(tmp), f.coerce(n, re, typ))
	}
	f.indent--
	f.closeBlock()
	return expr{x: goExpr(tmp), typ: typ}
}

// orRight is n's right side. `x || (return nil)` leaves there (rubocop-ast's static_string): the jump is its own
// statement in the branch, and the value is the left's alone.
func (f *fctx) orRight(n *parser.OrNode, expected Type) expr {
	j := n.Right
	for {
		p, ok := j.(*parser.ParenthesesNode)
		if !ok {
			break
		}
		st, ok := p.Body.(*parser.StatementsNode)
		if !ok || len(st.Body) != 1 {
			break
		}
		j = st.Body[0]
	}
	switch j.(type) {
	case *parser.ReturnNode, *parser.BreakNode, *parser.NextNode:
		saved := f.enterBlock()
		defer f.leaveBlock(saved)
		f.genStmt(j, tail{})
		return expr{x: id(""), typ: TVoid{}, stmt: true, noreturn: true}
	}
	return f.genRight(n.Left, n.Right, expected)
}

// genRight: the left of `l && r` / `l || r` always ran first, so a local it nil-guarded a call on is not nil here (decision 357).
func (f *fctx) genRight(left, right parser.Node, expected Type) expr {
	// a branch, as an if's is: `rows = check_range(i) or row = check_int(i)` (matrix's []=) declares row in it, so a
	// later read hoists row to the method, where Ruby has it (decision 412)
	saved := f.enterBlock()
	defer f.leaveBlock(saved)
	ns := f.callNarrowing(left)
	if len(ns) == 0 {
		return f.genExpr(right, expected)
	}
	f.push()
	f.applyNarrow(ns)
	e := f.genExpr(right, expected)
	f.pop()
	return e
}

func (f *fctx) genAnd(n *parser.AndNode) expr {
	l := f.genExpr(n.Left, nil)
	narrow := f.leftNarrowing(n.Left, l)
	r, once := f.genOperandOnce(func() expr {
		f.push()
		f.applyNarrow(narrow)
		e := f.genRight(n.Left, n.Right, nil)
		f.pop()
		return e
	})
	boolL := isClass(l.typ, "Boolean")
	if boolL && isClass(r.e.typ, "Boolean") {
		rc, stmts := r.e, r.stmts
		if !once || len(narrow) > 0 { // the unnarrowed generation is the one emitted
			stmts = f.capture(func() { rc = f.genRight(n.Left, n.Right, nil) })
		}
		if stmts.Len() == 0 {
			return expr{x: &ast.ParenExpr{X: &ast.BinaryExpr{X: xOf(l), Op: token.LAND, Y: xOf(rc)}}, typ: l.typ, lit: l.lit && rc.lit}
		}
		tmp := f.newTmp()
		f.define(goExpr(tmp), f.materialize(l))
		f.openIf(nil, goIdentOr(tmp))
		f.buf.add(stmts)
		f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{goExpr(tmp)}, Tok: token.ASSIGN, Rhs: []ast.Expr{xOf(rc)}})
		f.closeBlock()
		return expr{x: goExpr(tmp), typ: l.typ}
	}
	if !boolL && !isOpt(l.typ) && !isAny(l.typ) && !isNil(l.typ) && !unionFalsy(l.typ) {
		// the left is never nil or false: the value is the right
		f.discard(l)
		return f.operandAgain(r, once && len(narrow) == 0, func() expr { return f.genRight(n.Left, n.Right, nil) })
	}
	// Ruby: the left when it is falsy (nil or false), else the right.
	// A Boolean? left may be false, not just nil: it is a possible value.
	optBool := isOpt(l.typ) && isClass(stripOpt(l.typ), "Boolean")
	var typ Type = TAny{}
	if (isOpt(l.typ) || isNil(l.typ)) && !isAny(stripOpt(l.typ)) {
		lf := Type(TNil{})
		if optBool {
			lf = l.typ
		}
		if r.e.noreturn { // `s.match(re) and raise ArgumentError, msg`: the value is the left's
			typ = lf
		} else if j, ok := join(lf, r.e.typ); ok {
			typ = j
		}
	}
	unionL := isUnion(l.typ)
	if unionL { // the left's falsy members (nil, false) join the right (decision 150)
		lf := unionOf(slices.DeleteFunc(slices.Clone(l.typ.(TUnion).Members), func(m Type) bool { return !isNil(m) && !isClass(m, "Boolean") })...)
		typ = joinUnion(lf, r.e.typ)
	}
	tmp, lt := f.newTmp(), f.newTmp()
	ltX := ast.Expr(id(lt))
	f.varDecl(tmp, f.c.goType(typ), nil)
	if isNil(l.typ) { // `nil && x`: x is dead, but still compiled (like `if nil`)
		ltX = f.valueOf(l).x
		f.openIf(nil, leaf("false"))
	} else {
		f.openIf(&ast.AssignStmt{Lhs: []ast.Expr{goIdentOr(lt)}, Tok: token.DEFINE, Rhs: []ast.Expr{headInit(f.materialize(l))}}, f.truthy(n.Left, expr{x: ltX, typ: l.typ}))
	}
	f.indent++
	f.push()
	for _, nw := range narrow {
		if isOpt(l.typ) {
			nw.code = derefOpt(ltX, l.typ)
		}
		f.applyNarrow([]narrowInfo{nw})
	}
	re := f.operandAgain(r, once, func() expr { return f.genRight(n.Left, n.Right, nil) })
	f.pop()
	if re.noreturn {
		f.exprStmt(nodeOf(re))
	} else {
		f.assignTo(goExpr(tmp), f.coerce(n, re, typ))
	}
	f.indent--
	switch {
	case unionL: // nil or false: checked into the result type, which holds both
		f.elseBlock()
		f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{goExpr(tmp)}, Tok: token.ASSIGN, Rhs: []ast.Expr{f.coerce(n, expr{x: ltX, typ: TAny{}}, typ)}})
	case isAny(typ) || optBool:
		f.elseBlock()
		f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{goExpr(tmp)}, Tok: token.ASSIGN, Rhs: []ast.Expr{f.coerce(n, expr{x: ltX, typ: l.typ}, typ)}})
	}
	f.closeBlock()
	return expr{x: goExpr(tmp), typ: typ}
}

// operand is an expression generated ahead of its emission: its value and the statements it emitted.
type operand struct {
	e     expr
	stmts *stmtList
}

// genOperandOnce generates an operand of `||`, `&&`, `&.` or a nil receiver's call to learn its type. Outside a probe that is a dry run, and
// operandAgain generates it for real. Inside one the output is discarded anyway, so it is generated once, here,
// and operandAgain replays it: a dry run per level doubles the work of every nested level (decision 240).
func (f *fctx) genOperandOnce(gen func() expr) (operand, bool) {
	var o operand
	if f.probing() {
		o.stmts = f.capture(func() { o.e = gen() })
		return o, true
	}
	f.probe(func() { o.e = gen() })
	return o, false
}

// operandAgain is the operand for real: generated now, or the one genOperandOnce kept, its statements emitted here.
func (f *fctx) operandAgain(o operand, once bool, gen func() expr) expr {
	if !once {
		return gen()
	}
	f.buf.add(o.stmts)
	return o.e
}

// leftNarrowing is what `x && ...` proves about a nilable local x.
func (f *fctx) leftNarrowing(n parser.Node, l expr) []narrowInfo {
	lv, ok := n.(*parser.LocalVariableReadNode)
	if ok && isUnion(l.typ) {
		if nw, ok := f.narrowUnion(f.scope.lookup(lv.Name), func(m Type) bool { return !isNil(m) }); ok {
			return []narrowInfo{nw}
		}
		return nil
	}
	if !ok || !isOpt(l.typ) || isAny(stripOpt(l.typ)) {
		return nil
	}
	v := f.scope.lookup(lv.Name)
	if v == nil {
		return nil
	}
	return []narrowInfo{{local: v, typ: stripOpt(l.typ)}}
}
