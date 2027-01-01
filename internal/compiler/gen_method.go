package compiler

import (
	"fmt"
	"go/ast"
	"go/token"
	"maps"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// genBody runs the two-pass body generation into f.buf.
func (f *fctx) genBody(body parser.Node, params []*local, t tail, prologue func()) {
	final := f.buf
	savedRoot, savedProofs, savedBufs := f.scopeRoot, f.appendProofs, f.ivarBufs
	f.scopeRoot, f.appendProofs, f.ivarBufs = body, nil, nil
	defer func() { f.scopeRoot, f.appendProofs, f.ivarBufs = savedRoot, savedProofs, savedBufs }()
	f.unset = maybeUnset(body, params)
	defer f.setRebinds(body, params)()
	if f.intMode() == "promote" {
		f.promoted = growthLocals(body)
	}
	savedNil := f.nilElemLocals
	defer func() { f.nilElemLocals = savedNil }()
	f.nilElemLocals = f.lenientNilElems(body)
	closures, lambdaClosure, loops, begins, rescues, unionArm, retryFlag, retryDepth := f.closures, f.lambdaClosure, f.loops, f.begins, f.rescues, f.unionArm, f.retryFlag, f.retryDepth
	rbScope, rbFrames, breakCatch := f.rbScope, slices.Clone(f.rbFrames), f.breakCatch
	fresh := func() {
		f.locals = map[localKey]*localInfo{}
		f.rebindAt = map[parser.Node]localKey{}
		f.yielderElems = map[parser.Node]Type{}
		for _, p := range params {
			f.locals[localKey{methodScope, p.name}] = &localInfo{declBlock: "", typ: p.typ, annotated: true, reads: 1, noHoist: true, param: true}
		}
	}
	run := func(pass int) {
		f.pass = pass
		// a run a compile error unwound (a gem method's first attempt, decision 251) leaves its nesting behind
		f.closures, f.lambdaClosure, f.loops, f.begins, f.rescues, f.unionArm, f.retryFlag, f.retryDepth = closures, lambdaClosure, loops, begins, rescues, unionArm, retryFlag, retryDepth
		// the Ruby block it was in too: a retry that kept it declared the method's locals under that block, and a later
		// block's read of one found no such local (rubocop-ast's generated matchers; decision 444)
		f.rbScope, f.rbFrames, f.breakCatch = rbScope, slices.Clone(rbFrames), breakCatch
		f.iterBreakValue, f.iterAsValue, f.argcPass, f.storing = false, false, "", 0
		f.buf = &stmtList{}
		f.tmp, f.blockCtr, f.block = 0, 0, ""
		f.scope = &scope{vars: map[string]*local{}}
		for _, p := range params {
			f.scope.vars[p.name] = &local{name: p.name, goName: p.goName, typ: p.typ, info: f.locals[localKey{methodScope, p.name}]}
		}
		f.declareLastMatch(body)
		if prologue != nil {
			prologue()
		}
		for _, p := range params { // after the prologue, which binds a rest param from rest_
			if w := f.paramWiden[p.name]; w != nil { // its widened copy, which the body reads and writes (decision 241)
				v := f.scope.vars[p.name]
				goName := p.goName + "W_"
				f.varDecl(goName, f.c.goType(w), f.coerce(body, expr{x: goExpr(p.goName), typ: p.typ}, w))
				f.discardStmt(goIdentOr(goName))
				v.goName, v.typ = goName, w
				if v.info != nil {
					v.info.typ = w
				}
			}
		}
		f.hoistLocals(methodScope)
		if f.owner != nil && f.m != nil && f.m.Node != nil && body == f.m.Node.Body {
			for _, name := range slices.Sorted(maps.Keys(f.owner.scratchIvars)) {
				f.varDecl(scratchIvar(name), "any", nil)
				f.discardStmt(goIdentOr(scratchIvar(name)))
			}
		}
		f.bodyStmts = body
		f.genStmts(body, t)
	}
	fresh()
	whole := f.m != nil && f.m.Node != nil && body == f.m.Node.Body && f.lenient() // a gem method's own body: poisonable (decision 205)
	switch {
	case f.discover:
		run(0)
	case whole && f.m.poison != "":
		f.poisonedBody(t, prologue)
	case whole:
		err := catchCompileError(func() { f.analyze(fresh, run) })
		f.vetoDryTry(err)
		if err != nil && f.c.ivarsDiscovered { // again with each branch that does not compile raising if reached (decision 251)
			nw := len(f.c.Warnings)
			f.branchLenient = true
			fresh()
			err = catchCompileError(func() { f.analyze(fresh, run) })
			f.branchLenient = false
			if err != nil {
				f.c.dropWarnings(nw)
			}
		}
		if err != nil {
			f.strGemPoison(err)
			f.vetoOpenPoison()
			f.m.poison = err.Error()
			fresh()
			f.poisonedBody(t, prologue)
			if f.c.ivarsDiscovered {
				f.c.warn(f.f, f.m.Node, "%s does not compile, so calling it raises NotImplementedError: %s (decision 205)", f.m, err.Error())
			} else {
				f.m.poison = "" // an ivar discovery has yet to type can fail it now: poison this run's output only (decision 220)
			}
		}
	default:
		f.analyze(fresh, run)
	}
	f.buf = final.adopt(f.buf) // an iterator's prologue opens its `return func(yield ...) {`, which the caller closes
}

// vetoDryTry: while refineIvars tries an ivar typing, a gem method it stops compiling vetoes the typing, as a user
// method's error does, instead of being poisoned for good (rubocop's `@options = {}` typed Hash[Symbol, Boolean] by its
// one typed store; decision 444).
//
// Only a failure the typing causes: a method that fails in refineIvars' untyped baseline too (pairing_heap's) fails
// whatever the ivars are, and would veto every typing.
func (f *fctx) vetoDryTry(err *compileError) {
	if err == nil || !f.c.inDryRun {
		return
	}
	if !f.c.dryTry { // the baseline run
		if f.c.baseFailed == nil {
			f.c.baseFailed = map[*Method]bool{}
		}
		f.c.baseFailed[f.m] = true
		return
	}
	if !f.c.baseFailed[f.m] {
		panic(*err)
	}
}

// lenientNilElems is nilElemLocals(body) in gem code, nil in user code.
func (f *fctx) lenientNilElems(body parser.Node) map[string]bool {
	if !f.lenient() {
		return nil
	}
	return nilElemLocals(body)
}

// poisonedBody is a gem method body rugaroo cannot compile: it raises NotImplementedError naming why, where MRI would
// have run it, and the rest of the program still builds (decision 205).
func (f *fctx) poisonedBody(t tail, prologue func()) {
	f.buf = &stmtList{}
	f.scope = &scope{vars: map[string]*local{}}
	if prologue != nil && catchCompileError(prologue) != nil { // an iterator's wrapper opens here; a default that fails is skipped too
		f.buf = &stmtList{}
		if f.m.Iterator { // the wrapper's close still follows (genFunc): open it again
			ps := make([]string, len(f.m.Block.Params))
			for i, p := range f.m.Block.Params {
				ps[i] = f.c.goType(p)
			}
			f.returnStmt(funcLit("(yield func(" + strings.Join(ps, ", ") + ") bool)"))
		}
	}
	f.exprStmt(goCall("panic", "", goCall("NewNotImplementedError", "", goCall("Ref", "", goCall("String", "", strLit("rugaroo: "+f.m.String()+" does not compile: "+f.m.poison))))))
	if t.kind != tailNone && t.typ == nil && t.types != nil {
		t.record(TAny{})
	}
}

func (c *Compiler) newFctx(f *File, owner *Class, m *Method) *fctx {
	fc := &fctx{}
	c.initFctx(fc, f, owner, m, &stmtList{}, map[parser.Node]bool{})
	return fc
}

// initFctx sets fc up as a new fctx with an empty buf and nilGuarded.
func (c *Compiler) initFctx(fc *fctx, f *File, owner *Class, m *Method, buf *stmtList, nilGuarded map[parser.Node]bool) {
	*fc = fctx{c: c, f: f, owner: owner, m: m, buf: buf, nilGuarded: nilGuarded}
	switch {
	case owner == nil:
		fc.selfType = TClass{C: c.classes["Object"]}
		fc.selfCode = "rb_main"
	case owner.GoType != "":
		fc.selfType = owner.instance()
		fc.selfCode = "self"
	default:
		fc.selfType = TVar{Name: "Self"}
		fc.selfCode = "self"
	}
	if m != nil && m.SelfType != nil {
		fc.selfType = m.SelfType
	}
	if m != nil && valueInit(m) {
		fc.selfCode = "(*self)" // its fields are written in place; anything else sees the value
	}
	if m != nil {
		fc.ret = m.Ret
		fc.iterator = m.Iterator
		fc.blockSig = m.Block
		fc.lex = m.Scope
	}
}

func (c *Compiler) paramLocals(m *Method) []*local {
	ps := make([]*local, 0, len(m.Params))
	for i, p := range m.Params {
		if repeatedParam(m.Params, i) {
			continue // `def m(_a, _a)`: the first binds `_a`
		}
		t := p.Type
		if p.Rest {
			t = TClass{C: c.classes["Array"], Args: []Type{p.Type}}
		}
		goName := goParamName(m.Params, i)
		if p.Rest || p.Out {
			goName = goLocalName(p.Name) // bound from rest_ or the out pointer in the prologue
		}
		ps = append(ps, &local{name: p.Name, goName: goName, typ: t})
	}
	if name := m.optionalBlockLocal(); name != "" {
		ps = append(ps, &local{name: name, goName: optBlockGo, typ: optBlockType(m)})
	}
	return ps
}

// optBlockGo is the Go variable of a def's optional block as a Proc? (optionalBlockLocal).
const optBlockGo = "blkOpt_"

func optBlockType(m *Method) Type {
	return TOpt{Elem: TFunc{Params: m.Block.Params, Ret: m.Block.Ret, Proc: true, Self: m.Block.Self, SelfPending: m.Block.SelfPending, Rest: m.Block.Rest, Src: m.Block.Src}}
}

func (c *Compiler) emitMethod(m *Method) {
	c.keepGoing(func() { c.emitMethod0(m) }) // RUGAROO_KEEP_GOING: every body's error in one run
}

func (c *Compiler) emitMethod0(m *Method) {
	if m.Node != nil && m.Kind != kindPrimitive && m.File != nil && !m.File.isPrelude() && blockReturns(m.Node.Body, false) {
		c.unwindRetry(m, func() { c.emitMethod1(m) })
		return
	}
	c.emitMethod1(m)
}

// emitAttrWriter is `attr_writer :x`'s method. A frozen object's raises first (decisions 221, 627).
func (c *Compiler) emitAttrWriter(cls *Class, m *Method) {
	iv := c.findIvar(cls, m.Attr)
	path := ivarPath(leaf("self"), iv)
	set := func(v ast.Expr) ast.Stmt {
		return &ast.AssignStmt{Lhs: []ast.Expr{path}, Tok: token.ASSIGN, Rhs: []ast.Expr{v}}
	}
	var mark []ast.Stmt
	if field, mask := ivarBit("self", iv); field != "" {
		mark = []ast.Stmt{ivarBitStmt("OrUint64", field, mask)}
	}
	var check []ast.Stmt
	if c.isData(cls) && c.dataFreeze() {
		check = []ast.Stmt{exprS(goCall("rbFrozenCheck", "", ast.NewIdent("self")))}
	} else if raise := c.frozenCheck(cls, leaf("self")); raise != nil && (!m.File.isPrelude() || cls.frozenWrites) {
		check = []ast.Stmt{raise}
	}
	writer := func(oneLine bool, body ...ast.Stmt) {
		c.decl(funcOf("(self *"+cls.Name+")", m.GoName, "", "v "+c.goType(m.Params[0].Type), "", append(append(check, body...), mark...)...), oneLine && check == nil, "")
	}
	zero := set(goCall("rbZero", "["+c.goType(iv.Type)+"]"))
	if len(m.Params) == 1 && valOpt(m.Params[0].Type) && typeEq(stripOpt(m.Params[0].Type), iv.Type) {
		v := ast.NewIdent("v")
		writer(false, &ast.IfStmt{Cond: &ast.UnaryExpr{Op: token.NOT, X: selX(v, "ok")}, Body: &ast.BlockStmt{List: []ast.Stmt{zero}}, Else: &ast.BlockStmt{List: []ast.Stmt{set(selX(v, "v"))}}})
		return
	}
	if len(m.Params) == 1 && isOpt(m.Params[0].Type) && !isOpt(iv.Type) && c.goType(m.Params[0].Type) == "*"+c.goType(iv.Type) {
		// a gem's writer takes T? (decision 323) of an ivar its class body set non-nil (Livecheck's @processed_urls):
		// nil stores the slot's zero value, MRI's nil there
		v := ast.NewIdent("v")
		writer(false, &ast.IfStmt{Cond: &ast.BinaryExpr{X: v, Op: token.EQL, Y: leaf("nil")}, Body: &ast.BlockStmt{List: []ast.Stmt{zero}}, Else: &ast.BlockStmt{List: []ast.Stmt{set(&ast.StarExpr{X: v})}}})
		return
	}
	if len(m.Params) == 1 && isOpt(iv.Type) && typeEq(m.Params[0].Type, stripOpt(iv.Type)) { // the ivar holds nil until the first call, and the signature takes none (decision 648)
		f := c.newFctx(m.File, cls, m)
		writer(false, set(f.coerce(nil, expr{x: ast.NewIdent("v"), typ: m.Params[0].Type}, iv.Type)))
		return
	}
	c.decl(funcOf("(self *"+cls.Name+")", m.GoName, "", "v "+c.goType(iv.Type), "", append(append(check, set(ast.NewIdent("v"))), mark...)...), check == nil, "")
}

func (c *Compiler) emitMethod1(m *Method) {
	cls := m.Owner
	if m.Kind == kindSynth {
		c.emitSynth(m)
		return
	}
	if m.Kind == kindAttrReader {
		iv := c.findIvar(cls, m.Attr)
		if m.Ret != nil && c.goType(m.Ret) != c.goType(iv.Type) { // a gem reader typed apart from its inherited ivar (`Exception` over @cause's `Exception?`)
			f := c.newFctx(m.File, cls, m)
			code := f.coerce(nil, expr{x: ivarPath(leaf("self"), iv), typ: iv.Type}, m.Ret)
			c.decl(funcOf("(self "+c.recvType(cls)+")", m.GoName, "", "", c.goType(m.Ret), retX(code)), true, "")
			return
		}
		c.decl(funcOf("(self "+c.recvType(cls)+")", m.GoName, "", "", c.goType(iv.Type), retX(ivarPath(leaf("self"), iv))), true, "") // a module's ivar too (decision 291)
		return
	}
	if m.Kind == kindAttrWriter {
		c.emitAttrWriter(cls, m)
		return
	}
	env := map[string]Type{}
	if cls.GoType != "" {
		env["Self"] = cls.instance()
		cls.containerEnv(env)
	} else {
		env["Self"] = TVar{Name: "Self"}
	}
	params, ret := c.sig(m, env)
	namedRet := (containsRescue(m.Node.Body) || c.unwindsReturn(m)) && ret != ""
	retDecl := ret
	if namedRet {
		retDecl = "(ret_ " + ret + ")"
	}
	c.lineDirective(m.File, m.Line)
	var fd *ast.FuncDecl
	if c.isDirectMethod(m) {
		c.labels[cls.Name+"."+m.GoName] = c.frameLabel(m)
		if c.goFuncs != nil && c.gemFile(m.File) {
			c.goFuncs[cls.Name+"."+m.GoName] = goFunc{methodKey(m), m.String()}
		}
		fd = c.funcHead("(self "+c.recvType(cls)+")", m.GoName, "", params, retDecl)
	} else {
		c.labels[freeFuncName(m)] = c.frameLabel(m)
		if c.goFuncs != nil && c.gemFile(m.File) {
			c.goFuncs[freeFuncName(m)] = goFunc{methodKey(m), m.String()}
		}
		self := "self Self"
		switch {
		case m.SelfType != nil:
			self = "self " + c.goType(m.SelfType)
		case cls.GoType != "":
			self = "self " + c.recvType(cls)
		case valueInit(m):
			self = "self *" + cls.Name // the one method that writes a value's fields (decision 441)
		case c.plainSelf(m):
			self = "self " + c.plainSelfType(cls)
		}
		fd = c.funcHead("", freeFuncName(m), c.typeParamDecl(m), self+comma(params), retDecl)
	}
	body := c.emitBody(m, namedRet)
	if !c.isDirectMethod(m) && c.plainSelf(m) && body.namesSelf() { // the body is generated with self typed Self: name it the interface (decision 210)
		body = body.prepend("type Self = "+c.plainSelfType(cls), typeAlias("Self", goExpr(c.plainSelfType(cls))))
	}
	c.funcDecl(fd, body)
}

// valueInit is a value class's initialize: it takes *C and writes the fields NewC returns (decision 441).
func valueInit(m *Method) bool {
	return m.Owner != nil && m.Owner.byValue && m.Name == "initialize" && m.Owner.metaOf == nil
}

func (c *Compiler) emitTopDef(m *Method) {
	if m.File != nil && !m.File.isPrelude() && blockReturns(m.Node.Body, false) {
		c.unwindRetry(m, func() { c.emitTopDef1(m) })
		return
	}
	c.emitTopDef1(m)
}

func (c *Compiler) emitTopDef1(m *Method) {
	params, ret := c.sig(m, nil)
	namedRet := (containsRescue(m.Node.Body) || c.unwindsReturn(m)) && ret != ""
	retDecl := ret
	if namedRet {
		retDecl = "(ret_ " + ret + ")"
	}
	c.lineDirective(m.File, m.Line)
	name := m.GoName
	if c.flagTwin {
		name += blockRetSuffix
		params = "rbStop_ *bool" + comma(params)
	}
	c.labels[name] = "Object#" + shownName(m)
	c.funcDecl(c.funcHead("", name, topTypeParamDecl(m), params, retDecl), c.emitBody(m, namedRet))
}

// frameLabel is m's name as MRI 4.0 labels its frames: 'K#m', 'K.s' for a
// singleton method. A prelude overload twin (`__integer_string`, decision
// 12) is labelled as the public method it stands in for.
func (c *Compiler) frameLabel(m *Method) string {
	owner, name := m.Owner, shownName(m)
	if owner == nil { // a top-level def
		return m.String()
	}
	if m.File.isPrelude() && strings.HasPrefix(name, "__") {
		// the longest public prefix: `__each_with_index_enum` is each_with_index's helper, not each's. Map order
		// used to pick, so the label table (and the Go build cache key of every program that reads it) varied per run.
		for pub := range owner.Methods {
			if strings.HasPrefix(strings.ToLower(m.Name), "__"+strings.ToLower(pub)+"_") && (name == m.Name || len(pub) > len(name)) {
				name = pub
			}
		}
	}
	if owner.RubyName == mainClass { // a top-level def moved for its ivars (decision 667)
		return "Object#" + name
	}
	if owner.metaOf != nil {
		return owner.RubyName + "." + name
	}
	return owner.RubyName + "#" + name
}

// topTypeParamDecl is typeParamDecl for a top-level def, which has no Owner.
func topTypeParamDecl(m *Method) string {
	if len(m.TypeParams) == 0 {
		return ""
	}
	return "[" + strings.Join(m.TypeParams, ", ") + " comparable]"
}

func (c *Compiler) emitBody(m *Method, namedRet bool) methodBody {
	if m.Kind == kindPrimitive {
		x := m.Node.Body.(*parser.StatementsNode).Body[0].(*parser.XStringNode)
		body := c.goGuards(m.Owner, c.readsHeld(strings.TrimSpace(x.Unescaped.Value)))
		if !isVoid(m.Ret) && !m.Iterator && !strings.Contains(body, "\n") && !strings.HasPrefix(body, "return ") && !strings.HasPrefix(body, "panic(") {
			body = "return " + body
		}
		return methodBody{text: fmt.Sprintf("//line %s:%d\n\t%s\n", m.File.Name, m.File.line(x.Location.StartOffset), strings.ReplaceAll(body, "\n", "\n\t"))}
	}
	f := c.newFctx(m.File, m.Owner, m)
	f.retVar = "ret_"
	f.openReturns(m, namedRet)
	params := c.paramLocals(m)
	prologue := func() {
		f.takeBlockInfo(m)
		for i, p := range m.Params {
			if p.Out { // copied in, and back out however the method returns, so a raise keeps the appends as in MRI
				f.define(goExpr(goLocalName(p.Name)), &ast.StarExpr{X: selX(goExpr(outParamName(m.Params, i)), "s")})
				f.emitStmt(&ast.DeferStmt{Call: callOf(&ast.FuncLit{Type: &ast.FuncType{Params: &ast.FieldList{}}, Body: &ast.BlockStmt{List: []ast.Stmt{&ast.AssignStmt{Lhs: []ast.Expr{&ast.StarExpr{X: selX(goExpr(outParamName(m.Params, i)), "s")}}, Tok: token.ASSIGN, Rhs: []ast.Expr{goExpr(goLocalName(p.Name))}}}}})})
			}
		}
		for i, p := range m.Params {
			if p.Rest && p.Name != "_" && !repeatedParam(m.Params, i) { // `*_` binds nothing
				f.emitStmt(&ast.AssignStmt{Lhs: []ast.Expr{goExpr(goLocalName(p.Name))}, Tok: token.DEFINE, Rhs: []ast.Expr{&ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: &ast.IndexExpr{X: ast.NewIdent("Array"), Index: c.goTypeX(p.Type)}, Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("s"), Value: ast.NewIdent("rest_")}}}}}})
				f.discardStmt(goIdentOr(goLocalName(p.Name))) // `*_args` may go unused
			}
		}
		kwBit := 0
		for i, p := range m.Params {
			switch {
			case p.Keyword && m.calleeDefaults && p.Default != nil:
				f.fillDefault(goExpr(fmt.Sprintf("rbKw&%d == 0", 1<<kwBit)), p)
			case m.calleeDefaults && p.Default != nil:
				f.fillDefault(goExpr(fmt.Sprintf("rbArgc <= %d", i)), p)
			}
			if p.Keyword {
				kwBit++
			}
		}
		if m.optionalBlockLocal() != "" {
			f.varDecl(optBlockGo, c.goType(optBlockType(m)), nil)
			f.openIf(nil, &ast.BinaryExpr{X: leaf("blk"), Op: token.NEQ, Y: leaf("nil")})
			f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("p")}, Tok: token.DEFINE, Rhs: []ast.Expr{&ast.UnaryExpr{Op: token.AND, X: leaf("blk")}}})
			f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{goExpr(optBlockGo)}, Tok: token.ASSIGN, Rhs: []ast.Expr{&ast.UnaryExpr{Op: token.AND, X: ast.NewIdent("p")}}})
			f.closeBlock()
			f.discardStmt(goIdentOr(optBlockGo))
		}
		if m.Iterator {
			f.openRangeFunc(m)
		}
	}
	t := tail{kind: tailReturn, typ: m.Ret}
	if m.Iterator {
		t = tail{}
	}
	f.indent = 1
	f.genBody(m.Node.Body, params, t, prologue)
	if m.Iterator {
		f.indent--
		f.closeBlock()
	}
	mb := bodyOf(f)
	if mb.list != nil {
		mb.list = tidyBody(mb.list, m.Params)
	}
	return mb
}

