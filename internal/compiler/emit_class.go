package compiler

import (
	"go/ast"
	"go/token"
	"iter"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// emitObjectType is the struct of Object.new (or BasicObject.new), with the frozen flag when some call may freeze one.
func (c *Compiler) emitObjectType(cls *Class, pad ast.Expr) {
	fields := []*ast.Field{field("_", pad)}
	flagged := c.objectFlagged(cls)
	if flagged {
		fields = append(fields, field(frozenField, ast.NewIdent("bool")))
	}
	c.decl(typeDecl(cls.Name, "", structOf(fields...)), true, "")
	if flagged {
		c.emitFlagOf(cls.Name)
	}
}

func (c *Compiler) emitFlagOf(recv string) {
	c.decl(c.funcOf("(self *"+recv+")", "_FrozenFlag", "", "", "*bool", retX(addr(selX(ast.NewIdent("self"), frozenField)))), true, "")
}

// emitGoFlag is a goFlagged class's _FrozenFlag, and its copy: a plain struct copy, when the class says no other way and
// its struct holds nothing that must not be copied. A lock can sit inside a helper type (ConditionVariable's rbCondVar), so
// a class with a dup of its own is left to it.
func (c *Compiler) emitGoFlag(cls *Class, recv string) {
	c.emitFlagOf(recv)
	if len(cls.Subclasses) > 0 || cls.lookup("_dup") != nil || cls.Methods["dup"] != nil || strings.Contains(cls.GoType, "sync.") || strings.Contains(cls.GoType, "atomic.") {
		return
	}
	dup := ast.NewIdent("dup")
	c.decl(c.funcOf("(self *"+recv+")", "_Dup", "", "", "any", define(xs(dup), &ast.StarExpr{X: ast.NewIdent("self")}), unfrozen(dup), retX(addr(dup))), false, "")
}

// emitCopyState emits what a core class's subclass copies of its own: the container's _Dup, a Range's or Regexp's frozen state.
func (c *Compiler) emitCopyState(cls *Class) {
	switch {
	case cls.copiesContainer():
		c.emitDup(cls)
	case cls.hashBase && strings.Contains(cls.Super.GoType, "rbLitFrozen"):
		c.emitLitFrozen(cls)
	case cls.holdsString():
		c.emitStrState(cls)
	}
}

func (c *Compiler) emitClassType(cls *Class) {
	switch {
	case cls.universal:
		if !cls.IsModule {
			pad := goExpr("byte") // not zero-size: Go may give every new zero-size value one address, and Object.new must be unique
			if c.weakRefs() {
				pad = &ast.StarExpr{X: ast.NewIdent("byte")} // a WeakRef's referent must not be tiny-allocated (weakRefs)
			}
			c.emitObjectType(cls, pad)
		}
	case cls.IsModule:
		c.emitModuleInterface(cls)
	case cls.GoType != "":
		tp := ""
		if len(cls.TypeParams) > 0 {
			tp = "[" + strings.Join(cls.TypeParams, ", ") + " comparable]"
		}
		goType := typeX(cls.GoType)
		if st, ok := goType.(*ast.StructType); ok && cls.hashBase && len(cls.IvarList) > 0 { // a container subclass's own ivars sit beside the embedded container
			fields := slices.Clone(st.Fields.List)
			for _, iv := range cls.IvarList {
				fields = append(fields, field(goFieldName(iv.Name), goExpr(c.goType(iv.Type))))
			}
			if cls.ivarBits {
				fields = append(fields, field(ivarSetField, ast.NewIdent("uint64")))
			}
			goType = structOf(fields...)
		}
		flagged := c.goFlagged(cls)
		if flagged {
			goType = structOf(append(slices.Clone(goType.(*ast.StructType).Fields.List), field(frozenField, ast.NewIdent("bool")))...)
		}
		c.decl(typeDecl(cls.Name, tp, goType), true, "")
		inst, instText, decl := goExpr(cls.Name), cls.Name, ""
		if tps := strings.Join(cls.TypeParams, ", "); tps != "" {
			inst, instText, decl = &ast.IndexExpr{X: goExpr(cls.Name), Index: goExpr(tps)}, cls.Name+"["+tps+"]", "["+tps+" comparable]"
		}
		if cls.hashBase && len(cls.IvarList) > 0 {
			c.decl(c.funcOf("(self *"+instText+")", "_"+cls.Name, "", "", "*"+instText, retX(ast.NewIdent("self"))), true, "")
		}
		if flagged {
			c.emitGoFlag(cls, instText)
		}
		c.emitCopyState(cls)
		if cls.markedContainer() { // what a `when H` asks: Go has no case for every H[V] (decision 606)
			c.decl(typeDecl(cls.anyName(), "", ifaceOf(c.ifaceMethod("_"+cls.anyName(), "", ""))), true, "")
			c.decl(c.funcOf("(*"+instText+")", "_"+cls.anyName(), "", "", ""), true, "")
		}
		if cls.hashBase {
			switch cls.Super.RubyName {
			case "Hash":
				c.decl(ctorOf(cls.ctorName(), decl, inst, superField(cls.Super), &ast.IndexListExpr{X: id("NewHash"), Indices: append(xs(id("any")), typesX(cls.TypeParams...)...)}), true, "")
			case "Array", "Set", "Queue":
				c.decl(ctorOf(cls.ctorName(), decl, inst, superField(cls.Super), goExpr(cls.Super.ctorName()+anyArgs(len(cls.Super.TypeParams)))), true, "")
			default:
				if sup := cls.Super; sup.hashBase && sup.mutable() && len(sup.TypeParams) == 0 && decl == "" { // Concurrent::Set < CRubySet < ::Set
					c.decl(ctorOf(cls.ctorName(), "", inst, superField(sup), ast.NewIdent(sup.ctorName())), true, "")
					break
				}
				// a value base starts zero; super in initialize sets it
				c.decl(ctorOf(cls.ctorName(), "", inst, "", nil), true, "")
			}
		}
	case cls.isTemplate(): // only its instances are Go structs (decision 308)
		c.decl(typeDecl(cls.anyName(), "", ifaceOf(c.ifaceMethod("_"+cls.anyName(), "", ""))), true, "")
	default:
		c.emitStructClass(cls)
	}
}

// publicEntries lists the entries that make up a class's Go interface:
// public, non-generic methods.
func (c *Compiler) publicEntries(cls *Class) iter.Seq2[int, entry] { // a sequence, not a slice: forwarders ask for every class's in each round
	return func(yield func(int, entry) bool) {
		i := 0
		for _, e := range cls.methodSet() {
			if staticPrivate(e.M) || e.M.generic() || e.M.Name == "initialize" || cls.family && cls.containerOwned(e.Owner) { // the container's run on the container
				continue
			}
			if !yield(i, e) {
				return
			}
			i++
		}
	}
}

// userTypeLine maps a user class's struct or module's constraint to its `class`/`module` line, so a Go error in it points at Ruby and `rugaroo web` can tell the type, and what it names, from the prelude's.
func (c *Compiler) userTypeLine(cls *Class) {
	if cls.File != nil && !cls.File.isPrelude() && cls.metaOf == nil {
		c.lineDirective(cls.File, cls.Line)
	}
}

func (c *Compiler) emitModuleInterface(mod *Class) {
	tps := ""
	if len(mod.TypeParams) > 0 {
		tps = ", " + strings.Join(mod.TypeParams, ", ") + " comparable"
	}
	c.userTypeLine(mod)
	if len(mod.IvarList) > 0 { // its state, a field of each includer (decision 147)
		var fields []*ast.Field
		for _, iv := range mod.IvarList {
			fields = append(fields, field(goFieldName(iv.Name), goExpr(c.goType(iv.Type))))
		}
		if mod.ivarBits {
			fields = append(fields, field(ivarSetField, ast.NewIdent("uint64")))
		}
		c.decl(typeDecl(ivarsType(mod), "", structOf(fields...)), false, "")
	}
	var ms []*ast.Field
	if len(mod.IvarList) > 0 {
		ms = append(ms, c.ifaceMethod("_"+mod.Name, "", "*"+ivarsType(mod)))
	}
	for _, im := range ivarModules(mod) { // its included modules' state too (Obligation writes Dereferenceable's @value)
		if im != mod {
			ms = append(ms, c.ifaceMethod("_"+im.Name, "", "*"+ivarsType(im)))
		}
	}
	for _, p := range c.coIncluded(mod) { // a sibling module that holds an ivar this one uses (decision 497)
		if len(p.IvarList) > 0 && !slices.Contains(ivarModules(mod), p) && c.usesIvarOf(mod, p) {
			ms = append(ms, c.ifaceMethod("_"+p.Name, "", "*"+ivarsType(p)))
		}
	}
	// Constraint = what the module's bodies call on self (docs/design.md).
	called := c.selfCalls(mod)
	for _, e := range c.publicEntries(mod) {
		if !called[e.M.Name] || !c.renderingConstraint && c.dispatchable(e.Owner, e.M) {
			continue // a dispatched name is called through rbSend_, not the constraint (dispatch.go)
		}
		env := composeEnv(e.Env, nil)
		env["Self"] = TVar{Name: "Self"}
		ps, ret := c.sig(e.M, env)
		ms = append(ms, c.ifaceMethod(e.M.GoName, ps, ret))
	}
	ms = append(ms, c.bridgeSigs(mod, TVar{Name: "Self"})...)
	// self is some includer, whose to_s/inspect/... may override Object's
	if mod.lookup("method_missing") == nil {
		for _, e := range c.publicEntries(c.classes["Object"]) {
			if called[e.M.Name] && mod.lookup(e.M.Name) == nil && c.topDefs[e.M.Name] == nil && !c.dispatchable(e.Owner, e.M) {
				ps, ret := c.sig(e.M, map[string]Type{"Self": TVar{Name: "Self"}})
				ms = append(ms, c.ifaceMethod(e.M.GoName, ps, ret))
			}
		}
	}
	if called["class"] {
		ms = append(ms, c.ifaceMethod("_ClassObj", "", c.goType(TClass{C: c.classes["Class"]})))
	}
	c.decl(typeDecl(mod.selfName(), "[Self any"+tps+"]", ifaceOf(ms...)), false, "")
}

// bridgeName is the includer method a module method's `super` calls.
func bridgeName(m *Method) string { return "_Super_" + m.Owner.Name + "_" + m.GoName }

// superBridges lists, as seen from cls, the module methods in its
// ancestors (itself, for a module) whose `super` target differs per
// includer. The module's constraint requires a bridge for each, and every
// concrete includer implements it by calling whatever follows the module
// method in its own ancestors.
func (c *Compiler) superBridges(cls *Class) []entry {
	var out []entry
	seen := map[*Method]bool{}
	for _, anc := range append([]*Class{cls}, cls.allAncestors()...) {
		if !anc.IsModule {
			continue
		}
		for _, m := range anc.MethodList {
			if !m.superBridge || seen[m] {
				continue
			}
			seen[m] = true
			for _, e := range cls.defsOf(m.Name) {
				if e.M == m {
					out = append(out, e)
					break
				}
			}
		}
	}
	return out
}

// bridgeSigs lists cls's super bridges for its interface.
func (c *Compiler) bridgeSigs(cls *Class, self Type) []*ast.Field {
	bridges := c.superBridges(cls)
	out := make([]*ast.Field, 0, len(bridges))
	for _, e := range bridges {
		env := composeEnv(e.Env, nil)
		env["Self"] = self
		if self == nil {
			env["Self"] = c.selfTypeFor(e, cls)
		}
		ps, ret := c.sig(c.bridgeShape(e.M), env)
		out = append(out, c.ifaceMethod(bridgeName(e.M), ps, ret))
	}
	return out
}

// emitBridges implements cls's super bridges: each calls the definition
// after the module method in cls's ancestors, or fails as MRI does.
func (c *Compiler) emitBridges(cls *Class, recv string) {
	for _, e := range c.superBridges(cls) {
		m := e.M
		env := composeEnv(e.Env, nil)
		env["Self"] = c.selfTypeFor(e, cls)
		shape := c.bridgeShape(m)
		ps, ret := c.sig(shape, env)
		defs := cls.defsOf(m.Name)
		i := slices.IndexFunc(defs, func(d entry) bool { return d.M == m })
		var body []ast.Stmt
		switch {
		case i+1 < len(defs):
			t := defs[i+1]
			if c.isDirectMethod(t.M) && (!cls.hashBase || t.Owner != cls.embedder().Super || shape != m) {
				c.errorf(m.File, m.Node, "super into a primitive class method is not supported")
			}
			if shape != m || c.convertsBridge(cls, m, t, env) {
				c.funcTight(c.funcHead("(self "+recv+")", bridgeName(m), "", ps, ret), c.shapedBridge(cls, shape, t, env))
				continue
			}
			call := argsCall(goCall(freeFuncName(t.M), c.forwardTypeArgs(t, cls), ast.NewIdent("self")), c.argNames(m))
			if c.isDirectMethod(t.M) { // the core class's own Go method, on the value the object embeds
				call = argsCall(methodCall(embeddedSuper(cls, ast.NewIdent("self")), t.M.GoName), c.argNames(m))
				if len(call.Args) == len(m.Params) && len(m.Params) == len(t.M.Params) {
					for i, p := range t.M.Params { // the override's parameter may be untyped
						if to := c.goType(subst(p.Type, env)); isAny(m.Params[i].Type) && to != "any" {
							call.Args[i] = goCall("rbAs", "["+to+"]", call.Args[i], strLit(p.Type.String()))
						}
					}
				}
			}
			body = []ast.Stmt{&ast.ExprStmt{X: call}}
			if b, ok := c.restBridge(cls, m, t, ret); ok {
				body = b
			} else if b, ok := c.reshapedBridge(cls, m, t, ret); ok {
				body = b
			} else if _, tret := c.sig(t.M, c.forwarderEnv(cls, t)); ret != "" && tret == "" { // a void parent under a valued override's bridge: nil
				body = append(body, ret0(ret))
			} else if ret != "" && tret != ret && m.Ret != nil {
				// the parent answers another Go type than the override (`[:b, super]` over a Symbol `foo`, ruby/spec's
				// AliasWithSuper): converted, raising where they differ, not a go build failure (decision 416)
				body = []ast.Stmt{retX(rbAsCall(ret, goCall("any", "", call), m.Ret.String()))}
			} else if ret != "" {
				body = []ast.Stmt{retX(call)}
			}
		case m.Name == "initialize": // BasicObject's does nothing
		case hookNames[m.Name], m.Name == "initialize_dup", m.Name == "initialize_clone":
			// Class's, Module's and Object's hooks do nothing (decision 232): a mixed-in `inherited` (decision 241) or
			// `initialize_dup` (Homebrew's Downloadable, decision 290) calling super
			if ret != "" {
				body = []ast.Stmt{ret0(ret)}
			}
		case m.Name == "const_missing" && len(m.Params) == 1: // Module#const_missing: MRI's NameError (bindata's factories chain to it)
			msg := &ast.BinaryExpr{X: strLit("uninitialized constant "), Op: token.ADD, Y: goCall("string", "", goCall("rbToS", "", ast.NewIdent(strings.Split(c.argNames(m), ", ")[0])))}
			body = []ast.Stmt{panicX(goCall("NewNameError", "", goCall("Ref", "", goCall("String", "", msg))))}
		default:
			msg := &ast.BinaryExpr{X: strLit("super: no superclass method '" + m.Name + "' for "), Op: token.ADD, Y: goCall("rbDescribe", "", ast.NewIdent("self"))}
			body = []ast.Stmt{panicX(goCall("NewNoMethodError", "", goCall("Ref", "", goCall("String", "", msg))))}
		}
		c.declTight(c.funcOf("(self "+recv+")", bridgeName(m), "", ps, ret, body...), true)
	}
}

// bridgeShape is the method whose signature m's super bridge has: m itself, or, when every super in m passes the same
// count of plain positionals and fewer than m takes (`def initialize(msg, code) = super(msg)`), a copy taking just
// those, untyped: they need not be m's leading parameters, and what they must be differs per includer.
func (c *Compiler) bridgeShape(m *Method) *Method {
	count := -1
	other := walkNode(m.Node.Body, func(x parser.Node) (bool, bool) {
		switch x := x.(type) {
		case *parser.ForwardingSuperNode: // passes m's own parameters
			return true, false
		case *parser.SuperNode:
			var args []parser.Node
			if x.Arguments != nil {
				args = x.Arguments.Arguments
			}
			plain := !slices.ContainsFunc(args, func(a parser.Node) bool {
				switch a.(type) {
				case *parser.SplatNode, *parser.KeywordHashNode, *parser.ForwardingArgumentsNode:
					return true
				}
				return false
			})
			if !plain || x.Block != nil || count >= 0 && count != len(args) {
				return true, false
			}
			count = len(args)
		case *parser.DefNode:
			return false, false
		}
		return false, true
	})
	if other || count < 0 || count >= len(m.Params) {
		return m
	}
	shape := *m
	shape.calleeDefaults = false
	shape.Params = make([]Param, count)
	for i := range shape.Params {
		shape.Params[i] = Param{Name: "arg" + strconv.Itoa(i), Type: TAny{}}
	}
	return &shape
}

// convertsBridge reports a gem method's bridge whose arguments the next method takes in another number or type, or that
// carries a block.
func (c *Compiler) convertsBridge(cls *Class, m *Method, t entry, env map[string]Type) bool {
	if !c.gemFile(m.File) || c.isDirectMethod(t.M) || !plainParams(m) {
		return false
	}
	if m.Block != nil {
		return true
	}
	if m.Name != "initialize" {
		return false
	}
	if t.M.Block != nil {
		return true
	}
	tenv := c.forwarderEnv(cls, t)
	return len(m.Params) != len(t.M.Params) || !plainParams(t.M) ||
		slices.ContainsFunc(t.M.Params, func(p Param) bool {
			i := slices.IndexFunc(t.M.Params, func(q Param) bool { return q.Name == p.Name })
			return c.goType(subst(m.Params[i].Type, env)) != c.goType(subst(p.Type, tenv))
		})
}

// shapedBridge is the body of a bridge with bridgeShape's own signature: a call of t with the arguments super passed,
// t's defaults filled as at any call, or MRI's ArgumentError when t does not take that many.
func (c *Compiler) shapedBridge(cls *Class, shape *Method, t entry, own map[string]Type) methodBody {
	f := c.bodyFctx(shape.File, cls, shape.Scope)
	n := len(shape.Params)
	if req, maxArgs := arity(t.M); n < req || maxArgs >= 0 && n > maxArgs {
		return f.arityMiss(intLit(strconv.Itoa(n)), req, maxArgs)
	}
	args := make([]parser.Node, n)
	for i := range args {
		args[i] = &exprNode{Node: shape.Node, e: expr{x: ast.NewIdent(goParamName(shape.Params, i)), typ: subst(shape.Params[i].Type, own)}}
	}
	env := c.forwarderEnv(cls, t)
	codes, restIdx := f.genArgs(shape.Node, t.M, env, args, nil)
	if t.M.Block != nil { // super passes the method's own, when it has one
		if restIdx < 0 {
			restIdx = len(codes)
		}
		blk := ast.Expr(ast.NewIdent("nil"))
		if shape.Block != nil {
			if !anyRestBlock(t.M.Block) || t.M.Iterator {
				c.errorf(shape.File, shape.Node, "super passes this method's block to %s#%s, which types its own", t.Owner.RubyName, t.M.Name)
			}
			blk = ast.NewIdent("blk")
		}
		codes = slices.Insert(codes, restIdx, blk)
	}
	res := expr{x: freeCall(freeFuncName(t.M), c.forwardTypeArgs(t, cls), ast.NewIdent("self"), codes), typ: subst(t.M.Ret, env)}
	ret := subst(shape.Ret, env)
	switch {
	case isVoid(ret):
		f.exprStmt(nodeOf(res))
	case isVoid(res.typ): // a void parent under a valued override's bridge: nil
		f.exprStmt(nodeOf(res))
		f.returnStmt(goZero(c.goType(ret)))
	case c.goType(res.typ) == c.goType(ret):
		f.returnStmt(nodeOf(res))
	default:
		f.returnStmt(rbAsCall(c.goType(ret), goCall("any", "", nodeOf(res)), ret.String()))
	}
	return bodyOf(f)
}

// restBridge is a gem override `def m(*)` whose zsuper reaches a parent taking fixed positionals (rubocop's
// Ext::RegexpNode#assign_properties(*) over Parser::AST::Node#assign_properties(properties)): the rest spreads into
// them, its count checked as MRI's ArgumentError.
func (c *Compiler) restBridge(cls *Class, m *Method, t entry, ret string) ([]ast.Stmt, bool) {
	if !c.gemFile(m.File) || len(m.Params) != 1 || !m.Params[0].Rest || m.Block != nil || t.M.Block != nil || t.M.calleeDefaults || t.M.kwMask() {
		return nil, false
	}
	tenv := c.forwarderEnv(cls, t)
	var args []ast.Expr
	for i, p := range t.M.Params {
		if p.Rest || p.KwRest || p.Keyword || p.Post || p.Default != nil {
			return nil, false
		}
		gt := c.goType(subst(p.Type, tenv))
		var a ast.Expr = &ast.IndexExpr{X: ast.NewIdent("rest_"), Index: intLit(strconv.Itoa(i))}
		if gt != "any" {
			a = rbAsCall(gt, a, subst(p.Type, tenv).String())
		}
		args = append(args, a)
	}
	n := len(t.M.Params)
	arity := exprS(arityCheck(goCall("len", "", ast.NewIdent("rest_")), n, n))
	call := freeCall(freeFuncName(t.M), c.forwardTypeArgs(t, cls), ast.NewIdent("self"), args)
	_, tret := c.sig(t.M, tenv)
	switch ret {
	case "":
		return []ast.Stmt{arity, &ast.ExprStmt{X: call}}, true
	case tret:
		return []ast.Stmt{arity, retX(call)}, true
	}
	if tret == "" {
		return []ast.Stmt{arity, &ast.ExprStmt{X: call}, ret0(ret)}, true
	}
	return []ast.Stmt{arity, retX(rbAsCall(ret, goCall("any", "", call), m.Ret.String()))}, true
}

// reshapedBridge is a gem override's super into a parent of another shape (Homebrew's
// ObserverPathnameExtension#mkpath, no parameters and no value, over Pathname#mkpath(mode: nil) -> self): the parent's
// missing optional parameters get their zero values, and a parent value the override's type cannot hold is dropped.
// ponytail: super's value is the bridge type's zero then; type the bridge by the parent's return when a gem reads it.
func (c *Compiler) reshapedBridge(cls *Class, m *Method, t entry, ret string) ([]ast.Stmt, bool) {
	if !c.gemFile(m.File) || len(m.Params) >= len(t.M.Params) || t.M.calleeDefaults || t.M.kwMask() || m.Block != nil || t.M.Block != nil {
		return nil, false
	}
	args := argLeaves(c.argNames(m))
	tenv := c.forwarderEnv(cls, t)
	for _, p := range t.M.Params[len(m.Params):] {
		if p.Rest || p.KwRest || p.Default == nil && !p.Keyword {
			return nil, false
		}
		args = append(args, goZero(c.goType(subst(p.Type, tenv))))
	}
	call := freeCall(freeFuncName(t.M), c.forwardTypeArgs(t, cls), ast.NewIdent("self"), args)
	_, tret := c.sig(t.M, tenv)
	switch ret {
	case "":
		return []ast.Stmt{&ast.ExprStmt{X: call}}, true
	case tret:
		return []ast.Stmt{retX(call)}, true
	}
	return []ast.Stmt{&ast.ExprStmt{X: call}, ret0(ret)}, true
}

// hookNames are Class's and Module's callbacks, whose own definitions do nothing (decision 232).
var hookNames = map[string]bool{"inherited": true, "included": true, "extended": true, "prepended": true, "method_added": true}

var goSelfCall = regexp.MustCompile(`\bself\.([A-Za-z_]\w*)\(`)

// selfCalls lists the method names a module's bodies invoke on self,
// including `self.X(` inside %x{} leaves.
func (c *Compiler) selfCalls(mod *Class) map[string]bool {
	if mod.selfCallCache != nil {
		return mod.selfCallCache
	}
	out := map[string]bool{}
	byGo := map[string]string{}
	for _, e := range mod.methodSet() {
		byGo[e.M.GoName] = e.M.Name
	}
	var walk func(n parser.Node)
	walk = func(n parser.Node) {
		if n == nil {
			return
		}
		switch n := n.(type) {
		case *parser.CallNode:
			if n.Receiver == nil {
				out[n.Name] = true
			} else if _, ok := n.Receiver.(*parser.SelfNode); ok {
				out[n.Name] = true
			} else if n.Name == "class" {
				out[n.Name] = true // the receiver may be a copy of self
			}
		case *parser.XStringNode:
			for _, m := range goSelfCall.FindAllStringSubmatch(n.Unescaped.Value, -1) {
				if rb, ok := byGo[m[1]]; ok {
					out[rb] = true
				}
			}
		case *parser.InterpolatedStringNode:
			// interpolation calls to_s on every part
			out["to_s"] = true
		}
		for _, ch := range n.CompactChildNodes() {
			walk(ch)
		}
	}
	core := mod.File != nil && mod.File.isPrelude()
	var gem []*Method
	for _, m := range mod.MethodList {
		if m.Node == nil {
			continue
		}
		if core && c.gemFile(m.File) {
			gem = append(gem, m)
			continue
		}
		walk(m.Node.Body)
		if m.Node.Parameters != nil {
			walk(m.Node.Parameters) // defaults run in the callee
		}
	}
	for _, inc := range mod.Includes {
		for k := range c.selfCalls(inc.Mod) {
			out[k] = true
		}
	}
	// A gem's method added to a core module (`module Enumerable; def exclude?(x) = !include?(x)`) calls self
	// dynamically: the core includers (Range, Hash) are Go types whose include? Enumerable's slot can't adapt to.
	own := out
	out = map[string]bool{}
	for _, m := range gem {
		walk(m.Node.Body)
	}
	mod.gemSelfCalls = map[string]bool{}
	for k := range out {
		if !own[k] {
			mod.gemSelfCalls[k] = true
		}
	}
	mod.selfCallCache = own
	return own
}

func (c *Compiler) emitStructClass(cls *Class) {
	if len(cls.Subclasses) > 0 && !cls.universal {
		c.decl(aliasDecl(superField(cls), ast.NewIdent(cls.Name)), true, "")
	}
	c.userTypeLine(cls)
	var fields []*ast.Field
	if cls.byValue { // its fields only: an embedded Data's byte, a frozen flag or a WeakRef pointer is a fifth field Go would not keep in registers (decision 441)
		fields = c.ivarFields(cls)
	} else {
		fields = c.rootFields(cls)
	}
	if cls.isPerRun {
		fields = append(fields, field("rbCls_", goExpr("*"+cls.meta.Name))) // the class object whose new made it (decision 259)
	}
	if cls.ivarBits {
		fields = append(fields, field(ivarSetField, ast.NewIdent("uint64")))
	}
	for _, mod := range ownIvarModules(cls) {
		fields = append(fields, field(ivarsField(mod), ast.NewIdent(ivarsType(mod))))
	}
	note := ""
	if cls.template != nil {
		note = "// " + TClass{C: cls}.String()
	}
	c.decl(typeDecl(cls.Name, "", structOf(fields...)), false, note)
	var ms []*ast.Field
	for _, k := range cls.structChain() {
		ms = append(ms, c.ifaceMethod("_"+k.Name, "", "*"+k.Name))
	}
	for _, mod := range ivarModules(cls) {
		ms = append(ms, c.ifaceMethod("_"+mod.Name, "", "*"+ivarsType(mod)))
	}
	ms = append(ms, c.entrySigs(cls)...)
	ms = append(ms, c.bridgeSigs(cls, nil)...)
	if c.includerCalls(cls, "class") { // forwardTypeArgs binds Self to this interface, so it needs the module's self.class hook
		ms = append(ms, c.ifaceMethod("_ClassObj", "", c.goType(TClass{C: c.classes["Class"]})))
	}
	if cls.meta != nil || cls.metaOf != nil { // a metaclass inherits _ClassOf from Class/Module; listing it lets a singleton(C) value pass where Class or Module is expected
		ms = append(ms, c.ifaceMethod("_ClassOf", "", c.goType(TClass{C: cls.root().meta})))
	}
	isModule := cls.isSubclassOf(c.classes["Module"])
	if isModule {
		ms = append(ms, c.ifaceMethod("_Desc", "", "*rbClassDesc"))
	}
	c.decl(typeDecl(cls.ifaceName(), "", ifaceOf(ms...)), false, "")
	c.emitSelfAccessor(cls)
	if ec := c.errnoClass(cls); ec != nil && ec != cls { // rbErrnoOf knows the core's classes alone
		c.decl(c.funcOf("(*"+cls.Name+")", "rbErrnoClass", "", "", "any", retX(callOf(&ast.ParenExpr{X: &ast.StarExpr{X: goExpr(ec.Name)}}, leaf("nil")))), true, "")
	}
	if t := cls.template; t != nil { // the family marker an untyped is_a?/case/rescue asserts (decision 308)
		c.decl(c.funcOf("(*"+cls.Name+")", "_"+t.anyName(), "", "", ""), true, "")
	}
	self := ast.NewIdent("self")
	for _, mod := range ownIvarModules(cls) {
		c.decl(c.funcOf("(self *"+cls.Name+")", "_"+mod.Name, "", "", "*"+ivarsType(mod), retX(&ast.UnaryExpr{Op: token.AND, X: selX(self, ivarsField(mod))})), true, "")
	}
	if c.carriesFrozen(cls) {
		c.decl(c.funcOf("(self *"+cls.Name+")", "_FrozenFlag", "", "", "*bool", retX(addr(selX(self, frozenField)))), true, "")
	}
	switch {
	case cls.isPerRun:
		k := selX(self, "rbCls_")
		c.decl(c.funcOf("(self *"+cls.Name+")", "_ClassOf", "", "", c.goType(TClass{C: cls.root().meta}),
			ifThen(nil, &ast.BinaryExpr{X: k, Op: token.NEQ, Y: ast.NewIdent("nil")}, retX(k)), retX(ast.NewIdent(classVar(cls)))), false, "")
	case cls.meta != nil:
		c.decl(c.funcOf("(self "+c.recvType(cls)+")", "_ClassOf", "", "", c.goType(TClass{C: cls.root().meta}), retX(ast.NewIdent(classVar(cls)))), true, "")
	}
	if isModule {
		c.emitConstTable(cls)
	}
	if cls.metaOf != nil {
		// a metaclass has exactly one instance: the class object
		// a named value, so a descriptor's `&X_classObj` is static data: Go copies a pointer variable's value into
		// another initializer only before the first package-level call (cmd/compile's staticcopy, go.dev/issue/51913)
		c.decl(varDeclOf(classVar(cls.metaOf)+"Obj", ast.NewIdent(cls.Name), nil), true, "")
		c.decl(varDeclOf(classVar(cls.metaOf), nil, &ast.UnaryExpr{Op: token.AND, X: ast.NewIdent(classVar(cls.metaOf) + "Obj")}), true, "")
		if len(ownIvarModules(cls)) > 0 || len(cls.IvarList) > 0 { // class-level ivars by name: an `inherited`'s `child.instance_eval { @env = ... }` on an untyped child (decisions 241, 259)
			c.emitIvarList(cls)
		}
		return
	}
	c.emitIvarList(cls)
	if !cls.family { // no container has one: a Ractor's copy is made by its elements
		c.emitCopy(cls)
	}
	c.emitDup(cls)
	c.emitClone(cls)
	if cls.holdsString() {
		c.emitStrState(cls)
	}
	c.emitCtor(cls)
}

// rootFields are a pointer class's own ivars and what its root carries for the whole program.
func (c *Compiler) rootFields(cls *Class) []*ast.Field {
	var out []*ast.Field
	switch {
	case cls.family && cls.embedder() == cls:
		out = append(out, field("", goExpr(embeddedType(cls.Super))))
	case cls.Super != nil && !cls.Super.universal:
		out = append(out, field("", ast.NewIdent(superField(cls.Super))))
	case c.carriesFrozen(cls):
		out = append(out, field(frozenField, ast.NewIdent("bool"))) // Kernel#freeze's flag, on the root: every subclass embeds it (decision 221)
	case len(cls.IvarList) == 0: // zero-size allocations may share an address, merging distinct instances' identity
		out = append(out, field("_", ast.NewIdent("byte")))
	}
	out = append(out, c.ivarFields(cls)...)
	if (cls.Super == nil || cls.Super.universal) && c.weakRefs() {
		out = append(out, field("_", goExpr("*byte"))) // a WeakRef's referent must not be tiny-allocated (weakRefs); subclasses embed this root
	}
	return out
}

func (c *Compiler) ivarFields(cls *Class) []*ast.Field {
	var out []*ast.Field
	for _, iv := range cls.IvarList {
		out = append(out, field(goFieldName(iv.Name), goExpr(c.goType(iv.Type))))
		if c.strCached(iv) {
			out = append(out, field(strCacheField(iv), selX(ast.NewIdent("unsafe"), "Pointer"))) // its length scan, per String it holds (decision 454)
		}
	}
	return out
}

// emitSelfAccessor writes _C(), which every struct constraint has.
func (c *Compiler) emitSelfAccessor(cls *Class) {
	self := ast.NewIdent("self")
	if !cls.byValue {
		c.decl(c.funcOf("(self *"+cls.Name+")", "_"+cls.Name, "", "", "*"+cls.Name, retX(self)), true, "")
		return
	}
	c.decl(c.funcOf("(self "+cls.Name+")", "_"+cls.Name, "", "", "*"+cls.Name, retX(&ast.UnaryExpr{Op: token.AND, X: self})), true, "") // a copy's address: reads only, initialize writes the fields themselves (ivarPath)
	for _, k := range cls.structChain()[1:] {                                                                                           // Data's marker, which the dropped embed carried
		c.decl(c.funcOf("("+cls.Name+")", "_"+k.Name, "", "", "*"+k.Name, retX(goCall("new", "", ast.NewIdent(k.Name)))), true, "")
	}
}

// emitCtor writes cls's NewX, and NewXIn for a per-run Class.new class (decision 259).
func (c *Compiler) emitCtor(cls *Class) {
	blankIn := retX(&ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: ast.NewIdent(cls.Name), Elts: []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent("rbCls_"), Value: ast.NewIdent("k")}}}})
	if cls.isRunClass {
		c.decl(c.funcOf("", "New"+cls.Name+"Blank", "", "k *"+cls.meta.Name, "*"+cls.Name, append(c.runReady(cls), blankIn)...), true, "")
	}
	if cls.File != nil && !cls.File.isPrelude() && cls.Line > 0 {
		c.lineDirective(cls.File, cls.Line) // a Go error here names the class, not a line counted on from the last directive
	}
	init := cls.lookup("initialize")
	if cls.family && init != nil && cls.containerOwned(init.Owner) {
		init = nil // the literal builds the empty container
	}
	if init != nil {
		env := composeEnv(init.Env, nil)
		env["Self"] = TClass{C: cls}
		ps, _ := c.sig(init.M, env)
		c.labels[cls.ctorName()] = "Class#new"
		self := ast.NewIdent("self")
		targ := ""
		if c.needsIfaceSelf(cls, init.Owner) {
			targ = "[" + ifaceSelf(cls, init) + "]"
		}
		initCall := func(recv ast.Expr) ast.Stmt {
			return &ast.ExprStmt{X: argsCall(goCall(freeFuncName(init.M), targ, recv), c.argNames(init.M))}
		}
		if cls.byValue {
			c.decl(c.funcOf("", cls.ctorName(), "", ps, cls.Name, &ast.DeclStmt{Decl: varDeclOf("self", ast.NewIdent(cls.Name), nil)}, initCall(&ast.UnaryExpr{Op: token.AND, X: self}), retX(self)), false, "")
			return
		}
		newSelf := func(elts ...ast.Expr) ast.Stmt {
			return &ast.AssignStmt{Lhs: []ast.Expr{self}, Tok: token.DEFINE, Rhs: []ast.Expr{&ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: ast.NewIdent(cls.Name), Elts: append(c.emptyContainer(cls), elts...)}}}}
		}
		c.decl(c.funcOf("", cls.ctorName(), "", ps, "*"+cls.Name, newSelf(), initCall(self), retX(self)), false, "")
		if cls.isPerRun { // its class object's new: initialize already sees self.class (decision 259)
			c.decl(c.funcOf("", "New"+cls.Name+"In", "", "k *"+cls.meta.Name+", "+ps, "*"+cls.Name, append(c.runReady(cls), newSelf(&ast.KeyValueExpr{Key: ast.NewIdent("rbCls_"), Value: ast.NewIdent("k")}), initCall(self), retX(self))...), false, "")
		}
	} else {
		if cls.byValue {
			c.decl(c.funcOf("", cls.ctorName(), "", "", cls.Name, retX(&ast.CompositeLit{Type: ast.NewIdent(cls.Name)})), true, "")
			return
		}
		if cls.family {
			c.decl(c.funcOf("", cls.ctorName(), "", "", "*"+cls.Name, retX(&ast.UnaryExpr{Op: token.AND, X: &ast.CompositeLit{Type: ast.NewIdent(cls.Name), Elts: c.emptyContainer(cls)}})), true, "")
			return
		}
		c.decl(ctorOf(cls.ctorName(), "", goExpr(cls.Name), "", nil), true, "")
		if cls.isPerRun {
			c.decl(c.funcOf("", "New"+cls.Name+"In", "", "k *"+cls.meta.Name, "*"+cls.Name, append(c.runReady(cls), blankIn)...), true, "")
		}
	}
}

