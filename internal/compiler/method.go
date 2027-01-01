package compiler

import (
	"fmt"
	"go/ast"
	"go/token"
	"maps"
	"slices"
	"strconv"
	"strings"

	parser "github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// methodFn reports whether t is a Method or UnboundMethod (kind), and its Proc type F when it still has one (decision 141).
func methodFn(t Type) (kind string, fn TFunc, typed bool) {
	tc, ok := t.(TClass)
	if !ok || len(tc.Args) != 1 || tc.C.RubyName != "Method" && tc.C.RubyName != "UnboundMethod" {
		return "", TFunc{}, false
	}
	fn, typed = tc.Args[0].(TFunc)
	return tc.C.RubyName, fn, typed
}

// genMethodObject is Kernel#method/public_method and Module#instance_method/public_instance_method with a literal name.
func (f *fctx) genMethodObject(n parser.Node, recv expr, name string, args []parser.Node, block parser.Node) (expr, bool) {
	unbound, ok := methodObjName(name)
	if !ok || len(args) != 1 || block != nil {
		return expr{}, false
	}
	if f.resolve(recv.typ, name) != nil {
		return expr{}, false // the receiver's own `method` (Net::HTTP's requests)
	}
	lit := literalName(args[0])
	if lit == "" {
		if !unbound && f.lenient() && !isSplat(args[0]) {
			return f.genNamedMethod(n, recv, name, args[0]), true
		}
		f.errorf(n, "%s needs a literal name, a Symbol or String: the method is found at compile time (decision 141)", name)
	}
	public := strings.HasPrefix(name, "public_")
	if unbound {
		return f.genUnboundMethod(n, recv, lit, public), true
	}
	return f.genBoundMethod(n, recv, lit, public), true
}

// methodObjName is a name that makes a method object, and whether it is an unbound one.
func methodObjName(name string) (unbound, ok bool) {
	unbound = name == "instance_method" || name == "public_instance_method"
	return unbound, unbound || name == "method" || name == "public_method"
}

// genericParameters is `K.method(:tcp).parameters` of a generic method, whose Method object has no one signature: the
// list is known without making it (redis-client asks whether Socket.tcp takes resolv_timeout:, decision 599).
func (f *fctx) genericParameters(n *parser.CallNode) (expr, bool) {
	r, ok := n.Receiver.(*parser.CallNode)
	if !ok || n.Name != "parameters" || n.Arguments != nil || n.Block != nil || r.Name != "method" || r.Receiver == nil || r.Block != nil || len(callArgs(r)) != 1 {
		return expr{}, false
	}
	cls, name := f.classRef(r.Receiver), literalName(callArgs(r)[0])
	if cls == nil || cls.meta == nil || name == "" || cls.meta.lookup("method") != nil && !cls.meta.lookup("method").M.File.isPrelude() {
		return expr{}, false
	}
	e := cls.meta.lookup(name)
	if e == nil || !e.M.generic() {
		return expr{}, false
	}
	ps, _ := methodParams(e.M, false)
	sym := func(s string) parser.Node {
		return &parser.SymbolNode{Location: n.Location, Unescaped: parser.RubyString{Value: s}}
	}
	list := &parser.ArrayNode{Location: n.Location}
	for _, p := range ps {
		pair := &parser.ArrayNode{Location: n.Location, Elements: []parser.Node{sym(p[0])}}
		if p[1] != "" {
			pair.Elements = append(pair.Elements, sym(p[1]))
		}
		list.Elements = append(list.Elements, pair)
	}
	syms := TClass{C: f.c.classes["Array"], Args: []Type{f.cls("Symbol")}}
	return f.genExpr(list, TClass{C: f.c.classes["Array"], Args: []Type{syms}}), true
}

// methodTarget checks that e can stand behind a Method value.
func (f *fctx) methodTarget(n parser.Node, e *entry, name string, public bool) {
	m := e.M
	switch {
	case public && (m.Private || m.Protected):
		f.errorf(n, "undefined public method '%s': it is private", name)
	case m.generic():
		f.errorf(n, "%s is generic: a Method needs one signature (decision 141)", name)
	case needsBlock(m) && !f.lenient():
		f.errorf(n, "%s takes a block, which Method#call cannot pass (decision 141)", name)
	case slices.ContainsFunc(m.Params, func(p Param) bool { return p.Keyword && !p.KwRest && p.Default == nil }):
		f.errorf(n, "%s has required keywords, which Method#call cannot pass (decision 141)", name)
	}
}

// needsBlock reports a method whose block is required: a Method of it (gem code only, Homebrew's
// `instance_method(:brew).owner`) is built for its reflection, and calling it raises LocalJumpError without running
// it, as the method would at its first yield (decision 281). ponytail: statements before that yield do not run.
func needsBlock(m *Method) bool { return m.Block != nil && !m.Block.Optional }

// noBlockDyn is a needsBlock Method's dyn: it raises as the call does.
func noBlockDyn() ast.Expr {
	return lineLit("(any, ...any) any", exprS(noBlockPanic()))
}

func noBlockPanic() ast.Expr {
	return goCall("panic", "", goCall("NewLocalJumpError", "", goCall("Ref", "", goCall("String", "", strLit("no block given (yield)")))))
}

// noBlockCall is a needsBlock Method's call: its arguments unused.
func (f *fctx) noBlockCall(args []parser.Node) expr {
	for _, a := range args {
		f.discardStmt(xOf(a.(*exprNode).e))
	}
	return expr{x: noBlockPanic(), noreturn: true}
}

// dynCallLit is func(o_ any, args ...any) any { return rbDynName(how, o_, args...) }: a Method's dyn through the dispatcher.
func dynCallLit(name, how string) *ast.FuncLit {
	call := spreadCall(ast.NewIdent("rbDyn"+goMethodName(name)), ast.NewIdent(how), ast.NewIdent("o_"), leaf("args"))
	return lineLit("(o_ any, args ...any) any", retX(call))
}

// methodSig is a Method's F: self when unbound, m's required positional parameters as pt types them, and ret. Code
// generation and the type graph both build F here (decision 579).
func methodSig(m *Method, self Type, pt func(Param) Type, ret Type) TFunc {
	var ps []Type
	if self != nil {
		ps = append(ps, self)
	}
	for _, p := range m.Params {
		if !p.Rest && !p.Keyword && p.Default == nil {
			ps = append(ps, pt(p))
		}
	}
	if ret == nil {
		ret = TVoid{}
	}
	var opt optArgs
	switch more := slices.ContainsFunc(m.Params, func(p Param) bool { return p.Rest || p.KwRest || p.Default != nil }); {
	case (more || len(overloads(m)) > 0) && cStyleParams(m):
		opt = optC
	case more:
		opt = optRuby
	}
	return TFunc{Params: ps, Ret: ret, Proc: true, Opt: opt}
}

// optProc is `m.to_proc` for a Method of F that takes more arguments than F names: F's parameters, then any others.
func optProc(ft TFunc) TFunc {
	return TFunc{Params: append(slices.Clone(ft.Params), TAny{}), Rest: true, Ret: ft.Ret, Proc: true, Opt: ft.Opt}
}

// methodDyn is a receiver whose `method(:name)` is found when it runs, a Method[untyped]: an untyped, nil or abstract
// value, and a gem's union or nilable one (decision 244).
func methodDyn(recv Type, lenient bool) bool {
	return isAny(recv) || isNil(recv) || isAbstract(recv) || (isUnion(recv) || isOpt(recv)) && lenient
}

// methodFnOf is the definition a bound Method of e takes F from, the overload of fewest arguments (`first`,
// `__first_0`), and whether its twin is picked from the argument's class at run time, a Method[untyped].
func methodFnOf(e *entry) (fe *entry, twins bool) {
	fe = printedOf(e)
	if o := minOverload(e); o != nil {
		fe = o
	}
	return fe, hasClassTwins(fe)
}

// methodValueType is what a typed Method or UnboundMethod answers from F alone: its result for a call, F as a Proc,
// a Method of F without its receiver for a bind, a Proc per parameter for curry. known is a name F answers at all.
func (c *Compiler) methodValueType(kind string, ft TFunc, name string) (t Type, known bool) {
	switch kind + "#" + name {
	case "UnboundMethod#bind":
		if len(ft.Params) == 0 {
			return nil, true
		}
		return TClass{C: c.classes["Method"], Args: []Type{TFunc{Params: ft.Params[1:], Ret: ft.Ret, Proc: true, Opt: ft.Opt}}}, true
	case "Method#call", "Method#[]", "Method#===", "UnboundMethod#bind_call":
		return ft.Ret, true
	case "Method#to_proc":
		if ft.Opt != 0 {
			return optProc(ft), true
		}
		return ft, true
	case "Method#curry":
		if len(ft.Params) == 0 {
			return ft, true
		}
		return curryType(ft, len(ft.Params)), true
	}
	return nil, false
}

// methodValue is methodValueType's type for a name it answers.
func (c *Compiler) methodValue(kind string, ft TFunc, name string) Type {
	t, _ := c.methodValueType(kind, ft, name)
	return t
}

// methodFnType is F: the target's required positional parameters and its result, bound by env.
func (f *fctx) methodFnType(n parser.Node, e *entry, env map[string]Type, self Type) TFunc {
	ft := methodSig(e.M, self, func(p Param) Type { return subst(p.Type, env) }, subst(e.M.Ret, env))
	var vars []string
	freeVars(ft, &vars)
	if slices.ContainsFunc(vars, func(v string) bool { return v != "Self" }) {
		f.errorf(n, "%s's signature %s depends on its receiver's type arguments, which a Method cannot carry (decision 141)", e.M.Name, ft)
	}
	return ft
}

// methodRecv holds a receiver in a temp: Go closures capture variables, and Ruby's Method keeps the object it was taken from.
func (f *fctx) methodRecv(recv expr) expr {
	if srcIs(recv.x, f.selfCode) || recv.lit || recv.classObj {
		return recv
	}
	tmp := f.newTmp()
	f.define(goExpr(tmp), nodeOf(recv))
	recv.x, recv.view = ast.NewIdent(tmp), nil
	return recv
}

// fieldOf selects a field of the struct code points to; a composite literal `&T{}` needs parentheses first.
func fieldOf(code ast.Expr, field string) ast.Expr {
	if startsAddrOrDeref(code) {
		return selX(&ast.ParenExpr{X: code}, field)
	}
	return selX(code, field)
}

// startsAddrOrDeref reports whether x's Go starts with & or *.
func startsAddrOrDeref(x ast.Expr) bool {
	for {
		switch y := x.(type) {
		case *ast.UnaryExpr:
			return y.Op == token.AND
		case *ast.StarExpr:
			return true
		case *ast.Ident:
			return strings.HasPrefix(y.Name, "&") || strings.HasPrefix(y.Name, "*")
		case *ast.CallExpr:
			x = y.Fun
		case *ast.SelectorExpr:
			x = y.X
		case *ast.IndexExpr:
			x = y.X
		case *ast.IndexListExpr:
			x = y.X
		case *ast.SliceExpr:
			x = y.X
		case *ast.TypeAssertExpr:
			x = y.X
		case *ast.BinaryExpr:
			x = y.X
		case *ast.CompositeLit:
			if y.Type == nil {
				return false
			}
			x = y.Type
		default:
			return false
		}
	}
}

// funcClosure is a Go func literal over params whose body is call's result.
func (f *fctx) funcClosure(n parser.Node, params []Type, ret Type, call func(args []parser.Node) expr) string {
	b := &stmtList{}
	savedBuf, savedIndent := f.buf, f.indent
	savedBegins, savedRetVar, savedWrap := f.begins, f.retVar, f.wrap
	f.buf, f.indent = b, 1
	f.begins, f.retVar, f.wrap = 0, "ret_", nil
	f.closures++
	ps := make([]string, len(params))
	nodes := make([]parser.Node, len(params))
	for i, t := range params {
		v := f.newTmp()
		ps[i] = v + " " + f.c.goType(t)
		nodes[i] = &exprNode{Node: n, e: expr{x: goExpr(v), typ: t}}
	}
	res := call(nodes)
	switch {
	case isVoid(ret):
		if !noGo(res.x) && !isNilIdent(res.x) {
			f.exprStmt(nodeOf(res))
		}
	case res.noreturn:
		f.exprStmt(nodeOf(res))
	default:
		f.returnStmt(f.coerce(n, res, ret))
	}
	body := b.String()
	f.closures--
	f.buf, f.indent = savedBuf, savedIndent
	f.begins, f.retVar, f.wrap = savedBegins, savedRetVar, savedWrap
	retS := ""
	if !isVoid(ret) {
		retS = " " + f.c.goType(ret)
	}
	return "func(" + strings.Join(ps, ", ") + ")" + retS + " {\n" + body + "}"
}

// dynClosure is a Method's dyn: the target called from an untyped argument list on receiver o, as decision 32's wrappers call it; static calls e's own definition, not an override (an UnboundMethod's).
func (f *fctx) dynClosure(e *entry, recvT Type, env map[string]Type, private, static bool) ast.Expr {
	if o := e.M.Owner; o != nil && o.IsModule && !o.universal && f.c.goType(recvT) == "any" {
		// a module's free func needs its includer's Go type, known only at run time: the dispatcher finds it
		f.c.noteDyn(e.M.Name)
		how := "rbCall"
		if private {
			how = "rbFCall"
		}
		return dynCallLit(e.M.Name, how)
	}
	b := &stmtList{}
	savedBuf, savedIndent, savedImplicit, savedStatic := f.buf, f.indent, f.implicitCall, f.staticDef
	f.buf, f.indent, f.implicitCall = b, 1, private
	if static {
		f.staticDef = e.M
	}
	f.closures++
	r := expr{x: ast.NewIdent("o_"), typ: recvT}
	switch {
	case e.M.Owner == nil: // a top-level def ignores its receiver
		r = expr{x: goExpr(f.selfCode), typ: f.selfType}
		f.assignTo(leaf("_"), ast.NewIdent("o_"))
	case f.c.goType(recvT) != "any":
		r.x = leaf("r_")
		f.define(leaf("r_"), callOf(&ast.IndexExpr{X: leaf("rbAs"), Index: f.c.goTypeX(recvT)}, ast.NewIdent("o_"), strLit(recvT.String())))
		if e.M.postCount() > 0 {
			f.assignTo(leaf("_"), leaf("r_")) // emitDynCall's post-parameter call may only panic (decision 23)
		}
	}
	f.c.emitDynCall(f, e, r, env, false)
	f.closures--
	body := b.String()
	f.buf, f.indent, f.implicitCall, f.staticDef = savedBuf, savedIndent, savedImplicit, savedStatic
	return goExpr("func(o_ any, args ...any) any {\n" + body + "}")
}

// hasClassTwins is whether e is a Kernel function with decision 12 class twins (`putc`, `__putc_string`): its F would
// name only the base def's parameter classes. Other owners keep their typed F (`"s".method(:index).to_proc`).
func hasClassTwins(e *entry) bool {
	if e.M.Owner == nil || e.M.Owner.RubyName != "Kernel" {
		return false
	}
	if _, op := opNames[e.M.Name]; op || !classTwins(e.M.Name) { // an operator keeps its typed F: `2.method(:==)` in a `when`
		return false
	}
	prefix := "__" + overloadBase(e.M.Name) + "_"
	for _, x := range e.M.Owner.methodSet() {
		if isTwinName(x.M.Name, prefix) {
			_, err := strconv.Atoi(x.M.Name[len(prefix):])
			if err != nil {
				return true
			}
		}
	}
	return false
}

// genBoundMethod is recv.method(:name): a Method[F] holding a closure over recv.
func (f *fctx) genBoundMethod(n parser.Node, recv expr, name string, public bool) expr {
	mc := f.c.classes["Method"]
	if isOpt(recv.typ) && !f.lenient() {
		f.errorf(n, "possibly-nil %s has no method %s; check it first", recv.typ, name)
	}
	self := srcIs(recv.x, f.selfCode)
	if !self && methodDyn(recv.typ, f.lenient()) {
		// a gem's union (`pattern.method(:convert)` after `respond_to?(:convert)`) is untyped here too (decision 244)
		return f.genDynMethod(n, withNode(f.coerce(n, recv, TAny{}), TAny{}), name, public)
	}
	e := f.resolve(recv.typ, name)
	if e == nil {
		f.errorf(n, "undefined method '%s' for %s", name, recv.typ)
	}
	if public && kernelModuleFunction(e.M, recv.typ) { // Kernel.public_method(:puts): public on Kernel itself (decision 139)
		public = false
	}
	env := f.callEnv(n, e, recv)
	fe, twins := methodFnOf(e) // F's source
	f.methodTarget(n, fe, name, public)
	if twins { // `method(:putc).call("x")`: the twin is picked from the argument's class at run time
		r := f.methodRecv(recv)
		t := TClass{C: mc, Args: []Type{TAny{}}}
		code := ast.Expr(&ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: &ast.IndexExpr{X: ast.NewIdent("Method"), Index: leaf("any")}, Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("dyn"), Value: f.dynClosure(e, recv.typ, env, !public, false)}, &ast.KeyValueExpr{Key: leaf("recv"), Value: f.coerce(n, r, TAny{})}, &ast.KeyValueExpr{Key: ast.NewIdent("info"), Value: f.boundInfo(n, e, r, name)}}}})
		return expr{x: code, typ: t}
	}
	ft := f.methodFnType(n, fe, f.callEnv(n, fe, recv), nil)
	if fe != e { // F is the shortest overload's
		ft.Opt = optC
	}
	r := f.methodRecv(recv)
	fn := f.funcClosure(n, ft.Params, ft.Ret, func(args []parser.Node) expr {
		if needsBlock(fe.M) {
			return f.noBlockCall(args)
		}
		saved := f.implicitCall
		f.implicitCall = !public
		defer func() { f.implicitCall = saved }()
		return f.genMethodCall(n, r, name, args, nil)
	})
	dyn := noBlockDyn()
	if !needsBlock(e.M) || f.lenient() { // a gem's `@enforcer.call(event) do ... end`: Method#call passes its block on to the dispatcher (decision 444)
		dyn = f.dynClosure(e, recv.typ, env, !public, false)
	}
	t := TClass{C: mc, Args: []Type{ft}}
	code := ast.Expr(&ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: goExpr(strings.TrimPrefix(f.c.goType(t), "*")), Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("fn"), Value: callOf(leaf("Ref"), goExpr(fn))}, &ast.KeyValueExpr{Key: ast.NewIdent("dyn"), Value: dyn}, &ast.KeyValueExpr{Key: leaf("recv"), Value: f.coerce(n, r, TAny{})}, &ast.KeyValueExpr{Key: ast.NewIdent("info"), Value: f.boundInfo(n, e, r, name)}}}})
	return expr{x: code, typ: t}
}

