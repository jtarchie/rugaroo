package compiler

import (
	"go/ast"
	"go/token"
	"strings"

	"github.com/rugaroo-ruby/go-ruby-prism/parser"
)

// A block return through a flag the yielding twin checks costs a Go return, not a panic (decision 541).

// blockRetSuffix names the twin; `_` and a lower-case word is never a camel-cased Ruby name (naming.go).
const blockRetSuffix = "_blkRet"

// flagRet is the call whose literal block returns through the flag.
type flagRet struct {
	depth  int    // f.closures inside the block
	stop   string // the flag
	val    string // the returned value, when the method has one
	used   bool   // a return took the flag
	hasVal bool   // a return stored a value
}

// flagCall: only a statement outside any block, and outside break's recover wrapper, can return right after its call.
func (f *fctx) flagCall(n parser.Node, m *Method, block parser.Node) bool {
	b, ok := block.(*parser.BlockNode)
	return ok && n != nil && f.stmtCall == n && f.closures == 0 && f.userBlockReturn() && b.Body != nil && directReturn(b.Body) && !blockBreaks(b.Body) && f.c.flagCallee(m)
}

// directReturn reports a `return` in a block body outside any block, lambda or def nested in it.
func directReturn(n parser.Node) bool {
	return walkNode(n, func(x parser.Node) (bool, bool) {
		switch x.(type) {
		case *parser.ReturnNode:
			return true, false
		case *parser.BlockNode, *parser.LambdaNode, *parser.DefNode, *parser.ClassNode, *parser.ModuleNode, *parser.SingletonClassNode:
			return false, false
		}
		return false, true
	})
}

// flagCallee: only a statically bound def whose yields are statements outside blocks can return right after one.
func (c *Compiler) flagCallee(m *Method) bool {
	if m.flagOK == 0 {
		m.flagOK = -1
		if m.Owner == nil && m.Kind == kindDef && m.Node != nil && !m.Iterator && m.Block != nil && !m.Block.Optional && m.BlockParam == "" &&
			m.Ret != nil && !isVoid(m.Ret) && m.File != nil && !m.File.isPrelude() && !c.gemFile(m.File) && stmtYields(m.Node.Body, true) {
			m.flagOK = 1
		}
	}
	return m.flagOK > 0
}

// stmtYields reports every yield under n in statement position (stmt: n itself is one).
func stmtYields(n parser.Node, stmt bool) bool {
	if n == nil || nilNode(n) {
		return true
	}
	switch x := n.(type) {
	case *parser.YieldNode:
		return stmt && (x.Arguments == nil || stmtYields(x.Arguments, false))
	case *parser.LocalVariableWriteNode:
		if y, ok := x.Value.(*parser.YieldNode); ok && stmt {
			return stmtYields(y, true)
		}
		return stmtYields(x.Value, false)
	case *parser.StatementsNode:
		for _, s := range x.Body {
			if !stmtYields(s, stmt) {
				return false
			}
		}
		return true
	}
	if conds, bodies, ok := branchParts(n); ok {
		for _, c := range conds {
			if !stmtYields(c, false) {
				return false
			}
		}
		for _, b := range bodies {
			if !stmtYields(b, stmt) {
				return false
			}
		}
		return true
	}
	for _, ch := range n.CompactChildNodes() {
		if !stmtYields(ch, false) {
			return false
		}
	}
	return true
}

// branchParts splits a control-flow node into its conditions and the bodies that stay in statement position.
func branchParts(n parser.Node) (conds, bodies []parser.Node, ok bool) {
	switch x := n.(type) {
	case *parser.IfNode:
		return []parser.Node{x.Predicate}, []parser.Node{x.Statements, x.Subsequent}, true
	case *parser.UnlessNode:
		return []parser.Node{x.Predicate}, []parser.Node{x.Statements, x.ElseClause}, true
	case *parser.ElseNode:
		return nil, []parser.Node{x.Statements}, true
	case *parser.WhileNode:
		return []parser.Node{x.Predicate}, []parser.Node{x.Statements}, true
	case *parser.UntilNode:
		return []parser.Node{x.Predicate}, []parser.Node{x.Statements}, true
	case *parser.BeginNode:
		return nil, []parser.Node{x.Statements, x.RescueClause, x.ElseClause, x.EnsureClause}, true
	case *parser.RescueNode:
		return nil, []parser.Node{x.Statements, x.Subsequent}, true
	case *parser.EnsureNode:
		return nil, []parser.Node{x.Statements}, true
	}
	return nil, nil, false
}