// openRangeFunc opens the range function that is an iterator's body.
func (f *fctx) openRangeFunc(m *Method) {
	ps := make([]string, len(m.Block.Params))
	for i, p := range m.Block.Params {
		ps[i] = f.c.goType(p)
	}
	f.returnStmt(funcLit("(yield func(" + strings.Join(ps, ", ") + ") bool)"))
	f.indent++
	if m.Node != nil && containsNestedYield(m.Node.Body, false) {
		f.emitStmtNote(&ast.DeferStmt{Call: goCall("rbIterBreakRecover", "")}, "a yield inside a block stops the iteration by panicking (decision 226)")
	}
	if m.closureRet { // the range function is the call a block's return ends (decision 637)
		f.returnUnwind(m, false)
	}
}

// bodyOf is f's statements as a tree, and as text, rendered only for a probe or a statement still written as text.
func bodyOf(f *fctx) methodBody {
	root := f.buf.root()
	// a last statement that emitted no Go (a trailing nil): its directive alone reads as a blank line to the whitespace linter
	mb := methodBody{src: root, trim: root.endsDirective()}
	if f.probing() {
		return mb
	}
	list, err := f.buf.root().toAST()
	if err != nil { // a statement is still text
		return mb
	}
	for len(list) > 0 {
		if _, ok := list[len(list)-1].(*commentStmt); !ok {
			break
		}
		list = list[:len(list)-1]
	}
	mb.list = list
	return mb
}

