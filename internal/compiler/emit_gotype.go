package compiler

import (
	"fmt"
	"go/ast"
	"go/token"
	"slices"
	"strconv"
	"strings"
)

// ---- Go type rendering

// goFuncType is a function type's Go type: its self, its params, and a rest param as the slice it is.
func (c *Compiler) goFuncType(t TFunc) string {
	params := make([]string, 0, len(t.Params)+1)
	if t.Self != nil {
		params = append(params, c.goType(t.Self))
	}
	for _, p := range t.Params {
		params = append(params, c.goType(p))
	}
	s := "func(" + strings.Join(params, ", ") + ")"
	if t.Rest {
		last := len(t.Params) - 1
		rest := make([]string, 0, len(t.Params))
		if t.Self != nil {
			rest = append(rest, c.goType(t.Self))
		}
		for _, p := range t.Params[:last] {
			rest = append(rest, c.goType(p))
		}
		s = "func(" + strings.Join(rest, ", ")
		if len(rest) > 0 {
			s += ", "
		}
		s += "..." + c.goType(t.Params[last]) + ")"
	}
	if !isVoid(t.Ret) {
		s += " " + c.goType(t.Ret)
	}
	if t.Proc {
		var vars []string
		if freeVars(t, &vars); len(vars) == 0 && !c.quietTypes {
			c.procTypes["*"+s] = true
			c.procFuncs["*"+s] = t
			if t.Curry.on() {
				if c.procCurried == nil {
					c.procCurried = map[string]bool{}
				}
				c.procCurried["*"+s] = true
			}
		}
		return "*" + s
	}
	return s
}

// goType renders a resolved Ruby type as a Go type.
func (c *Compiler) goType(t Type) string {
	switch t := t.(type) {
	case TStrBuf:
		return "*StrBuf"
	case TClass:
		cls := t.C
		switch {
		case cls.universal:
			return "any"
		case cls.IsModule:
			return "any"
		case cls.GoType != "":
			name := cls.Name
			if len(t.Args) > 0 {
				if c.strMut != nil {
					c.strTypeArgs(t)
				}
				name += "[" + c.goTypes(t.Args) + "]"
				c.noteArgBoxes(t.Args)
				c.noteMarshal(t)
			}
			if cls.mutable() {
				return "*" + name
			}
			return name
		default:
			return cls.objType()
		}
	case TOpt:
		if leafOpt(t) || valOpt(t) {
			return c.leafOptType(t)
		}
		s := "*" + c.goType(t.Elem)
		var vars []string
		if freeVars(t, &vars); len(vars) == 0 && s != "*" && !c.quietTypes {
			if _, fn := t.Elem.(TFunc); !fn {
				c.boxes[s] = isOpt(t.Elem)
			}
		}
		return s
	case TTuple:
		c.noteMarshal(t)
		return "Tuple" + strconv.Itoa(len(t.Elems)) + "[" + c.goTypes(t.Elems) + "]"
	case TVar:
		return t.Name
	case TFunc:
		return c.goFuncType(t)
	case TAny, TNil, TUnion: // a union is an any whose classes the compiler knows (decision 150)
		return "any"
	case TVoid:
		return ""
	}
	panic(fmt.Sprintf("goType: %T", t))
}

func (c *Compiler) goTypes(ts []Type) string {
	parts := make([]string, len(ts))
	for i, t := range ts {
		parts[i] = c.goType(t)
	}
	return strings.Join(parts, ", ")
}

// recvType is the Go receiver type for methods on a concrete class.
func (c *Compiler) recvType(cls *Class) string {
	name := cls.Name
	if len(cls.TypeParams) > 0 {
		name += "[" + strings.Join(cls.TypeParams, ", ") + "]"
	}
	if cls.isStruct() && !cls.byValue || cls.mutable() {
		return "*" + name
	}
	return name
}

// selfTypeFor is the Ruby type `self` denotes in signatures of entry e as
// seen from class cls: the entry class for struct hierarchies, cls itself
// for primitives.
func (c *Compiler) selfTypeFor(e entry, cls *Class) Type {
	if cls.family && !e.Entry.family { // the container's own slot, as the family's topmost class embeds it
		return TClass{C: cls.embedder()}
	}
	if cls.isStruct() {
		return TClass{C: e.Entry}
	}
	return cls.instance()
}

