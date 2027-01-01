package compiler

import (
	"go/ast"
	"go/token"
	"slices"
	"strconv"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// numTower orders the number classes as MRI's coerce converts between them: a mix of two runs as the higher one (decision 142); Bignum exists only under --int-overflow=promote (decision 372).
var numTower = []string{"Integer", "Bignum", "Rational", "Float", "BigDecimal", "Complex"}

// numLevel is c's place in numTower, -1 for any other class.
func numLevel(c *Class) int {
	if c == nil {
		return -1
	}
	return slices.Index(numTower, c.Name)
}

// towerOps coerce mixed operands; not `**`, whose class in MRI depends on the values (2 ** Rational(1, 2) is a Float).
var towerOps = map[string]bool{
	"+": true, "-": true, "*": true, "/": true, "%": true, "modulo": true, "remainder": true, "div": true, "divmod": true,
	"fdiv": true, "quo": true, "<=>": true, "<": true, "<=": true, ">": true, ">=": true, "step": true,
}

// coerceBitOps are the bit operators Integer sends through the argument's coerce in MRI (a Rational is refused, so they are not towerOps).
var coerceBitOps = map[string]bool{"&": true, "|": true, "^": true}

// userCoerce is MRI's coerce protocol for a number's operator given an object of a user class answering coerce
// (decision 545): `coerce(self)` answers a pair, and the operator is sent to it. A 2-tuple result stays typed. An
// untyped argument goes through the receiver's dynamic wrapper, whose run-time fallback (dynNumericTower) calls its
// coerce. Only in a program where a user class defines coerce; the argument is generated once and handed back as an
// exprNode when this declines, as numericTower does (probing it first made right-nested `a ^ (b ^ ...)` exponential).
func (f *fctx) userCoerce(n parser.Node, recv expr, e *entry, args []parser.Node, block parser.Node) (expr, []parser.Node, bool) {
	name := e.M.Name
	if numLevel(classOf(recv.typ)) < 0 || block != nil || len(args) != 1 || !coerceOp(name, true) || !f.c.userDefinesCoerce() {
		return expr{}, args, false
	}
	xs, nodes := f.genNumArgs(e.M, map[string]Type{"Self": recv.typ}, args)
	if xs == nil {
		return expr{}, args, false
	}
	x := xs[0]
	if isAny(x.typ) {
		// a method whose parameter is untyped (BigDecimal's operators) converts its argument itself, so it stays typed
		if isUnknown(x.typ) || !coerceOp(name, false) || len(e.M.Params) > 0 && isAny(e.M.Params[0].Type) {
			return expr{}, nodes, false
		}
		return f.genDynCall(n, withNode(f.coerce(n, recv, TAny{}), TAny{}), name, nodes), nil, true
	}
	ac := classOf(x.typ)
	if _, ok := x.typ.(TClass); !ok || ac == nil || ac.IsModule || numLevel(ac) >= 0 {
		return expr{}, nodes, false
	}
	ce := f.resolve(x.typ, "coerce")
	if ce == nil || ce.M.File == nil || ce.M.File.isPrelude() {
		return expr{}, nodes, false
	}
	pair := f.genMethodCall(n, x, "coerce", []parser.Node{&exprNode{Node: n, e: recv}}, nil)
	if tt, ok := pair.typ.(TTuple); ok && len(tt.Elems) == 2 {
		r := f.genMethodCall(n, expr{x: selX(ast.NewIdent("p"), "F0"), typ: tt.Elems[0]}, name, []parser.Node{&exprNode{Node: n, e: expr{x: selX(ast.NewIdent("p"), "F1"), typ: tt.Elems[1]}}}, nil)
		return expr{x: callOf(lineLit("(p "+f.c.goType(pair.typ)+") "+f.c.goType(r.typ), retX(r.x)), pair.x), typ: r.typ}, nil, true
	}
	if pc, ok := pair.typ.(TClass); ok && pc.C.RubyName == "Array" && len(pc.Args) == 1 && numLevel(classOf(pc.Args[0])) >= 0 {
		r := f.genMethodCall(n, expr{x: &ast.IndexExpr{X: ast.NewIdent("a"), Index: intLit("0")}, typ: pc.Args[0]}, name, []parser.Node{&exprNode{Node: n, e: expr{x: &ast.IndexExpr{X: ast.NewIdent("a"), Index: intLit("1")}, typ: pc.Args[0]}}}, nil)
		return expr{x: callOf(lineLit("(p "+f.c.goType(pair.typ)+") "+f.c.goType(r.typ), define([]ast.Expr{id("a")}, selX(id("p"), "s")), coercePairCheck(), retX(r.x)), pair.x), typ: r.typ}, nil, true
	}
	r := f.genDynCall(n, expr{x: &ast.IndexExpr{X: ast.NewIdent("a"), Index: intLit("0")}, typ: TAny{}}, name, []parser.Node{&exprNode{Node: n, e: expr{x: &ast.IndexExpr{X: ast.NewIdent("a"), Index: intLit("1")}, typ: TAny{}}}})
	ret := f.coerce(n, r, TAny{})
	return expr{x: callOf(lineLit("(p any) any", define([]ast.Expr{id("a")}, selX(callOf(id("rbToAry"), id("p")), "s")), coercePairCheck(), retX(ret)), f.coerce(n, pair, TAny{})), typ: TAny{}}, nil, true
}

// coercePairCheck raises unless coerce answered a pair, held in a.
func coercePairCheck() ast.Stmt {
	msg := goCall("NewTypeError", "", goCall("Ref", "", goCall("String", "", strLit("coerce must return [x, y]"))))
	return ifThen(nil, &ast.BinaryExpr{X: callOf(id("len"), id("a")), Op: token.NEQ, Y: intLit("2")}, panicX(msg))
}

// numericTower: a mix no twin takes converts its lower operand up numTower and runs typed, as MRI's coerce; Comparable's go through rbNum, as clamp answers the bound itself. Arguments are generated once and handed back as exprNodes, since probing them first made nested arithmetic exponential.
func (f *fctx) numericTower(n parser.Node, recv expr, e *entry, args []parser.Node, block parser.Node) (expr, []parser.Node, bool) {
	a := classOf(recv.typ)
	la := numLevel(a)
	name := e.M.Name
	viaCmp := e.M.Owner == f.c.classes["Comparable"]
	if la < 0 || len(args) == 0 || !viaCmp && !towerOps[name] {
		return expr{}, args, false
	}
	self := map[string]Type{"Self": recv.typ}
	xs, nodes := f.genNumArgs(e.M, self, args)
	if xs == nil {
		return expr{}, args, false
	}
	f.nilNumArgs(e.M, recv.typ, xs, nodes)
	f.curBlock = block
	if tw := f.overload(e, recv.typ, nodes); tw != nil {
		if len(args) == 1 && classTwins(name) && tw.M.Name != "__"+overloadBase(name)+"_"+strconv.Itoa(len(args)) && !strings.HasSuffix(tw.M.Name, "_enum") {
			f.curBlock = nil
			return expr{}, nodes, false // a twin for the argument's class: MRI's own mix
		}
		e = tw // `r.step(2)` is __step_enum: its parameters are the ones to convert to
	}
	f.curBlock = nil
	m := e.M
	if len(args) > len(m.Params) || (block != nil) != (m.Block != nil) {
		return expr{}, nodes, false
	}
	for i := range args {
		if m.Params[i].Rest || !typeEq(subst(m.Params[i].Type, self), TClass{C: a}) {
			return expr{}, nodes, false
		}
	}
	top, mixed, intFloat := numMix(recv, xs)
	if !mixed || intFloat || top > la && (len(args) != 1 && !viaCmp || block != nil) {
		return expr{}, nodes, false
	}
	if viaCmp {
		codes := make([]ast.Expr, len(xs))
		for i, x := range xs {
			codes[i] = f.coerce(args[i], x, TAny{})
		}
		return f.rbNumCall(n, m, f.coerce(n, recv, TAny{}), codes), nil, true
	}
	target := f.c.classes[numTower[top]]
	if target.Name == "Bignum" && f.bignumLacks(name) {
		return expr{}, nodes, false // Bignum would run Integer's (bignumFallback), which converts back up: the argument converts down instead
	}
	if top == la {
		return f.callEntry(n, e, recv, f.towerArgs(xs, args, target), block), nil, true
	}
	return f.genMethodCall(n, f.numConvert(n, recv, target), name, f.towerArgs(xs, args, target), block), nil, true
}

// numMix is the highest numTower level of a call's receiver and arguments, whether their classes differ, and whether
// only by Integer and Float, which numericMix takes.
func numMix(recv expr, xs []expr) (top int, mixed, intFloat bool) {
	la := numLevel(classOf(recv.typ))
	top, intFloat = la, isNumeric(recv.typ)
	for _, x := range xs {
		if l := numLevel(classOf(x.typ)); l >= 0 && l != la {
			mixed, top, intFloat = true, max(top, l), intFloat && isNumeric(x.typ)
		}
	}
	return top, mixed, intFloat
}

// towerArgs are the arguments converted up to target.
func (f *fctx) towerArgs(xs []expr, args []parser.Node, target *Class) []parser.Node {
	nodes := make([]parser.Node, len(xs))
	for i, x := range xs {
		nodes[i] = &exprNode{Node: args[i], e: f.numConvert(args[i], x, target)}
	}
	return nodes
}

// genNumArgs generates plain arguments once, hinted as numericMix does by m's parameter types; nil for a splat or keywords.
func (f *fctx) genNumArgs(m *Method, self map[string]Type, args []parser.Node) ([]expr, []parser.Node) {
	for _, x := range args {
		switch x.(type) {
		case *parser.SplatNode, *parser.KeywordHashNode:
			return nil, nil
		}
	}
	xs := make([]expr, len(args))
	nodes := make([]parser.Node, len(args))
	for i, x := range args {
		var hint Type
		if i < len(m.Params) && !m.Params[i].Rest {
			hint = subst(m.Params[i].Type, self)
		}
		xs[i] = f.plainAny(x, f.genExpr(x, hint))
		nodes[i] = &exprNode{Node: x, e: xs[i]}
	}
	return xs, nodes
}

// plainAny is x, a nilable untyped value (what zip's block gets) made a plain untyped one, which holds the nil itself (decision 629).
func (f *fctx) plainAny(n parser.Node, x expr) expr {
	if o, ok := x.typ.(TOpt); ok && isAny(o.Elem) && !isUnknown(o.Elem) {
		return withNode(f.coerce(n, x, TAny{}), TAny{})
	}
	return x
}

// checkNumeric: Numeric's methods only type calls on a Numeric value (Go any), so each number class must define or undefine every one, or a call would reach a body that raises.
func (c *Compiler) checkNumeric() {
	num := c.classes["Numeric"]
	if num == nil {
		return
	}
	for _, name := range numTower {
		cls := c.classes[name]
		if cls == nil {
			continue
		}
		for _, m := range num.MethodList {
			if e := cls.lookup(m.Name); e != nil && e.Owner == num && !m.File.isPrelude() && m.Kind == kindDef {
				cp := c.copyAlias(cls, m, m.Name) // `class Numeric; def blank? = false; end`: every number has it, as MRI's inheritance gives
				cp.Owner = cls
				continue
			}
			if e := cls.lookup(m.Name); e != nil && e.Owner == num {
				c.errorAt(cls.srcPos, "%s must define or undef Numeric#%s", cls.RubyName, m.Name)
			}
		}
	}
}

// numericIterArgs is numericTower for an iterator call (`Rational(1, 3).step(1) { }`): lower arguments convert, an Integer receiver with a Float one widens.
func (f *fctx) numericIterArgs(e *entry, recv expr, args []parser.Node) (*entry, expr, []parser.Node) {
	a := classOf(recv.typ)
	la := numLevel(a)
	if la < 0 || !towerOps[e.M.Name] || len(args) > len(e.M.Params) {
		return e, recv, args
	}
	xs := make([]expr, len(args))
	top := la
	f.probe(func() {
		for i, x := range args {
			if _, splat := x.(*parser.SplatNode); !splat {
				xs[i] = f.genExpr(x, nil)
				top = max(top, numLevel(classOf(xs[i].typ)))
			}
		}
	})
	target := a
	if top > la {
		fe := f.c.classes["Float"].lookup(e.M.Name)
		if a.Name != "Integer" || numTower[top] != "Float" || fe == nil || !fe.M.Iterator {
			return e, recv, args
		}
		e, target, recv = fe, fe.Owner, f.numConvert(nil, recv, f.c.classes["Float"])
	}
	out := slices.Clone(args)
	self := map[string]Type{"Self": TClass{C: target}}
	for i, x := range args {
		if l := numLevel(classOf(xs[i].typ)); l >= 0 && typeEq(subst(e.M.Params[i].Type, self), TClass{C: target}) {
			out[i] = &exprNode{Node: x, e: f.numConvert(x, f.genExpr(x, nil), target)}
		}
	}
	return e, recv, out
}

// numConvert converts number x to class target, higher in numTower; a BigDecimal has no Complex form here.
func (f *fctx) numConvert(n parser.Node, x expr, target *Class) expr {
	from := classOf(x.typ)
	if numLevel(from) < 0 || from == target {
		return x
	}
	name := map[string]string{"Bignum": "__to_big", "Rational": "to_r", "Float": "to_f", "BigDecimal": "to_d", "Complex": "to_c"}[target.Name]
	switch {
	case target.Name == "BigDecimal" && from.Name == "Rational":
		f.errorf(n, "a Rational and a BigDecimal have no common form here: convert one, as with to_d(digits) (decision 142)") // every operator of the pair has a twin, which knows the BigDecimal's precision
	case target.Name == "Complex" && from.Name == "BigDecimal":
		f.errorf(n, "a BigDecimal does not mix with a Complex (rugaroo's Complex parts are Integer, Rational or Float; decision 142)")
	}
	return f.genMethodCall(n, x, name, nil, nil)
}

// numericMix compiles a call on an Integer or Float whose numeric
// parameter gets the other class, as MRI's coerce does: the classes' own
// operators widen the Integer side to Float (still typed and unboxed), and
// Comparable's methods run on rbNum, since clamp hands back the winning
// argument itself. Arguments are generated once and passed on as exprNodes.
// Any other call is plain callEntry.
func (f *fctx) numericMix(n parser.Node, recv expr, e *entry, args []parser.Node, block parser.Node) expr {
	if x, ok := f.gemIntCmp(recv, e, args); ok {
		return x
	}
	x, args, ok := f.numericAny(n, recv, e, args, block)
	if ok {
		return x
	}
	if x, args, ok = f.numericTower(n, recv, e, args, block); ok {
		return x
	}
	if x, args, ok = f.userCoerce(n, recv, e, args, block); ok {
		return x
	}
	args = f.untypedOrder(recv, e, args, block)
	m := e.M
	if x, ok := f.clampMixed(n, recv, m, args, block); ok {
		return x
	}
	if x, ok := f.clampHeld(n, recv, e, args, block); ok {
		return x
	}
	if _, kw := lastArg(args).(*parser.KeywordHashNode); kw || !isNumeric(recv.typ) || block != nil || len(args) == 0 || len(args) != len(m.Params) { // `k: v` goes to the method's keyword twin
		return f.callEntry(n, e, recv, args, block)
	}
	self := map[string]Type{"Self": recv.typ}
	for i, p := range m.Params {
		if _, splat := args[i].(*parser.SplatNode); splat || p.Rest || !isNumeric(subst(p.Type, self)) {
			return f.callEntry(n, e, recv, args, block)
		}
	}
	xs := make([]expr, len(args))
	nodes := make([]parser.Node, len(args))
	mixed := false
	for i, a := range args {
		pt := subst(m.Params[i].Type, self)
		xs[i] = f.genExpr(a, pt)
		mixed = mixed || isNumeric(xs[i].typ) && !typeEq(xs[i].typ, pt)
		nodes[i] = &exprNode{Node: a, e: xs[i]}
	}
	if !mixed {
		return f.callEntry(n, e, recv, nodes, nil)
	}
	if m.Owner == f.c.classes["Comparable"] {
		codes := make([]ast.Expr, len(xs))
		for i, x := range xs {
			codes[i] = f.coerce(args[i], x, TAny{})
		}
		return f.rbNumCall(n, m, f.coerce(n, recv, TAny{}), codes)
	}
	if tw := f.overload(e, recv.typ, nodes); tw != nil && len(args) == 1 && classTwins(m.Name) {
		return f.callEntry(n, e, recv, nodes, nil) // `13[2.1]` is Integer's __idx_float: the twin for the argument's class (decision 12)
	}
	fe := f.c.classes["Float"].lookup(m.Name)
	if fe == nil || len(fe.M.Params) != len(args) {
		f.errorf(n, "%s#%s with an Integer and a Float is not supported", classOf(recv.typ).RubyName, m.Name)
	}
	widen := func(x expr) expr {
		if isClass(x.typ, "Integer") {
			return expr{x: goCall("Float", "", xOf(x)), typ: f.cls("Float")}
		}
		return x
	}
	for i, x := range xs {
		nodes[i] = &exprNode{Node: args[i], e: widen(x)}
	}
	return f.callEntry(n, fe, widen(recv), nodes, nil)
}

// ordersBy reports a core class's own `<`, `<=`, `>`, `>=`, `between?` or `clamp` on values of type t, which MRI fails with "comparison of Float
// with nil failed" (ArgumentError) where any other operator's argument is a TypeError (decision 629).
func ordersBy(m *Method, t Type) bool {
	if m == nil || m.File == nil || !m.File.isPrelude() {
		return false
	}
	switch m.Name {
	case "<", "<=", ">", ">=", "between?", "clamp":
	default:
		return false
	}
	tc, ok := t.(TClass)
	return ok && len(tc.Args) == 0 && tc.C.File != nil && tc.C.File.isPrelude() && (m.Owner == tc.C || m.Owner.RubyName == "Comparable")
}

// cmpArg is x as an ordering operator's argument of class t: rbAsSlow reads the "cmp " as the error to raise.
func cmpArg(goT string, x ast.Expr, t Type) ast.Expr {
	return goCall("rbAs", "["+goT+"]", x, strLit("cmp "+t.String()))
}

// untypedOrder is `x > v` on a core value with v untyped, v checked as ordersBy says.
func (f *fctx) untypedOrder(recv expr, e *entry, args []parser.Node, block parser.Node) []parser.Node {
	if f.pass != 2 || len(args) == 0 || block != nil || !ordersBy(e.M, recv.typ) || slices.ContainsFunc(args, isSplat) {
		return args
	}
	out := make([]parser.Node, len(args))
	for i, n := range args {
		a := f.plainAny(n, f.genExpr(n, recv.typ))
		if isAny(a.typ) && !isUnknown(a.typ) && !isNilIdent(a.x) {
			a = expr{x: cmpArg(f.c.goType(recv.typ), xOf(a), recv.typ), typ: recv.typ}
		}
		out[i] = &exprNode{Node: n, e: a}
	}
	return out
}

// numAnyOps are a number's methods whose result's class follows an argument known only at run time (`10 + json["price"]`):
// true where it does, false where the method's own result type holds for every number.
var numAnyOps = map[string]bool{
	"+": true, "-": true, "*": true, "/": true, "%": true, "**": true, "pow": true, "modulo": true, "remainder": true, "divmod": true, "quo": true, "coerce": true, "clamp": true,
	"<": false, "<=": false, ">": false, ">=": false, "<=>": false, "div": false, "fdiv": false, "between?": false,
}

// numAnyOp reports a call of m on a number of class rc that an untyped argument sends through the receiver's dynamic
// wrapper, and whether the result is then untyped (decision 610). A Float computes with any real number as a Float, so
// only Comparable's methods, which hand an argument back, ask there; a program that requires bigdecimal asks for each,
// as the argument may be one (decision 142). Code generation and the type graph both ask it.
func (c *Compiler) numAnyOp(m *Method, rc *Class) (untyped, ok bool) {
	if numLevel(rc) < 0 || m.File == nil || !m.File.isPrelude() || m.Block != nil {
		return false, false
	}
	if c.classes["BigDecimal"] != nil {
		switch rc.Name {
		case "BigDecimal": // the others take an untyped argument themselves
			return m.Name == "fdiv", m.Name == "fdiv" || m.Name == "<=>"
		case "Float":
			untyped, ok = numAnyOps[m.Name]
			return untyped || m.Name == "fdiv", ok
		}
	}
	if untyped, ok = numAnyOps[m.Name]; !ok || rc.Name != "Integer" && rc.Name != "Bignum" && rc.Name != "Rational" && m.Name != "clamp" && m.Name != "between?" {
		return false, false
	}
	return untyped, true
}

// numericAny is a number's method given an untyped argument: MRI picks the arithmetic by the argument's class, so the
// receiver's dynamic wrapper does (decision 610; the Integer parameter would cut a Float). Arguments are generated once
// and handed back as exprNodes when it declines.
func (f *fctx) numericAny(n parser.Node, recv expr, e *entry, args []parser.Node, block parser.Node) (expr, []parser.Node, bool) {
	untyped, ok := f.c.numAnyOp(e.M, classOf(recv.typ))
	if _, one := recv.typ.(TClass); !ok || !one || block != nil || len(args) == 0 {
		return expr{}, args, false
	}
	xs, nodes := f.genNumArgs(e.M, map[string]Type{"Self": recv.typ}, args)
	if xs == nil {
		return expr{}, args, false
	}
	if !slices.ContainsFunc(xs, func(x expr) bool { return isAny(x.typ) && !isUnknown(x.typ) }) {
		return expr{}, nodes, false
	}
	f.c.resolveMethod(e.M)
	name := e.M.Name
	if name == "pow" && len(args) == 1 {
		name = "**" // Float has no pow for the wrapper to hand a Float to
	}
	r := f.genDynCall(n, withNode(f.coerce(n, recv, TAny{}), TAny{}), name, nodes)
	if untyped {
		return r, nil, true
	}
	t := subst(e.M.Ret, map[string]Type{"Self": recv.typ})
	return withNode(f.coerce(n, r, t), t), nil, true
}

// gemIntCmp is gem code's `i < x` with an untyped or union x.
func (f *fctx) gemIntCmp(recv expr, e *entry, args []parser.Node) (expr, bool) {
	if op, ok := intCmpOps[e.M.Name]; ok && len(args) == 1 && f.lenient() && isClass(recv.typ, "Integer") && anyOrUnion(f.probeType(args[0], nil)) {
		// gem code: an Integer against an untyped value that is a Float when it runs compares as numbers, where the
		// implicit conversion truncated it or raised (prism's `common_whitespace < result`, Float::MAX; decision 496)
		x := f.genExpr(args[0], nil)
		return expr{x: goCall("rbIntCmpAny", "", &ast.BasicLit{Kind: token.CHAR, Value: "'" + string(op) + "'"}, recv.x, f.coerce(args[0], x, TAny{})), typ: f.cls("Boolean")}, true
	}
	return expr{}, false
}

// anyOrUnion reports an untyped value or a union (a local written a Float and an Integer).
func anyOrUnion(t Type) bool {
	_, u := t.(TUnion)
	return u || isAny(t)
}

// intCmpOps are Integer's ordering operators and rbIntCmpAny's code for each.
var intCmpOps = map[string]byte{"<": '<', "<=": 'l', ">": '>', ">=": 'g'}

// rbNumCall calls Comparable method m with Self = rbNum, one Go type for
// Integer and Float values (recv and args are untyped Go code).
func (f *fctx) rbNumCall(n parser.Node, m *Method, recv ast.Expr, args []ast.Expr) expr {
	boxed := make([]ast.Expr, 0, 1+len(args))
	for _, a := range append([]ast.Expr{recv}, args...) {
		boxed = append(boxed, &ast.CompositeLit{Type: id("rbNum"), Elts: []ast.Expr{a}})
	}
	return f.rbNumCallOf(n, m, boxed)
}

func (f *fctx) rbNumCallOf(n parser.Node, m *Method, boxed []ast.Expr) expr {
	code := ast.Expr(callOf(&ast.IndexExpr{X: goExpr(freeFuncName(m)), Index: ast.NewIdent("rbNum")}, boxed...))
	if v, ok := m.Ret.(TVar); ok && v.Name == "Self" {
		return expr{x: selX(code, "v"), typ: TAny{}}
	}
	if m.generic() || mentionsVar(m.Ret) {
		f.errorf(n, "%s with an Integer and a Float is not supported", m.Name)
	}
	return expr{x: code, typ: m.Ret}
}

// clampMixed is `x.clamp(1..3.5)`: a number and a Range whose ends are not all of its class, compared as rbNums; the answer
// may be an end, so it is untyped (decision 635).
func (f *fctx) clampMixed(n parser.Node, recv expr, m *Method, args []parser.Node, block parser.Node) (expr, bool) {
	if m.Name != "clamp" || m.Owner != f.c.classes["Comparable"] || !isNumeric(recv.typ) || len(args) != 1 || block != nil || isSplat(args[0]) {
		return expr{}, false
	}
	tw := m.Owner.lookup("__clamp_1").M
	f.c.resolveMethod(tw)
	if !clampMixes(f.probeType(args[0], nil), recv.typ) {
		return expr{}, false
	}
	r := f.genExpr(args[0], nil)
	return f.rbNumCallOf(n, tw, []ast.Expr{&ast.CompositeLit{Type: id("rbNum"), Elts: []ast.Expr{f.coerce(n, recv, TAny{})}}, goCall("rbNumRange", "", xOf(r))}), true
}

// clampHeld is clamp on an object of a subclass of String, Time, ...: it answers the object or a bound, each of its own
// class, so it runs on rbNum and is untyped.
func (f *fctx) clampHeld(n parser.Node, recv expr, e *entry, args []parser.Node, block parser.Node) (expr, bool) {
	rc := classOf(recv.typ)
	if e.M.Name != "clamp" || e.Owner != f.c.classes["Comparable"] || rc == nil || !rc.hashBase || rc.copiesContainer() || e.Entry != rc.embedder().Super ||
		block != nil || len(args) == 0 || len(args) > 2 || slices.ContainsFunc(args, isSplat) {
		return expr{}, false
	}
	xs := []ast.Expr{f.coerce(n, recv, TAny{})}
	for _, a := range args {
		xs = append(xs, f.coerce(a, f.genExpr(a, nil), TAny{}))
	}
	if len(args) == 2 {
		return f.rbNumCall(n, e.M, xs[0], xs[1:]), true
	}
	tw := e.Owner.lookup("__clamp_1").M
	f.c.resolveMethod(tw)
	return f.rbNumCallOf(n, tw, []ast.Expr{&ast.CompositeLit{Type: id("rbNum"), Elts: []ast.Expr{xs[0]}}, goCall("rbNumRange", "", rbAsCall("Range_Any", xs[1], "Range"))}), true
}

// clampMixes reports an argument of a number's clamp that is a Range of anything but the number's own class.
func clampMixes(arg, num Type) bool {
	el := rangeElem(arg)
	return el != nil && !typeEq(el, num)
}

// isFloatInfinity is the constant Float::INFINITY.
func isFloatInfinity(n parser.Node) bool {
	cp, ok := n.(*parser.ConstantPathNode)
	if !ok || cp.Name == nil || *cp.Name != "INFINITY" {
		return false
	}
	p, ok := cp.Parent.(*parser.ConstantReadNode)
	return ok && p.Name == "Float"
}

// lastArg is the call's last argument, nil for none.
func lastArg(args []parser.Node) parser.Node {
	if len(args) == 0 {
		return nil
	}
	return args[len(args)-1]
}

// userDefinesCoerce reports a non-prelude class defining coerce itself (memoized, as ownCoerce).
func (c *Compiler) userDefinesCoerce() bool {
	return c.coerceUser.get(func() bool {
		return slices.ContainsFunc(c.classList, func(k *Class) bool {
			return k.File != nil && !k.File.isPrelude() && k.Methods["coerce"] != nil
		})
	})
}

// coerceOp is an operator a number sends through its argument's coerce (decision 545); ceildiv only where withDiv.
func coerceOp(name string, withDiv bool) bool {
	return towerOps[name] && name != "step" || coerceBitOps[name] || withDiv && name == "ceildiv"
}
