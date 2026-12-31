package compiler

import (
	"fmt"
	"go/ast"
	"go/token"
	"hash/fnv"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// maxTuple is the widest RBS tuple: racc's Racc_arg has 14 elements (decision 495).
const maxTuple = 14

// emitTuples emits every arity: the pruner keeps the ones kept code names (decision 432).
func (c *Compiler) emitTuples() {
	t, o, o2, ok, s, a := id("t"), id("o"), id("o2"), id("ok"), id("s"), id("a")
	for n := 2; n <= maxTuple; n++ {
		tps := make([]string, 0, n)
		fields := make([]*ast.Field, 0, n)
		cmp := make([]ast.Stmt, 0, n+1)
		vals, anys := make([]ast.Expr, 0, n), make([]ast.Expr, 0, n)
		insp := make([]ast.Expr, 0, 2*n+1)
		eq := make([]ast.Expr, 0, n)
		from := make([]ast.Stmt, 0, n)
		plain := make([]ast.Expr, 0, n)
		for i := range n {
			p, f := fmt.Sprintf("T%d", i), fmt.Sprintf("F%d", i)
			plain = append(plain, goCall("rbPlainKey", "["+p+"]"))
			tps = append(tps, p)
			fields = append(fields, field(f, id(p)))
			cv := id("c")
			cmp = append(cmp, ifThen(define(xs(cv), goCall("rbCmp", "", selX(t, f), selX(o, f))), &ast.BinaryExpr{X: cv, Op: token.NEQ, Y: intLit("0")}, retX(cv)))
			vals = append(vals, selX(t, f))
			anys = append(anys, goCall("rbUnbox", "", selX(t, f))) // a T? field (a *T box) reaches untyped as its value or nil, as an Array's does (decision 392)
			if i > 0 {
				insp = append(insp, strLit(", "))
			}
			insp = append(insp, goCall("rbInspect", "", selX(t, f)))
			eq = append(eq, goCall("rbEq", "", selX(t, f), selX(o2, f)))
			from = append(from, &ast.IfStmt{Init: assign(xs(selX(t, f), ok), goCall("rbConv", "["+p+"]", &ast.IndexExpr{X: s, Index: intLit(strconv.Itoa(i))})), Cond: notX(ok), Body: &ast.BlockStmt{List: []ast.Stmt{retX(t, id("false"))}}}) // elements convert as an Array's do
		}
		name := fmt.Sprintf("Tuple%d", n)
		c.decl(typeDecl(name, "["+strings.Join(tps, ", ")+" comparable]", structOf(fields...)), false, "")
		full := name + "[" + strings.Join(tps, ", ") + "]"
		recv := "(t " + full + ")"
		c.decl(c.funcOf(recv, "Op_cmp", "", "o "+full, "Integer", append(cmp, retX(intLit("0")))...), false, "")
		c.decl(c.funcOf("("+full+")", "rbCmpPair", "", "t, o "+full, "Integer", retX(methodCall(t, "Op_cmp", o))), true, "") // rbCmpFunc: no boxing per comparison
		insp = append(append([]ast.Expr{strLit("[")}, insp...), strLit("]"))
		c.decl(c.funcOf(recv, "Inspect", "", "", "String", retX(opChain(insp, token.ADD))), true, "")
		c.decl(c.funcOf(recv, "ToS", "", "", "String", retX(methodCall(t, "Inspect"))), true, "")
		c.decl(c.funcOf(recv, "ToJson", "", "state ...any", "String", retX(goCall("rbJSONArray", "", &ast.CompositeLit{Type: &ast.ArrayType{Elt: id("any")}, Elts: vals}, id("state")))), true, "")
		// a tuple that reaches untyped answers as an Array (decision 22)
		c.decl(c.funcOf(recv, "_ToAny", "", "", "*Array[any]", retX(&ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: typeX("Array[any]"), Elts: xs(&ast.KeyValueExpr{Key: id("s"), Value: &ast.CompositeLit{Type: &ast.ArrayType{Elt: id("any")}, Elts: anys}})}})), true, "")
		c.decl(c.funcOf(recv, "_Tuple", "", "", "*Array[any]", retX(methodCall(t, "_ToAny"))), true, "") // what a dynamic call on it answers through (rbDelegateObj)
		// and converts back where a dynamic call's parameter is a tuple (rbAs)
		arr := id("arr")
		fail := retX(t, id("false"))
		body := []ast.Stmt{
			define(xs(arr, ok), &ast.TypeAssertExpr{X: a, Type: id("Array_Any")}),
			ifThen(nil, notX(ok), fail),
			define(xs(s), selX(methodCall(arr, "_ToAny"), "s")),
			ifThen(nil, &ast.BinaryExpr{X: goCall("len", "", s), Op: token.NEQ, Y: intLit(strconv.Itoa(n))}, fail),
		}
		body = append(append(body, from...), retX(t, id("true")))
		c.decl(c.funcOf("("+full+")", "_FromAny", "", "a any", "(t "+full+", ok bool)", body...), false, "")
		isArr := id("isArr")
		c.decl(c.funcOf(recv, "Op_eq", "", "o any", "Boolean",
			define(xs(o2, ok), &ast.TypeAssertExpr{X: o, Type: typeX(full)}),
			ifThen(nil, notX(ok),
				ifThen(define(xs(a, isArr), &ast.TypeAssertExpr{X: o, Type: id("Array_Any")}), isArr, retX(methodCall(methodCall(t, "_ToAny"), "Op_eq", methodCall(a, "_ToAny")))),
				retX(id("false"))),
			retX(opChain(eq, token.LAND))), false, "")
		c.decl(c.funcOf(recv, "rbPlain", "", "", "bool", retX(opChain(plain, token.LAND))), true, "")
	}
}