// blockGoType renders a block signature as a Go func type.
func (c *Compiler) blockGoType(b *BlockSig, env map[string]Type) string {
	return c.goType(TFunc{Params: substAll(b.Params, env), Ret: subst(b.Ret, env), Self: subst(b.Self, env), Rest: b.Rest})
}

// iterGoType renders an iterator method's return type.
func (c *Compiler) iterGoType(b *BlockSig, env map[string]Type) string {
	ps := substAll(b.Params, env)
	switch len(ps) {
	case 0:
		return "func(func() bool)"
	case 1:
		return "iter.Seq[" + c.goType(ps[0]) + "]"
	case 2:
		return "iter.Seq2[" + c.goTypes(ps) + "]"
	}
	panic(compileError{msg: "iterator blocks must yield at most 2 values"})
}

// sig renders the Go parameter list and result of method m under env.
func (c *Compiler) sig(m *Method, env map[string]Type) (params string, ret string) {
	var ps []string
	var restParam string // held back and appended last: Go requires the variadic param to be final, but Ruby puts a block after *rest
	if m.calleeDefaults {
		ps = append(ps, "rbArgc int")
	}
	if m.kwMask() {
		ps = append(ps, "rbKw int")
	}
	for i, p := range m.Params {
		name := goParamName(m.Params, i)
		if p.Rest {
			restParam = "rest_ ..." + c.goType(subst(p.Type, env))
			continue
		}
		if p.Out {
			ps = append(ps, outParamName(m.Params, i)+" rbStrOut")
			continue
		}
		ps = append(ps, name+" "+c.goType(subst(p.Type, env)))
	}
	if m.Block != nil && !m.Iterator {
		ps = append(ps, "blk "+c.blockGoType(m.Block, env))
	}
	if restParam != "" {
		ps = append(ps, restParam)
	}
	if m.Iterator {
		return strings.Join(ps, ", "), c.iterGoType(m.Block, env)
	}
	if m.inferRet && m.Ret == nil {
		c.pendingSigs++ // still being inferred (its body is generating): what was read from it is provisional
	}
	r := subst(m.Ret, env)
	if isVoid(r) {
		return strings.Join(ps, ", "), ""
	}
	return strings.Join(ps, ", "), c.goType(r)
}

// argNames lists the Go argument names used to forward a call.
func (c *Compiler) argNames(m *Method) string {
	var as []string
	var restArg string // held back and appended last, matching sig()'s reordering
	if m.calleeDefaults {
		as = append(as, "rbArgc")
	}
	if m.kwMask() {
		as = append(as, "rbKw")
	}
	for i, p := range m.Params {
		name := goParamName(m.Params, i)
		if p.Rest {
			restArg = "rest_..."
			continue
		}
		if p.Out {
			name = outParamName(m.Params, i)
		}
		as = append(as, name)
	}
	if m.Block != nil && !m.Iterator {
		as = append(as, "blk")
	}
	if restArg != "" {
		as = append(as, restArg)
	}
	return strings.Join(as, ", ")
}

// freeFuncName is the Go name of a method emitted as a free function.
func freeFuncName(m *Method) string {
	if m.freeName != "" {
		return m.freeName
	}
	return m.Owner.freeFunc(m)
}

// separateFreeFuncs renames a method's free func whose name is a class's Go type (`Sandbox#landlock` and
// `Sandbox::Landlock` are both Sandbox_Landlock).
func (c *Compiler) separateFreeFuncs() {
	types := map[string]bool{}
	for _, cls := range c.classList {
		types[cls.Name] = true
	}
	for _, cls := range c.classList {
		for _, m := range cls.MethodList {
			if name := cls.freeFunc(m); types[name] {
				m.freeName = name + "_fn"
			}
		}
	}
}

// staticCallCode renders a non-virtual call of m on recv (private calls,
// super). Attr accessors have no free func: they are plain methods on the
// owner's struct, reached through the `_Owner()` every struct constraint has.
func staticCallCode(m *Method, targs string, recv string, args ast.Expr) ast.Expr {
	var argXs []ast.Expr
	if args != nil {
		argXs = []ast.Expr{args}
	}
	return staticCallX(m, targs, leaf(recv), argXs)
}