// familySigs are the container's methods a module's Self constraint may ask a family class for: every object has them,
// and the embedded container's Go methods answer.
func (c *Compiler) familySigs(cls *Class) []*ast.Field {
	var out []*ast.Field
	if !cls.family {
		return nil
	}
	for _, m := range [][3]string{{"to_s", "", "String"}, {"inspect", "", "String"}, {"==", "other any", "Boolean"}} {
		if e := cls.lookup(m[0]); e != nil && cls.containerOwned(e.Owner) {
			out = append(out, c.ifaceMethod(e.M.GoName, m[1], m[2]))
		}
	}
	return out
}

// entrySigs are cls's interface methods for its public methods, but those dispatched by type switch.
func (c *Compiler) entrySigs(cls *Class) []*ast.Field {
	out := c.familySigs(cls)
	for _, e := range c.publicEntries(cls) {
		if cls.metaOf != nil && e.M.Name == "new" {
			// Subclasses may take different initialize arguments, so `new`
			// is not part of the shared class-object interface; calls
			// through `singleton(C)` assert for it instead.
			continue
		}
		if c.dispatchableAll(cls, e.M.Name) {
			continue // dispatched by type switch, not through this interface (dispatch.go)
		}
		env := composeEnv(e.Env, nil)
		env["Self"] = c.selfTypeFor(e, cls)
		ps, ret := c.sig(e.M, env)
		out = append(out, c.ifaceMethod(e.M.GoName, ps, ret))
		if e.M.seqAdapter || e.M.seqRest {
			name, ps, ret := c.seqAdapterSig(e.M, env)
			out = append(out, c.ifaceMethod(name, ps, ret))
		}
		for _, s := range shadowedIn(cls, e.M) {
			ps, ret := c.sig(s.e.M, c.slotEnv(s))
			out = append(out, c.ifaceMethod(s.e.M.GoName, ps, ret))
		}
		if e.M.GoName == "cmpNil" && len(e.M.Params) == 1 && (c.gemFile(e.M.File) || c.comparableBelow(cls)) { // emitCmpAdapter's Comparable slot; a user class only where it or a subclass has Comparable
			out = append(out, c.ifaceMethod("Op_cmp", c.goType(c.cmpIncluder(cls)), "Integer"))
		}
	}
	return out
}

