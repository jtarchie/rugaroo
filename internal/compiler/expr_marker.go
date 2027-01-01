package compiler

import (
	"go/ast"
	"slices"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// reopenedMarker is the program's own definition of name on TrueClass, FalseClass or NilClass (`class FalseClass; def
// present? = false`), whose values are Boolean and nil: nil when only the prelude's markers or Object answer.
func (f *fctx) reopenedMarker(cls, name string) *entry {
	c := f.c.classes[cls]
	if c == nil {
		return nil
	}
	e, ok := c.Methods[name]
	if !ok || e.File == nil || e.File.isPrelude() {
		return nil
	}
	return &entry{M: e, Owner: c, Entry: c}
}

// markerCall is a call on true/false or nil that the program's reopened TrueClass/FalseClass/NilClass answers: MRI
// picks the method by the value's class, where Boolean would take Object's (decision 241).
func (f *fctx) markerCall(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) (expr, bool) {
	if isNil(recv.typ) {
		if f.reopenedMarker("NilClass", name) == nil {
			return expr{}, false
		}
		return f.genMethodCall(n, expr{x: callOf(&ast.ParenExpr{X: &ast.StarExpr{X: ast.NewIdent("NilClass")}}, leaf("nil")), typ: f.cls("NilClass")}, name, args, block), true
	}
	if f.inMarker || !isClass(recv.typ, "Boolean") || f.reopenedMarker("TrueClass", name) == nil && f.reopenedMarker("FalseClass", name) == nil {
		return expr{}, false
	}
	arm := func(cls string) expr {
		if f.reopenedMarker(cls, name) == nil { // Boolean's own answer, past this check
			f.inMarker = true
			defer func() { f.inMarker = false }()
			return f.genMethodCall(n, expr{x: recv.x, typ: recv.typ}, name, args, block)
		}
		return f.genMethodCall(n, expr{x: callOf(&ast.ParenExpr{X: &ast.StarExpr{X: goExpr(cls)}}, leaf("nil")), typ: f.cls(cls)}, name, args, block)
	}
	rv := f.newTmp()
	f.define(goExpr(rv), nodeOf(recv))
	recv = expr{x: goExpr(rv), typ: recv.typ}
	var te, fe expr
	f.probe(func() { te, fe = arm("TrueClass"), arm("FalseClass") })
	t, ok := join(te.typ, fe.typ)
	if !ok {
		t = TAny{}
	}
	out := f.newTmp()
	f.varDecl(out, f.c.goType(t), nil)
	f.ifElseInto(out, nil, goCall("bool", "", goExpr(rv)),
		func() ast.Expr { return f.coerce(n, arm("TrueClass"), t) }, func() ast.Expr { return f.coerce(n, arm("FalseClass"), t) })
	return expr{x: goExpr(out), typ: t}, true
}

// rubyShapedCall: calls whose MRI result needs another shape than the prelude method's typing gives (decision 241).
func (f *fctx) rubyShapedCall(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) (expr, bool) {
	if e, ok := f.mixedArrayOp(n, recv, name, args, block); ok {
		return e, true
	}
	if e, ok := f.grepBlockLastMatch(n, recv, name, args, block); ok {
		return e, true
	}
	if e, ok := f.scanBlockLastMatch(n, recv, name, args, block); ok {
		return e, true
	}
	return f.subBlockLastMatch(n, recv, name, args, block)
}

// mixedArrayOp is `xs + ys` / `xs | ys` of Arrays, or `h.merge(g)` of Hashes, whose element (value) types differ,
// neither holding the other: MRI's result mixes them, so both sides become containers of the join first (decision 241).
func (f *fctx) mixedArrayOp(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) (expr, bool) {
	if len(args) != 1 || block != nil || !mixableOp(recv.typ, name) {
		return expr{}, false
	}
	at := f.probeType(args[0], nil)
	if k := f.owner; !f.lenient() && k != nil && k.isStruct() && !k.IsModule && len(k.TypeParams) == 0 { // `h.merge(by: self)`: self's class has a union slot, Self none (decision 637)
		at = subst(at, map[string]Type{"Self": TClass{C: k}})
	}
	j, ok := f.c.mixedContainer(recv.typ, at, name, f.lenient())
	if !ok {
		return expr{}, false
	}
	if isAny(at) {
		r := f.noteConv(n, rbAsCall(f.c.goType(j), f.coerce(n, recv, TAny{}), j.String()))
		return f.genMethodCall(n, expr{x: r, typ: j}, name, args, nil), true
	}
	r := f.coerce(n, recv, TAny{})
	r = f.pinX(r)
	r = f.noteConv(n, rbAsCall(f.c.goType(j), r, j.String()))
	arg := f.genExpr(args[0], nil)
	ac := f.noteConv(n, rbAsCall(f.c.goType(j), f.coerce(args[0], arg, TAny{}), j.String()))
	return f.genMethodCall(n, expr{x: r, typ: j}, name, []parser.Node{&exprNode{e: expr{x: ac, typ: j}}}, nil), true
}

// mixableOp reports an operation of mixedContainer's on a container it knows.
func mixableOp(recv Type, name string) bool {
	switch name {
	case "+", "|":
		return isClass(recv, "Array")
	case "merge":
		return isClass(recv, "Hash")
	}
	return false
}

// mixedContainer is the container `recv + arg`, `recv | arg` or `recv.merge(arg)` answers when the two hold different types and neither type
// takes the other; ok is false where the method's own signature says it. Code generation and the type graph both ask it, so a parameter given
// `DEFAULTS.merge(headers: h)` is typed by what the merge really holds (decision 624).
func (c *Compiler) mixedContainer(recv, at Type, name string, lenient bool) (j TClass, ok bool) {
	if !mixableOp(recv, name) {
		return TClass{}, false
	}
	hash := name == "merge"
	ra := recv.(TClass).Args
	if hash && lenient && isAny(at) && !isAny(ra[1]) {
		// a gem's `{ img_src: "'self'" }.merge options`, options untyped: MRI's result, a new Hash, holds any value (decision 603)
		return TClass{C: c.classes["Hash"], Args: []Type{TAny{}, TAny{}}}, true
	}
	if classOf(at) != classOf(recv) {
		return TClass{}, false
	}
	aa := at.(TClass).Args
	if hash && !typeEq(ra[0], aa[0]) {
		if !lenient || isAny(ra[0]) && isAny(ra[1]) {
			return TClass{}, false // `{a: 1}.merge(h)`: mixed keys stay merge's own conversion
		}
		// a gem's `options.merge(Sandbox::INHERITANCE_FD => fd)`, an Integer key into Symbol keys: MRI's result holds both,
		// so both sides are Hash[untyped, untyped] (decision 256)
		ra, aa = []Type{TAny{}, ra[1]}, []Type{TAny{}, aa[1]}
		if !typeEq(ra[1], aa[1]) {
			ra[1], aa[1] = TAny{}, TAny{}
		}
	}
	a, b := ra[len(ra)-1], aa[len(aa)-1]
	keysJoined := hash && isAny(ra[0]) && !isAny(recv.(TClass).Args[0])
	switch {
	case keysJoined:
	case isAny(a) && isAny(b), typeEq(a, b):
		return TClass{}, false
	case isAny(a) || isAny(b):
		if !lenient && (isAny(a) || !hash) {
			return TClass{}, false // user code: the typed side fits the untyped one, and `xs + ys` keeps xs's type, ys converted to it
		}
	case !lenient && isSelfVar(a) != isSelfVar(b): // a module's self, whose class is each includer's: untyped holds it beside the others (fits lets a type variable through)
		return TClass{C: classOf(recv), Args: append(slices.Clone(ra[:len(ra)-1]), TAny{})}, true
	case fitsValue(expr{typ: b}, a) || fitsValue(expr{typ: a}, b):
		return TClass{}, false
	}
	jt := joinUnion(a, b) // untyped when either is: a gem's `{build_env: true}.merge(options)` holds both
	return TClass{C: classOf(recv), Args: append(slices.Clone(ra[:len(ra)-1]), jt)}, true
}
