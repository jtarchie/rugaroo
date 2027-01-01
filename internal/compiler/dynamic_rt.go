package compiler

import (
	"go/ast"
	"go/token"
	"slices"
	"strconv"
	"strings"
)

// emitClassOf emits rbClassOf, `.class` for a value known only at run
// time: a type switch over the @go_type classes, and over each struct
// hierarchy, whose instances answer _ClassOf. nil answers NilClass_class.
func (c *Compiler) emitClassOf() {
	if !c.classOf {
		return
	}
	nilClass := "rbNilClassObj"
	if k := c.classes["NilClass"]; k != nil && k.meta != nil { // the prelude's NilClass: `nil.class == NilClass`
		nilClass = classVar(k)
	} else {
		c.decl(typeDecl("rbNilClass", "", structOf(field("", id("Class")))), true, "")
		for _, m := range []string{"Name", "ToS", "Inspect"} {
			c.decl(c.funcOf("(*rbNilClass)", m, "", "", "String", retX(strLit("NilClass"))), true, "")
		}
		c.decl(varDeclOf("rbNilClassObj", nil, addr(&ast.CompositeLit{Type: id("rbNilClass")})), true, "")
	}
	a, v := id("a"), id("v")
	body := slices.Concat(c.classOfByID(), c.shownClassOf(), c.containerClassOf())
	arms := []ast.Stmt{caseOf(typesX("nil"), retX(goExpr(nilClass)))}
	if c.hasSharedStrs() { // it answers String's class ID, so what switches on IDs takes it for one (decision 618)
		c.decl(c.funcOf("(*StrBuf)", "_ClassID", "", "", "int", retX(intLit(strconv.Itoa(c.classID(c.classes["String"]))))), true, "")
		if c.strLooseOn {
			c.emitKeptToS()
			c.decl(c.funcOf("(self *StrBuf)", "Inspect", "", "", "String", retX(methodCall(methodCall(id("self"), "str"), "Inspect"))), true, "")
		}
		arms = append(arms, caseOf(typesX("*StrBuf"), retX(goCall("rbClassOf", "", goCall("any", "", methodCall(v, "str"))))))
	}
	ownClass := retX(&ast.TypeAssertExpr{X: methodCall(v, "_ClassOf"), Type: id("ClassI")})
	for _, cls := range c.classList {
		switch {
		case cls.universal || cls.IsModule || cls.meta == nil || cls.shownAs != "":
		case cls.RubyName == "Boolean":
			arms = append(arms, caseOf(typesX("Boolean"), retX(goCall("rbBoolClass", "", v))))
		case cls.GoType != "" && len(cls.TypeParams) > 0:
			arms = append(arms, caseOf(typesX(cls.anyName()), retX(goExpr(classVar(cls)))))
		case cls.GoType != "":
			arms = append(arms, caseOf(typesX(c.goType(TClass{C: cls})), retX(goExpr(classVar(cls)))))
		case cls.root() == cls && len(cls.TypeParams) == 0:
			// a metaclass's interface lacks the _ClassOf its struct inherits
			arms = append(arms, caseOf(typesX(c.goType(TClass{C: cls})), ownClass))
		}
	}
	if obj := c.classes["Object"]; obj.meta != nil { // main and Object.new: universal, so the loop skipped it
		arms = append(arms, caseOf(typesX("*Object"), retX(goExpr(classVar(obj)))))
	}
	body = append(body, typeSwitch("v", a, arms...))
	if proc := c.classes["Proc"]; proc.meta != nil { // a func type has no methods to switch on
		body = append(body, ifThen(nil, goCall("rbIsProc", "", a), retX(goExpr(classVar(proc)))))
	}
	// ponytail: generic struct classes fall to NoMethodError; give them an _Any interface to switch on
	body = append(body, panicX(goCall("rbNoMethod", "", strLit("class"), a, id("false"))))
	c.decl(c.funcOf("", "rbClassOf", "", "a any", "ClassI", body...), false, "")
}

