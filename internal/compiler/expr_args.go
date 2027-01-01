package compiler

import (
	"cmp"
	"fmt"
	"go/ast"
	"go/token"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// floatTruncators are core classes whose C methods take an Integer by NUM2LONG; numeric classes, Range, Kernel and
// Random take a Float as a Float instead (`2.pow(0.5)`, `rand(1.5)`).
var floatTruncators = map[string]bool{"String": true, "Array": true, "Symbol": true, "Hash": true, "Enumerable": true, "IO": true, "File": true, "StringIO": true, "MatchData": true, "Regexp": true, "Struct": true}

func truncatesFloats(m *Method) bool {
	return m.File != nil && m.File.isPrelude() && m.Owner != nil && floatTruncators[m.Owner.RubyName]
}

// floatKeepers are the core classes whose Integer parameters are no counts: MRI computes with a Float there.
var floatKeepers = map[string]bool{"Integer": true, "Bignum": true, "Float": true, "Rational": true, "BigDecimal": true, "Complex": true, "Comparable": true, "Range": true, "Time": true, "Date": true, "DateTime": true, "Random": true}

// intCounts are floatKeepers' methods that do take a count, an index or a base.
var intCounts = map[string]bool{"<<": true, ">>": true, "[]": true, "round": true, "floor": true, "ceil": true, "truncate": true, "digits": true, "to_s": true, "first": true, "last": true, "min": true, "max": true,
	"allbits?": true, "anybits?": true, "nobits?": true, "iso8601": true, "xmlschema": true}

// isIntCount reports an intCounts method or a `__<name>_<suffix>` twin of one.
func isIntCount(name string) bool {
	if intCounts[name] || !strings.HasPrefix(name, "__") {
		return intCounts[name]
	}
	for k := range intCounts {
		if isTwinName(name, "__"+overloadBase(k)+"_") {
			return true
		}
	}
	return false
}

// readsInt reports whether m reads an untyped argument for its Integer parameter as MRI's NUM2LONG does, cutting a Float
// (`xs.first(1.5)`), rather than refusing one (decision 610). t is the parameter's type as declared.
func readsInt(m *Method, t Type) bool {
	return m != nil && t != nil && m.File != nil && m.File.isPrelude() && m.Owner != nil && isClass(stripOpt(t), "Integer") &&
		(!floatKeepers[m.Owner.RubyName] || isIntCount(m.Name))
}

// takesIndexRange reports a core parameter that reads a Range as positions (`xs[1..2.5]`): MRI cuts each end as it cuts an
// Integer argument, where Range's own methods, clamp and rand compute with the ends as they are (decision 635).
func takesIndexRange(m *Method, t Type) bool {
	if m == nil || m.File == nil || !m.File.isPrelude() || m.Owner == nil || !floatTruncators[m.Owner.RubyName] && m.Owner.RubyName != "Integer" {
		return false
	}
	t = stripOpt(t)
	if u, ok := t.(TUnion); ok {
		return slices.ContainsFunc(u.Members, func(t Type) bool { return isClass(rangeElem(t), "Integer") })
	}
	return isClass(rangeElem(t), "Integer")
}

func rangeOfT(c *Compiler, elem Type) Type { return TClass{C: c.classes["Range"], Args: []Type{elem}} }

// argcOr is argc, or under an adapter passing its own arguments on the count its caller gave, not how many it names
// (decision 444).
func (f *fctx) argcOr(argc string) string {
	if f.argcPass != "" {
		return f.argcPass
	}
	return argc
}

// genArgs generates and coerces call arguments against m's parameters,
// binding type variables in env. exprs, if non-nil, are pre-generated.
// genArgs also returns where *rest's codes start (-1 if none), so a block arg can splice in before them, not after.
func (f *fctx) genArgs(n parser.Node, m *Method, env map[string]Type, args []parser.Node, exprs []expr) ([]ast.Expr, int) { //nolint:cyclop,gocognit // Ruby's argument binding
	defer func(implicit bool) { f.implicitCall = implicit }(f.implicitCall)
	f.implicitCall = false // `o.send(:m, x.priv)`: only m is called as send calls it
	var codes []ast.Expr
	if len(m.Params) > 0 {
		codes = make([]ast.Expr, 0, len(m.Params))
	}
	restIdx := -1
	savedM, savedShape := f.strArgM, f.strArgShape
	f.strArgM, f.strArgShape = m, strShape(n)
	defer func() { f.strArgM, f.strArgShape = savedM, savedShape }()
	call := nilCall{m: m, recv: f.nilRecv}
	f.nilRecv = nil
	if exprs == nil {
		f.gemTakesHeld(m, args)
	}
	kw := &kwArgs{} // a method without keywords never writes its maps
	if m.hasKeywords() {
		if exprs == nil {
			args, kw = f.splitKeywordArgs(m, args)
		} else {
			kw.named, kw.used = map[string]*parser.AssocNode{}, map[string]bool{}
		}
	}
	nargs := len(args)
	if exprs != nil {
		nargs = len(exprs)
	}
	npos := m.positionalCount()
	hasRest := slices.ContainsFunc(m.Params, func(p Param) bool { return p.Rest })
	expected := npos // what the messages have always counted: positional params, *rest as one
	if hasRest {
		expected++
	}
	if exprs == nil {
		args = f.rewriteSplats(m, args, hasRest)
		nargs = len(args)
	}
	splatTmp, splatAt, splatElem := f.splatArgs(m, args, exprs != nil || hasRest, npos)
	if splatTmp != "" {
		args, nargs = args[:splatAt], splatAt
	}
	if exprs == nil && !hasRest && nargs-1 == npos && f.emptySplat(args) {
		args, nargs = args[:len(args)-1], nargs-1
	}
	// Too many arguments is checked first: it is the error Ruby raises, and
	// the surplus would otherwise be coerced to the wrong parameter's type.
	if nargs > npos && !hasRest {
		f.errorf(n, "%s: wrong number of arguments (given %d, expected %d)", m, nargs, expected)
	}
	if exprs == nil {
		f.optJoin(m, env, args)
	}
	ai := 0
	npost := m.postCount() // post params (`def f(a, *r, z)`) take the last arguments
	posts := 0
	var late []lateArg
	take := func(p Param, i int) {
		loose := f.looseLit
		f.looseLit = (isAny(p.Type) || isClass(stripOpt(p.Type), "Hash") || isClass(stripOpt(p.Type), "Array")) && !f.lenient() && f.c.gemFile(m.File)
		an, a := f.argAt(n, p, env, args, exprs, i, codes)
		if call, ok := an.(*parser.CallNode); ok && f.looseLit && call.Name == "merge" && isClass(a.typ, "Hash") {
			t := TClass{C: f.c.classes["Hash"], Args: []Type{TAny{}, TAny{}}}
			a = withNode(f.coerce(an, a, t), t)
		}
		f.looseLit = loose
		f.gemTakesStr(an, m, p, a)
		f.looseArg(an, m, p, a)
		f.sharedArg(an, m, p, a)
		held := f.looseLate(m, p, a, args[min(i+1, len(args)):])
		if held {
			t := goExpr(f.newTmp())
			f.define(t, xOf(a))
			a.x = t
		}
		a = f.strArgValue(an, m, p, a)
		a = f.truncFloat(m, p, env, a)
		unify(p.Type, a.typ, env)
		f.bindGemUnbound(m, env, p.Type, a.typ)
		if _, bare := p.Type.(TVar); (holdsAny(a.typ) || isTuple(a.typ)) && !bare { // `[].product(x)` with x untyped, `xs.zip([1, "a"])`: an Array of anything
			bindUntyped(m, env, p.Type)
		}
		prev := f.nilArg
		f.nilArg = nilCall{m: call.m, recv: call.recv, param: p.Type}
		defer func() { f.nilArg = prev }()
		defer f.strArgHeld(m, p, a)()
		code := f.coerceArg(an, a, p, env)
		if held {
			late = append(late, lateArg{at: len(codes), code: code})
			code = leaf("nil") // nothing for pinBeforeX to copy
		}
		codes = append(codes, code)
	}
	restAhead := exprs == nil && hasRest && f.restRunsLate(m, args, nargs-npost, kw)
	var ahead []ast.Expr
	for _, p := range m.Params {
		if restAhead && (p.Post || p.Keyword) { // Go's parameter list has *rest last, Ruby's arguments do not (decision 98)
			mark := f.buf.Len()
			r := m.Params[slices.IndexFunc(m.Params, func(q Param) bool { return q.Rest })]
			ahead = f.heldRest(f.genRestArgs(n, m, r, env, args, nil, ai, max(nargs-npost, ai)))
			f.pinBeforeX(mark, codes)
			restAhead, ai = false, max(nargs-npost, ai)
		}
		if p.Post {
			i := nargs - npost + posts
			if i < ai {
				f.errorf(n, "%s: wrong number of arguments (given %d, expected %d)", m, nargs, expected)
			}
			take(p, i)
			posts++
			continue
		}
		if p.Keyword {
			mark := f.buf.Len()
			code := f.keywordArgBit(n, m, p, env, kw)
			f.pinBeforeX(mark, codes)
			codes = append(codes, code)
			continue
		}
		if p.Rest {
			restIdx = len(codes)
			if ahead != nil {
				codes = append(codes, ahead...)
				ai = nargs
				continue
			}
			mark := f.buf.Len()
			rest := f.genRestArgs(n, m, p, env, args, exprs, ai, max(nargs-npost, ai))
			f.pinBeforeX(mark, codes)
			codes = append(codes, rest...)
			ai = nargs
			continue
		}
		if ai < nargs-npost {
			take(p, ai)
			ai++
			continue
		}
		if splatTmp != "" {
			f.unifySplat(m, p, env, splatElem)
			codes = append(codes, f.splatParam(n, m, p, env, goExpr(splatTmp), ai-splatAt, splatElem))
			ai++
			continue
		}
		if p.Default != nil && m.calleeDefaults {
			codes = append(codes, goCall("rbZero", "["+f.c.goType(subst(p.Type, env))+"]"))
			continue
		}
		if p.Default != nil {
			codes = append(codes, f.defaultArg(n, m, p, env))
			continue
		}
		f.errorf(n, "%s: wrong number of arguments (given %d, expected %d)", m, nargs, expected)
	}
	kw.checkUnknown(f, m)
	f.readLate(codes, late)
	if m.kwMask() {
		codes = append([]ast.Expr{opChain(append([]ast.Expr{intLit(strconv.Itoa(kw.mask))}, kw.runtime...), token.OR)}, codes...)
		if restIdx >= 0 {
			restIdx++
		}
	}
	if m.calleeDefaults { // optional params at Go index i ran their default when rbArgc <= i
		codes = append([]ast.Expr{leaf(f.argcOr(argcCode(nargs, npos, npost, splatTmp, splatAt)))}, codes...)
		if restIdx >= 0 {
			restIdx++
		}
	}
	return codes, restIdx
}

// unifySplat binds p's type variables from a splat's element type, as a plain argument binds them (decision 566);
// an untyped element binds nothing.
func (f *fctx) unifySplat(m *Method, p Param, env map[string]Type, elem Type) {
	if _, isAny := elem.(TAny); elem == nil || isAny {
		return
	}
	unify(p.Type, elem, env)
	f.bindGemUnbound(m, env, p.Type, elem)
}

// truncFloat is a Float argument where a core method takes an Integer: MRI's NUM2LONG truncates it (decision 181). A
// param typed by the receiver's element (`[]=`'s E of an Array[Integer]) stores the Float, as MRI does (decision 414).
func (f *fctx) truncFloat(m *Method, p Param, _ map[string]Type, a expr) expr {
	if truncatesFloats(m) && isClass(a.typ, "Float") && p.Type != nil && isClass(stripOpt(p.Type), "Integer") {
		return expr{x: goCall("rbNum2Long", "", xOf(a)), typ: f.cls("Integer")}
	}
	if el := rangeElem(a.typ); el != nil && !isClass(el, "Integer") && takesIndexRange(m, p.Type) {
		return expr{x: goCall("rbIndexRange", "", xOf(a)), typ: rangeOfT(f.c, f.cls("Integer"))}
	}
	if isAny(a.typ) && !a.lit && !isNilIdent(a.x) && readsInt(m, p.Type) {
		return withNode(readInt(p.Type, xOf(a)), p.Type)
	}
	return a
}

// readInt is the conversion readsInt asks for.
func readInt(t Type, x ast.Expr) ast.Expr {
	if isOpt(t) {
		return goCall("rbOptOf", "[Integer]", x, strLit("Integer"))
	}
	return goCall("rbAs", "[Integer]", x, strLit("Integer"))
}

// argcCode is the argument count a callee-defaults method sees: a splat's is its real length (decision 184).
func argcCode(nargs, npos, npost int, splatTmp string, splatAt int) string {
	if splatTmp != "" {
		return fmt.Sprintf("rbMinInt(%d+len(%s.s), %d)", splatAt, splatTmp, npos)
	}
	return strconv.Itoa(max(min(nargs, npos)-npost, 0))
}

// splatOverRest is a gem's trailing `*xs` that reaches positional parameters before a rest one (bindata's
// `DSLFieldParser.new(namespace, hints, *args)` into `initialize(namespace, hints, symbol, *args)`): xs's first elements
// fill those parameters and the rest of it splats into the rest, as MRI spreads it.
func (f *fctx) splatOverRest(m *Method, args []parser.Node) []parser.Node {
	if !f.lenient() || len(args) == 0 || m.postCount() != 0 {
		return args
	}
	sp, ok := args[len(args)-1].(*parser.SplatNode)
	if !ok || sp.Expression == nil || slices.ContainsFunc(args[:len(args)-1], isSplat) {
		return args
	}
	pre := 0 // positional parameters before the rest
	for _, p := range m.Params {
		if p.Rest {
			break
		}
		if !p.Keyword {
			pre++
		}
	}
	before := len(args) - 1
	if before >= pre {
		return args
	}
	a := f.genExpr(sp.Expression, nil)
	tc, ok := a.typ.(TClass)
	if !ok || tc.C.RubyName != "Array" || len(tc.Args) != 1 {
		a = expr{x: &ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: &ast.IndexExpr{X: ast.NewIdent("Array"), Index: leaf("any")}, Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("s"), Value: goCall("rbSplatObj", "", f.coerce(sp, a, TAny{}))}}}}, typ: TClass{C: f.c.classes["Array"], Args: []Type{TAny{}}}}
		tc = a.typ.(TClass) //nolint:forcetypeassert // built just above
	}
	tmp := f.newTmp()
	f.define(goExpr(tmp), nodeOf(a))
	out := slices.Clone(args[:before])
	for i := range pre - before {
		out = append(out, &exprNode{Node: sp, e: expr{x: goCall("rbSplatElem", "", goExpr(tmp), intLit(strconv.Itoa(i))), typ: tc.Args[0]}})
	}
	rest := expr{x: goCall("rbMidSplat", "", goExpr(tmp), intLit(strconv.Itoa(pre-before)), intLit("0")), typ: tc}
	return append(out, &parser.SplatNode{Location: sp.Location, Expression: &exprNode{Node: sp.Expression, e: rest}})
}

