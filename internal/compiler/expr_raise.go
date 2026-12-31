package compiler

import (
	"go/ast"
	"go/token"
	"slices"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

func (f *fctx) genRaise(n *parser.CallNode) expr {
	args, cause := raiseCause(callArgs(n))
	if cause != nil && len(args) == 0 {
		f.errorf(n, "only cause is given with no arguments")
	}
	exc := f.c.classes["Exception"]
	var val expr
	switch len(args) {
	case 0:
		if f.rescues > 0 { // re-raises the exception being handled
			return expr{x: goCall("panic", "", leaf("r_")), typ: TVoid{}, stmt: true, noreturn: true}
		}
		{ // MRI re-raises $!, the exception a calling rescue clause handles (decision 331), else an empty RuntimeError (233; user code: 364)
			val = f.genNew(n, f.c.classes["RuntimeError"], nil, []expr{{x: strLit(""), typ: f.cls("String"), lit: true}}, nil, nil)
			tmp := f.newTmp()
			f.emitTree(ifThen(&ast.AssignStmt{Lhs: []ast.Expr{goExpr(tmp)}, Tok: token.DEFINE, Rhs: []ast.Expr{goCall("rbErrinfo", "")}}, binX(goExpr(tmp), token.NEQ, leaf("nil")), panicX(goExpr(tmp))))
			break
		}
	case 1:
		val = f.raiseOne(n, args[0], exc)
	case 2, 3:
		cls := f.classRef(args[0])
		if c, ok := args[0].(*parser.CallNode); ok && cls == nil && c.Name == "class" && c.Receiver != nil && c.Arguments == nil {
			// `raise e.class, msg` (rack's re-raise): a copy of e with msg, as Exception#exception(msg) makes
			val = f.raiseSameClass(n, f.genExpr(c.Receiver, nil), args[1])
			if cl := classOf(val.typ); !isAny(val.typ) && (cl == nil || !cl.isSubclassOf(exc)) {
				f.errorf(args[0], "raise %s: not an exception", val.typ)
			}
			break
		}
		switch {
		case cls == nil && (f.dynRaise() || f.raisesHeldClass(f.probeType(args[0], nil))) && f.raiseObject(args[0]) == nil: // `raise klass, msg` with klass held untyped (decision 233; the prelude's Thread#raise)
			val = f.raiseHeld(args[0], args[1])
		case cls == nil:
			// `raise err, msg[, backtrace]`: Exception#exception(msg), a copy of err with msg (decision 241)
			e := f.raiseObject(args[0])
			if e == nil {
				f.errorf(args[0], "raise Class, message: first argument must be a class or an exception object")
			}
			val = f.genMethodCall(n, *e, "exception", args[1:2], nil)
		default:
			if !cls.isSubclassOf(exc) {
				f.errorf(args[0], "%s is not an exception class", cls.RubyName)
			}
			val = f.raiseNew(n, cls, f.looseCopy(args[1], f.raiseMessage(cls, args[1])))
		}
		if len(args) == 3 { // `raise C, msg, backtrace`
			tmp := f.newTmp()
			f.define(goExpr(tmp), nodeOf(val))
			val.x = goExpr(tmp)
			f.emitExprStmt(n, f.genMethodCall(n, val, "set_backtrace", args[2:], nil))
		}
	default:
		f.errorf(n, "raise with %d arguments is not supported", len(args))
	}
	raised := ast.Expr(nil)
	if cause != nil {
		raised = goCall("rbRaiseCause", "", val.x, f.coerce(cause, f.genExpr(cause, nil), TAny{}))
	} else {
		raised = f.withCause(val.x)
	}
	return expr{x: goCall("panic", "", raised), typ: TVoid{}, stmt: true, noreturn: true}
}

// raiseCause takes `cause: x` off a raise's arguments.
func raiseCause(args []parser.Node) (rest []parser.Node, cause parser.Node) {
	k, ok := lastNode(args).(*parser.KeywordHashNode)
	if !ok || len(k.Elements) != 1 {
		return args, nil
	}
	a, ok := k.Elements[0].(*parser.AssocNode)
	if !ok {
		return args, nil
	}
	if s, ok := a.Key.(*parser.SymbolNode); !ok || s.Unescaped.Value != "cause" {
		return args, nil
	}
	return args[:len(args)-1], a.Value
}

// tracksErrinfo reports a program that can see an exception's cause or $! past the clause it is written in: it calls
// `cause` or `full_message`, or reads $! or $@ outside a rescue clause. Only then does each rescue and ensure clause of
// its files keep MRI's $! on its thread and give what is raised under it a cause (decision 103).
func (c *Compiler) tracksErrinfo() bool {
	return c.readsCause.get(func() bool {
		return slices.ContainsFunc(c.programCode(), func(f *File) bool { return errinfoRead(f.Root, false) })
	})
}

func errinfoRead(n parser.Node, inRescue bool) bool {
	switch x := n.(type) {
	case nil:
		return false
	case *parser.RescueNode, *parser.RescueModifierNode:
		inRescue = true
	case *parser.EnsureNode, *parser.DefNode:
		inRescue = false
	case *parser.GlobalVariableReadNode:
		return !inRescue && isErrorInfo(x)
	case *parser.CallNode:
		if x.Receiver != nil && (x.Name == "cause" || x.Name == "full_message") {
			return true
		}
	case *parser.SymbolNode: // &:cause, send(:cause)
		return x.Unescaped.Value == "cause" || x.Unescaped.Value == "full_message"
	case *parser.AssocNode: // a `cause:` key asks nothing
		if _, ok := x.Key.(*parser.SymbolNode); ok {
			return errinfoRead(x.Value, inRescue)
		}
	}
	for _, ch := range n.CompactChildNodes() {
		if errinfoRead(ch, inRescue) {
			return true
		}
	}
	return false
}

// errinfoOn is tracksErrinfo for the file being compiled: a prelude method is C to MRI, whose own rescues are not Ruby's.
func (f *fctx) errinfoOn() bool { return !f.f.isPrelude() && f.c.tracksErrinfo() }

// pushErrinfo makes the exception in Go variable v $! until the deferred function being written ends, and the cause of
// what is raised out of it.
func (f *fctx) pushErrinfo(v string) {
	f.emitStmt(&ast.DeferStmt{Call: callOf(selX(goCall("rbErrinfoPush", "", leaf(v)), "end"))})
}

// raiseSameClass is `raise e.class, msg`: a copy of e with msg, an Errno class's with MRI's text first.
func (f *fctx) raiseSameClass(n parser.Node, e expr, msg parser.Node) expr {
	cls, sce, str := classOf(e.typ), f.c.classes["SystemCallError"], f.cls("String")
	if cls == nil || sce == nil || f.f.isPrelude() || !cls.isSubclassOf(sce) && !sce.isSubclassOf(cls) {
		return f.genMethodCall(n, e, "exception", []parser.Node{msg}, nil)
	}
	tmp := f.newTmp()
	f.define(goExpr(tmp), nodeOf(e))
	e.x = goExpr(tmp)
	m := f.coerce(msg, f.genExpr(msg, str), TOpt{Elem: str})
	text := &exprNode{Node: msg, e: expr{x: &ast.StarExpr{X: callOf(ast.NewIdent("rbSysMessage"), goExpr(tmp), m)}, typ: str}}
	return f.genMethodCall(n, e, "exception", []parser.Node{text}, nil)
}

// raiseNew is the exception `raise cls` or `raise cls, msg` builds, an Errno class's with MRI's text first (decision 370).
func (f *fctx) raiseNew(n parser.Node, cls *Class, msg ...expr) expr {
	if ec := f.c.errnoClass(cls); ec != nil && !f.f.isPrelude() && f.c.coreInit(cls) {
		str := TOpt{Elem: f.cls("String")}
		m := ast.Expr(leaf("nil"))
		if len(msg) > 0 {
			m = f.coerce(n, msg[0], str)
		}
		msg = []expr{{x: sysMessageCall(ec, m), typ: str}}
	}
	return f.genNew(n, cls, nil, append([]expr{}, msg...), nil, nil)
}

// raiseMessage is `raise cls, arg`'s message: for `raise LoadError, e` e's to_s, which message asks for in MRI.
func (f *fctx) raiseMessage(cls *Class, arg parser.Node) expr {
	msg := f.genExpr(arg, f.cls("String"))
	if init := cls.lookup("initialize"); init != nil && init.M.File.isPrelude() && classOf(msg.typ) != nil && classOf(msg.typ).isSubclassOf(f.c.classes["Exception"]) {
		return f.genMethodCall(arg, msg, "to_s", nil, nil)
	}
	return msg
}

// raiseObject is `raise x, msg`'s x when it is an exception object, else nil; it generates x only when it is one.
func (f *fctx) raiseObject(arg parser.Node) *expr {
	t := f.probeType(arg, nil)
	if c := classOf(t); c == nil || !c.isSubclassOf(f.c.classes["Exception"]) {
		return nil
	}
	e := f.genExpr(arg, nil)
	return &e
}

// raiseOne is the exception `raise x` raises: a class's new, a String's RuntimeError, an exception itself.
func (f *fctx) raiseOne(n, arg parser.Node, exc *Class) expr {
	if cls := f.classRef(arg); cls != nil {
		if !cls.isSubclassOf(exc) {
			f.errorf(arg, "%s is not an exception class", cls.RubyName)
		}
		return f.raiseNew(n, cls)
	}
	a := f.genExpr(arg, nil)
	if isClass(a.typ, "String") {
		return f.genNew(n, f.c.classes["RuntimeError"], nil, []expr{a}, nil, nil)
	}
	if c := classOf(a.typ); c != nil && c.isSubclassOf(exc) {
		return a
	}
	if c := classOf(stripOpt(a.typ)); c != nil && isOpt(a.typ) && c.isSubclassOf(exc) && f.lenient() { // a gem's `raise first_failure`, nil at first
		tmp := f.newTmp()
		f.define(goExpr(tmp), nodeOf(a))
		f.emitTree(ifThen(nil, binX(goExpr(tmp), token.EQL, leaf("nil")), panicX(goCall("NewTypeError", "", goCall("Ref", "", goCall("String", "", strLit("exception class/object expected")))))))
		return withDeref(goExpr(tmp), a.typ, expr{typ: stripOpt(a.typ)})
	}
	if isNil(a.typ) && f.pass < 2 { // `e = nil; ...; e = err`: pass 1 reads the local before its later writes widen it (decision 241)
		return expr{x: leaf("nil"), typ: TClass{C: exc}}
	}
	if (isAny(a.typ) || isUnion(a.typ)) && f.dynRaise() || !isAny(a.typ) && f.raisesHeldClass(a.typ) { // user code's untyped x may be a String the program goes on changing: MRI raises that object // an untyped (or mixed) class, message or exception, decided at run time (decision 233)
		f.c.noteDyn("new")
		return expr{x: goCall("rbRaiseValue", "", f.coerce(arg, a, TAny{}), leaf("nil")), typ: TClass{C: exc}}
	}
	f.errorf(arg, "raise needs an exception class, a String, or an exception object (got %s)", a.typ)
	return expr{}
}

// dynRaise: an untyped class or message is raised as decided at run time, in gem code (decision 233) and the
// prelude's Thread#raise (decision 257).
func (f *fctx) dynRaise() bool { return f.lenient() || f.f.isPrelude() }

// raiseHeld is `raise k, msg` of a class (or an exception) only the run knows.
func (f *fctx) raiseHeld(cls, message parser.Node) expr {
	f.c.noteDyn("new")
	k := f.genExpr(cls, nil)
	msg := f.genExpr(message, f.cls("String"))
	if f.looseOn() && !f.dynRaise() && f.pass == 2 && isAny(msg.typ) && !isCopy(message) { // as `raise ArgumentError, s` says of an s the program appends to
		f.strErrorf(message, "raise k, message: the message may be a String appended to through an alias (decision 543), which Ruby's exception would share; pass a copy (`.dup`)")
	}
	return expr{x: goCall("rbRaiseValue", "", f.coerce(cls, k, TAny{}), f.coerce(message, msg, TAny{})), typ: TClass{C: f.c.classes["Exception"]}}
}

// raisesHeldClass is `raise k` or `raise k, msg` with k's class known only when it runs: a class object in a local, a
// parameter or an untyped value (decision 638); an untyped k that holds no exception is MRI's TypeError there.
func (f *fctx) raisesHeldClass(t Type) bool {
	if isAny(t) {
		return true
	}
	cls := classOf(t)
	return cls != nil && (cls == f.c.classes["Class"] || cls.metaOf != nil && !cls.metaOf.IsModule)
}

// gemBareRaise reports whether some gem file has a receiverless `raise` with no arguments: only then do gem rescue
// clauses record $! for it (decision 331).
// bareRaiseOutside reports a bare `raise` not inside a rescue clause, which re-raises the $! of a caller's (decision 364).
func bareRaiseOutside(n parser.Node, inRescue bool) bool {
	switch x := n.(type) {
	case nil:
		return false
	case *parser.RescueNode:
		inRescue = true
	case *parser.CallNode:
		if x.Name == "raise" && x.Receiver == nil && x.Arguments == nil && !inRescue {
			return true
		}
	}
	for _, ch := range n.CompactChildNodes() {
		if bareRaiseOutside(ch, inRescue) {
			return true
		}
	}
	return false
}

func (c *Compiler) gemBareRaise() bool {
	return c.bareRaise.get(func() bool {
		return slices.ContainsFunc(c.programCode(), func(f *File) bool {
			if !c.gemFile(f) {
				return bareRaiseOutside(f.Root, false)
			}
			return anyNode(f.Root, func(n parser.Node) bool {
				call, ok := n.(*parser.CallNode)
				return ok && call.Name == "raise" && call.Receiver == nil && call.Arguments == nil
			})
		})
	})
}