// nilNode: a nil *T field in a Node is a non-nil interface.
func nilNode(n parser.Node) bool {
	switch x := n.(type) {
	case *parser.StatementsNode:
		return x == nil
	case *parser.ElseNode:
		return x == nil
	case *parser.RescueNode:
		return x == nil
	case *parser.EnsureNode:
		return x == nil
	case *parser.ArgumentsNode:
		return x == nil
	}
	return false
}

// genFlagReturn is a `return` straight inside a flag call's block: store the value, set the flag, end the block.
func (f *fctx) genFlagReturn(n *parser.ReturnNode) bool {
	fl := f.flagRet
	if fl == nil || f.closures != fl.depth || f.lambdaClosure >= fl.depth {
		return false
	}
	l := f.closureLoop()
	if l == nil || f.begins != l.begins { // a begin wrapper between: its jump flag cannot end the block, the token can
		return false
	}
	fl.used = true
	e := expr{x: ast.NewIdent("nil"), typ: TNil{}}
	switch {
	case n.Arguments != nil && len(n.Arguments.Arguments) > 1:
		e = f.genExpr(&parser.ArrayNode{Location: n.Arguments.Location, Elements: n.Arguments.Arguments}, f.ret)
	case n.Arguments != nil:
		e = f.genExpr(n.Arguments.Arguments[0], f.ret)
	}
	if f.retTypes != nil {
		*f.retTypes = append(*f.retTypes, e.typ)
	}
	switch {
	case f.ret != nil && !isVoid(f.ret):
		fl.hasVal = true
		f.assignTo(goExpr(fl.val), f.coerceSite("ret", n, e, f.ret))
	case n.Arguments != nil:
		f.emitExprStmt(n, e)
	}
	f.assignTo(goExpr(fl.stop), ast.NewIdent("true"))
	switch t := f.nextTail; {
	case t.kind == tailNone || t.typ == nil:
		f.bareReturn()
	default:
		f.returnStmt(zeroCode(f.c.goType(t.typ)))
	}
	return true
}

// closureLoop is the loop frame of the innermost closure.
func (f *fctx) closureLoop() *loopFrame {
	for i := len(f.loops) - 1; i >= 0; i-- {
		if f.loops[i].kind == loopClosure {
			return f.loops[i]
		}
	}
	return nil
}

// zeroCode is the zero value of Go type g.
func zeroCode(g string) ast.Expr {
	switch {
	case g == "any" || g == "error" || strings.HasPrefix(g, "*") || strings.HasPrefix(g, "func(") || strings.HasPrefix(g, "[]") || strings.HasPrefix(g, "map["):
		return ast.NewIdent("nil")
	case g == "bool":
		return ast.NewIdent("false")
	}
	return callOf(&ast.IndexExpr{X: ast.NewIdent("rbZero"), Index: goExpr(g)})
}

// flagCheck runs the twin's call now and returns from the method when the block returned.
func (f *fctx) flagCheck(fl *flagRet, out expr) expr {
	tmp := f.newTmp()
	f.define(goExpr(tmp), nodeOf(out))
	f.openIf(nil, goIdentOr(fl.stop))
	f.indent++
	var val ast.Expr
	if fl.hasVal {
		val = goExpr(fl.val)
	}
	f.methodExit(val)
	f.indent--
	f.closeBlock()
	out.x = goExpr(tmp)
	return out
}

// methodExit leaves the method with the value code val (nil: none), through any begin wrapper as a return does.
func (f *fctx) methodExit(val ast.Expr) {
	switch {
	case val == nil && f.ret != nil && !isVoid(f.ret) && !f.iterator:
		f.methodExit(zeroCode(f.c.goType(f.ret)))
	case val == nil || f.iterator || f.ret == nil || isVoid(f.ret):
		f.emitReturn()
	case f.begins > 0:
		f.assignTo(goExpr(f.retVar), val)
		f.leaveWrapper(jumpReturn)
	default:
		f.returnStmt(val)
	}
}