// staticCallX is staticCallCode as a node: the free func's call, else a leaf.
func staticCallX(m *Method, targs string, recvX ast.Expr, argXs []ast.Expr) ast.Expr {
	if m.Kind == kindAttrReader || m.Kind == kindAttrWriter {
		return methodCall(methodCall(recvX, "_"+m.Owner.Name), m.GoName, argXs...)
	}
	if m.Kind == kindSynth { // a metaclass's name/to_s/inspect: Go methods on *M_Meta, no free func (decision 398)
		return methodCall(recvX, m.GoName, argXs...)
	}
	return freeCallN(freeFuncName(m), targs, recvX, argXs)
}

// isDirectMethod reports whether m is emitted as a plain Go method on its
// owner (non-generic primitive classes' own non-generic methods, attr
// accessors). A generic primitive's (Array, Hash) methods are free funcs
// with a forwarder, since Go compiles every method of a generic type for
// every instantiation, used or not, but a free func only when called
// (decision 86).
func (c *Compiler) isDirectMethod(m *Method) bool {
	if m.Owner == nil {
		return false
	}
	if m.Kind == kindAttrReader || m.Kind == kindAttrWriter || m.Kind == kindSynth {
		return true
	}
	return m.Owner.GoType != "" && !m.generic() && len(m.Owner.TypeParams) == 0
}

// constraint renders the Self constraint for free funcs of owner.
func (c *Compiler) constraint(owner *Class) string {
	switch {
	case owner.universal:
		return "any"
	case owner.IsModule:
		return owner.selfName() + "[Self" + comma(strings.Join(owner.TypeParams, ", ")) + "]"
	default:
		return owner.ifaceName()
	}
}

// comma prefixes a non-empty list fragment with ", ".
func comma(s string) string {
	if s == "" {
		return ""
	}
	return ", " + s
}

// plainSelf reports a free func that takes self as its owner's interface (any for Kernel), not a type parameter
// Self: a class body, or a universal one, whose signature names no Self. It compiles once rather than once per GC
// shape plus a dictionary wrapper per class, and, not generic, it can be a function value (decision 210).
func (c *Compiler) plainSelf(m *Method) bool {
	o := m.Owner
	if o == nil || o.GoType != "" || len(o.TypeParams) > 0 || m.generic() || m.SelfType != nil || o.IsModule && !o.universal {
		return false
	}
	if m.Block != nil && (mentionsVar(m.Block.Ret) || mentionsVar(m.Block.Self) || slices.ContainsFunc(m.Block.Params, mentionsVar)) {
		return false
	}
	return !mentionsVar(m.Ret) && !slices.ContainsFunc(m.Params, func(p Param) bool { return mentionsVar(p.Type) })
}

// plainSelfType is the Go type of a plainSelf func's self.
func (c *Compiler) plainSelfType(owner *Class) string {
	if owner.universal {
		return "any"
	}
	return owner.objType()
}

// typeParamDecl renders the type parameter list of a free func.
func (c *Compiler) typeParamDecl(m *Method) string {
	var tps []string
	if m.Owner.GoType == "" && !c.plainSelf(m) {
		cons := c.constraint(m.Owner)
		switch { // `[self, name]`: a container's elements are comparable (decision 412). A caller hands its own Self on, so a program's all say it; each is a pointer or an interface, which are
		case m.File == nil || m.File.isPrelude() && !selfInContainer(m):
		case cons == "any":
			cons = "comparable"
		default:
			cons = "interface{ " + cons + "; comparable }"
		}
		tps = append(tps, "Self "+cons)
	}
	rest := make([]string, 0, len(m.Owner.TypeParams)+len(m.TypeParams))
	rest = append(rest, m.Owner.TypeParams...)
	rest = append(rest, m.TypeParams...)
	if len(rest) > 0 {
		tps = append(tps, strings.Join(rest, ", ")+" comparable")
	}
	if len(tps) == 0 {
		return ""
	}
	return "[" + strings.Join(tps, ", ") + "]"
}