// rewriteSplats is splatOverRest into a *rest, else kwSplatAsPositional.
func (f *fctx) rewriteSplats(m *Method, args []parser.Node, hasRest bool) []parser.Node {
	args = f.tupleSplats(args)
	if hasRest {
		return f.splatOverRest(m, f.kwSplatIntoRest(m, args))
	}
	return f.kwSplatAsPositional(m, args)
}

// kwSplatIntoRest is kwSplatAsPositional for a method whose *rest takes the Hash: `H.new(k, *args, **opts)` into
// `initialize(k, *args)` passes no Hash when opts is empty. The splat keeps the Hash's own type.
func (f *fctx) kwSplatIntoRest(m *Method, args []parser.Node) []parser.Node {
	kh := onlyKwSplats(args)
	if kh == nil || m.hasKeywords() || m.postCount() != 0 {
		return args
	}
	before := args[:len(args)-1]
	if _, ok := kwSplatParam(m, len(before)); ok && !slices.ContainsFunc(before, isSplat) {
		return args // a positional parameter takes it
	}
	h := f.genHash(kh, kh.Elements, nil)
	if !isClass(h.typ, "Hash") {
		return args
	}
	arr := expr{x: &ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: &ast.IndexExpr{X: ast.NewIdent("Array"), Index: f.c.goTypeX(h.typ)}, Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("s"), Value: callOf(ast.NewIdent("rbKwRestArg"), xOf(h))}}}}, typ: TClass{C: f.c.classes["Array"], Args: []Type{h.typ}}}
	return append(slices.Clone(before), &parser.SplatNode{Location: kh.Location, Expression: &exprNode{Node: kh, e: arr}})
}

// onlyKwSplats is a call's trailing keywords when they are all `**h`; nil otherwise.
func onlyKwSplats(args []parser.Node) *parser.KeywordHashNode {
	if len(args) == 0 {
		return nil
	}
	kh, ok := args[len(args)-1].(*parser.KeywordHashNode)
	if !ok || len(kh.Elements) == 0 || slices.ContainsFunc(kh.Elements, func(el parser.Node) bool { _, ok := el.(*parser.AssocSplatNode); return !ok }) {
		return nil
	}
	return kh
}

// tupleSplats is `f(a, *t)` for a tuple t (`Process.setrlimit(:CORE, *Process.getrlimit(r))`): its length is known, so
// the splat becomes t's elements, read from one temp. The temp is evaluated before the arguments left of it, so only
// when those are literals, constants or locals, which evaluating t cannot change.
func (f *fctx) tupleSplats(args []parser.Node) []parser.Node {
	var out []parser.Node
	for i, a := range args {
		sp, ok := a.(*parser.SplatNode)
		var tt TTuple
		if ok && sp.Expression != nil {
			tt, ok = f.probeType(sp.Expression, nil).(TTuple)
		}
		ok = ok && !slices.ContainsFunc(args[:i], func(b parser.Node) bool {
			switch b := b.(type) {
			case *parser.ConstantReadNode:
				return false
			case *parser.LocalVariableReadNode:
				return b.Depth > 0
			}
			return !isLiteral(b)
		})
		if !ok {
			if out != nil {
				out = append(out, a)
			}
			continue
		}
		if out == nil {
			out = slices.Clone(args[:i])
		}
		e := f.genExpr(sp.Expression, nil)
		tmp := f.newTmp()
		f.define(goExpr(tmp), nodeOf(e))
		for j, et := range tt.Elems {
			out = append(out, &exprNode{Node: sp, e: expr{x: selX(goExpr(tmp), "F"+strconv.Itoa(j)), typ: et}})
		}
	}
	if out == nil {
		return args
	}
	return out
}

// kwSplatAsPositional is a trailing `**h` (only splats) into a method without keyword parameters (decision 548): MRI
// passes nothing for an empty h and h as one positional Hash otherwise, so it becomes a splat of rbKwArgs(h), whose
// arity and types splatArgs checks at run time.
func (f *fctx) kwSplatAsPositional(m *Method, args []parser.Node) []parser.Node {
	kh := onlyKwSplats(args)
	if kh == nil || m.hasKeywords() || m.postCount() != 0 || slices.ContainsFunc(args, isSplat) {
		return args
	}
	if p, ok := kwSplatParam(m, len(args)-1); ok && (mentionsVar(p.Type) || p.Default == nil && takesHash(p.Type)) {
		// A generic parameter binds its type variables from the Hash's static type, and a required Hash or untyped
		// one took the Hash as it is before decision 548: both keep the static Hash.
		return args
	}
	h := f.genHash(kh, kh.Elements, nil)
	code := ast.Expr(&ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: &ast.IndexExpr{X: ast.NewIdent("Array"), Index: leaf("any")}, Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("s"), Value: callOf(ast.NewIdent("rbKwArgs"), f.coerce(kh, h, TAny{}))}}}})
	arr := expr{x: code, typ: TClass{C: f.c.classes["Array"], Args: []Type{TAny{}}}}
	out := slices.Clone(args[:len(args)-1])
	return append(out, &parser.SplatNode{Location: kh.Location, Expression: &exprNode{Node: kh, e: arr}})
}