// emitShownClassOf answers the class a `# @shown_as` stand-in's values show (decision 576) by their _ClassID, which is
// that class's: every instantiation of a generic stand-in (Enumerator::Pending[Integer]) has it, where a type switch
// would name only one.
func (c *Compiler) shownClassOf() []ast.Stmt {
	var out []ast.Stmt
	v, ok := id("v"), id("ok")
	seen := map[*Class]bool{}
	for _, cls := range c.classList {
		k := c.shownClass(cls)
		if k == cls || k.meta == nil || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, ifThen(define(xs(v, ok), &ast.TypeAssertExpr{X: id("a"), Type: typeX("interface{ _ClassID() int }")}),
			&ast.BinaryExpr{X: ok, Op: token.LAND, Y: &ast.BinaryExpr{X: methodCall(v, "_ClassID"), Op: token.EQL, Y: intLit(strconv.Itoa(c.classID(k)))}},
			retX(goExpr(classVar(k)))))
	}
	return out
}

// containerClassOf answers a Hash or Array subclass's own class, by _ClassID as shownClassOf does: it is generic, and the
// container's case in the type switch below would take it.
func (c *Compiler) containerClassOf() []ast.Stmt {
	var out []ast.Stmt
	v, ok := id("v"), id("ok")
	for _, cls := range c.classList {
		if cls.hashBase && cls.meta != nil {
			out = append(out, ifThen(define(xs(v, ok), &ast.TypeAssertExpr{X: id("a"), Type: typeX("interface{ _ClassID() int }")}),
				&ast.BinaryExpr{X: ok, Op: token.LAND, Y: &ast.BinaryExpr{X: methodCall(v, "_ClassID"), Op: token.EQL, Y: intLit(strconv.Itoa(c.classID(cls)))}},
				retX(goExpr(classVar(cls)))))
		}
	}
	return out
}

// emitClassOfByID sends an object of a struct class straight to its root's case by class ID, as the dispatchers'
// arms do (decision 468). The type switch below tests its interface cases in order, and Go builds an interface table
// the first time a type meets each one, matched or not: an object of the 90th root paid for 89 tables it does not
// have, once per class (a sixth of rubocop's start-up, over its 600 cop classes).
func (c *Compiler) classOfByID() []ast.Stmt {
	ids := map[*Class][]ast.Expr{}
	var roots []*Class
	for _, cls := range c.classList {
		r := cls.root()
		if cls.IsModule || cls.metaOf != nil || cls.GoType != "" || cls.universal || len(cls.TypeParams) > 0 ||
			r.universal || r.IsModule || r.meta == nil || r.GoType != "" || len(r.TypeParams) > 0 {
			continue
		}
		if ids[r] == nil {
			roots = append(roots, r)
		}
		ids[r] = append(ids[r], intLit(strconv.Itoa(c.classID(cls))))
	}
	if len(roots) == 0 {
		return nil
	}
	a, v, ok, cid := id("a"), id("v"), id("ok"), id("id")
	arms := make([]ast.Stmt, 0, len(roots)+1)
	for _, r := range roots {
		arms = append(arms, caseOf(ids[r], ifThen(define(xs(v, ok), &ast.TypeAssertExpr{X: a, Type: typeX(c.goType(TClass{C: r}))}), ok,
			retX(&ast.TypeAssertExpr{X: methodCall(v, "_ClassOf"), Type: id("ClassI")}))))
	}
	arms = append(arms, caseOf(nil))
	return []ast.Stmt{ifThen(define(xs(cid, ok), &ast.TypeAssertExpr{X: a, Type: typeX("interface{ _ClassID() int }")}), ok,
		&ast.SwitchStmt{Tag: methodCall(cid, "_ClassID"), Body: &ast.BlockStmt{List: arms}})}
}