// goZero is the zero value of Go type t as code: nil for any and the literal for a core value type, which gocritic's
// newDeref rejects as `*new(any)` or `*new(Boolean)`.
func goZero(t string) ast.Expr {
	switch t {
	case "any":
		return ast.NewIdent("nil")
	case "Boolean":
		return callOf(ast.NewIdent("Boolean"), ast.NewIdent("false"))
	case "Integer", "Float":
		return callOf(goExpr(t), &ast.BasicLit{Kind: token.INT, Value: "0"})
	case "String", "Symbol":
		return callOf(goExpr(t), strLit(""))
	}
	if strings.HasPrefix(t, "*") {
		return callOf(&ast.ParenExpr{X: goExpr(t)}, ast.NewIdent("nil"))
	}
	return &ast.StarExpr{X: callOf(ast.NewIdent("new"), goExpr(t))}
}

// leafOpt reports C? of a class whose Go value holds nil itself, so its C? is that type with no box: a leaf's *C
// (decision 360), any other struct class's interface CI (decision 378).
func leafOpt(t Type) bool {
	o, ok := t.(TOpt)
	return ok && nilObj(o.Elem)
}

// nilObj reports a class whose Go value can be nil: a leaf's *C or another struct class's interface (decision 378).
func nilObj(t Type) bool {
	if isStrBuf(t) { // a mutable String's nil is a nil *StrBuf, as a leaf's (decision 543)
		return true
	}
	c, ok := t.(TClass)
	return ok && !c.C.byValue && (c.C.leaf() || ifaceObj(c.C))
}

// ifaceObj is a user or gem struct class whose values are its interface CI: not a leaf, not Object or Kernel (any). The
// prelude's own classes keep the box, as for leaves: their %x{} Go is written against *CI.
func ifaceObj(k *Class) bool {
	return k.isStruct() && !k.universal && !k.leaf() && k.File != nil && !k.File.isPrelude()
}

// derefOpt is a T? value's T: the box opened, or a leaf's *C as it is (decision 360).
func derefOpt(code ast.Expr, t Type) ast.Expr { return derefOptX(code, t) }

func derefOptX(x ast.Expr, t Type) ast.Expr {
	if leafOpt(t) {
		return x
	}
	if valOpt(t) {
		return &ast.SelectorExpr{X: x, Sel: ast.NewIdent("v")}
	}
	return &ast.ParenExpr{X: &ast.StarExpr{X: x}}
}

// withDeref is e holding code's optional value dereferenced, as its node.
func withDeref(code ast.Expr, t Type, e expr) expr {
	x := derefOptX(code, t)
	e.x = x
	return e
}

// nilCode is Ruby's nil as a value of Go type goT: an rbOpt's zero for Integer?/Float? (decision 396), else Go's nil.
func nilCode(goT string) ast.Expr {
	if strings.HasPrefix(goT, "rbOpt[") {
		return &ast.CompositeLit{Type: goExpr(goT)}
	}
	return ast.NewIdent("nil")
}

// valOpt reports Integer? or Float?, held by value as rbOpt[T] (decision 396).
func valOpt(t Type) bool {
	o, ok := t.(TOpt)
	return ok && valScalar(o.Elem)
}

func valScalar(t Type) bool {
	c, ok := t.(TClass)
	return ok && len(c.Args) == 0 && ((c.C.Name == "Integer" || c.C.Name == "Float") && c.C.GoType != "" || c.C.byValue) // a value class's C? too (decision 441)
}

// optIsNil is the Go test that T? code is nil.
func optIsNil(code ast.Expr, t Type) ast.Expr {
	if valOpt(t) {
		return &ast.UnaryExpr{Op: token.NOT, X: selX(code, "ok")}
	}
	return &ast.BinaryExpr{X: code, Op: token.EQL, Y: ast.NewIdent("nil")}
}

// optNotNil is the Go test that T? code holds a value.
func optNotNil(code ast.Expr, t Type) ast.Expr {
	if valOpt(t) {
		return selX(code, "ok")
	}
	return &ast.BinaryExpr{X: code, Op: token.NEQ, Y: ast.NewIdent("nil")}
}

// boxedValOpt reports a signature's X? whose X is a type variable bound to Integer or Float: generic Go holds it as *T
// where the caller's T? is rbOpt[T] (decision 396).
func boxedValOpt(decl Type, env map[string]Type) bool {
	o, ok := decl.(TOpt)
	return ok && mentionsVar(o.Elem) && valScalar(subst(o.Elem, env))
}