// kwSplatParam is m's i-th positional parameter, if it has one.
func kwSplatParam(m *Method, i int) (Param, bool) {
	for _, p := range m.Params {
		if p.Keyword || p.Rest {
			continue
		}
		if i == 0 {
			return p, true
		}
		i--
	}
	return Param{}, false
}

// takesHash is a parameter type a Hash argument passes to as it is: untyped, or a Hash.
func takesHash(t Type) bool {
	if _, ok := t.(TAny); ok {
		return true
	}
	c, ok := stripOpt(t).(TClass)
	return ok && c.C != nil && c.C.RubyName == "Hash"
}

// splatArgs is `f(a, *xs)` into positional parameters (decision 184): xs's length is known only at run time, so the
// arity is checked there (MRI's ArgumentError); keyword arguments were split off and are passed separately; it answers xs's temp, the splat's index and its element type, or "".
func (f *fctx) splatArgs(m *Method, args []parser.Node, skip bool, npos int) (string, int, Type) {
	if skip || len(args) == 0 || m.postCount() != 0 {
		return "", -1, nil
	}
	sp, ok := args[len(args)-1].(*parser.SplatNode)
	if !ok || sp.Expression == nil || slices.ContainsFunc(args[:len(args)-1], isSplat) {
		return "", -1, nil
	}
	a := f.genExpr(sp.Expression, nil)
	code := reparsed(a)
	var elem Type
	switch t := a.typ.(type) {
	case TAny: // MRI's splat: an Array spreads, nil is nothing, anything else is one argument (bindata's `*args` of a Symbol)
		code, elem = &ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: &ast.IndexExpr{X: ast.NewIdent("Array"), Index: leaf("any")}, Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("s"), Value: callOf(ast.NewIdent("rbSplatObj"), a.x)}}}}, TAny{}
	case TClass:
		if t.C.RubyName == "Array" && len(t.Args) == 1 {
			elem = t.Args[0]
			break
		}
		if t.C.RubyName == "Hash" { // its pairs are tuples, which no positional parameter's conversion takes
			f.errorf(sp, "splat of %s into a non-rest parameter: only an Array is supported", a.typ)
		}
		if f.resolve(t, "to_a") != nil { // `f(*range)`: what its to_a answers
			if v := f.genMethodCall(sp, a, "to_a", nil, nil); isArrayOf(v.typ) {
				if _, tup := v.typ.(TClass).Args[0].(TTuple); !tup {
					code, elem = v.x, v.typ.(TClass).Args[0]
					break
				}
			}
		}
		code, elem = &ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: &ast.IndexExpr{X: ast.NewIdent("Array"), Index: leaf("any")}, Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("s"), Value: callOf(ast.NewIdent("rbSplatObj"), f.coerce(sp, a, TAny{}))}}}}, TAny{} // `f(*true)`: one argument
	default:
		code, elem = &ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: &ast.IndexExpr{X: ast.NewIdent("Array"), Index: leaf("any")}, Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("s"), Value: callOf(ast.NewIdent("rbSplatObj"), f.coerce(sp, a, TAny{}))}}}}, TAny{}
	}
	at, tmp := len(args)-1, f.newTmp()
	f.define(goExpr(tmp), code)
	var req []string
	for _, p := range m.Params {
		if p.Keyword && !p.KwRest && p.Default == nil {
			req = append(req, p.Name)
		}
	}
	kws := ""
	if len(req) == 1 {
		kws = "; required keyword: " + req[0]
	} else if len(req) > 1 {
		kws = "; required keywords: " + strings.Join(req, ", ")
	}
	f.exprStmt(callOf(id("rbSplatArity"), &ast.BinaryExpr{X: intLit(strconv.Itoa(at)), Op: token.ADD, Y: callOf(id("len"), selX(id(tmp), "s"))}, intLit(strconv.Itoa(requiredArgs(m))), intLit(strconv.Itoa(npos)), strLit(kws)))
	return tmp, at, elem
}

// splatParam is parameter p's argument from element j of a splat's temp: the element when the array has one, else
// (for an optional parameter whose default the caller evaluates) the default; a callee-side default sees the argc.
func (f *fctx) splatParam(n parser.Node, m *Method, p Param, env map[string]Type, tmp ast.Expr, j int, elem Type) ast.Expr {
	got := f.coerceArg(n, expr{x: goCall("rbSplatElem", "", tmp, intLit(strconv.Itoa(j))), typ: elem}, p, env)
	if p.Default == nil || m.calleeDefaults {
		return got
	}
	if p.Type == nil { // m's types are not inferred yet: the trial compile learns what it can
		return got
	}
	t := closed(p.Type, env)
	if t == nil { // an untyped or empty splat binds no variable, and nothing else can: `super(*args)` into Hash.new's V?
		bindUntyped(m, env, p.Type)
		t = subst(p.Type, env)
		got = f.coerceArg(n, expr{x: goCall("rbSplatElem", "", tmp, intLit(strconv.Itoa(j))), typ: elem}, p, env)
	}
	def := f.coerceArg(n, f.defaultExpr(m, p, env), p, env)
	goT := f.c.goType(t)
	if boxedLeafOpt(p.Type, env) != nil { // as coerceArg boxes it: a generic V? is Go *V
		goT = "*" + goT
	} else if boxedValOpt(p.Type, env) {
		goT = "*" + f.c.goType(stripOpt(t))
	}
	given := ifThen(nil, binX(goCall("len", "", selX(tmp, "s")), token.GTR, intLit(strconv.Itoa(j))), retX(got))
	return callOf(blockLit("() "+goT, given, retX(def)))
}

// kwArgs is a call's `name: value` arguments, matched to keyword parameters by name.
type kwArgs struct {
	named  map[string]*parser.AssocNode
	order  []*parser.AssocNode
	splats []parser.Node // `**h`
	all    []parser.Node // both, in source order: `**opts` keeps it
	used   map[string]bool
	// `f(**h)` into named keywords: h's temp, and the Go bool saying the
	// keyword just rendered came from it (its rbKw bit is then run time)
	splatTmp, given string
	mask, bit       int        // rbKw: the optional keywords passed, by position
	runtime         []ast.Expr // rbKw bits a `**h` decides at run time
}

// keywordArgBit is keywordArg plus p's rbKw bit.
func (f *fctx) keywordArgBit(n parser.Node, m *Method, p Param, env map[string]Type, kw *kwArgs) ast.Expr {
	code, given := f.keywordArg(n, m, p, env, kw)
	if given {
		kw.mask |= 1 << kw.bit
	}
	if kw.given != "" { // from **h: known at run time
		kw.runtime = append(kw.runtime, callOf(id("rbKwBit"), id(kw.given), intLit(strconv.Itoa(kw.bit))))
		kw.given = ""
	}
	kw.bit++
	return code
}

// splitKeywordArgs takes a trailing `k: v, **h` off args when m has keyword parameters (a braced Hash stays positional, as in Ruby 3).
func (f *fctx) splitKeywordArgs(m *Method, args []parser.Node) ([]parser.Node, *kwArgs) {
	kw := &kwArgs{named: map[string]*parser.AssocNode{}, used: map[string]bool{}}
	if len(args) == 0 {
		return args, kw
	}
	kh, ok := args[len(args)-1].(*parser.KeywordHashNode)
	if !ok {
		return args, kw
	}
	kw.all = kh.Elements
	for _, el := range kh.Elements {
		switch el := el.(type) {
		case *parser.AssocNode:
			sym, ok := el.Key.(*parser.SymbolNode)
			if !ok {
				f.errorf(el.Key, "%s takes keyword arguments: keys must be symbols", m.Name)
			}
			name := sym.Unescaped.Value
			if kw.named[name] != nil {
				f.errorf(el, "duplicated keyword %s:", name)
			}
			kw.named[name] = el
			kw.order = append(kw.order, el)
		case *parser.AssocSplatNode:
			kw.splats = append(kw.splats, el)
		default:
			f.errorf(el, "unsupported keyword argument")
		}
	}
	if len(kw.splats) > 1 { // `**a, k: v, **b` is one `**{**a, k: v, **b}`: later keys win, in order, as MRI's (CurlDownloadStrategy#curl's super)
		at := slices.Index(kw.all, kw.splats[0])
		first := kw.splats[0].(*parser.AssocSplatNode)
		rest := slices.Clone(kw.all[at:])
		for _, el := range rest {
			if a, ok := el.(*parser.AssocNode); ok {
				delete(kw.named, a.Key.(*parser.SymbolNode).Unescaped.Value) //nolint:forcetypeassert // checked in the loop above
				kw.order = slices.DeleteFunc(kw.order, func(o *parser.AssocNode) bool { return o == a })
			}
		}
		merged := &parser.AssocSplatNode{Location: first.Location, Value: &parser.HashNode{Location: first.Location, Elements: rest}}
		kw.splats, kw.all = []parser.Node{merged}, append(slices.Clone(kw.all[:at]), merged)
	}
	return args[:len(args)-1], kw
}

