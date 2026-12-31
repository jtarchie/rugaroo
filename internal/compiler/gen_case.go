package compiler

import (
	"go/ast"
	"go/token"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

func (f *fctx) genCase(n *parser.CaseNode, t tail) {
	if n.Predicate == nil {
		f.genStmt(f.c.caseAsIf(n), t)
		return
	}
	typeSwitch := true
	for _, w := range n.Conditions {
		wn := w.(*parser.WhenNode)
		for _, cond := range wn.Conditions {
			switch c := cond.(type) {
			case *parser.NilNode:
			case *parser.ConstantReadNode, *parser.ConstantPathNode:
				if cls := f.classRef(c); cls == nil || ownEqq(cls) != nil || slices.Contains([]string{"TrueClass", "FalseClass", "NilClass", "Proc"}, cls.RubyName) {
					typeSwitch = false
				}
			default:
				typeSwitch = false
			}
		}
	}
	if typeSwitch && !isStrBuf(stripOpt(f.probeType(n.Predicate, nil))) { // a Go type switch boxes the subject: a mutable String compares by isA instead
		f.genTypeCase(n, t)
		return
	}
	subj := f.genExpr(n.Predicate, nil)
	tmp := f.newTmp()
	if isNil(subj.typ) { // `case nil`: Go has no `x := nil`
		f.varDecl(tmp, "any", nil)
		f.valueOf(subj)
	} else {
		f.define(goExpr(tmp), f.materialize(subj))
	}
	held := expr{x: goExpr(tmp), typ: subj.typ, bin: subj.bin, binDeps: subj.binDeps, enc: subj.enc} // a binary String stays binary (decision 352)
	if subj.bin && f.encSure(n.Predicate, subj) != "" {
		held.binDeps = nil // each `when` need not ask again
	}
	st := stripOpt(subj.typ)
	u, isUnion := st.(TUnion)
	_, localSubj := n.Predicate.(*parser.LocalVariableReadNode)
	strUnion := isUnion && (f.lenient() || localSubj) && slices.ContainsFunc(u.Members, func(m Type) bool { return isClass(m, "String") })
	if f.lastMatch != "" && caseHasRegexp(n, f.whenRegexp) && (isClass(st, "String") || isAny(st) || strUnion) { // `when /re/` sets $~ for the arm: tests in order, as an if chain (decision 244)
		var subjNode parser.Node = &exprNode{Node: n.Predicate, e: held}
		if lv, ok := n.Predicate.(*parser.LocalVariableReadNode); ok {
			subjNode = lv // a local's own reads: each test narrows it for its arm (`when Array` then o.partition)
			f.discardStmt(goIdentOr(tmp))
		}
		isCls := func(c parser.Node) bool { k := f.classRef(c); return k != nil && ownEqq(k) == nil }
		var other *exprNode // of a subject that may not be a String: that one's test, which is no match
		if !isClass(st, "String") {
			other = &exprNode{Node: n.Predicate, e: expr{x: goCall("Boolean", "", goCall("rbLMOther", "", addr(goExpr(f.lastMatch)), f.coerce(n.Predicate, held, TAny{}))), typ: f.cls("Boolean")}}
		}
		f.genStmt(caseAsMatchIf(n, subjNode, other, f.caseMayBeSymbol(st), isCls, f.whenRegexp, f.whenList), t)
		return
	}
	if f.genIntCase(n, t, held) {
		return
	}
	// each arm's test is built before the switch: one may need statements (a union subject's type switch, a ternary), which cannot sit between cases
	arms, pre := make([]ast.Expr, len(n.Conditions)), make([]*stmtList, len(n.Conditions))
	for i, w := range n.Conditions {
		build := func() {
			pre[i] = f.capture(func() {
				var conds []ast.Expr
				for _, cond := range w.(*parser.WhenNode).Conditions {
					conds = append(conds, f.caseEqq(cond, held))
				}
				arms[i] = opChain(conds, token.LOR)
			})
		}
		if i == 0 {
			build()
			continue
		}
		saved := f.enterBlock() // may land in a default: a local first assigned in its test is then hoisted, not scoped to the case
		build()
		f.leaveBlock(saved)
	}
	if !strings.Contains(strings.Join(renderAll(arms), "\n"), tmp) && !slices.ContainsFunc(pre, func(p *stmtList) bool { return strings.Contains(p.String(), tmp) }) { // every test folded (`case nil.class when NilClass`)
		f.discardStmt(goIdentOr(tmp))
	}
	f.genCaseSwitch(n, t, 0, arms, pre)
}

// intCaseMin is the fewest arms worth a Go switch on the value: below it the chain of tests is as good.
const intCaseMin = 4

// genIntCase is a `case` of an Integer (or Integer?) subject whose every `when` is a distinct Integer literal, as one
// Go `switch` on the value, which the Go compiler turns into a jump table or a binary search: a Ragel scanner's
// `case _lex_trans_actions[_trans]` has hundreds of arms, tested one by one otherwise (decision 467). A nil subject
// takes a value no arm names, so it reaches the else.
func (f *fctx) genIntCase(n *parser.CaseNode, t tail, subj expr) bool {
	if !isClass(stripOpt(subj.typ), "Integer") || len(n.Conditions) < intCaseMin {
		return false
	}
	seen := map[int64]bool{}
	labels := make([][]ast.Expr, len(n.Conditions))
	spare := int64(math.MinInt64)
	for i, w := range n.Conditions {
		var vals []ast.Expr
		for _, cond := range w.(*parser.WhenNode).Conditions {
			lit, ok := cond.(*parser.IntegerNode)
			if !ok || lit.Location.Length == 0 {
				return false
			}
			v, err := strconv.ParseInt(strings.ReplaceAll(f.f.text(lit.Location), "_", ""), 0, 64) // Go's reading: 0d and out-of-range literals stay with genInteger
			if err != nil || seen[v] || v == math.MaxInt64 {
				return false
			}
			seen[v] = true
			spare = max(spare, v+1)
			vals = append(vals, intLit(strconv.FormatInt(v, 10)))
		}
		labels[i] = vals
	}
	key := nodeOf(subj)
	if isOpt(subj.typ) {
		key = ast.NewIdent(f.newTmp())
		f.define(key, goCall("Integer", "", intLit(strconv.FormatInt(spare, 10))))
		f.openIf(nil, selX(xOf(subj), "ok"))
		f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{key}, Tok: token.ASSIGN, Rhs: []ast.Expr{selX(xOf(subj), "v")}})
		f.closeBlock()
	}
	f.openSwitch(nil, key)
	f.switches++
	for i, w := range n.Conditions {
		f.emitStmt(&ast.CaseClause{List: labels[i]})
		saved := f.enterBlock()
		f.indent++
		f.genWhenArm(w.(*parser.WhenNode), t)
		f.indent--
		f.leaveBlock(saved)
	}
	f.caseClause(nil)
	saved := f.enterBlock()
	f.indent++
	if n.ElseClause != nil {
		f.genStmts(n.ElseClause.Statements, t)
	} else {
		f.emptyTail(n, t)
	}
	f.indent--
	f.leaveBlock(saved)
	f.switches--
	f.closeBlock()
	return true
}