// namesSelf: the body names Self, which a free func's body only may when it declares it.
func (b methodBody) namesSelf() bool {
	return selfWord.MatchString(b.text) || b.src != nil && b.src.mentions("Self")
}

// source is the body's text: text, then src rendered.
func (b methodBody) source() string {
	if b.src == nil {
		return b.text
	}
	s := b.src.String()
	if b.trim {
		s = s[:strings.LastIndexByte(strings.TrimSuffix(s, "\n"), '\n')+1]
	}
	return b.text + s
}

// fillDefault runs a left-out param's default where Ruby does: in the callee, after the params before it.
func (f *fctx) fillDefault(missing ast.Expr, p Param) {
	name := goLocalName(p.Name)
	if info := f.localInfo(p.Name); f.pass == 2 && info != nil && info.reads == 1 {
		name = "_" // never read: evaluated for its effects only
		switch p.Default.(type) {
		case *parser.NilNode, *parser.TrueNode, *parser.FalseNode, *parser.IntegerNode, *parser.SymbolNode, *parser.StringNode:
			return // a literal has none, and Go rejects `_ = nil`
		}
	}
	f.openIf(nil, missing)
	f.indent++
	d := f.genExpr(p.Default, p.Type)
	var code ast.Expr
	err := f.try(func() { code = f.coerce(p.Default, d, p.Type) })
	if err != nil && f.lenient() { // a gem instance's `priority = elem` where Elem is not Priority (decision 312): checked when the default runs, as MRI's value would be wherever used
		code = f.noteConv(p.Default, rbAsCall(f.c.goType(p.Type), goCall("any", "", xOf(d)), p.Type.String()))
	} else if err != nil {
		panic(*err)
	}
	f.assignTo(goExpr(name), code)
	f.indent--
	f.closeBlock()
}