// keywordArg renders keyword parameter p's argument: the call's value, a
// default (callee-side ones get a zero value and a clear bit in rbKw), or
// for `**opts` the call's other keywords as a Hash.
func (f *fctx) keywordArg(n parser.Node, m *Method, p Param, env map[string]Type, kw *kwArgs) (ast.Expr, bool) {
	if p.KwRest {
		hadSplat := len(kw.splats) > 0
		var els []parser.Node
		for _, el := range kw.all {
			if sp, ok := el.(*parser.AssocSplatNode); ok && kw.splatTmp != "" {
				// already evaluated for the named keywords: rest is what they did not take
				var names []string
				for _, q := range m.Params {
					if q.Keyword && !q.KwRest {
						names = append(names, strconv.Quote(q.Name))
					}
				}
				code := goExpr(kw.splatTmp)
				if len(names) > 0 {
					code = callOf(ast.NewIdent("rbKwRestWithout"), append([]ast.Expr{code}, goExprs(names)...)...)
				}
				el = &parser.AssocSplatNode{Value: &exprNode{e: expr{x: code, typ: f.splatHashType(kw)}}, Location: sp.Location}
			}
			if a, ok := el.(*parser.AssocNode); !ok || !kw.used[a.Key.(*parser.SymbolNode).Unescaped.Value] {
				els = append(els, el)
			}
		}
		kw.splats = nil
		for _, a := range kw.order {
			kw.used[a.Key.(*parser.SymbolNode).Unescaped.Value] = true
		}
		h := f.genHash(n, els, closed(p.Type, env))
		unify(p.Type, h.typ, env)
		code := f.coerceArg(n, h, p, env)
		if hadSplat { // a splatted key a named keyword took is not rest's
			code = kwRestWithout(code, m, kw)
		}
		return code, true
	}
	if a := kw.named[p.Name]; a != nil {
		kw.used[p.Name] = true
		v := f.argFor(a.Value, p, func() expr { return f.genExpr(a.Value, f.pendingWant(p, closed(p.Type, env))) })
		unify(p.Type, v.typ, env)
		return f.coerceArg(a.Value, v, p, env), true
	}
	if len(kw.splats) > 0 {
		return id(f.keywordFromSplat(n, m, p, env, kw)), false
	}
	switch {
	case p.Default != nil && m.calleeDefaults:
		return goCall("rbZero", "["+f.c.goType(subst(p.Type, env))+"]"), false
	case p.Default != nil:
		return f.defaultArg(n, m, p, env), false
	}
	f.errorf(n, "%s: missing keyword: :%s", m, p.Name)
	return leaf(""), false
}

// kwRestWithout drops from a `**rest` built with splats the keys m's named
// keyword parameters took by name.
func kwRestWithout(code ast.Expr, m *Method, kw *kwArgs) ast.Expr {
	var names []string
	for _, q := range m.Params {
		if q.Keyword && !q.KwRest && kw.named[q.Name] != nil {
			names = append(names, strconv.Quote(q.Name))
		}
	}
	if len(names) == 0 {
		return code
	}
	return callOf(ast.NewIdent("rbKwRestWithout"), append([]ast.Expr{code}, goExprs(names)...)...)
}

// keywordFromSplat takes keyword p from the call's `**h` at run time: h's
// value when it has the key, else p's default, else MRI's "missing keyword"
// ArgumentError. h is evaluated once, and a key no keyword names raises.
func (f *fctx) keywordFromSplat(n parser.Node, m *Method, p Param, env map[string]Type, kw *kwArgs) string {
	if len(kw.splats) > 1 {
		f.errorf(kw.splats[0], "**splat into %s's named keyword parameters works with one **hash; merge them first", m.Name)
	}
	hasRest := slices.ContainsFunc(m.Params, func(q Param) bool { return q.KwRest })
	sp := kw.splats[0].(*parser.AssocSplatNode)
	if kw.splatTmp == "" {
		h := f.genExpr(sp.Value, nil)
		ht, ok := stripOpt(h.typ).(TClass)
		in, sub := containerInst(ht)
		if sub = ok && sub && in.C.RubyName == "Hash" && !isOpt(h.typ); sub { // `**my_hash` of a `class MyH < Hash`: its keys are untyped
			h, ht = expr{x: embeddedSuper(ht.C, h.x), typ: in}, in
		}
		if hashAny := ok && ht.C.RubyName == "Hash" && !isOpt(h.typ) && isAny(ht.Args[0]); sub || f.lenient() && (isAny(h.typ) || hashAny) {
			// a gem's `Action.new(range, enforcer, **attributes)` of an untyped Hash (parser's TreeRewriter#combine): its
			// keys are checked to be Symbols when it runs, as MRI checks them (decision 444)
			want := TClass{C: f.c.classes["Hash"], Args: []Type{f.cls("Symbol"), TAny{}}}
			h = expr{x: callOf(&ast.IndexExpr{X: leaf("rbAs"), Index: f.c.goTypeX(want)}, f.coerce(sp, h, TAny{}), strLit(want.String())), typ: want}
			ht, ok = want, true
		}
		if !ok || ht.C.RubyName != "Hash" || isOpt(h.typ) || !isClass(ht.Args[0], "Symbol") {
			f.errorf(sp, "**%s into %s's keywords must be a Hash[Symbol, T], not %s", f.f.text(sp.Value.GetLocation()), m.Name, h.typ)
		}
		names := []string{}
		for _, q := range m.Params {
			if q.Keyword {
				names = append(names, strconv.Quote(q.Name))
			}
		}
		kw.splatTmp = f.newTmp()
		if hasRest { // the other keys are **rest's (keywordArg)
			f.define(goExpr(kw.splatTmp), nodeOf(h))
		} else {
			f.define(goExpr(kw.splatTmp), goCall("rbKwSplat", "", slices.Concat([]ast.Expr{xOf(h)}, goExprs(names))...))
		}
		f.c.noteMarshal(h.typ)
	}
	ht := f.splatType(kw)
	want := subst(p.Type, env)
	out, got, v := f.newTmp(), f.newTmp(), f.newTmp()
	f.varDecl(out, f.c.goType(want), nil)
	f.emitStmt(&ast.AssignStmt{Lhs: []ast.Expr{goExpr(v), goExpr(got)}, Tok: token.DEFINE, Rhs: []ast.Expr{methodCall(goExpr(kw.splatTmp), "rbGet", goCall("Symbol", "", strLit(p.Name)))}})
	f.openIf(nil, goIdentOr(got))
	val := expr{x: goExpr(v), typ: ht}
	switch {
	case fitsValue(val, closed(p.Type, env)) || isAny(ht):
		unify(p.Type, val.typ, env)
		f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{goExpr(out)}, Tok: token.ASSIGN, Rhs: []ast.Expr{f.coerceArg(sp, val, p, env)}})
	case f.lenient(): // a gem's `**command_options` of mixed values: each converted where it lands (decision 255)
		f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{goExpr(out)}, Tok: token.ASSIGN, Rhs: []ast.Expr{f.coerce(sp, expr{x: goCall("any", "", goExpr(v)), typ: TAny{}}, want)}})
	default: // `{ name: "a" }` holds Strings: an :age in it is a typed boundary's TypeError (decision 20)
		f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{leaf("_")}, Tok: token.ASSIGN, Rhs: []ast.Expr{goExpr(v)}})
		f.emitStmtIn("\t", &ast.ExprStmt{X: goCall("panic", "", goCall("NewTypeError", "", goCall("Ref", "", goCall("String", "", strLit(fmt.Sprintf("rugaroo: **%s holds %s values; keyword %s takes %s", f.f.text(sp.Value.GetLocation()), ht, p.Name, want))))))})
	}
	f.elseBlock()
	switch {
	case p.Default != nil && m.calleeDefaults:
		kw.given = got // the callee runs it when the bit is clear
	case p.Default != nil:
		f.indent++
		f.assignTo(goExpr(out), f.coerceArg(n, f.defaultExpr(m, p, env), p, env))
		f.indent--
	default:
		f.emitStmtIn("\t", &ast.ExprStmt{X: goCall("rbKwMissing", "", strLit(p.Name))})
	}
	f.closeBlock()
	kw.used[p.Name] = true
	return out
}

// splatType is the value type of the call's `**h`.
func (f *fctx) splatType(kw *kwArgs) Type {
	return f.splatHashType(kw).Args[1]
}

func (f *fctx) splatHashType(kw *kwArgs) TClass {
	var h expr
	f.probe(func() { h = f.genExpr(kw.splats[0].(*parser.AssocSplatNode).Value, nil) })
	if tc, ok := stripOpt(h.typ).(TClass); ok && tc.C.RubyName == "Hash" && !isAny(tc.Args[0]) {
		return tc
	}
	// a gem's untyped **hash, converted to this where it was read (keywordFromSplat; decision 444)
	return TClass{C: f.c.classes["Hash"], Args: []Type{f.cls("Symbol"), TAny{}}}
}

// checkUnknown rejects keywords the method has no parameter for (MRI's ArgumentError, at compile time).
func (kw *kwArgs) checkUnknown(f *fctx, m *Method) {
	if kw == nil {
		return
	}
	for _, a := range kw.order {
		if name := a.Key.(*parser.SymbolNode).Unescaped.Value; !kw.used[name] {
			f.errorf(a, "%s: unknown keyword: :%s", m, name)
		}
	}
	if len(kw.splats) > 0 && kw.splatTmp == "" {
		f.errorf(kw.splats[0], "%s takes no **keywords", m)
	}
}

// optJoin binds a method type variable that several arguments share as
// X? when they are X and X? (or nil): `assert_equal 3, h[:a]` takes T as
// Integer?, where binding T from the first argument would reject the
// second (decision 93).
func (f *fctx) optJoin(m *Method, env map[string]Type, args []parser.Node) {
	if len(m.TypeParams) == 0 {
		return
	}
	at := map[string][]int{}
	for i, p := range m.Params {
		if p.Rest || i >= len(args) {
			break
		}
		if v, ok := p.Type.(TVar); ok && slices.Contains(m.TypeParams, v.Name) {
			if _, bound := env[v.Name]; !bound {
				at[v.Name] = append(at[v.Name], i)
			}
		}
	}
	for name, idx := range at {
		if len(idx) < 2 {
			continue
		}
		var j Type
		for k, i := range idx {
			if _, ok := args[i].(*parser.SplatNode); ok {
				j = nil
				break
			}
			var a expr
			f.probe(func() { a = f.genExpr(args[i], nil) })
			if k == 0 {
				j = a.typ
				continue
			}
			var ok bool
			if j, ok = join(j, a.typ); !ok {
				j = nil
				break
			}
		}
		if o, ok := j.(TOpt); ok && !isAny(o.Elem) {
			env[name] = o
		}
	}
}