// genCaseSwitch nests an arm whose test needed statements (pre) in the previous switch's default, so a later `when` runs only if no earlier one matched, as MRI's.
func (f *fctx) genCaseSwitch(n *parser.CaseNode, t tail, from int, arms []ast.Expr, pre []*stmtList) {
	f.buf.add(pre[from])
	to := from + 1
	for to < len(arms) && pre[to].Len() == 0 {
		to++
	}
	f.openSwitch(nil, nil)
	f.switches++
	for i := from; i < to; i++ {
		f.caseClause(arms[i])
		saved := f.enterBlock()
		f.indent++
		f.genWhenArm(n.Conditions[i].(*parser.WhenNode), t)
		f.indent--
		f.leaveBlock(saved)
	}
	f.caseClause(nil)
	saved := f.enterBlock()
	f.indent++
	switch {
	case to < len(arms):
		f.genCaseSwitch(n, t, to, arms, pre)
	case n.ElseClause != nil:
		f.genStmts(n.ElseClause.Statements, t)
	default:
		f.emptyTail(n, t)
	}
	f.indent--
	f.leaveBlock(saved)
	f.switches--
	f.closeBlock()
}

// caseAsIf is `case; when a, b then x; else y; end` as `if a || b then x else y end`.
func (c *Compiler) caseAsIf(n *parser.CaseNode) *parser.IfNode {
	return c.rewrite(n, func() parser.Node {
		var els parser.Node
		if n.ElseClause != nil {
			els = n.ElseClause
		}
		for i := len(n.Conditions) - 1; i >= 0; i-- {
			w := n.Conditions[i].(*parser.WhenNode)
			pred := w.Conditions[0]
			for _, c := range w.Conditions[1:] {
				pred = &parser.OrNode{Location: c.GetLocation(), Left: pred, Right: c}
			}
			els = &parser.IfNode{Location: w.Location, Predicate: pred, Statements: w.Statements, Subsequent: els}
		}
		return els
	}).(*parser.IfNode)
}

// caseHasRegexp reports a when with a pattern isRx accepts.
func caseHasRegexp(n *parser.CaseNode, isRx func(parser.Node) bool) bool {
	for _, w := range n.Conditions {
		if slices.ContainsFunc(w.(*parser.WhenNode).Conditions, isRx) {
			return true
		}
	}
	return false
}

// whenRegexp is a when's Regexp literal, or a constant holding one (liquid's `when SINGLE_QUOTED_STRING,
// DOUBLE_QUOTED_STRING then $1`, decision 331): its === is a match that sets $~.
func (f *fctx) whenRegexp(cond parser.Node) bool {
	switch cond.(type) {
	case *parser.RegularExpressionNode, *parser.InterpolatedRegularExpressionNode:
		return true
	case *parser.ConstantReadNode, *parser.ConstantPathNode:
		return isClass(f.probeType(cond, nil), "Regexp")
	}
	return false
}