// stopAfterYield is a twin's yield: the flag set by its block leaves the method at once.
func (f *fctx) stopAfterYield(n parser.Node, e expr) expr {
	if f.closures != 0 {
		f.errorf(n, "rugaroo bug: a yield inside a block in %s's returned-flag twin (decision 541)", f.m.Name)
	}
	if isVoid(e.typ) {
		f.exprStmt(nodeOf(e))
		e = expr{x: ast.NewIdent("nil"), typ: TNil{}}
	} else {
		tmp := f.newTmp()
		f.define(goExpr(tmp), nodeOf(e))
		e = expr{x: goExpr(tmp), typ: e.typ}
	}
	f.openIf(nil, &ast.StarExpr{X: goExpr(f.stopParam)})
	f.indent++
	f.methodExit(nil)
	f.indent--
	f.closeBlock()
	return e
}

// openReturns sets up how the body's block returns leave it: a twin's flag parameter, decision 247's token.
func (f *fctx) openReturns(m *Method, namedRet bool) {
	if f.c.flagTwin {
		f.stopParam = "rbStop_"
	}
	if f.c.unwindsReturn(m) {
		f.returnUnwind(m, namedRet)
	}
}

// blockArgFlag is blockArg, with the flag the block's returns set when the call can take one.
func (f *fctx) blockArgFlag(n parser.Node, m *Method, env map[string]Type, block parser.Node) (ast.Expr, *flagRet) {
	var fl *flagRet
	if f.flagCall(n, m, block) {
		fl = &flagRet{depth: f.closures + 1, stop: f.newTmp(), val: f.newTmp()}
	}
	f.blockCalls = append(f.blockCalls, blockCall{depth: f.closures + 1, callee: m})
	savedFlag := f.flagRet
	f.flagRet = fl
	defer func() { f.blockCalls, f.flagRet = f.blockCalls[:len(f.blockCalls)-1], savedFlag }()
	code := leafOr(f.blockArg(n, m, env, block))
	if fl == nil || !fl.used {
		return code, nil
	}
	f.varDecl(fl.stop, "bool", nil)
	if fl.hasVal {
		f.varDecl(fl.val, f.c.goType(f.ret), nil)
	}
	f.c.noteFlagTwin(m)
	return code, fl
}

// flagTwinCall calls m's twin with the flag, and returns from the method when the block returned.
func (f *fctx) flagTwinCall(fl *flagRet, out expr) expr {
	c := out.node().(*ast.CallExpr) // a call just built by callEntry
	fun := c.Fun
	twin := func(id *ast.Ident) *ast.Ident { return ast.NewIdent(id.Name + blockRetSuffix) }
	switch fn := fun.(type) {
	case *ast.Ident:
		fun = twin(fn)
	case *ast.SelectorExpr:
		fun = &ast.SelectorExpr{X: fn.X, Sel: twin(fn.Sel)}
	case *ast.IndexExpr:
		fun = &ast.IndexExpr{X: twin(fn.X.(*ast.Ident)), Index: fn.Index}
	}
	out = withNode(&ast.CallExpr{Fun: fun, Args: append([]ast.Expr{&ast.UnaryExpr{Op: token.AND, X: goExpr(fl.stop)}}, c.Args...)}, out.typ)
	return f.flagCheck(fl, out)
}

// userClosureReturn picks decision 247's token for a user method's block return the flag did not take, and for one in a gem's iterator.
func (f *fctx) userClosureReturn(n *parser.ReturnNode) {
	if !f.userBlockReturn() {
		return
	}
	if m := f.asyncBlockCall(); m != nil {
		if f.lenient() { // it fails if it runs
			return
		}
		f.errorf(n, "non-local return from a block %s runs on another goroutine is not supported (decision 541)", m)
	}
	if f.retTok == "" {
		f.m.closureRet = true // the method is emitted again with its token if this body went out without
		f.retTok = "rbRetTok_"
	}
}

// emitFlagTwins emits the twins calls asked for, a twin's own calls included.
func (c *Compiler) emitFlagTwins() {
	for len(c.flagTwins) > 0 {
		m := c.flagTwins[0]
		c.flagTwins = c.flagTwins[1:]
		c.flagTwin = true
		c.emitTopDef(m)
		c.flagTwin = false
	}
}

// noteFlagTwin asks for m's twin to be emitted.
func (c *Compiler) noteFlagTwin(m *Method) {
	if c.flagTwinSeen == nil {
		c.flagTwinSeen = map[*Method]bool{}
	}
	if !c.flagTwinSeen[m] {
		c.flagTwinSeen[m] = true
		c.flagTwins = append(c.flagTwins, m)
	}
}