// genRestArgs: with a splat, one fresh slice, since Go spreads only a lone slice and Ruby's rest param never aliases the caller's array.
func (f *fctx) genRestArgs(n parser.Node, m *Method, p Param, env map[string]Type, args []parser.Node, exprs []expr, ai, nargs int) []ast.Expr {
	var codes []ast.Expr
	var splats map[int]bool
	for ; ai < nargs; ai++ {
		var a expr
		an := n
		if exprs != nil {
			a = exprs[ai]
		} else {
			an = args[ai]
			if sp, ok := an.(*parser.SplatNode); ok {
				a = f.lenientSplat(f.genExpr(sp.Expression, nil))
				ac, ok := a.typ.(TClass)
				if !ok || ac.C.Name != "Array" { // `f(*(1..3))`: what its to_a answers
					a = f.splatToArray(an, sp, a)
					ac = a.typ.(TClass) //nolint:forcetypeassert // splatToArray answers an Array
				}
				unify(p.Type, ac.Args[0], env)
				if splats == nil {
					splats = map[int]bool{}
				}
				splats[len(codes)] = true
				codes = append(codes, f.splatSlice(an, a.x, ac.Args[0], subst(p.Type, env)))
				continue
			}
			mark := f.buf.Len()
			a = f.argFor(an, p, func() expr { return f.genOperand(an, f.pendingWant(p, closed(p.Type, env))) })
			f.pinBeforeX(mark, codes)
		}
		f.looseRest(an, m, p, a, args[min(ai+1, len(args)):])
		a = f.truncFloat(m, p, env, a)
		held := holdsStrBuf(a.typ) && f.strArgSnap(an, f.strArgM, p, !isStrBuf(stripOpt(a.typ)))
		if isStrBuf(stripOpt(a.typ)) && held {
			a, held = f.strSnap(a), false
		}
		if held {
			f.strSnapOK++
		}
		unify(p.Type, a.typ, env)
		codes = append(codes, f.coerceArg(an, a, p, env))
		if held {
			f.strSnapOK--
		}
	}
	if splats == nil {
		return codes
	}
	et := f.c.goType(subst(p.Type, env))
	var parts, lit []ast.Expr
	flush := func() {
		if len(lit) > 0 {
			parts = append(parts, &ast.CompositeLit{Type: &ast.ArrayType{Elt: goExpr(et)}, Elts: lit})
			lit = nil
		}
	}
	for i, c := range codes {
		if splats[i] {
			flush()
			parts = append(parts, c)
			continue
		}
		lit = append(lit, c)
	}
	flush()
	return []ast.Expr{leaf(goRender(callOf(&ast.IndexExpr{X: selX(id("slices"), "Concat"), Index: &ast.ArrayType{Elt: goExpr(et)}}, parts...)) + "...")} // a spread the caller's argument list keeps as text
}

// splatSlice converts elements only when the Go types differ ([]Integer is not []any).
func (f *fctx) splatSlice(n parser.Node, code ast.Expr, from, to Type) ast.Expr {
	ft, tt := f.c.goType(from), f.c.goType(to)
	if ft == tt {
		return selX(&ast.ParenExpr{X: code}, "s")
	}
	conv := f.coerce(n, expr{x: ast.NewIdent("x"), typ: from}, to)
	return callOf(id("rbSplat"), selX(&ast.ParenExpr{X: code}, "s"), lineLit("(x "+ft+") "+tt, retX(conv)))
}

// overload stands in for RBS overloads (decision 12): a call whose argument
// count m cannot take goes to the receiver class's `__<name>_<count>`, and
// one whose first argument is of class C to `__<name>_<c>` when that takes
// the call's argument count (C snake-cased:
// `__idx_range`, `__minus_time`), if defined. Operators use their Go name
// minus `Op_`.
func (f *fctx) overload(e *entry, recvT Type, args []parser.Node) *entry {
	r := f.overload0(e, recvT, args)
	if r != nil && f.c.kernelFnShadow(e.M, r.M) {
		return nil // `def self.Integer(*)`: no twin of Kernel's function answers it (decision 571)
	}
	return r
}

func (f *fctx) overload0(e *entry, recvT Type, args []parser.Node) *entry {
	m := e.M
	owner := f.overloadOwner(m, recvT)
	if owner == nil || strings.HasPrefix(m.Name, "__") {
		return nil
	}
	name := "__" + overloadBase(m.Name) + "_"
	if r := f.literalOverload(m, owner, args); r != nil {
		return r
	}
	if r := f.keywordOverload(m, owner, name, args); r != nil {
		return r
	}
	if r := f.selfOverload(m, owner, name, recvT, args); r != nil {
		return r
	}
	if m.Name == "divide" && f.pairBlockLiteral(f.curBlock) {
		return owner.lookup("__divide_pairs") // none for a program's own divide
	}
	if f.curBlock != nil && m.Block == nil {
		if r := f.classBlockOverload(m, owner, name, args); r != nil {
			return r // `xs.sum(0.0) { |x| x }`
		}
		r := cmp.Or(manyTwin(m, owner, args, true), blockOverload(owner, name, len(args)))
		if ba, ok := f.curBlock.(*parser.BlockArgumentNode); ok && r != nil && f.isBlockParam(ba.Expression) && f.m != nil && f.m.Block != nil && (f.m.Block.Optional || f.m.Block.Untyped) {
			f.fwdOverload = true // the method's own block may be absent: genFwdSplit takes the blockless form then (decision 556)
		}
		return r
	}
	if f.curBlock == nil && m.Block != nil {
		if r := f.enumClassOverload(owner, name, args); r != nil {
			return r
		}
		if r := blocklessOverload(m, owner, name, len(args)); r != nil {
			return r
		}
	}
	if r := owner.lookup(name + "same"); r != nil && len(args) >= 2 && f.sameArgs(r.M, args) {
		return r // `assert_equal 3, h[:a]`: both sides one static type
	}
	if r := f.classOverload(m, owner, recvT, name, args); r != nil {
		return r
	}
	if r := manyTwin(m, owner, args, false); r != nil {
		return r
	}
	rest := slices.ContainsFunc(m.Params, func(p Param) bool { return p.Rest })
	if len(args) >= requiredArgs(m) && (rest || len(args) <= len(m.Params)) {
		return nil
	}
	return owner.lookup(name + strconv.Itoa(len(args)))
}

// manyTwin is the twin for an argument count a core method with a `__<name>_many` (`__<name>_many_block` with a block)
// does not take: `__<name>_<count>`, else the many one, which a splat takes too, its length being known only at run time.
func manyTwin(m *Method, owner *Class, args []parser.Node, block bool) *entry {
	name, suffix := "__"+overloadBase(m.Name)+"_", ""
	if block {
		suffix = "_block"
	}
	r := owner.lookup(name + "many" + suffix)
	switch {
	case r == nil || m.File == nil || !m.File.isPrelude():
		return nil
	case slices.ContainsFunc(args, isSplat):
		return r
	case len(args) == len(m.Params):
		return nil
	}
	if n := owner.lookup(name + strconv.Itoa(len(args)) + suffix); n != nil {
		return n
	}
	return r
}

// pairBlockLiteral reports a literal block of arity 2, which Set#divide asks about pairs of its elements.
func (f *fctx) pairBlockLiteral(block parser.Node) bool {
	b, ok := block.(*parser.BlockNode)
	if !ok {
		return false
	}
	n := 0
	for _, p := range procParams(true, b.Parameters, f.f.movedOpts) {
		if p.kind != "req" {
			return false
		}
		n++
	}
	return n == 2
}

// keywordOverload is `__<name>_kw` (`__<name>_enum_kw` without a block) for a call ending in bare
// `k: v` arguments to a method with no keyword parameters (`1.step(by: 3)`); a braced hash stays positional.
func (f *fctx) keywordOverload(m *Method, owner *Class, name string, args []parser.Node) *entry {
	if len(args) == 0 {
		return nil
	}
	kh, ok := args[len(args)-1].(*parser.KeywordHashNode)
	if !ok {
		return nil
	}
	if m.hasKeywords() {
		if slices.ContainsFunc(m.Params, func(p Param) bool { return p.KwRest }) {
			return nil // `**opts` takes every other keyword
		}
		return undeclaredKeywordTwin(m, owner, name, kh)
	}
	if f.curBlock == nil && m.Block != nil {
		return owner.lookup(name + "enum_kw")
	}
	return owner.lookup(name + "kw")
}

// undeclaredKeywordTwin: a keyword the method does not declare picks `__<name>_<key>` when the prelude has one
// (`encode(fallback:)`), so the rare option's code is compiled only into programs that pass it.
func undeclaredKeywordTwin(m *Method, owner *Class, name string, kh *parser.KeywordHashNode) *entry {
	declares := func(ps []Param, k string) bool {
		return slices.ContainsFunc(ps, func(p Param) bool { return p.Keyword && p.Name == k })
	}
	for _, el := range kh.Elements {
		a, ok := el.(*parser.AssocNode)
		if !ok {
			continue
		}
		if _, sym := a.Key.(*parser.SymbolNode); !sym {
			continue
		}
		if k, _ := symbolName(a.Key); !declares(m.Params, k) {
			if r := owner.lookup(name + k); r != nil && r.M.File.isPrelude() && declares(r.M.Params, k) {
				return r
			}
		}
	}
	return nil
}

// twinName is class k as an overload's name spells it: a subclass of a core class takes the core class's (`time - MyTime.now`, decision 632).
func twinName(k *Class) string {
	if (k.hashBase || k.family) && k.File != nil && !k.File.isPrelude() {
		k = k.embedder().Super
	}
	return snake(k.RubyName)
}

// lookupOwners: the containers whose `_dyn` twins look an untyped value up among typed ones (decision 642).
var lookupOwners = map[string]bool{"Hash": true, "Set": true, "Array": true}