// caseMayBeSymbol: a subject of type t may be a Symbol, which a Regexp matches by its name.
func (f *fctx) caseMayBeSymbol(t Type) bool {
	if u, ok := t.(TUnion); ok {
		return slices.ContainsFunc(u.Members, f.caseMayBeSymbol)
	}
	return isClass(t, "Symbol") || isAny(t) && !f.lenient()
}

// whenList is the values a `when *n` tests in turn: a tuple's elements, or one Array (elems is false); nil for neither.
func (f *fctx) whenList(n parser.Node) (list []parser.Node, elems bool) {
	switch t := f.probeType(n, nil).(type) {
	case TTuple:
		for i := range t.Elems {
			list = append(list, &parser.CallNode{Location: n.GetLocation(), Receiver: n, Name: "at", Arguments: &parser.ArgumentsNode{Location: n.GetLocation(), Arguments: []parser.Node{&exprNode{Node: n, e: expr{x: goCall("Integer", "", intLit(strconv.Itoa(i))), typ: f.cls("Integer")}}}}})
		}
		return list, true
	case TClass:
		if t.C.RubyName == "Array" {
			return []parser.Node{n}, false
		}
	case TAny:
		arr := TClass{C: f.c.classes["Array"], Args: []Type{TAny{}}}
		return []parser.Node{&exprNode{Node: n, e: withNode(f.coerce(n, f.genExpr(n, nil), arr), arr)}}, false
	default:
	}
	return nil, false
}

// caseAsMatchIf is `case s when /re/ ... when X ... else ... end` as `if re =~ s ... elsif X === s ... else ... end`,
// the regexp tests through =~ so the matching arm reads its own $~. A subject that may not be a String (other is not nil)
// is tested `String === s` first, which narrows it for the arm, or, where it may be a Symbol, by `re === s`.
func caseAsMatchIf(n *parser.CaseNode, subj parser.Node, other *exprNode, symbol bool, isCls, isRx func(parser.Node) bool, list func(parser.Node) ([]parser.Node, bool)) parser.Node {
	var tail parser.Node
	if n.ElseClause != nil {
		tail = n.ElseClause
	}
	for i := len(n.Conditions) - 1; i >= 0; i-- {
		w := n.Conditions[i].(*parser.WhenNode) //nolint:forcetypeassert // a case's conditions are whens
		var pred parser.Node
		for _, cond := range w.Conditions {
			test := caseMatchTest(cond, subj, other, symbol, isCls, isRx, list)
			if pred == nil {
				pred = test
			} else {
				pred = &parser.OrNode{Location: cond.GetLocation(), Left: pred, Right: test}
			}
		}
		tail = &parser.IfNode{Location: w.Location, Predicate: pred, Statements: w.Statements, Subsequent: tail}
	}
	return tail
}

// caseMatchTest is one `when` condition of caseAsMatchIf.
func caseMatchTest(cond, subj parser.Node, other *exprNode, symbol bool, isCls, isRx func(parser.Node) bool, list func(parser.Node) ([]parser.Node, bool)) parser.Node {
	loc := cond.GetLocation()
	call := func(recv parser.Node, name string) parser.Node {
		return &parser.CallNode{Location: loc, Receiver: recv, Name: name, Arguments: &parser.ArgumentsNode{Location: loc, Arguments: []parser.Node{subj}}}
	}
	if sp, ok := cond.(*parser.SplatNode); ok {
		xs, elems := list(sp.Expression)
		if elems {
			var pred parser.Node
			for _, x := range xs {
				if test := call(x, "==="); pred == nil {
					pred = test
				} else {
					pred = &parser.OrNode{Location: loc, Left: pred, Right: test}
				}
			}
			return pred
		}
		if len(xs) == 0 {
			return call(sp.Expression, "include?")
		}
		x := "when_x_"
		each := &parser.LocalVariableReadNode{Location: loc, Name: x}
		return &parser.CallNode{Location: loc, Receiver: xs[0], Name: "any?", Block: paramBlock(loc, x, call(each, "==="))}
	}
	switch {
	case isCls(cond): // `when Array`: is_a?, which narrows the subject for its arm
		return &parser.CallNode{Location: loc, Receiver: subj, Name: "is_a?", Arguments: &parser.ArgumentsNode{Location: loc, Arguments: []parser.Node{cond}}}
	case !isRx(cond), other != nil && symbol:
		return call(cond, "===")
	case other != nil: // Regexp#=== is false for a non-String, where =~ raises
		isStr := call(&parser.ConstantReadNode{Location: loc, Name: "String"}, "===")
		return &parser.AndNode{Location: loc, Left: &parser.AndNode{Location: loc, Left: other, Right: isStr}, Right: call(cond, "=~")}
	}
	return call(cond, "=~")
}