// superField names the field a subclass embeds cls through: an alias, since
// an embedded field takes its type's name and a method of that Go name
// (`Calc#calc`) would clash with it. Lowercase with a trailing `_`, it is
// neither a method nor an ivar name (goLocalName).
func superField(cls *Class) string { return "super_" + cls.Name + "_" }

// embeddedType is the Go type a family's topmost class embeds its container base as: every type parameter untyped.
func embeddedType(base *Class) string {
	if base.RubyName == "Hash" {
		return superField(base) + "[any]" // the alias fixes K
	}
	return superField(base) + anyArgs(len(base.TypeParams))
}

// superPath selects ancestor k's struct inside cls's.
func superPath(cls, k *Class) string {
	var fields []string
	for cls != k {
		cls = cls.Super
		fields = append(fields, superField(cls))
	}
	return strings.Join(fields, ".")
}

// emptyContainer is the fields of a new cls that build a family's empty container: a zero Hash has no table.
func (c *Compiler) emptyContainer(cls *Class) []ast.Expr {
	if !cls.family || cls.valueFamily() {
		return nil
	}
	return []ast.Expr{&ast.KeyValueExpr{Key: ast.NewIdent(superField(cls.Super)), Value: containerLit(cls, func(top *Class) ast.Expr {
		return &ast.StarExpr{X: callOf(goExpr(top.Super.ctorName() + anyArgs(len(top.Super.TypeParams))))}
	}, func(*Class) []ast.Expr { return nil })}}
}

// containerLit is what a family class's embedded field holds: container's value for the topmost class, else its parent's
// struct with the same below it and the parent's own fields.
func containerLit(cls *Class, container func(top *Class) ast.Expr, fields func(*Class) []ast.Expr) ast.Expr {
	if cls.embedder() == cls {
		return container(cls)
	}
	below := &ast.KeyValueExpr{Key: ast.NewIdent(superField(cls.Super.Super)), Value: containerLit(cls.Super, container, fields)}
	return &ast.CompositeLit{Type: ast.NewIdent(cls.Super.Name), Elts: append([]ast.Expr{below}, fields(cls.Super)...)}
}

// weakRefs reports whether the program loads WeakRef. Go's allocator batches pointer-free objects of 16 bytes or
// less into one slot, and a weak pointer into such a slot "may never become nil" while a neighbour lives (package
// weak), so a WeakRef to a small object stayed alive by luck of placement: example 80's Session(8), a lone Integer
// ivar, did once a Hash change moved its neighbour (decision 351). A pointer field makes every struct class a
// scanned object, which is never batched; it costs 8 bytes an object, only in programs that require weakref.
func (c *Compiler) weakRefs() bool { return c.loaded["prelude/weakref.rb"] }