// classOverload is `__<name>_<class>` for the first argument's class (secondArgOverload adds the second's).
func (f *fctx) classOverload(m *Method, owner *Class, recvT Type, name string, args []parser.Node) *entry {
	if !(len(args) >= 1 && !isSplat(args[0]) && classTwins(m.Name) && !optOn(owner, m) && slices.ContainsFunc(owner.methodSet(), func(x entry) bool { return isTwinName(x.M.Name, name) })) {
		return nil
	}
	var a expr
	f.probe(func() { a = f.genExpr(args[0], nil) })
	if o, ok := a.typ.(TOpt); ok && !nilEqualOps[m.Name] && (f.lenient() || f.nilTwin(args[0], m, o)) { // a gem's T? is its T, nil raising where used (decisions 172, 393); `==` answers false (decision 404)
		a.typ = o.Elem
	}
	if _, union := a.typ.(TUnion); union && f.lenient() && !lookupOwners[m.Owner.RubyName] { // a gem's String | Regexp separator (decision 648)
		a.typ = TAny{}
	}
	if f.intForFloatKey(m, recvT, args, a.typ) { // no key of it, as an untyped one of another class
		a.typ = TAny{}
	}
	if isAny(a.typ) && !isUnknown(a.typ) { // `Time.at(json["at"])`: a twin that asks the value's class at run time (decision 610)
		tw := owner.lookup(name + "dyn")
		if tw == nil || tw.M.Owner != m.Owner && !tw.M.Owner.IsModule { // a subclass's own `[]` answers for itself
			return nil
		}
		if lookupOwners[m.Owner.RubyName] && (len(args) != 1 || len(m.Params) == 0 || isAny(subst(m.Params[0].Type, receiverEnv(f.resolve(recvT, m.Name), expr{typ: recvT})))) {
			return nil // an untyped key needs no question asked
		}
		return tw
	}
	if tw := f.otherElemsTwin(m, owner, recvT, name, args, a.typ); tw != nil {
		return tw
	}
	if c, ok := a.typ.(TClass); ok {
		if r := f.secondArgOverload(owner, name+twinName(c.C), args); r != nil {
			return r
		}
		if r := owner.lookup(name + twinName(c.C)); r != nil && len(args) >= requiredArgs(r.M) && (len(args) <= len(r.M.Params) || slices.ContainsFunc(r.M.Params, func(p Param) bool { return p.Rest })) {
			return r
		}
	}
	return nil
}

// keepsElems are the operators of a Set or an Array whose answer holds only the receiver's own elements, whatever classes
// the other side's have.
var keepsElems = setOf("-", "difference", "&", "intersection", "intersect?", "disjoint?", "subtract", "subset?", "<=", "superset?", ">=", "proper_subset?", "<", "proper_superset?", ">")

// otherElemsTwin is the `_dyn` twin where the other side is known to be a Set or an Array but holds other classes than the
// receiver does (`Set[1] - Set["a", 1]`): none of those is an element of it (decision 646).
func (f *fctx) otherElemsTwin(m *Method, owner *Class, recvT Type, name string, args []parser.Node, arg Type) *entry {
	if tt, ok := arg.(TTuple); ok { // a literal of several kinds, or a pair
		arg = TClass{C: f.c.classes["Array"], Args: []Type{TUnion{Members: tt.Elems}}}
	}
	rc, ok := recvT.(TClass)
	ac, isClass := arg.(TClass)
	if !ok || !isClass || len(args) != 1 || len(m.Params) != 1 || !keepsElems[m.Name] || len(rc.Args) != 1 || len(ac.Args) != 1 || !lookupOwners[m.Owner.RubyName] || m.Owner.RubyName == "Hash" ||
		ac.C.RubyName != "Set" && ac.C != m.Owner && (ac.C.RubyName != "Array" || m.Name != "subtract" && !isUnion(m.Params[0].Type)) {
		return nil
	}
	if el := rc.Args[0]; isAny(el) || isUnknown(ac.Args[0]) || typeEq(el, ac.Args[0]) || emptyContainer(args[0]) {
		return nil
	}
	tw := owner.lookup(name + "dyn")
	if tw == nil || tw.M.Owner != m.Owner {
		return nil
	}
	return tw
}

// emptyContainer reports `[]`, `Set[]` or `Set.new`, whose element type is whatever its place wants.
func emptyContainer(n parser.Node) bool {
	switch v := n.(type) {
	case *parser.ArrayNode:
		return len(v.Elements) == 0
	case *parser.CallNode:
		return v.Arguments == nil && v.Block == nil && (v.Name == "[]" || v.Name == "new") && isTopConst(v.Receiver, "Set")
	}
	return false
}

// classBlockOverload is `__<name>_<class>_block` for a call with a block by its one argument's class: sum(init)'s
// result class follows init's (#145).
func (f *fctx) classBlockOverload(m *Method, owner *Class, name string, args []parser.Node) *entry {
	if len(args) != 1 || isSplat(args[0]) || !classTwins(m.Name) || !slices.ContainsFunc(owner.methodSet(), func(x entry) bool {
		return strings.HasPrefix(x.M.Name, name) && strings.HasSuffix(x.M.Name, "_block") && x.M.Name != name+"block"
	}) {
		return nil
	}
	var a expr
	f.probe(func() { a = f.genExpr(args[0], nil) })
	if c, ok := a.typ.(TClass); ok {
		return owner.lookup(name + twinName(c.C) + "_block")
	}
	return nil
}

// secondArgOverload is `__<name>_<first>_<second>` by the second argument's class too: `gsub(/re/, hash)` (decision 404).
func (f *fctx) secondArgOverload(owner *Class, prefix string, args []parser.Node) *entry {
	if len(args) != 2 || !slices.ContainsFunc(owner.methodSet(), func(x entry) bool { return strings.HasPrefix(x.M.Name, prefix+"_") }) {
		return nil
	}
	var b expr
	f.probe(func() { b = f.genExpr(args[1], nil) })
	if c, ok := b.typ.(TClass); ok {
		return owner.lookup(prefix + "_" + twinName(c.C))
	}
	return nil
}

// enumClassOverload is a blockless call's `__name_enum_<class>` for its one argument's class: `(1..2).step(0.5)` is a Float sequence (decision 299).
func (f *fctx) enumClassOverload(owner *Class, name string, args []parser.Node) *entry {
	if len(args) != 1 || !slices.ContainsFunc(owner.methodSet(), func(x entry) bool { return strings.HasPrefix(x.M.Name, name+"enum_") }) {
		return nil
	}
	var a expr
	f.probe(func() { a = f.genExpr(args[0], nil) })
	if c, ok := a.typ.(TClass); ok {
		return owner.lookup(name + "enum_" + twinName(c.C))
	}
	return nil
}

// optOn: OptionParser's on-methods overload by switch kind, never by class: a runtime-decided switch keeps `on`, not `__on_string` (decision 245).
func optOn(owner *Class, m *Method) bool {
	return owner.RubyName == "OptionParser" && (m.Name == "on" || m.Name == "on_tail" || m.Name == "on_head")
}

// classTwins: a method named like an operator's overloads (`pow` and `**`'s `__pow_big_decimal`) takes none by class, which are the operator's.
func classTwins(name string) bool {
	if _, op := opNames[name]; op {
		return true
	}
	return !opBases[overloadBase(name)]
}

// opBases are the operators' overload spellings (`div` for `/`).
var opBases = func() map[string]bool {
	out := map[string]bool{}
	for op := range opNames {
		out[overloadBase(op)] = true
	}
	return out
}()

// blockOverload is a call with a block to a method that takes none: `__name_block`, `__name_<count>_block`, or a
// `__name_<count>` that takes the block.
func blockOverload(owner *Class, name string, nargs int) *entry {
	if r := owner.lookup(name + strconv.Itoa(nargs) + "_block"); r != nil && nargs > 1 {
		if one := owner.lookup(name + "block"); one != nil && len(one.M.Params) == 1 && !one.M.Params[0].Rest {
			return r // `h.merge(a, b) { }`, where `__merge_block` takes one
		}
	}
	if r := owner.lookup(name + "block"); r != nil && (nargs == 0 || len(r.M.Params) > 0) {
		return r // `xs.sum { |x| x.price }`; not `xs.sum(10) { }`, which is `__sum_1_block`
	}
	if r := owner.lookup(name + strconv.Itoa(nargs) + "_block"); r != nil {
		return r // `xs.fill(2) { |i| i }`: by count, with a block
	}
	if r := owner.lookup(name + strconv.Itoa(nargs)); r != nil && r.M.Block != nil {
		return r // `xs.fill { |i| i }`: the count's overload takes the block
	}
	return nil
}

// blocklessOverload is a call without a block to a method that takes one: a blockless `__name_<count>` (decision 219),
// or `__name_enum`.
func blocklessOverload(m *Method, owner *Class, name string, nargs int) *entry {
	if r := owner.lookup(name + strconv.Itoa(nargs)); r != nil && r.M.Block == nil && !m.Block.Optional {
		return r // `xs.any?`, `xs.any?(Integer)`: the blockless forms
	}
	if r := owner.lookup(name + "enum"); r != nil && (r.M.Owner == m.Owner || !r.M.Owner.IsModule) {
		return r // `xs.each_slice(2)` without a block: an Array standing in for the Enumerator; not a module's twin
		// of a method a class defines itself (Range#reverse_each over Enumerable's, decision 331)
	}
	return nil
}

var overloadSuffixes = strings.NewReplacer("?", "_q", "!", "_bang") // built once: per call it was 7.5 CPU-s of brew's gen

// overloadBase is name as its `__<base>_<suffix>` overloads spell it.
func overloadBase(name string) string {
	if name == "div" { // `__div_integer` is `/`'s
		return "idiv"
	}
	if op, ok := opNames[name]; ok {
		return strings.ToLower(strings.TrimPrefix(op, "Op_"))
	}
	return overloadSuffixes.Replace(name)
}