// genDynMethod is method(:name) on an untyped receiver: called through the dispatcher, its signature unknown.
func (f *fctx) genDynMethod(n parser.Node, recv expr, name string, public bool) expr {
	if f.m == nil || !f.m.quietDynamic {
		f.noteDynSite(n, n, recv.typ, fmt.Sprintf("dynamic call: method(:%s) on %s", name, recv.typ))
		f.warn(n, "dynamic call: method(:%s) on %s", name, recv.typ)
	}
	f.c.noteDyn(name)
	how := "rbFCall"
	if public {
		how = "rbCall"
	}
	r := f.methodRecv(recv)
	dyn := dynCallLit(name, how)
	t := TClass{C: f.c.classes["Method"], Args: []Type{TAny{}}}
	methodAny := &ast.IndexExpr{X: ast.NewIdent("Method"), Index: leaf("any")}
	// func(r_ any) *Method[any] { stmts... }(recv): the receiver is bound once
	bindOnce := func(key ast.Expr, stmts ...ast.Stmt) expr {
		info := addr(&ast.CompositeLit{Type: ast.NewIdent("rbMethodInfo"), Elts: xs(&ast.KeyValueExpr{Key: ast.NewIdent("name"), Value: strLit(name)}, &ast.KeyValueExpr{Key: ast.NewIdent("key"), Value: key})})
		m := addr(&ast.CompositeLit{Type: methodAny, Elts: xs(&ast.KeyValueExpr{Key: ast.NewIdent("dyn"), Value: dyn}, &ast.KeyValueExpr{Key: leaf("recv"), Value: leaf("r_")}, &ast.KeyValueExpr{Key: ast.NewIdent("info"), Value: info})})
		lit := lineLit("(r_ any) *Method[any]", append(stmts, retX(m))...)
		return expr{x: callOf(lit, f.coerce(n, r, TAny{})), typ: t}
	}
	if public { // MRI's public_method raises at the call: a private Kernel function is not public on any receiver
		if e := f.c.classes["Object"].lookup(name); e != nil && e.M.Private {
			f.c.noteRespond(name)
			key := goExpr(strconv.Quote("?#" + name))
			if fn := f.c.noteAliasKey(name); fn != "" {
				key = callOf(goExpr(fn), leaf("r_"))
			}
			// the receiver is bound once: it is both checked and kept
			check := goCall("rbPublicMethodCheck", "", strLit(name), leaf("r_"), goCall("rbResponds"+goMethodName(name), "", leaf("r_"), leaf("false")))
			return bindOnce(key, exprS(check))
		}
	}
	if fn := f.c.noteAliasKey(name); fn != "" { // `p.method(:succ) == p.method(:next)` on an untyped p (prime's alias, decision 418)
		return bindOnce(callOf(goExpr(fn), leaf("r_")))
	}
	code := ast.Expr(&ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: &ast.IndexExpr{X: ast.NewIdent("Method"), Index: leaf("any")}, Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("dyn"), Value: dyn}, &ast.KeyValueExpr{Key: leaf("recv"), Value: f.coerce(n, r, TAny{})}, &ast.KeyValueExpr{Key: ast.NewIdent("info"), Value: &ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: ast.NewIdent("rbMethodInfo"), Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("name"), Value: strLit(name)}, &ast.KeyValueExpr{Key: ast.NewIdent("key"), Value: strLit("?#" + name)}}}}}}}})
	return expr{x: code, typ: t}
}