// caseEqq renders a `when`'s `cond === subj` as a Go bool: is_a? for a
// class, the condition's own === when its class defines one (at run time
// when it is untyped or T?), else ==, Object#==='s default.
func (f *fctx) caseEqq(cond parser.Node, subj expr) ast.Expr {
	if x, ok := f.caseLastMatch(cond, subj); ok {
		return x
	}
	if sp, ok := cond.(*parser.SplatNode); ok { // `when *LIST`: any element's === matches
		return f.caseSplat(sp, subj)
	}
	arg := []parser.Node{&exprNode{Node: cond, e: subj}}
	if cls := f.classRef(cond); cls != nil {
		if ownEqq(cls) != nil { // `def self.===(x)`: the program's own test (decision 627)
			return f.truthy(cond, f.genMethodCall(cond, f.genExpr(cond, nil), "===", arg, nil))
		}
		// not isACheck: its discard of a folded subject would land in the previous arm's body
		return f.isA(cond, subj, cls)
	}
	if _, isNilCond := cond.(*parser.NilNode); isNilCond && isStrBuf(stripOpt(subj.typ)) { // `when nil` on a String!?: its nil pointer
		if isOpt(subj.typ) {
			return &ast.BinaryExpr{X: subj.x, Op: token.EQL, Y: leaf("nil")}
		}
		return leaf("false")
	}
	condT := f.probeType(cond, subj.typ)
	if fn, ok := condT.(TFunc); ok && fn.Proc { // `when ->(x) { ... }`: Proc#=== runs it, and any truthy answer matches (decision 627)
		return f.truthy(cond, f.genMethodCall(cond, f.genExpr(cond, nil), "===", arg, nil))
	}
	c := classOf(stripOpt(condT))
	if isNil(condT) && f.condEquals(f.c.classes["NilClass"], subj.typ) { // nil === x is x.nil?, whatever x's own == says
		if test, ok := f.markerIsAX(subj, f.c.classes["NilClass"]); ok {
			return test
		}
	}
	u, union := stripOpt(condT).(TUnion)
	if union && !slices.ContainsFunc(u.Members, runsEqq) { // `when x` of an Integer or a String: ==, as each of them has it
		union = false
	}
	if union || isAny(stripOpt(condT)) || isOpt(condT) && runsEqq(stripOpt(condT)) {
		e := withNode(f.coerce(cond, f.genExpr(cond, nil), TAny{}), TAny{})
		return callOf(ast.NewIdent("rbTruthy"), f.genDynCall(cond, e, "===", arg).x)
	}
	if c == nil || c.lookup("===") == nil {
		if f.condEquals(c, subj.typ) {
			return f.truthy(cond, f.genMethodCall(cond, f.genExpr(cond, nil), "==", arg, nil))
		}
		return callOf(leaf("bool"), f.genMethodCall(cond, subj, "==", []parser.Node{cond}, nil).x)
	}
	e := f.genExpr(cond, nil)
	if el := rangeElem(condT); el != nil && typeEq(el, subj.typ) && c.lookup("===").M.File.isPrelude() && c.lookup("cover?").M.File.isPrelude() { // the same test on the value as it is: === takes it untyped, which boxes it
		return f.truthy(cond, f.genMethodCall(cond, e, "cover?", arg, nil))
	}
	return f.truthy(cond, f.genMethodCall(cond, e, "===", arg, nil)) // a program's own === may answer any value
}

// runsEqq reports a condition's type whose `===` is not its `==`: a Proc, or a class with one of its own (a Regexp, a
// Range, a class object, the program's own).
func runsEqq(t Type) bool {
	if fn, ok := t.(TFunc); ok {
		return fn.Proc
	}
	c := classOf(t)
	return isAny(t) || c != nil && c.lookup("===") != nil
}