// unionFn names the generated helpers for union u (decision 150): a hash of
// its members, so the name does not depend on what the program compiled first.
func (c *Compiler) unionFn(u TUnion) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(u.String())) // a hash.Hash never fails
	name := fmt.Sprintf("rbUnion_%016x", h.Sum64())
	if old, ok := c.unions[name]; ok && old.String() != u.String() {
		panic(compileError{msg: "rugaroo: union helper name collision: " + old.String() + " and " + u.String()}) // never silently share one checker
	}
	c.unions[name] = u
	return name
}

// emitUnions emits, per union the program converts into or out of:
// rbUnion_<hash>(a) checks an untyped value is one of the members (MRI's
// TypeError otherwise), converting an Array or Hash of another
// instantiation as rbAs does; rbUnion_<hash>Out(a) shows a tuple member to
// untyped code as the Array it is (decision 22).
func (c *Compiler) emitUnions(reached func(string) bool) {
	for _, name := range slices.Sorted(maps.Keys(c.unions)) {
		if c.unionsOut[name] || !reached(name) && !reached(name+"Out") {
			continue
		}
		c.unionsOut[name] = true
		u := c.unions[name]
		exact := make([]ast.Expr, 0, len(u.Members))
		var conv, tuples []string
		seen := map[string]bool{}
		for _, m := range u.Members {
			g := "nil"
			if !isNil(m) {
				g = c.goType(m)
			}
			if seen[g] { // two members of one Go type (a Hash of untyped beside a Hash of a union): a second case is a Go error
				continue
			}
			seen[g] = true
			exact = append(exact, typeX(g))
			switch m := m.(type) {
			case TStrBuf: // code U: coerce refuses a union holding one, so this is a union no value reached
				panic(compileError{proof: true, msg: fmt.Sprintf("a String appended to through an alias (decision 543) is held in %s here, which mutable Strings do not support yet; keep the String in its own variable", u)})
			case TTuple:
				conv = append(conv, g)
				tuples = append(tuples, g)
			case TClass:
				if len(m.Args) > 0 {
					conv = append(conv, g)
				}
			case TAny, TFunc, TNil, TOpt, TUnion, TVar, TVoid: // matched exactly or not at all
			}
		}
		a, v, ok := id("a"), id("v"), id("ok")
		arms := append([]ast.Stmt{caseOf(exact, retX(a))}, c.valueSubclassArms(u)...)
		bind := ""
		if len(arms) > 1 {
			bind = "v"
		}
		body := make([]ast.Stmt, 0, len(conv)+2)
		if c.hasSharedStrs() { // a mutable String is taken as its text (decision 618)
			body = append(body, ifThen(define(xs(id("sb"), ok), &ast.TypeAssertExpr{X: a, Type: goExpr("*StrBuf")}), ok, assign(xs(a), methodCall(id("sb"), "str"))))
		}
		body = append(body, typeSwitch(bind, a, arms...))
		for _, g := range conv {
			body = append(body, ifThen(define(xs(v, ok), goCall("rbConv", "["+g+"]", a)), ok, retX(v)))
		}
		if slices.ContainsFunc(u.Members, func(m Type) bool { return isClass(m, "String") }) && c.gemToStr() {
			// `File.fnmatch(pattern, obj)`, a path Pathname | String: MRI asks the object's to_str, as rbAs[String] does (decision 603)
			body = append(body, ifThen(define(xs(v, ok), goCall("rbImplicitConv", "[String]", a)), ok, retX(v)))
		}
		body = append(body, panicX(goCall("rbConvError", "", a, strLit(u.String()))))
		c.decl(c.funcOf("", name, "", "a any", "any", body...), false, "")
		if len(tuples) > 0 {
			outs := make([]ast.Stmt, 0, len(tuples))
			for _, g := range tuples {
				outs = append(outs, caseOf(typesX(g), retX(methodCall(v, "_ToAny"))))
			}
			c.decl(c.funcOf("", name+"Out", "", "a any", "any", typeSwitch("v", a, outs...), retX(a)), false, "")
		}
	}
}