// aliasKeyClasses are the struct classes where name shares its def with another name (`alias next succ`): there a
// dynamic method(:name)'s key is the def's, as methodInfo's is, so the aliases compare equal.
func (c *Compiler) aliasKeyClasses(name string) []*Class {
	var out []*Class
	for _, cls := range c.classList {
		if !cls.isStruct() || cls.IsModule || cls.metaOf != nil || len(cls.TypeParams) > 0 {
			continue
		}
		e := cls.lookup(name)
		if e == nil || e.M.Node == nil || e.M.File == nil || e.M.File.isPrelude() || e.M.Kind != kindDef {
			continue
		}
		for _, o := range cls.methodSet() {
			if o.M != e.M && o.M.Node == e.M.Node {
				out = append(out, cls)
				break
			}
		}
	}
	return out
}

// noteAliasKey names rbMethodKey_X for name, or "" when no class aliases it.
func (c *Compiler) noteAliasKey(name string) string {
	if len(c.aliasKeyClasses(name)) == 0 {
		return ""
	}
	if c.aliasKeys == nil {
		c.aliasKeys = map[string]bool{}
	}
	c.aliasKeys[name] = true
	return "rbMethodKey_" + goMethodName(name)
}

// emitAliasKeys emits each noted rbMethodKey_X: a type switch over aliasKeyClasses, "?#name" for any other receiver.
func (c *Compiler) emitAliasKeys() {
	for _, name := range slices.Sorted(maps.Keys(c.aliasKeys)) {
		var arms []ast.Stmt
		for _, cls := range c.aliasKeyClasses(name) {
			m := cls.lookup(name).M
			owner := m.Owner.RubyName
			arms = append(arms, &ast.CaseClause{List: []ast.Expr{goExpr(cls.concreteType())}, Body: []ast.Stmt{retX(strLit(owner + "#@" + m.File.Name + ":" + strconv.Itoa(m.Node.Location.StartOffset)))}})
		}
		arms = append(arms, &notedStmt{Stmt: &ast.CaseClause{}, note: "// gocritic rejects the one-case switch pruning can leave"})
		sw := &ast.TypeSwitchStmt{Assign: &ast.ExprStmt{X: &ast.TypeAssertExpr{X: ast.NewIdent("o")}}, Body: &ast.BlockStmt{List: arms}}
		c.decl(c.funcOf("", "rbMethodKey_"+goMethodName(name), "", "o any", "string", sw, retX(strLit("?#"+name))), false, "")
	}
}