// optOf converts untyped code to elem? (OptOf), a leaf's straight to its *C (decision 360).
func (c *Compiler) optOf(elem Type, code ast.Expr) ast.Expr {
	return c.optOfX(elem, code)
}

// optOfX is optOf around x.
func (c *Compiler) optOfX(elem Type, x ast.Expr) ast.Expr {
	name := strLit(elem.String())
	if nilObj(elem) {
		return goCall("rbOptNil", "["+c.goType(elem)+"]", x, name)
	}
	if isClass(elem, "Integer") {
		return goCall("rbOptAsInt", "", x)
	}
	if valScalar(elem) {
		return goCall("rbOptOf", "["+c.goType(elem)+"]", x, name)
	}
	return goCall("OptOf", "["+c.goType(elem)+"]", x, name)
}

// optAny boxes a T? value as untyped (Opt), a leaf's *C as rbPtrAny does (decision 360).
func (c *Compiler) optAny(code ast.Expr, t Type) ast.Expr { return c.optAnyX(code, t) }

// optAnyX is optAny around x.
func (c *Compiler) optAnyX(x ast.Expr, t Type) ast.Expr {
	if leafOpt(t) && leafRecv(t.(TOpt).Elem) {
		return goCall("rbPtrAny", "["+t.(TOpt).Elem.(TClass).C.Name+"]", x)
	}
	if leafOpt(t) { // a nil interface is a nil any
		return goCall("any", "", x)
	}
	if valOpt(t) {
		return methodCall(x, "rbAny")
	}
	return goCall("Opt", "", x)
}

// boxedLeafOpt is the leaf class C where a signature's X? has a type variable in X bound to C: the generic Go code
// holds it as *V with V = *C, a **C, where the caller's C? is *C (decision 360).
func boxedLeafOpt(decl Type, env map[string]Type) ast.Expr {
	o, ok := decl.(TOpt)
	if !ok || !mentionsVar(o.Elem) {
		return nil
	}
	switch t := subst(o.Elem, env).(type) {
	case TClass:
		if nilObj(t) {
			return goExpr(t.C.objType())
		}
	case TStrBuf:
		return &ast.StarExpr{X: ast.NewIdent("StrBuf")}
	case TAny, TFunc, TNil, TOpt, TTuple, TUnion, TVar, TVoid:
	}
	return nil
}

// leafOptType is a leaf's C?: its *C, nil its nil, noted for the box helpers (decision 360).
func (c *Compiler) leafOptType(t TOpt) string {
	if valOpt(t) { // Integer?/Float?: the value and a flag (decision 396)
		return "rbOpt[" + c.goType(t.Elem) + "]"
	}
	s := c.goType(t.Elem)
	if !leafRecv(t.Elem) || c.quietTypes { // an interface: a nil one boxed into any is already nil
		return s
	}
	if c.leafBoxes == nil {
		c.leafBoxes = map[string]bool{}
	}
	c.leafBoxes[s] = true
	return s
}

// selfInContainer reports m's signature putting Self inside a generic type (a tuple, an Array), whose type arguments
// Go requires comparable: a bare interface-constrained type parameter is not.
func selfInContainer(m *Method) bool {
	var in func(t Type, nested bool) bool
	in = func(t Type, nested bool) bool {
		switch t := t.(type) {
		case TStrBuf:
			return false // a leaf, as nil is (decision 543, §10.6)
		case TVar:
			return nested && t.Name == "Self"
		case TOpt:
			return in(t.Elem, nested)
		case TTuple:
			return slices.ContainsFunc(t.Elems, func(e Type) bool { return in(e, true) })
		case TClass:
			return slices.ContainsFunc(t.Args, func(e Type) bool { return in(e, true) })
		case TFunc:
			return slices.ContainsFunc(t.Params, func(e Type) bool { return in(e, nested) }) || in(t.Ret, nested)
		case TUnion:
			return slices.ContainsFunc(t.Members, func(e Type) bool { return in(e, nested) })
		case TAny, TNil, TVoid: // no type variables inside
		}
		return false
	}
	if in(m.Ret, false) || slices.ContainsFunc(m.Params, func(p Param) bool { return in(p.Type, false) }) {
		return true
	}
	return m.Block != nil && (in(m.Block.Ret, false) || slices.ContainsFunc(m.Block.Params, func(t Type) bool { return in(t, false) }))
}