// gemToStr is whether a class of the program, not the prelude's, answers to_str itself.
func (c *Compiler) gemToStr() bool {
	return slices.ContainsFunc(c.classList, func(k *Class) bool {
		m := k.Methods["to_str"]
		return m != nil && m.File != nil && !m.File.isPrelude()
	})
}

// valueSubclassArms are a union's cases for a subclass of a value member (Homebrew's Cask::DSL::Version < String into String | Version): MRI's object is a String, so the union holds its String (decision 374).
func (c *Compiler) valueSubclassArms(u TUnion) []ast.Stmt {
	var out []ast.Stmt
	for _, m := range u.Members {
		mc, ok := m.(TClass)
		if !ok || mc.C.isStruct() || mc.C.IsModule || len(mc.C.TypeParams) > 0 {
			continue
		}
		for _, k := range c.classList {
			if k.Super == mc.C && k.metaOf == nil && (k.hashBase || k.family) && !slices.ContainsFunc(u.Members, func(x Type) bool { xc, ok := x.(TClass); return ok && xc.C == k }) { // a member itself is matched exactly: a second arm would be a duplicate case
				out = append(out, caseOf(typesX(c.isAGoType(k)), retX(embeddedSuper(k, id("v")))))
			}
		}
	}
	return out
}

// heldArms are rbMBox's cases for a core class with subclasses in the program: a String slot given one holds the String it embeds (decision 632).
func (c *Compiler) heldArms() []ast.Stmt {
	var out []ast.Stmt
	for _, cls := range c.classList {
		if cls.metaOf != nil || cls.IsModule || len(cls.TypeParams) > 0 {
			continue
		}
		var arms []ast.Stmt
		for _, k := range heldSubs(cls) {
			arms = append(arms, caseOf(typesX(c.isAGoType(k)), assign(xs(&ast.StarExpr{X: id("d")}), embeddedSuper(k, id("s"))), retX(id("true"))))
		}
		if len(arms) > 0 {
			out = append(out, caseOf(typesX("*"+c.goType(TClass{C: cls})), typeSwitch("s", id("v"), arms...), retX(id("false"))))
		}
	}
	return out
}