// dynArity is `x.method(:name).arity` on an untyped x, which decides how a gem calls it (hashie's `to_hash` with or
// without options): the program's classes are known, so a switch over them answers it (decision 664).
func (f *fctx) dynArity(n *parser.CallNode) (expr, bool) {
	r, ok := n.Receiver.(*parser.CallNode)
	if !ok || n.Name != "arity" || n.Arguments != nil || n.Block != nil || r.Name != "method" || r.Receiver == nil || r.Block != nil || len(callArgs(r)) != 1 {
		return expr{}, false
	}
	name := literalName(callArgs(r)[0])
	if name == "" || !isAny(f.probeType(r.Receiver, nil)) {
		return expr{}, false
	}
	if f.c.dynArities == nil {
		f.c.dynArities = map[string]bool{}
	}
	f.c.dynArities[name] = true
	return expr{x: goCall("rbArity_"+goMethodName(name), "", f.coerce(r, f.genExpr(r.Receiver, nil), TAny{})), typ: f.cls("Integer")}, true
}

// emitDynArities emits each noted rbArity_X: the arity of X by the receiver's class, MRI's NameError where it has none.
func (c *Compiler) emitDynArities() {
	for _, name := range slices.Sorted(maps.Keys(c.dynArities)) {
		ids := map[int][]ast.Expr{}
		for _, cls := range c.classList {
			if cls.IsModule || cls.universal {
				continue
			}
			if e := cls.lookup(name); e != nil {
				_, n := methodParams(e.M, len(overloads(e.M)) > 0)
				ids[n] = append(ids[n], intLit(strconv.Itoa(c.classID(cls))))
			}
		}
		arms := make([]ast.Stmt, 0, len(ids)+1)
		for _, n := range slices.Sorted(maps.Keys(ids)) {
			arms = append(arms, caseOf(ids[n], retX(intLit(strconv.Itoa(n)))))
		}
		arms = append(arms, caseOf(nil)) // default: gocritic rejects a one-case switch
		sw := &ast.SwitchStmt{Tag: goCall("rbClassID", "", id("o")), Body: &ast.BlockStmt{List: arms}}
		msg := &ast.BinaryExpr{X: strLit("undefined method '" + name + "' for class '"), Op: token.ADD, Y: &ast.BinaryExpr{X: goCall("rbClassName", "", id("o")), Op: token.ADD, Y: strLit("'")}}
		c.decl(c.funcOf("", "rbArity_"+goMethodName(name), "", "o any", "Integer", sw,
			panicX(goCall("NewNameError", "", goCall("Ref", "", goCall("String", "", msg))))), false, "")
	}
}