// emitDelegateObj emits rbDelegateObj(x): the object a Delegator (SimpleDelegator, a LazyObject's evaluated block, ...)
// stands for, through its own __getobj__, so untyped code calls, iterates and splats what MRI's method_missing would
// reach (decision 295). Each delegator class gets a _DelegateObj method; with none, rbDelegateObj answers false.
func (c *Compiler) emitDelegateObj() {
	for _, cls := range c.classList {
		if cls.IsModule || cls.metaOf != nil || !c.isDelegator(cls) {
			continue
		}
		e := cls.lookup("__getobj__")
		if e == nil {
			continue
		}
		body := c.dynWrapperBodyOrWarn(cls, e, "__getobj__")
		if body == "" {
			continue
		}
		c.funcDecl(c.funcHead("(self "+c.recvType(cls)+")", "_DelegateObj", "", "", "any"), textBody("\tvar args []any\n"+body))
	}
	// a tuple in untyped code is an Array there (decision 22): `.map(&:last)` over Homebrew's [type, line] output pairs
	d := id("d")
	c.decl(c.funcOf("", "rbDelegateObj", "", "x any", "(any, bool)", typeSwitch("d", id("x"),
		caseOf(typesX("interface{ _DelegateObj() any }"), retX(methodCall(d, "_DelegateObj"), id("true"))),
		caseOf(typesX("interface{ _Tuple() *Array[any] }"), retX(methodCall(d, "_Tuple"), id("true")))),
		retX(id("nil"), id("false"))), false, "")
}

// emitDynEachV emits rbEachAnyV: rbEachAny for a forwarded block whose value matters, and each's own value back (prime's
// `generator.each(&block)` over an untyped generator whose each answers `break last_value`; decision 418). A gem class's
// closure each with an untyped block gets the block's values; anything else is rbEachAny's, valued its receiver.
func (c *Compiler) emitDynEachV() {
	if !c.dynEachV {
		return
	}
	var arms []ast.Stmt
	seen := map[string]bool{}
	for _, cls := range c.classList {
		m := cls.Methods["each"]
		if m == nil || m.File == nil || m.File.isPrelude() || m.Iterator || m.Block == nil || len(m.Params) > 0 || m.generic() ||
			len(cls.TypeParams) > 0 || len(m.Block.Params) != 1 || !isAny(m.Block.Ret) || m.Block.Self != nil || m.Block.Rest {
			continue
		}
		params, ret := c.sig(m, nil)
		shape := "interface{ " + m.GoName + "(" + params + ") " + ret + " }"
		if seen[shape] || ret == "" {
			continue
		}
		seen[shape] = true
		arms = append(arms, caseOf(typesX(shape), retX(methodCall(id("r"), m.GoName, lineLit("(a "+c.goType(m.Block.Params[0])+") any", retX(goCall("blk", "", id("a"))))))))
	}
	arms = append(arms, caseOf(nil))
	blk := lineLit("(xs ...any)", exprS(spreadCall(id("blk"), id("xs"))))
	c.decl(c.funcOf("", "rbEachAnyV", "", "recv any, arity int, blk func(...any) any", "any", typeSwitch("r", id("recv"), arms...),
		retX(goCall("rbEachAny", "", id("recv"), id("arity"), blk))), false, "")
}

// eachViaDyn reports a program's each on cls that no rbEachAny shape fits (a forwarder's `each(*args, &block)`, rubocop's
// Config): reached through its Dyn wrapper (decision 444).
func eachViaDyn(cls *Class, m *Method) bool {
	return m != nil && m.File != nil && !m.File.isPrelude() && m.Block != nil && !m.Iterator && (len(m.Params) > 0 || m.Block.Rest) && len(cls.TypeParams) == 0
}