// caseSplat is `when *LIST`: any element's === matches. A literal of mixed types tests each by its own type.
func (f *fctx) caseSplat(sp *parser.SplatNode, subj expr) ast.Expr {
	e := f.genExpr(sp.Expression, nil)
	if tt, ok := e.typ.(TTuple); ok {
		list := f.materialize(e)
		conds := make([]ast.Expr, len(tt.Elems))
		for i, t := range tt.Elems {
			conds[i] = f.caseEqq(&exprNode{Node: sp, e: expr{x: selX(list, "F"+strconv.Itoa(i)), typ: t}}, subj)
		}
		return &ast.ParenExpr{X: opChain(conds, token.LOR)}
	}
	if isAny(e.typ) { // an untyped `*quotes`: an Array's elements, nothing for nil, another value itself
		e = expr{x: &ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: &ast.IndexExpr{X: id("Array"), Index: leaf("any")}, Elts: []ast.Expr{&ast.KeyValueExpr{Key: id("s"), Value: goCall("rbSplatObj", "", xOf(e))}}}}, typ: TClass{C: f.c.classes["Array"], Args: []Type{TAny{}}}}
	} else if !isClass(e.typ, "Array") {
		e = f.splatToArray(sp, sp, e)
	}
	at, ok := e.typ.(TClass)
	if !ok || at.C.RubyName != "Array" {
		f.errorf(sp, "when *%s needs an Array", f.f.text(sp.Expression.GetLocation()))
	}
	list := f.materialize(e)
	x := f.newTmp()
	var eqq ast.Expr
	f.indent++
	saved := f.enterBlock()
	body := f.capture(func() { eqq = f.caseEqq(&exprNode{Node: sp, e: expr{x: goExpr(x), typ: at.Args[0]}}, subj) })
	f.leaveBlock(saved)
	f.indent--
	sig := "(" + x + " " + f.c.goType(at.Args[0]) + ") bool"
	test := ast.Expr(lineLit(sig, retX(eqq)))
	if body.Len() > 0 { // a test that needs statements: they run per element
		test = goExpr(f.newTmp())
		f.define(test, funcLit(sig))
		f.buf.add(body)
		f.emitStmtIn("\t", retX(eqq))
		f.closeBlock()
	}
	return methodCall(id("slices"), "ContainsFunc", selX(list, "s"), test)
}

// ownEqq is the `===` a program's class or module defines on itself, which then decides `when K`, not is_a?.
func ownEqq(cls *Class) *entry {
	if cls.meta == nil {
		return nil
	}
	if e := cls.meta.lookup("==="); e != nil && !e.M.File.isPrelude() {
		return e
	}
	return nil
}

// ownEquals reports a class whose `==` the program wrote.
func ownEquals(cls *Class) bool {
	if cls == nil {
		return false
	}
	e := cls.lookup("==")
	return e != nil && e.M.File != nil && !e.M.File.isPrelude()
}

// condEquals: `when cond` without a === of its own is Object#===, `cond == subj`. Which side answers shows only when a
// program's `==` is involved, so only then is the condition the receiver. A number asks the other side, as MRI's
// Integer#== does, and so does a String, Array or Hash of an object that converts to one.
func (f *fctx) condEquals(c *Class, subj Type) bool {
	if c == nil {
		return false
	}
	if ownEquals(c) {
		return true
	}
	if numLevel(c) >= 0 {
		return false
	}
	conv := map[string]string{"String": "to_str", "Array": "to_ary", "Hash": "to_hash"}[c.RubyName]
	asks := func(k *Class) bool { return ownEquals(k) && (conv == "" || k.lookup(conv) == nil) }
	if isAny(subj) {
		return slices.ContainsFunc(f.c.classList, func(k *Class) bool { return !k.universal && k.metaOf == nil && asks(k) })
	}
	if u, ok := stripOpt(subj).(TUnion); ok {
		return slices.ContainsFunc(u.Members, func(m Type) bool { return asks(classOf(m)) })
	}
	return asks(classOf(stripOpt(subj)))
}

// narrowArm narrows a case's subject in its arm. Where it may be a mutable String, a gem keeps it untyped, so an append
// in the arm reaches it, and other user code reads its text (decision 618).
func (f *fctx) narrowArm(nw narrowInfo, shared bool) {
	if shared && (f.lenient() || f.looseOn()) { // user code may keep it too (decision 619)
		f.applyNarrow([]narrowInfo{{local: nw.local, typ: TAny{}, code: nw.code, isStr: true}})
		return
	}
	if shared {
		nw.code = rbAsCall("String", nw.code, "String")
	}
	f.applyNarrow([]narrowInfo{nw})
}

// containerArm: every Go type of a type switch's arm is Array's or Hash's.
func containerArm(cases []string) bool {
	return !slices.ContainsFunc(cases, func(c string) bool { return c != "Array_Any" && c != "Hash_Any" })
}

// sharedStrCase adds a mutable String to an untyped subject's String arm (decision 618).
func (f *fctx) sharedStrCase(subj Type, cases []string, listed map[string]bool) ([]string, bool) {
	if !isAny(subj) || !f.c.hasSharedStrs() || !slices.Contains(cases, "String") {
		return cases, false
	}
	listed["*StrBuf"] = true
	return append(cases, "*StrBuf"), true
}