// genUnboundMethod is Klass.instance_method(:name): UnboundMethod[^(Klass, ...) -> R], a closure taking the receiver first.
func (f *fctx) genUnboundMethod(n parser.Node, recv expr, name string, public bool) expr {
	meta := f.metaOfType(recv.typ)
	if meta == nil {
		f.errorf(n, "instance_method needs a class or module (decision 141)")
	}
	// `self.class.instance_method(:m)` (Homebrew's Formula#initialize): the class is known only at run time, so the
	// method dispatches through the receiver it is bound to and owner comes from the class object (decision 281)
	runTime := !recv.classObj && !srcIs(recv.x, f.selfCode)
	cls := meta.metaOf
	if len(cls.TypeParams) > 0 {
		f.errorf(n, "%s.instance_method: %s is generic, and an UnboundMethod cannot carry its type arguments; use obj.method(:%s) (decision 141)", cls.RubyName, cls.RubyName, name)
	}
	self := cls.instance()
	e := f.resolve(self, name)
	if e == nil {
		f.errorf(n, "undefined method '%s' for class '%s'", name, cls.RubyName)
	}
	f.methodTarget(n, e, name, public)
	var recvTmp string
	if runTime {
		recvTmp = f.newTmp()
		f.define(goExpr(recvTmp), nodeOf(recv))
		f.discardStmt(goIdentOr(recvTmp)) // no subclass may override name
	} else if !recv.classObj {
		f.discard(recv)
	}
	env := f.callEnv(n, e, expr{typ: self})
	ft := f.methodFnType(n, e, env, self)
	m := e.M
	static := !runTime && !m.File.isPrelude() && m.Kind == kindDef && m.Owner != nil && m.Owner.isStruct()
	fn := f.funcClosure(n, ft.Params, ft.Ret, func(args []parser.Node) expr {
		r := args[0].(*exprNode).e
		if needsBlock(m) {
			return f.noBlockCall(args)
		}
		if static {
			// MRI binds this definition, not a subclass's override
			codes, restIdx := f.genArgs(n, m, env, args[1:], nil)
			if m.Block != nil && !m.Iterator { // an optional block's Go param, before a rest's (matrix's `collect(which = :all, &block)`, decision 414)
				if restIdx < 0 {
					restIdx = len(codes)
				}
				codes = slices.Insert(codes, restIdx, ast.Expr(leaf("nil")))
			}
			return withNode(staticCall(m, "", nodeOf(r), codes), ft.Ret)
		}
		saved := f.implicitCall
		f.implicitCall = !public
		defer func() { f.implicitCall = saved }()
		return f.genMethodCall(n, r, name, args[1:], nil)
	})
	dyn := noBlockDyn()
	if !needsBlock(m) {
		dyn = f.dynClosure(e, self, env, !public, static)
	}
	t := TClass{C: f.c.classes["UnboundMethod"], Args: []Type{ft}}
	info := f.methodInfo(n, e)
	if runTime {
		info = f.switchInfo(n, e, goIdentOr(recvTmp), cls, name, func(sub *Class) string {
			if sub.meta == nil {
				return ""
			}
			return "*" + sub.meta.Name
		})
	}
	code := ast.Expr(&ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: goExpr(strings.TrimPrefix(f.c.goType(t), "*")), Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("fn"), Value: callOf(leaf("Ref"), goExpr(fn))}, &ast.KeyValueExpr{Key: ast.NewIdent("dyn"), Value: dyn}, &ast.KeyValueExpr{Key: ast.NewIdent("info"), Value: info}}}})
	return expr{x: code, typ: t}
}

// boundInfo is methodInfo for the definition r's class answers: a subclass overriding name is found by a type switch over the closed world's subclasses.
func (f *fctx) boundInfo(n parser.Node, e *entry, r expr, name string) ast.Expr {
	var cls *Class
	switch t := r.typ.(type) {
	case TStrBuf:
		panic(strBufUnhandled("boundInfo"))
	case TClass:
		cls = t.C
	case TVar:
		if t.Name == "Self" {
			cls = f.owner
		}
	case TAny, TFunc, TNil, TOpt, TTuple, TUnion, TVoid: // no subclasses to switch over
	}
	return f.switchInfo(n, e, xOf(r), cls, name, func(sub *Class) string { return sub.concreteType() })
}

// switchInfo is methodInfo for the definition the run-time class answers: a type switch on code over cls's
// subclasses that override name, each case typed by goName (the instance's type, or its class object's).
func (f *fctx) switchInfo(n parser.Node, e *entry, code ast.Expr, cls *Class, name string, goName func(*Class) string) ast.Expr {
	base := f.methodInfo(n, e)
	if cls == nil || !cls.isStruct() || cls.universal || cls.metaOf != nil || len(cls.TypeParams) > 0 {
		return base
	}
	var cases []ast.Stmt
	var firstType string
	var firstInfo ast.Expr
	var walk func(k *Class)
	walk = func(k *Class) {
		for _, sub := range k.Subclasses {
			if sub.metaOf != nil || len(sub.TypeParams) > 0 {
				continue
			}
			if se := sub.lookup(name); se != nil && se.M != e.M && goName(sub) != "" {
				info := f.methodInfo(n, se)
				cases = append(cases, caseOf(xs(typeX(goName(sub))), retX(info)))
				if firstInfo == nil {
					firstType, firstInfo = goName(sub), info
				}
			}
			walk(sub)
		}
	}
	walk(cls)
	switch len(cases) {
	case 0:
		return base
	case 1: // a one-case type switch fails gocritic's singleCaseSwitch
		test := define([]ast.Expr{id("_"), id("ok")}, assertX(goCall("any", "", code), firstType))
		return callOf(blockLit("() *rbMethodInfo", ifThen(test, id("ok"), retX(firstInfo)), retX(base)))
	}
	return callOf(blockLit("() *rbMethodInfo", typeSwitch("", goCall("any", "", code), cases...), retX(base)))
}

// overloads are a prelude method's twins by argument count (decision 12): `__first_0` for `first`.
func overloads(m *Method) []entry {
	if m.Owner == nil || strings.HasPrefix(m.Name, "__") {
		return nil
	}
	prefix := "__" + overloadBase(m.Name) + "_"
	var out []entry
	for _, x := range m.Owner.methodSet() {
		n, ok := strings.CutPrefix(x.M.Name, prefix)
		if ok && n != "" && strings.Trim(n, "0123456789") == "" {
			out = append(out, x)
		}
	}
	return out
}