// emitDynEach emits rbEachAny (dynEach): an Array's elements, a Hash's pairs, then one case per Go shape of a user or
// gem class's own each; a block of two splits a lone Array value and a block of one gets a pair as an Array, as yield does.
func (c *Compiler) emitDynEach() {
	if !c.dynEach {
		return
	}
	// fixed Go: the head (a Delegator's each is its object's; a block of two splits a lone Array, a block of one gets a pair) and the core cases; an untyped Enumerator is matrix's each(:strict_upper).all? (decision 414), dropped by the pruner when nothing makes one
	body := textStmts(dynEachHead)
	sw := body[len(body)-1].(*ast.TypeSwitchStmt)
	r, yield := id("r"), id("yield")
	for i, o := range c.ownEachArms("each") { // before the container each of them is (decision 665)
		sw.Body.List = slices.Insert(sw.Body.List, i, ast.Stmt(caseOf(xs(o.head), textStmts("for x := range r."+o.fn+"().seq {\n\tyield(x)\n}\n")...)))
	}
	seen := map[string]bool{}
	viaDyn := false // an each no shape below fits (a forwarder's `each(*args, &block)`, rubocop's Config): through its Dyn wrapper (decision 444)
	for _, cls := range c.classList {
		m := cls.Methods["each"]
		viaDyn = viaDyn || eachViaDyn(cls, m)
		if m == nil || m.File == nil || m.File.isPrelude() || m.Block == nil || len(m.Params) > 0 || m.generic() || len(cls.TypeParams) > 0 ||
			len(m.Block.Params) == 0 || len(m.Block.Params) > 2 || !isVoid(m.Block.Ret) && (m.Iterator || !isAny(m.Block.Ret)) || m.Block.Self != nil || m.Block.Rest {
			continue
		}
		if slices.ContainsFunc(m.Block.Params, mentionsVar) {
			continue
		}
		params, ret := c.sig(m, nil)
		shape := "interface{ " + m.GoName + "(" + params + ") " + ret + " }" // Each_blk when a seq adapter is its Each (decision 418)
		if seen[shape] {
			continue
		}
		seen[shape] = true
		vars := []string{"a", "b"}[:len(m.Block.Params)]
		call := exprS(goCall("yield", "", leaves(vars...)...))
		if m.Iterator {
			sw.Body.List = append(sw.Body.List, caseOf(typesX(shape), textStmts(rangeHead(strings.Join(vars, ", "), "r.Each()")+"\nyield("+strings.Join(vars, ", ")+")\n}\n")...))
			continue
		}
		typed := make([]string, len(vars))
		for i, v := range vars {
			typed[i] = v + " " + c.goType(m.Block.Params[i])
		}
		if isAny(m.Block.Ret) { // a gem each that reads its block's value (prime's `last_value = yield prime`): a void block's is nil
			sw.Body.List = append(sw.Body.List, caseOf(typesX(shape), exprS(methodCall(r, m.GoName, lineLit("("+strings.Join(typed, ", ")+") any", call, retX(id("nil")))))))
			continue
		}
		sw.Body.List = append(sw.Body.List, caseOf(typesX(shape), exprS(methodCall(r, m.GoName, lineLit("("+strings.Join(typed, ", ")+")", call)))))
	}
	if viaDyn {
		c.noteDyn("each")
		if c.dynBlockNames == nil {
			c.dynBlockNames = map[string]bool{}
		}
		c.dynBlockNames["each"] = true
		// through the dispatcher, not a DynEach method: classes whose wrappers are one shared arm have none (rubocop-ast's
		// collection nodes, all CollectionNode's each); it raises NoMethodError for a class with no each
		fn := lineLit("(xs ...any) any", exprS(spreadCall(yield, id("xs"))), retX(id("nil")))
		sw.Body.List = append(sw.Body.List, caseOf(nil, exprS(goCall("rbDynEach", "", id("rbCall"), id("recv"), &ast.CompositeLit{Type: id("rbBlockArg"), Elts: xs(&ast.KeyValueExpr{Key: id("fn"), Value: fn})}))))
	} else {
		sw.Body.List = append(sw.Body.List, caseOf(nil, panicX(goCall("rbNoMethod", "", strLit("each"), id("recv"), id("false")))))
	}
	c.decl(c.funcOf("", "rbEachAny", "", "recv any, arity int, blk func(...any)", "any", append(body, retX(id("recv")))...), false, "")
	c.emitDynEachV()
	for _, fn := range dynEachFuncs {
		c.funcDecl(c.funcHead("", fn.name, "", fn.params, fn.ret), textBody(fn.body))
	}
}

