package compiler

import (
	"go/ast"
	"go/token"
	"slices"
	"strconv"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// jumpKind is how a jump left a begin wrapper's func literal. Go's
// return/break/continue stop at the func literal, so the wrapper records
// the jump in its flag and the jump is re-issued after the call.
type jumpKind int

const (
	jumpReturn jumpKind = iota + 1
	jumpBreak
	jumpNext
)

type wrapFrame struct {
	flag    string
	used    [jumpNext + 1]bool
	endsRet bool // the call is followed by the function's return
}

// leaveWrapper jumps out of the innermost begin wrapper.
func (f *fctx) leaveWrapper(k jumpKind) {
	if k == jumpReturn && f.wrap.endsRet {
		f.bareReturn()
		return
	}
	f.wrap.used[k] = true
	f.assignTo(goExpr(f.wrap.flag), intLit(strconv.Itoa(int(k))))
	f.bareReturn()
}

// emitReturn leaves the method once its value (if any) is in place.
func (f *fctx) emitReturn() {
	if f.begins > 0 {
		f.leaveWrapper(jumpReturn)
		return
	}
	f.bareReturn()
}

// containsJump reports a return, break or next anywhere under n.
func containsJump(n parser.Node) bool {
	return walkNode(n, func(x parser.Node) (bool, bool) {
		switch x.(type) {
		case *parser.ReturnNode, *parser.BreakNode, *parser.NextNode:
			return true, false
		case *parser.DefNode:
			return false, false
		}
		return false, true
	})
}

func containsRescue(n parser.Node) bool { return rescues(n, true) }

// containsSuper reports whether a method body calls super (nested defs
// are other methods).
func containsSuper(n parser.Node) bool {
	return walkNode(n, func(x parser.Node) (bool, bool) {
		switch x.(type) {
		case *parser.SuperNode, *parser.ForwardingSuperNode:
			return true, false
		case *parser.DefNode:
			return false, false
		}
		return false, true
	})
}

// containsRescueClause is containsRescue without ensure-only begins.
func containsRescueClause(n parser.Node) bool { return rescues(n, false) }

// rescues finds a begin with a rescue clause (or, with ensure, an ensure), a rescue modifier or a rescuing loop, outside nested defs.
func rescues(n parser.Node, ensure bool) bool {
	return walkNode(n, func(x parser.Node) (bool, bool) {
		switch b := x.(type) {
		case *parser.BeginNode:
			if b.RescueClause != nil || ensure && b.EnsureClause != nil {
				return true, false
			}
		case *parser.RescueModifierNode:
			return true, false
		case *parser.CallNode:
			if isStopLoop(b) {
				return true, false // loopRescue makes it a begin/rescue
			}
		case *parser.DefNode:
			return false, false
		}
		return false, true
	})
}

func (f *fctx) genBegin(n *parser.BeginNode, t tail) {
	if n.RescueClause == nil && n.EnsureClause == nil {
		f.genStmts(n.Statements, t)
		return
	}
	// Where does the value go?
	inner := t
	if t.kind == tailReturn && t.typ != nil && !isVoid(t.typ) {
		inner = tail{kind: tailAssign, target: f.retVar, typ: t.typ}
	}
	if t.kind == tailAssign && t.typ == nil || t.kind == tailReturn && t.typ == nil {
		// probing: just collect types
		inner = t
	}
	if n.EnsureClause != nil && terminates(n.EnsureClause.Statements) {
		// an ensure ending in `return` decides the value; the body's and
		// rescue's values are discarded, as in Ruby
		inner = tail{}
	}
	retry := n.RescueClause != nil && hasRetry(n.RescueClause)
	if retry && n.EnsureClause != nil {
		// retry reruns the body, not ensure: ensure goes in an outer begin around the retried one
		f.genBegin(f.c.rewrite(n, func() parser.Node {
			in := &parser.BeginNode{Location: n.Location, Statements: n.Statements, RescueClause: n.RescueClause, ElseClause: n.ElseClause}
			return &parser.BeginNode{Location: n.Location, Statements: &parser.StatementsNode{Location: n.Location, Body: []parser.Node{in}}, EnsureClause: n.EnsureClause}
		}).(*parser.BeginNode), t)
		return
	}
	w := &wrapFrame{flag: f.newTmp(), endsRet: t.kind == tailReturn && t.typ != nil && f.begins == 0}
	retryFlag := ""
	if retry {
		retryFlag = f.newTmp()
		f.indent++
	}
	call := f.capture(func() {
		saved, savedDepth := f.retryFlag, f.retryDepth
		f.retryFlag, f.retryDepth = retryFlag, f.closures
		f.genWrapper(n, inner, w)
		f.retryFlag, f.retryDepth = saved, savedDepth
	})
	if slices.Contains(w.used[:], true) {
		f.define(goExpr(w.flag), intLit("0"))
	}
	if retry {
		// `retry` leaves the rescue with the flag set; the begin runs again
		f.indent--
		f.openFor(nil)
		f.emitStmtIn("\t", &ast.AssignStmt{Lhs: []ast.Expr{goExpr(retryFlag)}, Tok: token.DEFINE, Rhs: []ast.Expr{leaf("false")}})
		f.buf.add(call)
		f.emitStmtIn("\t", &ast.IfStmt{Init: nil, Cond: &ast.UnaryExpr{Op: token.NOT, X: goExpr(retryFlag)}, Body: &ast.BlockStmt{}})
		f.emitStmtIn("\t\t", &ast.BranchStmt{Tok: token.BREAK})
		f.closeBlock()
		f.closeBlock()
	} else {
		f.buf.add(call)
	}
	for k, used := range w.used {
		if used {
			f.openIf(nil, &ast.BinaryExpr{X: goExpr(w.flag), Op: token.EQL, Y: intLit(strconv.Itoa(k))})
			f.indent++
			f.reissue(n, jumpKind(k))
			f.indent--
			f.closeBlock()
		}
	}
	if w.endsRet {
		f.bareReturn() // the value is already in the named result
	}
}

// reissue repeats, after a begin wrapper's call, the jump that left it.
func (f *fctx) reissue(n parser.Node, k jumpKind) {
	switch k {
	case jumpReturn:
		f.emitReturn()
	case jumpBreak:
		f.emitBreak(f.loops[len(f.loops)-1])
	case jumpNext:
		f.emitNext(n, f.loops[len(f.loops)-1])
	}
}

// genWrapper emits a begin/rescue/ensure as a called func literal.
func (f *fctx) genWrapper(n *parser.BeginNode, inner tail, w *wrapFrame) {
	f.exprStmt(goCall("rbBegin", "", funcLit("()"))) // through rbBegin, so a backtrace knows this literal is no block (decision 106)
	saved := f.enterBlock()
	f.indent++
	f.begins++
	savedWrap := f.wrap
	f.wrap = w
	// Generate in Ruby's order (body, rescue, ensure) so locals assigned in
	// the body are known to rescue and ensure; emit in Go's order, since
	// the defers must be registered before the body runs.
	// With an else clause the body's value is dropped: else's (or a rescue's) is the result.
	bodyTail, ran := inner, ""
	if n.ElseClause != nil {
		bodyTail, ran = tail{}, f.newTmp()
		f.indent++ // body and rescues go one level down, in their own literal
	}
	body := f.capture(func() {
		// its own block, so the rescue/ensure closures (emitted before it)
		// see body locals as foreign and hoist them
		saved := f.enterBlock()
		f.genStmts(n.Statements, bodyTail)
		if ran != "" && !terminates(n.Statements) {
			f.assignTo(goExpr(ran), leaf("true"))
		}
		f.leaveBlock(saved)
	})
	rescue := f.capture(func() {
		if n.RescueClause != nil {
			f.emitStmt(&ast.DeferStmt{Call: callOf(funcLit("()"))})
			saved := f.enterBlock()
			f.indent++
			f.openIf(&ast.AssignStmt{Lhs: []ast.Expr{leaf("r_")}, Tok: token.DEFINE, Rhs: []ast.Expr{goCall("recover", "")}}, &ast.BinaryExpr{X: leaf("r_"), Op: token.NEQ, Y: leaf("nil")})
			f.indent++
			for rc := n.RescueClause; rc != nil; rc = rc.Subsequent {
				if rc.Reference != nil || readsErrorInfo(rc.Statements) { // `=> e` or $! may ask for its backtrace: record the frames now (decisions 106, 414)
					f.assignTo(leaf("r_"), goCall("rbCaptureBacktrace", "", leaf("r_")))
					break
				}
			}
			f.assignTo(leaf("r_"), f.caught())
			for rc := n.RescueClause; rc != nil; rc = rc.Subsequent {
				f.genRescueClause(rc, inner)
			}
			f.exprStmt(goCall("panic", "", leaf("r_")))
			f.indent--
			f.closeBlock()
			f.indent--
			f.leaveBlock(saved)
			f.closeBlock()
		}
	})
	if ran != "" {
		f.indent--
	}
	ensure := f.capture(func() {
		if n.EnsureClause != nil {
			f.emitStmt(&ast.DeferStmt{Call: callOf(funcLit("()"))})
			saved := f.enterBlock()
			f.indent++
			// A jump in ensure discards a pending exception, as in Ruby:
			// hold it, and re-raise only if the ensure body falls through.
			pending := ""
			switch {
			case f.errinfoOn() && !f.quietEnsure(n.EnsureClause.Statements): // the pending exception is $! here, and the cause of what the clause raises (decision 103)
				p := f.newTmp()
				f.define(goExpr(p), goCall("recover", ""))
				f.openIf(nil, &ast.BinaryExpr{X: goExpr(p), Op: token.NEQ, Y: leaf("nil")})
				f.indent++
				f.assignTo(goExpr(p), goCall("rbWrapPanic", "", goCall("rbCaptureBacktrace", "", goExpr(p))))
				f.pushErrinfo(p)
				f.indent--
				f.closeBlock()
				if !terminates(n.EnsureClause.Statements) {
					pending = p
				}
			case terminates(n.EnsureClause.Statements):
				f.assignTo(leaf("_"), goCall("recover", "")) // it always jumps: the exception is dropped
			case containsJump(n.EnsureClause):
				pending = f.newTmp()
				f.define(goExpr(pending), goCall("recover", ""))
			}
			rescues := f.rescues
			if f.errinfoOn() {
				f.rescues = 0 // $! is the pending exception, not the one an enclosing clause handles
			}
			f.genStmts(n.EnsureClause.Statements, tail{})
			f.rescues = rescues
			if pending != "" {
				f.openIf(nil, &ast.BinaryExpr{X: goExpr(pending), Op: token.NEQ, Y: leaf("nil")})
				f.emitStmtIn("\t", &ast.ExprStmt{X: goCall("panic", "", goExpr(pending))})
				f.closeBlock()
			}
			f.indent--
			f.leaveBlock(saved)
			f.closeBlock()
		}
	})
	f.buf.add(ensure)
	if ran == "" {
		f.buf.add(rescue)
		f.buf.add(body)
	} else {
		// begin/else: the rescues guard the body only, so they live in an inner
		// literal; else runs after it when the body finished, under ensure
		f.define(goExpr(ran), leaf("false"))
		f.exprStmt(goCall("rbBegin", "", funcLit("()")))
		f.buf.add(rescue)
		f.buf.add(body)
		f.closeBlock()
		f.openIf(nil, goIdentOr(ran))
		saved := f.enterBlock()
		f.indent++
		f.genStmts(n.ElseClause.Statements, inner)
		f.indent--
		f.leaveBlock(saved)
		f.closeBlock()
	}
	f.begins--
	f.wrap = savedWrap
	f.indent--
	f.leaveBlock(saved)
	f.closeBlock()
}

// hasRetry reports a `retry` in rescue clauses rc (not in a nested begin's own rescues, a block or a def).
func hasRetry(n parser.Node) bool {
	return walkNode(n, func(x parser.Node) (bool, bool) {
		switch x := x.(type) {
		case *parser.RetryNode:
			return true, false
		case *parser.BlockNode, *parser.LambdaNode, *parser.DefNode:
			return false, false
		case *parser.BeginNode: // its own rescues own their retries; nil clauses are typed nils
			return x.Statements != nil && hasRetry(x.Statements) || x.ElseClause != nil && hasRetry(x.ElseClause) || x.EnsureClause != nil && hasRetry(x.EnsureClause), false
		}
		return false, true
	})
}

func (f *fctx) genRescueClause(rc *parser.RescueNode, t tail) {
	var classes []*Class
	if len(rc.Exceptions) == 0 {
		classes = append(classes, f.c.classes["StandardError"])
	}
	isA := func(cls *Class) ast.Expr {
		return callOf(&ast.IndexExpr{X: ast.NewIdent("rbIsA"), Index: f.c.goTypeX(TClass{C: cls})}, leaf("r_"))
	}
	var conds []ast.Expr
	for _, cls := range classes { // the bare rescue's StandardError
		conds = append(conds, isA(cls))
	}
	for _, ex := range rc.Exceptions {
		if sp, ok := ex.(*parser.SplatNode); ok { // `rescue *ERRORS`: class objects checked at run time
			e := f.genExpr(sp.Expression, nil)
			if isAny(e.typ) { // `rescue *@error_classes` of an untyped value: what `[*v]` holds
				held := &exprNode{Node: sp.Expression, e: e}
				e = f.genExpr(&parser.ArrayNode{Location: sp.Location, Elements: []parser.Node{&parser.SplatNode{Location: sp.Location, Expression: held}}}, TClass{C: f.c.classes["Array"], Args: []Type{TAny{}}})
			}
			if !isClass(e.typ, "Array") {
				f.errorf(ex, "rescue *%s needs an Array of exception classes", f.f.text(sp.Expression.GetLocation()))
			}
			k := &ast.FieldList{List: []*ast.Field{{Names: []*ast.Ident{ast.NewIdent("k")}, Type: f.c.goTypeX(e.typ.(TClass).Args[0])}}}
			test := &ast.FuncLit{Type: &ast.FuncType{Params: k, Results: &ast.FieldList{List: []*ast.Field{{Type: leaf("bool")}}}}, Body: &ast.BlockStmt{List: []ast.Stmt{retX(goCall("rbIsInstanceOf", "", ast.NewIdent("k"), leaf("r_")))}}}
			conds = append(conds, callOf(selX(ast.NewIdent("slices"), "ContainsFunc"), selX(f.materialize(e), "s"), test))
			classes = append(classes, f.c.classes["Exception"])
			continue
		}
		cls := f.classRef(ex)
		if _, k := f.c.lookupConst(f.f, ex, f.lex); cls == nil && k == nil && f.lenient() && isConstNode(ex) {
			// a gem's `rescue ::Bundler::GemfileNotFound` of a library the program never loads (rubocop's Lockfile): MRI
			// reads the constant only when an exception reaches the clause, and raises NameError there (decision 444)
			f.c.warn(f.f, ex, "uninitialized constant %s: raises NameError if an exception reaches this rescue", f.f.text(ex.GetLocation()))
			conds = append(conds, goCall("rbRescueMissing", "", strLit(f.f.text(f.firstMissing(ex).GetLocation()))))
			classes = append(classes, f.c.classes["Exception"])
			continue
		}
		if cls == nil && !isConstNode(ex) || cls != nil && ownEqq(cls) != nil { // `rescue @errmatch => e`: any Module's ===, asked at run time (decision 624), as is a class's own ===
			matcher := expr{x: goCall("rbRescueModule", "", f.coerce(ex, f.genExpr(ex, nil), TAny{})), typ: TAny{}}
			raised := []parser.Node{&exprNode{Node: ex, e: expr{x: leaf("any(r_)"), typ: TAny{}}}}
			conds = append(conds, callOf(ast.NewIdent("rbTruthy"), f.genDynCall(ex, matcher, "===", raised).x))
			classes = append(classes, f.c.classes["Exception"])
			continue
		}
		if cls == nil {
			f.errorf(ex, "rescue needs exception class names")
		}
		classes = append(classes, cls)
		conds = append(conds, isA(cls))
	}
	f.openIf(nil, opChain(conds, token.LOR))
	saved := f.enterBlock()
	f.indent++
	if rc.Reference != nil {
		lt, ok := rc.Reference.(*parser.LocalVariableTargetNode)
		if !ok {
			f.errorf(rc.Reference, "unsupported rescue target")
		}
		bind := classes[0]
		if len(classes) > 1 {
			bind = f.c.classes["Exception"]
		}
		f.bindRescue(rc.Reference, lt.Name, TClass{C: bind}, rc.Statements)
	}
	if f.errinfoOn() {
		f.pushErrinfo("r_")
	} else if f.c.gemBareRaise() {
		f.emitStmt(&ast.DeferStmt{Call: callOf(goCall("rbErrinfoSet", "", leaf("r_")))}) // $! for a bare raise this clause reaches through a call (decision 331)
	}
	f.rescues++
	f.genStmts(rc.Statements, t)
	f.rescues--
	if !terminates(rc.Statements) && !f.endsUnreachable() {
		f.bareReturn()
	}
	f.indent--
	f.leaveBlock(saved)
	f.closeBlock()
}

// bindRescue binds `rescue => name`. The name is a local of the enclosing
// method or block, nil when nothing was rescued: when it is read outside the
// clause, the clause assigns it and narrows it to non-nil; otherwise each
// clause gets a fresh Go binding of its own class.
func (f *fctx) bindRescue(n parser.Node, name string, bind Type, body *parser.StatementsNode) {
	val := expr{x: &ast.TypeAssertExpr{X: leaf("r_"), Type: f.c.goTypeX(bind)}, typ: bind}
	if outer := f.visibleLocal(name); outer != nil && !f.holdsException(outer) && !f.readAfter(name, n) {
		// it held another class, and nothing after the clause reads it: a binding of the clause's own
		v := &local{name: name, goName: goLocalName(name), typ: bind, info: outer.owner()}
		f.scope.vars[name] = v
		f.define(goExpr(v.goName), nodeOf(val))
		f.discardStmt(goIdentOr(v.goName)) // the reads counted are the outer local's too
		return
	} else if outer != nil { // assigned before: the clause writes that local, as any assignment does (decision 600)
		tmp := f.newTmp()
		f.define(goExpr(tmp), nodeOf(val))
		f.assignLocal(n, name, expr{x: goExpr(tmp), typ: bind}, nil)
		if v := f.visibleLocal(name); v != nil && body != nil && !typeEq(v.typ, bind) && !writtenInBlock(body, name, false) {
			if v.base != nil {
				v = v.base
			}
			f.applyNarrow([]narrowInfo{{local: v, typ: bind, code: goExpr(tmp), assigned: true}}) // the exception, whatever the local held before
		}
		return
	}
	key := f.localKey(name)
	info := f.locals[key]
	if info == nil {
		info = &localInfo{typ: TOpt{Elem: bind}}
		f.locals[key] = info
	}
	if info.declPass != f.pass {
		info.declPass, info.declBlock, info.declRuby = f.pass, f.block, f.rbScope
	}
	if f.pass < 2 && !info.annotated {
		if j, ok := join(info.typ, TOpt{Elem: bind}); ok {
			info.typ = j
		}
	}
	if f.pass < 2 || !info.hoist {
		v := &local{name: name, goName: goLocalName(name), typ: bind, info: info}
		f.scope.vars[name] = v
		f.define(goExpr(v.goName), nodeOf(val))
		if f.pass == 2 && !readsShared(body, name) { // info.reads also counts the other clauses that bind this name
			f.discardStmt(goIdentOr(v.goName))
		} else {
			f.noteUnused(v)
		}
		return
	}
	outer := &local{name: name, goName: goLocalName(name), typ: info.typ, info: info}
	f.assignTo(goExpr(outer.goName), f.coerce(n, val, outer.typ))
	if isOpt(outer.typ) {
		f.applyNarrow([]narrowInfo{{local: outer, typ: stripOpt(outer.typ)}})
	}
}

// readsShared reports a read of the enclosing scope's local name in body, leaving out blocks with a name of their own.
func readsShared(body *parser.StatementsNode, name string) bool {
	return body != nil && walkNode(body, func(x parser.Node) (hit, descend bool) {
		switch x := x.(type) {
		case *parser.BlockNode:
			return false, !slices.Contains(x.Locals, name)
		case *parser.LambdaNode:
			return false, !slices.Contains(x.Locals, name)
		case *parser.LocalVariableReadNode:
			return x.Name == name, true
		}
		return false, !opensScope(x)
	})
}

// holdsException reports a local that is nil or an exception so far, or untyped: one a rescue clause's exception fits.
func (f *fctx) holdsException(v *local) bool {
	if v.base != nil {
		v = v.base
	}
	t := stripOpt(v.typ)
	if t == nil || isNil(t) || isAny(t) || isClass(t, "NilClass") {
		return true
	}
	c, ok := t.(TClass)
	return ok && c.C.isSubclassOf(f.c.classes["Exception"])
}

// readAfter reports a read of name after ref, the rescue clause's `=> name`, other than in a clause that binds it.
// ponytail: by position, so a loop's next pass reading it before writing it is not seen.
func (f *fctx) readAfter(name string, ref parser.Node) bool {
	root := parser.Node(f.f.Root)
	if f.m != nil && f.m.Node != nil {
		root = f.m.Node.Body
	}
	var visit func(x parser.Node) (hit, descend bool)
	visit = func(x parser.Node) (hit, descend bool) {
		switch x := x.(type) {
		case *parser.RescueNode:
			if lt, ok := x.Reference.(*parser.LocalVariableTargetNode); ok && lt.Name == name {
				return x.Subsequent != nil && walkNode(x.Subsequent, visit), false
			}
		case *parser.LocalVariableReadNode:
			return x.Name == name && x.Location.StartOffset > ref.GetLocation().StartOffset, true
		}
		return false, true
	}
	return walkNode(root, visit)
}

// terminates reports whether a statement list ends in a jump, so no Go
// `return` may follow it (vet flags unreachable code).
func terminates(st *parser.StatementsNode) bool {
	if st == nil || len(st.Body) == 0 {
		return false
	}
	switch last := st.Body[len(st.Body)-1].(type) {
	case *parser.ReturnNode, *parser.BreakNode, *parser.NextNode, *parser.RetryNode, *parser.RedoNode:
		return true
	case *parser.CallNode:
		return kernelRecv(last) && (last.Name == "raise" || last.Name == "fail" || last.Name == "throw")
	case *parser.IfNode: // `if again then retry else raise e end` (redis-client's ensure_connected)
		return terminates(last.Statements) && elseTerminates(last.Subsequent)
	case *parser.UnlessNode:
		return terminates(last.Statements) && last.ElseClause != nil && terminates(last.ElseClause.Statements)
	}
	return false
}

// elseTerminates is terminates for what follows an if's first branch: its else, or an elsif with its own.
func elseTerminates(n parser.Node) bool {
	switch n := n.(type) {
	case *parser.ElseNode:
		return n != nil && terminates(n.Statements)
	case *parser.IfNode:
		return n != nil && terminates(n.Statements) && elseTerminates(n.Subsequent)
	}
	return false
}

// readsErrorInfo reports n reading the handled exception through $! or $@ (English's $ERROR_INFO, $ERROR_POSITION).
func readsErrorInfo(n *parser.StatementsNode) bool {
	if n == nil { // an empty rescue body
		return false
	}
	return anyNode(n, func(x parser.Node) bool {
		g, ok := x.(*parser.GlobalVariableReadNode)
		return ok && isErrorInfo(g)
	})
}

func isErrorInfo(g *parser.GlobalVariableReadNode) bool {
	return g.Name == "$!" || g.Name == "$@" || g.Name == "$ERROR_INFO" || g.Name == "$ERROR_POSITION"
}

// caught is r_ as a rescue sees it: a Go panic as Ruby's exception, its cause the $! it was raised under.
func (f *fctx) caught() ast.Expr {
	if f.errinfoOn() {
		return goCall("rbCaughtUnder", "", goCall("rbWrapPanic", "", leaf("r_")))
	}
	return goCall("rbWrapPanic", "", leaf("r_"))
}

// quietEnsure is whether an ensure clause only puts values back (`@x = old`, `env[KEY] = path`): it can neither ask for $! nor run
// a method that does, so what passes through is left alone. Recovering a throw and panicking again at each such clause cost a cuba
// request 11% (decision 103).
func (f *fctx) quietEnsure(body *parser.StatementsNode) bool {
	return body != nil && !anyNode(body, func(n parser.Node) bool { return !f.quietNode(n) })
}

func (f *fctx) quietNode(n parser.Node) bool {
	switch n := n.(type) {
	case *parser.StatementsNode, *parser.ArgumentsNode, *parser.MultiWriteNode, *parser.LocalVariableReadNode, *parser.LocalVariableWriteNode,
		*parser.LocalVariableTargetNode, *parser.InstanceVariableReadNode, *parser.InstanceVariableWriteNode, *parser.InstanceVariableTargetNode,
		*parser.ConstantReadNode, *parser.ConstantPathNode, *parser.StringNode, *parser.SymbolNode, *parser.IntegerNode, *parser.NilNode,
		*parser.TrueNode, *parser.FalseNode, *parser.SelfNode, *parser.ArrayNode:
		return true
	case *parser.IndexTargetNode:
		return n.Block == nil && f.coreIndexed(n.Receiver)
	case *parser.CallNode:
		if n.Block != nil {
			return false
		}
		if n.Name == "[]=" || n.Name == "[]" {
			return n.Receiver != nil && f.coreIndexed(n.Receiver)
		}
		if n.Receiver != nil || n.Arguments != nil || f.owner == nil {
			return false
		}
		e := f.owner.lookup(n.Name)
		return e != nil && e.M.Kind == kindAttrReader
	}
	return false
}

// coreIndexed is whether n is a Hash or an Array itself, whose []= runs nobody else's code.
func (f *fctx) coreIndexed(n parser.Node) bool {
	if !f.quietNode(n) {
		return false
	}
	var t Type
	f.probe(func() { t = f.genExpr(n, nil).typ })
	return isClass(t, "Hash") || isClass(t, "Array")
}