// minOverload is the twin of e taking fewer required arguments than e, if any.
func minOverload(e *entry) *entry {
	var best *entry
	least := requiredArgs(e.M)
	for _, o := range overloads(e.M) {
		if r := requiredArgs(o.M); r < least {
			best, least = &o, r
		}
	}
	return best
}

// methodInfo is the *rbMethodInfo literal for e: what MRI's Method reflection reads.
func (f *fctx) methodInfo(n parser.Node, e *entry) ast.Expr {
	m := e.M
	owner := m.Owner
	if owner == nil {
		owner = f.c.classes["Object"]
	}
	owner = aliasOwner(m, owner)
	ownerCode, single := goExpr(classVar(owner)), false
	if owner.metaOf != nil {
		ownerCode, single = &ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: ast.NewIdent("rbSingletonClass"), Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("of"), Value: goExpr(classVar(owner.metaOf))}}}}, true
	} else if owner.meta == nil {
		f.errorf(n, "%s has no class object to be %s's owner", owner.RubyName, m.Name)
	}
	params, arity := methodParams(m, len(overloads(m)) > 0)
	ps := make([]ast.Expr, len(params))
	for i, p := range params {
		ps[i] = &ast.CompositeLit{Elts: xs(strLit(p[0]), strLit(p[1]))}
	}
	loc := ""
	if m.File != nil && !m.File.isPrelude() && m.Kind != kindSynth {
		loc = " " + m.File.Name + ":" + strconv.Itoa(m.Line)
	}
	kv := func(k string, v ast.Expr) ast.Expr { return &ast.KeyValueExpr{Key: ast.NewIdent(k), Value: v} }
	name := xs(kv("name", strLit(m.Name)))
	if loc != "" && m.aliasOf != "" {
		name = append(name, kv("of", strLit("("+m.aliasOf+")")))
	}
	return addr(&ast.CompositeLit{Type: ast.NewIdent("rbMethodInfo"), Elts: append(name, kv("key", strLit(f.c.methodKey(m, owner))), kv("owner", ownerCode),
		kv("params", &ast.CompositeLit{Type: &ast.ArrayType{Elt: ast.NewIdent("rbParamInfo")}, Elts: ps}), kv("arity", intLit(strconv.Itoa(arity))), kv("loc", strLit(loc)),
		kv("single", ast.NewIdent(strconv.FormatBool(single))), kv("known", leaf("true")))})
}

// cStyleParams: a prelude method stands for a C one, anonymous, unless it takes keywords: then MRI writes it in Ruby
// (clone, unpack1, warn) and names its parameters, which prism's unpack1 polyfill reads for `offset` (decision 427).
func cStyleParams(m *Method) bool {
	return m.Node == nil || m.File == nil || m.File.isPrelude() && (m.Node.Parameters == nil || len(m.Node.Parameters.Keywords) == 0)
}

// attrWriterDef reports the def addModuleAttr writes for an attr_writer: its parameter stands where the def does.
func attrWriterDef(n *parser.DefNode) bool {
	return len(n.Parameters.Requireds) == 1 && n.Parameters.Requireds[0].GetLocation() == n.Location
}

// methodParams is MRI's #parameters and #arity; prelude methods stand for C methods, so they get C's anonymous `(_, _)` or `(*)`.
func methodParams(m *Method, overloaded bool) (ps [][2]string, arity int) {
	switch {
	case m.Kind == kindAttrReader:
		return nil, 0
	case m.Kind == kindAttrWriter:
		return [][2]string{{"req", ""}}, 1
	case m.Kind == kindSynth && m.Name == "new":
		return [][2]string{{"rest", ""}}, -1
	case cStyleParams(m):
		for _, p := range m.Params {
			if overloaded || p.Rest || p.Keyword || p.Default != nil {
				return [][2]string{{"rest", ""}}, -1
			}
			ps = append(ps, [2]string{"req", ""})
		}
		return ps, len(ps)
	}
	pn := m.Node.Parameters
	if pn == nil {
		return nil, 0
	}
	if attrWriterDef(m.Node) { // MRI's own writer takes a nameless value (decision 665)
		return [][2]string{{"req", ""}}, 1
	}
	name := func(s *string, anon string) string {
		if s == nil {
			return anon
		}
		return *s
	}
	req, opt := 0, false
	positional := func(nodes []parser.Node) {
		for _, p := range nodes {
			req++
			if rp, ok := p.(*parser.RequiredParameterNode); ok {
				ps = append(ps, [2]string{"req", rp.Name})
			} else {
				ps = append(ps, [2]string{"req", ""}) // a destructuring (a, b)
			}
		}
	}
	positional(pn.Requireds)
	for _, p := range pn.Optionals {
		opt = true
		if op, ok := p.(*parser.OptionalParameterNode); ok {
			ps = append(ps, [2]string{"opt", op.Name})
		}
	}
	if rp, ok := pn.Rest.(*parser.RestParameterNode); ok {
		opt = true
		ps = append(ps, [2]string{"rest", name(rp.Name, "*")})
	}
	positional(pn.Posts)
	keyreq, key := false, false
	for _, k := range pn.Keywords {
		switch k := k.(type) {
		case *parser.RequiredKeywordParameterNode:
			keyreq = true
			ps = append(ps, [2]string{"keyreq", k.Name})
		case *parser.OptionalKeywordParameterNode:
			key = true
			ps = append(ps, [2]string{"key", k.Name})
		}
	}
	switch k := pn.KeywordRest.(type) {
	case *parser.KeywordRestParameterNode:
		key = true
		ps = append(ps, [2]string{"keyrest", name(k.Name, "**")})
	case *parser.ForwardingParameterNode:
		opt = true
		ps = append(ps, [2]string{"rest", "*"}, [2]string{"keyrest", "**"}, [2]string{"block", "&"})
	case *parser.NoKeywordsParameterNode:
		ps = append(ps, [2]string{"nokey", ""})
	}
	if pn.Block != nil {
		ps = append(ps, [2]string{"block", name(amperParam(pn).Name, "&")})
	}
	// MRI counts the keywords as one more argument, required when any keyword is
	if keyreq {
		req++
	} else if key {
		opt = true
	}
	if opt {
		return ps, -req - 1
	}
	return ps, req
}