func (f *fctx) genTypeCase(n *parser.CaseNode, t tail) {
	subj := f.genExpr(n.Predicate, nil)
	var subjLocal *local
	if lv, ok := n.Predicate.(*parser.LocalVariableReadNode); ok {
		subjLocal = f.scope.lookup(lv.Name)
	} else {
		subjLocal = f.attrLocal(n.Predicate) // an ivar or attribute reader narrows like a local (decision 148)
	}
	code := f.coerce(n.Predicate, subj, TAny{})
	if isNil(subj.typ) { // `case nil`, or a call that answers nothing else, which coerce ran
		code = callOf(leaf("any"), leaf("nil"))
	}
	// a Go type switch needs an interface operand: box a @go_type value (Integer, String)
	if cls, ok := subj.typ.(TClass); !isOpt(subj.typ) && f.c.goType(subj.typ) != "any" && (!ok || !cls.C.isStruct() || cls.C.metaOf != nil) { // a class object may be its concrete *X_Meta
		code = callOf(leaf("any"), code)
	}
	// a fresh name, not the local's: default and multi-class arms still see the local as declared
	name := f.newTmp()
	numSubj := name // what the `when Numeric` arm reads: a switch with no other case may lose its variable
	if slices.ContainsFunc(n.Conditions, func(w parser.Node) bool { return f.numericWhen(w.(*parser.WhenNode), subj.typ) != nil }) {
		numSubj = f.newTmp()
		f.define(goExpr(numSubj), code)
		code = goExpr(numSubj)
	}
	f.openTypeSwitch(name, code)
	f.switches++
	hasNil := false
	u, isUnion := subj.typ.(TUnion)
	var remaining []Type // a union subject's members no arm has taken yet (decision 150)
	if isUnion {
		remaining = slices.Clone(u.Members)
	}
	listed := map[string]bool{} // an earlier arm already takes these Go types: Go rejects a repeat, and Ruby's first match wins anyway
	var numArm *parser.WhenNode // `when Numeric` asks the ancestry table in default: a case naming all five classes would keep BigDecimal and Complex in every program
	for _, w := range n.Conditions {
		wn := w.(*parser.WhenNode)
		if cls := f.numericWhen(wn, subj.typ); cls != nil {
			if numArm == nil {
				numArm = wn
				goTypes, _, _ := f.whenClass(cls)
				for _, g := range goTypes {
					listed[g] = true
				}
			}
			continue
		}
		arm := f.typeCaseArm(wn, subj.typ, isUnion, &remaining)
		hasNil = hasNil || arm.hasNil
		cases, armType, toAny := arm.cases, arm.typ, arm.toAny
		cases = slices.DeleteFunc(cases, func(c string) bool { return listed[c] })
		if len(cases) == 0 {
			continue // only modules the subject statically lacks, or classes an earlier arm takes: never matches
		}
		for _, c := range cases {
			listed[c] = true
		}
		if len(wn.Conditions) != 1 {
			toAny = false
		}
		cases, shared := f.sharedStrCase(subj.typ, cases, listed)
		slices.Sort(cases)                          // Go rejects a type listed twice, e.g. `when nil, Object`
		if i := slices.Index(cases, "nil"); i > 0 { // gocritic's caseOrder wants it before `any`
			cases = slices.Insert(slices.Delete(cases, i, i+1), 0, "nil")
		}
		f.emitStmt(&ast.CaseClause{List: goExprs(slices.Compact(cases))})
		saved := f.enterBlock()
		f.indent++
		armName, view := ast.Expr(id(name)), ast.Expr(nil)
		if toAny {
			armName, view = callOf(selX(id(name), "_ToAny")), id(name) // converted where read, like is_a? narrowing
		}
		armName = f.heldArm(armName, armType, arm.exact || toAny || len(wn.Conditions) != 1)
		if subjLocal != nil && (len(wn.Conditions) == 1 || arm.exact) {
			f.narrowArm(narrowInfo{local: subjLocal, typ: armType, code: armName, view: view, contains: containerArm(cases)}, shared)
		}
		f.genWhenArm(wn, t)
		f.indent--
		f.leaveBlock(saved)
	}
	f.caseClause(nil)
	saved := f.enterBlock()
	f.indent++
	f.discardStmt(goIdentOr(name))
	if isUnion && len(remaining) == 0 && n.ElseClause == nil {
		// exhaustive: every member has its arm, so the case never falls through to nil (decision 150)
		f.exprStmt(goCall("panic", "", strLit("rugaroo: no union member matched")))
	} else {
		if isUnion && subjLocal != nil {
			f.applyNarrow(f.remainingNarrow(subjLocal, remaining)) // else holds the members no arm took
		}
		f.genCaseDefault(n, t, subj.typ, subjLocal, hasNil, numArm, goExpr(numSubj))
	}
	f.indent--
	f.leaveBlock(saved)
	f.switches--
	f.closeBlock()
}

// genBranch is an if/else branch's statements. In gem code a branch that does not compile (concurrent-ruby's
// `if Concurrent.on_jruby?` body calling `java.util...`) raises NotImplementedError if reached, as a when arm does,
// rather than costing its whole method (decision 251).
// It answers that error, nil when the branch compiled.
func (f *fctx) genBranch(n parser.Node, t tail) *compileError {
	if !f.branchLenient || n == nil { // the last resort of a gem method that otherwise does not compile
		f.genStmts(n, t)
		return nil
	}
	f.inBranch++
	err := f.tryClean(func() { f.genStmts(n, t) })
	f.inBranch--
	if err != nil {
		miss := goCall("panic", "", goCall("NewNotImplementedError", "", goCall("Ref", "", goCall("String", "", strLit("rugaroo: a branch does not compile: "+err.Error())))))
		if t.kind == tailAssign && t.typ != nil && !isVoid(t.typ) { // were every branch a bare panic, the assignment's use would be dead code to go vet
			f.assignTo(goExpr(t.target), f.coerce(n, expr{x: miss, typ: TVoid{}, noreturn: true}, t.typ))
			return err
		}
		f.exprStmt(miss)
	}
	return err
}