// literalOverload picks an overload from literal arguments: String#scan
// with a pattern that has groups yields each match's groups; OptionParser#on
// is typed by its switch strings (decision 101).
func (f *fctx) literalOverload(m *Method, owner *Class, args []parser.Node) *entry {
	if r := literalTwin(m, owner, args, f.f); r != nil {
		return r
	}
	switch {
	case owner.RubyName == "String" && len(args) == 1 && m.Name == "scan":
		g, ok := f.literalGroups(args[0])
		switch {
		case f.curBlock != nil: // the block form yields groups or matches itself (__scan_block)
		case ok && g > 0:
			return owner.lookup("__scan_groups")
		case !ok && f.lenient(): // a gem's pattern known only at run time: rows or strings, as MRI decides (decision 334)
			return owner.lookup("__scan_any")
		}
	case owner.RubyName == "OptionParser" && (m.Name == "on" || m.Name == "on_tail" || m.Name == "on_head"):
		if k := f.optKind(args); k != "" {
			return owner.lookup("__" + m.Name + "_" + k)
		}
	case owner.RubyName == "CSV" && owner.metaOf != nil:
		return f.csvOverload(m, owner, args)
	}
	return nil
}

// literalTwin is the overload a literal argument alone picks, whatever else is known: code generation and the type
// graph both ask it (decision 579). file is the call's, for a literal's text.
func literalTwin(m *Method, owner *Class, args []parser.Node, file *File) *entry {
	switch {
	case owner.RubyName == "String" && len(args) >= 1:
		return stringLiteralTwin(m, owner, args, file)
	case owner.metaOf != nil && owner.metaOf.RubyName == "Process" && len(args) == 2 && overloadBase(m.Name) == "clock_gettime":
		return clockUnitTwin(owner, args[1])
	case owner.RubyName == "Array" && m.Name == "pack" && len(args) == 1: // a literal format without U packs bytes (decision 365)
		if s, ok := args[0].(*parser.StringNode); ok && !strings.ContainsAny(s.Unescaped.Value, "UmMu") {
			return owner.lookup("__pack_binary")
		}
	case owner.RubyName == "Float" && m.Name == "round" && len(args) >= 1 && isKwHash(args[len(args)-1]):
		return floatRoundKwTwin(owner, args[:len(args)-1], file)
	case owner.RubyName == "Float" && (m.Name == "round" || m.Name == "floor" || m.Name == "ceil" || m.Name == "truncate") && len(args) == 1:
		// x.round(n), floor, ceil and truncate are an Integer for n <= 0, as BigDecimal's: a literal n decides the type (decision 299)
		if lit, ok := args[0].(*parser.IntegerNode); ok && file != nil {
			n, err := strconv.Atoi(file.text(lit.Location))
			if err == nil && n <= 0 {
				return owner.lookup("__" + m.Name + "_int")
			}
		}
	case owner.RubyName == "BigDecimal" && m.Name == "round" && len(args) == 1:
		// round(n) is a BigDecimal for n >= 1 and an Integer otherwise (decision 112): a literal n decides the type
		if lit, ok := args[0].(*parser.IntegerNode); ok && file != nil {
			n, err := strconv.Atoi(file.text(lit.Location))
			if err == nil && n >= 1 {
				return owner.lookup("__round_digits")
			}
		}
	}
	return nil
}

func isKwHash(n parser.Node) bool {
	_, ok := n.(*parser.KeywordHashNode)
	return ok
}

// floatRoundKwTwin is Float#round(half:)'s overload by its positional digits (decision 581): none or a literal <= 0 an
// Integer (__round_kw, __round_int_kw), any other a Float (__round_1_kw).
func floatRoundKwTwin(owner *Class, pos []parser.Node, file *File) *entry {
	switch len(pos) {
	case 0:
		return owner.lookup("__round_kw")
	case 1:
		if lit, ok := pos[0].(*parser.IntegerNode); ok && file != nil {
			n, err := strconv.Atoi(file.text(lit.Location))
			if err == nil && n <= 0 {
				return owner.lookup("__round_int_kw")
			}
		}
		return owner.lookup("__round_1_kw")
	}
	return nil
}

// unpackIntsRe is an unpack format whose every directive is a starred integer of at most 32 bits or U: no nil for a
// short String, no value past an Integer. Not the native-size `_` and `!` (`L_` is an unsigned 64-bit long), nor
// Q, J and w, which can pass 2**63 (decision 465).
var unpackIntsRe = regexp.MustCompile(`^(\s*[CcSsLlNnVvU][<>]?\*)+\s*$`)

// stringLiteralTwin: force_encoding of a literal BINARY and unpack1 of a literal a/A/Z/m/u/M first directive make a
// binary String, and unpack of starred integer directives an Array of Integers (decisions 352, 439, 465).
// clockUnitTwin: a literal unit decides the class of Process.clock_gettime(id, unit); one only the run knows, or that MRI
// refuses, keeps the untyped form.
func clockUnitTwin(owner *Class, unit parser.Node) *entry {
	switch u := unit.(type) {
	case *parser.NilNode:
		return owner.lookup("__clock_gettime_float")
	case *parser.SymbolNode:
		switch u.Unescaped.Value {
		case "float_second", "float_millisecond", "float_microsecond":
			return owner.lookup("__clock_gettime_float")
		case "second", "millisecond", "microsecond", "nanosecond":
			return owner.lookup("__clock_gettime_int")
		}
	}
	return nil
}

func stringLiteralTwin(m *Method, owner *Class, args []parser.Node, file *File) *entry {
	arg := args[0]
	if m.Name == "unpack" {
		if s, ok := arg.(*parser.StringNode); ok && unpackIntsRe.MatchString(s.Unescaped.Value) {
			return owner.lookup("__unpack_ints")
		}
		return nil
	}
	if m.Name == "unpack1" {
		if s, ok := arg.(*parser.StringNode); ok && s.Unescaped.Value != "" && strings.IndexByte("aAZmuM", s.Unescaped.Value[0]) >= 0 {
			return owner.lookup("__unpack1_binary")
		}
		if s, ok := arg.(*parser.StringNode); ok && s.Unescaped.Value != "" && strings.IndexByte("HhBb", s.Unescaped.Value[0]) >= 0 {
			return owner.lookup("__unpack1_digits")
		}
		return nil
	}
	if len(args) == 1 && m.Name == "force_encoding" && file != nil && binaryEncodingArg(file, arg) {
		return owner.lookup("__force_encoding_binary")
	}
	return nil
}

// binaryEncodingArg is a literal naming ASCII-8BIT: "BINARY"/"ASCII-8BIT" in any case, or Encoding::BINARY/ASCII_8BIT.
func binaryEncodingArg(f *File, n parser.Node) bool {
	switch a := n.(type) {
	case *parser.StringNode:
		s := strings.ToUpper(a.Unescaped.Value)
		return s == "BINARY" || s == "ASCII-8BIT"
	case *parser.ConstantPathNode:
		t := f.text(a.Location)
		return t == "Encoding::BINARY" || t == "Encoding::ASCII_8BIT" || t == "::Encoding::BINARY" || t == "::Encoding::ASCII_8BIT"
	}
	return false
}

// selfOverload picks, for a method whose own `@self` the receiver doesn't
// fit, the first `__<name>_*` sibling whose `@self` it does and that takes
// the call's arguments and block (`[[1], [2]].flatten` is
// `__flatten_nested`, decision 92).
func (f *fctx) selfOverload(m *Method, owner *Class, name string, recvT Type, args []parser.Node) *entry {
	return f.c.selfTwin(m, owner, name, recvT, len(args), f.curBlock != nil)
}

// selfTwin is selfOverload by the call's argument count and whether it has a block: the type graph picks the same
// definition from them (decision 579).
func (c *Compiler) selfTwin(m *Method, owner *Class, name string, recvT Type, argc int, block bool) *entry {
	defs := owner
	if t, ok := recvT.(TClass); ok && t.C == owner && owner.containerOwned(m.Owner) { // a `class MyA < Array` is asked as the Array it holds, for a method it leaves to Array
		if in, ok := containerInst(t); ok {
			defs, recvT = in.C, in
		}
	}
	if !defs.selfDefs {
		return nil
	}
	fits := func(x *Method) bool {
		c.resolveMethod(x)
		return x.SelfType != nil && (x.Block != nil) == block &&
			argc >= requiredArgs(x) && argc <= len(x.Params) &&
			unify(x.SelfType, recvT, map[string]Type{}) && optShape(x.SelfType, recvT) &&
			(!strings.HasSuffix(x.Name, "_untyped") || holdsAny(recvT)) // a `__name_untyped` twin is for an untyped receiver only: a typed one keeps its compile error (decision 444)
	}
	if m.SelfType != nil && fits(m) {
		return nil
	}
	if name == "__flatten_" && defs.RubyName == "Array" && argc <= 1 && !block && flattensMixed(recvT) {
		return owner.lookup("__flatten_mixed")
	}
	for _, x := range defs.methodSet() {
		if isTwinName(x.M.Name, name) && fits(x.M) {
			return owner.lookup(x.M.Name)
		}
	}
	return nil
}

// flattensMixed: the Array t holds Arrays that no `@self` form of flatten takes: a tuple of three or more
// (`xs.zip(ys, zs)`), one that may be nil or is one of several types, one inside an Array, or Arrays four deep. Its
// flatten is an Array[untyped] (decision 92).
func flattensMixed(t Type) bool {
	depth := 0
	for {
		c, ok := t.(TClass)
		if !ok || c.C.RubyName != "Array" || len(c.Args) != 1 {
			break
		}
		t = c.Args[0]
		depth++
	}
	switch t := t.(type) {
	case TTuple:
		return depth > 1 || len(t.Elems) != 2
	case TOpt:
		return isTuple(t.Elem)
	case TUnion:
		return slices.ContainsFunc(t.Members, func(m Type) bool { return isTuple(m) || isClass(m, "Array") })
	case TAny, TClass, TFunc, TNil, TStrBuf, TVar, TVoid: // no Array of its own
	}
	return depth > 3
}