// methodValueCall compiles what a typed Method or UnboundMethod answers from F: call, to_proc, curry, bind, bind_call.
func (f *fctx) methodValueCall(n parser.Node, recv expr, t TClass, name string, args []parser.Node, block parser.Node) (expr, bool) {
	kind, ft, typed := methodFn(t)
	if kind == "" {
		return expr{}, false
	}
	op := kind + "#" + name
	if typed && block == nil && (op == "Method#>>" || op == "Method#<<") { // as its to_proc composes
		p, _ := f.methodValueCall(n, recv, t, "to_proc", nil, nil)
		return f.procCompose(n, p, p.typ.(TFunc), name, args), true //nolint:forcetypeassert // to_proc's
	}
	if _, known := f.c.methodValueType(kind, ft, name); !known {
		return expr{}, false
	}
	if block != nil {
		f.errorf(n, "%s does not take a block", op)
	}
	if !typed {
		if name == "to_proc" && f.lenient() && len(args) == 0 { // a gem's untyped Method as a Proc taking anything, called dynamically (decision 244)
			f.c.noteDyn("call")
			call := spreadCall(ast.NewIdent("rbDynCall"), ast.NewIdent("rbCall"), f.coerce(n, recv, TAny{}), ast.NewIdent("xs_"))
			return expr{x: lineLit("(xs_ ...any) any", retX(call)), typ: TFunc{Params: []Type{TAny{}}, Rest: true, Ret: TAny{}, Proc: true}}, true
		}
		if name == "to_proc" || name == "curry" {
			f.errorf(n, "%s needs the method's signature, which a %s lost (decision 141)", op, t)
		}
		if f.m == nil || !f.m.quietDynamic {
			f.noteDynSite(n, n, t, fmt.Sprintf("dynamic call: %s on %s", op, t))
			f.warn(n, "dynamic call: %s on %s", op, t)
		}
		return expr{}, false
	}
	if slices.ContainsFunc(args, isSplat) && op != "Method#call" && op != "Method#[]" {
		f.errorf(n, "a splat argument to %s is not supported", op)
	}
	switch op {
	case "Method#to_proc":
		if ft.Opt != 0 {
			return f.methodOptProc(recv, ft), true
		}
		return expr{x: fieldOf(recv.x, "fn"), typ: f.c.methodValue(kind, ft, name)}, true
	case "Method#curry":
		return f.methodCurry(n, recv, ft, args), true
	case "UnboundMethod#bind":
		return f.unboundBind(n, recv, ft, args), true
	case "UnboundMethod#bind_call":
		if len(args) == 0 {
			f.errorf(n, "wrong number of arguments (given 0, expected 1+)")
		}
	}
	return f.methodCallTyped(n, recv, kind, ft, args), true
}

// methodOptProc is optProc's Proc: F's own arguments call the typed closure, more go through dyn.
func (f *fctx) methodOptProc(recv expr, ft TFunc) expr {
	m := f.methodRecv(recv).x
	t := optProc(ft)
	n := len(ft.Params)
	ps, typed, untyped := make([]string, n, n+1), make([]ast.Expr, n), make([]ast.Expr, n)
	for i, p := range ft.Params {
		a := "a" + strconv.Itoa(i)
		ps[i], typed[i], untyped[i] = a+" "+f.c.goType(p), ast.NewIdent(a), f.coerce(nil, expr{x: ast.NewIdent(a), typ: p}, TAny{})
	}
	direct := callOf(&ast.ParenExpr{X: &ast.StarExpr{X: selX(m, "fn")}}, typed...)
	list := ast.Expr(&ast.CompositeLit{Type: &ast.ArrayType{Elt: leaf("any")}, Elts: untyped})
	dyn := goCall("rbMethodCallDyn", "", selX(m, "dyn"), selX(m, "recv"), selX(m, "info"), spreadCall(leaf("append"), list, ast.NewIdent("rest_")))
	none := &ast.BinaryExpr{X: goCall("len", "", ast.NewIdent("rest_")), Op: token.EQL, Y: intLit("0")}
	head := "(" + strings.Join(append(ps, "rest_ ...any"), ", ") + ")"
	var lit *ast.FuncLit
	if isVoid(ft.Ret) {
		lit = lineLit(head, ifThen(nil, none, exprS(direct), &ast.ReturnStmt{}), exprS(dyn))
	} else {
		lit = lineLit(head+" "+f.c.goType(ft.Ret), ifThen(nil, none, retX(direct)), retX(f.coerce(nil, expr{x: dyn, typ: TAny{}}, ft.Ret)))
	}
	return expr{x: goCall("Ref", "", lit), typ: t}
}

// methodCallTyped calls F's closure: with F's arguments, typed; with more (optional or rest parameters), through dyn.
func (f *fctx) methodCallTyped(n parser.Node, recv expr, kind string, ft TFunc, args []parser.Node) expr {
	splat := slices.ContainsFunc(args, isSplat)
	if len(args) < len(ft.Params) && !splat {
		f.errorf(n, "wrong number of arguments (given %d, expected %d)", len(args), len(ft.Params))
	}
	if len(args) == len(ft.Params) && !splat {
		codes := make([]ast.Expr, len(args))
		for i, a := range args {
			codes[i] = f.coerce(a, f.genExpr(a, ft.Params[i]), ft.Params[i])
		}
		return expr{x: callOf(&ast.ParenExpr{X: &ast.StarExpr{X: fieldOf(recv.x, "fn")}}, codes...), typ: f.c.methodValue(kind, ft, map[string]string{"Method": "call", "UnboundMethod": "bind_call"}[kind])}
	}
	if f.m == nil || !f.m.quietDynamic {
		op := kind + "#call"
		if kind == "UnboundMethod" {
			op = "UnboundMethod#bind_call"
		}
		f.noteDynSite(n, nil, ft, fmt.Sprintf("dynamic call: %s with more than its %d required arguments", op, len(ft.Params)))
		f.warn(n, "dynamic call: %s with more than its %d required arguments", op, len(ft.Params))
	}
	m := f.methodRecv(recv)
	o := ast.Expr(selX(m.x, "recv"))
	if kind == "UnboundMethod" {
		o = f.coerce(args[0], f.genExpr(args[0], ft.Params[0]), ft.Params[0])
		o = f.coerce(n, expr{x: o, typ: ft.Params[0]}, TAny{})
		args = args[1:]
	}
	list, spread := f.anySpreadKw(args)
	if !spread {
		list = &ast.CompositeLit{Type: &ast.ArrayType{Elt: leaf("any")}, Elts: f.anyArgsX(args)}
	}
	call := expr{x: goCall("rbMethodCallDyn", "", selX(xOf(m), "dyn"), o, selX(xOf(m), "info"), list), typ: TAny{}}
	if isVoid(ft.Ret) {
		return expr{x: call.x, typ: ft.Ret}
	}
	return withNode(f.coerce(n, call, ft.Ret), ft.Ret)
}

