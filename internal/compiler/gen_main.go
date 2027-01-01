package compiler

import (
	"bytes"
	"cmp"
	"fmt"
	"go/ast"
	"go/token"
	"slices"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

func (c *Compiler) emitMain() {
	c.decl(varDeclOf("rb_main", nil, addr(&ast.CompositeLit{Type: id("Object")})), true, "")
	c.labels["main"] = "<main>"
	prelude, all := c.mainBodies()
	gen := func(file *File, stmts []parser.Node, indent int) *stmtList {
		f := c.newFctx(file, nil, nil)
		f.indent = indent
		f.retVar = ""
		f.mainBody = true
		f.genBody(&parser.StatementsNode{Body: stmts}, nil, tail{}, nil)
		return f.buf.root()
	}
	// a required file runs where its require_relative is, as a nested block
	// (decision 130); it comes later in load order than its requirer, so
	// generating backwards has its code ready for the loadFile that splices it
	c.loadCode = map[*File]*stmtList{}
	var bodies []fileBody
	for i := len(all) - 1; i >= 0; i-- {
		if c.required[all[i].f] {
			c.loadCode[all[i].f] = gen(all[i].f, all[i].stmts, 2)
		} else {
			bodies = append([]fileBody{all[i]}, bodies...)
		}
	}
	list := []ast.Stmt{exprS(goCall("rbTrapSignals", "")), &ast.DeferStmt{Call: goCall("rbFlush", "")}, &ast.DeferStmt{Call: goCall("rbTopRecover", "")}}
	text := "\trbTrapSignals()\n\tdefer rbFlush()\n\tdefer rbTopRecover()\n"
	if c.tracksErrinfo() { // at_exit handlers read $! (decision 103)
		list = append(list, &ast.AssignStmt{Lhs: []ast.Expr{id("rbErrinfoSwap")}, Tok: token.ASSIGN, Rhs: []ast.Expr{id("rbErrinfoThread")}}, &ast.DeferStmt{Call: goCall("rbErrinfoExit", "")})
		text += "\trbErrinfoSwap = rbErrinfoThread\n\tdefer rbErrinfoExit()\n"
	}
	src := &stmtList{}
	failed := false
	add := func(b *stmtList, block bool) {
		nodes, err := b.toAST()
		failed = failed || err != nil
		if block { // top-level locals are file-scoped in Ruby: a Go block each
			src.WriteString("\t{\n")
			src.add(b)
			src.WriteString("\t}\n")
			list = append(list, &ast.BlockStmt{Lbrace: builtBlock, List: nodes})
			return
		}
		src.add(b)
		list = append(list, nodes...)
	}
	if len(bodies) == 1 { // one file: its top level is main's
		add(gen(bodies[0].f, append(prelude, bodies[0].stmts...), 1), false)
	} else {
		add(gen(c.mainFile, prelude, 1), false)
		for _, b := range bodies {
			add(gen(b.f, b.stmts, 2), true)
		}
	}
	for len(list) > 0 {
		if _, ok := list[len(list)-1].(*commentStmt); !ok {
			break
		}
		list = list[:len(list)-1]
	}
	mb := methodBody{text: text, src: src}
	if !failed {
		mb.list = list
	}
	c.funcDecl(c.funcHead("", "main", "", "", ""), mb)
}

// emitSynth emits a metaclass's generated method as a Go method.
func (c *Compiler) emitSynth(m *Method) {
	meta := m.Owner
	cls := meta.metaOf
	if cls.File != nil && !cls.File.isPrelude() && cls.Line > 0 {
		c.lineDirective(cls.File, cls.Line) // its Go errors name the class, not a line counted on from the last directive
	}
	params, ret := c.sig(m, map[string]Type{"Self": TClass{C: cls}})
	var body ast.Expr = goCall("String", "", strLit(cls.displayName()))
	if m.Name == "new" {
		body = goExpr(cls.ctorName() + "(" + c.argNames(m) + ")")
		if ec := c.errnoClass(cls); ec != nil && c.coreInit(cls) { // `klass.new(msg)` with klass held in a value (decision 370)
			body = goCall(cls.ctorName(), "", sysMessageCall(ec, goExpr(c.argNames(m))))
		}
		if cls.isPerRun {
			body = goExpr("New" + cls.Name + "In(" + strings.TrimSuffix("self, "+c.argNames(m), ", ") + ")") // the object remembers this class object (decision 259)
		}
	}
	if m.Name == "new" && cls.isTemplate() { // ponytail: no class-object new on a generic class held untyped; build its erasure instance
		return
	}
	if m.Name == "new" {
		c.labels[meta.Name+"."+m.GoName] = "Class#new"
	}
	if m.Name != "new" && c.tempNamed(cls) {
		name := selX(methodCall(id("self"), "_Desc"), "descTempName")
		c.decl(c.funcOf("(self *"+meta.Name+")", m.GoName, "", params, ret, ifThen(nil, &ast.BinaryExpr{X: name, Op: token.NEQ, Y: strLit("")}, retX(goCall("String", "", name))), retX(body)), false, "")
		return
	}
	c.decl(c.funcOf("(self *"+meta.Name+")", m.GoName, "", params, ret, retX(body)), true, "")
}

// tempNamed reports an anonymous class in a program that names set_temporary_name: its name is read at run time.
func (c *Compiler) tempNamed(cls *Class) bool {
	return strings.HasPrefix(cls.Display, "#<") && slices.ContainsFunc(c.userFiles, func(uf *File) bool { return bytes.Contains(uf.Src, []byte("set_temporary_name")) })
}

// classStmt stands in main's statement list for a class/module body's
// load-time statement (decision 166): it runs where the class is defined,
// in source order, with the class object as `self` and its lexical scope.
type classStmt struct {
	parser.Node
	file  *File
	scope []*Class
	unit  bool // a whole body's statements, sharing its locals (decision 170)
}

// genClassStmt emits a class-body statement in its class's lexical scope.
func (f *fctx) genClassStmt(cs *classStmt) {
	if f.c.gemFile(cs.file) { // decision 205: a gem load-time statement that does not compile is skipped, warned
		err := f.tryClean(func() { f.genClassStmt0(cs) })
		if err != nil {
			f.c.warn(cs.file, cs.Node, "a load-time statement does not compile, so it is skipped: %s (decision 205)", err.Error())
		}
		return
	}
	f.c.keepGoing(func() { f.genClassStmt0(cs) }) // RUGAROO_KEEP_GOING: main's load-time statements too
}

func (f *fctx) genClassStmt0(cs *classStmt) {
	sub := f.c.classStmtCtx(cs)
	sub.indent = f.indent
	// its own Go block: each statement's temporaries (and a unit's locals) restart in a fresh fctx
	sub.indent++
	f.emitStmt(&ast.BlockStmt{})
	defer f.closeBlock()
	sub.genBody(cs.Node, nil, tail{}, nil)
	f.buf.add(sub.buf)
}

// classStmtCtx is the context a class-body statement runs in: self is the class object.
func (c *Compiler) classStmtCtx(cs *classStmt) *fctx {
	sub := c.newFctx(cs.file, nil, nil)
	if n := len(cs.scope); n > 0 && cs.scope[n-1].meta != nil {
		cls := cs.scope[n-1]
		sub.selfType, sub.selfCode, sub.selfClassObj = TClass{C: cls.meta}, classVar(cls), true
		sub.owner = cls.meta // `@x = v` in a class body is the class object's ivar
	}
	sub.lex = cs.scope
	sub.retVar = ""
	sub.bodyUnit = cs.unit
	return sub
}

// constInit stands in main's statement list for a constant assignment, so
// constants are evaluated in source order like MRI (prelude ones first).
type constInit struct {
	parser.Node
	k *Const
}

func (ci *constInit) GetLocation() parser.Location {
	loc := ci.k.Value.GetLocation()
	if ci.k.initAt != nil { // a constant lifted out of another's value runs where that one does, just before it
		loc.StartOffset = *ci.k.initAt
	}
	return loc
}

func (ci *constInit) CompactChildNodes() []parser.Node { return nil }

func (ci *constInit) ChildNodes() []parser.Node { return nil }

// loadFile stands in main's statement list for a top-level
// `require_relative`: the required file's top level runs there (decision 130).
type loadFile struct {
	parser.Node
	call *parser.CallNode
	file *File
}

func (lf *loadFile) GetLocation() parser.Location { return lf.call.Location }

func (lf *loadFile) CompactChildNodes() []parser.Node { return nil }

func (lf *loadFile) ChildNodes() []parser.Node { return nil }

// fileBody is what one user file's top level runs, in source order.
type fileBody struct {
	f     *File
	stmts []parser.Node
}

// mainBodies splits what main runs into the prelude's constant assignments
// and each user file's top level, in load order (decision 84): the file's
// statements, and what its class bodies run (constant assignments, hook
// calls), by position. A file runs whole before the next, as `require` does.
func (c *Compiler) mainBodies() ([]parser.Node, []fileBody) {
	var prelude []parser.Node
	own := map[*File][]parser.Node{}
	first := map[*File][]parser.Node{} // the object of main's ivars, made before anything runs (decision 667)
	for _, k := range c.constList {
		if k.RubyName == mainObject {
			first[k.File] = []parser.Node{&constInit{k: k}}
			continue
		}
		if k.inMethod || k.inBody || k.inMain { // assigned where its method, its body's unit or its top-level statement runs
			continue
		}
		if k.File.isPrelude() {
			prelude = append(prelude, &constInit{k: k})
		} else {
			own[k.File] = append(own[k.File], &constInit{k: k})
		}
	}
	for _, h := range c.hooks {
		if n := c.hookCall(h); n != nil {
			own[h.file] = append(own[h.file], n)
		}
	}
	for _, cs := range c.classStmts {
		own[cs.file] = append(own[cs.file], cs)
	}
	for _, m := range c.macroLoads {
		own[m.from] = append(own[m.from], m.load)
	}
	stmts := map[*File][]parser.Node{}
	for _, n := range c.mainStmts {
		stmts[c.stmtFile[n]] = append(stmts[c.stmtFile[n]], n)
	}
	bodies := make([]fileBody, 0, len(c.userFiles))
	for _, f := range c.userFiles {
		mine, rest := own[f], stmts[f]
		slices.SortStableFunc(mine, func(a, b parser.Node) int {
			return cmp.Compare(a.GetLocation().StartOffset, b.GetLocation().StartOffset)
		})
		mine = spliceIntoUnits(mine)
		body := slices.Concat(first[f], c.beginStmts[f])
		for len(rest) > 0 || len(mine) > 0 {
			if len(mine) > 0 && (len(rest) == 0 || mine[0].GetLocation().StartOffset < rest[0].GetLocation().StartOffset) {
				body, mine = append(body, mine[0]), mine[1:]
				continue
			}
			body, rest = append(body, rest[0]), rest[1:]
		}
		bodies = append(bodies, fileBody{f: f, stmts: body})
	}
	return prelude, bodies
}

// spliceIntoUnits moves a constant's init that falls inside a class body's unit (decision 170: a body with locals runs
// as one statement, placed at its first) into that unit, in source order: racc's generated parsers assign
// `Racc_token_to_s_table = [...]` (no local read, so not the unit's) after the unit's first statements and read it in
// the unit's `Ractor.make_shareable(Racc_token_to_s_table)` right after. The rest of mine is answered.
func spliceIntoUnits(mine []parser.Node) []parser.Node {
	for _, r := range slices.Clone(mine) {
		cs, ok := r.(*classStmt)
		if !ok || !cs.unit {
			continue
		}
		st := cs.Node.(*parser.StatementsNode) //nolint:forcetypeassert // a unit's node is its statements
		if len(st.Body) == 0 {
			continue
		}
		first, last := st.Body[0].GetLocation().StartOffset, endOf(st.Body[len(st.Body)-1])
		kept := mine[:0:0]
		for _, m := range mine {
			at := m.GetLocation().StartOffset
			if _, isUnit := m.(*classStmt); isUnit || at <= first || at >= last { // a constant's init or a hook call inside the span
				kept = append(kept, m)
				continue
			}
			i, _ := slices.BinarySearchFunc(st.Body, at, func(n parser.Node, off int) int { return cmp.Compare(n.GetLocation().StartOffset, off) })
			st.Body = slices.Insert(st.Body, i, m)
		}
		mine = kept
	}
	return mine
}

// mainBody is everything main runs, flattened, required files where they load.
func (c *Compiler) mainBody() []parser.Node {
	prelude, bodies := c.mainBodies()
	of := map[*File][]parser.Node{}
	for _, b := range bodies {
		of[b.f] = b.stmts
	}
	var add func([]parser.Node)
	add = func(stmts []parser.Node) {
		for _, n := range stmts {
			if lf, ok := n.(*loadFile); ok {
				add(of[lf.file])
				continue
			}
			prelude = append(prelude, n)
		}
	}
	for _, b := range bodies {
		if !c.required[b.f] {
			add(b.stmts)
		}
	}
	return prelude
}

// hookCall is the call MRI makes at hook site h, or nil when the receiver
// does not define the hook (Ruby's own are no-ops).
func (c *Compiler) hookCall(h classHook) parser.Node {
	obj := func(k *Class) parser.Node {
		return &exprNode{e: expr{x: goExpr(classVar(k)), typ: TClass{C: k.meta}, classObj: true}}
	}
	if h.name == "method_added" {
		return c.methodAddedCall(h, obj)
	}
	recv := h.cls.Super
	if h.mod != nil {
		recv = c.resolveClassRef(h.mod)
	}
	if recv == nil || recv.meta == nil || recv.meta.lookup(h.name) == nil {
		return nil
	}
	return &parser.CallNode{Location: h.node.GetLocation(), Receiver: obj(recv), Name: h.name, Arguments: &parser.ArgumentsNode{Arguments: []parser.Node{obj(h.cls)}}}
}

// methodAddedCall is `Cls.method_added(:name)` after a def in Cls's body, when Cls (or a superclass) defines the hook in
// user or gem code and had it before the def: rubocop-ast's Subcompiler registers each subclass's `visit_*` so, and its
// own `def do_compile` precedes the hook's definition, as MRI's order has it.
func (c *Compiler) methodAddedCall(h classHook, obj func(*Class) parser.Node) parser.Node {
	if h.cls.meta == nil {
		return nil
	}
	e := h.cls.meta.lookup("method_added")
	if e == nil || e.M.File == nil || e.M.File.isPrelude() {
		return nil
	}
	if e.M.File == h.file && e.M.Node != nil && e.M.Node.GetLocation().StartOffset > h.node.GetLocation().StartOffset {
		return nil // defined later in the same file: MRI had no hook yet
	}
	sym := &parser.SymbolNode{Location: h.node.GetLocation(), Unescaped: parser.RubyString{Value: h.arg}}
	return &parser.CallNode{Location: h.node.GetLocation(), Receiver: obj(h.cls), Name: "method_added", Arguments: &parser.ArgumentsNode{Arguments: []parser.Node{sym}}}
}

// genStandIn emits what main's statement list holds in place of source: a constant's assignment, a required file,
// a class body's statement; false for an ordinary node.
func (f *fctx) genStandIn(n parser.Node, t tail) bool {
	switch n := n.(type) {
	case *constInit:
		f.genConstInit(n.k)
	case *loadFile:
		f.emitStmt(&ast.BlockStmt{})
		f.buf.add(f.c.loadCode[n.file])
		f.closeBlock()
	case *classStmt:
		f.genClassStmt(n)
	case *parser.ConstantWriteNode:
		if k := f.c.consts[qualify(f.lex, n.Name)]; k == nil || !f.bodyUnit && !k.inMain && !k.inBody && !k.inArm { // nil: written inside a block, which collect never sees; inBody: also inside a body's begin (decision 334)
			return false
		}
		f.genBodyConst(n, t)
	default:
		return false
	}
	return true
}

// genBodyConst assigns a constant that reads its class body's locals, inside the body's unit (decision 170).
func (f *fctx) genBodyConst(n *parser.ConstantWriteNode, t tail) {
	k := f.c.consts[qualify(f.lex, n.Name)]
	typ := f.c.constType(k)
	f.lineOf(n)
	f.assignTo(goExpr(k.GoName), f.coerce(n.Value, f.genExpr(n.Value, typ), typ))
	if g := cmp.Or(k.first, k); g.guarded {
		f.assignTo(constSet(g), leaf("true"))
	}
	if t.kind != tailNone { // last in a block: the assignment's value is the block's
		f.applyTail(n, expr{x: goExpr(k.GoName), typ: typ}, t)
	}
}

// genConstInit assigns a constant's package variable.
func (f *fctx) genConstInit(k *Const) {
	f.c.keepGoing(func() { f.genConstInit0(k) }) // RUGAROO_KEEP_GOING: main's load-time statements too
}

func (f *fctx) genConstInit0(k *Const) {
	if f.c.constType(k); k.poison != "" {
		return // decision 205: left nil
	}
	if f.c.gemFile(k.File) {
		err := f.tryClean(func() { f.genConstInit1(k) })
		if err != nil {
			k.poison = err.Error()
			f.c.warn(k.File, k.Value, "constant %s does not compile, so it is nil: %s (decision 205)", k.RubyName, err.Error())
		}
		return
	}
	f.genConstInit1(k)
}

func (f *fctx) genConstInit1(k *Const) {
	typ := f.c.constType(k)
	sub := f.c.constFctx(k)
	sub.indent = f.indent + 1
	if lambdaInside(k.Value) { // a block's locals are hoisted at its top from what pass 1 saw (net-ftp's TIME_PARSER, decision 416)
		sub.unset = maybeUnset(k.Value, nil) // `usec = ... if fractions` is nil when it does not run
		sub.pass = 1
		_ = catchCompileError(func() { sub.probe(func() { sub.genExpr(k.Value, typ) }) })
		sub.pass = 2
	}
	e := sub.genExpr(k.Value, typ)
	code := sub.coerce(k.Value, e, typ)
	if e.lit && typeEq(e.typ, typ) { // coerce boxed or converted any other literal
		code = callOf(f.c.goTypeX(typ), code)
	}
	body := sub.buf
	sub.buf = &stmtList{}
	sub.hoistLocals(methodScope) // `X = if (path = a).exist? || (path = b).exist?`: assigned inside conditions
	sub.buf.add(body.root())
	f.buf.WriteString(fmt.Sprintf("//line %s:%d\n", k.File.Name, k.Line))
	name := k.GoName
	if p := k.first; p != nil { // MRI's warning, then the new value (decision 363)
		name = p.GoName
		short := k.RubyName[strings.LastIndex(k.RubyName, ":")+1:]
		msg := fmt.Sprintf("%s:%d: warning: already initialized constant %s\n%s:%d: warning: previous definition of %s was here\n", k.File.Name, k.Line, k.RubyName, p.File.Name, p.Line, short)
		f.exprStmt(methodCall(goCall("rbStderrIO", ""), "Write", goCall("String", "", strLit(msg))))
	}
	if sub.buf.Len() == 0 {
		f.assignTo(goExpr(name), code)
	} else {
		f.assignTo(goExpr(name), goCall("rbBeginV", "", funcLit("() "+f.c.goType(typ))))
		f.buf.add(sub.buf)
		f.emitStmtIn("\t", &ast.ReturnStmt{Results: []ast.Expr{code}})
		f.closeBlock()
	}
	switch t := cmp.Or(k.first, k); {
	case linuxConst(t):
		f.assignTo(constSet(t), goCall("rbOnLinux", ""))
	case t.guarded:
		f.assignTo(constSet(t), leaf("true"))
	}
}

// linuxConst reports a prelude constant MRI defines only on Linux: one Go program is built for either platform, so
// where it runs decides whether the constant is there (`Socket.const_defined?(:SOL_TCP)`, which redis-client asks).
func linuxConst(k *Const) bool {
	return k.File.isPrelude() && (k.RubyName == "Socket::SOL_TCP" || k.RubyName == "Socket::TCP_KEEPIDLE")
}

// lambdaInside reports a lambda, proc or block in n, whose body hoists its own locals.
func lambdaInside(n parser.Node) bool {
	return anyNode(n, func(x parser.Node) bool {
		switch x.(type) {
		case *parser.LambdaNode, *parser.BlockNode:
			return true
		}
		return false
	})
}

// guardConsts marks main.rb's constants that may be read before their
// assignment runs, where MRI raises NameError but a Go package variable
// reads as its zero value. A constant needs no guard when only other
// constant assignments precede it that call no method main.rb defines and
// read no constant not yet assigned, which is how programs usually start.
func (c *Compiler) guardConsts() {
	defs := map[string]bool{}
	for _, uf := range c.userFiles {
		anyNode(uf.Root, func(n parser.Node) bool {
			if d, ok := n.(*parser.DefNode); ok {
				defs[d.Name] = true
			}
			return false
		})
	}
	done := map[*Const]bool{}
	ran := false
	for _, n := range c.mainBody() {
		ci, ok := n.(*constInit)
		if !ok {
			ran = true
			continue
		}
		k := ci.k
		k.guarded = k.guarded || linuxConst(k)
		if !k.File.isPrelude() && k.RubyName != mainObject && (ran || c.initRuns(k, defs, done)) {
			k.guarded, ran = true, true
		}
		done[k] = true
	}
}

// initRuns reports whether k's initializer may run main.rb's code or read
// a constant not yet assigned. Methods match by name, erring toward a guard.
func (c *Compiler) initRuns(k *Const, defs map[string]bool, done map[*Const]bool) bool {
	return anyNode(k.Value, func(n parser.Node) bool {
		switch n := n.(type) {
		case *parser.CallNode:
			return defs[n.Name] || n.Name == "new" && defs["initialize"]
		case *parser.EmbeddedStatementsNode:
			return defs["to_s"]
		case *parser.ConstantReadNode, *parser.ConstantPathNode:
			_, r := c.lookupConst(k.File, n, k.Scope)
			return r != nil && !done[r]
		}
		return false
	})
}