// emitBoxes emits the helpers that open a T? box (*T) seen as `any`: generic
// code holding E = T? hands the box itself to rbInspect, rbEq, rbCmp...,
// where a nil *T is not a nil interface and a non-nil one has the wrong
// method set. Only concrete T? types rendered somewhere can reach them.
func (c *Compiler) emitBoxes() {
	boxes := slices.Sorted(maps.Keys(c.boxes))
	all := maps.Clone(c.argBoxes)
	maps.Copy(all, c.boxes)
	unbox := slices.Sorted(maps.Keys(all))
	leaves := slices.Sorted(maps.Keys(c.leafBoxes))
	v, a, b, k, d := id("v"), id("a"), id("b"), id("k"), id("d")
	nilRet := func(ret ...ast.Expr) ast.Stmt { return ifThen(nil, isNilX(v), retX(ret...)) }
	var arms []ast.Stmt
	for _, bx := range leaves { // generic code holding E = C? of a leaf: a nil *C is nil, any other the object (decision 360)
		arms = append(arms, caseOf(typesX(bx), nilRet(id("nil"))))
	}
	if c.strMut != nil || c.hasSharedStrs() { // a mutable String inside generic code is read as its snapshot (decision 543, §3.1)
		for bx := range all {
			if strings.HasSuffix(bx, "*StrBuf") {
				all[bx] = true // its box opens to the pointer, which the arm above then reads
			}
		}
		arms = append(arms, caseOf(typesX("*StrBuf"), nilRet(id("nil")), retX(methodCall(v, "str"))))
	}
	for _, bx := range unbox {
		if all[bx] {
			arms = append(arms, caseOf(typesX(bx), retX(goCall("rbUnbox", "", goCall("Opt", "", v)))))
		} else {
			arms = append(arms, caseOf(typesX(bx), retX(goCall("Opt", "", v))))
		}
	}
	vals := append([]string{"Integer", "Float"}, c.valueClassNames()...) // Integer?/Float? held by value (decision 396); a value class's C? too (decision 441)
	for _, vc := range vals {
		arms = append(arms, caseOf(typesX("rbOpt["+vc+"]"), retX(methodCall(v, "rbAny"))))
	}
	c.decl(c.funcOf("", "rbUnbox", "", "a any", "any", typeSwitch("v", a, arms...), retX(a)), false, "")
	// rbKeyUnbox opens one level of a box used as a Hash key or in uniq/tally, which match by what it holds
	arms = make([]ast.Stmt, 0, len(leaves)+len(unbox)+len(vals))
	for _, bx := range leaves {
		arms = append(arms, caseOf(typesX(bx), nilRet(id("nil"), id("true"))))
	}
	for _, bx := range unbox {
		arms = append(arms, caseOf(typesX(bx), retX(goCall("Opt", "", v), id("true"))))
	}
	for _, vc := range vals {
		arms = append(arms, caseOf(typesX("rbOpt["+vc+"]"), retX(methodCall(v, "rbAny"), id("true"))))
	}
	if c.hasSharedStrs() {
		arms = append(arms, caseOf(typesX("*StrBuf"), retX(methodCall(v, "str"), id("true"))))
	}
	c.decl(c.funcOf("", "rbKeyUnbox", "", "k any", "(any, bool)", typeSwitch("v", k, arms...), retX(id("nil"), id("false"))), false, "")
	arms = make([]ast.Stmt, 0, len(boxes)+1)
	for _, bx := range boxes {
		arms = append(arms, caseOf(typesX(bx), retX(goCall("rbCmpOpt", "", v, &ast.TypeAssertExpr{X: b, Type: typeX(bx)}))))
	}
	arms = append(arms, caseOf(typesX("rbOptCmp"), retX(methodCall(v, "rbCmpWith", b))))
	c.decl(c.funcOf("", "rbCmpBox", "", "a, b any", "Integer", typeSwitch("v", a, arms...), retX(goCall("rbCmpFailed", "", a, b))), false, "")
	// Marshal.load fills a T? slot of generic code (rbMAs): a box of what it holds
	arms = make([]ast.Stmt, 0, len(unbox)+3)
	arms = append(arms, caseOf(typesX("nil"), retX(id("false"))))
	for _, bx := range unbox {
		x := id("x")
		arms = append(arms, caseOf(typesX("*"+bx), define(xs(x), goCall("rbMAs", "["+bx[1:]+"]", v)), assign(xs(&ast.StarExpr{X: d}), addr(x))))
	}
	arms = append(arms, c.heldArms()...)
	arms = append(arms, caseOf(typesX("rbOptMSet"), exprS(methodCall(d, "rbMSet", v))), caseOf(nil, retX(id("false"))))
	c.decl(c.funcOf("", "rbMBox", "", "dst, v any", "bool", typeSwitch("d", id("dst"), arms...), retX(id("true"))), false, "")
}