// unboundBind is UnboundMethod#bind on a typed one: a Method over F's other parameters, the receiver checked at compile time.
func (f *fctx) unboundBind(n parser.Node, recv expr, ft TFunc, args []parser.Node) expr {
	if len(args) != 1 {
		f.errorf(n, "wrong number of arguments (given %d, expected 1)", len(args))
	}
	u := f.methodRecv(recv)
	a := f.genExpr(args[0], ft.Params[0])
	obj := withNode(f.coerce(args[0], a, ft.Params[0]), ft.Params[0])
	obj.lit = a.lit && sameSrc(obj.x, a.x)
	obj = f.methodRecv(obj)
	rest := ft.Params[1:]
	ps, as := make([]string, len(rest)), make([]ast.Expr, 0, 1+len(rest))
	as = append(as, xOf(obj))
	for i, p := range rest {
		v := fmt.Sprintf("a%d", i)
		ps[i], as = v+" "+f.c.goType(p), append(as, ast.NewIdent(v))
	}
	call := callOf(&ast.ParenExpr{X: &ast.StarExpr{X: selX(u.x, "fn")}}, as...)
	body, retS := exprS(call), ""
	if !isVoid(ft.Ret) {
		body, retS = retX(call), " "+f.c.goType(ft.Ret)
	}
	mt := f.c.methodValue("UnboundMethod", ft, "bind")
	kv := func(k string, v ast.Expr) ast.Expr { return &ast.KeyValueExpr{Key: ast.NewIdent(k), Value: v} }
	fn := goCall("Ref", "", lineLit("("+strings.Join(ps, ", ")+")"+retS, body))
	code := addr(&ast.CompositeLit{Type: goExpr(strings.TrimPrefix(f.c.goType(mt), "*")), Elts: xs(kv("fn", fn), kv("dyn", selX(xOf(u), "dyn")), kv("recv", f.coerce(n, obj, TAny{})), kv("info", selX(xOf(u), "info")))})
	return expr{x: code, typ: mt}
}

// methodRefBlock desugars `&method(:name)` to a block of the yielded arity, so the target's optional parameters take what is yielded.
func (f *fctx) methodRefBlock(ba *parser.BlockArgumentNode, nparams int) *parser.BlockNode {
	call, ok := ba.Expression.(*parser.CallNode)
	if !ok || call.Name != "method" || call.Block != nil || len(callArgs(call)) != 1 || literalName(callArgs(call)[0]) == "" || nparams < 0 {
		return nil
	}
	recvT := f.selfType
	if call.Receiver != nil {
		f.probe(func() { recvT = f.genExpr(call.Receiver, nil).typ })
	}
	if f.resolve(recvT, "method") != nil {
		return nil // the receiver's own `method`; checked before the receiver's temp is emitted
	}
	var recv parser.Node
	if call.Receiver != nil {
		switch call.Receiver.(type) {
		case *parser.LocalVariableReadNode, *parser.InstanceVariableReadNode, *parser.SelfNode, *parser.ConstantReadNode, *parser.ConstantPathNode,
			*parser.IntegerNode, *parser.FloatNode, *parser.SymbolNode:
			recv = call.Receiver
		default: // evaluated once, as MRI takes the Method before the call
			e := f.genExpr(call.Receiver, nil)
			tmp := f.newTmp()
			f.define(goExpr(tmp), nodeOf(e))
			recv = &exprNode{Node: call.Receiver, e: expr{x: goExpr(tmp), typ: e.typ, classObj: e.classObj}}
		}
	}
	loc := ba.Location
	var locals []string
	args := []parser.Node{&parser.SymbolNode{Location: loc, Unescaped: parser.RubyString{Value: literalName(callArgs(call)[0])}}}
	var params []parser.Node
	for i := range nparams {
		name := "x_" + strconv.Itoa(i)
		locals = append(locals, name)
		params = append(params, &parser.RequiredParameterNode{Location: loc, Name: name})
		args = append(args, &parser.LocalVariableReadNode{Location: loc, Name: name})
	}
	body := &parser.CallNode{Location: loc, Receiver: recv, Name: "__send__", Arguments: &parser.ArgumentsNode{Location: loc, Arguments: args}}
	return &parser.BlockNode{
		Location:   loc,
		Locals:     locals,
		Parameters: &parser.BlockParametersNode{Location: loc, Parameters: &parser.ParametersNode{Location: loc, Requireds: params}},
		Body:       &parser.StatementsNode{Location: loc, Body: []parser.Node{body}},
	}
}

// methodRefArity is how many of a `(*untyped)` block's values `&method(:name)` hands on: what the target takes, up to a
// parameter whose default is not nil (sidekiq's safe_thread(&method(:run)) yields none, @callback one or two). A block of
// other parameters, or a target that is not known, gets them all.
func (f *fctx) methodRefArity(ba *parser.BlockArgumentNode, params []Type, rest bool) int {
	n := len(params)
	if !untypedRest(params, rest) {
		return n
	}
	call, ok := ba.Expression.(*parser.CallNode)
	if !ok || call.Name != "method" || len(callArgs(call)) != 1 || literalName(callArgs(call)[0]) == "" {
		return n
	}
	recvT := f.selfType
	if call.Receiver != nil {
		recvT = f.probeType(call.Receiver, nil)
	}
	e := f.resolve(stripOpt(recvT), literalName(callArgs(call)[0]))
	if e == nil {
		return n
	}
	for i, p := range e.M.Params {
		if _, isNil := p.Default.(*parser.NilNode); p.Rest || p.Keyword || p.KwRest || p.Default != nil && !isNil {
			return i
		}
	}
	return len(e.M.Params)
}

// blockValues is how many values a block of sig's parameters gives `&expr`: below zero for a Proc or Method held in a
// value that a `(*untyped)` block runs, whose count only the run knows.
func (f *fctx) blockValues(n parser.Node, ba *parser.BlockArgumentNode, params []Type, rest bool) int {
	if c, ok := n.(*parser.CallNode); ok && len(params) == 1 && multiYieldCall(c) {
		if tt, ok := params[0].(TTuple); ok {
			return len(tt.Elems)
		}
	}
	if c, ok := ba.Expression.(*parser.CallNode); untypedRest(params, rest) && (!ok || c.Name != "method") {
		return -1
	}
	return f.methodRefArity(ba, params, rest)
}

// blockArity is how many values the method n calls yields to its block, or -1 when n's target is unknown.
func (f *fctx) blockArity(n *parser.CallNode) int {
	var recvT Type
	switch {
	case n.Receiver == nil:
		recvT = f.selfType
	case f.classRef(n.Receiver) != nil:
		cls := f.classRef(n.Receiver)
		if cls.meta == nil {
			return -1
		}
		recvT = TClass{C: cls.meta}
	default:
		f.probe(func() { recvT = f.genExpr(n.Receiver, nil).typ })
	}
	if e := f.resolve(stripOpt(recvT), n.Name); e != nil && e.M.Block != nil {
		return len(e.M.Block.Params)
	}
	return -1
}