// dynEachHead is rbEachAny's fixed start: the delegator hop, the arity-shaping yield and the core receivers' cases.
const dynEachHead = `	if o, ok := rbDelegateObj(recv); ok { // a Delegator's each is its object's (Homebrew's Dependencies)
		rbEachAny(o, arity, blk)
		return recv
	}
	yield := func(xs ...any) {
		switch {
		case arity >= 2 && len(xs) == 1:
			a := rbToAry(xs[0]).s
			xs = append(a[:len(a):len(a)], make([]any, arity)...)[:arity]
		case arity == 1 && len(xs) == 2:
			xs = []any{&Array[any]{s: xs}}
		}
		blk(xs...)
	}
	switch r := recv.(type) {
	case Array_Any:
		for _, x := range r._ToAny().s {
			yield(x)
		}
	case Hash_Any:
		h := r._ToAny()
		for k, v := range rbHashEachKV(h) {
			yield(k, v)
		}
	case Enumerator_Any:
		for x := range r._ToAny().seq {
			yield(x)
		}
	case Range_Any:
		for x := range Range_Each(r._ToAny()) {
			yield(x)
		}
	case Set_Any:
		for x := range Set_Each(r._ToAny()) {
			yield(x)
		}
	}
`

// dynEachFuncs are rbEachAny's fixed companions: rbEachAny1 calls a block of one with the value itself, without rbEachAny's []any per call (decision 529); rbElemsAny is an untyped receiver's elements (decision 224); rbZipAny pads with nil past the others' ends; rbEachEnumAny is a blockless each.
var dynEachFuncs = []struct{ name, params, ret, body string }{
	{"rbEachAny1", "recv any, blk func(any)", "any", `	if a, ok := recv.(*Array[any]); ok {
		for _, x := range a.s {
			blk(x)
		}
		return recv
	}
	return rbEachAny(recv, 1, func(xs ...any) { blk(xs[0]) })
`},
	{"rbElemsAny", "recv any", "*Array[any]", `	if o, ok := rbDelegateObj(recv); ok {
		recv = o
	}
	if a, ok := recv.(Array_Any); ok {
		return a._ToAny()
	}
	if r, ok := recv.(Range_Any); ok && r._ToAny().endless {
		panic(NewRangeError(Ref(String("cannot convert endless range to an array"))))
	}
	out := &Array[any]{}
	rbEachAny(recv, 1, func(xs ...any) { out.s = append(out.s, xs[0]) })
	return out
`},
	{"rbElemsFor", "recv any, name string", "*Array[any]", `	switch recv.(type) {
	case nil, Integer, Float, String, Symbol, Boolean:
		panic(rbNoMethod(name, recv, false))
	}
	return rbElemsAny(recv)
`},
	{"rbZipAny", "recv any, others ...any", "*Array[any]", `	out := &Array[any]{}
	os := make([]*Array[any], len(others))
	for i, o := range others {
		os[i] = rbElemsAny(o)
	}
	for i, x := range rbElemsAny(recv).s {
		row := &Array[any]{s: []any{x}}
		for _, o := range os {
			var v any
			if i < len(o.s) {
				v = o.s[i]
			}
			row.s = append(row.s, v)
		}
		out.s = append(out.s, row)
	}
	return out
`},
	{"rbEachEnumAny", "recv any", "any", `	a := rbElemsAny(recv)
	return rbEnumOf(Array_Each(a), recv, "each", rbSizeOf(Integer(len(a.s))), nil)
`},
}

// lineLit is a func literal (sig as "(a A) R") on one line.
func lineLit(sig string, body ...ast.Stmt) *ast.FuncLit {
	ft, ok := goExpr("func" + sig).(*ast.FuncType)
	if !ok {
		panic("rugaroo: lineLit: not a signature: " + sig)
	}
	return &ast.FuncLit{Type: ft, Body: &ast.BlockStmt{List: body}}
}
