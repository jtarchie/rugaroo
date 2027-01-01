package compiler

import (
	"fmt"
	"go/ast"
	"slices"
	"strconv"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// coerce converts e to the representation of type `to`.
func (f *fctx) coerce(n parser.Node, e expr, to Type) ast.Expr {
	if f.lenient() && isVoid(e.typ) && !isNil(e.typ) && to != nil && !isVoid(to) && !noGo(e.x) && !e.noreturn && !e.stmt {
		// a gem's value of a void call (`yield self` where the block was typed void): the call runs, its value is nil (decision 244)
		f.emitExprStmt(n, e)
		e = expr{x: leaf("nil"), typ: TNil{}}
	}
	if to != nil && !isVoid(to) {
		f.checkVoidUse(n, e)
	}
	if isClass(e.typ, "NilClass") && isAny(to) && !e.lit && !isNilIdent(e.x) {
		// a reopened NilClass's `self` (liquid's `def to_liquid = self`) is a typed nil pointer: boxed, it would not be nil
		return goCall("rbNilAny", "", nodeOf(e))
	}
	if isNilIdent(e.x) && valOpt(to) { // a nil relabeled as Integer? (`@x = nil #: Integer?`): rbOpt's zero (decision 396)
		return &ast.CompositeLit{Type: f.c.goTypeX(to), Elts: []ast.Expr{}}
	}
	f.convDepth++
	defer func() { f.convDepth-- }() // a compile error unwinds through here
	if call, ok := n.(*parser.CallNode); ok && f.m == nil && f.lenient() && isAny(to) && isFresh(call) && isClass(e.typ, "Array") {
		if tc, _ := e.typ.(TClass); len(tc.Args) == 1 && !isAny(tc.Args[0]) {
			// a gem's `set :add_charset, %w[a b].map { }`, a setting it later appends a Regexp to: MRI's Array holds anything (decision 603)
			return goCall("any", "", goCall("rbAnyArray", "", nodeOf(e)))
		}
	}
	f.c.noteProcInto(e.typ, to)
	x := f.coerce0(n, e, to)
	if f.lenient() && f.pass == 2 && sameSrc(x, e.x) {
		x = f.goTypeGuardX(n, e, to)
	}
	if f.convDepth == 1 {
		f.vetoOpenIvar(n, e, to)
		f.noteCodegen(n, e, to, x)
	}
	return x
}

// goTypeGuard converts what gem code passes unconverted although its Go type is not the wanted one, where rugaroo's
// lenient typing let it through (decision 172): checked at run time, as MRI would fail there.
func (f *fctx) goTypeGuardX(n parser.Node, e expr, to Type) ast.Expr {
	if to == nil || isVoid(to) || isVoid(e.typ) || e.noreturn || isNilIdent(e.x) || e.lit {
		return nodeOf(e)
	}
	from, want := f.c.goType(e.typ), f.c.goType(to)
	if from == want || want == "any" || from == "" || want == "" {
		return nodeOf(e)
	}
	switch t := to.(type) {
	case TStrBuf: // code X: only strCoerce changes a flavor
		f.strErrorf(n, "mutable String flow not followed: %s -> %s (decision 543)", e.typ, to)
	case TVar:
		if st, ok := f.selfType.(TVar); t.Name == "Self" && ok && st.Name == "Self" { // only inside a generic method body
			return &ast.TypeAssertExpr{X: goCall("any", "", nodeOf(e)), Type: ast.NewIdent("Self")}
		}
		if from == "any" && t.Name != "Self" {
			return f.noteConv(n, rbAsCall(want, nodeOf(e), t.Name))
		}
		if t.Name != "Self" && want == t.Name { // a concrete value where a method type parameter is wanted (a Hash arm's pair as Item): checked at run time
			return f.noteConv(n, rbAsCall(want, goCall("any", "", nodeOf(e)), t.Name))
		}
	case TOpt:
		src := reparsed(e)
		if isOpt(e.typ) {
			src = f.c.optAny(e.x, e.typ)
		} else if from != "any" {
			return nodeOf(e)
		}
		return f.noteConv(n, f.c.optOf(t.Elem, src))
	case TClass:
		if from == "any" {
			return f.noteConv(n, rbAsCall(want, nodeOf(e), t.String()))
		}
		if _, ok := e.typ.(TTuple); ok && t.C.RubyName != "Array" {
			// a Hash arm's `|pair|` where a String is wanted (Homebrew's `depends_on.formula.map { |f| Dependency.new f }` on
			// an untyped receiver): an Array there, raising if that arm runs (decision 258)
			return f.noteConv(n, rbAsCall(want, f.coerceToAny(e), t.String()))
		}
	case TAny, TFunc, TNil, TTuple, TUnion, TVoid:
		if from == "any" && !isUnion(to) {
			return f.noteConv(n, rbAsCall(want, nodeOf(e), to.String()))
		}
	}
	return nodeOf(e)
}

func (f *fctx) coerce0(n parser.Node, e expr, to Type) ast.Expr {
	if to == nil || isVoid(to) && !isNil(to) {
		return nodeOf(e)
	}
	if e.noreturn { // `f(raise "x")`: a func literal ending in panic is a value of any type to Go
		return leaf("func() " + f.c.goType(to) + " {\n" + e.src() + "\n}()")
	}
	e = f.valueOf(e)
	if typeEq(e.typ, to) {
		return nodeOf(e)
	}
	if code, ok := f.strCoerceIf(n, e, to); ok {
		return code
	}
	f.checkProcShape(n, e, to)
	if e.view != nil && isAny(to) {
		return e.view // the value itself, not a converted copy
	}
	// `untyped?` is just untyped: its nil is Ruby's nil.
	if o, ok := e.typ.(TOpt); ok && isAny(o.Elem) {
		e = withNode(goCall("Opt", "", nodeOf(e)), TAny{})
		if isAny(to) {
			return nodeOf(e)
		}
	}
	if isClass(e.typ, "Bignum") && takesInteger(to) { // `io.gets(2**128)`: MRI's RangeError, raised where it converts (decision 372)
		e = expr{x: goCall("rbBignumToInt", "", xOf(e)), typ: f.cls("Integer")}
	}
	if f.checksSelf(e, to) {
		return f.noteConv(n, rbAsCall("Self", f.coerceToAny(e), "self's class"))
	}
	if u, ok := e.typ.(TUnion); ok {
		if x, done := f.coerceFromUnion(n, e, u, to); done {
			return leafOr(x)
		}
	}
	switch to := to.(type) {
	case TUnion:
		return f.coerceToUnion(n, e, to)
	case TAny:
		return f.coerceToAny(e)
	case TOpt:
		return f.coerceToOpt(n, e, to)
	case TClass:
		return f.coerceClass(n, e, to)
	case TVar:
		return f.coerceToVar(n, e, to)
	case TTuple:
		return f.coerceToTuple(n, e, to)
	case TFunc:
		// an untyped value where a proc is wanted (a splatted `[lambda]` of untyped elements): checked at run time
		// rather than left as an `any` Go will not take (decision 566)
		if isAny(e.typ) && !isNilIdent(e.x) && !e.lit {
			return f.noteConv(n, rbAsCall(f.c.goType(to), nodeOf(e), to.String()))
		}
	case TNil, TVoid: // converted by the general rules below
	case TStrBuf: // strCoerceIf decided it
	}
	return nodeOf(e)
}

// coerceToTuple converts e to the tuple to: an Array or untyped value by rbAs, a tuple of other element types element by element.
func (f *fctx) coerceToTuple(n parser.Node, e expr, to TTuple) ast.Expr {
	if isAny(e.typ) || isClass(e.typ, "Array") { // `T.cast(pair, [A, B])`: an Array (or untyped holding one) as a tuple (rbAs, decision 22)
		return f.noteConv(n, rbAsCall(f.c.goType(to), f.coerceToAny(e), to.String()))
	}
	if from, ok := e.typ.(TTuple); ok && len(from.Elems) == len(to.Elems) && f.c.goType(from) != f.c.goType(to) {
		// `T.cast(pair, [T::Array[Formula], ...])` of a `[Array[Formula | Keg], ...]`: each element converts
		t := f.newTmp()
		f.define(goExpr(t), nodeOf(e))
		codes := make([]ast.Expr, len(to.Elems))
		for i := range to.Elems {
			el := expr{x: selX(goExpr(t), "F"+strconv.Itoa(i)), typ: from.Elems[i]}
			if f.c.goType(from.Elems[i]) != f.c.goType(to.Elems[i]) { // a cast may narrow: checked at run time, as from untyped
				el = expr{x: f.coerceToAny(el), typ: TAny{}}
			}
			codes[i] = f.coerce(n, el, to.Elems[i])
		}
		return &ast.CompositeLit{Type: f.c.goTypeX(to), Elts: codes}
	}
	switch from := e.typ.(type) {
	case TClass, TNil: // `{a: 1}.count(:a)`: a Symbol is no pair
		if e.lit || !f.lenient() && !f.nilAsZero() {
			f.errorf(n, "%s where %s is expected", e.typ, to)
		}
	case TTuple:
		if !f.lenient() && len(from.Elems) != len(to.Elems) {
			f.errorf(n, "%s where %s is expected", e.typ, to)
		}
	case TAny, TFunc, TOpt, TStrBuf, TUnion, TVar, TVoid:
	}
	return nodeOf(e)
}

// coerceToAny boxes e as untyped code sees it.
func (f *fctx) coerceToAny(e expr) ast.Expr {
	switch {
	case isOpt(e.typ) && isNilIdent(e.x): // `T.let(nil, T.nilable(X))`: Opt(nil) could not infer its T
		return leaf("nil")
	case isOpt(e.typ):
		switch e.typ.(TOpt).Elem.(type) {
		case TStrBuf: // code D; strCoerce refuses this first, and coerceToAny has no node to name
			panic(compileError{proof: true, msg: "a mutable String (appended to through an alias, decision 543) reaches an untyped value here, which rugaroo does not follow; pass a copy (`.dup`) or annotate the value `#: String`"})
		case TVar, TOpt: // E? with E = T?: Opt leaves the inner box
			return goCall("rbElem", "", goCall("Opt", "", xOf(e)))
		case TAny, TClass, TFunc, TNil, TTuple, TUnion, TVoid: // a plain T?: Opt boxes it below
		}
		return f.c.optAny(nodeOf(e), e.typ)
	case e.lit:
		return goCall(f.c.goType(e.typ), "", nodeOf(e))
	}
	if _, ok := e.typ.(TTuple); ok {
		return methodCall(nodeOf(e), "_ToAny") // untyped code sees an Array (decision 22)
	}
	if leafRecv(e.typ) && !isIdent(e.x, "self") && !e.typ.(TClass).C.byValue { // self is never nil; a value is never nil (decision 441)
		return goCall("rbPtrAny", "["+e.typ.(TClass).C.Name+"]", nodeOf(e))
	}
	return nodeOf(e)
}

// coerceToVar is e as a type variable's value: as it is, or asserted in gem code.
func (f *fctx) coerceToVar(n parser.Node, e expr, to TVar) ast.Expr {
	if isNil(e.typ) && to.Name != "Self" && f.m != nil && setterName(f.m.Name) && f.nilAsZero() {
		return goZero(f.c.goType(to))
	}
	if ec, ok := e.typ.(TClass); ok && to.Name == "Self" && f.lenient() && ec.C.isStruct() { // a gem's `self.class.new(...)` as self's type
		return &ast.TypeAssertExpr{X: goCall("any", "", nodeOf(e)), Type: ast.NewIdent("Self")}
	}
	if _, void := e.typ.(TVoid); !void && to.Name != "Self" && f.c.goType(to) == to.Name && !isNilIdent(e.x) { // a concrete value (a gem's untyped one too) for a type parameter in scope (Hash's V): checked at run time, decision 20
		from := f.c.goType(e.typ)
		if from == "any" && (f.lenient() || isAny(e.typ)) {
			return f.noteConv(n, rbAsCall(to.Name, nodeOf(e), to.Name))
		}
		if from != "any" && from != to.Name && from != "" {
			return f.noteConv(n, rbAsCall(to.Name, f.coerceToAny(e), to.Name))
		}
	}
	return nodeOf(e)
}

// coerceToUnion is coerce into a union (decision 150): a member's value is
// already one (boxed as untyped code sees it, but a tuple keeps its Go type
// so a member switch finds it), an untyped value is checked at run time,
// and anything else is a compile error.
func (f *fctx) coerceToUnion(n parser.Node, e expr, to TUnion) ast.Expr {
	if m := bignumMember(e, to); m != nil { // a Bignum member holds the union's Integers (decision 372)
		return f.coerce(n, e, m)
	}
	switch t := e.typ.(type) {
	case TStrBuf: // code U
		f.strErrorf(n, "a String appended to through an alias (decision 543) is held in %s here, which mutable Strings do not support yet; keep the String in its own variable", to)
	case TAny:
		return f.noteConv(n, goCall(f.c.unionFn(to), "", nodeOf(e)))
	case TUnion:
		if fits(t, to) {
			if f.sameGoMembers(t, to) {
				return nodeOf(e)
			}
			// a member of another instantiation (Array[Integer] into Array[untyped]):
			// the target's checker converts it, or its type switch misses it
			return goCall(f.c.unionFn(to), "", nodeOf(e))
		}
		if f.lenient() { // a gem's wider union: checked on arrival, as its other unions are (decisions 233, 241)
			return f.noteConv(n, goCall(f.c.unionFn(to), "", nodeOf(e)))
		}
	case TNil:
		if fits(t, to) || f.lenient() { // a gem's nil where its sig says non-nil: passed on, as MRI without Sorbet's run-time checks (decision 241)
			return leaf("nil")
		}
	case TTuple:
		if fits(t, to) {
			return goCall("any", "", nodeOf(e))
		}
	case TVar:
		return f.varToUnion(n, e, t, to)
	case TClass, TFunc, TOpt, TVoid:
		if fitsValue(e, to) || e.lit && slices.ContainsFunc(to.Members, func(m Type) bool { return fitsValue(e, m) }) {
			if e.lit && isClass(e.typ, "Integer") && !slices.ContainsFunc(to.Members, func(m Type) bool { return isClass(m, "Integer") }) {
				e.typ = f.cls("Float") // 1 where Float | String is expected is 1.0
			}
			if m := f.instantiationMember(e.typ, to); m != nil {
				return goCall("any", "", f.coerce(n, e, m)) // a local declared with it is the union's any, not the member
			}
			if o, ok := e.typ.(TOpt); ok && f.instantiationMember(o.Elem, to) != nil {
				return goCall(f.c.unionFn(to), "", f.coerce(n, e, TAny{})) // nil, or the element converted
			}
			return f.coerce(n, e, TAny{})
		}
		for _, m := range to.Members { // through the first member e converts to (decision 179)
			if mc, ok := m.(TClass); ok {
				if x, ok := f.implicitConvX(n, e, mc); ok {
					return f.coerce(n, expr{x: leafOr(x), typ: mc}, to)
				}
			}
		}
		if f.lenient() { // a gem's other union, or a T? where nil is not a member: checked on arrival (decisions 225, 233)
			return goCall(f.c.unionFn(to), "", f.coerce(n, e, TAny{}))
		}
	}
	return f.unionMismatch(n, e, to)
}

// sameGoMembers reports whether every member of from is held in to as the
// same Go type, so a value of from is already one of to's switch cases.
func (f *fctx) sameGoMembers(from, to TUnion) bool {
	goT := func(m Type) string {
		if isNil(m) {
			return "nil"
		}
		return f.c.goType(m)
	}
	return !slices.ContainsFunc(from.Members, func(m Type) bool {
		g := goT(m)
		return !slices.ContainsFunc(to.Members, func(t Type) bool { return goT(t) == g })
	})
}

// instantiationMember is the member of u a generic value of another
// instantiation fits (Array[Integer] for Array[untyped]): it must be
// converted to that member's Go type, or the member switch misses it. nil
// when a member already has t's Go type, or none is t's class.
func (f *fctx) instantiationMember(t Type, u TUnion) Type {
	tc, ok := t.(TClass)
	if !ok || len(tc.Args) == 0 {
		return nil
	}
	g := f.c.goType(t)
	if slices.ContainsFunc(u.Members, func(m Type) bool { return f.c.goType(m) == g }) {
		return nil
	}
	for _, m := range u.Members {
		if mc, ok := m.(TClass); ok && mc.C == tc.C && memberFits(t, m) {
			return m
		}
	}
	return nil
}

// coerceFromUnion is coerce out of a union (decision 150). Untyped code
// gets the value as it is; a type every member fits gets it asserted; a
// Boolean position tests truthiness, as for untyped. Anything else needs
// the union narrowed first, as T? does (decision 20). done is false when
// the target is a union, which coerceToUnion handles.
func (f *fctx) coerceFromUnion(n parser.Node, e expr, u TUnion, to Type) (ast.Expr, bool) {
	switch to := to.(type) {
	case TStrBuf: // code U: a union never holds a mutable String, so its String member is a plain one
		f.strErrorf(n, "a String appended to through an alias (decision 543) is held in %s here, which mutable Strings do not support yet; keep the String in its own variable", u)
	case TUnion:
		return nil, false
	case TAny, TVar, TNil: // nil is an any too: a local first typed nil takes the value as it is, as for T?
		if slices.ContainsFunc(u.Members, func(m Type) bool { _, ok := m.(TTuple); return ok }) {
			return goCall(f.c.unionFn(u)+"Out", "", xOf(e)), true
		}
		return nodeOf(e), true
	case TClass:
		if to.C.RubyName == "Boolean" {
			return goCall("Boolean", "", goCall("rbTruthy", "", nodeOf(e))), true
		}
		if fits(u, to) {
			if f.c.goType(to) == "any" {
				return nodeOf(e), true
			}
			if x, ok := f.unionToValueBaseX(e, u, to); ok {
				return leafOr(x), true
			}
			if f.c.reinstantiates(u, to) {
				return f.noteConv(n, rbAsCall(f.c.goType(to), nodeOf(e), to.String())), true
			}
			return &ast.TypeAssertExpr{X: nodeOf(e), Type: leaf(f.c.goType(to))}, true
		}
	case TOpt:
		if fits(u, to) {
			return f.noteConv(n, f.c.optOf(to.Elem, nodeOf(e))), true
		}
	case TFunc, TTuple, TVoid:
	}
	if f.lenient() { // a gem's union where one member is wanted: checked at run time (decision 172)
		if c, ok := to.(TClass); ok {
			return f.noteConv(n, rbAsCall(f.c.goType(c), nodeOf(e), c.String())), true
		}
		if o, ok := to.(TOpt); ok {
			return f.noteConv(n, f.c.optOf(o.Elem, nodeOf(e))), true
		}
	}
	f.errorf(n, "%s where %s is expected; narrow it first (`is_a?`, `case`/`when`, `if x`)", u, to)
	return nil, true
}

// checksSelf reports a module method's untyped or union value wanted as self's own type, checked at run time (decision 629).
func (f *fctx) checksSelf(e expr, to Type) bool {
	return isSelfVar(to) && isSelfVar(f.selfType) && (isAny(e.typ) || isUnion(e.typ)) && !isNilIdent(e.x) && !f.lenient()
}

// reinstantiates reports whether u holds to's container with other type arguments (Hash[Symbol, String] beside the
// Hash[Symbol, untyped] wanted): Go's assertion would panic on it, so it converts, and that is a copy (decision 629).
func (c *Compiler) reinstantiates(u TUnion, to TClass) bool {
	return len(to.Args) > 0 && slices.ContainsFunc(u.Members, func(m Type) bool {
		mc, ok := m.(TClass)
		return ok && mc.C == to.C && c.goType(m) != c.goType(to)
	})
}

// unionToValueBase is a union with subclasses of a core value class where that class is wanted (rainbow's
// `Presenter | NullPresenter` as a String, decision 444): each subclass member gives its embedded base value, which a
// plain assertion to the base's Go type would not find.
func (f *fctx) unionToValueBaseX(e expr, u TUnion, to TClass) (ast.Expr, bool) {
	if to.C.GoType == "" || !slices.ContainsFunc(u.Members, func(m Type) bool { mc, ok := m.(TClass); return ok && mc.C != to.C && mc.C.Super == to.C }) {
		return nil, false
	}
	gt := f.c.goType(to)
	as := func(x ast.Expr) ast.Expr { // a member's Hash[any, any] where a type parameter's Hash[any, V] is wanted is converted
		if len(to.Args) > 0 {
			return rbAsCall(gt, x, to.String())
		}
		return x
	}
	var cases []ast.Stmt
	for _, m := range u.Members {
		mc, ok := m.(TClass)
		if !ok || mc.C == to.C {
			continue
		}
		if mc.C.Super != to.C {
			return nil, false
		}
		cases = append(cases, caseOf(xs(typeX(f.c.goType(m))), retX(as(embeddedSuper(mc.C, ast.NewIdent("v_"))))))
	}
	rest := assertX(id("v_"), gt)
	if len(to.Args) > 0 {
		rest = as(id("v_"))
	}
	cases = append(cases, caseOf(nil, retX(rest)))
	return callOf(blockLit("() "+gt, typeSwitch("v_", xOf(e), cases...))), true
}

// truthinessX is a value where a Boolean is expected that is not one: Ruby tests truthiness.
func (f *fctx) truthinessX(e expr) (ast.Expr, bool) {
	switch {
	case isAny(e.typ):
		return goCall("Boolean", "", goCall("rbTruthy", "", nodeOf(e))), true // Ruby conditions test truthiness
	case isOpt(e.typ):
		return goCall("Boolean", "", optTruthy(e.x, e.typ)), true // a predicate block's `seen.add?(x)`
	case isTuple(e.typ): // `xs.each_with_index.select { |pair| pair }`: an Array is truthy
		return goCall("Boolean", "", goCall("rbTruthy", "", f.coerceToAny(e))), true
	case f.lenient() && !isClass(e.typ, "Boolean") && !isVoid(e.typ):
		// gem code: a predicate block's value is its truthiness (Homebrew's `select { |var| ENV.fetch(var) }`)
		return goCall("Boolean", "", goCall("rbTruthy", "", f.coerceToAny(e))), true
	}
	return nil, false
}

// coerceIntoClass is the untyped value converted (rbAs also converts an Array/Hash of another instantiation, rbConv), or a
// tuple as an Array.
func (f *fctx) coerceIntoClass(n parser.Node, e expr, to TClass) (ast.Expr, bool) {
	if isAny(e.typ) {
		return f.noteConv(n, rbAsCall(f.c.goType(to), nodeOf(e), to.String())), true
	}
	if tt, ok := e.typ.(TTuple); ok && to.C.RubyName == "Array" && len(to.Args) == 1 {
		return f.tupleIntoArrayX(n, e, tt, to), true
	}
	return nil, false
}

// checkProcShape: a Proc of another shape is another Go func type, with no conversion between them (decision 416).
func (f *fctx) checkProcShape(n parser.Node, e expr, to Type) {
	ef, ok := stripOpt(e.typ).(TFunc)
	if !ok {
		return
	}
	if tf, ok := stripOpt(to).(TFunc); ok && f.c.goType(ef) != f.c.goType(tf) {
		f.errorf(n, "a Proc %s where a Proc %s is expected; their parameters or result differ", ef, tf)
	}
}

// tupleIntoArray is a tuple where an Array is expected: an Array of its fields when each fits the element type, else a
// compile error (net-ftp's `host.split(".") + port.divmod(256)`, an [Integer, Integer] for Array[String]: gem code then
// calls + at run time, decision 416). Go would reject the tuple as it is.
func (f *fctx) tupleIntoArrayX(n parser.Node, e expr, tt TTuple, to TClass) ast.Expr {
	et := to.Args[0]
	tmp := f.newTmp()
	f.define(goExpr(tmp), nodeOf(e))
	parts := make([]ast.Expr, len(tt.Elems))
	for i, el := range tt.Elems {
		if !isAny(et) && !fitsValue(expr{typ: el}, et) {
			f.errorf(n, "%s where %s is expected", e.typ, to)
		}
		parts[i] = f.coerce(n, expr{x: selX(goExpr(tmp), "F"+strconv.Itoa(i)), typ: el}, et)
	}
	return arrayLit(f.c.goType(et), parts)
}

// checkTypeParamWhereClass: a Go type parameter is no concrete type, so go build would reject the pass; in user code it is the compile error, and decision 503's retry then keeps the first one.
func (f *fctx) checkTypeParamWhereClass(n parser.Node, e expr, to TClass) {
	if _, pair := e.typ.(TTuple); pair && f.pass == 2 && !f.lenient() && scalarClass[to.C.RubyName] { // nor has it a pair where a number or an Enumerator is wanted (lenient code checks it at run time: goTypeGuardX)
		f.errorf(n, "%s where %s is expected", e.typ, to)
	}
	tv, ok := e.typ.(TVar)
	moduleSelf := ok && tv.Name == "Self" && f.owner != nil && f.owner.IsModule && to.C.GoType != "" // no includer of a user module is an Integer or a String
	if !ok || tv.Name == "Self" && !moduleSelf || f.pass != 2 || f.f == nil || f.f.isPrelude() || f.c.gemFile(f.f) || f.c.goType(to) == "any" {
		return
	}
	f.errorf(n, "%s where %s is expected", e.typ, to)
}

// coerceClass is coerce to a class type.
func (f *fctx) coerceClass(n parser.Node, e expr, to TClass) ast.Expr {
	if to.C.universal && e.lit {
		return f.coerce(n, e, TAny{}) // Object is Go any: "a" must box as String, not string
	}
	if to.C.RubyName == "Boolean" {
		if x, ok := f.truthinessX(e); ok {
			return leafOr(x)
		}
	}
	if x, ok := f.coerceIntoClass(n, e, to); ok {
		return leafOr(x)
	}
	if code, ok := bignumConv(e, to); ok {
		return code
	}
	// Go instantiations are invariant: Array[Integer] where
	// Array[untyped] (or back, or Array[Numeric]: decision 385) is expected is a converted copy.
	if converts(to) && (sameButUntyped(e.typ, to) || widerInstance(e.typ, to)) && f.c.goType(e.typ) != f.c.goType(to) {
		return f.noteConv(n, rbAsCall(f.c.goType(to), nodeOf(e), to.String()))
	}
	if code, ok := f.lenientClass(n, e, to); ok {
		return code
	}
	if isOpt(e.typ) {
		return f.optWhereClass(n, e, to)
	}
	if isNil(e.typ) && f.nilAsZero() {
		return goZero(f.c.goType(to))
	}
	if isNil(e.typ) {
		f.errorf(n, "nil where %s is expected", to)
	}
	if x, ok := f.selfConvX(n, e, to); ok {
		return leafOr(x)
	}
	if l := f.leafSelf(e, to.C); !sameSrc(l.x, e.x) {
		return xOf(l)
	}
	f.checkTypeParamWhereClass(n, e, to)
	if x, ok := f.selfWhereClass(e, to); ok {
		return x
	}
	if isClass(to, "Integer") && isClass(e.typ, "Float") {
		if f.pass == 2 { // earlier passes may still widen the target
			f.errorf(n, "Float where Integer is expected; convert it (to_i, round, floor)")
		}
	} else if !fitsValue(e, to) {
		if x, ok := f.implicitConvX(n, e, to); ok {
			return leafOr(x)
		}
		f.errorf(n, "%s where %s is expected", e.typ, to)
	}
	if isAbstract(to) { // Go any: literals need wrapping, as for untyped
		return f.coerce(n, e, TAny{})
	}
	if ec, ok := e.typ.(TClass); ok && ec.C.hashBase && ec.C.embedder().Super == to.C { // a @go_type subclass where its base is wanted: the embedded base
		f.noteHeldAsBase(ec.C)
		if in, ok := containerInst(ec); ok && f.c.goType(in) != f.c.goType(to) { // Array[any] inside, Array[String] wanted (`["a"] + my_array`, Homebrew's NamedArgs < Array with a fixed Elem): converted at run time
			return callOf(&ast.IndexExpr{X: leaf("rbAs"), Index: f.c.goTypeX(to)}, goCall("any", "", embeddedSuper(ec.C, e.x)), strLit(to.String()))
		}
		return embeddedSuper(ec.C, e.x)
	}
	return nodeOf(e)
}

// selfWhereClass is a gem's self, or a class method's own instance, where a class is wanted: the container a Hash or
// Array subclass holds (hashie's `new_dash = dup; new_dash` where a Hash is declared), or the object asserted to the
// class its signature says (money's `def empty: () -> Money` answering `new(0)` in a module Money extends; decision 663).
func (f *fctx) selfWhereClass(e expr, to TClass) (ast.Expr, bool) {
	tv, ok := e.typ.(TVar)
	if !ok || !f.lenient() {
		return nil, false
	}
	if tv.Name == instanceTP && to.C.isStruct() && !to.C.universal {
		return &ast.TypeAssertExpr{X: goCall("any", "", xOf(e)), Type: goExpr(f.c.goType(to))}, true
	}
	if o := f.owner; tv.Name == "Self" && o != nil && o.hashBase && o.embedder().Super == to.C {
		return f.coerceClass(nil, expr{x: e.x, typ: TClass{C: o}}, to), true
	}
	return nil, false
}

// emptyLitEnd is strings.HasSuffix(goRender(x), "]{}"); a call's rendering ends in its parenthesis.
func emptyLitEnd(x ast.Expr) bool {
	switch v := x.(type) {
	case *ast.CallExpr:
		return false
	case *ast.Ident:
		return strings.HasSuffix(v.Name, "]{}")
	}
	return strings.HasSuffix(goRender(x), "]{}")
}

// coerceArg coerces a call argument to its parameter. A `T | untyped`
// parameter holds typed arguments to T and passes untyped ones as they are.
func (f *fctx) coerceArg(n parser.Node, a expr, p Param, env map[string]Type) ast.Expr {
	if p.Pending != "" {
		a = f.freshMixed(n, a, p.Type)
		if f.c.codegen != nil {
			saved := f.convSite
			f.convSite = argSite(p)
			defer func() { f.convSite = saved }()
		}
		f.noteWidenPending(n, a, p)
		code := f.coercePending(p, func() ast.Expr { q := p; q.Pending = ""; return f.coerceArg(n, a, q, env) })
		f.noteArgCopy(n, a, p, code)
		return code
	}
	if p.Want != nil && !isAny(a.typ) {
		f.probe(func() { f.coerce(n, a, subst(p.Want, env)) }) // for its compile errors only: its statements (a tuple's temporary) would run the argument twice
	}
	t := subst(p.Type, env)
	x := f.coerceSite(f.argLabel(p), n, a, t)
	code := x
	if c := boxedLeafOpt(p.Type, env); c != nil && !isIdent(c, "") && !isIdent(code, "nil") {
		return callOf(&ast.IndexExpr{X: id("rbBoxNil"), Index: c}, x) // a generic V? with V = *C (or CI) is Go **C (or *CI) (decisions 360, 378)
	}
	if boxedValOpt(p.Type, env) {
		if emptyLitEnd(code) {
			return &ast.Ident{Name: "nil"}
		}
		return goCall("rbOptToPtr", "", x) // a generic V? with V = Integer is Go *Integer (decision 396)
	}
	// A type variable bound to untyped gets an explicit any(...), or Go infers
	// it from the argument's own type (E = String for Array[untyped]#include?("a")).
	if _, ok := p.Type.(TVar); ok && isAny(t) && !isOpt(a.typ) && !isVoid(a.typ) && f.c.goType(a.typ) != "any" {
		return goCall("any", "", x)
	}
	// A literal for a type variable is an untyped Go constant, from which Go
	// would infer string or int, not String or Integer: name its type.
	if _, ok := p.Type.(TVar); ok && a.lit && typeEq(a.typ, t) && sameSrc(code, a.x) {
		return goCall(f.c.goType(t), "", x)
	}
	return x
}

func widerInstance(t Type, to TClass) bool {
	c, ok := t.(TClass)
	return ok && c.C == to.C && fits(t, to)
}

// converts reports whether values of t convert between instantiations
// (rbAs): Array and Hash, which every instantiation of implements
// _to_any and rbFrom.
func converts(t TClass) bool {
	return len(t.Args) > 0 && t.C.lookup("_to_any") != nil
}

// nilAsZero reports where a nil gives T's zero value instead of failing. Ivar discovery reads an ivar no write typed
// yet as nil (decision 148), and `@root = @root ? meld(@root, n) : n` passes it to meld's typed parameter: failing would
// lose the write that types @root (decision 307); discovery's output is discarded, and the emitting pass still reports
// a real nil. ponytail: a gem override typed by its parent (concurrent-ruby's CachedThreadPool#ns_initialize ends in an
// `if` that is nil on MRI) gives T's zero value where it gives nil; make the slot T? with an adapter to fix (decision 251).
func (f *fctx) nilAsZero() bool {
	return f.discover || f.lenient() && f.m != nil && f.closures == 0 && (f.m.inherited != nil || setterName(f.m.Name)) // an assignment's value is its right side, so what a writer returns is never seen (bindata's `def []=(k, v) = (super unless v.nil?)`)
}

// sameButUntyped reports whether a and b differ only where one of them is
// untyped (Hash[Symbol, Integer] and Hash[Symbol, untyped]).
func sameButUntyped(a, b Type) bool {
	if isAny(a) || isAny(b) || typeEq(a, b) {
		return true
	}
	switch a := a.(type) {
	case TStrBuf:
		return false // a leaf, as nil is (decision 543, §10.6)
	case TClass:
		b, ok := b.(TClass)
		if !ok || a.C != b.C || len(a.Args) != len(b.Args) {
			return false
		}
		for i := range a.Args {
			if !sameButUntyped(a.Args[i], b.Args[i]) {
				return false
			}
		}
		return true
	case TOpt:
		b, ok := b.(TOpt)
		return ok && sameButUntyped(a.Elem, b.Elem)
	case TAny, TFunc, TNil, TTuple, TUnion, TVar, TVoid: // the same only when typeEq, checked above
	}
	return false
}

// implicitConvs are MRI's implicit conversion protocols: a String
// parameter takes any object answering to_str, and so on (rb_convert_type).
var implicitConvs = map[string]string{"String": "to_str", "Integer": "to_int", "Array": "to_ary", "Hash": "to_hash"}

// selfConv is self converted where its class does not fit, as implicitConv does for a class: `File.basename(self)`
// in a Pathname takes its to_path (decision 289). Self is generic, so fits alone would pass it unconverted.
func (f *fctx) selfConvX(n parser.Node, e expr, to TClass) (ast.Expr, bool) {
	if !isSelfVar(e.typ) || f.owner == nil || fits(TClass{C: f.owner}, to) {
		return nil, false
	}
	return f.implicitConvX(n, e, to)
}

// implicitConv is e converted to `to` through its class's conversion
// method, chosen at compile time from e's static class (decision 179).
func (f *fctx) implicitConvX(n parser.Node, e expr, to TClass) (ast.Expr, bool) {
	from, ok := e.typ.(TClass)
	if isSelfVar(e.typ) && f.owner != nil { // self in a struct class's method: its class's protocols (a Pathname's to_path)
		from, ok = TClass{C: f.owner}, true
	}
	conv := implicitConvs[to.C.RubyName]
	if !ok || conv == "" {
		return nil, false
	}
	if conv == "to_str" && f.resolve(from, conv) == nil && f.resolve(from, "to_path") != nil {
		conv = "to_path" // a path object where a String is taken: MRI's path parameters call to_path first (rugaroo types paths as String)
	} else if from.C.GoType != "" && conv != "to_str" { // a struct class: a core value type's own rules stand (Float is not an Integer); a Pathname's to_path is a path's (decision 253), and a to_str it is given (Homebrew's `alias to_str to_s`) converts (decision 258)
		return nil, false
	}
	if f.resolve(from, conv) == nil {
		return nil, false
	}
	r := f.genMethodCall(n, e, conv, nil, nil)
	if !r.noreturn && !fitsValue(r, to) {
		return nil, false
	}
	return f.coerce(n, r, to), true
}

// structValued: t's Go values are interfaces of struct classes (a class, a union of classes, a class object) or nil.
func structValued(t Type) bool {
	switch t := t.(type) {
	case TStrBuf:
		return false // a leaf, as nil is (decision 543, §10.6)
	case TNil:
		return true
	case TClass:
		return t.C.isStruct() && !t.C.universal && len(t.C.TypeParams) == 0
	case TUnion:
		return !slices.ContainsFunc(t.Members, func(m Type) bool { return !structValued(m) })
	case TAny, TFunc, TOpt, TTuple, TVar, TVoid:
	}
	return false
}

// pairApart reports a pair and a value of a class: `h.inject(nil) { |a, b| [a, b] }`.
func pairApart(a, b Type) bool {
	_, x := a.(TTuple)
	_, y := b.(TTuple)
	return x != y && classOf(a) != classOf(b)
}

// coerceToOpt is e as a T?: nil, a T? as it is, untyped converted, else T boxed (a leaf's *C is its C?, decision 360).
func (f *fctx) coerceToOpt(n parser.Node, e expr, to TOpt) ast.Expr {
	if from, ok := e.typ.(TOpt); ok && valOpt(from) && valOpt(to) && isClass(from.Elem, "Integer") && isClass(to.Elem, "Float") {
		return goCall("rbOptFloat", "", nodeOf(e)) // as an Integer where a Float is wanted
	}
	switch {
	case isNil(e.typ):
		if valOpt(to) {
			return &ast.CompositeLit{Type: f.c.goTypeX(to), Elts: []ast.Expr{}}
		}
		return leaf("nil")
	case isOpt(e.typ):
		if f.pass != 1 && !f.lenient() && !isNilIdent(e.x) && (pairApart(stripOpt(e.typ), to.Elem) || coreApart(classOf(stripOpt(e.typ)), classOf(to.Elem))) {
			f.errorf(n, "%s where %s is expected", e.typ, to) // `c ||= b`, a Float? for a String?: Go's types differ
		}
		if valOpt(to) && !valOpt(e.typ) { // ponytail: a *T box of another class where Integer?/Float? is wanted
			return goCall("rbOptFromPtr", "", nodeOf(e))
		}
		if from, ok := e.typ.(TOpt); ok && leafOpt(from) && leafRecv(from.Elem) && leafOpt(to) && !leafRecv(to.Elem) {
			return goCall("rbIfaceOf", "["+f.c.goType(to.Elem)+"]", nodeOf(e)) // a nil *C into an interface would be a typed nil, not nil
		}
		from, _ := stripOpt(e.typ).(TClass)
		if tc, ok := to.Elem.(TClass); ok && from.C == tc.C && converts(tc) && f.c.goType(from) != f.c.goType(tc) { // another instantiation: Go has no conversion, so nil or a rebuilt container
			return f.noteConv(n, f.c.optOf(to.Elem, f.coerce(n, e, TAny{})))
		}
		return nodeOf(e)
	case isAny(e.typ):
		return f.noteConv(n, f.c.optOf(to.Elem, nodeOf(e)))
	}
	if leafOpt(to) {
		return f.coerce(n, e, to.Elem)
	}
	if valOpt(to) {
		return goCall("rbSome", "["+f.c.goType(to.Elem)+"]", f.coerce(n, e, to.Elem))
	}
	return goCall("Ref", "["+f.c.goType(to.Elem)+"]", f.coerce(n, e, to.Elem))
}

// noteWidenPending: the final pass passing a Hash or Array of untyped to a gem parameter the rounds typed as a typed one
// of the same class. A round types ivars from what it has seen so far (rubocop's `CLI#@options` was
// Hash[Symbol, Boolean] in every round and is untyped in the final pass, which sees every store), so the parameter took a
// type its caller does not have, and the call would convert the Hash at run time: a copy that raises on the first value
// that does not fit. The parameter becomes the untyped container and the final pass runs again (decision 444).
func (f *fctx) noteWidenPending(n parser.Node, a expr, p Param) {
	c := f.c
	if c.round || c.infer == nil || c.inDryRun || f.discover || f.probeDepth > 0 || c.typesFixed {
		return
	}
	if f.adapter { // the slot's untyped elements, written after the bodies: no call of the program's
		return
	}
	if c.openList(stripOpt(p.Type)) && (f.pass == 1 || isMarshalCopy(n)) { // `el.children = tmp`, tmp a `[]` whose elements pass 2 has; a deep copy, no one else's (decision 658)
		return
	}
	if !f.lenient() {
		f.widenUserContainer(n, a, p)
		return
	}
	if len(c.retStack) > 0 { // a return-inference walk: a recursive gem callee's return is untyped there until the outer walk types it (Buffer#line_begins, decision 512)
		return
	}
	if c.env.Timing && n != nil { // which call widened it, for the final-pass-again lines
		defer func() {
			if _, ok := c.widenPending[p.Pending]; ok && c.widenAt[p.Pending] == "" {
				if c.widenAt == nil {
					c.widenAt = map[pendingKey]string{}
				}
				c.widenAt[p.Pending] = fmt.Sprintf("%s:%d passes %s", f.f.Name, f.f.shownLine(n.GetLocation().StartOffset), typeString(a.typ))
			}
		}()
	}
	pc, ok := stripOpt(p.Type).(TClass)
	if ok && isAny(a.typ) && c.typedContainer(pc) {
		// an untyped value where the rounds typed a container (liquid's For#render_segment(context, segment), its segment
		// Array[String] in the rounds and untyped in the final pass): converting it copies the elements and raises on the
		// first that does not fit, where MRI runs on, so the parameter is untyped and the final pass runs again
		c.widenParam(p.Pending, TAny{})
		return
	}
	ac, ok2 := stripOpt(a.typ).(TClass)
	if ok && ok2 && c.otherCoreClass(pc, ac) {
		// a core value of another class than the rounds typed the parameter (rubocop-ast's `ProcessedSource#[](*args)`, typed
		// Integer by its other callers, given a Range): the call would raise TypeError where MRI runs, so the parameter is
		// untyped and the final pass runs again
		c.widenParam(p.Pending, TAny{})
		return
	}
	if !ok || !ok2 || pc.C != ac.C || len(pc.Args) == 0 || pc.C.RubyName != "Hash" && pc.C.RubyName != "Array" {
		return
	}
	if slices.ContainsFunc(ac.Args, func(t Type) bool { return !isAny(t) }) || !slices.ContainsFunc(pc.Args, func(t Type) bool { return !isAny(t) }) {
		return
	}
	var t Type = ac
	if isOpt(p.Type) {
		t = TOpt{Elem: ac}
	}
	c.widenParam(p.Pending, t)
}

// widenUserContainer: converting a caller's container that holds untyped is a copy the callee's writes never reach, and raises
// on the first value that does not fit (decision 526). The parameter is widened to it: by the next solve, or, where the graph
// sees no untyped part in the call, here.
func (f *fctx) widenUserContainer(n parser.Node, a expr, p Param) {
	c := f.c
	if f.pass != 2 || len(c.retStack) > 0 { // an earlier pass's locals, and a return walk's callee returns, are provisional (decision 512)
		return
	}
	ac, ok := stripOpt(a.typ).(TClass)
	if !ok || !holdsAny(ac) {
		return
	}
	t := widenedTo(p.Type, ac)
	if typeEq(t, p.Type) {
		return
	}
	if !c.infer.Mixed[p.Pending] && c.infer.MixedRepairs < maxGraphRepairs {
		if c.mixedPending == nil {
			c.mixedPending = map[pendingKey]bool{}
		}
		c.mixedPending[p.Pending] = true
		return
	}
	if !c.widenChain { // no pass left to widen in: the copy stays, so it is an error
		pn := strings.TrimLeft(p.Name, "*&")
		c.aliasErrs = append(c.aliasErrs, compileError{pos: srcPos{f.f, f.f.shownLine(n.GetLocation().StartOffset)}, msg: fmt.Sprintf("%s is passed where %s is %s, a converted copy: annotate the parameter (`# @rbs %s: %s`)", a.typ, pn, p.Type, pn, t)})
	}
	c.widenParam(p.Pending, t)
}

// widenedTo is parameter type t with its container of ac's class, itself or a union's member, taking each type argument of ac
// that holds untyped.
func widenedTo(t Type, ac TClass) Type {
	return widenArgs(t, ac, func(own, a Type) Type {
		if holdsAny(a) && !isAny(own) {
			return a
		}
		return own
	})
}

// widenArgs is t with its container of w's class, itself or a union's member, taking what join makes of each of its type
// arguments and w's.
func widenArgs(t Type, w TClass, join func(own, other Type) Type) Type {
	switch t := t.(type) {
	case TOpt:
		return optOf(widenArgs(t.Elem, w, join))
	case TUnion:
		return mapParts(t, func(m Type) Type { return widenArgs(m, w, join) })
	case TClass:
		if t.C != w.C || len(t.Args) != len(w.Args) {
			return t
		}
		args := slices.Clone(t.Args)
		for i, a := range w.Args {
			args[i] = join(args[i], a)
		}
		return TClass{C: t.C, Args: args}
	case TAny, TFunc, TNil, TStrBuf, TTuple, TVar, TVoid:
	}
	return t
}

// argFor generates argument n for p with gen. A literal that does not compile as p's type (`f({ a: "x", b: 1 })` into a
// Hash[Symbol, String]) notes p for the retry (mixedRetry).
func (f *fctx) argFor(n parser.Node, p Param, gen func() expr) expr {
	if p.Pending == "" || !isContainerLit(n) || f.c.infer == nil || f.c.round || f.lenient() {
		return gen()
	}
	f.widenForLiteral(n, p)
	failed := true
	defer func() {
		if failed {
			f.c.infer.unfit = append(f.c.infer.unfit, p.Pending)
		}
	}()
	e := gen()
	failed = false
	return e
}

// widenForLiteral is widenUserContainer for an Array or Hash literal passed straight to p, which compiles as p's type with each
// untyped element converted: `f({ a: v })` into a Hash[Symbol, Integer] would raise where v is a String.
func (f *fctx) widenForLiteral(n parser.Node, p Param) {
	c := f.c
	if f.pass != 2 || f.adapter || c.inDryRun || f.discover || f.probeDepth > 0 || c.typesFixed || len(c.retStack) > 0 {
		return
	}
	var own Type
	err := catchCompileError(func() {
		if f.litHoldsUntyped(n, p.Type) {
			own = f.probeType(n, nil)
		}
	})
	if err == nil && own != nil { // else the literal's own error is the one to report
		f.widenUserContainer(n, expr{typ: own}, p)
	}
}

// litHoldsUntyped: literal n has an untyped element where the container type to has a typed one. An empty literal inside it takes
// any type.
func (f *fctx) litHoldsUntyped(n parser.Node, to Type) bool {
	to = stripOpt(to)
	if u, ok := to.(TUnion); ok {
		return slices.ContainsFunc(u.Members, func(m Type) bool { return f.litHoldsUntyped(n, m) })
	}
	tc, ok := to.(TClass)
	if !ok {
		return false
	}
	elem := func(e parser.Node, t Type) bool {
		if _, splat := e.(*parser.SplatNode); splat || isAny(t) {
			return false
		}
		if isContainerLit(e) {
			return f.litHoldsUntyped(e, t)
		}
		return isAny(f.probeType(e, t))
	}
	switch n := n.(type) {
	case *parser.ArrayNode:
		return isClass(tc, "Array") && slices.ContainsFunc(n.Elements, func(e parser.Node) bool { return elem(e, tc.Args[0]) })
	case *parser.HashNode:
		return isClass(tc, "Hash") && slices.ContainsFunc(n.Elements, func(e parser.Node) bool {
			a, ok := e.(*parser.AssocNode)
			return ok && (elem(a.Key, tc.Args[0]) || elem(a.Value, tc.Args[1]))
		})
	}
	return false
}

// widenParam records a parameter the final pass widens to t. The pass runs again for it, so its output is not kept,
// and the parameter takes t at once: a method emitted after this sees it widened, and what that method passes on is
// widened in this pass too, not one pass per link (rubocop's UnifiedDiff: `backtrack(trace)`, its elements to
// `previous_position(furthest)`, that to `previous_diagonal(furthest)`: three more passes, now one; decision 480).
func (c *Compiler) widenParam(key pendingKey, t Type) {
	if c.widenPending == nil {
		c.widenPending = map[pendingKey]Type{}
	}
	c.widenPending[key] = t
	if !c.widenChain {
		return // the last pass allowed: its output is the program, so its signatures stay as they are
	}
	if c.pendingParams == nil {
		c.pendingParams = map[pendingKey]*Param{}
		for _, cls := range c.classList {
			for _, m := range cls.MethodList {
				for i := range m.Params {
					if k := m.Params[i].Pending; k != "" && m.Owner == cls {
						c.pendingParams[k] = &m.Params[i]
					}
				}
			}
		}
	}
	if p := c.pendingParams[key]; p != nil {
		p.Type = t
	}
}

// typedContainer reports an Array, Hash or Set with a typed element (or key/value) type.
func (c *Compiler) typedContainer(t TClass) bool {
	switch t.C.RubyName {
	case "Array", "Hash", "Set":
		return slices.ContainsFunc(t.Args, func(a Type) bool { return !isAny(a) })
	}
	return false
}

// coreApart reports two core classes, numbers too, of which neither is the other's superclass: no value of one is one of
// the other, and Go has no conversion.
func coreApart(a, b *Class) bool {
	core := func(k *Class) bool { return k != nil && k.GoType != "" && !k.IsModule && !k.universal }
	return a != b && core(a) && core(b) && !a.isSubclassOf(b) && !b.isSubclassOf(a)
}

// otherCoreClass reports two unrelated core value classes (Integer and Range), neither a module nor a number.
func (c *Compiler) otherCoreClass(p, a TClass) bool {
	core := func(t TClass) bool {
		return !t.C.IsModule && !t.C.universal && !c.isNumericMod(t.C) && !isNumeric(t) && t.C.GoType != ""
	}
	return p.C != a.C && core(p) && core(a) && !a.C.isSubclassOf(p.C) && !p.C.isSubclassOf(a.C)
}

// leafOr is x, or an empty leaf for none: what a text helper's "" became.
func leafOr(x ast.Expr) ast.Expr {
	if x == nil {
		return leaf("")
	}
	return x
}

// scalarClass are the core classes no Array is a value of.
var scalarClass = map[string]bool{"Integer": true, "Float": true, "String": true, "Symbol": true, "Range": true, "Enumerator": true}