// genWhenArm is a type switch arm's statements. In gem code an arm that does not compile (one the subject's inferred type
// says cannot match, as optparse's `when Array` on a String-typed option) raises NotImplementedError if reached,
// rather than costing its whole method (decision 244).
func (f *fctx) genWhenArm(wn *parser.WhenNode, t tail) {
	if !f.lenient() {
		f.genStmts(wn.Statements, t)
		return
	}
	err := f.tryClean(func() { f.genStmts(wn.Statements, t) })
	if err != nil {
		f.exprStmt(goCall("panic", "", goCall("NewNotImplementedError", "", goCall("Ref", "", goCall("String", "", strLit("rugaroo: a when arm does not compile: "+err.Error()))))))
	}
}

// whenArm is one `when` of a type switch: its Go cases, the subject's type
// there and how it reads as that type.
type whenArm struct {
	cases  []string
	typ    Type
	toAny  bool // the arm reads the value as _ToAny()
	exact  bool // a union subject's arm, holding exactly the members it took (decision 150)
	hasNil bool
}

// typeCaseArm builds a `when` arm. On a union subject a class takes the
// members that are one, by their own Go types, so the arm is typed as
// those members and they leave *remaining; a class narrower than a member
// is tested as for any subject.
func (f *fctx) typeCaseArm(wn *parser.WhenNode, subjT Type, isUnion bool, remaining *[]Type) whenArm {
	arm := whenArm{typ: TAny{}, exact: isUnion}
	var took []Type
	for _, cond := range wn.Conditions {
		switch c := cond.(type) {
		case *parser.NilNode:
			arm.cases = append(arm.cases, "nil")
			arm.typ, arm.hasNil = TNil{}, true
			if isUnion {
				took = append(took, takeMembers(remaining, isNil)...)
			}
		case *parser.ConstantReadNode, *parser.ConstantPathNode:
			cls := f.classRef(c)
			if isUnion {
				if ms := takeMembers(remaining, func(m Type) bool {
					mc := classOf(m)
					return mc != nil && (f.c.shownClass(mc).isSubclassOf(cls) || f.c.answersAs(mc, cls) || numericUser(mc, cls))
				}); len(ms) > 0 {
					for _, m := range ms {
						arm.cases = append(arm.cases, f.c.goType(m))
					}
					took = append(took, ms...)
					continue
				}
				arm.exact = false
			}
			if cls.IsModule && (!f.c.isNumericMod(cls) || !f.numericAtRunTime(subjT)) && f.moduleKnown(subjT, cls) == "false" {
				continue
			}
			if ks := f.runTimeIncluders(subjT, cls); ks != nil { // the value stays as it is
				arm.cases = append(arm.cases, ks...)
				arm.typ, arm.toAny = TAny{}, false
				continue
			}
			if isClass(subjT, "Bignum") && cls.Name == "Integer" { // an Integer to Ruby (decision 372)
				cls = classOf(subjT)
			}
			var goTypes []string
			goTypes, arm.typ, arm.toAny = f.whenClass(cls)
			arm.cases = append(arm.cases, goTypes...)
		}
	}
	arm.exact = arm.exact && len(took) > 0
	if arm.exact {
		arm.typ, arm.toAny = unionOf(took...), false
	}
	return arm
}