// optShape reports whether actual is optional wherever pattern is: unify lets `U?` take a plain `Integer`, but an
// `@self Array[U?]` form needs elements that really are optional (Go's *U).
func optShape(pattern, actual Type) bool {
	switch p := pattern.(type) {
	case TStrBuf: // a leaf, as nil is (decision 543, §10.6)
		return true
	case TOpt:
		a, ok := actual.(TOpt)
		return ok && optShape(p.Elem, a.Elem)
	case TClass:
		a, ok := actual.(TClass)
		if !ok {
			return true
		}
		if a.C != p.C && a.C.hashBase { // an Array of `class MyA < Array` is no Go *Array[*Array[U]]
			return false
		}
		for i := range min(len(p.Args), len(a.Args)) {
			if !optShape(p.Args[i], a.Args[i]) {
				return false
			}
		}
	case TAny, TFunc, TNil, TTuple, TUnion, TVar, TVoid: // no optional slot a receiver must match
	}
	return true
}

// sameArgs reports whether a call's first two arguments have one static
// type (T and T? or nil counting as T?) that m's first parameter takes
// and m takes the argument count: then its `__<name>_same` overload
// applies (decision 93).
func (f *fctx) sameArgs(m *Method, args []parser.Node) bool {
	f.c.resolveMethod(m)
	if len(args) < requiredArgs(m) || len(args) > len(m.Params) {
		return false
	}
	var a, b expr
	f.probe(func() {
		a = f.genExpr(args[0], nil)
		b = f.genExpr(args[1], nil)
	})
	ea, eb := a.typ, b.typ
	if o, ok := ea.(TOpt); ok {
		ea = o.Elem
	}
	if o, ok := eb.(TOpt); ok {
		eb = o.Elem
	}
	switch {
	case isNil(ea) && isNil(eb), isAny(ea), isAny(eb):
		return false
	case !isNil(ea) && !isNil(eb) && !typeEq(ea, eb):
		return false
	}
	j, ok := join(a.typ, b.typ)
	return ok && unify(m.Params[0].Type, j, map[string]Type{})
}

// restArgs renders arguments for a Go variadic whose last parameter is a `*rest`'s element type: the leading ones
// one each, the rest (splats spliced in) as one slice passed with `...`.
func (f *fctx) restArgs(n parser.Node, args []parser.Node, params []Type) []ast.Expr {
	last := len(params) - 1
	if len(args) < last {
		f.errorf(n, "wrong number of arguments (given %d, expected %d+)", len(args), last)
	}
	codes := make([]ast.Expr, 0, last+1)
	for i := range last {
		e := f.genExpr(args[i], params[i])
		codes = append(codes, f.coerce(args[i], e, params[i]))
	}
	elem := params[last]
	acc := ast.Expr(&ast.CompositeLit{Type: &ast.ArrayType{Elt: f.c.goTypeX(elem)}})
	for _, a := range args[last:] {
		if sp, ok := a.(*parser.SplatNode); ok {
			e := f.genExpr(sp.Expression, nil)
			t, isArr := e.typ.(TClass)
			if !isAny(e.typ) && (!isArr || t.C.RubyName != "Array") { // `yield(*(1..3))`: what its to_a answers
				e = f.splatToArray(sp, sp, e)
				t, isArr = e.typ.(TClass)
			}
			switch {
			case isArr && t.C.RubyName == "Array" && typeEq(t.Args[0], elem):
				acc = spreadCall(leaf("append"), acc, selX(e.x, "s"))
			case isArr && t.C.RubyName == "Array" && isAny(elem):
				acc = spreadCall(leaf("append"), acc, callOf(ast.NewIdent("rbAnySlice"), e.x))
			case isAny(e.typ) && isAny(elem): // MRI's splat of an untyped value: an Array spreads, nil is nothing, else one value
				acc = spreadCall(leaf("append"), acc, callOf(ast.NewIdent("rbSplatObj"), e.x))
			default:
				f.errorf(sp, "cannot splat %s into a block's *rest of %s", e.typ, elem)
			}
			continue
		}
		if kw, ok := a.(*parser.KeywordHashNode); ok { // a block takes `k: v` as one Hash, as a proc does
			a = &parser.HashNode{Location: kw.Location, Elements: kw.Elements}
		}
		e := f.genExpr(a, elem)
		acc = callOf(leaf("append"), acc, f.coerce(a, e, elem))
	}
	return append(codes, acc)
}

// lastSplat is args' last argument when it is a `*x` splat.
func lastSplat(args []parser.Node) (*parser.SplatNode, bool) {
	if len(args) == 0 {
		return nil, false
	}
	sp, ok := args[len(args)-1].(*parser.SplatNode)
	return sp, ok && sp.Expression != nil
}

// blockArg is the Go value a call passes for m's block: the closure of the literal block, or nil.
func (f *fctx) blockArg(n parser.Node, m *Method, env map[string]Type, block parser.Node) ast.Expr {
	if block != nil && f.c.asksOwnBlock(m) {
		return f.informedBlock(block, f.blockArg0(n, m, env, block))
	}
	return f.blockArg0(n, m, env, block)
}

func (f *fctx) blockArg0(n parser.Node, m *Method, env map[string]Type, block parser.Node) ast.Expr {
	switch {
	case block != nil:
		if f.inferYielder(n, m, env, block) {
			f.valuedYielder(n, m, env, block)
		}
		if f.lenient() { // a gem's `@h ||= Hash.new { |h, k| ... }` into an untyped ivar: nothing binds K, V
			bindUntyped(m, env, m.Block.Params...) // only what the block is passed: its result (map's U) is inferred from the body
		}
		if b, ok := block.(*parser.BlockNode); ok && f.lenient() && anyRestBlock(m.Block) && (f.selfClassObj || isAny(f.selfType)) {
			// a class-body DSL block that does not compile on its lexical self (`section(:a) { item 1 }`, the
			// gem instance_eval-ing it on another object): its self is the one it is called with (decision 324)
			err := f.try(func() { f.probe(func() { f.genClosure(n, block, m.Block, maps.Clone(env)) }) })
			if fn, ok := f.rebindableBlock(n, b, false); ok && (err != nil || f.c.reboundBlocks[b]) {
				return fn
			}
		}
		if b, ok := block.(*parser.BlockNode); ok && f.lenient() && anyRestBlock(m.Block) && !f.selfClassObj && !isAny(f.selfType) && f.selfMissing() {
			// a DSL block whose calls only self's method_missing answers on its lexical self (a cask's `postflight do
			// system_command ... end`, instance_eval'd on a DSL::Postflight later): its self is the one it is called with
			// (decision 374)
			before := f.missingCalls
			err := f.try(func() { f.probe(func() { f.genClosure(n, block, m.Block, maps.Clone(env)) }) })
			if err == nil && f.missingCalls > before {
				if fn, ok := f.rebindableBlock(n, b, true); ok {
					return fn
				}
			}
		}
		f.binNext = m.binBlock // its String params are binary (decision 352)
		return f.genClosure(n, block, m.Block, env)
	case !m.Block.Optional:
		f.errorf(n, "%s requires a block", m.Name)
	}
	return leaf("nil")
}

// emptySplat checks at run time that a gem forwarder's `*args` after every positional parameter is filled is empty,
// as MRI does; false when args does not end in a splat or the file is no gem's.
func (f *fctx) emptySplat(args []parser.Node) bool {
	sp, ok := lastSplat(args)
	if !ok || !f.lenient() {
		return false
	}
	a := f.genExpr(sp.Expression, nil)
	f.exprStmt(goCall("rbSplatArity", "", goCall("len", "", selX(callOf(&ast.IndexExpr{X: leaf("rbAs"), Index: &ast.StarExpr{X: &ast.IndexExpr{X: ast.NewIdent("Array"), Index: leaf("any")}}}, f.coerce(sp, a, TAny{}), strLit("Array")), "s")), intLit("0"), intLit("0"), strLit("")))
	return true
}

// defaultArg is a caller-evaluated default. The default is a node of the def's file (often the prelude): literal
// text and error positions must come from there.
func (f *fctx) defaultArg(n parser.Node, m *Method, p Param, env map[string]Type) ast.Expr {
	d := f.defaultExpr(m, p, env)
	unify(p.Type, d.typ, env)
	return f.coerceArg(n, d, p, env)
}

// defaultExpr is p's default generated in the def's file.
func (f *fctx) defaultExpr(m *Method, p Param, env map[string]Type) expr {
	caller := f.f
	f.f = defaultsFile(m)
	d := f.genExpr(p.Default, closed(p.Type, env))
	f.f = caller
	return d
}

// argAt is positional argument i for parameter p, generated (or given in exprs) with its node.
func (f *fctx) argAt(n parser.Node, p Param, env map[string]Type, args []parser.Node, exprs []expr, i int, codes []ast.Expr) (parser.Node, expr) {
	if exprs != nil {
		return n, exprs[i]
	}
	an := args[i]
	if _, ok := an.(*parser.SplatNode); ok {
		f.errorf(an, "splat into a non-rest parameter is not supported")
	}
	mark := f.buf.Len()
	a := f.argFor(an, p, func() expr { return f.genOperand(an, f.pendingWant(p, closed(p.Type, env))) })
	f.pinBeforeX(mark, codes)
	return an, a
}

// overloadOwner is the class whose twins a call picks from: the receiver's, or for a self call in a module method the
// enclosing class's (`reverse_each.to_a` in an Enumerable includer: its twin with the includer's E, decision 331).
func (f *fctx) overloadOwner(m *Method, recvT Type) *Class {
	if rc, ok := recvT.(TClass); ok {
		return rc.C
	}
	if tv, ok := recvT.(TVar); ok && tv.Name == "Self" && f.owner != nil && !f.owner.IsModule && m.Owner != nil && (m.Owner.IsModule || f.owner.family) { // a family's: its container's twins, their type parameters bound
		return f.owner
	}
	return m.Owner
}

// isTwinName is whether a method is a twin `prefix` (`__<name>_`) names: something follows it, and not another `_`, which
// would make `__id__` (BasicObject's) a twin of any `id`, and nested calls of a user's `id` regenerate per level.
func isTwinName(method, prefix string) bool {
	return len(method) > len(prefix) && strings.HasPrefix(method, prefix) && method[len(prefix)] != '_'
}

// isArrayOf is a one-argument Array type.
func isArrayOf(t Type) bool {
	c, ok := t.(TClass)
	return ok && c.C != nil && c.C.RubyName == "Array" && len(c.Args) == 1
}