// runTimeIncluders is `when SomeModule` where only the run knows whether the subject includes it: the Go types of the
// classes that do. Nil when the module is a class or the answer is static.
func (f *fctx) runTimeIncluders(subjT Type, mod *Class) []string {
	if !mod.IsModule || mod.universal || f.c.isNumericMod(mod) || f.moduleKnown(subjT, mod) != "" {
		return nil
	}
	out := []string{}
	for _, k := range f.c.classList {
		if k.Super != nil && slices.Contains(k.Super.allAncestors(), mod) {
			continue // its parent's case takes it
		}
		if !k.IsModule && !k.universal && k.metaOf == nil && slices.Contains(k.allAncestors(), mod) {
			goTypes, _, _ := f.whenClass(k)
			out = append(out, goTypes...)
		}
	}
	for _, k := range f.c.standIns(mod) {
		if !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}

// takeMembers removes from *remaining the members mine holds for and returns them.
func takeMembers(remaining *[]Type, mine func(Type) bool) []Type {
	var took []Type
	for _, m := range *remaining {
		if mine(m) {
			took = append(took, m)
		}
	}
	*remaining = slices.DeleteFunc(*remaining, mine)
	return took
}

// remainingNarrow narrows a union case subject to the members no arm took.
func (f *fctx) remainingNarrow(v *local, remaining []Type) []narrowInfo {
	nw, ok := f.narrowUnion(v, func(m Type) bool { return slices.ContainsFunc(remaining, func(r Type) bool { return typeEq(r, m) }) })
	if !ok {
		return nil
	}
	return []narrowInfo{nw}
}

// genCaseDefault is a type switch's default arm: the `when Numeric` arm, asked of the ancestry table, then else.
func (f *fctx) genCaseDefault(n *parser.CaseNode, t tail, subjT Type, subjLocal *local, hasNil bool, numArm *parser.WhenNode, numSubj ast.Expr) {
	var elseSaved string
	if numArm != nil {
		f.openIf(nil, goCall("rbKindOf", "", numSubj, intLit(strconv.Itoa(f.c.classID(f.c.classes["Numeric"])))))
		inner := f.enterBlock()
		f.indent++
		if subjLocal != nil && !f.keepsHeld(f.c.classes["Numeric"]) {
			f.applyNarrow([]narrowInfo{{local: subjLocal, typ: f.cls("Numeric"), code: numSubj}})
		}
		f.genStmts(numArm.Statements, t)
		f.indent--
		f.leaveBlock(inner)
		f.elseBlock()
		elseSaved = f.enterBlock()
		f.indent++
	}
	if o, ok := subjT.(TOpt); ok && hasNil && subjLocal != nil && !isAny(o.Elem) {
		f.applyNarrow([]narrowInfo{{local: subjLocal, typ: o.Elem}})
	}
	if n.ElseClause != nil {
		f.genStmts(n.ElseClause.Statements, t)
	} else {
		f.emptyTail(n, t)
	}
	if numArm != nil {
		f.indent--
		f.leaveBlock(elseSaved)
		f.closeBlock()
	}
}

// numericWhen is Numeric when wn is `when Numeric` alone on a subject whose class only the run time knows.
func (f *fctx) numericWhen(wn *parser.WhenNode, subj Type) *Class {
	if len(wn.Conditions) != 1 {
		return nil
	}
	if _, ok := subj.(TUnion); ok {
		return nil // a union's Numeric members are taken by their Go types (decision 150)
	}
	if cls := f.classRef(wn.Conditions[0]); f.c.isNumericMod(cls) && f.numericAtRunTime(subj) {
		return cls
	}
	return nil
}

// heldArm is a prelude `when String`'s value read out of a subclass of the program's (decision 632); other code's arm stays
// untyped (keepsHeld).
func (f *fctx) heldArm(name ast.Expr, t Type, asIs bool) ast.Expr {
	if cls := classOf(t); cls != nil && !asIs && len(f.c.heldTypes(cls)) > 0 {
		return rbAsCall(f.c.goType(t), name, cls.RubyName)
	}
	return name
}

// whenClass is the type-switch case for `when cls`: the Go types it lists,
// the arm's type, and whether _ToAny() gives the arm that type.
func (f *fctx) whenClass(cls *Class) ([]string, Type, bool) {
	f.testsAny(cls)
	if f.keepsHeld(cls) && !f.c.isNumericMod(cls) && !f.c.wideInteger(cls) { // the arm keeps the value untyped: it may be the program's subclass (decision 632)
		return slices.Concat([]string{f.c.isAGoType(cls)}, f.c.heldTypes(cls), f.c.standIns(cls)), TAny{}, false
	}
	switch {
	case cls.markedContainer(): // the arm keeps the object untyped: _ToAny() would be the Hash it embeds (decision 606)
		return []string{cls.anyName()}, TAny{}, false
	case cls.isTemplate(): // any instance: the arm keeps the value untyped (decision 308)
		return []string{cls.anyName()}, TAny{}, false
	case len(cls.TypeParams) > 0:
		args := make([]Type, len(cls.TypeParams))
		for i := range args {
			args[i] = TAny{}
		}
		return []string{cls.anyName()}, TClass{C: cls, Args: args}, true
	case cls.universal: // nil is an Object too, but a nil interface misses `case any:`
		return []string{f.c.goType(TClass{C: cls}), "nil"}, TClass{C: cls}, false
	case f.c.wideInteger(cls): // a Bignum is an Integer to Ruby (decision 372); the arm keeps the value untyped
		return []string{"Integer", "Bignum"}, TAny{}, false
	case f.c.isNumericMod(cls): // its includers are the prelude's number classes, each a Go type of its own
		var goTypes []string
		for _, k := range f.c.classList {
			if !k.IsModule && k.metaOf == nil && k.isSubclassOf(cls) {
				goTypes = append(goTypes, f.c.goType(TClass{C: k}))
			}
		}
		if len(cls.numericUsers) > 0 {
			return append(goTypes, f.c.heldTypes(cls)...), TAny{}, false
		}
		return goTypes, TClass{C: cls}, false
	}
	return append([]string{f.c.goType(TClass{C: cls})}, f.c.heldTypes(cls)...), TClass{C: cls}, false
}
